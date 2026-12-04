package coding

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

const devinResetLimitMessage = "Reached free model rate limit. Please switch to a different model. Your limit will reset in 22 minutes (at 14:36 UTC)."

type devinResetFixtureServer struct {
	*httptest.Server
	chatCalls atomic.Int32
}

func newDevinResetFixtureServer(t *testing.T) *devinResetFixtureServer {
	t.Helper()
	fixture := &devinResetFixtureServer{}
	fixture.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/exa.api_server_pb.ApiServerService/GetChatMessage" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fixture.chatCalls.Add(1)
		w.Header().Set("Content-Type", "application/connect+proto")
		trailer := `{"error":{"code":"resource_exhausted","message":"` + devinResetLimitMessage + `","details":[]}}`
		_, _ = w.Write(devinResetConnectFrame([]byte(trailer), 0x02))
	}))
	t.Cleanup(fixture.Close)
	return fixture
}

func devinResetConnectFrame(payload []byte, flags byte) []byte {
	frame := make([]byte, 5+len(payload))
	frame[0] = flags
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

func newDevinResetSession(t *testing.T, baseURL string, waitForUsageReset bool) *Session {
	t.Helper()
	cwd, dir := t.TempDir(), t.TempDir()
	modelsJSON, err := json.Marshal(map[string]any{
		"providers": map[string]any{
			"devin-fixture": map[string]any{
				"api":     string(ai.APIDevinAgent),
				"baseUrl": baseURL,
				"apiKey":  "fixture-key",
				"models": []any{
					map[string]any{
						"id":            "swe-2-medium",
						"name":          "SWE 2 Medium",
						"contextWindow": 128000,
						"maxTokens":     1024,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), modelsJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	settings := Settings{
		Retry: &icodingagent.RetrySettingsJSON{
			Enabled:           new(true),
			MaxRetries:        new(2),
			BaseDelayMs:       new(500),
			MaxAgentDelayMs:   new(8_000),
			MaxDelayMs:        new(300_000),
			WaitForUsageReset: new(waitForUsageReset),
		},
	}
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:             cwd,
		AgentDir:        dir,
		SettingsManager: NewInMemorySettingsManager(settings),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(services.Close)

	model, err := BuildModel("devin-fixture/swe-2-medium", services)
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewSession(services, SessionOptions{
		Model:          model,
		ResourceLoader: NoResources,
		NoTools:        "all",
		NoSession:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func captureDevinRetryStarts(t *testing.T, session *Session) chan agent.AutoRetryStartEvent {
	t.Helper()
	retryStarts := make(chan agent.AutoRetryStartEvent, 1)
	unsubscribe := session.Subscribe(func(event agent.AgentEvent) {
		if start, ok := event.(agent.AutoRetryStartEvent); ok {
			select {
			case retryStarts <- start:
			default:
			}
		}
	})
	t.Cleanup(unsubscribe)
	return retryStarts
}

func TestSessionDevinUsageResetWaitsForProviderDeadline(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	server := newDevinResetFixtureServer(t)
	session := newDevinResetSession(t, server.URL, true)
	retryStarts := captureDevinRetryStarts(t, session)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sendDone := make(chan error, 1)
	go func() {
		_, err := session.Send(ctx, "hit the Devin free model limit")
		sendDone <- err
	}()

	var start agent.AutoRetryStartEvent
	select {
	case start = <-retryStarts:
	case <-time.After(3 * time.Second):
		t.Fatal("provider recovery did not schedule a retry")
	}
	if !strings.Contains(start.Reason, "devin-fixture") || !strings.Contains(start.Reason, "rate limit") {
		t.Fatalf("retry reason = %q, want devin-fixture rate limit", start.Reason)
	}
	if start.DelayMs < int((21*time.Minute).Milliseconds()) || start.DelayMs > int((22*time.Minute).Milliseconds()) {
		t.Fatalf("retry delay = %dms, want about 22 minutes", start.DelayMs)
	}

	time.Sleep(300 * time.Millisecond)
	if calls := server.chatCalls.Load(); calls != 1 {
		cancel()
		t.Fatalf("provider calls before reset = %d, want 1", calls)
	}
	cancel()
	select {
	case err := <-sendDone:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("send after cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled provider recovery did not finish")
	}
}

func TestSessionDevinUsageResetStopsWhenPolicyDisallowsWait(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	server := newDevinResetFixtureServer(t)
	session := newDevinResetSession(t, server.URL, false)
	retryStarts := captureDevinRetryStarts(t, session)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sendDone := make(chan error, 1)
	go func() {
		_, err := session.Send(ctx, "hit the Devin free model limit")
		sendDone <- err
	}()

	select {
	case err := <-sendDone:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case start := <-retryStarts:
		cancel()
		t.Fatalf("retry scheduled despite waitForUsageReset=false: %+v", start)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("policy-denied provider recovery did not finish")
	}

	if calls := server.chatCalls.Load(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
	last := lastAssistantMessage(session.Messages())
	if last == nil || last.StopReason != ai.StopReasonError || !strings.Contains(last.ErrorMessage, devinResetLimitMessage) {
		t.Fatalf("final assistant = %+v, want original Devin limit error", last)
	}
}
