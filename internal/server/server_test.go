package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/server"
	"github.com/yanamianna0501/codex-account-manager/internal/service"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestMain(m *testing.M) { TestHelperProcess(); os.Exit(m.Run()) }

const host = "127.0.0.1:4319"

type client struct {
	t *testing.T
	h server.Handler
	p paths.Paths
}

func setup(t *testing.T) client {
	t.Helper()
	p := Home(t)
	s := service.New(p)
	t.Cleanup(s.Close)
	return client{t, server.Handler{Service: s, Static: os.DirFS("../.."), Port: 4319}, p}
}

func request(method, url, body string) *http.Request {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.Host = host
	r.Header.Set("Content-Type", "application/json")
	if method != "GET" && method != "HEAD" {
		r.Header.Set("Origin", "http://"+host)
	}
	return r
}

func (c client) send(r *http.Request, status int) *httptest.ResponseRecorder {
	c.t.Helper()
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != status {
		c.t.Fatalf("%s %s got %d, want %d. %s", r.Method, r.URL.Path, w.Code, status, w.Body)
	}
	Equal(c.t, strings.Contains(w.Header().Get("Cache-Control"), "no-store"), true)
	Equal(c.t, w.Header().Get("X-Frame-Options"), "DENY")
	Equal(c.t, w.Header().Get("Access-Control-Allow-Origin"), "")
	return w
}

func (c client) call(method, url string, b any, status int) M {
	c.t.Helper()
	raw := ""
	if b != nil {
		v, e := json.Marshal(b)
		Must(c.t, e)
		raw = string(v)
	}
	w := c.send(request(method, "/api/"+url, raw), status)
	var data M
	Must(c.t, json.Unmarshal(w.Body.Bytes(), &data))
	return data
}

func (c client) get(url string) M         { c.t.Helper(); return c.call("GET", url, nil, 200) }
func (c client) post(url string, b any) M { c.t.Helper(); return c.call("POST", url, b, 200) }
func TestLoopbackHostOrigin(t *testing.T) {
	c := setup(t)
	_, e := server.Listen("0.0.0.0", 0)
	Code(t, e, 400)
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		for _, origin := range []string{"", "null", "http://outside.invalid", "http://127.0.0.1:1", "http://localhost:4319"} {
			r := request(method, "/api/routing/auto", "{}")
			r.Header.Del("Origin")
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
			c.send(r, 403)
		}
	}
	for _, bad := range []string{"127.0.0.1.evil.invalid", "127.0.0.1", "localhost:123", "outside.invalid", ""} {
		r := request("GET", "/api/health", "")
		r.Host = bad
		c.send(r, 403)
	}
	for _, bad := range []string{"same-site", "cross-site"} {
		r := request("GET", "/api/health", "")
		r.Header.Set("Sec-Fetch-Site", bad)
		c.send(r, 403)
	}
	r := request("POST", "/api/routing/auto", "{}")
	r.Header.Add("Origin", "http://"+host)
	c.send(r, 403)
	r = request("GET", "/api/health", "")
	r.Host = "localhost:4319"
	c.send(r, 200)
	Equal(t, c.get("health")["service"], "codex-account-manager")
}

func TestCSRFSensitiveMutations(t *testing.T) {
	c := setup(t)
	for _, endpoint := range []string{
		"slots/acc2",
		"slots/acc2/rename",
		"slots/acc2/activate-default",
		"auto-balance",
		"auto-balance/run",
		"config/batch-quick",
		"config/batch-quick/preview",
		"slots/acc1/login/start",
		"slots/acc1/logout",
	} {
		method := "POST"
		if endpoint == "slots/acc2" {
			method = "DELETE"
		} else if endpoint == "auto-balance" {
			method = "PUT"
		}
		r := request(method, "/api/"+endpoint, "{}")
		r.Header.Set("Origin", "null")
		c.send(r, 403)
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		c.send(r, 403)
	}
	Equal(t, paths.Exists(c.p.Slot("acc2")), true)
}

func TestBodyValidation(t *testing.T) {
	c := setup(t)
	req := func(body string) *http.Request { return request("POST", "/api/routing/auto", body) }
	for _, raw := range []string{"null", "[]", "1", "{", "{}{}", "{}\xff", `{"clearCooldowns":null}`} {
		c.send(req(raw), 400)
	}
	r := req("{}")
	r.Header.Set("Content-Type", "text/plain")
	c.send(r, 400)
	r = req("{}")
	r.TransferEncoding = []string{"chunked"}
	c.send(r, 400)
	r = req("{}")
	r.Header["Content-Length"] = []string{"2", "2"}
	c.send(r, 400)
	c.send(req("{}"+strings.Repeat(" ", server.MaxBody-2)), 200)
	c.send(req("{}"+strings.Repeat(" ", server.MaxBody-1)), 400)
}

func TestStaticAndTraversal(t *testing.T) {
	c := setup(t)
	for url, want := range map[string]string{"/": "账号管理", "/js/app.js": "render", "/styles.css": "{", "/mark.svg": "svg"} {
		w := c.send(request("GET", url, ""), 200)
		Equal(t, strings.Contains(w.Body.String(), want), true)
		head := c.send(request("HEAD", url, ""), 200)
		Equal(t, head.Body.Len(), 0)
		Equal(t, head.Header().Get("Content-Length"), w.Header().Get("Content-Length"))
	}
	for _, url := range []string{
		"/../app.py",
		"/auth-backups/",
		"/js/../../auth-backups/x",
		"/api/auth-backups/x",
		"/js/unknown.js",
		"/api/unknown",
		"/api/slots/acc1/config/secret",
	} {
		c.send(request("GET", url, ""), 404)
	}
	c.call("GET", "slots/..%2fetc/config", nil, 400)
	c.call("PATCH", "priority", M{}, 404)
}

func TestRoutingAndConfig(t *testing.T) {
	c := setup(t)
	c.post("slots", M{"slot": "new", "fast": true, "linkShared": false})
	c.call("POST", "slots", M{"slot": "new"}, 409)
	c.call("POST", "slots", M{"slot": "../other"}, 400)
	c.call("PUT", "priority", M{"slots": []string{"new", "acc2"}}, 200)
	c.post("slots/acc1/pin", nil)
	Equal(t, c.get("overview")["preferred"], "acc1")
	c.post("routing/auto", M{"clearCooldowns": false})
	Equal(t, c.get("overview")["order"].([]any)[0], "new")
	for _, action := range []string{"disable", "enable", "cooldown/clear"} {
		c.post("slots/new/"+action, nil)
	}
	path := "slots/new/config"
	cfg := c.get(path)
	Equal(t, wire.Obj(cfg["quick"])["service_tier"], "priority")
	c.call("PUT", path+"/raw", M{"raw": "["}, 400)
	data := c.call("PUT", path+"/quick", M{"changes": M{"service_tier": nil}}, 200)
	c.call("PUT", path+"/raw", M{"raw": "", "revision": cfg["revision"]}, 409)
	c.call("PUT", path+"/raw", M{"raw": "model='x'"}, 200)
	c.call("POST", path+"/restore", M{"filename": "../a"}, 400)
	restored := c.post(path+"/restore", M{"filename": data["backups"].([]any)[0]})
	Equal(t, restored["raw"], cfg["raw"])
}

func TestBatchPreviewPartialConflict(t *testing.T) {
	c := setup(t)
	path := "config/batch-quick"
	a := filepath.Join(c.p.Slot("acc1"), "config.toml")
	b := filepath.Join(c.p.Slot("acc2"), "config.toml")
	raw := "model = \"old\" # keep\nservice_tier = \"priority\"\n[plugins]\nx = true\n"
	Write(t, a, raw)
	Write(t, b, `model="new"`)
	body := M{"slots": []string{"acc1", "acc2", "acc3", "acc1"}, "changes": M{"model": "new", "service_tier": ""}}
	items := c.post(path+"/preview", body)["items"].([]any)
	Equal(t, len(items), 3)
	Equal(t, wire.Obj(items[0])["revision"], wire.Hash(raw))
	Equal(t, wire.Obj(items[1])["changed"], false)
	Equal(t, wire.Obj(items[1])["diffs"], []any{})
	Equal(t, Text(t, a), raw)
	Equal(t, paths.Exists(c.p.Manager), false)
	Write(t, a, raw+"# concurrent edit")
	rev := M{}
	for _, v := range items {
		m := wire.Obj(v)
		rev[wire.Str(m["slot"])] = m["revision"]
	}
	body["revisions"] = rev
	applied := c.post(path, body)
	Equal(t, len(applied["updated"].([]any)), 1)
	for i, status := range []string{"changed", "unchanged", "created"} {
		Equal(t, wire.Obj(items[i])["status"], status)
		if i == 0 {
			status = "failed"
		}
		Equal(t, wire.Obj(applied["items"].([]any)[i])["status"], status)
	}
	Equal(t, wire.Obj(applied["failed"].([]any)[0])["slot"], "acc1")
	Equal(t, Text(t, filepath.Join(c.p.Slot("acc3"), "config.toml")), "model = \"new\"\n")
	for _, invalid := range []any{nil, []any{}, "bad"} {
		body["revisions"] = invalid
		c.call("POST", path, body, 400)
	}
	body["revisions"] = M{"acc1": nil}
	failed := c.call("POST", path, body, 400)
	Equal(t, len(failed["failed"].([]any)), 3)
}

func TestBatchInvalidAndLinks(t *testing.T) {
	c := setup(t)
	path := "config/batch-quick"
	for _, slots := range []any{nil, []string{}, "acc1", []bool{true}, []string{"acc1", "../bad"}, []string{"default"}} {
		c.call("POST", path, M{"slots": slots, "changes": M{"model": "new"}}, 400)
	}
	for _, invalid := range []any{M{}, nil, []any{}, M{"other": "x"}, M{"model": false}, M{"model": "a\nb"}} {
		c.call("POST", path, M{"slots": []string{"acc1"}, "changes": invalid}, 400)
	}
	a := filepath.Join(c.p.Slot("acc1"), "config.toml")
	Write(t, a, "[invalid")
	Link(t, a, filepath.Join(c.p.Slot("acc2"), "config.toml"))
	Link(t, c.p.Slot("acc1"), c.p.Slot("alias"))
	body := M{"slots": strings.Fields("acc1 acc2 alias missing acc3"), "changes": M{"model": nil}}
	items := c.post(path+"/preview", body)["items"].([]any)
	for i, v := range items {
		Equal(t, wire.Obj(v)["ok"], i == 4)
		Equal(t, wire.Obj(v)["diffs"], []any{})
	}
	Equal(t, paths.Exists(c.p.Manager), false)
	body["changes"] = M{"model": "x"}
	data := c.post(path, body)
	Equal(t, data["ok"], false)
	Equal(t, len(data["failed"].([]any)), 4)
	Equal(t, Text(t, a), "[invalid")
}

func TestAutoBalanceAPI(t *testing.T) {
	c := setup(t)
	path := "auto-balance"
	defaults := c.get(path)
	Equal(t, defaults["enabled"], false)
	Equal(t, defaults["intervalSec"], 300.0)
	Equal(t, c.get("overview")["autoBalance"], defaults)
	for _, bad := range []M{{"runNow": 1}, {"enabled": "false"}, {"intervalSec": 3601}, {"mode": "bad"}} {
		c.call("PUT", path, bad, 400)
	}
	c.send(request("PUT", "/api/auto-balance", `{"intervalSec":60.0}`), 400)
	status := c.call("PUT", path, M{"enabled": true, "mode": "weeklyReset", "runNow": true}, 200)
	Equal(t, status["lastChanged"], true)
	Equal(t, status["lastOrder"], []any{"acc3", "acc1", "acc2"})
	Equal(t, c.get(path), status)
	Equal(t, c.get("overview")["autoBalance"], status)
	c.call("PUT", path, M{"enabled": false}, 200)
	result := c.post(path+"/run", nil)
	Equal(t, result["enabled"], false)
	Equal(t, result["lastChanged"], false)
	Equal(t, strings.Count(Text(t, filepath.Join(c.p.Slot("acc2"), "calls")), "account/read"), 3)
}

func TestCacheAndAutomaticRefresh(t *testing.T) {
	c := setup(t)
	d := c.get("overview")
	Equal(t, d["version"], "codex-cli 0.177.3")
	Equal(t, wire.Obj(wire.Obj(d["slots"].([]any)[0])["config"])["raw"], nil)
	c.get("overview?refresh=0")
	b := c.p.Slot("acc2")
	calls := func() int { return strings.Count(Text(t, filepath.Join(b, "calls")), "account/read") }
	Equal(t, calls(), 1)
	path := "slots/acc2/refresh"
	c.call("POST", path, M{"automatic": 1}, 400)
	Write(t, filepath.Join(b, "no-limits"), "")
	stale := c.post(path, nil)
	Equal(t, stale["stale"], true)
	Equal(t, c.post(path, M{"automatic": true}), stale)
	Equal(t, calls(), 2)
	c.post(path, nil)
	Equal(t, calls(), 3)
}

func TestLoginSessionAndLogout(t *testing.T) {
	c := setup(t)
	b := c.p.Slot("acc2")
	pending := filepath.Join(b, "pending")
	Write(t, pending, "")
	path := "slots/acc2/"
	start := c.post(path+"login/start", M{"mode": "chatgptDeviceCode"})
	sid := "login-sessions/" + wire.Str(start["sessionId"])
	Equal(t, c.get(sid)["status"], "pending")
	c.call("POST", path+"logout", nil, 409)
	c.call("POST", path+"rename", M{"newSlot": "new"}, 409)
	c.call("DELETE", "slots/acc2", M{"confirmSlot": "acc2"}, 409)
	Equal(t, c.post(sid+"/cancel", nil)["status"], "canceled")
	Must(t, os.Remove(pending))
	start = c.post(path+"login/start", nil)
	sid = "login-sessions/" + wire.Str(start["sessionId"])
	for range 150 {
		if c.get(sid)["status"] != "pending" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	Equal(t, c.get(sid)["status"], "completed")
	c.post(path+"logout", nil)
	Equal(t, c.post(path+"refresh", nil)["loggedIn"], false)
	c.call("GET", "login-sessions/missing", nil, 404)
}

func TestPrimaryAndAliasGuards(t *testing.T) {
	c := setup(t)
	Link(t, c.p.Slot("acc1"), c.p.Slot("alias"))
	Link(t, c.p.Slot("acc2"), c.p.Slot("link"))
	c.call("PUT", "priority", M{"slots": []string{"alias", "acc2"}}, 200)
	item := wire.Obj(c.get("overview?refresh=1")["slots"].([]any)[0])
	Equal(t, item["protected"], true)
	Equal(t, item["canonical"], "acc1")
	Equal(t, item["loggedIn"], true)
	for _, name := range []string{"acc1", "alias", "link"} {
		base := "slots/" + name
		c.call("POST", "slots", M{"slot": name}, 403)
		c.call("DELETE", base, M{"confirmSlot": name, "autoLogout": true}, 403)
		c.call("POST", base+"/rename", M{"newSlot": "next"}, 403)
		c.call("POST", base+"/activate-default", nil, 403)
		if name != "acc1" {
			for _, action := range []string{"login/start", "logout"} {
				msg := c.call("POST", base+"/"+action, nil, 403)
				Equal(t, strings.Contains(wire.Str(msg["error"]), "acc1"), true)
			}
		}
	}
	c.post("slots/acc1/logout", nil)
	Equal(t, c.post("slots/acc1/refresh", nil)["loggedIn"], false)
}

func TestRenameDeleteValidation(t *testing.T) {
	c := setup(t)
	path := "slots/acc2"
	for _, v := range []any{nil, "", "acc1", "auto", "default", "acc2", "acc3", ".x", "../x", "a b", "a\n", strings.Repeat("x", 249), false, []any{}} {
		c.call("POST", path+"/rename", M{"newSlot": v}, 400)
	}
	for _, b := range []M{
		{},
		{"confirmSlot": "acc3"},
		{"confirmSlot": "acc2 "},
		{"confirmSlot": "acc2", "deleteBackups": "true"},
		{"confirmSlot": "acc2", "autoLogout": 1},
	} {
		c.call("DELETE", path, b, 400)
	}
	c.call("DELETE", path+"/config", M{"confirmSlot": "acc2"}, 404)
	c.call("POST", "slots/missing/rename", M{"newSlot": "test"}, 404)
	result := c.post(path+"/rename", M{"newSlot": "demo"})
	Equal(t, result["oldSlot"], "acc2")
	Equal(t, result["warnings"], []any{})
	deleted := c.call("DELETE", "slots/demo", M{"confirmSlot": "demo", "deleteBackups": true}, 200)
	Equal(t, deleted["deleted"], true)
}

func TestActivateValidation(t *testing.T) {
	c := setup(t)
	path := "slots/acc2/activate-default"
	c.call("POST", "slots/missing/activate-default", nil, 404)
	msg := c.call("POST", path, nil, 400)
	Equal(t, strings.Contains(wire.Str(msg["error"]), "请先登录"), true)
	for _, bad := range []M{
		{"mode": nil},
		{"mode": []string{}},
		{"mode": "move"},
		{"restartDaemon": 0},
		{"restartDaemon": "true"},
		{"restartDaemon": nil},
	} {
		c.call("POST", path, bad, 400)
	}
	a, b := c.p.Slot("acc1"), c.p.Slot("acc2")
	tk := filepath.Join(b, "auth.json")
	Empty(t, tk, 0)
	Must(t, os.Remove(a))
	c.call("POST", path, nil, 404)
	Link(t, b, a)
	c.call("POST", path, nil, 403)
	for _, name := range []string{"acc1", "acc2"} {
		for _, action := range []string{"login/start", "logout"} {
			c.call("POST", "slots/"+name+"/"+action, nil, 403)
		}
	}
}

func TestActivateBackupPrivacyAndRestart(t *testing.T) {
	c := setup(t)
	a, b := c.p.Slot("acc1"), c.p.Slot("acc2")
	path := "slots/acc2/activate-default"
	Empty(t, filepath.Join(a, "auth.json"), 5)
	Empty(t, filepath.Join(b, "auth.json"), 9)
	result := c.post(path, nil)
	Equal(t, result, M{"ok": true, "slot": "acc2", "primary": "acc1", "mode": "swap", "daemonNote": nil, "daemonRestarted": false})
	backups, e := os.ReadDir(filepath.Join(c.p.Manager, "auth-backups"))
	Must(t, e)
	Equal(t, len(backups), 1)
	name := backups[0].Name()
	Equal(t, strings.HasSuffix(name, "_acc1.auth.bak"), true)
	for _, url := range []string{"/auth-backups/", "/api/auth-backups/", "/api/slots/acc1/config/", "/js/../../auth-backups/"} {
		c.send(request("GET", url+name, ""), 404)
	}
	c.call("POST", "slots/acc1/config/restore", M{"filename": name}, 400)
	for _, url := range []string{"overview", "slots/acc1/config", "slots/acc2/config"} {
		d, _ := json.Marshal(c.get(url))
		Equal(t, strings.Contains(string(d), name), false)
	}
	Write(t, filepath.Join(a, "test-daemon"), "")
	body := M{"mode": "copy", "restartDaemon": true}
	Equal(t, c.post(path, body)["daemonRestarted"], true)
	Write(t, filepath.Join(a, "daemon-error"), "")
	result = c.post(path, body)
	Equal(t, result["daemonRestarted"], false)
	Equal(t, result["daemonNote"] != nil, true)
}

func TestQuickEditsFollowRequestOrder(t *testing.T) {
	c := setup(t)
	body := `{"slots":["acc1"],"changes":{"service_tier":"priority","model":"demo","cli_auth_credentials_store":"file"}}`
	w := c.send(request("POST", "/api/config/batch-quick/preview", body), 200)
	var response struct {
		Items []struct{ Diffs []struct{ Key string } }
	}
	Must(t, json.Unmarshal(w.Body.Bytes(), &response))
	var keys []string
	for _, diff := range response.Items[0].Diffs {
		keys = append(keys, diff.Key)
	}
	Equal(t, keys, []string{"service_tier", "model", "cli_auth_credentials_store"})
	c.send(request("POST", "/api/config/batch-quick", body), 200)
	Equal(t, Text(t, filepath.Join(c.p.Slot("acc1"), "config.toml")), `service_tier = "priority"
model = "demo"
cli_auth_credentials_store = "file"
`)
}

func TestAccountAgeHTTP(t *testing.T) {
	c := setup(t)
	const path = "slots/acc2/account-age"
	valid := M{"startDate": "2024-02-29"}
	for _, bad := range []any{nil, M{}, M{"startDate": nil}, M{"startDate": 123}, M{"startDate": "", "extra": true}} {
		c.call("PUT", path, bad, 400)
	}
	for _, date := range []string{"2019-12-31", "2026-02-30", "2024-2-01", "2024-01-01 ", "2024-01-01T00:00:00Z",
		time.Now().AddDate(0, 0, 1).Format(time.DateOnly)} {
		c.call("PUT", path, M{"startDate": date}, 400)
	}
	for _, header := range []string{"Host", "Origin", "Content-Type", "Length"} {
		r := request("PUT", "/api/"+path, `{"startDate":"2024-02-29"}`)
		status := 403
		switch header {
		case "Host":
			r.Host = "example.invalid"
		case "Origin":
			r.Header.Del("Origin")
		case "Content-Type":
			r.Header.Set(header, "text/plain")
			status = 400
		case "Length":
			r.ContentLength = server.MaxBody + 1
			status = 400
		}
		c.send(r, status)
	}
	c.call("PUT", "slots/missing/account-age", valid, 400)
	c.call("POST", path, valid, 404)
	got := c.call("PUT", path, valid, 200)
	Equal(t, got["source"], "manual")
	Equal(t, got["estimated"], false)
	Equal(t, got["startDate"], valid["startDate"])
	Equal(t, got["manualStartDate"], valid["startDate"])
	Equal(t, got["canEdit"], true)
	Equal(t, wire.Num(got["firstSeenAt"]) > 0, true)
	for _, item := range c.get("overview")["slots"].([]any) {
		Equal(t, wire.Obj(item)["accountAge"], got)
	}
	reset := c.call("PUT", path, M{"startDate": ""}, 200)
	Equal(t, reset["manualStartDate"], "")
	Equal(t, reset["source"], "firstSeen")
	Equal(t, reset["estimated"], true)
	Equal(t, reset["days"], 0.0)
	Equal(t, reset["firstSeenAt"], got["firstSeenAt"])
	Equal(t, c.post("slots/acc2/refresh", nil)["accountAge"], reset)
	c.post("slots/acc2/logout", nil)
	Equal(t, c.post("slots/acc2/refresh", nil)["accountAge"], nil)
	rejected := c.call("PUT", path, valid, 409)
	Equal(t, strings.Contains(wire.Str(rejected["error"]), "未登录"), true)
	Link(t, c.p.Slot("acc1"), c.p.Slot("alias"))
	c.call("PUT", "slots/alias/account-age", valid, 400)
}

func TestAccountAgeSuccessfulLoginOnly(t *testing.T) {
	c := setup(t)
	login := func(want string) {
		t.Helper()
		start := c.post("slots/acc1/login/start", nil)
		for range 150 {
			session := c.get("login-sessions/" + wire.Str(start["sessionId"]))
			if session["status"] != "pending" {
				Equal(t, session["status"], want)
				Equal(t, session["warning"], nil)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("login timed out")
	}
	file := filepath.Join(c.p.ManagerConfig(), "account_ages.json")
	fail := filepath.Join(c.p.Slot("acc1"), "login-error")
	Write(t, fail, "")
	login("failed")
	Equal(t, paths.Exists(file), false)
	Must(t, os.Remove(fail))
	login("completed")
	Equal(t, strings.Contains(Text(t, file), `"loggedInAt":`), true)
	age := wire.Obj(c.post("slots/acc1/refresh", nil)["accountAge"])
	Equal(t, age["source"], "login")
	Equal(t, age["estimated"], false)
	Equal(t, wire.Num(age["firstSeenAt"]) > 0, true)
	c.post("slots/acc1/logout", nil)
	Equal(t, c.post("slots/acc1/refresh", nil)["accountAge"], nil)
	login("completed")
	Equal(t, c.post("slots/acc1/refresh", nil)["accountAge"], age)
}

func TestAccountNameHTTP(t *testing.T) {
	c := setup(t)
	const path = "slots/acc2/account-name"
	// The fixture returns the same email and workspace across all three slots.
	overview := c.get("overview")
	slot := wire.Obj(overview["slots"].([]any)[0])
	ref := wire.Str(slot["accountRef"])
	Equal(t, len(ref), 16)
	Equal(t, slot["accountName"] != "acc1", true)
	for _, bad := range []M{
		{}, {"accountName": "missing ref"}, {"accountRef": ref, "accountName": true},
		{"accountRef": ref, "accountName": "x\ny"},
		{"accountRef": ref, "accountName": strings.Repeat("名", 249)},
		{"accountRef": ref, "accountName": "x", "slot": "acc1"},
	} {
		c.call("PUT", path, bad, 400)
	}
	req := request("PUT", "/api/"+path, "{}")
	req.Header.Del("Origin")
	c.send(req, 403)
	body := M{"accountRef": ref, "accountName": "工作 <一>"}
	c.call("PUT", path, M{"accountRef": "stale", "accountName": "x"}, 409)
	got := c.call("PUT", path, body, 200)
	Equal(t, got["accountName"], body["accountName"])
	for _, raw := range c.get("overview")["slots"].([]any) {
		s := wire.Obj(raw)
		Equal(t, s["accountName"], body["accountName"])
		Equal(t, s["accountRef"], ref)
	}
	Equal(t, c.post("slots/acc1/refresh", nil)["accountName"], body["accountName"])
	names := Text(t, filepath.Join(c.p.ManagerConfig(), "account_names.json"))
	Equal(t, strings.Contains(names, "example.invalid"), false)
	c.call("PUT", path, M{"accountRef": "stale", "accountName": ""}, 409)
	c.call("PUT", path, M{"accountRef": ref, "accountName": ""}, 200)
	Equal(t, c.post("slots/acc1/refresh", nil)["accountName"], nil)
	c.post("slots/acc2/logout", nil)
	c.call("PUT", path, body, 409)
	Equal(t, c.post("slots/acc2/refresh", nil)["accountName"], nil)
}

func TestAutoNumberedSlotHTTP(t *testing.T) {
	c := setup(t)
	first := c.post("slots", M{"model": "demo", "effort": "max"})
	Equal(t, first["slot"], "acc4")
	second := c.post("slots", M{"slot": "  ", "model": "demo", "effort": "max"})
	Equal(t, second["slot"], "acc5")
}

func TestRoutingLeaseWithoutProbesAndVersionConflicts(t *testing.T) {
	c := setup(t)
	state := c.get("routing/state")
	version := state["routingVersion"]
	Equal(t, len(wire.Str(version)), 64)
	key := paths.Key(c.p.Slot("acc2"))
	file := filepath.Join(c.h.Service.State.Leases, fmt.Sprintf("%s.%d.http.lease", key, os.Getpid()))
	lease, e := lock.Acquire(file, false)
	Must(t, e)
	defer lease.Close()
	_, e = lease.WriteString(`{"mode":"ro","cwd":"/example","slot":"acc2"}`)
	Must(t, e)
	state = c.get("routing/state")
	Equal(t, state["routingVersion"], version)
	Equal(t, state["activeLeaseTotal"], 1.0)
	Equal(t, state["unknownLeaseTotal"], 0.0)
	Equal(t, state["leaseDiagnostics"], M{"active": 1.0, "unknown": 0.0, "expired": 0.0})
	for _, v := range state["slots"].([]any) {
		item := wire.Obj(v)
		Equal(t, item["home"], nil)
		Equal(t, item["account"], nil)
		if item["slot"] == "acc2" {
			Equal(t, item["leaseStatus"], "active")
			Equal(t, wire.Obj(item["activeLeases"].([]any)[0])["mode"], "ro")
		}
	}
	for _, action := range []string{"login/start", "logout"} {
		c.call("POST", "slots/acc2/"+action, nil, 409)
	}
	for _, slot := range []string{"acc1", "acc2", "acc3"} {
		Equal(t, paths.Exists(filepath.Join(c.p.Slot(slot), "calls")), false)
	}
	c.post("slots/acc2/pin", M{"expectedRoutingVersion": version})
	next := c.get("routing/state")
	Equal(t, next["routingVersion"] != version, true)
	Equal(t, next["preferred"], "acc2")
	Equal(t, next["effectivePreferred"], nil)
	Equal(t, next["preferredUnavailableReason"], "unknown")
	for method, url := range map[string]string{"PUT": "priority", "POST": "routing/auto"} {
		c.call(method, url, M{"slots": []string{"acc1"}, "expectedRoutingVersion": version}, 409)
	}
	for _, url := range []string{"slots/acc1/pin", "auto-balance/run", "slots/acc1/disable", "slots/acc1/cooldown/clear"} {
		c.call("POST", url, M{"expectedRoutingVersion": version}, 409)
	}
	c.call("PUT", "auto-balance", M{"enabled": true, "expectedRoutingVersion": version}, 409)
	Equal(t, c.get("auto-balance")["enabled"], false)
	d := c.get("overview")
	Equal(t, d["routingVersion"], next["routingVersion"])
	Equal(t, d["effectivePreferred"], "acc2")
	Equal(t, c.get("routing/state")["effectivePreferred"], "acc2")
	Equal(t, wire.Obj(d["slots"].([]any)[0])["availability"], "ready")
	Write(t, filepath.Join(c.h.Service.State.Cooldowns, "acc2"), "9999999999\n123\n")
	cd := c.get("routing/state")
	Equal(t, cd["routingVersion"] != next["routingVersion"], true)
	Equal(t, cd["preferredUnavailableReason"], "cooling")
	Equal(t, cd["effectivePreferred"], nil)
}

func TestIdentityBindingAndBrokenMetadata(t *testing.T) {
	c := setup(t)
	slot := "slots/acc2"
	home := c.p.Slot("acc2")
	Empty(t, filepath.Join(home, "auth.json"), 10)
	ref := c.post(slot+"/refresh", nil)["accountRef"]
	for _, action := range []string{"activate-default", "logout"} {
		c.call("POST", slot+"/"+action, M{"expectedAccountRef": "stale"}, 409)
	}
	c.call("POST", slot+"/activate-default", M{"expectedAccountRef": ref, "expectedTargetAccountRef": "stale"}, 409)
	c.call("DELETE", slot, M{"confirmSlot": "acc2", "autoLogout": true, "expectedAccountRef": "stale"}, 409)
	c.call("PUT", slot+"/account-age", M{"startDate": "", "expectedAccountRef": "stale"}, 409)
	Equal(t, paths.Exists(filepath.Join(home, "logged-out")), false)
	Equal(t, paths.Exists(filepath.Join(c.p.Slot("acc1"), "auth.json")), false)
	c.call("PUT", slot+"/account-age", M{"startDate": "2024-01-01", "expectedAccountRef": ref}, 200)
	Write(t, filepath.Join(home, "logged-out"), "")
	c.call("POST", slot+"/logout", M{"expectedAccountRef": ref}, 409)
	Must(t, os.Remove(filepath.Join(home, "logged-out")))
	Must(t, paths.Private(c.p.Manager))
	Write(t, filepath.Join(c.p.Manager, "switch_journal.json"), "{")
	c.call("PUT", slot+"/account-age", M{"startDate": ""}, 409)
	c.call("PUT", slot+"/account-name", M{"accountName": "x", "accountRef": ref}, 409)
}

func TestNoOpBatchDoesNotCreateConfig(t *testing.T) {
	c := setup(t)
	body := M{"changes": M{"model": nil}, "slots": []string{"acc2"}}
	for _, suffix := range []string{"/preview", ""} {
		result := c.post("config/batch-quick"+suffix, body)
		Equal(t, wire.Obj(result["items"].([]any)[0])["status"], "unchanged")
		if suffix == "" {
			Equal(t, result["updated"], []any{})
		}
	}
	Equal(t, paths.Exists(filepath.Join(c.p.Slot("acc2"), "config.toml")), false)
}

func TestQuotaAlertsAndDispatchRoutes(t *testing.T) {
	c := setup(t)
	Equal(t, c.get("alerts")["browserNotify"], false)
	Equal(t, c.call("PUT", "alerts", M{"weeklyWarn": 31}, 200)["weeklyWarn"], 31.0)
	Equal(t, c.get("alerts")["weeklyWarn"], 31.0)
	c.call("PUT", "alerts", M{"weeklyCrit": 32}, 400)
	c.call("PUT", "alerts", M{"etaWarnMinutes": 1.1}, 400)
	c.call("POST", "alerts", nil, 404)
	r := request("PUT", "/api/alerts", "{}")
	r.Header.Del("Origin")
	c.send(r, 403)
	r = request("PUT", "/api/alerts", "{}")
	r.ContentLength = server.MaxBody + 1
	c.send(r, 400)
	for _, path := range []string{"alerts", "slots/acc1/quota-history", "maintenance/dispatch-logs"} {
		r = request("GET", "/api/"+path, "")
		r.Header.Set("Origin", "https://other.invalid")
		c.send(r, 403)
	}
	const history = "slots/acc1/quota-history"
	Equal(t, c.get(history)["range"], "7d")
	for _, key := range []string{"24h", "7d", "30d"} {
		d := c.get(history + "?range=" + key)
		Equal(t, d["range"], key)
		Equal(t, d["slot"], "acc1")
		Equal(t, d["samples"] != nil, true)
		Equal(t, d["accountRef"], nil)
		Equal(t, d["account"], nil)
	}
	c.call("GET", history+"?range=all", nil, 400)
	c.call("GET", history+"?range=24h&range=7d", nil, 400)
	c.call("POST", history, nil, 404)
	Equal(t, c.get("maintenance/dispatch-logs"), M{"logs": []any{}, "cooldowns": []any{}, "warning": nil})
	c.call("PUT", "maintenance/dispatch-logs", M{}, 404)
}

func TestSessionsAPI(t *testing.T) {
	c := setup(t)
	base := "slots/acc2/sessions/" + TestThreadID
	page := c.get("sessions?slot=acc2&archived=1&q=hi&limit=1&cursor=prev")
	Equal(t, page["nextCursor"], "more +/")
	Equal(t, wire.Obj(page["items"].([]any)[0])["archived"], true)
	Equal(t, len(c.get("sessions")["items"].([]any)), 3)
	Equal(t, wire.Obj(c.get(base)["thread"])["turns"], nil)
	Equal(t, len(wire.Obj(c.get(base + "?includeTurns=1")["thread"])["turns"].([]any)), 20)
	for _, bad := range []string{"sessions?slot=..", "sessions?limit=0", "sessions?limit=101", "sessions?archived=true", "sessions?slot=acc1&slot=acc2", "sessions?cursor=bad", base + "?includeTurns=2", base + "x"} {
		c.call("GET", bad, nil, 400)
	}
	c.call("PUT", base+"/name", M{"name": 4}, 400)
	c.call("PUT", base+"/name", M{"name": " ok "}, 200)
	c.post(base+"/archive", nil)
	c.post(base+"/unarchive", nil)
	c.call("DELETE", base, nil, 200)
	r := request("DELETE", "/api/"+base, "")
	r.Header.Del("Origin")
	c.send(r, 403)
	Write(t, filepath.Join(c.h.Service.State.Leases, "acc2.lease"), "")
	c.call("DELETE", base, nil, 409)
}
