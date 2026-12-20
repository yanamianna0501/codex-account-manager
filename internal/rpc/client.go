// Package rpc speaks the Codex app-server newline-delimited JSON-RPC protocol.
package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/proc"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object

const Timeout = 12 * time.Second

var timedOut = &wire.Error{Status: 504, Message: "操作超时"}

func start(home, bin string, persistent bool, args ...string) (*proc.Child, error) {
	if e := paths.CheckCLI(home); e != nil {
		return nil, e
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = home
	allow := []string{
		"PATH",
		"HOME",
		"USER",
		"LOGNAME",
		"SHELL",
		"TMPDIR",
		"LANG",
		"LC_ALL",
		"XDG_CONFIG_HOME",
		"XDG_CACHE_HOME",
		"XDG_DATA_HOME",
		"XDG_RUNTIME_DIR",
		"DBUS_SESSION_BUS_ADDRESS",
		"USERPROFILE",
		"SYSTEMROOT",
		"APPDATA",
		"LOCALAPPDATA",
		"TEMP",
		"TMP",
		"COMSPEC",
		"PATHEXT",
	}
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		key = strings.ToUpper(key)
		if key == "CLI_WORKER_DISPATCH_ACTIVE" || key == "CODEX_THREAD_ID" || key == "CODEX_HOME" || persistent && !slices.Contains(allow, key) {
			continue
		}
		cmd.Env = append(cmd.Env, pair)
	}
	cmd.Env = append(cmd.Env, "CODEX_HOME="+home)
	// Codex can print the login-status verdict on stderr.
	if slices.Equal(args, []string{"login", "status"}) {
		return proc.StartCombined(cmd)
	}
	return proc.Start(cmd)
}

func command(ctx context.Context, home, bin string, timeout time.Duration, persistent bool, args ...string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, e := start(home, bin, persistent, args...)
	if e != nil {
		return -1, "", e
	}
	defer c.Close()
	c.In.Close()
	done := make(chan string, 1)
	go func() {
		var out bytes.Buffer
		if len(args) == 1 && args[0] == "--version" || slices.Equal(args, []string{"login", "status"}) {
			io.Copy(&out, io.LimitReader(c.Out, 4096))
		}
		io.Copy(io.Discard, c.Out)
		<-c.Done
		done <- strings.TrimSpace(out.String())
	}()
	select {
	case out := <-done:
		return c.Code(), out, nil
	case <-ctx.Done():
		return -1, "", timedOut
	}
}

func Version(ctx context.Context, bin string) string {
	dir, e := os.MkdirTemp("", "cam-version-")
	if e == nil {
		defer os.Remove(dir)
		code, out, e := command(ctx, dir, bin, 3*time.Second, false, "--version")
		if e == nil && code == 0 && out != "" {
			line, _, _ := strings.Cut(out, "\n")
			r := []rune(strings.TrimSpace(line))
			return string(r[:min(80, len(r))])
		}
	}
	return "codex-cli 不可用"
}

func Restart(ctx context.Context, home, bin string) bool {
	code, _, e := command(ctx, home, bin, 10*time.Second, true, "app-server", "daemon", "restart")
	return e == nil && code == 0
}

type client struct {
	child   *proc.Child
	stream  chan M
	quit    chan struct{}
	pending []M
	seq     int
}

func connect(ctx context.Context, home, bin string) (*client, error) {
	child, e := start(home, bin, false, "app-server", "--listen", "stdio://")
	if e != nil {
		return nil, e
	}
	c := &client{child: child, stream: make(chan M, 8), quit: make(chan struct{})}
	go c.read()
	hello, e := c.call(ctx, "initialize", M{
		"clientInfo":   M{"name": "codex_account_manager", "title": "Codex Account Manager", "version": "1.0.0"},
		"capabilities": nil,
	})
	data := wire.Obj(hello)
	if e == nil && data == nil {
		e = wire.RPC("Codex 初始化响应无效")
	}
	if other := wire.Str(data["codexHome"]); e == nil && other != "" && paths.Key(other) != paths.Key(home) {
		e = wire.Deny("CLI 返回了不同的槽位目录")
	}
	if e == nil {
		e = c.send(ctx, M{"method": "initialized"})
	}
	if e != nil {
		c.close()
		return nil, e
	}
	return c, nil
}

func (c *client) close() { close(c.quit); c.child.Close() }
func (c *client) read() {
	defer close(c.stream)
	scanner := bufio.NewScanner(c.child.Out)
	scanner.Buffer(make([]byte, 65536), 16<<20)
	for scanner.Scan() {
		var msg M
		if json.Unmarshal(scanner.Bytes(), &msg) != nil || msg == nil {
			continue
		}
		if result := wire.Obj(msg["result"]); len(wire.Obj(result["rateLimitsByLimitId"])) > 1 {
			var frame struct{ Result json.RawMessage }
			if json.Unmarshal(scanner.Bytes(), &frame) == nil {
				wire.OrderField(result, "rateLimitsByLimitId", frame.Result)
			}
		}
		select {
		case c.stream <- msg:
		case <-c.quit:
			return
		}
	}
	if scanner.Err() != nil {
		select {
		case c.stream <- nil:
		case <-c.quit:
		}
	}
}

func (c *client) send(ctx context.Context, msg M) error {
	msg["jsonrpc"] = "2.0"
	done := make(chan error, 1)
	go func() { done <- json.NewEncoder(c.child.In).Encode(msg) }()
	select {
	case e := <-done:
		if e != nil {
			return wire.RPC("Codex 连接已关闭")
		}
		return nil
	case <-ctx.Done():
		return timedOut
	}
}

func (c *client) call(ctx context.Context, method string, params M) (any, error) {
	c.seq++
	id := c.seq
	msg := M{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if e := c.send(ctx, msg); e != nil {
		return nil, e
	}
	for {
		select {
		case <-ctx.Done():
			return nil, timedOut
		case r, ok := <-c.stream:
			if !ok {
				return nil, wire.RPC("Codex 连接已关闭")
			}
			if r == nil {
				return nil, wire.RPC("Codex 响应过大")
			}
			if _, ok := r["method"]; ok {
				if val, ok := r["id"]; ok {
					if e := c.send(ctx, M{"id": val, "error": M{"code": -32601, "message": "Unsupported"}}); e != nil {
						return nil, e
					}
				} else {
					if len(c.pending) >= 128 {
						c.pending = c.pending[1:]
					}
					c.pending = append(c.pending, r)
				}
			} else if r["id"] == float64(id) {
				if r["error"] != nil {
					return nil, wire.RPC("Codex 调用失败 · " + method)
				}
				return r["result"], nil
			}
		}
	}
}

func (c *client) readAccount(ctx context.Context) (M, error) {
	raw, e := c.call(ctx, "account/read", M{"refreshToken": false})
	if e != nil {
		return nil, e
	}
	account := wire.Obj(raw)
	if _, ok := account["account"]; !ok {
		return nil, wire.RPC("账号信息不可用")
	}
	account["loggedIn"] = account["account"] != nil
	return account, nil
}

func live(ctx context.Context, home, bin string, reserve time.Duration, result M) error {
	end, _ := ctx.Deadline()
	init, cancel := context.WithDeadline(ctx, end.Add(-reserve))
	defer cancel()
	c, e := connect(init, home, bin)
	if e != nil {
		return e
	}
	defer c.close()
	account, e := c.readAccount(init)
	if e != nil {
		return e
	}
	for k, v := range account {
		result[k] = v
	}
	if account["account"] == nil {
		return nil
	}
	raw, e := c.call(ctx, "account/rateLimits/read", M{"excludeResetCreditDetails": false})
	if e != nil {
		return e
	}
	limits := wire.Obj(raw)
	if len(wire.Obj(limits["rateLimits"])) == 0 && len(wire.Obj(limits["rateLimitsByLimitId"])) == 0 {
		return wire.RPC("额度信息不可用")
	}
	for k, v := range Normalize(limits, "rpc", nil) {
		result[k] = v
	}
	usage, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	result["usage"], _ = c.call(usage, "account/usage/read", M{})
	return nil
}

func explicitlyLoggedOut(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		switch strings.TrimSuffix(strings.ToLower(strings.TrimSpace(line)), ".") {
		case "not logged in", "logged out", "you are not logged in":
			return true
		}
	}
	return false
}

func Probe(parent context.Context, home, bin string, timeout time.Duration, cutoff float64) M {
	if parent.Err() != nil {
		return M{"loggedIn": nil}
	}
	if paths.CheckCLI(home) != nil {
		return M{"warning": "无法读取槽位，请检查目录和配置权限", "loggedIn": nil}
	}
	result := M{"account": nil, "loggedIn": nil, "usage": nil, "source": nil}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	e := live(ctx, home, bin, min(1500*time.Millisecond, timeout*15/100), result)
	if e != nil && parent.Err() == nil {
		warning := "实时查询不可用"
		if errors.Is(e, timedOut) {
			warning = "Codex 请求超时"
		}
		if result["loggedIn"] == nil && ctx.Err() == nil {
			if code, out, err := command(ctx, home, bin, 3*time.Second, false, "login", "status"); err == nil {
				switch {
				case code == 0:
					result["loggedIn"] = true
				case explicitlyLoggedOut(out):
					result["loggedIn"] = false
				}
			}
		}
		if result["loggedIn"] != false {
			data, notes := Rollout(home, cutoff, wire.Now()-MaxAge)
			for k, v := range data {
				result[k] = v
			}
			if len(notes) > 0 {
				note := strings.Join(notes, "；")
				result["snapshotNote"] = note
				warning += " · " + note
			}
		}
		result["warning"] = warning
	}
	result["quotaSource"] = result["source"]
	result["refreshedAt"] = time.Now().Unix()
	return result
}
