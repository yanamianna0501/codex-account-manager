package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func Alive(pid int) bool {
	if pid < 1 || pid > 4294967295 {
		return false
	}
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if e != nil {
		return e == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}

func Signature(pid int) string {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if e != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var start, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &start, &exit, &kernel, &user) != nil {
		return ""
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return "win " + time.Unix(0, start.Nanoseconds()).UTC().Format("Mon Jan 2 15:04:05 2006") + " " + windows.UTF16ToString(buf[:n])
}

type group struct{ job windows.Handle }

func (g *group) start(cmd *exec.Cmd) (err error) {
	g.job, err = windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			windows.CloseHandle(g.job)
			if cmd.Process != nil {
				cmd.Process.Kill()
				cmd.Wait()
			}
		}
	}()
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(g.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	// Suspend until assignment so a wrapper cannot start children outside the job.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW}
	if err = cmd.Start(); err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if err = windows.AssignProcessToJobObject(g.job, h); err != nil {
		return err
	}
	code, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h))
	if code != 0 {
		return windows.NTStatus(code)
	}
	return nil
}

func (g *group) stop(cmd *exec.Cmd, done <-chan struct{}) {
	if windows.TerminateJobObject(g.job, 1) != nil {
		// os.Process.Kill uses TerminateProcess for the direct child.
		cmd.Process.Kill()
	}
	windows.CloseHandle(g.job)
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

func eventName(pid int) *uint16 {
	s, _ := windows.UTF16PtrFromString(fmt.Sprintf("Local\\CodexAccountManagerStop-%d", pid))
	return s
}

func Stop(pid int) error {
	h, e := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, eventName(pid))
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

func WatchStop(cancel context.CancelFunc) func() {
	h, e := windows.CreateEvent(nil, 1, 0, eventName(os.Getpid()))
	if e != nil {
		cancel()
		return func() {}
	}
	go func() { windows.WaitForSingleObject(h, windows.INFINITE); cancel(); windows.CloseHandle(h) }()
	return func() { windows.SetEvent(h) }
}

func browser(url string) *exec.Cmd {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
}

func PrivateMask() {}
