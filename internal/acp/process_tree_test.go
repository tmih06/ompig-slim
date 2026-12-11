package acp

import (
	"testing"
	"time"
)

func TestCloseKillsHarnessTreeAfterTheHarnessAlreadyExited(t *testing.T) {
	b, pidFile, marker := startOrphanHarness(t)
	b.mu.Lock()
	if len(b.procs) != 1 {
		b.mu.Unlock()
		t.Fatalf("harness processes = %d, want 1", len(b.procs))
	}
	var proc *process
	for _, current := range b.procs {
		proc = current
	}
	b.mu.Unlock()
	if err := proc.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-proc.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("harness exit was not reaped while its grandchild held stdout")
	}
	if err := b.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	assertOrphanHeartbeatStopped(t, marker)
	cleanupOrphan(pidFile)
}

func TestHarnessWaitDoesNotHoldExitMutex(t *testing.T) {
	p, err := startProcess(t.Context(), fakeLaunch(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		if p.exitMu.TryLock() {
			p.exitMu.Unlock()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("harness waiter held exitMu while the process was still running")
		}
		time.Sleep(time.Millisecond)
	}
}
