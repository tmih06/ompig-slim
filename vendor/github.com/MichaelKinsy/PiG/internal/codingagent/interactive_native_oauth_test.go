package codingagent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestNativeOAuthProviderAppearsInLoginList(t *testing.T) {
	registry := NewModelRegistry(t.TempDir())
	method := &ai.OAuthAuth{Name: "Fixture native account"}
	provider := &ai.ModelsProvider{
		ID:   "fixture-native",
		Name: "Fixture Native",
		Auth: ai.ProviderAuth{OAuth: method},
		GetModels: func() ([]*ai.Model, error) {
			return []*ai.Model{{ID: "fixture-model", ProviderMeta: ai.ProviderMetadata{ProviderID: "fixture-native"}}}, nil
		},
	}
	if err := registry.RegisterNativeModelsProvider(provider); err != nil {
		t.Fatal(err)
	}
	m := &InteractiveMode{opts: InteractiveModeOptions{AgentDir: t.TempDir(), ModelRegistry: registry}}
	providers := m.getLoginProviderOptions(false)
	for _, listed := range providers {
		if listed.ID != "fixture-native" {
			continue
		}
		if listed.AuthType != "oauth" || listed.Name != "Fixture Native" || listed.Method != method {
			t.Fatalf("native OAuth listing = %+v", listed)
		}
		return
	}
	t.Fatalf("native OAuth provider missing from login list: %+v", providers)
}

func TestNativeOAuthLoginProviderPreservesOpaqueCredentialMetadata(t *testing.T) {
	credential := ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: "account-1",
		ProjectID: "project-1",
		Extra: map[string]json.RawMessage{
			"acpProfile": json.RawMessage(`"acp-accounts/claude/hash"`),
			"email":      json.RawMessage(`"user@example.test"`),
		},
	}
	credential.ClearExpires()
	adapter := nativeOAuthLoginProvider{
		id:   "fixture-native",
		name: "Fixture Native",
		method: &ai.OAuthAuth{Login: func(context.Context, ai.AuthInteraction, ai.LoginOptions) (ai.Credential, error) {
			return credential, nil
		}},
	}
	oauth, err := adapter.LoginInteraction(t.Context(), ai.AuthInteraction{}, ai.LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := ai.CredentialFromOAuth(oauth)
	if err != nil {
		t.Fatal(err)
	}
	if roundtrip.Type != ai.CredentialOAuth || roundtrip.AccountID != credential.AccountID || roundtrip.ProjectID != credential.ProjectID || roundtrip.HasExpires() {
		t.Fatalf("roundtrip = %+v", roundtrip)
	}
	if string(roundtrip.Extra["acpProfile"]) != `"acp-accounts/claude/hash"` || string(roundtrip.Extra["email"]) != `"user@example.test"` {
		t.Fatalf("metadata lost: %+v", roundtrip.Extra)
	}
}
