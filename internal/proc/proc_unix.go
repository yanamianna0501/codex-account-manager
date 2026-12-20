//go:build unix

package proc

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func Alive(pid int) bool {
	if pid < 1 || pid > 2147483647 {
		return false
	}
	e := unix.Kill(pid, 0)
	return e == nil || e == unix.EPERM
}

func Signature(pid int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "uid=,lstart=,comm=")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "TZ=UTC")
	out, e := cmd.Output()
	if e != nil {
		return ""
	}
	return normalizeSignature(out)
}

func normalizeSignature(out []byte) string {
	return strings.Join(strings.Fields(string(out)), " ")
}

type group struct{}

func (g *group) start(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

func (g *group) stop(cmd *exec.Cmd, done <-chan struct{}) {
	pid := cmd.Process.Pid
	if unix.Kill(-pid, unix.SIGTERM) != nil {
		cmd.Process.Signal(unix.SIGTERM)
	}
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
	}
	if unix.Kill(-pid, unix.SIGKILL) != nil {
		cmd.Process.Kill()
	}
}

func detach(cmd *exec.Cmd)                       { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func Stop(pid int) error                         { return unix.Kill(pid, unix.SIGTERM) }
func WatchStop(cancel context.CancelFunc) func() { return func() {} }
func browser(url string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", url)
	}
	return exec.Command("xdg-open", url)
}

func PrivateMask() { unix.Umask(0077) }
