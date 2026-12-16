package app_test

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/yanamianna0501/codex-account-manager/internal/app"
	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "daemon" && os.Getenv("CAM_TEST_DAEMON") == "1" {
		os.Exit(app.Run(os.Args[1:], os.DirFS("../.."), "test"))
	}
	TestHelperProcess()
	os.Exit(m.Run())
}

func run(args ...string) int { return app.Run(args, os.DirFS("../.."), "v2-test") }
func TestDoctorAndVersion(t *testing.T) {
	p := Home(t)
	Equal(t, run("version"), 0)
	Equal(t, run("doctor", "--json"), 0)
	calls := filepath.Join(p.Slot("acc1"), "calls")
	Equal(t, paths.Exists(calls), false)
	Equal(t, run("doctor", "--refresh", "--json"), 0)
	Equal(t, paths.Exists(calls), true)
	Equal(t, run("doctor"), 0)
}

func TestCLIValidation(t *testing.T) {
	Home(t)
	for _, args := range [][]string{{"--host", "0.0.0.0"}, {"serve", "--port", "0"}, {"start", "--port", "65536"}, {"invalid"}, {"doctor", "--unknown"}} {
		Equal(t, run(args...), 2)
	}
}

func TestDaemonStartStatusStop(t *testing.T) {
	p := Home(t)
	t.Setenv("CAM_TEST_DAEMON", "1")
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	Must(t, e)
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	cmd := func(action string) int { return run(action, "--port", port) }
	Equal(t, cmd("status"), 1)
	Equal(t, cmd("stop"), 1)
	pid := filepath.Join(p.Manager, "server-"+port+".pid")
	Write(t, pid, strconv.Itoa(os.Getpid()))
	Equal(t, cmd("stop"), 1)
	Equal(t, cmd("start"), 0)
	defer func() {
		if paths.Exists(pid) {
			cmd("stop")
		}
	}()
	Mode(t, pid, 0600)
	Mode(t, filepath.Join(p.Manager, "server-"+port+".log"), 0600)
	Equal(t, cmd("status"), 0)
	Equal(t, cmd("start"), 0)
	Equal(t, cmd("stop"), 0)
	Equal(t, cmd("status"), 1)
}
