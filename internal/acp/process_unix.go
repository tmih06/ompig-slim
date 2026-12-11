//go:build unix

package acp

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// prepareHarnessProcessTree puts the harness in its own process group so a
// wedged adapter cannot leave behind the subprocesses it started.
func prepareHarnessProcessTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func killHarnessProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	groupErr := syscall.Kill(-p.Pid, syscall.SIGKILL)
	if groupErr == nil || errors.Is(groupErr, syscall.ESRCH) {
		return nil
	}
	killErr := p.Kill()
	if killErr == nil || errors.Is(killErr, os.ErrProcessDone) {
		return nil
	}
	return errors.Join(groupErr, killErr)
}

// terminateHarnessProcessTree is the non-owning form used when protocol output
// ends. Unix process-group kills are already idempotent and own no handle.
func terminateHarnessProcessTree(p *os.Process) error { return killHarnessProcessTree(p) }

func attachHarnessProcessTree(*exec.Cmd) error { return nil }
