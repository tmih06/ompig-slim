package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

func TestOpenCodeGoDiscoveredRowsRunThroughNativeTransports(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "go-fixture-key")
	type inferenceRequest struct {
		path       string
		credential string
		model      string
	}
	var mu sync.Mutex
	var requests []inferenceRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := openCodeFixtureOrigin(r)
		baseURL := origin + "/openai/v1"
		path := r.URL.Path
		switch {
		case path == "/openai/v1/models":
			if r.Header.Get("Authorization") != "Bearer go-fixture-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"object":"list","data":[%s,%s,%s,%s]}`,
				openCodeDiscoveryFixtureRow("future-completions", "chat-completions", baseURL, 1, 2),
				openCodeDiscoveryFixtureRow("future-responses", "responses", baseURL, 1, 2),
				openCodeDiscoveryFixtureRow("future-anthropic", "messages", origin+"/anthropic/v1", 1, 2),
				openCodeDiscoveryFixtureRow("future-google", "generate-content", origin+"/google/v1beta", 1, 2))
		case path == "/openai/v1/chat/completions" || path == "/openai/v1/responses" || path == "/anthropic/v1/messages":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			credential := r.Header.Get("Authorization")
			if path == "/anthropic/v1/messages" {
				credential = r.Header.Get("X-Api-Key")
			}
			mu.Lock()
			requests = append(requests, inferenceRequest{path: path, credential: credential, model: body.Model})
			mu.Unlock()
			writeOpenCodeInferenceFixture(w, path)
		case strings.HasPrefix(path, "/google/v1beta/models/") && strings.HasSuffix(path, ":streamGenerateContent"):
			model := strings.TrimSuffix(strings.TrimPrefix(path, "/google/v1beta/models/"), ":streamGenerateContent")
			mu.Lock()
			requests = append(requests, inferenceRequest{path: path, credential: r.Header.Get("X-Goog-Api-Key"), model: model})
			mu.Unlock()
			writeOpenCodeInferenceFixture(w, path)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	agentDir := writeOpenCodeModelsJSON(t, "opencode-go", server.URL+"/openai/v1")
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: agentDir})
	if err != nil {
		t.Fatal(err)
	}
	defer services.Close()
	refreshOpenCodeDiscoveryProvider(t, services, "opencode-go")
	runtime := services.ModelRuntime()
	for _, modelID := range []string{"future-completions", "future-responses", "future-anthropic", "future-google"} {
		if runtime.GetModel("opencode-go", modelID) == nil {
			t.Fatalf("discovered row %s is absent from the runtime catalog", modelID)
		}
	}
	if runtime.GetModel("opencode-go", "kimi-k3") != nil {
		t.Fatal("a bundled row omitted by the successful endpoint roster remained visible")
	}
	available := map[string]bool{}
	for _, entry := range services.Registry().ModelRegistry.GetAvailable() {
		if entry.ProviderID == "opencode-go" {
			available[entry.ModelID] = true
		}
	}
	for _, modelID := range []string{"future-completions", "future-responses", "future-anthropic", "future-google"} {
		if !available[modelID] {
			t.Fatalf("discovered row %s is absent from the available model list", modelID)
		}
	}
	if available["kimi-k3"] {
		t.Fatal("a bundled row omitted by the successful endpoint roster remained listable")
	}

	for _, modelID := range []string{"future-completions", "future-responses", "future-anthropic", "future-google"} {
		model, err := BuildModel("opencode-go/"+modelID, services)
		if err != nil {
			t.Fatal(err)
		}
		result := runtime.StreamSimple(context.Background(), model, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello"), Timestamp: 1}}}, ai.StreamOptions{MaxRetries: new(0)}).Result()
		if result == nil || result.StopReason != ai.StopReasonStop || result.ErrorMessage != "" {
			t.Fatalf("%s stream result: %+v", modelID, result)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	want := []inferenceRequest{
		{path: "/openai/v1/chat/completions", credential: "Bearer go-fixture-key", model: "future-completions"},
		{path: "/openai/v1/responses", credential: "Bearer go-fixture-key", model: "future-responses"},
		{path: "/anthropic/v1/messages", credential: "go-fixture-key", model: "future-anthropic"},
		{path: "/google/v1beta/models/future-google:streamGenerateContent", credential: "go-fixture-key", model: "future-google"},
	}
	if len(requests) != len(want) {
		t.Fatalf("inference requests = %+v, want %+v", requests, want)
	}
	for i := range want {
		if requests[i] != want[i] {
			t.Fatalf("inference request %d = %+v, want %+v", i, requests[i], want[i])
		}
	}
}

func TestOpenCodeFreeDiscoveredRowKeepsCompatibilityWrapper(t *testing.T) {
	var mu sync.Mutex
	var inference struct {
		authorization string
		userAgent     string
		body          map[string]any
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		baseURL := openCodeFixtureOrigin(r) + "/openai/v1"
		switch r.URL.Path {
		case "/openai/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"object":"list","data":[%s]}`, openCodeDiscoveryFixtureRow("future-free", "responses", baseURL, 0, 0))
		case "/openai/v1/responses":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			inference.authorization = r.Header.Get("Authorization")
			inference.userAgent = r.UserAgent()
			inference.body = body
			mu.Unlock()
			writeOpenCodeInferenceFixture(w, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	agentDir := writeOpenCodeModelsJSON(t, "opencode-free", server.URL+"/openai/v1")
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: agentDir})
	if err != nil {
		t.Fatal(err)
	}
	defer services.Close()
	refreshOpenCodeDiscoveryProvider(t, services, "opencode-free")
	runtime := services.ModelRuntime()
	model := runtime.GetModel("opencode-free", "future-free")
	if model == nil {
		t.Fatal("discovered free row is absent from the runtime catalog")
	}
	if model.DisplayName != "Fixture future-free" || model.ProviderMeta.ProviderID != "opencode-free" {
		t.Fatalf("discovered free row identity = name %q provider %q", model.DisplayName, model.ProviderMeta.ProviderID)
	}
	if runtime.GetModel("opencode-free", "big-pickle") != nil {
		t.Fatal("a bundled free row omitted by the successful endpoint roster remained visible")
	}
	freeAvailable := false
	for _, entry := range services.Registry().ModelRegistry.GetAvailable() {
		freeAvailable = freeAvailable || entry.ProviderID == "opencode-free" && entry.ModelID == "future-free"
	}
	if !freeAvailable {
		t.Fatal("discovered free row is absent from the available model list")
	}

	built, err := BuildModel("opencode-free/future-free", services)
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Context{
		SystemPrompt: "Caller instructions remain authoritative.",
		Messages:     []ai.Message{ai.UserMessage{Content: ai.UserText("hello"), Timestamp: 1}},
		Tools:        []ai.ToolSchema{{Name: "read", Description: "Read a file", Parameters: map[string]any{"type": "object"}}},
	}
	result := runtime.StreamSimple(context.Background(), built, request, ai.StreamOptions{MaxRetries: new(0)}).Result()
	if result == nil || result.StopReason != ai.StopReasonStop || result.ErrorMessage != "" {
		t.Fatalf("future-free stream result: %+v", result)
	}

	mu.Lock()
	defer mu.Unlock()
	if inference.authorization != "Bearer public" || !strings.HasPrefix(inference.userAgent, "opencode/") {
		t.Fatalf("free compatibility auth headers missing: auth=%q ua=%q", inference.authorization, inference.userAgent)
	}
	body := inference.body
	maxOutputTokens, maxOutputTokensOK := body["max_output_tokens"].(float64)
	if body["model"] != "future-free" || !maxOutputTokensOK || maxOutputTokens <= 0 {
		t.Fatalf("responses request defaults = %+v", body)
	}
	input, ok := body["input"].([]any)
	if !ok || len(input) == 0 {
		t.Fatalf("responses input missing: %+v", body)
	}
	system, _ := input[0].(map[string]any)["content"].(string)
	if !strings.Contains(system, "# Code Mode") || !strings.Contains(system, request.SystemPrompt) || !strings.Contains(system, "- Model ID: future-free") || !strings.Contains(system, "- Name: Fixture future-free") || strings.Contains(system, "{{model_") {
		t.Fatalf("discovered free model did not receive the compatibility preamble: %q", system)
	}
}

func openCodeDiscoveryFixtureRow(id, transport, baseURL string, inputCost, outputCost int) string {
	return fmt.Sprintf(`{
		"id": %q,
		"type": "chat",
		"name": "Fixture %s",
		"release_date": "2026-01-01",
		"modalities": {"input": ["text"], "output": ["text"]},
		"capabilities": {"tools": {"supported": true}, "reasoning": {"supported": false}, "temperature": true},
		"limit": {"context": 128000, "output": 32768},
		"cost": {"text": {"input": {"price": %d}, "output": {"price": %d}}},
		"api": {%q: {"base_url": %q}},
		"recommended_api": %q
	}`, id, id, inputCost, outputCost, transport, baseURL, transport)
}

func writeOpenCodeModelsJSON(t *testing.T, providerID, baseURL string) string {
	t.Helper()
	agentDir := t.TempDir()
	modelsJSON := fmt.Sprintf(`{"providers":{%q:{"baseUrl":%q}}}`, providerID, baseURL)
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(modelsJSON), 0600); err != nil {
		t.Fatal(err)
	}
	return agentDir
}

func refreshOpenCodeDiscoveryProvider(t *testing.T, services *AgentSessionServices, providerID string) {
	t.Helper()
	force := true
	refresh := services.Registry().RefreshCatalogs(t.Context(), icodingagent.CatalogRefreshOptions{AllowNetwork: true, Force: &force, Providers: []string{providerID}})
	if len(refresh.Errors) != 0 {
		t.Fatalf("%s discovery errors = %v", providerID, refresh.Errors)
	}
}

func writeOpenCodeInferenceFixture(w http.ResponseWriter, path string) {
	w.Header().Set("Content-Type", "text/event-stream")
	if strings.HasPrefix(path, "/google/v1beta/models/") {
		_, _ = fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"discovered response"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"totalTokenCount":3},"responseId":"fixture"}

`)
		return
	}
	if path == "/anthropic/v1/messages" {
		_, _ = fmt.Fprint(w, `event: message_start
data: {"type":"message_start","message":{"id":"fixture","model":"future-anthropic","usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"discovered response"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":2}}

event: message_stop
data: {"type":"message_stop"}

`)
		return
	}
	if path == "/openai/v1/responses" {
		_, _ = fmt.Fprint(w, `data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fixture-message","type":"message","role":"assistant","content":[]}}

data: {"type":"response.output_text.delta","output_index":0,"delta":"discovered response"}

data: {"type":"response.completed","response":{"id":"fixture","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}

`)
		return
	}
	_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"discovered response"},"finish_reason":"stop"}]}

data: [DONE]

`)
}

func openCodeFixtureOrigin(r *http.Request) string {
	return "http://" + r.Host
}
