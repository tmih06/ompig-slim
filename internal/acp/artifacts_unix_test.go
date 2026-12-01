//go:build !windows

package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// Symlink creation needs no privilege on unix; the Windows split follows the
// repository's platform-file pattern rather than a skip.
func TestCredentialReconciliationCannotDeleteThroughSymlink(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	outside := t.TempDir()
	victim := filepath.Join(outside, "orphan")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(accountProfileState{Harness: harnessClaude, AccountKey: "account-orphan", ImportedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "state.json"), append(state, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(profileRoot(agentDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(profileRoot(agentDir), harnessClaude)); err != nil {
		t.Fatal(err)
	}
	if err := ai.ReconcileCredentialArtifacts(context.Background(), agentDir, ai.ACPProviderPrefix+harnessClaude, nil); err == nil {
		t.Fatal("reconciliation followed a symlinked harness root without error")
	}
	if _, err := os.Stat(filepath.Join(victim, "state.json")); err != nil {
		t.Fatalf("reconciliation deleted through the account-root symlink: %v", err)
	}
}
