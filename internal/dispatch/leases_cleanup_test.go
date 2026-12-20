package dispatch

import "testing"
import tk "github.com/yanamianna0501/codex-account-manager/internal/testkit"

func TestLeaseReportEmpty(t *testing.T) {
	s := New(tk.Home(t))
	report, err := s.LeaseReport()
	if err != nil {
		t.Fatal(err)
	}
	if report["counts"].(M)["active"] != 0 {
		t.Fatalf("unexpected report: %#v", report)
	}
}
