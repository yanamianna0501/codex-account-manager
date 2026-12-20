package service

import (
	"path/filepath"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
)

func TestDeleteDigestKeysPreservesOtherRecords(t *testing.T) {
	s := fixture(t)
	if err := paths.Private(s.P.ManagerConfig()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.P.ManagerConfig(), "account_names.json")
	if err := paths.Write(path, `{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa":"keep","bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb":"remove"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := deleteDigestKeys(path, []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}, "names"); err != nil {
		t.Fatal(err)
	}
	raw, err := paths.Read(path)
	if err != nil || raw != `{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa":"keep"}`+"\n" {
		t.Fatalf("unexpected records %q %v", raw, err)
	}
}
