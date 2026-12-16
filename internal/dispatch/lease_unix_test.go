//go:build unix

package dispatch_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestStrictLeaseWithoutPS(t *testing.T) {
	s := setup(t)
	t.Setenv("PATH", t.TempDir())
	name := fmt.Sprintf("acc3@%d.active.lease", os.Getpid())
	Write(t, filepath.Join(s.Leases, name), "unknown signature")
	d, e := s.Inventory()
	Must(t, e)
	Equal(t, d["slots"].([]M)[0]["activeLeaseCount"], 0)
	id, e := paths.ID(s.P.Slot("acc3"))
	Must(t, e)
	l, e := s.Lock()
	Must(t, e)
	defer l.Close()
	Code(t, s.CheckLeases(map[string]string{"acc3": id}), 409)
}
