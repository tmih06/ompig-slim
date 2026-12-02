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

func artifactCredential(harnessID, accountKey string) ai.Credential {
	return ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: accountKey,
		Extra: map[string]json.RawMessage{
			credentialHarnessKey: jsonClaim(harnessID),
			"acpAccountKey":      jsonClaim(accountKey),
		},
	}
}

func writeProfileState(t *testing.T, agentDir, harnessID, digest, accountKey string) string {
	t.Helper()
	dir := filepath.Join(profileRoot(agentDir), harnessID, digest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(accountProfileState{Harness: harnessID, AccountKey: accountKey, ImportedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), append(state, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func registerTestArtifactHandlers(agentDir string) {
	registerArtifactHandlers(&Manager{cache: &rosterCache{path: filepath.Join(agentDir, rosterCacheName)}})
}

func TestCredentialReconciliationRemovesOnlyOrphanedCompleteProfiles(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	valid := writeProfileState(t, agentDir, harnessClaude, "valid", "account-valid")
	orphan := writeProfileState(t, agentDir, harnessClaude, "orphan", "account-orphan")
	incomplete := filepath.Join(profileRoot(agentDir), harnessClaude, "incomplete")
	if err := os.MkdirAll(incomplete, 0o700); err != nil {
		t.Fatal(err)
	}
	staleIncomplete := filepath.Join(profileRoot(agentDir), harnessClaude, "stale-incomplete")
	if err := os.MkdirAll(staleIncomplete, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(staleIncomplete, old, old); err != nil {
		t.Fatal(err)
	}
	otherHarness := writeProfileState(t, agentDir, harnessAgy, "orphan-agy", "account-orphan")

	credentials := []ai.Credential{artifactCredential(harnessClaude, "account-valid")}
	if err := ai.ReconcileCredentialArtifacts(context.Background(), agentDir, ai.ACPProviderPrefix+harnessClaude, credentials); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{valid, incomplete, otherHarness} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected %s to survive: %v", dir, err)
		}
	}
	for _, dir := range []string{orphan, staleIncomplete} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("orphaned profile %s still exists: %v", dir, err)
		}
	}
}

func TestCredentialReconciliationKeepsProfilesOnPartialOrUnknownState(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	unknownHarness := writeProfileState(t, agentDir, harnessClaude, "unknown-harness", "account-orphan")
	if err := os.WriteFile(filepath.Join(unknownHarness, "state.json"), []byte(`{"harness":"other","accountKey":"account-orphan"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ai.ReconcileCredentialArtifacts(context.Background(), agentDir, ai.ACPProviderPrefix+harnessClaude, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unknownHarness); err != nil {
		t.Fatalf("unknown-state profile should be left for operator review: %v", err)
	}
}

func TestLocalArtifactReconciliationUsesLocalCredentialRows(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	valid := writeProfileState(t, agentDir, harnessClaude, "valid", "account-valid")
	orphan := writeProfileState(t, agentDir, harnessClaude, "orphan", "account-orphan")
	store, err := ai.OpenLocalCredentialStore(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	accountKey := "account-valid"
	if _, err := store.SaveAccount(context.Background(), ai.ACPProviderPrefix+harnessClaude, &accountKey, artifactCredential(harnessClaude, accountKey)); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ReconcileLocalArtifacts(context.Background(), agentDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(valid); err != nil {
		t.Fatalf("valid local account profile was removed: %v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphaned local profile survived startup reconciliation: %v", err)
	}
}

func TestCredentialReconciliationDoesNotRaceACommittingImport(t *testing.T) {
	agentDir := t.TempDir()
	registerTestArtifactHandlers(agentDir)
	young := writeProfileState(t, agentDir, harnessClaude, "young", "account-young")
	state, err := json.Marshal(accountProfileState{Harness: harnessClaude, AccountKey: "account-young", ImportedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(young, "state.json"), append(state, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ai.ReconcileCredentialArtifacts(context.Background(), agentDir, ai.ACPProviderPrefix+harnessClaude, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Fatalf("committing import was mistaken for an orphan: %v", err)
	}
}
