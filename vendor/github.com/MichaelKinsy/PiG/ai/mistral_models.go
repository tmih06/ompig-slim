package ai

// Mistral account-scoped model discovery: GET {apiBase}/model-catalog?surface=vibe-code,
// matching mistralai/mistral-vibe (vibe/core/model_catalog/ and
// vibe/core/config/layers/model_catalog.py). The endpoint returns the Vibe Code
// catalog for the credential's account and marks models locked behind a higher
// plan with a non-null `requires` field, so a free-tier account lists only the
// models it can actually run (such as zai-glm-5-3-flash-vibe-free) instead of
// the full bundled catalog.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	mistralProviderID             = "mistral"
	defaultMistralBaseURL         = "https://api.mistral.ai"
	mistralModelCatalogPath       = "/model-catalog"
	mistralModelCatalogSurface    = "vibe-code"
	mistralModelsRequestTimeout   = 15 * time.Second
	mistralModelsResponseLimit    = 4 << 20
	mistralDefaultMaxOutputTokens = 32768
)

type mistralCatalogResponse struct {
	Models json.RawMessage `json:"models"`
}

type mistralCatalogParameters struct {
	Temperature *float64  `json:"temperature"`
	Reasoning   *[]string `json:"reasoning"`
}

type mistralCatalogCapabilities struct {
	CompletionChat  bool `json:"completion_chat"`
	FunctionCalling bool `json:"function_calling"`
	Vision          bool `json:"vision"`
}

type mistralCatalogEntry struct {
	ID               string                     `json:"id"`
	Label            string                     `json:"label"`
	Aliases          []string                   `json:"aliases"`
	Description      *string                    `json:"description"`
	Recommended      bool                       `json:"recommended"`
	MaxContextLength *int                       `json:"max_context_length"`
	Parameters       mistralCatalogParameters   `json:"parameters"`
	Capabilities     mistralCatalogCapabilities `json:"capabilities"`
	Requires         json.RawMessage            `json:"requires"`
	Provider         json.RawMessage            `json:"provider"`
}

// WithMistralModelDiscovery installs Mistral's account-scoped /model-catalog
// roster on the provider for both OAuth browser sign-in keys and MISTRAL_API_KEY
// credentials, with the bundled OMP catalog as fallback before the first
// successful fetch.
func WithMistralModelDiscovery(provider *ModelsProvider) *ModelsProvider {
	if provider == nil || provider.ID != mistralProviderID {
		return provider
	}
	catalog := &accountModelCatalog{
		providerID:   mistralProviderID,
		scopeLabel:   "vibe-live",
		endpoint:     mistralModelCatalogEndpoint,
		identity:     mistralModelIdentity,
		builtin:      func(modelID string) bool { return GetBuiltinModel(mistralProviderID, modelID) != nil },
		acceptAPIKey: true,
	}
	return withAccountModelDiscovery(provider, catalog, fetchMistralModelRoster)
}

// mistralModelIdentity returns a stable, non-secret roster key: account ID when
// known, else a digest of the API key or non-redacted refresh token. Broker-
// redacted credentials without an account ID return false so they stay
// ephemeral instead of collapsing separate accounts onto one store key.
func mistralModelIdentity(credential Credential) (string, bool) {
	if account := strings.TrimSpace(credential.AccountID); account != "" {
		encoded, _ := json.Marshal([]string{"account", account})
		return string(encoded), true
	}
	if credential.Type == CredentialAPIKey {
		if key := strings.TrimSpace(credential.Key); key != "" {
			encoded, _ := json.Marshal([]string{"api-key", accountModelsDigest(mistralProviderID, key)[:32]})
			return string(encoded), true
		}
		return "", false
	}
	if refresh := strings.TrimSpace(credential.Refresh); refresh != "" && refresh != RemoteRefreshSentinel {
		encoded, _ := json.Marshal([]string{"refresh", accountModelsDigest(mistralProviderID, refresh)[:32]})
		return string(encoded), true
	}
	return "", false
}

func mistralCredentialToken(credential *Credential) string {
	if credential == nil {
		return ""
	}
	if credential.Type == CredentialAPIKey {
		return strings.TrimSpace(credential.Key)
	}
	return strings.TrimSpace(credential.Access)
}

func mistralModelCatalogEndpoint(baseURL string) (string, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultMistralBaseURL
	}
	endpoint, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" || endpoint.User != nil {
		return "", errors.New("invalid Mistral base URL")
	}
	path := strings.TrimRight(endpoint.Path, "/")
	lowerPath := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lowerPath, mistralModelCatalogPath):
	case strings.HasSuffix(lowerPath, "/v1"):
		path += mistralModelCatalogPath
	default:
		path += "/v1" + mistralModelCatalogPath
	}
	endpoint.Path = path
	endpoint.RawPath = ""
	endpoint.Fragment = ""
	query := endpoint.Query()
	query.Set("surface", mistralModelCatalogSurface)
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

// mistralModelAPIBase normalizes a Mistral base URL onto the /v1 root that
// openai-completions appends /chat/completions to.
func mistralModelAPIBase(baseURL string) string {
	if strings.TrimSpace(baseURL) == "" {
		return defaultMistralBaseURL + "/v1"
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
		return defaultMistralBaseURL + "/v1"
	}
	path := strings.TrimRight(parsed.Path, "/")
	if strings.HasSuffix(strings.ToLower(path), mistralModelCatalogPath) {
		path = path[:len(path)-len(mistralModelCatalogPath)]
	}
	if !strings.HasSuffix(strings.ToLower(path), "/v1") {
		path += "/v1"
	}
	parsed.Path = path
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func fetchMistralModelRoster(ctx context.Context, baseURL string, credential *Credential) ([]*Model, string, error) {
	token := mistralCredentialToken(credential)
	if token == "" {
		return nil, "", errors.New("Mistral model discovery requires credentials")
	}
	endpoint, err := mistralModelCatalogEndpoint(baseURL)
	if err != nil {
		return nil, "", errors.New("Mistral model discovery endpoint is invalid")
	}
	requestCtx, cancel := context.WithTimeout(ctx, mistralModelsRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", errors.New("Mistral model discovery request could not be created")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", mistralVibeUserAgent)
	client := &http.Client{
		Timeout: mistralModelsRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", context.Cause(ctx)
		}
		return nil, "", errors.New("Mistral model discovery request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, "", errors.New("Mistral model discovery returned HTTP " + strconv.Itoa(response.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, mistralModelsResponseLimit+1))
	if err != nil || len(body) > mistralModelsResponseLimit {
		return nil, "", errors.New("Mistral model discovery response could not be read")
	}
	models, err := parseMistralModelRoster(baseURL, body)
	if err != nil {
		return nil, "", err
	}
	return models, response.Header.Get("ETag"), nil
}

// parseMistralModelRoster decodes GET /v1/model-catalog?surface=vibe-code
// tolerantly (matching mistral-vibe ADR 0014): malformed individual entries are
// skipped, while a non-catalog top-level payload fails so a corrupt body never
// replaces a valid cached roster. Locked models (non-null requires), models
// served by another provider, and non-tool-calling models are excluded.
func parseMistralModelRoster(baseURL string, body []byte) ([]*Model, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil || envelope == nil {
		return nil, errors.New("Mistral model discovery response is invalid")
	}
	rawModels, hasModels := envelope["models"]
	trimmedModels := bytes.TrimSpace(rawModels)
	if !hasModels || len(trimmedModels) == 0 || trimmedModels[0] != '[' {
		return nil, errors.New("Mistral model discovery response is invalid")
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(trimmedModels, &rawEntries); err != nil {
		return nil, errors.New("Mistral model discovery response is invalid")
	}
	apiBase := mistralModelAPIBase(baseURL)
	transportTemplate, visionInputLimits := mistralTransportTemplate()
	seen := make(map[string]struct{}, len(rawEntries))
	models := make([]*Model, 0, len(rawEntries))
	for _, raw := range rawEntries {
		var entry mistralCatalogEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			continue
		}
		if entry.ID == "" || entry.ID != strings.TrimSpace(entry.ID) || strings.IndexFunc(entry.ID, unicode.IsControl) >= 0 {
			continue
		}
		if strings.TrimSpace(entry.Label) == "" {
			continue
		}
		if _, duplicate := seen[entry.ID]; duplicate {
			continue
		}
		if mistralJSONPresent(entry.Requires) {
			continue
		}
		if !mistralProviderMatches(entry.Provider) {
			continue
		}
		if !entry.Capabilities.FunctionCalling {
			continue
		}
		seen[entry.ID] = struct{}{}
		models = append(models, mistralModelFromCatalogEntry(apiBase, entry, transportTemplate, visionInputLimits))
	}
	return models, nil
}

func mistralJSONPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func mistralProviderMatches(raw json.RawMessage) bool {
	if !mistralJSONPresent(raw) {
		return true
	}
	var provider string
	if err := json.Unmarshal(raw, &provider); err != nil {
		return false
	}
	return provider == mistralProviderID
}

func mistralIsFreeModelID(id string) bool {
	lower := strings.ToLower(id)
	return strings.HasSuffix(lower, "-vibe-free") || strings.HasSuffix(lower, "-free")
}

func mistralTransportTemplate() (*ModelCompat, *ModelInputLimits) {
	var compat *ModelCompat
	var visionLimits *ModelInputLimits
	if seed, ok := LookupOMPChatModel(mistralProviderID, "devstral-medium-latest"); ok && seed.Compat != nil {
		compat = cloneCompat(seed.Compat)
	}
	if rows, ok := OMPChatCatalog(mistralProviderID); ok {
		for i := range rows {
			if compat == nil && rows[i].Compat != nil {
				compat = cloneCompat(rows[i].Compat)
			}
			if visionLimits == nil && rows[i].InputLimits != nil && slices.Contains(rows[i].Capabilities, ModelInputImage) {
				visionLimits = rows[i].InputLimits.Clone()
			}
			if compat != nil && visionLimits != nil {
				break
			}
		}
	}
	if compat != nil {
		compat.SupportsUsageInStreaming = new(false)
		compat.SupportsLongCacheRetention = new(false)
	}
	return compat, visionLimits
}

func mistralRelatedBundledModel(entry mistralCatalogEntry, isFree bool) (*Model, bool) {
	for _, alias := range entry.Aliases {
		if candidate, ok := LookupOMPChatModel(mistralProviderID, strings.TrimSpace(alias)); ok {
			return candidate.ToModel(), true
		}
	}
	if isFree {
		lower := strings.ToLower(entry.ID)
		for _, suffix := range []string{"-vibe-free", "-free"} {
			if strings.HasSuffix(lower, suffix) {
				baseID := entry.ID[:len(entry.ID)-len(suffix)]
				if candidate, ok := LookupOMPChatModel(mistralProviderID, baseID); ok {
					return candidate.ToModel(), false
				}
			}
		}
	}
	return nil, false
}

func mistralRelatedBuiltinThinking(entry mistralCatalogEntry, isFree bool) (ThinkingLevelMap, bool) {
	candidates := make([]string, 0, len(entry.Aliases)+3)
	candidates = append(candidates, entry.ID)
	for _, alias := range entry.Aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			candidates = append(candidates, trimmed)
		}
	}
	if isFree {
		lower := strings.ToLower(entry.ID)
		for _, suffix := range []string{"-vibe-free", "-free"} {
			if strings.HasSuffix(lower, suffix) {
				candidates = append(candidates, entry.ID[:len(entry.ID)-len(suffix)])
			}
		}
	}
	for _, id := range candidates {
		if generated, ok := scanModelExact(GeneratedModels, mistralProviderID+"/"+id); ok {
			if builtin := generated.ToModel(); builtin != nil && len(builtin.ThinkingLevelMap) > 0 {
				return cloneThinkingLevelMap(builtin.ThinkingLevelMap), builtin.ProviderMeta.Reasoning
			}
		}
	}
	return nil, false
}

func mistralModelFromCatalogEntry(apiBase string, entry mistralCatalogEntry, transportCompat *ModelCompat, visionInputLimits *ModelInputLimits) *Model {
	isFree := mistralIsFreeModelID(entry.ID)
	var model *Model
	if exact, ok := LookupOMPChatModel(mistralProviderID, entry.ID); ok {
		model = exact.ToModel()
	} else if related, fromAlias := mistralRelatedBundledModel(entry, isFree); related != nil {
		model = &Model{
			Type:             ModelTypeChat,
			ID:               entry.ID,
			ThinkingLevelMap: cloneThinkingLevelMap(related.ThinkingLevelMap),
			InputLimits:      related.InputLimits.Clone(),
			ProviderMeta: ProviderMetadata{
				ProviderID: mistralProviderID,
				API:        APIOpenAICompletions,
				BaseURL:    apiBase,
				Compat:     cloneCompat(related.ProviderMeta.Compat),
				Reasoning:  related.ProviderMeta.Reasoning,
			},
			Capabilities: ModelCapabilities{
				SupportsToolUse: true,
				ContextWindow:   related.Capabilities.ContextWindow,
				MaxOutputTokens: related.Capabilities.MaxOutputTokens,
				MaxThinking:     related.Capabilities.MaxThinking,
			},
		}
		if fromAlias && !isFree {
			model.Capabilities.InputCostPer1M = related.Capabilities.InputCostPer1M
			model.Capabilities.OutputCostPer1M = related.Capabilities.OutputCostPer1M
			model.Capabilities.CacheReadCostPer1M = related.Capabilities.CacheReadCostPer1M
			model.Capabilities.CacheWriteCostPer1M = related.Capabilities.CacheWriteCostPer1M
			model.Capabilities.CostTiers = slices.Clone(related.Capabilities.CostTiers)
		}
	} else {
		model = &Model{
			Type: ModelTypeChat,
			ID:   entry.ID,
			ProviderMeta: ProviderMetadata{
				ProviderID: mistralProviderID,
				API:        APIOpenAICompletions,
				BaseURL:    apiBase,
				Compat:     cloneCompat(transportCompat),
			},
			Capabilities: ModelCapabilities{
				SupportsToolUse: true,
			},
		}
	}
	// Clear any bundled raw catalog record so serialized rosters reflect the
	// live catalog fields rather than a stale bundled descriptor.
	model.catalogRecord = ""
	model.Type = ModelTypeChat
	model.ID = entry.ID
	model.DisplayName = strings.TrimSpace(entry.Label)
	model.ProviderMeta.ProviderID = mistralProviderID
	model.ProviderMeta.API = APIOpenAICompletions
	model.ProviderMeta.BaseURL = apiBase
	if model.ProviderMeta.Compat == nil && transportCompat != nil {
		model.ProviderMeta.Compat = cloneCompat(transportCompat)
	}
	if model.ProviderMeta.Compat != nil {
		model.ProviderMeta.Compat.SupportsUsageInStreaming = new(false)
		model.ProviderMeta.Compat.SupportsLongCacheRetention = new(false)
	}
	model.Capabilities.SupportsToolUse = true
	model.Capabilities.SupportsImages = entry.Capabilities.Vision
	model.Input = []string{ModelInputText}
	if entry.Capabilities.Vision {
		model.Input = append(model.Input, ModelInputImage)
		if model.InputLimits == nil && visionInputLimits != nil {
			model.InputLimits = visionInputLimits.Clone()
		}
	} else {
		model.InputLimits = nil
	}
	if entry.MaxContextLength != nil && *entry.MaxContextLength > 0 {
		model.Capabilities.ContextWindow = *entry.MaxContextLength
	}
	if model.Capabilities.MaxOutputTokens <= 0 {
		model.Capabilities.MaxOutputTokens = mistralDefaultMaxOutputTokens
	}
	if entry.Description != nil && strings.TrimSpace(*entry.Description) != "" {
		model.Description = strings.TrimSpace(*entry.Description)
	}
	if entry.Parameters.Reasoning != nil {
		model.ThinkingLevelMap, model.ProviderMeta.Reasoning = mistralThinkingLevelMap(*entry.Parameters.Reasoning)
		model.Capabilities.MaxThinking = thinkingMaxLevel(model.ProviderMeta.Reasoning, model.ThinkingLevelMap)
	} else if levels, reasoning := mistralRelatedBuiltinThinking(entry, isFree); levels != nil {
		model.ThinkingLevelMap = levels
		model.ProviderMeta.Reasoning = reasoning
		model.Capabilities.MaxThinking = thinkingMaxLevel(model.ProviderMeta.Reasoning, model.ThinkingLevelMap)
	}
	if isFree {
		model.Capabilities.InputCostPer1M = 0
		model.Capabilities.OutputCostPer1M = 0
		model.Capabilities.CacheReadCostPer1M = 0
		model.Capabilities.CacheWriteCostPer1M = 0
		model.Capabilities.CostTiers = nil
	}
	return model
}

// mistralThinkingLevelMap maps /model-catalog reasoning values onto Pi's
// canonical thinking ladder. Both "none" and "off" map to ThinkingOff with
// wire value "none", matching mistral-vibe's reasoning_effort mapping.
func mistralThinkingLevelMap(supported []string) (ThinkingLevelMap, bool) {
	levels := ThinkingLevelMap{
		ThinkingOff: nil, ThinkingMinimal: nil, ThinkingLow: nil, ThinkingMedium: nil,
		ThinkingHigh: nil, ThinkingXHigh: nil, ThinkingMax: nil,
	}
	standard := map[string]ModelThinkingLevel{
		"minimal": ThinkingMinimal, "low": ThinkingLow, "medium": ThinkingMedium,
		"high": ThinkingHigh, "xhigh": ThinkingXHigh, "max": ThinkingMax,
	}
	reasoning := false
	for _, raw := range supported {
		effort := strings.ToLower(strings.TrimSpace(raw))
		if effort == "" {
			continue
		}
		if effort == "none" || effort == "off" {
			levels[ThinkingOff] = new("none")
			continue
		}
		if level, ok := standard[effort]; ok {
			levels[level] = new(effort)
			reasoning = true
		}
	}
	if !reasoning {
		return nil, false
	}
	return levels, true
}
