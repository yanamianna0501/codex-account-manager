package lock_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/lock"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestNonblockingAndRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.flock")
	f, err := lock.Acquire(path, false)
	Must(t, err)
	defer f.Close()
	other, err := os.OpenFile(path, os.O_RDWR, 0600)
	Must(t, err)
	defer other.Close()
	Equal(t, lock.Busy(other), true)
	Must(t, f.Close())
	Equal(t, lock.Busy(other), false)
}
