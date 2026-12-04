package codingagent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/modelmetadata"
)

func TestMistralDiscoveryFreeTierFiltersBundledAndRestoresOffline(t *testing.T) {
	t.Setenv("MISTRAL_API_KEY", "")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/model-catalog" {
			_, _ = fmt.Fprint(w, `{"fixture":{"models":{"one":{"name":"One","int":42,"tps":123}}}}`)
			return
		}
		if r.URL.Query().Get("surface") != "vibe-code" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer free-vibe-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{
			"models": [
				{
					"id": "zai-glm-5-3-flash-vibe-free",
					"label": "GLM-5.3-Flash Free",
					"aliases": ["zai-glm-5-3-flash"],
					"recommended": true,
					"max_context_length": 1048576,
					"parameters": {"reasoning": ["low", "high", "max"]},
					"capabilities": {"completion_chat": true, "function_calling": true, "vision": true},
					"requires": null,
					"provider": "mistral"
				},
				{
					"id": "mistral-large-4-0",
					"label": "Mistral Large 4",
					"max_context_length": 1048576,
					"capabilities": {"completion_chat": true, "function_calling": true, "vision": true},
					"requires": {"kind": "higher_plan"},
					"provider": "mistral"
				}
			]
		}`)
	}))
	defer server.Close()

	modelsPath := writeModelsJSON(t, fmt.Sprintf(`{"providers":{"mistral":{"api":"openai-completions","baseUrl":%q}}}`, server.URL+"/v1"))
	agentDir := filepath.Dir(modelsPath)
	credentials := ai.NewInMemoryCredentialStore()
	if _, err := credentials.Modify(t.Context(), "mistral", func(*ai.Credential) (*ai.Credential, error) {
		return &ai.Credential{
			Type:      ai.CredentialOAuth,
			Access:    "free-vibe-key",
			AccountID: "user-free|workspace:ws-free",
			Expires:   time.Now().Add(time.Hour).UnixMilli(),
		}, nil
	}); err != nil {
		t.Fatal(err)
	}

	registry := NewModelRegistry(agentDir)
	closed := false
	defer func() {
		if !closed {
			registry.CloseModelTasks()
		}
	}()
	registry.SetCredentialStore(credentials)
	registry.SetModelMetadata(modelmetadata.New(modelmetadata.Options{Store: modelmetadata.NewInMemoryStore(), URL: server.URL, Client: server.Client()}))

	result := registry.RefreshCatalogs(t.Context(), CatalogRefreshOptions{AllowNetwork: true, Providers: []string{"mistral"}})
	if len(result.Errors) != 0 {
		t.Fatalf("mistral refresh errors = %v", result.Errors)
	}
	available, err := registry.GetAvailableModelDataContext(t.Context(), "mistral")
	if err != nil {
		t.Fatal(err)
	}
	if len(available) != 1 || available[0].ID != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("free-tier available models = %+v, want only zai-glm-5-3-flash-vibe-free", available)
	}
	if registry.GetProviderModelDataByID("mistral", "mistral-large-4-0") != nil || registry.GetProviderModelDataByID("mistral", "codestral-latest") != nil {
		t.Fatal("unavailable paid/bundled models remained visible after free-tier discovery")
	}

	registry.CloseModelTasks()
	closed = true

	restarted := NewModelRegistry(agentDir)
	defer restarted.CloseModelTasks()
	restarted.SetCredentialStore(credentials)
	restarted.SetModelMetadata(modelmetadata.New(modelmetadata.Options{Store: modelmetadata.NewInMemoryStore(), URL: server.URL, Client: server.Client()}))
	before := calls.Load()
	result = restarted.RefreshCatalogs(t.Context(), CatalogRefreshOptions{AllowNetwork: false, Providers: []string{"mistral"}})
	if len(result.Errors) != 0 {
		t.Fatalf("offline restore errors = %v", result.Errors)
	}
	if calls.Load() != before {
		t.Fatalf("offline restore contacted network (%d -> %d)", before, calls.Load())
	}
	available, err = restarted.GetAvailableModelDataContext(t.Context(), "mistral")
	if err != nil || len(available) != 1 || available[0].ID != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("offline restored models = %+v, %v", available, err)
	}
}

func TestMistralDiscoverySupportsEnvAPIKeyAndOfflineRestore(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/model-catalog" {
			_, _ = fmt.Fprint(w, `{"fixture":{"models":{"one":{"name":"One","int":42,"tps":123}}}}`)
			return
		}
		if r.URL.Query().Get("surface") != "vibe-code" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer env-free-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"models":[{"id":"zai-glm-5-3-flash-vibe-free","label":"GLM-5.3-Flash Free","max_context_length":1048576,"capabilities":{"function_calling":true}}]}`)
	}))
	defer server.Close()

	t.Setenv("MISTRAL_API_KEY", "env-free-key")
	modelsPath := writeModelsJSON(t, fmt.Sprintf(`{"providers":{"mistral":{"api":"openai-completions","baseUrl":%q}}}`, server.URL))
	agentDir := filepath.Dir(modelsPath)
	credentials, err := ai.OpenSQLiteAuthStorage(filepath.Join(agentDir, "auth.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = credentials.Close() }()

	registry := NewModelRegistry(agentDir)
	closed := false
	defer func() {
		if !closed {
			registry.CloseModelTasks()
		}
	}()
	registry.SetCredentialStore(credentials)
	registry.SetModelMetadata(modelmetadata.New(modelmetadata.Options{Store: modelmetadata.NewInMemoryStore(), URL: server.URL, Client: server.Client()}))

	result := registry.RefreshCatalogs(t.Context(), CatalogRefreshOptions{AllowNetwork: true, Providers: []string{"mistral"}})
	if len(result.Errors) != 0 {
		t.Fatalf("env MISTRAL_API_KEY refresh errors = %v", result.Errors)
	}
	models := registry.GetProviderModelData("mistral")
	if len(models) != 1 || models[0].ID != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("env MISTRAL_API_KEY models = %+v, want only zai-glm-5-3-flash-vibe-free", models)
	}

	registry.CloseModelTasks()
	closed = true

	restarted := NewModelRegistry(agentDir)
	defer restarted.CloseModelTasks()
	restarted.SetCredentialStore(credentials)
	restarted.SetModelMetadata(modelmetadata.New(modelmetadata.Options{Store: modelmetadata.NewInMemoryStore(), URL: server.URL, Client: server.Client()}))
	before := calls.Load()
	result = restarted.RefreshCatalogs(t.Context(), CatalogRefreshOptions{AllowNetwork: false, Providers: []string{"mistral"}})
	if len(result.Errors) != 0 {
		t.Fatalf("offline env MISTRAL_API_KEY restore errors = %v", result.Errors)
	}
	if calls.Load() != before {
		t.Fatalf("offline env restore made network calls")
	}
	models = restarted.GetProviderModelData("mistral")
	if len(models) != 1 || models[0].ID != "zai-glm-5-3-flash-vibe-free" {
		t.Fatalf("offline env MISTRAL_API_KEY models = %+v", models)
	}
}

func TestMistralDiscoveryRoutesAcrossFreeAndPaidAccounts(t *testing.T) {
	t.Setenv("MISTRAL_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/model-catalog" {
			_, _ = fmt.Fprint(w, `{"fixture":{"models":{"one":{"name":"One","int":42,"tps":123}}}}`)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer free-key":
			_, _ = fmt.Fprint(w, `{"models":[{"id":"zai-glm-5-3-flash-vibe-free","label":"GLM Free","capabilities":{"function_calling":true}},{"id":"mistral-large-4-0","label":"Large 4","capabilities":{"function_calling":true},"requires":{"kind":"higher_plan"}}]}`)
		case "Bearer pro-key":
			_, _ = fmt.Fprint(w, `{"models":[{"id":"mistral-large-4-0","label":"Large 4","capabilities":{"function_calling":true}}]}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()

	modelsPath := writeModelsJSON(t, fmt.Sprintf(`{"providers":{"mistral":{"api":"openai-completions","baseUrl":%q}}}`, server.URL))
	agentDir := filepath.Dir(modelsPath)
	credentials, err := ai.OpenSQLiteAuthStorage(filepath.Join(agentDir, "auth.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = credentials.Close() }()
	for _, acct := range []struct{ key, token, id string }{
		{"free", "free-key", "user-free"},
		{"pro", "pro-key", "user-pro"},
	} {
		k := acct.key
		_, err := credentials.SaveAccount(t.Context(), "mistral", &k, ai.Credential{
			Type: ai.CredentialOAuth, Access: acct.token, AccountID: acct.id,
			Expires: time.Now().Add(time.Hour).UnixMilli(),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if selected, err := credentials.SelectAccount(t.Context(), "mistral", "free"); err != nil || !selected {
		t.Fatalf("select free account: %v, %v", selected, err)
	}

	registry := NewModelRegistry(agentDir)
	defer registry.CloseModelTasks()
	registry.SetCredentialStore(credentials)
	registry.SetModelMetadata(modelmetadata.New(modelmetadata.Options{Store: modelmetadata.NewInMemoryStore(), URL: server.URL, Client: server.Client()}))
	if result := registry.RefreshCatalogs(t.Context(), CatalogRefreshOptions{AllowNetwork: true, Providers: []string{"mistral"}}); len(result.Errors) != 0 {
		t.Fatalf("multi-account refresh errors = %v", result.Errors)
	}

	models := registry.GetProviderModelData("mistral")
	if len(models) != 2 || !slices.ContainsFunc(models, func(m *ai.Model) bool { return m.ID == "zai-glm-5-3-flash-vibe-free" }) || !slices.ContainsFunc(models, func(m *ai.Model) bool { return m.ID == "mistral-large-4-0" }) {
		t.Fatalf("expected union of free and pro rosters, got %+v", models)
	}

	large := registry.GetProviderModelDataByID("mistral", "mistral-large-4-0")
	var selectedAccounts []string
	stream := registry.AccountRouter().StreamRoutes(t.Context(), large, ai.AccountRouteRequest{SessionID: "mistral-route"}, func(_ context.Context, sel ai.AccountSelection, _ ai.AccountObserve, _ bool) (*ai.AssistantMessageEventStream, error) {
		selectedAccounts = append(selectedAccounts, *sel.AccountKey)
		return codexRegistrySuccessStream(large.ID), nil
	})
	for range stream.Events(t.Context()) {
	}
	if _, err := stream.ResultContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(selectedAccounts, []string{"pro"}) {
		t.Fatalf("paid-only model routed to %v, want [pro]", selectedAccounts)
	}
}
