// Package proc manages the lifetime of Codex process trees.
package proc

import (
	"os"
	"os/exec"
	"sync"
)

type Child struct {
	In, Out *os.File
	Done    chan struct{}
	cmd     *exec.Cmd
	group   group
	once    sync.Once
}

func Start(cmd *exec.Cmd) (*Child, error)         { return start(cmd, false) }
func StartCombined(cmd *exec.Cmd) (*Child, error) { return start(cmd, true) }

func start(cmd *exec.Cmd, combined bool) (*Child, error) {
	r, in, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer r.Close()
	out, w, e := os.Pipe()
	if e != nil {
		in.Close()
		return nil, e
	}
	defer w.Close()
	cmd.Stdin = r
	cmd.Stdout = w
	if combined {
		cmd.Stderr = w
	}
	c := &Child{In: in, Out: out, Done: make(chan struct{}), cmd: cmd}
	if e = c.group.start(cmd); e != nil {
		in.Close()
		out.Close()
		return nil, e
	}
	go func() { cmd.Wait(); close(c.Done) }()
	return c, nil
}

func (c *Child) Code() int { <-c.Done; return c.cmd.ProcessState.ExitCode() }
func (c *Child) Close() {
	c.once.Do(func() { c.group.stop(c.cmd, c.Done); c.In.Close(); c.Out.Close(); <-c.Done })
}

func Detach(exe string, args []string, log *os.File) (*os.Process, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdout = log
	cmd.Stderr = log
	detach(cmd)
	if e := cmd.Start(); e != nil {
		return nil, e
	}
	return cmd.Process, nil
}

func OpenBrowser(url string) {
	cmd := browser(url)
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}
