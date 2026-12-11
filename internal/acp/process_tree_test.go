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
