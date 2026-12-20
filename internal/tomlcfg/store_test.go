package tomlcfg_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
	"github.com/yanamianna0501/codex-account-manager/internal/tomlcfg"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const raw = `# 首行
notify = [
  "notify", # nested
]
model = "old#tag"  # keep inline
model_provider = 'special'
service_tier = "priority" # remove value
description = '''
[false.table]
model = "untouched"
'''

[model_providers.special]
name = "Example"
secret = "ignored"
[plugins."a@b"]
enabled = true
[mcp_servers.demo]
args = ["--help"]
[mcp_servers.demo.env]
model = "nested"
[projects."demo"]
trust_level = "trusted"
[desktop]
service_tier = "priority"
[tui]
theme = "dark"
`

func TestSurgical(t *testing.T) {
	p := Home(t)
	cfg := tomlcfg.Store{P: p}
	file := filepath.Join(p.Slot("acc1"), "config.toml")
	Write(t, file, raw)
	changes := M{"model": "new", "service_tier": nil, "model_reasoning_effort": "max"}
	result, e := cfg.Save("acc1", "quick", M{"changes": changes})
	Must(t, e)
	expected := strings.NewReplacer(`"old#tag"`, `"new"`, `service_tier = "priority" #`, "#", "[model_providers.special]", "model_reasoning_effort = \"max\"\n[model_providers.special]").Replace(raw)
	Equal(t, result["raw"], expected)
	Equal(t, result["provider"], M{"name": "Example"})
	Equal(t, result["sectionCount"], 5)
	Equal(t, wire.Obj(result["quick"])["service_tier"], nil)
	Mode(t, file, 0600)
}

func TestMultilineCRLFAndQuotedKeys(t *testing.T) {
	for _, test := range []struct {
		input   string
		changes M
		want    string
	}{
		{`model="a"`, M{"service_tier": "priority"}, "model=\"a\"\nservice_tier = \"priority\"\n"},
		{"service_tier=\"flex\"\r\n# note\r\n", M{"service_tier": ""}, "# note\r\n"},
		{"  'model' = '''x\n#y\n''' # ok\r\n[table]\r\n", M{"model": "new"}, "  'model' = \"new\" # ok\r\n[table]\r\n"},
		{"  model = \"\"\"a\nb\"\"\" # ok\n", M{"model": nil}, "  # ok\n"},
		{"[table]\nmodel='nested'", M{"model": "x"}, "model = \"x\"\n[table]\nmodel='nested'"},
	} {
		out, e := tomlcfg.Patch(test.input, test.changes)
		Must(t, e)
		Equal(t, out, test.want)
	}
}

func TestInvalidConflictSymlink(t *testing.T) {
	p := Home(t)
	s := tomlcfg.Store{P: p}
	file := filepath.Join(p.Slot("acc1"), "config.toml")
	Write(t, file, raw)
	_, e := s.Save("acc1", "raw", M{"raw": "[bad"})
	Code(t, e, 400)
	_, e = s.Save("acc1", "raw", M{"raw": "", "revision": "wrong"})
	Code(t, e, 409)
	for _, m := range []M{{"notify": "no"}, {"model": false}, {"model": "a\nb"}, {"model": "\x7f"}} {
		_, e = tomlcfg.Patch(raw, m)
		Code(t, e, 400)
	}
	_, e = tomlcfg.Patch("model = 1", M{"model": "s"})
	Code(t, e, 400)
	Equal(t, Text(t, file), raw)
	data, e := s.Get("acc1", true)
	Must(t, e)
	Equal(t, data["backups"], []string{})
	Link(t, file, filepath.Join(p.Slot("acc2"), "config.toml"))
	_, e = s.Save("acc2", "raw", M{"raw": ""})
	Code(t, e, 403)
}

func TestRestoreRetentionPreview(t *testing.T) {
	p := Home(t)
	s := tomlcfg.Store{P: p}
	file := filepath.Join(p.Slot("acc1"), "config.toml")
	Write(t, file, raw)
	preview, e := s.Preview("acc1", M{"model": "new", "service_tier": ""})
	Must(t, e)
	Equal(t, preview["revision"], wire.Hash(raw))
	Equal(t, preview["diffs"], []M{
		{"key": "model", "before": "old#tag", "after": "new", "action": "set"},
		{"key": "service_tier", "before": "priority", "after": nil, "action": "delete"},
	})
	data, e := s.Save("acc1", "raw", M{"raw": `model="new"`})
	Must(t, e)
	name := data["backup"].(string)
	folder := filepath.Join(p.Manager, "config-backups", "acc1")
	backup := filepath.Join(folder, name)
	Mode(t, folder, 0700)
	Mode(t, backup, 0600)
	Equal(t, Text(t, backup), raw)
	_, e = s.Save("acc1", "restore", M{"filename": name})
	Must(t, e)
	Equal(t, Text(t, file), raw)
	for _, bad := range []string{"../" + name, "file.toml", name + "\n"} {
		_, e = s.Save("acc1", "restore", M{"filename": bad})
		Code(t, e, 400)
	}
	for i := range 22 {
		data, e = s.Save("acc1", "raw", M{"raw": fmt.Sprintf("n=%d", i)})
		Must(t, e)
	}
	Equal(t, len(data["backups"].([]string)), 20)
}

func TestStrictCredentialsAndVanishedBackup(t *testing.T) {
	p := Home(t)
	s := tomlcfg.Store{P: p}
	path := filepath.Join(p.Slot("acc1"), "config.toml")
	for _, raw := range []string{"[broken", "cli_auth_credentials_store=42"} {
		Write(t, path, raw)
		_, e := s.CredentialsStore("acc1")
		Code(t, e, 400)
	}
	Write(t, path, raw)
	data, e := s.Save("acc1", "raw", M{"raw": `model="new"`})
	Must(t, e)
	name := wire.Str(data["backup"])
	Must(t, os.Remove(filepath.Join(p.Manager, "config-backups", "acc1", name)))
	_, e = s.Save("acc1", "restore", M{"filename": name})
	Code(t, e, 404)
	Equal(t, Text(t, path), `model="new"`)
}
