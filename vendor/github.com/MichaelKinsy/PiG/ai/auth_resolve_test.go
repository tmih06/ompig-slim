package ai

import (
	"context"
	"testing"
)

func TestExplicitAccountDoesNotFallBackToAmbientAPIKey(t *testing.T) {
	store, err := OpenLocalCredentialStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	auth := ProviderAuth{APIKey: &APIKeyAuth{
		Name: "ambient",
		Resolve: func(context.Context, APIKeyAuthInput) (*AuthResult, error) {
			return &AuthResult{Auth: ModelAuth{APIKey: "ambient-key"}, Source: "ambient"}, nil
		},
	}}
	key := "missing-account"
	result, err := ResolveProviderAuth(t.Context(), "fixture", auth, store, AuthContext{}, WithAccountKey(AuthResolutionOverrides{}, &key))
	if err == nil || result != nil {
		t.Fatalf("missing exact account resolved result=%+v err=%v", result, err)
	}
}
