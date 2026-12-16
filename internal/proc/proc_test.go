package proc_test

import (
	"os"
	"runtime"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/proc"
)

func TestLivenessAndSignature(t *testing.T) {
	if proc.Alive(0) || proc.Alive(-1) || !proc.Alive(os.Getpid()) {
		t.Fatal("invalid process liveness")
	}
	if sig := proc.Signature(os.Getpid()); sig == "" && runtime.GOOS == "windows" || sig != proc.Signature(os.Getpid()) {
		t.Fatal("missing or unstable process signature")
	}
}
