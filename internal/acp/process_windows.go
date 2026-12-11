//go:build windows

package acp

import (
	"errors"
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
type harnessJob struct {
	mu     sync.Mutex
	handle windows.Handle
	closed bool
}

var harnessJobs sync.Map // *os.Process -> *harnessJob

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
	harnessJobs.Store(cmd.Process, &harnessJob{handle: job})
	return nil
}

// terminateHarnessProcessTree signals the job without releasing it. Protocol
// EOF cleanup uses this non-owning form; Close remains responsible for closing
// the job handle even when both paths race a harness exit.
func terminateHarnessProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	value, ok := harnessJobs.Load(p)
	if !ok {
		return nil
	}
	job := value.(*harnessJob)
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.closed {
		return nil
	}
	if err := windows.TerminateJobObject(job.handle, 1); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func killHarnessProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	value, ok := harnessJobs.LoadAndDelete(p)
	if !ok {
		// The job is installed before the harness resumes. A missing entry means
		// cleanup already ran; Windows reports a second Process.Kill on the dead
		// harness as invalid argument rather than os.ErrProcessDone.
		return nil
	}
	job := value.(*harnessJob)
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.closed {
		return nil
	}
	job.closed = true
	err := windows.TerminateJobObject(job.handle, 1)
	closeErr := windows.CloseHandle(job.handle)
	if err == nil || errors.Is(err, os.ErrProcessDone) {
		return closeErr
	}
	return errors.Join(err, closeErr)
}
