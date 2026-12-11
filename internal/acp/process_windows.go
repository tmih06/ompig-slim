//go:build windows

package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows cannot kill a POSIX-style process group. Each harness starts
// suspended, joins a job object before it can spawn descendants, and then
// resumes. The job handle remains valid after the harness exits, so cleanup
// can still terminate a pipe-holding grandchild.
var harnessJobs sync.Map // pid -> windows.Handle

var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

func prepareHarnessProcessTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
}

func attachHarnessProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return errors.New("harness process was not started")
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	processHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, processHandle)
	}
	if err == nil {
		status, _, _ := ntResumeProcess.Call(uintptr(processHandle))
		if status != 0 {
			err = windows.NTStatus(status)
		}
	}
	if processHandle != 0 {
		if closeErr := windows.CloseHandle(processHandle); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}
	if err != nil {
		return errors.Join(err, windows.CloseHandle(job))
	}
	harnessJobs.Store(cmd.Process.Pid, job)
	return nil
}

func killHarnessProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	if value, ok := harnessJobs.LoadAndDelete(p.Pid); ok {
		job := value.(windows.Handle)
		err := windows.TerminateJobObject(job, 1)
		closeErr := windows.CloseHandle(job)
		if err == nil || errors.Is(err, os.ErrProcessDone) {
			return closeErr
		}
		return errors.Join(err, closeErr)
	}
	if err := p.Kill(); err == nil || errors.Is(err, os.ErrProcessDone) {
		return nil
	} else {
		return fmt.Errorf("kill harness process: %w", err)
	}
}
