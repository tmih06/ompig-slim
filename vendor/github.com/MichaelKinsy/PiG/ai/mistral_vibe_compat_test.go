package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestMistralVibePaidFailureDoesNotBlockFreeModel(t *testing.T) {
	if got := ai.AccountQuotaScope("mistral", "devstral-medium-latest"); got != "paid" {
		t.Fatalf("paid quota scope = %q, want %q", got, "paid")
	}
	if got := ai.AccountQuotaScope("mistral", "zai-glm-5-3-flash-vibe-free"); got != "free" {
		t.Fatalf("free quota scope = %q, want %q", got, "free")
	}
	scopes := ai.AccountRequestBlockScopes("mistral", "zai-glm-5-3-flash-vibe-free")
	if !slices.Contains(scopes, "free") || !slices.Contains(scopes, "model-policy:zai-glm-5-3-flash-vibe-free") {
		t.Fatalf("free request block scopes = %v, want free and model-policy:zai-glm-5-3-flash-vibe-free", scopes)
	}

	for _, tc := range []struct {
		name     string
		status   int
		message  string
		wantText string
	}{
		{
			name:     "paid 402 billing budget exhausted",
			status:   402,
			message:  `402: {"object":"error","message":"API budget exhausted.","type":"billing_api_budget_exhausted","code":"2303"}`,
			wantText: "hello",
		},
		{
			name:     "paid 403 plan denied",
			status:   403,
			message:  `403: {"message":"Model not available on current plan"}`,
			wantText: "hello",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeAccountStore(accountInfo("mistral", keyOf("free-acct"), true))
			now := time.Now()
			store.now = func() time.Time { return now }
			router := ai.NewAccountRouter(store)
			router.SetClock(func() time.Time { return now })

			paidModel := okModel("mistral", "devstral-medium-latest")
			freeModel := okModel("mistral", "zai-glm-5-3-flash-vibe-free")

			if block := router.Fail(t.Context(), paidModel, &store.accounts[0], tc.message, &ai.ProviderResponse{Status: tc.status}); block == nil {
				t.Fatalf("expected paid failure to record a block")
			}

			var attempts int
			text, result := collectStream(t, router.StreamRoutes(t.Context(), freeModel, ai.AccountRouteRequest{SessionID: "s1"}, func(_ context.Context, _ ai.AccountSelection, _ ai.AccountObserve, _ bool) (*ai.AssistantMessageEventStream, error) {
				attempts++
				return okStream(), nil
			}))
			if attempts != 1 || text != tc.wantText || result == nil || result.StopReason != ai.StopReasonStop {
				t.Fatalf("free model blocked by paid failure: attempts=%d text=%q result=%+v", attempts, text, result)
			}
		})
	}

	suspended := ai.AccountFailureBlock("mistral", "devstral-medium-latest", "account suspended by vendor", 403, nil)
	if suspended == nil || suspended.Scope != "account-policy" {
		t.Fatalf("account suspension block = %+v, want account-policy", suspended)
	}
	authFailed := ai.AccountFailureBlock("mistral", "devstral-medium-latest", "invalid api key", 401, nil)
	if authFailed == nil || authFailed.Scope != "auth" {
		t.Fatalf("auth failure block = %+v, want auth", authFailed)
	}
}

func TestMistralVibeWireContract(t *testing.T) {
	var capturedHeaders http.Header
	var capturedBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request path = %s, want /v1/chat/completions", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		capturedHeaders = r.Header.Clone()
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			t.Errorf("decode request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	provider := ai.WrapBuiltinProvider("mistral", ai.NewOpenAIProvider(ai.OpenAIConfig{
		BaseURL:    server.URL + "/v1",
		APIKey:     "fixture-vibe-key",
		Model:      "zai-glm-5-3-flash-vibe-free",
		ProviderID: "mistral",
		Compat: &ai.OpenAICompat{
			SupportsStore:            new(false),
			SupportsUsageInStreaming: new(true),
			MaxTokensField:           "max_tokens",
		},
	}))
	defer func() { _ = provider.Close() }()

	onPayloadCalled := false
	stream, err := provider.Stream(t.Context(), ai.NormalizeContext(ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("Say hi"), Timestamp: 1}},
	}), ai.StreamOptions{
		SessionID:      "session-vibe-1",
		CacheRetention: ai.CacheRetentionLong,
		OnPayload: func(payload any, _ *ai.Model) (any, error) {
			onPayloadCalled = true
			return payload, nil
		},
	})
	if err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	var final *ai.AssistantMessage
	for event := range stream.Events(t.Context()) {
		if done, ok := event.(ai.DoneEvent); ok {
			final = done.Message
		}
		if errEvt, ok := event.(ai.ErrorEvent); ok {
			t.Fatalf("stream failed: %s", errEvt.Error.ErrorMessage)
		}
	}
	if final == nil || final.StopReason != ai.StopReasonStop {
		t.Fatalf("final = %+v, want stop", final)
	}
	if !onPayloadCalled {
		t.Fatal("caller OnPayload hook did not run")
	}

	if ua := capturedHeaders.Get("User-Agent"); !strings.HasPrefix(ua, "mistral-client-python/Mistral-Vibe/") {
		t.Fatalf("User-Agent = %q, want prefix mistral-client-python/Mistral-Vibe/", ua)
	}
	if accept := capturedHeaders.Get("Accept"); accept != "text/event-stream" {
		t.Fatalf("Accept = %q, want text/event-stream", accept)
	}
	if affinity := capturedHeaders.Get("X-Affinity"); affinity != "session-vibe-1" {
		t.Fatalf("X-Affinity = %q, want session-vibe-1", affinity)
	}
	if _, hasStreamOptions := capturedBody["stream_options"]; hasStreamOptions {
		t.Fatalf("request must omit stream_options, got %v", capturedBody["stream_options"])
	}
	if _, hasRetention := capturedBody["prompt_cache_retention"]; hasRetention {
		t.Fatalf("request must omit prompt_cache_retention, got %v", capturedBody["prompt_cache_retention"])
	}
	metadata, ok := capturedBody["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata = %#v, want object with call_source", capturedBody["metadata"])
	}
	if metadata["call_source"] != "vibe_code" || metadata["host_kind"] != "local" || metadata["call_type"] != "main_call" {
		t.Fatalf("metadata = %+v, want call_source=vibe_code host_kind=local call_type=main_call", metadata)
	}
	if metadata["session_id"] != "session-vibe-1" {
		t.Fatalf("metadata.session_id = %v, want session-vibe-1", metadata["session_id"])
	}
}

func TestMistralVibeDiscoveryReasoningFallbackAndHeaders(t *testing.T) {
	var catalogUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"models": [{
				"id": "zai-glm-5-3-flash-vibe-free",
				"label": "GLM-5.3-Flash Free",
				"aliases": ["zai-glm-5-3-flash"],
				"max_context_length": 1048576,
				"parameters": {},
				"capabilities": {"completion_chat": true, "function_calling": true, "vision": true},
				"requires": null,
				"provider": "mistral"
			}]
		}`)
	}))
	defer server.Close()

	base := &ai.ModelsProvider{
		ID:      "mistral",
		Name:    "Mistral",
		BaseURL: server.URL,
		GetModels: func() ([]*ai.Model, error) {
			return ai.GetBuiltinModels("mistral"), nil
		},
	}
	provider := ai.WithMistralModelDiscovery(base)
	cred := &ai.Credential{Type: ai.CredentialOAuth, Access: "free-vibe-key", AccountID: "free-user"}
	if err := provider.RefreshModels(ai.RefreshModelsContext{
		Signal:       t.Context(),
		BaseURL:      server.URL,
		Credential:   cred,
		AllowNetwork: true,
	}); err != nil {
		t.Fatalf("RefreshModels error: %v", err)
	}
	if !strings.HasPrefix(catalogUserAgent, "mistral-client-python/Mistral-Vibe/") {
		t.Fatalf("catalog User-Agent = %q, want prefix mistral-client-python/Mistral-Vibe/", catalogUserAgent)
	}
	models, err := provider.GetModels()
	if err != nil || len(models) != 1 {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
	model := models[0]
	if got := ai.ClampThinkingLevel(model, ai.ThinkingMedium); got != ai.ThinkingHigh {
		t.Fatalf("ClampThinkingLevel(medium) = %q, want high (medium is rejected with HTTP 400 code 3051)", got)
	}
	if model.ProviderMeta.Compat == nil || model.ProviderMeta.Compat.SupportsUsageInStreaming == nil || *model.ProviderMeta.Compat.SupportsUsageInStreaming {
		t.Fatalf("discovered Mistral compat must disable supportsUsageInStreaming, got %+v", model.ProviderMeta.Compat)
	}
}
