package codingagent

import (
	"context"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// ACP harnesses carry their account location in OAuthAuth.Env. This pins the
// request-auth contract those harnesses rely on: a routed account key resolves
// exactly that row, never the provider's selected sibling.
func TestNativeProviderAuthEnvFollowsTheExplicitAccountKey(t *testing.T) {
	dir := t.TempDir()
	store, err := ai.OpenLocalCredentialStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	registry := NewModelRegistry(dir)
	registry.SetCredentialStore(store)
	providerID := "acp-fixture"
	provider := &ai.ModelsProvider{
		ID:   providerID,
		Name: "Fixture ACP",
		Auth: ai.ProviderAuth{OAuth: &ai.OAuthAuth{
			Refresh: func(_ context.Context, credential ai.Credential) (ai.Credential, error) { return credential, nil },
			ToAuth:  func(ai.Credential) (ai.ModelAuth, error) { return ai.ModelAuth{APIKey: "harness-sign-in"}, nil },
			Env: func(credential ai.Credential) map[string]string {
				return map[string]string{"FIXTURE_PROFILE": credential.AccountID}
			},
		}},
		GetModels: func() ([]*ai.Model, error) { return nil, nil },
	}
	if err := registry.RegisterNativeModelsProvider(provider); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"account-a", "account-b"} {
		credential := ai.Credential{Type: ai.CredentialOAuth, AccountID: key}
		credential.ClearExpires()
		if _, err := store.SaveAccount(t.Context(), providerID, &key, credential); err != nil {
			t.Fatal(err)
		}
	}
	key := "account-b"
	resolved, err := registry.ResolveRegistryProviderAuth(t.Context(), providerID, ai.WithAccountKey(ai.AuthResolutionOverrides{}, &key))
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || resolved.Env["FIXTURE_PROFILE"] != "account-b" {
		t.Fatalf("resolved auth = %+v", resolved)
	}
}

// TestACPAccountWithoutUsableProfileIsNotRouted pins machine-local artifact
// ownership: a synchronized row whose harness profile is absent here must be
// skipped in candidate selection, not fail a request and write a shared auth
// block that also suppresses the machine where that profile exists.
func TestACPAccountWithoutUsableProfileIsNotRouted(t *testing.T) {
	dir := t.TempDir()
	store, err := ai.OpenLocalCredentialStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	registry := NewModelRegistry(dir)
	registry.SetCredentialStore(store)
	providerID := "acp-fixture-artifacts"
	provider := &ai.ModelsProvider{
		ID:   providerID,
		Name: "Fixture ACP",
		Auth: ai.ProviderAuth{OAuth: &ai.OAuthAuth{
			Refresh: func(_ context.Context, credential ai.Credential) (ai.Credential, error) { return credential, nil },
			ToAuth: func(credential ai.Credential) (ai.ModelAuth, error) {
				if credential.AccountID == "missing" {
					return ai.ModelAuth{}, ai.NewModelsError(ai.ModelsErrorOAuth, "profile is missing", nil)
				}
				return ai.ModelAuth{APIKey: "harness-sign-in"}, nil
			},
		}},
		GetModels: func() ([]*ai.Model, error) { return nil, nil },
	}
	if err := registry.RegisterNativeModelsProvider(provider); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"missing", "present"} {
		credential := ai.Credential{Type: ai.CredentialOAuth, AccountID: key}
		credential.ClearExpires()
		if _, err := store.SaveAccount(t.Context(), providerID, &key, credential); err != nil {
			t.Fatal(err)
		}
	}
	model := &ai.Model{ID: "fixture-model", ProviderMeta: ai.ProviderMetadata{ProviderID: providerID, API: ai.APIOpenAICompletions}}
	candidates, err := registry.AccountRouter().Candidates(t.Context(), model, ai.AccountRouteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].AccountKey == nil || *candidates[0].AccountKey != "present" {
		t.Fatalf("candidates = %+v", candidates)
	}
	if removed, err := store.DeleteAccount(t.Context(), providerID, "present"); err != nil || !removed {
		t.Fatalf("delete present account removed=%t err=%v", removed, err)
	}
	if _, err := registry.AccountRouter().Candidates(t.Context(), model, ai.AccountRouteRequest{}); err == nil || !strings.Contains(err.Error(), "profile is missing") {
		t.Fatalf("missing-only candidates err=%v, want the machine-local import instruction", err)
	}
}
