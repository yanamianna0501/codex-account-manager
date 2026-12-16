//go:build unix

package proc

import (
	"os"
	"testing"
)

func TestDispatchSignatureFormat(t *testing.T) {
	raw := []byte("  501   Wed Dec  2 10:10:00 2026  test process\n")
	if normalizeSignature(raw) != "501 Wed Dec 2 10:10:00 2026 test process" {
		t.Fatal("unexpected signature format")
	}
	t.Setenv("PATH", t.TempDir())
	if Signature(os.Getpid()) != "" {
		t.Fatal("ps unavailable must yield an unknown signature")
	}
}
