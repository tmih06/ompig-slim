package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func openCodeDiscoveryTestProvider(t *testing.T, providerID, baseURL string) *ModelsProvider {
	t.Helper()
	auth, err := BuiltinProviderAuth(providerID)
	if err != nil {
		t.Fatal(err)
	}
	baseline := &GeneratedModel{
		ID:           "stale-static-row",
		Provider:     providerID,
		DisplayName:  "Stale Static Row",
		API:          APIOpenAICompletions,
		BaseURL:      baseURL,
		Capabilities: []string{ModelInputText},
	}
	provider := &ModelsProvider{
		ID:      providerID,
		BaseURL: baseURL,
		Auth:    auth,
		GetModels: func() ([]*Model, error) {
			return []*Model{baseline.ToModel()}, nil
		},
		GetAllModels: func() ([]AnyModel, error) {
			return AnyModels([]*Model{baseline.ToModel()}), nil
		},
	}
	return WithOpenCodeModelDiscovery(provider)
}

func openCodeV2TestRow(id, cost string) string {
	return fmt.Sprintf(`{
		"id": %q,
		"type": "chat",
		"name": "Fixture %s",
		"release_date": "2026-01-01",
		"modalities": {"input": ["text"], "output": ["text"]},
		"capabilities": {
			"tools": {"supported": true},
			"reasoning": {"supported": false},
			"temperature": true
		},
		"limit": {"context": 1000, "output": 128},
		"cost": %s,
		"api": {"chat-completions": {"base_url": "https://fixture.invalid/openai/v1"}},
		"recommended_api": "chat-completions"
	}`, id, id, cost)
}

func TestOpenCodeModelRosterNormalizesTransportsCostsAndReasoning(t *testing.T) {
	models, err := parseOpenCodeModelRoster(openCodeGoProviderID, openCodeGoBaseURL, []byte(`{
		"object": "list",
		"data": [
			{
				"id": "future-claude",
				"type": "chat",
				"name": "Future Claude",
				"description": "Messages fixture",
				"release_date": "2026-01-01",
				"modalities": {"input": ["text", "image/jpeg", "application/pdf"], "output": ["text"]},
				"capabilities": {
					"tools": {"supported": true},
					"reasoning": {"supported": true, "toggle": true, "effort": ["low", "high", "xhigh", "max"]},
					"temperature": false
				},
				"limit": {"context": 1000000, "output": 128000},
				"cost": {"text": {
					"input": {
						"price": 0.1,
						"cache": {"read": 0.01, "write": {"5m": 0.125}},
						"overrides": [{"when": {"context": {"gt": 100000}}, "price": 0.5, "cache": {"read": 0.05, "write": {"5m": 0.625}}}]
					},
					"output": {
						"price": 0.5,
						"overrides": [{"when": {"context": {"gt": 100000}}, "price": 2.5}]
					}
				}},
				"api": {"messages": {
					"base_url": "https://opencode.ai/inference/go/anthropic/v1",
					"capabilities": {
						"tools": {"strict": true, "search": true, "updates": ["add", "remove"]},
						"effort_updates": true,
						"system_updates": true
					}
				}},
				"recommended_api": "messages"
			},
			{
				"id": "future-gemini",
				"type": "chat",
				"name": "Future Gemini",
				"release_date": "2026-01-01",
				"modalities": {"input": ["text", "image"], "output": ["text"]},
				"capabilities": {
					"tools": {"supported": true},
					"reasoning": {"supported": true, "toggle": true, "effort": ["low", "medium", "high"]},
					"temperature": false
				},
				"limit": {"context": 1048576, "output": 65536},
				"cost": {"text": {"input": {"price": 2}, "output": {"price": 10}}},
				"api": {
					"interactions": {"base_url": "https://opencode.ai/inference/go/google/v1beta"},
					"generate-content": {"capabilities": {"tools": {"updates": []}}}
				},
				"recommended_api": "interactions"
			},
			{
				"id": "interactions-only",
				"type": "chat",
				"name": "Interactions Only",
				"release_date": "2026-01-01",
				"modalities": {"input": ["text"], "output": ["text"]},
				"capabilities": {"tools": {"supported": true}, "reasoning": {"supported": false}},
				"limit": {"context": 1000, "output": 100},
				"cost": {"text": {"input": {"price": 0}, "output": {"price": 0}}},
				"api": {"interactions": {}},
				"recommended_api": "interactions"
			},
			{
				"id": "without-tools",
				"type": "chat",
				"name": "Without Tools",
				"release_date": "2026-01-01",
				"modalities": {"input": ["text"], "output": ["text"]},
				"capabilities": {"tools": {"supported": false}, "reasoning": {"supported": false}},
				"limit": {"context": 1000, "output": 100},
				"cost": {"text": {"input": {"price": 0}, "output": {"price": 0}}},
				"api": {"chat-completions": {}}
			},
			{
				"id": "embedding-row",
				"type": "embedding",
				"name": "Embedding Row",
				"release_date": "2026-01-01",
				"modalities": {"input": ["text"], "output": ["embedding"]},
				"capabilities": {"tools": {"supported": true}, "reasoning": {"supported": false}},
				"limit": {"context": 1000, "output": 100},
				"cost": {"text": {"input": {"price": 0}, "output": {"price": 0}}},
				"api": {"chat-completions": {}}
			}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("discovered %d models, want 2 runnable chat rows: %+v", len(models), models)
	}

	claude := models[0]
	if claude.ID != "future-claude" || claude.ProviderMeta.API != APIAnthropicMessages || claude.ProviderMeta.BaseURL != "https://opencode.ai/inference/go/anthropic" {
		t.Fatalf("unexpected Claude transport: %+v", claude.ProviderMeta)
	}
	if !slices.Equal(claude.Input, []string{ModelInputText, ModelInputImage}) {
		t.Fatalf("image MIME modalities did not collapse to image: %+v", claude.Input)
	}
	if claude.Capabilities.ContextWindow != 1000000 || claude.Capabilities.MaxOutputTokens != 128000 {
		t.Fatalf("unexpected Claude limits: %+v", claude.Capabilities)
	}
	if claude.Capabilities.InputCostPer1M != 0.1 || claude.Capabilities.OutputCostPer1M != 0.5 || claude.Capabilities.CacheReadCostPer1M != 0.01 || claude.Capabilities.CacheWriteCostPer1M != 0.125 {
		t.Fatalf("unexpected Claude base cost: %+v", claude.Capabilities)
	}
	if len(claude.Capabilities.CostTiers) != 1 {
		t.Fatalf("unexpected Claude cost tiers: %+v", claude.Capabilities.CostTiers)
	}
	tier := claude.Capabilities.CostTiers[0]
	if tier.InputTokensAbove != 100000 || tier.InputCostPer1M != 0.5 || tier.OutputCostPer1M != 2.5 || tier.CacheReadCostPer1M != 0.05 || tier.CacheWriteCostPer1M != 0.625 {
		t.Fatalf("context override did not merge field-by-field: %+v", tier)
	}
	if _, offPresent := claude.ThinkingLevelMap[ThinkingOff]; offPresent {
		t.Fatalf("Anthropic toggle off should stay absent so disabled thinking can be sent: %+v", claude.ThinkingLevelMap)
	}
	for level, want := range map[ModelThinkingLevel]string{ThinkingLow: "low", ThinkingHigh: "high", ThinkingXHigh: "xhigh", ThinkingMax: "max"} {
		mapped := claude.ThinkingLevelMap[level]
		if mapped == nil || *mapped != want {
			t.Fatalf("%s mapping = %v, want %q", level, mapped, want)
		}
	}
	if claude.ThinkingLevelMap[ThinkingMinimal] != nil || claude.ThinkingLevelMap[ThinkingMedium] != nil {
		t.Fatalf("unadvertised efforts should be explicit nil: %+v", claude.ThinkingLevelMap)
	}
	compat := claude.ProviderMeta.Compat
	if compat == nil || compat.ForceAdaptiveThinking == nil || !*compat.ForceAdaptiveThinking || compat.SupportsTemperature == nil || *compat.SupportsTemperature {
		t.Fatalf("unexpected Claude reasoning compat: %+v", compat)
	}
	if compat.SupportsStrictTools == nil || !*compat.SupportsStrictTools || compat.SupportsToolSearch == nil || !*compat.SupportsToolSearch {
		t.Fatalf("unexpected Claude tool compat: %+v", compat)
	}
	if compat.SupportsMidConvoToolAdditions == nil || !*compat.SupportsMidConvoToolAdditions || compat.SupportsMidConvoToolChanges == nil || !*compat.SupportsMidConvoToolChanges {
		t.Fatalf("tool update list did not map to mid-conversation compat: %+v", compat)
	}
	if compat.SupportsMidConvoEffort == nil || !*compat.SupportsMidConvoEffort || compat.SupportsMidConvoSystemMessages == nil || !*compat.SupportsMidConvoSystemMessages {
		t.Fatalf("per-API update flags did not map to compat: %+v", compat)
	}

	gemini := models[1]
	if gemini.ID != "future-gemini" || gemini.ProviderMeta.API != APIGoogleGenerativeAI || gemini.ProviderMeta.BaseURL != "https://opencode.ai/inference/go/google/v1beta" {
		t.Fatalf("recommended interactions API did not fall back to generate-content: %+v", gemini.ProviderMeta)
	}
	if gemini.InputLimits == nil || gemini.InputLimits.Images == nil || gemini.InputLimits.Images.Resize == nil {
		t.Fatalf("new image model is missing default image input limits: %+v", gemini.InputLimits)
	}
	if _, offPresent := gemini.ThinkingLevelMap[ThinkingOff]; offPresent {
		t.Fatalf("Google toggle off should stay absent: %+v", gemini.ThinkingLevelMap)
	}
	if gemini.ProviderMeta.Compat == nil || gemini.ProviderMeta.Compat.SupportsTemperature == nil || *gemini.ProviderMeta.Compat.SupportsTemperature {
		t.Fatalf("temperature=false was not preserved: %+v", gemini.ProviderMeta.Compat)
	}
}

func TestOpenCodeFreeRosterRequiresExplicitZeroCost(t *testing.T) {
	zero := `"text":{"input":{"price":0},"output":{"price":0}}`
	rows := []string{
		openCodeV2TestRow("free-zero", `{`+zero+`}`),
		openCodeV2TestRow("free-zero-tier", `{"text":{"input":{"price":0,"overrides":[{"when":{"context":{"gt":10}},"price":0}]},"output":{"price":0,"overrides":[{"when":{"context":{"gt":10}},"price":0}]}}}`),
		openCodeV2TestRow("paid-input", `{"text":{"input":{"price":0.01},"output":{"price":0}}}`),
		openCodeV2TestRow("paid-cache-read", `{"text":{"input":{"price":0,"cache":{"read":0.01}},"output":{"price":0}}}`),
		openCodeV2TestRow("paid-cache-write", `{"text":{"input":{"price":0,"cache":{"write":{"5m":0.01}}},"output":{"price":0}}}`),
		openCodeV2TestRow("paid-tier", `{"text":{"input":{"price":0},"output":{"price":0,"overrides":[{"when":{"context":{"gt":10}},"price":0.01}]}}}`),
		openCodeV2TestRow("missing-cost", `{}`),
	}
	payload := `{"object":"list","data":[` + strings.Join(rows, ",") + `]}`
	models, err := parseOpenCodeModelRoster(OpenCodeFreeProviderID, opencodeFreeBaseURL, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "free-zero" || models[1].ID != "free-zero-tier" {
		t.Fatalf("free roster did not require explicit zero text prices: %+v", models)
	}
}

func TestOpenCodeReasoningWithoutEffortKeepsInertPiLevels(t *testing.T) {
	row := strings.Replace(openCodeV2TestRow("no-effort", `{"text":{"input":{"price":0},"output":{"price":0}}}`), `"reasoning": {"supported": false}`, `"reasoning": {"supported": true}`, 1)
	models, err := parseOpenCodeModelRoster(OpenCodeFreeProviderID, opencodeFreeBaseURL, []byte(`{"object":"list","data":[`+row+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("discovered %+v", models)
	}
	model := models[0]
	if !model.ProviderMeta.Reasoning || model.ThinkingLevelMap != nil {
		t.Fatalf("no-effort reasoning should keep Pi's inert levels without a restrictive map: %+v", model.ThinkingLevelMap)
	}
	compat := model.ProviderMeta.Compat
	if compat == nil || compat.SupportsReasoningEffort == nil || *compat.SupportsReasoningEffort {
		t.Fatalf("no-effort reasoning must not send reasoning_effort: %+v", compat)
	}
}

func TestOpenCodeResponsesEffortNoneMapsTheOffLevel(t *testing.T) {
	row := strings.Replace(openCodeV2TestRow("responses-none", `{"text":{"input":{"price":0},"output":{"price":0}}}`), `"reasoning": {"supported": false}`, `"reasoning": {"supported": true, "effort": ["none", "low"]}`, 1)
	row = strings.Replace(row, `"api": {"chat-completions": {"base_url": "https://fixture.invalid/openai/v1"}}`, `"api": {"responses": {"base_url": "https://fixture.invalid/openai/v1"}}`, 1)
	row = strings.Replace(row, `"recommended_api": "chat-completions"`, `"recommended_api": "responses"`, 1)
	models, err := parseOpenCodeModelRoster(OpenCodeFreeProviderID, opencodeFreeBaseURL, []byte(`{"object":"list","data":[`+row+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("discovered %+v", models)
	}
	mapped, present := models[0].ThinkingLevelMap[ThinkingOff]
	if !present || mapped == nil || *mapped != "none" {
		t.Fatalf("off level mapping = %v (present %v), want wire effort none", mapped, present)
	}
	if models[0].ThinkingLevelMap[ThinkingMinimal] != nil || models[0].ThinkingLevelMap[ThinkingMedium] != nil {
		t.Fatalf("unadvertised efforts should stay unsupported: %+v", models[0].ThinkingLevelMap)
	}
}

func TestOpenCodeReasoningFieldOwnsReasoningContentReplay(t *testing.T) {
	for _, fixture := range []struct {
		field string
		want  bool
	}{
		{field: "reasoning_content", want: true},
		{field: "reasoning_details", want: false},
	} {
		row := strings.Replace(openCodeV2TestRow("reasoning-"+fixture.field, `{"text":{"input":{"price":1},"output":{"price":2}}}`), `"base_url": "https://fixture.invalid/openai/v1"`, `"base_url": "https://fixture.invalid/openai/v1", "compatibility": {"reasoning_field": "`+fixture.field+`"}`, 1)
		models, err := parseOpenCodeModelRoster(openCodeGoProviderID, openCodeGoBaseURL, []byte(`{"object":"list","data":[`+row+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		if len(models) != 1 {
			t.Fatalf("discovered %+v", models)
		}
		compat := models[0].ProviderMeta.Compat
		if compat == nil || compat.RequiresReasoningContentOnAssistantMessages == nil || *compat.RequiresReasoningContentOnAssistantMessages != fixture.want {
			t.Fatalf("%s reasoning-content requirement = %+v, want %v", fixture.field, compat, fixture.want)
		}
	}
}

func TestOpenCodeEndpointOmitsStaleReferenceReasoningRequirement(t *testing.T) {
	row := openCodeV2TestRow("deepseek-v4.1-flash", `{"text":{"input":{"price":1},"output":{"price":2}}}`)
	models, err := parseOpenCodeModelRoster(openCodeGoProviderID, openCodeGoBaseURL, []byte(`{"object":"list","data":[`+row+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("discovered %+v", models)
	}
	compat := models[0].ProviderMeta.Compat
	if compat == nil {
		t.Fatal("endpoint row lost the static transport quirks")
	}
	if compat.RequiresReasoningContentOnAssistantMessages != nil {
		t.Fatalf("endpoint omission retained stale reasoning requirement: %+v", compat)
	}
	if compat.MaxTokensField != "" {
		t.Fatalf("endpoint omission retained stale max-token field %q", compat.MaxTokensField)
	}
	if compat.ThinkingFormat != "deepseek" {
		t.Fatalf("endpoint row lost transport thinking format: %+v", compat)
	}
}

func TestOpenCodeGoReasoningDetailsDoNotBecomeReasoningContent(t *testing.T) {
	falseValue := false
	provider := &openAIProvider{cfg: OpenAIConfig{
		ProviderID: openCodeGoProviderID,
		Model:      "fixture",
		Compat:     &OpenAICompat{RequiresReasoningContentOnAssistantMessages: &falseValue},
	}}
	messages, err := provider.convertMessagesWithCompat([]Message{AssistantMessage{Content: []AssistantContentBlock{
		ThinkingContent{Thinking: "private reasoning", ThinkingSignature: "reasoning"},
		TextContent{Text: "answer"},
	}}}, nil, "system", toolAnchors{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("messages = %+v", messages)
	}
	if messages[0].ReasoningContent != nil {
		t.Fatalf("reasoning_details row gained scalar reasoning_content %q", *messages[0].ReasoningContent)
	}
	if messages[0].Reasoning != "private reasoning" {
		t.Fatalf("observed scalar reasoning changed: %+v", messages[0])
	}
}

func TestOpenCodeModelDiscoveryRetriesPublicRosterAnonymously(t *testing.T) {
	var mu sync.Mutex
	var authorizations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/openai/v1/models" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("User-Agent") != openCodeUserAgent {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("Authorization") == "Bearer stale-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("ETag", `"fixture-etag"`)
		_, _ = fmt.Fprintf(w, `{"object":"list","data":[%s]}`, openCodeV2TestRow("public-row", `{"text":{"input":{"price":1},"output":{"price":2}}}`))
	}))
	defer server.Close()

	models, etag, err := fetchOpenCodeModelRoster(t.Context(), openCodeGoProviderID, server.URL+"/openai/v1", &Credential{Type: CredentialAPIKey, Key: "stale-key"})
	if err != nil {
		t.Fatal(err)
	}
	if etag != `"fixture-etag"` || len(models) != 1 || models[0].ID != "public-row" {
		t.Fatalf("unexpected roster: etag=%q models=%+v", etag, models)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(authorizations, []string{"Bearer stale-key", ""}) {
		t.Fatalf("invalid credential did not retry anonymously: %+v", authorizations)
	}
}

func TestOpenCodeModelDiscoveryRejectsCorruptEnvelope(t *testing.T) {
	for _, bad := range []string{`not-json`, `{}`, `{"data":null}`, `{"data":{}}`, `{"data":"nope"}`} {
		if _, err := parseOpenCodeModelRoster(openCodeGoProviderID, openCodeGoBaseURL, []byte(bad)); err == nil {
			t.Fatalf("parseOpenCodeModelRoster(%q) succeeded, want error", bad)
		}
	}
}

func TestOpenCodeModelDiscoveryPublicEndpointLifecycle(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "")
	var mu sync.Mutex
	mode := "ok"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		current := mode
		mu.Unlock()
		if r.URL.Path != "/openai/v1/models" {
			t.Errorf("unexpected discovery path %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("anonymous public discovery sent Authorization")
		}
		switch current {
		case "failure":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "empty":
			_, _ = fmt.Fprint(w, `{"object":"list","data":[]}`)
		default:
			_, _ = fmt.Fprintf(w, `{"object":"list","data":[%s]}`, openCodeV2TestRow("live-row", `{"text":{"input":{"price":1},"output":{"price":2}}}`))
		}
	}))
	defer server.Close()

	credentials := NewInMemoryCredentialStore()
	storePath := filepath.Join(t.TempDir(), "models-store.json")
	modelsStore := NewFileModelsStore(storePath)
	collection := CreateModels(CreateModelsOptions{Credentials: credentials, ModelsStore: modelsStore})
	defer func() { collection.Close() }()
	baseURL := server.URL + "/openai/v1"
	provider := openCodeDiscoveryTestProvider(t, openCodeGoProviderID, baseURL)
	collection.SetProvider(provider)
	ctx := t.Context()

	result := collection.Refresh(ctx, ModelsRefreshOptions{AllowNetwork: new(true), Providers: []string{provider.ID}})
	if len(result.Errors) != 0 {
		t.Fatalf("anonymous public refresh errors = %v", result.Errors)
	}
	discovered, err := provider.GetModels()
	if err != nil || len(discovered) != 1 || discovered[0].ID != "live-row" {
		t.Fatalf("discovered roster = %+v, %v", discovered, err)
	}
	scope := provider.ModelCatalog.Scope(baseURL, nil)
	if scope.ID == "" || scope.StoreKey == "" {
		t.Fatalf("anonymous endpoint scope = %+v", scope)
	}
	credentialScope := provider.ModelCatalog.Scope(baseURL, &Credential{Type: CredentialAPIKey, Key: "secret-key"})
	if credentialScope.ID != scope.ID || credentialScope.StoreKey != scope.StoreKey {
		t.Fatalf("endpoint roster was partitioned by credential: nil=%+v credential=%+v", scope, credentialScope)
	}
	stored, err := modelsStore.Read(ctx, scope.StoreKey)
	if err != nil || stored == nil || len(stored.Models) != 1 || stored.Models[0].ModelID() != "live-row" {
		t.Fatalf("persisted endpoint roster = %+v, %v", stored, err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil || strings.Contains(string(encoded), "secret-key") {
		t.Fatalf("persisted endpoint roster exposed a credential: %s, %v", encoded, err)
	}

	collection.Close()
	collection = CreateModels(CreateModelsOptions{Credentials: credentials, ModelsStore: NewFileModelsStore(storePath)})
	provider = openCodeDiscoveryTestProvider(t, openCodeGoProviderID, baseURL)
	collection.SetProvider(provider)
	mu.Lock()
	beforeRestart := requests
	mu.Unlock()
	result = collection.Refresh(ctx, ModelsRefreshOptions{AllowNetwork: new(false), Providers: []string{provider.ID}})
	if len(result.Errors) != 0 {
		t.Fatalf("offline restore errors = %v", result.Errors)
	}
	discovered, err = provider.GetModels()
	mu.Lock()
	restoredWithoutNetwork := requests == beforeRestart
	mu.Unlock()
	if err != nil || !restoredWithoutNetwork || len(discovered) != 1 || discovered[0].ID != "live-row" {
		t.Fatalf("offline restored roster = %+v, requests unchanged=%v, err=%v", discovered, restoredWithoutNetwork, err)
	}
	if discovered[0].Catalog == nil || discovered[0].Catalog.Source != "endpoint" || discovered[0].Catalog.Provider != openCodeGoProviderID || discovered[0].Catalog.ModelID != "live-row" {
		t.Fatalf("offline restore lost endpoint provenance: %+v", discovered[0].Catalog)
	}

	mu.Lock()
	mode = "failure"
	mu.Unlock()
	result = collection.Refresh(ctx, ModelsRefreshOptions{AllowNetwork: new(true), Providers: []string{provider.ID}})
	if result.Errors[provider.ID] == nil {
		t.Fatalf("failed discovery was not reported: %v", result.Errors)
	}
	discovered, err = provider.GetModels()
	if err != nil || len(discovered) != 1 || discovered[0].ID != "live-row" {
		t.Fatalf("failed discovery erased last good roster: %+v, %v", discovered, err)
	}

	mu.Lock()
	mode = "empty"
	mu.Unlock()
	result = collection.Refresh(ctx, ModelsRefreshOptions{AllowNetwork: new(true), Providers: []string{provider.ID}})
	if len(result.Errors) != 0 {
		t.Fatalf("empty authoritative roster errors = %v", result.Errors)
	}
	discovered, err = provider.GetModels()
	if err != nil || len(discovered) != 0 {
		t.Fatalf("empty authoritative roster retained stale rows: %+v, %v", discovered, err)
	}
}
