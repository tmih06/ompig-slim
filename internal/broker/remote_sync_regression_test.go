package broker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
)

// brokerOAuthTransport models Google's rejection of a redacted refresh token.
// It never sends requests or fixture credentials to a real provider.
type brokerOAuthTransport struct{ calls atomic.Int32 }

// RoundTrip accepts only the host's private refresh and returns a fresh grant.
func (transport *brokerOAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.String() != "https://oauth2.googleapis.com/token" {
		return nil, fmt.Errorf("unexpected OAuth endpoint")
	}
	if err := request.ParseForm(); err != nil {
		return nil, err
	}
	transport.calls.Add(1)
	status, body := 200, `{"access_token":"fresh-access","expires_in":3600}`
	if request.Form.Get("refresh_token") != "host-only-refresh" {
		status, body = 400, `{"error":"invalid_grant","error_description":"Bad Request"}`
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

// TestRegistryRefreshUsesBroker pins the real session registry boundary, which
// sits between inference auth and the runtime-key overlay around the remote store.
func TestRegistryRefreshUsesBroker(t *testing.T) {
	for _, scenario := range []struct {
		name, provider    string
		key               *string
		expires           int64
		force, runtimeKey bool
	}{
		{name: "expired-antigravity", provider: ai.GoogleAntigravityProviderID, expires: 1},
		{name: "expired-gemini", provider: ai.GoogleGeminiCliProviderID, expires: 1},
		{name: "named-account", provider: ai.GoogleAntigravityProviderID, key: new("requested"), expires: 1},
		{name: "near-expiry", provider: ai.GoogleAntigravityProviderID, expires: time.Now().Add(time.Minute).UnixMilli()},
		{name: "forced-recovery", provider: ai.GoogleAntigravityProviderID, expires: time.Now().Add(time.Hour).UnixMilli(), force: true},
		{name: "valid-access", provider: ai.GoogleAntigravityProviderID, expires: time.Now().Add(time.Hour).UnixMilli()},
		{name: "runtime-key", provider: ai.GoogleAntigravityProviderID, expires: 1, runtimeKey: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			client, _, server := testClients(t)
			store := &remoteStore{client: client}
			transport := &brokerOAuthTransport{}
			previous := http.DefaultClient
			http.DefaultClient = &http.Client{Transport: transport}
			t.Cleanup(func() { http.DefaultClient = previous })
			ctx := context.Background()
			if _, err := store.SaveAccount(ctx, scenario.provider, scenario.key, ai.Credential{Type: ai.CredentialOAuth, Access: "original-access", Refresh: "host-only-refresh", Expires: scenario.expires, ProjectID: "fixture-project"}); err != nil {
				t.Fatal(err)
			}
			// Leave a different account selected: exact-account refresh must not
			// borrow its grant or change the broker's shared selection.
			if scenario.key != nil {
				if _, err := store.SaveAccount(ctx, scenario.provider, new("selected"), ai.Credential{Type: ai.CredentialOAuth, Access: "other-access", Refresh: "other-refresh", Expires: 1, ProjectID: "other-project"}); err != nil {
					t.Fatal(err)
				}
			}
			installRemoteStore(client)
			services, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{AgentDir: client.dir, CWD: client.dir, ProjectTrusted: new(false)})
			if err != nil {
				t.Fatal(err)
			}
			defer services.Close()
			overrides := ai.AuthResolutionOverrides{ForceOAuthRefresh: scenario.force}
			if scenario.key != nil {
				overrides = ai.WithAccountKey(overrides, scenario.key)
			}
			want, wantCalls := "fresh-access", int32(1)
			if !scenario.force && scenario.expires > time.Now().Add(10*time.Minute).UnixMilli() {
				want, wantCalls = "original-access", 0
			}
			if scenario.runtimeKey {
				services.Registry().SetRuntimeAPIKey(scenario.provider, "explicit-runtime-key")
				want, wantCalls = "explicit-runtime-key", 0
			}
			resolved, err := services.Registry().ResolveRegistryProviderAuth(ctx, scenario.provider, overrides)
			if err != nil || resolved == nil || !strings.Contains(resolved.Auth.APIKey, want) {
				t.Fatalf("session must refresh through broker, not send redaction to Google: %v, %v", resolved, err)
			}
			if transport.calls.Load() != wantCalls {
				t.Fatalf("refresh exchanges = %d, want %d", transport.calls.Load(), wantCalls)
			}
			host := server.Config.Handler.(*Store)
			raw, err := host.vault.ReadAccount(ctx, scenario.provider, scenario.key)
			if err != nil || raw == nil || raw.Refresh != "host-only-refresh" || raw.ProjectID != "fixture-project" {
				t.Fatal("refresh lost host credential or project binding", err)
			}
			if scenario.key != nil {
				selected, err := host.vault.Read(ctx, scenario.provider)
				if err != nil || selected == nil || selected.Access != "other-access" {
					t.Fatal("exact refresh changed selected account", err)
				}
			}
		})
	}
}

// TestPreferenceConflictDoesNotStopOtherFiles pins independent document sync:
// conflicting settings must not prevent keybindings or models from propagating.
func TestPreferenceConflictDoesNotStopOtherFiles(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"a":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"b":true}`)
	mustWrite(t, filepath.Join(a.dir, "keybindings.json"), `{"app.interrupt":"ctrl+x"}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err == nil {
		t.Fatal("conflict was hidden")
	}
	data, err := readLocal(filepath.Join(b.dir, "keybindings.json"))
	if err != nil || string(data) != `{"app.interrupt":"ctrl+x"}` {
		t.Fatalf("independent keybindings did not sync: %s, %v", data, err)
	}
}

// TestEmptyHostedFileSurvivesReconciliation proves zero-byte content is not
// collapsed into a deletion: hosted empty content can be restored by conflict
// resolution, and a later local deletion remains a distinct syncable edit.
func TestEmptyHostedFileSurvivesReconciliation(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	name := "models.yml"
	mustWrite(t, filepath.Join(a.dir, name), "model: base\n")
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, name), "")
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(b.dir, name)); err != nil {
		t.Fatal(err)
	}

	conflicts := make(chan any, 1)
	b.conflicts = conflicts
	done := make(chan error, 1)
	go func() { done <- b.syncFiles(ctx) }()
	conflictValue := <-conflicts
	conflict, ok := conflictValue.(interface {
		ResolveConflict(string) error
	})
	if !ok {
		t.Fatalf("conflict payload type %T does not implement the consumer interface", conflictValue)
	}
	if err := conflict.ResolveConflict("hosted"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(b.dir, name))
	if err != nil || len(data) != 0 {
		t.Fatalf("empty hosted file was not restored as an empty file: len=%d err=%v", len(data), err)
	}

	if err := os.Remove(filepath.Join(b.dir, name)); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	var remote item
	if err := b.request(ctx, "GET", "/v1/items/"+name, "", nil, &remote); err != nil {
		t.Fatal(err)
	}
	if remote.Data != nil {
		t.Fatalf("deleting the empty file did not propagate a tombstone: len=%d", len(remote.Data))
	}
}

// TestConflictChoiceCommitsTheSelectedCopy proves the interactive resolver
// completes a blocked CAS attempt without losing the chosen local bytes.
func TestConflictChoiceCommitsTheSelectedCopy(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"host":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"local":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	conflicts := make(chan any, 1)
	b.conflicts = conflicts
	done := make(chan error, 1)
	go func() { done <- b.syncFiles(ctx) }()
	conflictValue := <-conflicts
	conflict, ok := conflictValue.(interface {
		ConflictName() string
		ResolveConflict(string) error
	})
	if !ok {
		t.Fatalf("conflict payload type %T does not implement the consumer interface", conflictValue)
	}
	if conflict.ConflictName() != "settings.json" {
		t.Fatalf("wrong conflict document: %q", conflict.ConflictName())
	}
	if err := conflict.ResolveConflict("local"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := readLocal(filepath.Join(a.dir, "settings.json")); err != nil || string(got) != `{"local":true}` {
		t.Fatalf("local choice was not committed: %s, %v", got, err)
	}
}

// TestHostedDeletionConflictRemovesTheLocalCopy proves a tombstone choice is
// applied as a deletion rather than written back as zero-byte content.
func TestHostedDeletionConflictRemovesTheLocalCopy(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	name := "settings.json"
	path := filepath.Join(b.dir, name)
	mustWrite(t, filepath.Join(a.dir, name), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
		t.Fatal(err)
	}
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, `{"local":true}`)

	conflicts := make(chan any, 1)
	b.conflicts = conflicts
	done := make(chan error, 1)
	go func() { done <- b.syncFiles(ctx) }()
	conflictValue := <-conflicts
	conflict, ok := conflictValue.(interface {
		ResolveConflict(string) error
	})
	if !ok {
		t.Fatalf("conflict payload type %T does not implement the consumer interface", conflictValue)
	}
	if err := conflict.ResolveConflict("hosted"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hosted tombstone left local file in place: %v", err)
	}
}

// TestConflictCancelReleasesResolver proves dismissing the interactive choice
// leaves both copies intact without trapping the UI caller inside Resolve.
func TestConflictCancelReleasesResolver(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"host":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"local":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	conflicts := make(chan any, 1)
	b.conflicts = conflicts
	done := make(chan error, 1)
	go func() { done <- b.syncFiles(ctx) }()
	conflictValue := <-conflicts
	conflict, ok := conflictValue.(interface {
		ResolveConflict(string) error
	})
	if !ok {
		t.Fatalf("conflict payload type %T does not implement the consumer interface", conflictValue)
	}
	resolved := make(chan error, 1)
	go func() { resolved <- conflict.ResolveConflict("cancel") }()
	select {
	case err := <-resolved:
		if err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Fatalf("cancel resolution err=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel trapped the resolver")
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("sync after cancel err=%v", err)
	}
	if got, err := readLocal(filepath.Join(b.dir, "settings.json")); err != nil || string(got) != `{"local":true}` {
		t.Fatalf("cancel changed the local copy: %s, %v", got, err)
	}
}

// TestConflictDeliveryHonorsCancellation proves a full resolver queue cannot
// keep shutdown waiting behind a poll that no interactive consumer will drain.
func TestConflictDeliveryHonorsCancellation(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"host":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"local":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}

	conflicts := make(chan any, 1)
	conflicts <- struct{}{}
	b.conflicts = conflicts
	blocked, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.syncFiles(blocked) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("sync err=%v, want context cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a full conflict queue blocked cancellation")
	}
}

// TestStartReportsConflictWithoutInteractiveResolver proves startup and the
// exit flush do not wait for a resolution no non-interactive command can give.
func TestStartReportsConflictWithoutInteractiveResolver(t *testing.T) {
	a, b, server := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"host":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"local":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "sync-secret")
	var report lockedReport
	conflicts := make(chan any, 1)
	finish, err := Start(context.Background(), b.dir, &report, nil, conflicts)
	if err != nil || finish == nil {
		t.Fatalf("conflicted startup did not stay usable: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(report.String(), "sync conflict") {
		if time.Now().After(deadline) {
			t.Fatalf("conflict was not reported: %q", report.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	done := make(chan error, 1)
	go func() { done <- finish() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("unresolved conflict failed shutdown before initial success: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown waited for a conflict resolution without an interactive owner")
	}
}

// TestStartRecoversAfterBrokerOutage exercises the owned five-second worker,
// not just a manual syncFiles call or shutdown flush. Reconnection must not open
// a local credential mirror while the host is unavailable.
func TestStartRecoversAfterBrokerOutage(t *testing.T) {
	a, b, host := testClients(t)
	var available atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !available.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		host.Config.Handler.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	t.Setenv(EnvURL, proxy.URL)
	t.Setenv(EnvToken, b.token)
	var report lockedReport
	finish, err := Start(context.Background(), b.dir, &report, nil)
	if err != nil || finish == nil {
		t.Fatalf("startup outage disabled retries: %v", err)
	}
	t.Cleanup(func() { _ = finish() })
	pending := time.NewTimer(2 * time.Second)
	for !strings.Contains(report.String(), "will retry") {
		select {
		case <-pending.C:
			t.Fatal("startup outage did not report pending synchronization")
		case <-time.After(10 * time.Millisecond):
		}
	}
	pending.Stop()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"recovered":true}`)
	if err := a.syncFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	available.Store(true)
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("background reconciliation never recovered")
		case <-poll.C:
			data, err := readLocal(filepath.Join(b.dir, "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(data) == `{"recovered":true}` {
				if err := finish(); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
	}
}

// TestStartRetriesPreferenceFailure ensures a recoverable startup conflict does
// not permanently disable background reconciliation or the normal-exit flush.
func TestStartRetriesPreferenceFailure(t *testing.T) {
	a, b, _ := testClients(t)
	ctx := context.Background()
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"base":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(a.dir, "settings.json"), `{"a":true}`)
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"b":true}`)
	if err := a.syncFiles(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMPIG_BROKER_URL", b.base)
	t.Setenv("OMPIG_BROKER_TOKEN", b.token)
	finish, err := Start(ctx, b.dir, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	if finish == nil {
		t.Fatal("startup preference conflict permanently disabled synchronization")
	}
	t.Cleanup(func() { _ = finish() })
	mustWrite(t, filepath.Join(b.dir, "settings.json"), `{"a":true}`)
	if err := finish(); err != nil {
		t.Fatal(err)
	}
}

type lockedReport struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (w *lockedReport) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(data)
}

func (w *lockedReport) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
