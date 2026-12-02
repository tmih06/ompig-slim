package broker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// TestRemoteMetadataCountsAccountsNotProviders preserves metadata semantics
// when count/existence reads use the broker's direct aggregate endpoints.
// Every call still queries live host state, including after logout.
func TestRemoteMetadataCountsAccountsNotProviders(t *testing.T) {
	client, _, _ := testClients(t)
	store := &remoteStore{client: client}
	ctx := context.Background()
	for _, key := range []string{"one", "two"} {
		if _, err := store.SaveAccount(ctx, "fixture", &key, ai.Credential{Type: ai.CredentialAPIKey, Key: key}); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := store.AccountCount(); err != nil || count != 2 {
		t.Fatal("metadata collapsed accounts into providers", count, err)
	}
	if present, err := store.HasProvider(ctx, "fixture"); err != nil || !present {
		t.Fatal("stored provider missing", err)
	}
	if present, err := store.HasProvider(ctx, "missing"); err != nil || present {
		t.Fatal("invented provider", err)
	}
	if err := store.Delete(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	if count, err := store.AccountCount(); err != nil || count != 0 {
		t.Fatal("metadata reused a stale snapshot", count, err)
	}
	if present, err := store.HasProvider(ctx, "fixture"); err != nil || present {
		t.Fatal("logged-out provider still present", err)
	}
}

func TestRemoteModifyPreservesBrokerOwnedRefreshForMetadata(t *testing.T) {
	client, _, server := testClients(t)
	host := server.Config.Handler.(*Store)
	store := &remoteStore{client: client}
	ctx := context.Background()
	key := "account"
	if _, err := host.vault.SaveAccount(ctx, "fixture", &key, ai.Credential{Type: ai.CredentialOAuth, Access: "access", Refresh: "private-refresh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ModifyAccount(ctx, "fixture", &key, func(current *ai.Credential) (*ai.Credential, error) {
		ai.SetCredentialAutoReset(current, true)
		return current, nil
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := host.vault.ReadAccount(ctx, "fixture", &key)
	if err != nil || saved == nil || saved.Refresh != "private-refresh" || !ai.CredentialAutoResetEnabled(*saved) {
		t.Fatalf("metadata edit lost broker credential: %+v %v", saved, err)
	}
}

func TestRemoteReadDoesNotChangeCachedCredential(t *testing.T) {
	client, _, server := testClients(t)
	host := server.Config.Handler.(*Store)
	store := &remoteStore{client: client}
	ctx := t.Context()
	key := "account"
	if _, err := host.vault.SaveAccount(ctx, "fixture", &key, ai.Credential{Type: ai.CredentialAPIKey, Key: "original"}); err != nil {
		t.Fatal(err)
	}
	first, err := store.ReadAccount(ctx, "fixture", &key)
	if err != nil || first == nil || first.Key != "original" {
		t.Fatal("initial read failed", err)
	}
	first.Key = "changed locally"
	second, err := store.ReadAccount(ctx, "fixture", &key)
	if err != nil || second == nil || second.Key != "original" {
		t.Fatal("editing the returned credential changed the cached value", err)
	}
}

func TestRemoteCredentialReadsShareAStartupSnapshot(t *testing.T) {
	var snapshots atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/snapshot" {
			snapshots.Add(1)
		}
		w.Write([]byte(`[]`))
	}))
	defer server.Close()
	client := &Client{base: server.URL, http: server.Client()}
	installManualClock(client)
	store := &remoteStore{client: client}
	ctx := context.Background()
	if _, err := store.Read(ctx, "provider-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, "provider-b"); err != nil {
		t.Fatal(err)
	}
	if got := snapshots.Load(); got != 1 {
		t.Fatalf("startup credential reads fetched %d snapshots, want 1", got)
	}
}

// TestRemoteMetadataRejectsInvalidSnapshot keeps metadata decode failures from
// exposing partially decoded account counts or silently reporting absence.
func TestRemoteMetadataRejectsInvalidSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"providerId":"fixture","type":"api_key"},{"providerId":false}]`))
	}))
	defer server.Close()
	store := &remoteStore{client: &Client{base: server.URL, http: server.Client()}}
	if count, err := store.AccountCount(); err == nil || count != 0 {
		t.Fatal("invalid snapshot produced a partial count", count, err)
	}
	if present, err := store.HasProvider(context.Background(), "fixture"); err == nil || present {
		t.Fatal("invalid snapshot produced provider metadata", present, err)
	}
}
