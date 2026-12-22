package service

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const pelicanSample = `<svg viewBox="0 0 800 600"><title>Pelican</title><desc>Bike</desc>
<defs><linearGradient id="grad"><stop offset="0%" stop-color="#fff"/></linearGradient>
<clipPath id="cl"><rect width="90" height="60"/></clipPath></defs>
<g fill="url(#grad)" clip-path="url(#cl)" transform="translate(4 8)">
<circle cx="12" cy="8" r="4"/><ellipse rx="3" ry="2"/><line x1="1" y2="2"/>
<path d="M0 0 L3 4Z" stroke="red"/><polygon points="1,2 3,4 5,6"/></g></svg>`

func TestPelicanSanitize(t *testing.T) {
	unsafe := strings.Replace(pelicanSample, "<svg ", `<svg onload="bad()" xmlns:xlink="http://invalid.test" height="9999999" `, 1)
	unsafe = strings.Replace(unsafe, "</svg>", `<script>bad()</script><foreignObject><path/><iframe/></foreignObject>
<image href="http://invalid.test"/><use xlink:href="#grad"/><a href="javascript:bad()"><circle/></a>
<feImage/><style>bad</style><animate/><set/><object/><embed/><iframe/><text>BAD</text>
<g onclick="bad()" stroke="url(&#x68;ttps://invalid.test)" fill="url(data:bad)" style="fill:url(#grad)"
 href="javascript:bad" xlink:href="http://invalid.test" transform="expression(bad)" clip-path="url(//bad)"/></svg>`, 1)
	svg, m := sanitizeSVG("OUTSIDE\n\x60\x60\x60svg\n" + unsafe + "\n\x60\x60\x60 <svg><line/></svg>")
	if !m.Valid || !m.HasViewBox || m.Bytes != len(svg) || m.ArtifactID != wire.Hash(svg) || m.Review != "pending" || m.PathCmds != 3 || m.Primitives != 6 || m.Colors != 2 || m.Elements != 15 {
		t.Fatalf("metrics %+v", m)
	}
	tk.Must(t, xml.Unmarshal([]byte(svg), new(struct{})))
	for _, bad := range []string{"OUTSIDE", "invalid.test", "bad", "script", "onload", "onclick", "foreignObject", "javascript:", "href", "style", "use", "image", "feImage", "animate", "<set", "object", "embed", "iframe", "data:", "9999999", "BAD"} {
		if strings.Contains(svg, bad) {
			t.Errorf("unsafe content %q", bad)
		}
	}
	for _, want := range []string{`xmlns="http://www.w3.org/2000/svg"`, `width="800"`, `height="600"`, "linearGradient", "url(#grad)", "clipPath", "url(#cl)", "<title>Pelican</title>", "<desc>Bike</desc>"} {
		if !strings.Contains(svg, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"", `<svg><rect></svg>`, `<svg onload="x" onload="y"/>`, `<svg>&xxe;</svg>`, `<svg><!DOCTYPE svg></svg>`, "<svg>" + strings.Repeat(" ", maxSVG) + "</svg>", "<svg>" + strings.Repeat("<g>", 80) + strings.Repeat("</g>", 80) + "</svg>"} {
		if raw, m := sanitizeSVG(bad); raw != "" || m.Valid {
			t.Error("accepted invalid SVG")
		}
	}
	svg, m = sanitizeSVG(`<svg width="999999" viewBox="0 0 NaN 42"><line/></svg>`)
	if !m.Valid || m.HasViewBox || !strings.Contains(svg, `width="2048"`) {
		t.Fatal("unbounded root")
	}
}

func pelicanAnswer(text string) canaryResult {
	raw, _ := json.Marshal(text)
	return readCanary(strings.NewReader(`{"type":"item.completed","item":{"type":"agent_message","text":"<svg/>"}}
{"type":"item.completed","item":{"type":"agent_message","text":`+string(raw)+`}}
{"type":"turn.completed"}
`), "pelican")
}

func TestPelicanHistoryAndReview(t *testing.T) {
	for _, answer := range []string{"<svg><path/></svg>", "broken"} {
		r := pelicanAnswer(answer)
		if r.pass == nil || *r.pass || r.image.Valid != (answer != "broken") {
			t.Fatal("invalid structural score")
		}
	}
	s := fixture(t)
	get := func() M { d, e := s.Degradation("acc1"); tk.Must(t, e); return d }
	d := get()
	tk.Equal(t, d["next_probe_at"], int64(0))
	tk.Equal(t, wire.Obj(d["summary"])["last_probe_at"], int64(0))
	tk.Equal(t, d["settings"].(degradationSettings).Timeout, 180)
	s.canary.runner = func(_ context.Context, q canaryRequest) canaryResult {
		if q.task != "pelican" {
			t.Error("wrong default")
		}
		return pelicanAnswer("RAW_MARKER" + pelicanSample + "RAW_MARKER")
	}
	j, e := s.StartCanary("acc1", nil)
	tk.Must(t, e)
	processed := awaitCanary(t, s, j)
	tk.Equal(t, processed["results"].([]M)[0]["status"], "completed")
	d = get()
	r := d["pelican"].(degradationRecord)
	if r.Pass == nil || !*r.Pass || !r.Valid || r.Review != "pending" || d["next_probe_at"].(int64) <= r.At {
		t.Fatal("missing result or cooldown")
	}
	tk.Equal(t, d["budget_remaining"], 11)
	path := filepath.Join(s.P.Manager, artifactDir, r.ArtifactID+".svg")
	info, e := os.Stat(path)
	tk.Must(t, e)
	tk.Equal(t, info.Mode().Perm(), os.FileMode(0600))
	svg, e := s.PelicanArtifact(r.ArtifactID)
	tk.Must(t, e)
	if strings.Contains(string(svg), "RAW_MARKER") {
		t.Error("non-image text stored")
	}
	raw := tk.Text(t, filepath.Join(s.P.Manager, "degradation_history.json"))
	if strings.Contains(raw, "RAW_MARKER") || strings.Contains(raw, "Pelican") || strings.Contains(raw, "<svg") {
		t.Fatal("raw message in history")
	}
	_, e = s.ReviewPelican("acc2", M{"id": r.ID, "verdict": "normal"})
	tk.Code(t, e, 404)
	for _, review := range []string{"suspect", "high_risk", "normal"} {
		_, e = s.ReviewPelican("acc1", M{"id": r.ID, "verdict": review})
		tk.Must(t, e)
		d = get()
		summary := wire.Obj(d["summary"])
		tk.Equal(t, summary["status"], review)
		tk.Equal(t, d["pelican"].(degradationRecord).Review, review)
		if !strings.Contains(wire.Str(summary["reason_summary"]), verdictLabels[review]) {
			t.Error("missing review reason")
		}
		tk.Equal(t, summary["canary_pass_rate"], 1.0)
	}
}

func TestPelicanRetention(t *testing.T) {
	s := fixture(t)
	var last string
	for i := range 122 {
		svg, m := sanitizeSVG(fmt.Sprintf(`<svg><circle r="%d"/></svg>`, i))
		last = m.ArtifactID
		tk.Must(t, s.saveSVG(last, svg))
	}
	files, e := os.ReadDir(filepath.Join(s.P.Manager, artifactDir))
	tk.Must(t, e)
	tk.Equal(t, len(files), 120)
	_, e = s.PelicanArtifact(last)
	tk.Must(t, e)
}

func TestProbeRolloutIdentity(t *testing.T) {
	const thread = "a1234567-1234-1234-1234-123456789abc"
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	tk.Must(t, os.Mkdir(dir, 0700))
	old := filepath.Join(dir, "rollout-old.jsonl")
	tk.Write(t, old, "UNTOUCHED")
	p := snapshotRollouts(home)
	if p == nil {
		t.Fatal("snapshot failed")
	}
	defer p.root.Close()
	name := filepath.Join(dir, "rollout-new-"+thread+".jsonl")
	tk.Must(t, os.Rename(old, name))
	tk.Must(t, p.finish(thread, &canaryResult{}))
	tk.Equal(t, tk.Text(t, name), "UNTOUCHED")
	tk.Must(t, os.Rename(name, old))
	if os.Symlink(old, name) == nil {
		tk.Must(t, p.finish(thread, &canaryResult{}))
		if _, e := os.Readlink(name); e != nil {
			t.Fatal("symlink changed")
		}
		tk.Equal(t, tk.Text(t, old), "UNTOUCHED")
	}
}

func TestPelicanReviewKeepsIndependentSignals(t *testing.T) {
	r := degradationRecord{Task: "pelican", Source: "canary", SVGMetrics: &SVGMetrics{Valid: true, Review: "normal"}}
	r.Effort, r.ObservedEffort, r.Evidence = "high", "low", "response"
	d := diagnose([]degradationRecord{r}, defaultDegradation(), false)
	tk.Equal(t, wire.Obj(d["summary"])["status"], "high_risk")
}
