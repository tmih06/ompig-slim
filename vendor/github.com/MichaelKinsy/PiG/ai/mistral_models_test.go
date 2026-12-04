package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func mistralDiscoveryTestProvider(t *testing.T, baseURL string) *ModelsProvider {
	t.Helper()
	auth, err := BuiltinProviderAuth(mistralProviderID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &ModelsProvider{
		ID:      mistralProviderID,
		BaseURL: baseURL,
		Auth:    auth,
		GetModels: func() ([]*Model, error) {
			return GetBuiltinModels(mistralProviderID), nil
		},
		GetAllModels: func() ([]AnyModel, error) {
			return AnyModels(GetBuiltinModels(mistralProviderID)), nil
		},
	}
	return WithMistralModelDiscovery(provider)
}

func TestMistralModelCatalogEndpointNormalization(t *testing.T) {
	for _, tc := range []struct {
		baseURL string
		want    string
		wantAPI string
	}{
		{"", "https://api.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.mistral.ai/v1"},
		{"https://api.mistral.ai", "https://api.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.mistral.ai/v1"},
		{"https://api.mistral.ai/", "https://api.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.mistral.ai/v1"},
		{"https://api.mistral.ai/v1", "https://api.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.mistral.ai/v1"},
		{"https://api.mistral.ai/v1/", "https://api.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.mistral.ai/v1"},
		{"https://api.eu.mistral.ai/v1", "https://api.eu.mistral.ai/v1/model-catalog?surface=vibe-code", "https://api.eu.mistral.ai/v1"},
		{"http://127.0.0.1:8080/proxy/v1", "http://127.0.0.1:8080/proxy/v1/model-catalog?surface=vibe-code", "http://127.0.0.1:8080/proxy/v1"},
		{"http://127.0.0.1:8080/v1/model-catalog", "http://127.0.0.1:8080/v1/model-catalog?surface=vibe-code", "http://127.0.0.1:8080/v1"},
	} {
		got, err := mistralModelCatalogEndpoint(tc.baseURL)
		if err != nil {
			t.Fatalf("mistralModelCatalogEndpoint(%q) unexpected error: %v", tc.baseURL, err)
		}
		if got != tc.want {
			t.Fatalf("mistralModelCatalogEndpoint(%q) = %q, want %q", tc.baseURL, got, tc.want)
		}
		if api := mistralModelAPIBase(tc.baseURL); api != tc.wantAPI {
			t.Fatalf("mistralModelAPIBase(%q) = %q, want %q", tc.baseURL, api, tc.wantAPI)
		}
	}
	for _, invalid := range []string{"ftp://api.mistral.ai", "https://user:pass@api.mistral.ai", "://bad"} {
		if _, err := mistralModelCatalogEndpoint(invalid); err == nil {
			t.Fatalf("mistralModelCatalogEndpoint(%q) succeeded, want error", invalid)
		}
	}
}

func TestMistralModelDiscoveryFiltersFreeTierAndParsesNewModelID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/model-catalog" || r.URL.Query().Get("surface") != "vibe-code" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer free-tier-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = fmt.Fprint(w, `{
			"models": [
				{
					"id": "zai-glm-5-3-flash-vibe-free",
					"label": "GLM-5.3-Flash Free",
					"aliases": ["zai-glm-5-3-flash"],
					"description": "Free tier GLM Flash for Vibe Code.",
					"recommended": true,
					"max_context_length": 1048576,
					"parameters": {"temperature": 1.0, "reasoning": ["none", "low", "high", "max"]},
					"capabilities": {"completion_chat": true, "function_calling": true, "vision": true},
					"requires": null,
					"provider": "mistral"
				},
				{
					"id": "mistral-large-4-0",
					"label": "Mistral Large 4",
					"max_context_length": 1048576,
					"parameters": {"reasoning": ["low", "medium", "high"]},
					"capabilities": {"completion_chat": true, "function_calling": true, "vision": true},
					"requires": {"kind": "higher_plan", "plan": ["pro"]},
					"provider": "mistral"
				},
				{
					"id": "enterprise-only",
					"label": "Enterprise Only",
					"capabilities": {"function_calling": true},
					"requires": {"kind": "enterprise_addon"}
				},
				{
					"id": "external-gateway-model",
					"label": "External Gateway",
					"capabilities": {"function_calling": true},
					"provider": "internal-ai-gateway"
				},
				{
					"id": "no-tools-model",
					"label": "No Tools",
					"capabilities": {"completion_chat": true, "function_calling": false}
				},
				{
					"id": "",
					"label": "Malformed Empty ID",
					"capabilities": {"function_calling": true}
				},
				{
					"id": "missing-label",
					"capabilities": {"function_calling": true}
				}
			]
		}`)
	}))
	defer server.Close()

	provider := mistralDiscoveryTestProvider(t, server.URL)
	cred := &Credential{
		Type:      CredentialOAuth,
		Access:    "free-tier-token",
		AccountID: "user-free|workspace:ws-free",
		Expires:   time.Now().Add(time.Hour).UnixMilli(),
	}
	if err := provider.RefreshModels(RefreshModelsContext{
		Credential:   cred,
		BaseURL:      server.URL,
		AllowNetwork: true,
		Signal:       t.Context(),
	}); err != nil {
		t.Fatalf("RefreshModels failed: %v", err)
	}

	models, err := provider.GetModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("discovered %d models, want only the 1 runnable free-tier model: %+v", len(models), models)
	}
	glm := models[0]
	if glm.ID != "zai-glm-5-3-flash-vibe-free" || glm.DisplayName != "GLM-5.3-Flash Free" {
		t.Fatalf("unexpected model identity: %+v", glm)
	}
	if glm.ProviderMeta.API != APIOpenAICompletions || glm.ProviderMeta.BaseURL != server.URL+"/v1" {
		t.Fatalf("unexpected transport: %+v", glm.ProviderMeta)
	}
	if glm.ProviderMeta.Compat == nil || glm.ProviderMeta.Compat.RequiresToolResultName == nil || !*glm.ProviderMeta.Compat.RequiresToolResultName {
		t.Fatalf("expected Mistral tool-result-name compat on discovered model: %+v", glm.ProviderMeta.Compat)
	}
	if glm.ProviderMeta.Compat.RequiresAssistantAfterToolResult == nil || !*glm.ProviderMeta.Compat.RequiresAssistantAfterToolResult {
		t.Fatalf("expected Mistral assistant-after-tool-result compat on discovered model: %+v", glm.ProviderMeta.Compat)
	}
	if glm.ProviderMeta.Compat.SupportsDeveloperRole == nil || *glm.ProviderMeta.Compat.SupportsDeveloperRole {
		t.Fatalf("expected supportsDeveloperRole=false on discovered model: %+v", glm.ProviderMeta.Compat)
	}
	if glm.Capabilities.ContextWindow != 1048576 || glm.Capabilities.MaxOutputTokens != 131072 {
		t.Fatalf("unexpected limits: ctx=%d max=%d", glm.Capabilities.ContextWindow, glm.Capabilities.MaxOutputTokens)
	}
	if glm.Capabilities.InputCostPer1M != 0 || glm.Capabilities.OutputCostPer1M != 0 || glm.Capabilities.CacheReadCostPer1M != 0 {
		t.Fatalf("free-tier model inherited paid pricing: %+v", glm.Capabilities)
	}
	if !glm.Capabilities.SupportsImages || !slices.Contains(glm.Input, ModelInputImage) {
		t.Fatalf("expected image modality on discovered vision model: %+v", glm.Input)
	}
	if !glm.ProviderMeta.Reasoning {
		t.Fatal("expected reasoning=true")
	}
	if mapped := glm.ThinkingLevelMap[ThinkingOff]; mapped == nil || *mapped != "none" {
		t.Fatalf("ThinkingOff = %v, want \"none\"", mapped)
	}
	if mapped := glm.ThinkingLevelMap[ThinkingLow]; mapped == nil || *mapped != "low" {
		t.Fatalf("ThinkingLow = %v, want \"low\"", mapped)
	}
	if mapped := glm.ThinkingLevelMap[ThinkingHigh]; mapped == nil || *mapped != "high" {
		t.Fatalf("ThinkingHigh = %v, want \"high\"", mapped)
	}
	if mapped := glm.ThinkingLevelMap[ThinkingMax]; mapped == nil || *mapped != "max" {
		t.Fatalf("ThinkingMax = %v, want \"max\"", mapped)
	}
	if glm.ThinkingLevelMap[ThinkingMedium] != nil || glm.ThinkingLevelMap[ThinkingXHigh] != nil {
		t.Fatalf("unadvertised thinking levels should be nil: %+v", glm.ThinkingLevelMap)
	}
}

func TestMistralModelDiscoveryRejectsRedirectAndCorruptPayload(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("discovery followed a redirect and risked leaking the bearer token")
	}))
	defer destination.Close()
	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer redirectServer.Close()

	provider := mistralDiscoveryTestProvider(t, redirectServer.URL)
	cred := &Credential{Type: CredentialAPIKey, Key: "mistral-secret"}
	if err := provider.RefreshModels(RefreshModelsContext{
		Credential: cred, BaseURL: redirectServer.URL, AllowNetwork: true, Signal: t.Context(),
	}); err == nil {
		t.Fatal("redirect response succeeded, want error")
	}

	for _, bad := range []string{`not-json`, `{}`, `{"models":null}`, `{"models":"nope"}`} {
		if _, err := parseMistralModelRoster("https://api.mistral.ai", []byte(bad)); err == nil {
			t.Fatalf("parseMistralModelRoster(%q) succeeded, want error", bad)
		}
	}
}

func TestMistralModelDiscoveryScopeIsolationAndAPIKeyPersistence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer free-api-key":
			_, _ = fmt.Fprint(w, `{"models":[{"id":"zai-glm-5-3-flash-vibe-free","label":"GLM Free","max_context_length":1048576,"capabilities":{"function_calling":true}}]}`)
		case "Bearer pro-oauth-key":
			_, _ = fmt.Fprint(w, `{"models":[{"id":"mistral-large-4-0","label":"Mistral Large 4","max_context_length":1048576,"capabilities":{"function_calling":true}}]}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()

	store := NewFileModelsStore(filepath.Join(t.TempDir(), "models-store.json"))
	freeCred := &Credential{Type: CredentialAPIKey, Key: "free-api-key"}
	proCred := &Credential{Type: CredentialOAuth, Access: "pro-oauth-key", AccountID: "user-pro"}

	provider := mistralDiscoveryTestProvider(t, server.URL)
	freeScope := provider.ModelCatalog.Scope(server.URL, freeCred)
	proScope := provider.ModelCatalog.Scope(server.URL, proCred)
	if freeScope.StoreKey == "" || proScope.StoreKey == "" || freeScope.StoreKey == proScope.StoreKey {
		t.Fatalf("expected distinct persisted scopes: free=%+v pro=%+v", freeScope, proScope)
	}
	if strings.Contains(freeScope.StoreKey, "free-api-key") || strings.Contains(proScope.StoreKey, "pro-oauth-key") {
		t.Fatalf("scope key exposed secret: free=%q pro=%q", freeScope.StoreKey, proScope.StoreKey)
	}
	// Broker-redacted unnamed OAuth credentials must stay ephemeral and distinct.
	redactedA := provider.ModelCatalog.Scope(server.URL, &Credential{Type: CredentialOAuth, Access: "tok-a", Refresh: RemoteRefreshSentinel})
	redactedB := provider.ModelCatalog.Scope(server.URL, &Credential{Type: CredentialOAuth, Access: "tok-b", Refresh: RemoteRefreshSentinel})
	if redactedA.StoreKey != "" || redactedB.StoreKey != "" || redactedA.ID == "" || redactedA.ID == redactedB.ID {
		t.Fatalf("redacted unnamed scopes = %+v, %+v", redactedA, redactedB)
	}

	// Online fetch with API key persists under freeScope.StoreKey.
	var published *ModelsStoreEntry
	if err := provider.RefreshModels(RefreshModelsContext{
		Credential: freeCred, BaseURL: server.URL, AllowNetwork: true, Signal: t.Context(),
		Publish: func(pub ModelsPublication) (bool, error) {
			if pub.Persist != nil {
				entry := pub.Persist.Clone()
				published = &entry
				if err := store.Write(t.Context(), freeScope.StoreKey, entry); err != nil {
					return false, err
				}
			}
			if pub.Update != nil {
				pub.Update()
			}
			return true, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if published == nil || len(published.Models) != 1 || published.Models[0].ModelID() != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("unexpected persisted entry: %+v", published)
	}

	// Offline restart on a fresh provider restores the persisted roster without network.
	restarted := mistralDiscoveryTestProvider(t, server.URL)
	stored, err := ReadModelsStoreSnapshot(t.Context(), store, freeScope.StoreKey)
	if err != nil || stored == nil {
		t.Fatalf("ReadModelsStoreSnapshot = %+v, %v", stored, err)
	}
	if err := restarted.RefreshModels(RefreshModelsContext{
		Credential: freeCred, Stored: stored, BaseURL: server.URL, AllowNetwork: false, Signal: t.Context(),
	}); err != nil {
		t.Fatal(err)
	}
	restoredModels, err := restarted.GetModels()
	if err != nil || len(restoredModels) != 1 || restoredModels[0].ID != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("restored models = %+v, %v", restoredModels, err)
	}
	rawJSON, _ := json.Marshal(stored)
	if strings.Contains(string(rawJSON), "free-api-key") {
		t.Fatal("stored snapshot leaked API key")
	}
}

func TestMistralModelDiscoveryBrandNewModelDefaults(t *testing.T) {
	models, err := parseMistralModelRoster("https://api.mistral.ai", []byte(`{
		"models": [{
			"id": "future-mistral-model",
			"label": "Future Mistral",
			"max_context_length": 262144,
			"parameters": {"reasoning": ["off", "high"]},
			"capabilities": {"function_calling": true, "vision": false}
		}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("got %d models, want 1", len(models))
	}
	m := models[0]
	if m.Capabilities.MaxOutputTokens != mistralDefaultMaxOutputTokens {
		t.Fatalf("MaxOutputTokens = %d, want %d", m.Capabilities.MaxOutputTokens, mistralDefaultMaxOutputTokens)
	}
	if m.Capabilities.InputCostPer1M != 0 || m.Capabilities.OutputCostPer1M != 0 {
		t.Fatalf("brand-new model borrowed cost: %+v", m.Capabilities)
	}
	if m.ProviderMeta.Compat == nil || m.ProviderMeta.Compat.RequiresToolResultName == nil || !*m.ProviderMeta.Compat.RequiresToolResultName {
		t.Fatalf("brand-new model missing Mistral compat: %+v", m.ProviderMeta.Compat)
	}
	if mapped := m.ThinkingLevelMap[ThinkingOff]; mapped == nil || *mapped != "none" {
		t.Fatalf("ThinkingOff = %v, want \"none\"", mapped)
	}
	if mapped := m.ThinkingLevelMap[ThinkingHigh]; mapped == nil || *mapped != "high" {
		t.Fatalf("ThinkingHigh = %v, want \"high\"", mapped)
	}
}
