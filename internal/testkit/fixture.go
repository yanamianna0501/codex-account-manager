// Package testkit provides isolated homes and a cross-platform re-exec Codex.
package testkit

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object

func Must(t testing.TB, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func Equal(t testing.TB, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func Code(t testing.TB, e error, want int) {
	t.Helper()
	if e == nil {
		t.Fatalf("expected %d", want)
	}
	code, _ := wire.Public(e)
	if code != want {
		t.Fatalf("got %d %v, want %d", code, e, want)
	}
}

func Write(t testing.TB, path, data string) {
	t.Helper()
	if paths.CredentialName(filepath.Base(path)) {
		t.Fatal("use Empty for credential placeholders")
	}
	Must(t, os.WriteFile(path, []byte(data), 0600))
}

func Empty(t testing.TB, path string, size int64) {
	t.Helper()
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	Must(t, e)
	Must(t, f.Truncate(size))
	Must(t, f.Close())
}

func Text(t testing.TB, path string) string {
	t.Helper()
	s, e := paths.Read(path)
	Must(t, e)
	return s
}

func Link(t testing.TB, target, path string) {
	t.Helper()
	e := os.Symlink(target, path)
	if e != nil && runtime.GOOS == "windows" {
		t.Skip("symlink permission unavailable")
	}
	Must(t, e)
}

func Mode(t testing.TB, path string, mode os.FileMode) {
	t.Helper()
	info, e := os.Stat(path)
	Must(t, e)
	if runtime.GOOS != "windows" {
		Equal(t, info.Mode().Perm(), mode)
	}
}

func Home(t testing.TB) paths.Paths {
	t.Helper()
	home, e := filepath.EvalSymlinks(t.TempDir())
	Must(t, e)
	bin, e := filepath.Abs(os.Args[0])
	Must(t, e)
	for k, v := range map[string]string{
		"HOME":                       home,
		"USERPROFILE":                home,
		"XDG_CACHE_HOME":             filepath.Join(home, "cache"),
		"XDG_CONFIG_HOME":            filepath.Join(home, "config"),
		"CODEX_BIN":                  bin,
		"CODEX_PRIORITY":             "",
		"CODEX_DISABLED":             "",
		"CODEX_THREAD_ID":            "test",
		"CLI_WORKER_DISPATCH_ACTIVE": "yes",
		"CAM_FAKE_CODEX":             "1",
		"GORACE":                     "atexit_sleep_ms=0",
	} {
		t.Setenv(k, v)
	}
	p, e := paths.Env()
	Must(t, e)
	Equal(t, p.Home, home)
	for _, slot := range []string{"acc1", "acc2", "acc3"} {
		Must(t, os.Mkdir(p.Slot(slot), 0700))
	}
	return p
}

// TestHelperProcess is called from TestMain before flag parsing. The daemon
// restart intentionally receives no test environment, so check its exact argv.
func TestHelperProcess() {
	args := strings.Join(os.Args[1:], " ")
	if args == "app-server daemon restart" {
		home := os.Getenv("CODEX_HOME")
		if filepath.Base(home) != ".codex" || os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("CAM_FAKE_CODEX") != "" {
			os.Exit(2)
		}
		if !paths.Exists(filepath.Join(home, "test-daemon")) {
			os.Exit(3)
		}
		os.WriteFile(filepath.Join(home, "daemon-restarted"), nil, 0600)
		if paths.Exists(filepath.Join(home, "daemon-error")) {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("CAM_FAKE_CODEX") != "1" {
		return
	}
	os.Exit(fake(args))
}

func fake(args string) int {
	if os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CLI_WORKER_DISPATCH_ACTIVE") != "" {
		return 2
	}
	home := os.Getenv("CODEX_HOME")
	if args == "--version" {
		fmt.Println("codex-cli 0.177.3")
		return 0
	}
	if filepath.Dir(home) != os.Getenv("HOME") {
		return 3
	}
	path := func(name string) string { return filepath.Join(home, name) }
	has := func(name string) bool { return paths.Exists(path(name)) }
	touch := func(name, value string) {
		if os.WriteFile(path(name), []byte(value), 0600) != nil {
			os.Exit(4)
		}
	}
	if args == "login status" {
		if has("config-error") {
			fmt.Fprintln(os.Stderr, "error reading config.toml")
			return 1
		}
		if has("logged-out") {
			fmt.Fprintln(os.Stderr, "Not logged in")
			return 1
		}
		return 0
	}
	if args == "sleep" {
		time.Sleep(30 * time.Second)
		return 0
	}
	if args != "app-server --listen stdio://" {
		return 5
	}
	touch("pid", fmt.Sprint(os.Getpid()))
	if has("timeout") {
		child := exec.Command(os.Args[0], "sleep")
		if child.Start() != nil {
			return 6
		}
		touch("child", fmt.Sprint(child.Process.Pid))
		time.Sleep(30 * time.Second)
	}
	if has("fail") {
		return 1
	}
	stage := 0
	send := func(msg M) { msg["jsonrpc"] = "2.0"; json.NewEncoder(os.Stdout).Encode(msg) }
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var msg M
		if json.Unmarshal(scan.Bytes(), &msg) != nil || msg["jsonrpc"] != "2.0" {
			return 7
		}
		f, e := os.OpenFile(path("calls"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return 8
		}
		fmt.Fprintln(f, scan.Text())
		f.Close()
		method := wire.Str(msg["method"])
		p := wire.Obj(msg["params"])
		id := msg["id"]
		if stage == 0 && method != "initialize" || stage == 1 && method != "initialized" {
			return 9
		}
		stage++
		var result M
		fail := func() { send(M{"id": id, "error": M{"code": -1, "message": "fixture diagnostic"}}) }
		switch method {
		case "initialize":
			if len(p) != 2 || p["capabilities"] != nil || len(wire.Obj(p["clientInfo"])) != 3 {
				return 10
			}
			result = M{"codexHome": home}
			if has("wrong-home") {
				result["codexHome"] = filepath.Dir(home)
			}
		case "initialized":
			if id != nil || p != nil {
				return 11
			}
			continue
		case "thread/list":
			if has("thread-error") {
				fail()
				continue
			}
			result = M{"data": []any{M{"id": TestThreadID, "name": nil, "preview": "hello", "model": nil, "updatedAt": 42, "tokensUsed": 123, "secret": "private"}, nil, M{"id": "bad; command"}}, "nextCursor": "more +/"}
		case "thread/read", "thread/unarchive":
			items := []M{
				{"type": "userMessage", "content": []M{{"type": "text", "text": "question"}, {"type": "image", "url": "private"}}},
				{"type": "agentMessage", "text": strings.Repeat("答", 800)},
				{"type": "commandExecution", "output": "private"},
			}
			turns := make([]M, 30)
			for i := range turns {
				turns[i] = M{"items": items}
			}
			result = M{"thread": M{"id": p["threadId"], "cwd": nil, "turns": turns, "secret": "private"}}
		case "thread/name/set", "thread/archive", "thread/delete":
			result = M{}
		case "account/read":
			if len(p) != 1 || p["refreshToken"] != false {
				return 12
			}
			result = M{
				"account":            M{"type": "chatgpt", "email": "test@example.invalid", "workspaceName": "示例团队", "planType": "business"},
				"userId":             "1",
				"requiresOpenaiAuth": true,
			}
			if has("logged-out") {
				result["account"] = nil
			}
		case "account/rateLimits/read":
			if len(p) != 1 || p["excludeResetCreditDetails"] != false {
				return 13
			}
			if has("no-limits") {
				fail()
				continue
			}
			pool := M{
				"limitId":             "codex",
				"primary":             M{"windowDurationMins": 10080, "usedPercent": 88, "resetsAt": 2000000000},
				"secondary":           M{"windowDurationMins": 300, "usedPercent": 30},
				"credits":             M{"balance": "25", "hasCredits": true},
				"spendControlReached": false,
				"individualLimit":     M{"remainingPercent": 10},
			}
			result = M{
				"rateLimits":            pool,
				"rateLimitsByLimitId":   M{"codex": pool, "extra": M{"primary": M{"windowDurationMins": 30, "usedPercent": 70}}},
				"ordinaryUsageAllowed":  nil,
				"rateLimitResetCredits": M{"availableCount": 2},
			}
		case "account/usage/read":
			if p == nil || len(p) != 0 {
				return 14
			}
			if has("usage-error") {
				fail()
				continue
			}
			result = M{"summary": M{"lifetimeTokens": 75300000}, "dailyUsageBuckets": []M{{"tokens": 12345}}}
		case "account/login/start":
			if len(p) != 1 {
				return 15
			}
			result = M{"type": p["type"], "loginId": "login-1"}
			if p["type"] == "chatgpt" {
				result["authUrl"] = "https://example.invalid/authorize"
			} else {
				result["verificationUrl"] = "https://example.invalid/device"
				result["userCode"] = "EXAMPLE"
			}
			if has("invalid") {
				result["loginId"] = nil
			}
			send(M{"method": "account/updated", "params": M{"authMode": "chatgpt", "planType": "plus"}})
			send(M{"id": id, "result": result})
			if !has("pending") {
				if !has("login-error") {
					os.Remove(path("logged-out"))
				}
				send(M{"method": "account/login/completed", "params": M{"loginId": "login-1", "success": !has("login-error")}})
			}
			continue
		case "account/login/cancel":
			if p["loginId"] != "login-1" {
				return 16
			}
			result = M{"status": "canceled"}
		case "account/logout":
			if _, ok := msg["params"]; ok {
				return 17
			}
			if has("logout-error") {
				fail()
				continue
			}
			touch("logged-out", "")
			if has("remove-placeholder") {
				os.Remove(path("auth.json"))
			}
			result = M{}
		default:
			return 18
		}
		send(M{"id": id, "result": result})
	}
	return 0
}

const TestThreadID = "12345678-90ab-cdef-abcd-0123456789ab"
