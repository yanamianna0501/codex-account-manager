// Package server exposes only a same-origin loopback HTTP interface.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yanamianna0501/codex-account-manager/internal/dispatch"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/rpc"
	"github.com/yanamianna0501/codex-account-manager/internal/service"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

type M = wire.Object

const MaxBody = 2 << 20

type Handler struct {
	Service *service.Service
	Static  fs.FS
	Port    int
}

func Listen(host string, port int) (net.Listener, error) {
	if host != "127.0.0.1" {
		return nil, wire.Bad("仅支持绑定 127.0.0.1")
	}
	return net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
}

func (h Handler) authorize(r *http.Request) error {
	suffix := ""
	if h.Port != 80 {
		suffix = ":" + strconv.Itoa(h.Port)
	}
	host := strings.ToLower(r.Host)
	if host != "127.0.0.1"+suffix && host != "localhost"+suffix || len(r.Header.Values("Host")) > 0 || r.URL.IsAbs() {
		return wire.Deny("仅允许本机访问，Host 无效")
	}
	origins := r.Header.Values("Origin")
	if (r.Method != "HEAD" && r.Method != "GET" || len(origins) > 0) && (len(origins) != 1 || origins[0] != "http://"+host) {
		return wire.Deny("拒绝跨站请求，Origin 无效")
	}
	for _, v := range r.Header.Values("Sec-Fetch-Site") {
		if v == "cross-site" || v == "same-site" {
			return wire.Deny("拒绝跨站请求")
		}
	}
	return nil
}

func readBody(r *http.Request) (M, error) {
	if len(r.TransferEncoding) > 0 || len(r.Header.Values("Content-Length")) > 1 {
		return nil, wire.Bad("无效请求长度")
	}
	if r.ContentLength < 0 || r.ContentLength > MaxBody {
		return nil, wire.Bad("请求过大，最多 2 MiB")
	}
	if r.ContentLength == 0 {
		return M{}, nil
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		return nil, wire.Bad("请使用 JSON 请求")
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if e != nil || len(raw) > MaxBody || !utf8.Valid(raw) {
		return nil, wire.Bad("无效请求长度")
	}
	var data any
	if e = wire.Decode(bytes.NewReader(raw), &data); e != nil {
		return nil, e
	}
	body := wire.Obj(data)
	if body == nil {
		return nil, wire.Bad("需要 JSON 对象")
	}
	wire.OrderField(body, "changes", raw)
	return body, nil
}

func send(w http.ResponseWriter, r *http.Request, status int, content string, data []byte) {
	hdr := w.Header()
	hdr.Set("Content-Type", content+"; charset=utf-8")
	hdr.Set("Content-Length", strconv.Itoa(len(data)))
	hdr.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("Cross-Origin-Resource-Policy", "same-origin")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if content == "image/svg+xml" && strings.HasPrefix(r.URL.Path, "/api/degradation/artifacts/") {
		hdr.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		hdr.Set("Cache-Control", "private, max-age=3600")
	}
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		w.Write(data)
	}
}

var asset = regexp.MustCompile(`^/(index\.html|styles\.css|mark\.svg|js/[a-z0-9_-]+\.js)$`)
var types = map[string]string{".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".html": "text/html"}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	result, status, e := h.route(w, r)
	if e != nil {
		code, msg := wire.Public(e)
		status = code
		result = M{"error": msg}
		var public *wire.Error
		if errors.As(e, &public) {
			maps.Copy(result, public.Details)
		}
	}
	if status == 0 {
		return
	}
	if result == nil {
		result = M{"ok": true}
	}
	data, e := json.Marshal(result)
	if e != nil {
		status = 500
		data = []byte(`{"error":"内部错误，请检查本地服务"}`)
	}
	send(w, r, status, "application/json", data)
}

func (h Handler) route(w http.ResponseWriter, r *http.Request) (M, int, error) {
	if e := h.authorize(r); e != nil {
		return nil, 0, e
	}
	method, url := r.Method, r.URL.Path
	if method == "HEAD" {
		method = "GET"
	}
	if !strings.HasPrefix(url, "/api/") {
		if url == "/" {
			url = "/index.html"
		}
		if method != "GET" || !asset.MatchString(url) {
			return nil, 0, os.ErrNotExist
		}
		raw, e := fs.ReadFile(h.Static, "static"+url)
		if e != nil {
			return nil, 0, e
		}
		send(w, r, 200, types[path.Ext(url)], raw)
		return nil, 0, nil
	}
	if id, ok := strings.CutPrefix(url, "/api/degradation/artifacts/"); ok && method == "GET" {
		raw, e := h.Service.PelicanArtifact(id)
		if e != nil {
			return nil, 0, e
		}
		send(w, r, 200, "image/svg+xml", raw)
		return nil, 0, nil
	}
	body := M{}
	var e error
	if method != "GET" {
		body, e = readBody(r)
		if e != nil {
			return nil, 0, e
		}
	}
	if url == "/api/sessions" || strings.HasPrefix(url, "/api/slots/") && strings.Contains(url, "/sessions/") {
		result, err := h.sessions(method, url, r.URL.RawQuery, body)
		return result, 200, err
	}
	refresh := r.URL.Query()["refresh"]
	if method == "GET" && strings.HasSuffix(url, "/quota-history") {
		if len(r.URL.Query()["range"]) > 1 {
			return nil, 0, wire.Bad("只能选择一个时间范围")
		}
		body["range"] = r.URL.Query().Get("range")
	}
	if method == "GET" && url == "/api/maintenance/switch-journal" {
		if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
			body["limit"] = limit
		}
	}
	result, e := h.api(method, url, body, len(refresh) == 1 && refresh[0] == "1")
	if e == nil && url == "/api/config/batch-quick" && len(result["failed"].([]M)) == len(result["items"].([]M)) {
		return result, 400, nil
	}
	return result, 200, e
}

func flag(m M, k string, def bool) (bool, error) {
	if v, ok := m[k]; ok {
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return false, wire.Bad("开关参数应为布尔值")
	}
	return def, nil
}

func value(m M, k, def string) string {
	if v, ok := m[k]; ok {
		return wire.Str(v)
	}
	return def
}

var degradationJob = regexp.MustCompile(`^/api/degradation/jobs/([a-f0-9]{32})(/cancel)?$`)

var session = regexp.MustCompile(`^/api/login-sessions/([\w-]+)(/cancel)?$`)

func (h Handler) api(method, url string, b M, refresh bool) (M, error) {
	svc := h.Service
	st := svc.State
	version := wire.Str(b["expectedRoutingVersion"])
	if _, ok := b["expectedRoutingVersion"]; ok && version == "" {
		return nil, wire.Conflict("调度版本无效，请刷新后重试")
	}
	switch method + " " + url {
	case "GET /api/health":
		return M{"ok": true, "service": "codex-account-manager", "pid": os.Getpid()}, nil
	case "GET /api/routing/state":
		return svc.RoutingState()
	case "GET /api/overview":
		return svc.Overview(refresh, "", false)
	case "GET /api/maintenance/degradation":
		return svc.Degradation("")
	case "GET /api/degradation/pelican":
		return svc.Pelicans()
	case "GET /api/degradation/settings":
		return svc.DegradationSettings(nil)
	case "PUT /api/degradation/settings":
		return svc.DegradationSettings(b)
	case "POST /api/degradation/disable-batch":
		raw, _ := b["slots"].([]any)
		if len(raw) > 100 {
			return nil, wire.Bad("一次最多禁用 100 个槽位")
		}
		if _, ok := b["disabled"]; ok {
			return nil, wire.Bad("此接口仅支持禁用，请勿传入 disabled")
		}
		list, e := dispatch.Names(raw)
		if e != nil {
			return nil, e
		}
		return st.DisableSlots(list, version)
	case "POST /api/degradation/batch":
		return svc.StartCanary("", b)
	case "GET /api/alerts":
		return svc.Alerts(), nil
	case "PUT /api/alerts":
		return svc.UpdateAlerts(b)
	case "GET /api/maintenance/dispatch-logs":
		return st.DispatchLogsReport(), nil
	case "GET /api/auto-balance":
		return svc.Balance(), nil
	case "GET /api/maintenance/auto-balance-history":
		return svc.BalanceHistory(), nil
	case "GET /api/maintenance/orphans":
		return svc.Orphans()
	case "POST /api/maintenance/orphans/delete":
		refs := []string{}
		raw, ok := b["accountRefs"].([]any)
		if !ok {
			return nil, wire.Bad("accountRefs 应为数组")
		}
		for _, item := range raw {
			if _, ok := item.(string); !ok {
				return nil, wire.Bad("accountRefs 参数类型无效")
			}
			refs = append(refs, wire.Str(item))
		}
		return svc.DeleteOrphanRecords(refs)
	case "GET /api/maintenance/switch-journal":
		limit, _ := b["limit"].(int)
		return svc.SwitchJournal(limit)
	case "GET /api/maintenance/leases":
		return st.LeaseReport()
	case "POST /api/maintenance/leases/cleanup":
		dry, e := flag(b, "dryRun", true)
		if e != nil {
			return nil, e
		}
		return st.CleanupExpiredLeases(dry)
	case "PUT /api/auto-balance":
		now, e := flag(b, "runNow", false)
		if e != nil {
			return nil, e
		}
		delete(b, "runNow")
		delete(b, "expectedRoutingVersion")
		return svc.UpdateBalance(b, now, version)
	case "POST /api/auto-balance/run":
		return svc.RunBalance(version)
	case "POST /api/config/batch-quick/preview":
		return svc.Batch(b, true)
	case "POST /api/config/batch-quick":
		return svc.Batch(b, false)
	case "POST /api/slots":
		fast, e := flag(b, "fast", false)
		if e != nil {
			return nil, e
		}
		links, e := flag(b, "linkShared", true)
		if e != nil {
			return nil, e
		}
		return st.Init(wire.Str(b["slot"]), value(b, "model", "gpt-6.3-astra"), value(b, "effort", "max"), fast, links)
	case "PUT /api/priority":
		list, e := dispatch.Names(b["slots"])
		if e != nil {
			return nil, e
		}
		return nil, st.SavePriority(list, M{"routingVersion": version})
	case "POST /api/routing/auto":
		clear, e := flag(b, "clearCooldowns", true)
		if e != nil {
			return nil, e
		}
		return nil, st.Reset(clear, version)
	}
	if m := degradationJob.FindStringSubmatch(url); m != nil {
		if method == "GET" && m[2] == "" {
			return svc.CanaryJob(m[1], false)
		}
		if method == "POST" && m[2] != "" {
			return svc.CanaryJob(m[1], true)
		}
	}
	if m := session.FindStringSubmatch(url); m != nil {
		if method == "GET" && m[2] == "" {
			return svc.Logins.Get(m[1])
		}
		if method == "POST" && m[2] != "" {
			return svc.Logins.Cancel(m[1])
		}
	}
	rest, ok := strings.CutPrefix(url, "/api/slots/")
	if !ok || rest == "" {
		return nil, os.ErrNotExist
	}
	slot, action, slash := strings.Cut(rest, "/")
	if e := paths.Validate(slot); e != nil {
		return nil, e
	}
	var refs service.AccountRefs
	if method == "DELETE" && !slash || action == "account-age" || action == "account-name" || action == "account-meta" || action == "activate-default" || action == "logout" {
		keys := []string{"accountRef", "expectedAccountRef"}
		if action != "activate-default" && action != "account-name" {
			keys = append(keys, "expectedTargetAccountRef")
		}
		for _, key := range keys {
			if v, ok := b[key]; ok {
				ref := wire.Str(v)
				if ref == "" || refs.Source != "" && ref != refs.Source {
					return nil, wire.Conflict("账号标识无效，请刷新后重试")
				}
				refs.Source = ref
				delete(b, key)
			}
		}
		if v, ok := b["expectedTargetAccountRef"]; ok && action == "activate-default" {
			refs.Target = wire.Str(v)
			if refs.Target == "" {
				return nil, wire.Conflict("默认槽位标识无效，请刷新后重试")
			}
		}
	}
	if method == "DELETE" && !slash {
		backups, e := flag(b, "deleteBackups", false)
		if e != nil {
			return nil, e
		}
		logout, e := flag(b, "autoLogout", false)
		if e != nil {
			return nil, e
		}
		return svc.Delete(slot, wire.Str(b["confirmSlot"]), backups, logout, refs.Source)
	}
	switch method + " " + action {
	case "PUT account-name":
		name, ok := b["accountName"].(string)
		if !ok || refs.Source == "" || len(b) != 1 {
			return nil, wire.Bad("请提交账号显示名 accountName 和对应的 accountRef")
		}
		return svc.SetAccountName(slot, refs.Source, name)
	case "PUT account-meta":
		tags := []string{}
		if raw, ok := b["tags"].([]string); ok {
			tags = append(tags, raw...)
		} else if raw, ok := b["tags"].([]any); ok {
			for _, item := range raw {
				if _, ok := item.(string); !ok {
					return nil, wire.Bad("tags 参数类型无效")
				}
				tags = append(tags, wire.Str(item))
			}
		} else if b["tags"] != nil {
			return nil, wire.Bad("tags 参数类型无效")
		}
		note, ok := b["note"].(string)
		if !ok {
			return nil, wire.Bad("note 参数类型无效")
		}
		if refs.Source == "" || len(b) != 2 {
			return nil, wire.Bad("请提交 accountRef、tags 和 note")
		}
		return svc.SetAccountMeta(slot, refs.Source, tags, note)
	case "PUT account-age":
		date, ok := b["startDate"].(string)
		if !ok || len(b) != 1 {
			return nil, wire.Bad("请仅提交字符串格式的 startDate，留空恢复自动估算")
		}
		return svc.SetAccountAge(slot, date, refs.Source)
	case "POST rename":
		return svc.Rename(slot, wire.Str(b["newSlot"]))
	case "POST activate-default":
		restart, e := flag(b, "restartDaemon", false)
		if e != nil {
			return nil, e
		}
		return svc.Activate(slot, value(b, "mode", "swap"), restart, refs)
	case "POST login/start":
		return svc.Login(slot, value(b, "mode", "chatgpt"))
	case "POST logout":
		return nil, svc.Logout(slot, refs.Source)
	case "POST refresh":
		automatic, e := flag(b, "automatic", false)
		if e != nil {
			return nil, e
		}
		return svc.Overview(true, slot, automatic)
	case "POST pin":
		return nil, st.Pin(slot, version)
	case "POST enable", "POST disable":
		return st.SetDisabled(slot, action == "disable", version)
	case "POST cooldown/clear":
		return nil, st.Clear(slot, version)
	case "GET degradation":
		return svc.Degradation(slot)
	case "POST degradation/review":
		return svc.ReviewPelican(slot, b)
	case "POST degradation/probe":
		return svc.StartCanary(slot, b)
	case "GET quota-history":
		return svc.QuotaHistory(slot, wire.Str(b["range"]))
	case "GET config":
		return svc.ConfigOp(slot, "get", b)
	case "PUT config/quick", "PUT config/raw", "POST config/restore":
		return svc.ConfigOp(slot, strings.TrimPrefix(action, "config/"), b)
	}
	return nil, os.ErrNotExist
}

func (h Handler) sessions(method, path, rawQuery string, body M) (M, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, wire.Bad("查询参数无效")
	}
	for k, v := range q {
		if len(v) != 1 {
			return nil, wire.Bad("查询参数不能重复")
		}
		if (k == "archived" || k == "includeTurns") && v[0] != "0" && v[0] != "1" {
			return nil, wire.Bad("开关参数应为 0 或 1")
		}
	}
	svc := h.Service
	if path == "/api/sessions" {
		if method != "GET" {
			return nil, os.ErrNotExist
		}
		limit := 30
		if q.Has("limit") {
			limit, err = strconv.Atoi(q.Get("limit"))
			if err != nil || limit < 1 || limit > 100 {
				return nil, wire.Bad("每页对话数须为 1 至 100")
			}
		}
		return svc.Sessions(q.Get("slot"), q.Get("archived"), q.Get("q"), q.Get("cursor"), limit)
	}
	slot, rest, _ := strings.Cut(strings.TrimPrefix(path, "/api/slots/"), "/")
	if err := paths.Validate(slot); err != nil {
		return nil, err
	}
	target, ok := strings.CutPrefix(rest, "sessions/")
	if !ok {
		return nil, os.ErrNotExist
	}
	id, action, slash := strings.Cut(target, "/")
	id, err = rpc.ThreadID(id)
	if err != nil {
		return nil, err
	}
	switch {
	case method == "GET" && !slash:
		return svc.SessionDetail(slot, id, q.Get("includeTurns") == "1")
	case method == "DELETE" && !slash:
		return svc.DeleteSession(slot, id)
	case method == "PUT" && action == "name":
		name, ok := body["name"].(string)
		if !ok || len(body) != 1 {
			return nil, wire.Bad("请提交对话名称 name")
		}
		return svc.RenameSession(slot, id, name)
	case method == "POST" && action == "archive":
		return svc.ArchiveSession(slot, id)
	case method == "POST" && action == "unarchive":
		return svc.UnarchiveSession(slot, id)
	}
	return nil, os.ErrNotExist
}
