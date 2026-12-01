package broker

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// TestRemoteLogoutCleansCredentialArtifacts pins the client-side half of ACP
// profile cleanup: the broker owns the synchronized row, while the private
// machine-local profile copy must still disappear with it.
func TestRemoteLogoutCleansCredentialArtifacts(t *testing.T) {
	client, _, _ := testClients(t)
	store := &remoteStore{client: client}
	ctx := context.Background()
	provider := "artifact-remote-fixture"
	type cleanup struct {
		agentDir   string
		profile    string
		accountID  string
		credential ai.CredentialType
	}
	var cleaned []cleanup
	ai.RegisterCredentialArtifactCleaner(provider, func(ctx context.Context, agentDir string, credential ai.Credential) error {
		var profile string
		if raw := credential.Extra["acpProfile"]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &profile); err != nil {
				t.Errorf("profile metadata: %v", err)
			}
		}
		cleaned = append(cleaned, cleanup{agentDir: agentDir, profile: profile, accountID: credential.AccountID, credential: credential.Type})
		return nil
	})
	key := "account-one"
	credential := ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: "account-one",
		Extra:     map[string]json.RawMessage{"acpProfile": json.RawMessage(`"acp-accounts/fixture/hash"`)},
	}
	credential.ClearExpires()
	if _, err := store.SaveAccount(ctx, provider, &key, credential); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.DeleteAccount(ctx, provider, key); err != nil || !removed {
		t.Fatalf("delete account removed=%t err=%v", removed, err)
	}
	var clientCleanups []cleanup
	for _, entry := range cleaned {
		if entry.agentDir == client.dir {
			clientCleanups = append(clientCleanups, entry)
		}
	}
	if len(clientCleanups) != 1 || clientCleanups[0].profile != "acp-accounts/fixture/hash" || clientCleanups[0].accountID != "account-one" || clientCleanups[0].credential != ai.CredentialOAuth {
		t.Fatalf("account cleanup = %+v (all callbacks %+v)", clientCleanups, cleaned)
	}

	for _, key := range []string{"account-two", "account-three"} {
		next := credential
		next.AccountID = key
		if _, err := store.SaveAccount(ctx, provider, &key, next); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Delete(ctx, provider); err != nil {
		t.Fatal(err)
	}
	clientCleanups = clientCleanups[:0]
	for _, entry := range cleaned {
		if entry.agentDir == client.dir {
			clientCleanups = append(clientCleanups, entry)
		}
	}
	if len(clientCleanups) != 3 {
		t.Fatalf("provider logout cleanups = %+v (all callbacks %+v)", clientCleanups, cleaned)
	}
}

// TestRemoteSnapshotReconcilesArtifactsDeletedOnAnotherClient pins the missing
// half of remote logout: the deleting client cleans its own machine, while a
// sibling client learns of the deletion only through its next authoritative
// credential snapshot and must reconcile its own machine-local artifacts then.
func TestRemoteSnapshotReconcilesArtifactsDeletedOnAnotherClient(t *testing.T) {
	writer, reader, _ := testClients(t)
	writerStore := &remoteStore{client: writer}
	ctx := context.Background()
	provider := "artifact-reconcile-fixture"
	type reconcile struct {
		agentDir string
		count    int
	}
	var reconciled []reconcile
	ai.RegisterCredentialArtifactReconciler(provider, func(ctx context.Context, agentDir string, credentials []ai.Credential) error {
		reconciled = append(reconciled, reconcile{agentDir: agentDir, count: len(credentials)})
		return nil
	})
	key := "account-one"
	credential := ai.Credential{Type: ai.CredentialOAuth, AccountID: key}
	credential.ClearExpires()
	if _, err := writerStore.SaveAccount(ctx, provider, &key, credential); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if removed, err := writerStore.DeleteAccount(ctx, provider, key); err != nil || !removed {
		t.Fatalf("delete account removed=%t err=%v", removed, err)
	}
	reader.invalidateSnapshot()
	if _, err := reader.snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	var readerCalls []reconcile
	for _, call := range reconciled {
		if call.agentDir == reader.dir {
			readerCalls = append(readerCalls, call)
		}
	}
	if len(readerCalls) != 2 || readerCalls[0].count != 1 || readerCalls[1].count != 0 {
		t.Fatalf("reader reconciliations = %+v (all %+v)", readerCalls, reconciled)
	}
}
