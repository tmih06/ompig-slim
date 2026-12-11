package broker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// TestLoginPersistsLocalConnection verifies the two typed prompts, private
// persistence, environment-free reconnect and exclusion from shared documents.
func TestLoginPersistsLocalConnection(t *testing.T) {
	a, _, server := testClients(t)
	t.Setenv("OMPIG_BROKER_URL", "")
	t.Setenv("OMPIG_BROKER_TOKEN", "")
	previous := ai.CredentialStoreFactory
	t.Cleanup(func() { ai.CredentialStoreFactory = previous })
	var prompts []ai.AuthPrompt
	interaction := ai.AuthInteraction{Prompt: func(ctx context.Context, prompt ai.AuthPrompt) (string, error) {
		prompts = append(prompts, prompt)
		switch prompt.(type) {
		case ai.AuthTextPrompt:
			return server.URL + "/", nil
		case ai.AuthSecretPrompt:
			return "sync-secret", nil
		default:
			t.Fatal("unexpected prompt")
			return "", nil
		}
	}}
	if err := Login(context.Background(), a.dir, interaction); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 || prompts[0].Type() != "text" || prompts[1].Type() != "secret" {
		t.Fatal("expected URL and masked secret prompts")
	}
	assertPrivateFile(t, filepath.Join(a.dir, connectionFile))
	saved, err := loadConnection(a.dir)
	if err != nil || saved.URL != server.URL || saved.Secret != "sync-secret" {
		t.Fatal("saved connection lost", err)
	}
	// Verification must not upload the sync secret or start credential sync.
	empty, err := (&remoteStore{client: a}).snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatal("login unexpectedly changed hosted credentials")
	}
	if slices.Contains(sharedFiles(), connectionFile) {
		t.Fatal("bootstrap secret would be uploaded")
	}
	connected, err := connect(context.Background(), a.dir)
	if err != nil || connected == nil {
		t.Fatal("saved login did not reconnect", err)
	}
	if err = a.request(context.Background(), "GET", "/v1/items/"+connectionFile, "", nil, nil); err == nil {
		t.Fatal("connection secret exposed as shared file")
	}
}

// TestLoginFailurePreservesConnection pins failure/cancellation semantics: no
// partial save and no accidental destruction of a working local connection.
func TestLoginFailurePreservesConnection(t *testing.T) {
	for _, failure := range []string{"cancel", "unauthorized", "invalid-url"} {
		t.Run(failure, func(t *testing.T) {
			a, _, server := testClients(t)
			original := `{"url":"https://previous.example","secret":"previous-secret"}`
			mustWrite(t, filepath.Join(a.dir, connectionFile), original)
			cancelled := errors.New("cancelled by user")
			interaction := ai.AuthInteraction{Prompt: func(ctx context.Context, prompt ai.AuthPrompt) (string, error) {
				if prompt.Type() == "text" {
					if failure == "invalid-url" {
						return "https://example.com/not-an-origin", nil
					}
					return server.URL, nil
				}
				if failure == "cancel" {
					return "", cancelled
				}
				return "wrong-secret", nil
			}}
			err := Login(context.Background(), a.dir, interaction)
			if err == nil {
				t.Fatal("accepted failed login")
			}
			if failure == "cancel" && !errors.Is(err, cancelled) {
				t.Fatal("lost cancellation")
			}
			data, _ := os.ReadFile(filepath.Join(a.dir, connectionFile))
			if string(data) != original {
				t.Fatal("overwrote previous connection")
			}
		})
	}
}

// TestConnectionEnvironmentPrecedence keeps explicit environment destinations
// from borrowing a saved secret intended for a different service.
func TestConnectionEnvironmentPrecedence(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(connection{URL: "https://saved.example", Secret: "saved-secret"})
	mustWrite(t, filepath.Join(dir, connectionFile), string(data))
	t.Setenv("OMPIG_BROKER_URL", "https://override.example")
	t.Setenv("OMPIG_BROKER_TOKEN", "")
	saved, err := loadConnection(dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.URL != "https://override.example" || saved.Secret != "" {
		t.Fatal("environment borrowed saved credentials")
	}
	if _, err = newClient(dir, saved); err == nil {
		t.Fatal("missing override token accepted")
	}
	t.Setenv("OMPIG_BROKER_URL", "")
	t.Setenv("OMPIG_BROKER_TOKEN", "rotated-secret")
	saved, err = loadConnection(dir)
	if err != nil || saved.URL != "https://saved.example" || saved.Secret != "rotated-secret" {
		t.Fatal("token rotation override failed", err)
	}
}

// TestDisconnectRemovesSavedConnectionPreservesState proves the full /logout
// broker disconnect lifecycle: saved local connection removal, secret
// non-exposure, preservation of hosted broker state, synchronized preferences,
// and pre-existing local credentials, and post-restart local discovery.
func TestDisconnectRemovesSavedConnectionPreservesState(t *testing.T) {
	setupEnv(t)
	a, b, server := testClients(t)
	ctx := context.Background()

	// Seed hosted broker state via sibling client b.
	var initialItem item
	if err := b.request(ctx, http.MethodGet, "/v1/items/settings.json", "", nil, &initialItem); err != nil {
		t.Fatalf("read initial hosted settings: %v", err)
	}
	if err := b.request(ctx, http.MethodPut, "/v1/items/settings.json", initialItem.Revision, item{Data: []byte(`{"theme":"dark"}`)}, nil); err != nil {
		t.Fatalf("seed hosted settings: %v", err)
	}
	hostedStore := &remoteStore{client: b}
	if _, err := hostedStore.SaveAccount(ctx, "openai", new("acct-a"), ai.Credential{Type: ai.CredentialAPIKey, Key: "hosted-a"}); err != nil {
		t.Fatalf("seed acct-a: %v", err)
	}
	if _, err := hostedStore.SaveAccount(ctx, "openai", new("acct-b"), ai.Credential{Type: ai.CredentialAPIKey, Key: "hosted-b"}); err != nil {
		t.Fatalf("seed acct-b: %v", err)
	}
	if ok, err := hostedStore.SelectAccount(ctx, "openai", "acct-b"); err != nil || !ok {
		t.Fatalf("select acct-b: %v %v", ok, err)
	}
	blockUntil := time.Now().Add(time.Hour).UnixMilli()
	if err := hostedStore.BlockAccount(ctx, "openai", new("acct-a"), "quota", blockUntil); err != nil {
		t.Fatalf("block acct-a: %v", err)
	}

	// Seed a pre-existing local credential in a.dir before connecting.
	localStore := openStore(t, a.dir)
	if _, err := localStore.SaveAccount(ctx, "anthropic", new("local-only"), ai.Credential{Type: ai.CredentialAPIKey, Key: "local-secret"}); err != nil {
		t.Fatalf("seed local account: %v", err)
	}
	if err := localStore.Close(); err != nil {
		t.Fatalf("close local store: %v", err)
	}

	if has, err := HasSavedConnection(a.dir); err != nil || has {
		t.Fatalf("expected no saved connection before login, got has=%v err=%v", has, err)
	}

	// Connect a.dir through Login and sync preferences.
	interaction := ai.AuthInteraction{Prompt: func(_ context.Context, prompt ai.AuthPrompt) (string, error) {
		if prompt.Type() == "text" {
			return server.URL, nil
		}
		return "sync-secret", nil
	}}
	if err := Login(ctx, a.dir, interaction); err != nil {
		t.Fatalf("login: %v", err)
	}
	if has, err := HasSavedConnection(a.dir); err != nil || !has {
		t.Fatalf("expected saved connection after login, got has=%v err=%v", has, err)
	}
	if client, err := connect(ctx, a.dir); err != nil || client == nil {
		t.Fatalf("connect after login: %v %v", client, err)
	}

	// Disconnect removes only the saved local connection file.
	result, err := disconnect(ctx, a.dir)
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if !result.Removed || len(result.EnvOverrides) != 0 {
		t.Fatalf("unexpected disconnect result: %+v", result)
	}
	msg := result.Message()
	if strings.Contains(msg, "sync-secret") {
		t.Fatalf("disconnect message leaked secret: %q", msg)
	}
	lowerMsg := strings.ToLower(msg)
	if !strings.Contains(lowerMsg, "restart") || !strings.Contains(lowerMsg, "credential-store discovery") {
		t.Fatalf("disconnect message missing restart semantics: %q", msg)
	}
	if _, err := os.Stat(filepath.Join(a.dir, connectionFile)); !os.IsNotExist(err) {
		t.Fatalf("connection file still exists: %v", err)
	}
	if has, err := HasSavedConnection(a.dir); err != nil || has {
		t.Fatalf("expected no saved connection after disconnect, got has=%v err=%v", has, err)
	}

	// Synchronized preferences and pre-existing local credentials remain intact.
	settingsBytes, err := os.ReadFile(filepath.Join(a.dir, "settings.json"))
	if err != nil || string(settingsBytes) != `{"theme":"dark"}` {
		t.Fatalf("local settings lost or altered: %q %v", string(settingsBytes), err)
	}
	localAfter := openStore(t, a.dir)
	localAccounts, err := localAfter.ListAccounts(ctx)
	if err != nil || len(localAccounts) != 1 || localAccounts[0].ProviderID != "anthropic" {
		t.Fatalf("pre-existing local credentials altered: %+v %v", localAccounts, err)
	}
	if err := localAfter.Close(); err != nil {
		t.Fatalf("close local store after disconnect: %v", err)
	}

	// Broker-hosted credentials, selection, quota state, and preferences are untouched.
	var hostedSettings item
	if err := b.request(ctx, http.MethodGet, "/v1/items/settings.json", "", nil, &hostedSettings); err != nil || string(hostedSettings.Data) != `{"theme":"dark"}` {
		t.Fatalf("hosted settings changed: %+v %v", hostedSettings, err)
	}
	hostedAccounts, err := hostedStore.ListAccounts(ctx)
	if err != nil || len(hostedAccounts) != 2 {
		t.Fatalf("hosted accounts changed: %+v %v", hostedAccounts, err)
	}
	activeFound := false
	for _, acct := range hostedAccounts {
		if acct.AccountKey != nil && *acct.AccountKey == "acct-b" && acct.Active {
			activeFound = true
		}
	}
	if !activeFound {
		t.Fatalf("hosted selection changed: %+v", hostedAccounts)
	}
	blockedUntil, err := hostedStore.GetAccountBlockedUntil(ctx, "openai", new("acct-a"), []string{"quota"})
	if err != nil || blockedUntil == nil || *blockedUntil != blockUntil {
		t.Fatalf("hosted quota block changed: %v %v", blockedUntil, err)
	}

	// Simulate restart with no broker environment override: discovery reverts to local-only,
	// does not contact the broker, and does not copy hosted credentials to local SQLite.
	ai.CredentialStoreFactory = nil
	server.Close()
	reconnected, err := connect(ctx, a.dir)
	if err != nil || reconnected != nil {
		t.Fatalf("restart unexpectedly reconnected to broker: %v %v", reconnected, err)
	}
	restartedStore, err := ai.OpenCredentialStore(a.dir)
	if err != nil {
		t.Fatalf("open credential store after restart: %v", err)
	}
	defer restartedStore.Close()
	restartedAccounts, err := restartedStore.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("list accounts after restart: %v", err)
	}
	if len(restartedAccounts) != 1 || restartedAccounts[0].ProviderID != "anthropic" || restartedAccounts[0].AccountKey == nil || *restartedAccounts[0].AccountKey != "local-only" {
		t.Fatalf("post-restart store read hosted or lost local accounts: %+v", restartedAccounts)
	}
}

// TestDisconnectCancellationAndRepeatedIdempotency pins that a cancelled
// disconnect leaves the saved file intact, and repeated disconnects are safe.
func TestDisconnectCancellationAndRepeatedIdempotency(t *testing.T) {
	setupEnv(t)
	dir := t.TempDir()
	connPath := filepath.Join(dir, connectionFile)
	original := `{"url":"https://sync.example.com","secret":"top-secret-value"}`
	mustWrite(t, connPath, original)

	cancelledCtx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	if _, err := disconnect(cancelledCtx, dir); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	data, err := os.ReadFile(connPath)
	if err != nil || string(data) != original {
		t.Fatalf("cancelled disconnect modified connection file: %q %v", string(data), err)
	}

	first, err := disconnect(context.Background(), dir)
	if err != nil || !first.Removed {
		t.Fatalf("first disconnect failed: %+v %v", first, err)
	}
	second, err := disconnect(context.Background(), dir)
	if err != nil || second.Removed {
		t.Fatalf("second disconnect should be an idempotent no-op: %+v %v", second, err)
	}
	if msg := second.Message(); strings.Contains(msg, "top-secret-value") {
		t.Fatalf("repeated disconnect leaked secret: %q", msg)
	}
}

// TestDisconnectEnvironmentOverrides ensures env-only connections are not
// reported as device-local saved connections and remaining env overrides prevent
// claiming the client is disconnected.
func TestDisconnectEnvironmentOverrides(t *testing.T) {
	t.Run("env-only", func(t *testing.T) {
		setupEnv(t)
		dir := t.TempDir()
		t.Setenv(EnvURL, "https://env.example.com")
		t.Setenv(EnvToken, "env-secret-value")

		has, err := HasSavedConnection(dir)
		if err != nil || has {
			t.Fatalf("env-only connection reported as saved local connection: has=%v err=%v", has, err)
		}
		res, err := disconnect(context.Background(), dir)
		if err != nil || res.Removed || !slices.Equal(res.EnvOverrides, []string{EnvURL, EnvToken}) {
			t.Fatalf("unexpected result: %+v %v", res, err)
		}
		msg := res.Message()
		if strings.Contains(strings.ToLower(msg), "disconnected") {
			t.Fatalf("env-override result claimed disconnected: %q", msg)
		}
		if strings.Contains(msg, "env-secret-value") {
			t.Fatalf("env-override result leaked secret: %q", msg)
		}
	})

	t.Run("saved-plus-env", func(t *testing.T) {
		setupEnv(t)
		dir := t.TempDir()
		secretFile := filepath.Join(t.TempDir(), "broker-token")
		if err := os.WriteFile(secretFile, []byte("mounted-secret-value\n"), 0o600); err != nil {
			t.Fatalf("write secret file: %v", err)
		}
		mustWrite(t, filepath.Join(dir, connectionFile), `{"url":"https://saved.example.com","secret":"saved-secret-value"}`)
		t.Setenv(EnvURL, "https://env.example.com")
		t.Setenv(EnvTokenFile, secretFile)

		has, err := HasSavedConnection(dir)
		if err != nil || !has {
			t.Fatalf("expected saved local connection when file exists: has=%v err=%v", has, err)
		}
		res, err := disconnect(context.Background(), dir)
		if err != nil || !res.Removed || !slices.Equal(res.EnvOverrides, []string{EnvURL, EnvTokenFile}) {
			t.Fatalf("unexpected result: %+v %v", res, err)
		}
		if _, err := os.Stat(filepath.Join(dir, connectionFile)); !os.IsNotExist(err) {
			t.Fatalf("saved connection file was not removed: %v", err)
		}
		msg := res.Message()
		if strings.Contains(strings.ToLower(msg), "disconnected") {
			t.Fatalf("env-override result claimed disconnected: %q", msg)
		}
		if strings.Contains(msg, "mounted-secret-value") || strings.Contains(msg, "saved-secret-value") {
			t.Fatalf("env-override result leaked secret: %q", msg)
		}
		if !strings.Contains(msg, EnvURL) || !strings.Contains(msg, EnvTokenFile) {
			t.Fatalf("expected env var names in result: %q", msg)
		}
	})
}
