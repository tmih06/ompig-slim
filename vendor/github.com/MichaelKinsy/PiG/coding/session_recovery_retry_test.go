package coding

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

func codexFixtureJWT(t *testing.T) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	claims, err := json.Marshal(map[string]any{
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct_fixture"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"
}

// TestSessionRetriesCodexOverloadedWithTenSecondCap verifies that Codex
// server_is_overloaded events carrying >300s retry_after hints are capped at
// 10s so the default 300s maxDelayMs ceiling allows automatic recovery instead
// of stopping with zero retries or stalling for 5+ minutes.
func TestSessionRetriesCodexOverloadedWithTenSecondCap(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())

	var mu sync.Mutex
	var callTimes []time.Time

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		callTimes = append(callTimes, time.Now())
		attempt := len(callTimes)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if attempt == 1 {
			_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"message\":\"Our servers are currently overloaded. Please try again later.\",\"retry_after\":361}}\n\n") // response write after headers
			return
		}
		for _, frame := range []string{
			`{"type":"response.created","response":{"id":"resp_ok","status":"in_progress"}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_ok","role":"assistant","content":[]}}`,
			`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"CODEX_RETRY_OK"}`,
			`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"CODEX_RETRY_OK"}`,
			`{"type":"response.completed","response":{"id":"resp_ok","status":"completed","output":[{"type":"message","id":"msg_ok","role":"assistant","status":"completed","content":[{"type":"output_text","text":"CODEX_RETRY_OK"}]}],"usage":{"input_tokens":5,"output_tokens":3}}}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame) // response write after headers
		}
	}))
	defer server.Close()

	cwd, dir := t.TempDir(), t.TempDir()
	modelsJSON, err := json.Marshal(map[string]any{
		"providers": map[string]any{
			"codex-retry-fixture": map[string]any{
				"api":     string(ai.APIOpenAICodexResponses),
				"baseUrl": server.URL + "/backend-api",
				"apiKey":  codexFixtureJWT(t),
				"models": []any{
					map[string]any{
						"id":            "gpt-5-codex",
						"name":          "gpt-5-codex",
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
		Transport: string(ai.TransportSSE),
		Retry: &icodingagent.RetrySettingsJSON{
			Enabled:         new(true),
			MaxRetries:      new(2),
			BaseDelayMs:     new(500),
			MaxAgentDelayMs: new(8_000),
			MaxDelayMs:      new(300_000),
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
	defer services.Close()

	model, err := BuildModel("codex-retry-fixture/gpt-5-codex", services)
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
	defer func() { _ = session.Close() }() // test cleanup

	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	if _, err := session.Send(ctx, "retry overloaded codex"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	recorded := append([]time.Time(nil), callTimes...)
	mu.Unlock()
	if len(recorded) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(recorded))
	}
	elapsed := recorded[1].Sub(recorded[0])
	if elapsed < 9*time.Second || elapsed >= 15*time.Second {
		t.Fatalf("overloaded retry elapsed = %v, want ~10s", elapsed)
	}
	last := lastAssistantMessage(session.Messages())
	if last == nil || last.StopReason != ai.StopReasonStop {
		t.Fatalf("final assistant = %+v, want stop", last)
	}
}
