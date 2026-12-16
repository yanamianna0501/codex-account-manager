// Package app implements foreground serving, per-port daemon control and doctor.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	"github.com/yanamianna0501/codex-account-manager/internal/server"
	"github.com/yanamianna0501/codex-account-manager/internal/service"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type options struct {
	cmd, host, url, pid string
	port                int
	open, refresh, json bool
}

func Run(args []string, static fs.FS, version string) int {
	proc.PrivateMask()
	o := options{cmd: "serve"}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		o.cmd = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(o.cmd, flag.ContinueOnError)
	flags.StringVar(&o.host, "host", "127.0.0.1", "仅支持绑定 127.0.0.1")
	flags.IntVar(&o.port, "port", 4319, "服务端口")
	flags.BoolVar(&o.open, "open", false, "打开浏览器")
	if o.cmd == "doctor" {
		flags.BoolVar(&o.refresh, "refresh", false, "刷新 Codex 状态")
		flags.BoolVar(&o.json, "json", false, "输出 JSON")
	}
	if e := flags.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || o.host != "127.0.0.1" || o.port < 1 || o.port > 65535 {
		fmt.Fprintln(os.Stderr, "仅支持绑定 127.0.0.1，端口必须在 1 到 65535 之间")
		return 2
	}
	switch o.cmd {
	case "version":
		fmt.Println(version)
		return 0
	case "foreground", "serve", "start", "stop", "status", "doctor", "daemon":
	default:
		fmt.Fprintln(os.Stderr, "用法 codex-account-manager [serve|start|stop|status|doctor|version]")
		return 2
	}
	p, e := paths.Env()
	if e != nil {
		fmt.Fprintln(os.Stderr, "无法确定主目录")
		return 1
	}
	if o.cmd == "doctor" {
		return doctor(p, o, version)
	}
	if paths.Private(p.Manager) != nil {
		fmt.Fprintln(os.Stderr, "无法访问管理器目录")
		return 1
	}
	o.url = fmt.Sprintf("http://%s:%d/", o.host, o.port)
	o.pid = filepath.Join(p.Manager, fmt.Sprintf("server-%d.pid", o.port))
	if o.cmd == "start" || o.cmd == "stop" || o.cmd == "status" {
		return control(o)
	}
	if e = serve(o, p, static); e != nil {
		_, msg := wire.Public(e)
		fmt.Fprintln(os.Stderr, "启动失败，端口可能已占用。"+msg)
		return 1
	}
	return 0
}

func doctor(p paths.Paths, o options, version string) int {
	var data wire.Object
	var e error
	if o.refresh {
		svc := service.New(p)
		defer svc.Close()
		data, e = svc.Overview(true, "", false)
	} else {
		data, e = dispatch.New(p).Inventory()
	}
	result := wire.Object{"ok": e == nil, "version": version, "refreshed": o.refresh}
	code := 0
	if e != nil {
		_, msg := wire.Public(e)
		result["error"] = msg
		code = 1
	} else {
		list := []wire.Object{}
		for _, item := range data["slots"].([]wire.Object) {
			row := wire.Object{}
			for _, key := range []string{"slot", "canonical", "protected", "disabled", "activeLeaseCount", "loggedIn", "quotaSource", "stale", "probeError"} {
				if v, ok := item[key]; ok {
					row[key] = v
				}
			}
			list = append(list, row)
		}
		result["slots"] = list
		result["order"] = data["order"]
		result["preferred"] = data["preferred"]
		if o.refresh {
			result["codexVersion"] = data["version"]
			result["switchWarning"] = data["switchWarning"]
		}
	}
	if o.json {
		json.NewEncoder(os.Stdout).Encode(result)
	} else if e != nil {
		fmt.Fprintln(os.Stderr, result["error"])
	} else {
		fmt.Printf("Codex Account Manager %s\n调度顺序 %v\n", version, result["order"])
		for _, item := range result["slots"].([]wire.Object) {
			fmt.Println(item)
		}
	}
	return code
}

func running(o options) int {
	f, e := paths.Open(o.pid, os.O_RDWR)
	if e != nil {
		return 0
	}
	defer f.Close()
	if !lock.Busy(f) {
		return 0
	}
	raw, e := io.ReadAll(io.LimitReader(f, 32))
	if e != nil {
		return 0
	}
	pid, e := strconv.Atoi(strings.TrimSpace(string(raw)))
	if e != nil || pid <= 1 || !proc.Alive(pid) {
		return 0
	}
	client := http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, e := client.Get(o.url + "api/health")
	if e != nil {
		return 0
	}
	defer response.Body.Close()
	var health struct {
		Service string
		PID     int
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&health) != nil || health.Service != "codex-account-manager" || health.PID != pid {
		return 0
	}
	return pid
}

func control(o options) int {
	pid := running(o)
	if o.cmd == "stop" {
		if pid == 0 || proc.Stop(pid) != nil {
			fmt.Println("未检测到可验证的后台服务")
			return 1
		}
		for range 200 {
			if !paths.Exists(o.pid) {
				fmt.Println("服务已停止")
				return 0
			}
			time.Sleep(100 * time.Millisecond)
		}
		fmt.Fprintln(os.Stderr, "服务仍在关闭中")
		return 1
	}
	if pid == 0 && o.cmd == "start" {
		exe, e := os.Executable()
		if e != nil {
			return 1
		}
		logfile := strings.TrimSuffix(o.pid, ".pid") + ".log"
		out, e := paths.Open(logfile, os.O_WRONLY|os.O_CREATE|os.O_APPEND)
		if e != nil {
			return 1
		}
		child, e := proc.Detach(exe, []string{"daemon", "--port", strconv.Itoa(o.port)}, out)
		out.Close()
		if e != nil {
			return 1
		}
		defer child.Release()
		for range 60 {
			time.Sleep(100 * time.Millisecond)
			pid = running(o)
			if pid > 0 || !proc.Alive(child.Pid) {
				break
			}
		}
		if pid == 0 {
			fmt.Fprintln(os.Stderr, "启动失败，日志位于 "+logfile)
			return 1
		}
	}
	if pid == 0 {
		fmt.Println("后台服务未运行")
		return 1
	}
	fmt.Printf("Codex Account Manager  %s  PID %d\n", o.url, pid)
	if o.open {
		proc.OpenBrowser(o.url)
	}
	return 0
}

func serve(o options, p paths.Paths, static fs.FS) error {
	listener, e := server.Listen(o.host, o.port)
	if e != nil {
		return e
	}
	defer listener.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if o.cmd == "daemon" {
		f, e := lock.Acquire(o.pid, false)
		if e != nil {
			return e
		}
		defer f.Close()
		defer os.Remove(o.pid)
		if e = f.Truncate(0); e != nil {
			return e
		}
		stop := proc.WatchStop(cancel)
		defer stop()
		if _, e = fmt.Fprint(f, os.Getpid()); e != nil {
			return e
		}
	}
	svc := service.New(p)
	defer svc.Close()
	srv := &http.Server{
		Handler:     server.Handler{Service: svc, Static: static, Port: o.port},
		ReadTimeout: 15 * time.Second,
		IdleTimeout: 15 * time.Second,
		ErrorLog:    log.New(io.Discard, "", 0),
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	fmt.Println("Codex Account Manager  " + o.url)
	if o.open {
		proc.OpenBrowser(o.url)
	}
	select {
	case e := <-done:
		return e
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 18*time.Second)
		defer stop()
		return srv.Shutdown(shutdown)
	}
}
