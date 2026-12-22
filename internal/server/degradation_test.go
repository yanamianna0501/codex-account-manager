package server_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func TestDegradationAPI(t *testing.T) {
	c := setup(t)
	const settings = "degradation/settings"
	const single = "slots/acc1/degradation"
	cfg := c.get(settings)
	Equal(t, cfg["auto_probe_enabled"], false)
	Equal(t, cfg["daily_budget"], float64(12))
	Equal(t, cfg["pelican_effort"], "medium")
	maintenance := c.get("maintenance/degradation")
	Equal(t, maintenance["budget_remaining"], float64(12))
	Equal(t, len(maintenance["slots"].([]any)), 3)
	Equal(t, maintenance["slots"].([]any)[0].(M)["next_probe_at"], float64(0))
	for _, invalid := range []any{"default", "minimal", "none", "HIGH", " low", nil, 1} {
		c.call("PUT", settings, M{"pelican_effort": invalid}, 400)
	}
	for _, input := range []M{{"max_concurrency": 4}, {"timeout_sec": 0}, {"daily_budget": -1}, {"min_baseline_samples": 1}, {"reasoning_drop_ratio": 1}, {"auto_probe_enabled": true}, {"high_risk_streak": 1}, {"per_slot_cooldown_sec": nil}, {"unknown": 0}} {
		c.call("PUT", settings, input, 400)
	}
	for _, target := range []string{single + "/probe", single + "/review", "degradation/batch", "degradation/jobs/00000000000000000000000000000000/cancel", settings} {
		method := "POST"
		if target == settings {
			method = "PUT"
		}
		r := request(method, "/api/"+target, "{}")
		r.Header.Del("Origin")
		c.send(r, 403)
		r.Header.Set("Origin", "https://invalid.test")
		c.send(r, 403)
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Sec-Fetch-Site", "same-site")
		c.send(r, 403)
	}
	c.call("PUT", settings, M{"daily_budget": 0}, 200)
	c.call("POST", single+"/probe", M{"command": "anything"}, 400)
	c.call("POST", single+"/probe", M{"task": "unknown"}, 400)
	c.call("POST", "degradation/batch", M{"mode": "other"}, 400)
	c.call("POST", "degradation/batch", M{"slots": []string{}}, 400)
	Equal(t, c.get(single)["summary"].(M)["status"], "insufficient")
	Equal(t, c.get("maintenance/degradation")["counts"].(M)["insufficient"], float64(3))
	for _, target := range []string{single + "/probe", "degradation/batch"} {
		for _, invalid := range []any{"minimal", "none", "HIGH", " low", nil, 1} {
			c.call("POST", target, M{"effort": invalid}, 400)
		}
		job := c.post(target, nil)
		Equal(t, job["task"], "pelican")
		Equal(t, job["effective_effort"], "medium")
		path := "degradation/jobs/" + job["id"].(string)
		until := time.Now().Add(5 * time.Second)
		for job["status"] != "completed" && time.Now().Before(until) {
			time.Sleep(time.Millisecond * 10)
			job = c.get(path)
		}
		Equal(t, job["completed"], job["total"])
		Equal(t, job["results"].([]any)[0].(M)["status"], "skipped")
		c.post(path+"/cancel", nil)
	}
	c.call("GET", "degradation/jobs/00000000000000000000000000000000", nil, 404)
}

func TestPelicanAPI(t *testing.T) {
	c := setup(t)
	const single = "slots/acc1/degradation"
	const gallery = "degradation/pelican"
	const review = single + "/review"
	Equal(t, len(c.get(gallery)["items"].([]any)), 0)
	Equal(t, c.get(single)["next_probe_at"], float64(0))
	Equal(t, c.get("degradation/settings")["timeout_sec"], float64(180))
	c.call("PUT", "degradation/settings", M{"timeout_sec": 300}, 200)
	c.call("PUT", "degradation/settings", M{"timeout_sec": 301}, 400)
	c.get("slots/acc2/degradation")
	dir := filepath.Join(c.p.Manager, "degradation_artifacts")
	Must(t, os.MkdirAll(dir, 0700))
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="800" height="600" viewBox="0 0 800 600"><circle r="4"></circle></svg>`
	digest := wire.Hash(svg)
	Write(t, filepath.Join(dir, digest+".svg"), svg)
	const prefix = "/api/degradation/artifacts/"
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, request("GET", prefix+digest, ""))
	Equal(t, w.Code, 200)
	Equal(t, w.Body.String(), svg)
	for k, v := range map[string]string{
		"Content-Type":                 "image/svg+xml; charset=utf-8",
		"Content-Security-Policy":      "sandbox; default-src 'none'",
		"X-Content-Type-Options":       "nosniff",
		"Cache-Control":                "private, max-age=3600",
		"Cross-Origin-Resource-Policy": "same-origin",
	} {
		Equal(t, w.Header().Get(k), v)
	}
	for _, part := range []string{"../" + digest, "%2e%2e%2f" + digest, digest + ".svg", digest + "/x", strings.ToUpper(digest), digest[:63]} {
		c.send(request("GET", prefix+part, ""), 404)
	}
	r := request("GET", prefix+digest, "")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	c.send(r, 403)
	r = request("GET", "/api/"+gallery, "")
	r.Host = "invalid.test"
	c.send(r, 403)
	const hostile = `<svg onload="bad()"></svg>`
	Write(t, filepath.Join(dir, wire.Hash(hostile)+".svg"), hostile)
	c.send(request("GET", prefix+wire.Hash(hostile), ""), 404)
	path := filepath.Join(dir, digest+".svg")
	Must(t, os.Rename(path, path+".bak"))
	if os.Symlink(path+".bak", path) == nil {
		c.send(request("GET", prefix+digest, ""), 404)
		Must(t, os.Remove(path))
	}
	Must(t, os.Rename(path+".bak", path))

	file := filepath.Join(c.p.Manager, "degradation_history.json")
	var history M
	Must(t, json.Unmarshal([]byte(Text(t, file)), &history))
	now := time.Now().UnixMilli()
	rows := []M{}
	for i, name := range []string{"acc2", "acc1", "acc1"} {
		scope := history["bindings"].(M)[paths.Key(c.p.Slot(name))].(M)["scope"]
		rows = append(rows, M{"scope": scope, "id": wire.Hash(name + string(rune('0'+i))), "at": now - int64(i), "source": "canary", "probe_version": "canary-v1", "task": "pelican", "pass": false,
			"svg_valid": true, "svg_artifact_id": digest, "svg_primitives": 1, "svg_bytes": len(svg), "review_status": "pending", "reasoning_tokens": 34, "observed_model": "mock"})
	}
	history["records"] = rows
	raw, e := json.Marshal(history)
	Must(t, e)
	Write(t, file, string(raw))
	items := c.get(gallery)["items"].([]any)
	Equal(t, len(items), 2)
	first := items[0].(M)
	Equal(t, first["slot"], "acc1")
	Equal(t, first["id"], rows[1]["id"])
	Equal(t, first["reasoning_tokens"], float64(34))
	Equal(t, first["svg_artifact_id"], digest)
	Equal(t, first["review_status"], "pending")
	for _, b := range []M{{"verdict": "suspect"}, {"id": first["id"], "verdict": "pending"}, {"id": first["id"], "verdict": "normal", "extra": 2}} {
		c.call("POST", review, b, 400)
	}
	body := M{"id": first["id"], "verdict": "high_risk"}
	c.call("POST", "slots/acc2/degradation/review", body, 404)
	Equal(t, c.post(review, body)["review_status"], "high_risk")
	Equal(t, c.get(single)["summary"].(M)["status"], "high_risk")
	Equal(t, c.get(gallery)["items"].([]any)[0].(M)["review_status"], "high_risk")
}

func TestCialloAPI(t *testing.T) {
	c := setup(t)
	// Even a failed launch consumes the reserved budget. Never run a real CLI.
	c.h.Service.P.Bin = filepath.Join(t.TempDir(), "missing-codex")
	for i, target := range []string{"slots/acc1/degradation/probe", "degradation/batch"} {
		body := M{"task": "ciallo"}
		if target == "degradation/batch" {
			body["slots"] = []string{"acc2"}
		}
		job := c.post(target, body)
		Equal(t, job["task"], "ciallo")
		Equal(t, job["effective_effort"], "")
		path := "degradation/jobs/" + job["id"].(string)
		until := time.Now().Add(5 * time.Second)
		for job["status"] != "completed" && time.Now().Before(until) {
			time.Sleep(10 * time.Millisecond)
			job = c.get(path)
		}
		Equal(t, job["completed"], float64(1))
		Equal(t, c.get("maintenance/degradation")["budget_remaining"], float64(11-i))
	}
}
