package ai

// OpenCode endpoint model discovery. OpenCode's inference gateway publishes the
// v2 models.dev shape at /models; those rows are authoritative for the models
// the endpoint currently routes. The bundled catalog remains only the offline
// or pre-fetch fallback.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	openCodeGoProviderID            = "opencode-go"
	openCodeGoBaseURL               = "https://opencode.ai/inference/go/openai/v1"
	openCodeUserAgent               = "opencode/dev/0.0.0-dev-202611160550/cli"
	openCodeModelsRequestTimeout    = 15 * time.Second
	openCodeModelsResponseLimit     = 4 << 20
	openCodeDefaultImageWidth       = 2000
	openCodeDefaultImageHeight      = 2000
	openCodeDefaultImageMaxBytes    = 4718592
	openCodeDefaultImageJPEGQuality = 80
)

type openCodeModelEnvelope struct {
	Data json.RawMessage `json:"data"`
}

type openCodeModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

type openCodeReasoning struct {
	Supported bool     `json:"supported"`
	Toggle    bool     `json:"toggle"`
	Effort    []string `json:"effort"`
	Budget    *struct {
		Min *float64 `json:"min"`
		Max *float64 `json:"max"`
	} `json:"budget"`
}

type openCodeModelCapabilities struct {
	Tools *struct {
		Supported bool `json:"supported"`
	} `json:"tools"`
	Reasoning   *openCodeReasoning `json:"reasoning"`
	Temperature *bool              `json:"temperature"`
}

type openCodeModelLimit struct {
	Context *float64 `json:"context"`
	Output  *float64 `json:"output"`
}

type openCodeCachePrices struct {
	Read     *float64        `json:"read"`
	Write    json.RawMessage `json:"write"`
	Explicit *struct {
		Write json.RawMessage `json:"write"`
	} `json:"explicit"`
}

type openCodeCostInputOverride struct {
	When  map[string]json.RawMessage `json:"when"`
	Price *float64                   `json:"price"`
	Cache *openCodeCachePrices       `json:"cache"`
}

type openCodeCostOutputOverride struct {
	When  map[string]json.RawMessage `json:"when"`
	Price *float64                   `json:"price"`
}

type openCodeCostText struct {
	Input *struct {
		Unit      string                      `json:"unit"`
		Price     *float64                    `json:"price"`
		Cache     *openCodeCachePrices        `json:"cache"`
		Overrides []openCodeCostInputOverride `json:"overrides"`
	} `json:"input"`
	Output *struct {
		Unit      string                       `json:"unit"`
		Price     *float64                     `json:"price"`
		Overrides []openCodeCostOutputOverride `json:"overrides"`
	} `json:"output"`
}

type openCodeSourceCost struct {
	Text *openCodeCostText `json:"text"`
}

type openCodeAPITools struct {
	Strict   *bool    `json:"strict"`
	Search   *bool    `json:"search"`
	Freeform []string `json:"freeform"`
	Updates  []string `json:"updates"`
}

type openCodeAPICapabilities struct {
	Tools         *openCodeAPITools `json:"tools"`
	EffortUpdates *bool             `json:"effort_updates"`
	SystemUpdates *bool             `json:"system_updates"`
}

type openCodeAPICompatibility struct {
	MaxTokensField string `json:"max_tokens_field"`
	ReasoningField string `json:"reasoning_field"`
}

type openCodeAPIObject struct {
	BaseURL       string                    `json:"base_url"`
	Capabilities  *openCodeAPICapabilities  `json:"capabilities"`
	Compatibility *openCodeAPICompatibility `json:"compatibility"`
}

type openCodeSourceModel struct {
	ID             string                     `json:"id"`
	Type           string                     `json:"type"`
	Name           string                     `json:"name"`
	Description    string                     `json:"description"`
	ReleaseDate    string                     `json:"release_date"`
	Modalities     *openCodeModalities        `json:"modalities"`
	Capabilities   *openCodeModelCapabilities `json:"capabilities"`
	Limit          *openCodeModelLimit        `json:"limit"`
	Cost           *openCodeSourceCost        `json:"cost"`
	API            json.RawMessage            `json:"api"`
	RecommendedAPI json.RawMessage            `json:"recommended_api"`
}

type openCodeAPIEntry struct {
	protocol string
	api      openCodeAPIObject
}

// WithOpenCodeModelDiscovery installs the public endpoint roster published by
// OpenCode itself. Credentials still authenticate Go discovery when present,
// but the endpoint roster is shared rather than account-specific.
func WithOpenCodeModelDiscovery(provider *ModelsProvider) *ModelsProvider {
	if provider == nil || (provider.ID != OpenCodeFreeProviderID && provider.ID != openCodeGoProviderID) {
		return provider
	}
	providerID := provider.ID
	catalog := &accountModelCatalog{
		providerID:     providerID,
		scopeLabel:     "endpoint-v2",
		endpoint:       func(baseURL string) (string, error) { return openCodeModelsEndpoint(providerID, baseURL) },
		identity:       func(Credential) (string, bool) { return "", false },
		builtin:        func(modelID string) bool { return GetBuiltinModel(providerID, modelID) != nil },
		acceptAPIKey:   true,
		endpointScoped: true,
	}
	return withAccountModelDiscovery(provider, catalog, func(ctx context.Context, baseURL string, credential *Credential) ([]*Model, string, error) {
		return fetchOpenCodeModelRoster(ctx, providerID, baseURL, credential)
	})
}

func openCodeDiscoveryBaseURL(providerID string) string {
	if providerID == openCodeGoProviderID {
		return openCodeGoBaseURL
	}
	return opencodeFreeBaseURL
}

func openCodeModelsEndpoint(providerID, baseURL string) (string, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = openCodeDiscoveryBaseURL(providerID)
	}
	endpoint, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" || endpoint.User != nil {
		return "", errors.New("invalid OpenCode base URL")
	}
	path := strings.TrimRight(endpoint.Path, "/")
	if !strings.HasSuffix(strings.ToLower(path), "/models") {
		path += "/models"
	}
	endpoint.Path = path
	endpoint.RawPath = ""
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	return endpoint.String(), nil
}

func fetchOpenCodeModelRoster(ctx context.Context, providerID, baseURL string, credential *Credential) ([]*Model, string, error) {
	endpoint, err := openCodeModelsEndpoint(providerID, baseURL)
	if err != nil {
		return nil, "", errors.New("OpenCode model discovery endpoint is invalid")
	}
	requestCtx, cancel := context.WithTimeout(ctx, openCodeModelsRequestTimeout)
	defer cancel()
	client := &http.Client{
		Timeout: openCodeModelsRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	token := openCodeCredentialToken(credential)
	status, body, etag, err := openCodeModelsRequest(requestCtx, client, endpoint, token)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", context.Cause(ctx)
		}
		return nil, "", errors.New("OpenCode model discovery request failed")
	}
	if token != "" && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		// The endpoint roster is public. A stale or invalid Go credential must
		// not hide it, even though that credential still governs inference.
		status, body, etag, err = openCodeModelsRequest(requestCtx, client, endpoint, "")
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", context.Cause(ctx)
			}
			return nil, "", errors.New("OpenCode model discovery request failed")
		}
	}
	if status != http.StatusOK {
		return nil, "", errors.New("OpenCode model discovery returned HTTP " + strconv.Itoa(status))
	}
	models, err := parseOpenCodeModelRoster(providerID, baseURL, body)
	if err != nil {
		return nil, "", err
	}
	return models, etag, nil
}

func openCodeModelsRequest(ctx context.Context, client *http.Client, endpoint, token string) (int, []byte, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, "", err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", openCodeUserAgent)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, openCodeModelsResponseLimit+1))
	if err != nil || len(body) > openCodeModelsResponseLimit {
		return 0, nil, "", errors.New("response body could not be read")
	}
	return response.StatusCode, body, response.Header.Get("ETag"), nil
}

func openCodeCredentialToken(credential *Credential) string {
	if credential == nil {
		return ""
	}
	if credential.Type == CredentialAPIKey {
		return strings.TrimSpace(credential.Key)
	}
	return strings.TrimSpace(credential.Access)
}

// parseOpenCodeModelRoster decodes the gateway's v2 rows. A corrupt envelope
// fails the refresh; malformed rows and rows no PiG transport can serve are
// skipped, matching OpenCode's own tolerant catalog normalization.
func parseOpenCodeModelRoster(providerID, baseURL string, body []byte) ([]*Model, error) {
	var envelope openCodeModelEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New("OpenCode model discovery response is invalid")
	}
	trimmed := bytes.TrimSpace(envelope.Data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("OpenCode model discovery response is invalid")
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawEntries); err != nil {
		return nil, errors.New("OpenCode model discovery response is invalid")
	}
	discoveryBase := openCodeNormalizedDiscoveryBase(providerID, baseURL)
	seen := make(map[string]struct{}, len(rawEntries))
	models := make([]*Model, 0, len(rawEntries))
	for _, raw := range rawEntries {
		var entry openCodeSourceModel
		if err := json.Unmarshal(raw, &entry); err != nil {
			continue
		}
		if entry.ID == "" || entry.ID != strings.TrimSpace(entry.ID) || strings.IndexFunc(entry.ID, unicode.IsControl) >= 0 {
			continue
		}
		if entry.Type != "chat" || strings.TrimSpace(entry.Name) == "" || entry.ReleaseDate == "" || entry.Modalities == nil || entry.Capabilities == nil {
			continue
		}
		if entry.Capabilities.Tools == nil || !entry.Capabilities.Tools.Supported || entry.Capabilities.Reasoning == nil {
			continue
		}
		if _, duplicate := seen[entry.ID]; duplicate {
			continue
		}
		model := openCodeModelFromEntry(providerID, discoveryBase, entry)
		if model == nil {
			continue
		}
		seen[entry.ID] = struct{}{}
		models = append(models, model)
	}
	return models, nil
}

func openCodeNormalizedDiscoveryBase(providerID, baseURL string) string {
	if strings.TrimSpace(baseURL) == "" {
		return openCodeDiscoveryBaseURL(providerID)
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return openCodeDiscoveryBaseURL(providerID)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func openCodeModelFromEntry(providerID, discoveryBase string, entry openCodeSourceModel) *Model {
	api, transport, ok := openCodeSelectAPI(entry)
	if !ok {
		return nil
	}
	input := openCodeInputModalities(entry.Modalities.Input)
	if len(input) == 0 {
		return nil
	}
	baseURL, valid := openCodeAPIBaseURL(transport, api.BaseURL, discoveryBase)
	if !valid {
		return nil
	}
	inputCost, outputCost, cacheRead, cacheWrite, tiers, priced := openCodeCost(entry.Cost)
	if providerID == OpenCodeFreeProviderID && (!priced || !openCodeCostIsZero(inputCost, outputCost, cacheRead, cacheWrite, tiers)) {
		return nil
	}
	var contextLimit, outputLimit *float64
	if entry.Limit != nil {
		contextLimit = entry.Limit.Context
		outputLimit = entry.Limit.Output
	}
	reference := openCodeBundledReference(providerID, entry.ID)
	generated := GeneratedModel{
		ID:                   entry.ID,
		Provider:             providerID,
		DisplayName:          strings.TrimSpace(entry.Name),
		API:                  transport,
		BaseURL:              baseURL,
		ContextWindow:        openCodeTokenCount(contextLimit),
		MaxOutputTokens:      openCodeTokenCount(outputLimit),
		InputCostPerMTokens:  inputCost,
		OutputCostPerMTokens: outputCost,
		CacheReadCost:        cacheRead,
		CacheWriteCost:       cacheWrite,
		Tiers:                tiers,
		Capabilities:         input,
		Description:          strings.TrimSpace(entry.Description),
	}
	if reference != nil {
		referenceAPI := reference.API
		if referenceAPI == "" {
			referenceAPI = APIOpenAICompletions
		}
		if referenceAPI == transport {
			generated.Compat = openCodeReferenceCompat(reference.Compat)
		}
		generated.InputLimits = reference.InputLimits.Clone()
		generated.SamplingParams = cloneSamplingParams(reference.SamplingParams)
		generated.PromptCache = maps.Clone(reference.PromptCache)
		generated.Int = cloneFloat64Value(reference.Int)
		generated.TPS = cloneFloat64Value(reference.TPS)
		generated.Priority = cloneFloat64Value(reference.Priority)
	}
	if len(input) > 1 && generated.InputLimits == nil {
		generated.InputLimits = openCodeDefaultImageInputLimits()
	}
	reasoning, levelMap := openCodeReasoningMetadata(entry.Capabilities.Reasoning, transport, reference)
	generated.Reasoning = reasoning
	generated.ThinkingLevelMap = levelMap
	generated.Compat = openCodeEndpointCompat(generated.Compat, transport, api, entry.Capabilities)
	model := generated.ToModel()
	model.catalogRecord = ""
	model.Catalog = &ModelCatalogProvenance{Source: "endpoint", Provider: providerID, ModelID: entry.ID}
	return model
}

func openCodeBundledReference(providerID, modelID string) *GeneratedModel {
	if generated, ok := scanModelExact(GeneratedModels, providerID+"/"+modelID); ok {
		return generated
	}
	if generated, ok := LookupOMPChatModel(providerID, modelID); ok {
		return &generated
	}
	return nil
}

func openCodeSelectAPI(entry openCodeSourceModel) (openCodeAPIObject, API, bool) {
	apis, ok := openCodeOrderedAPIs(entry.API)
	if !ok {
		return openCodeAPIObject{}, "", false
	}
	recommended := openCodeRecommendedAPI(entry.RecommendedAPI)
	for _, candidate := range apis {
		if candidate.protocol != recommended {
			continue
		}
		if transport, supported := openCodeTransport(candidate.protocol); supported {
			return candidate.api, transport, true
		}
	}
	for _, candidate := range apis {
		if transport, supported := openCodeTransport(candidate.protocol); supported {
			return candidate.api, transport, true
		}
	}
	return openCodeAPIObject{}, "", false
}

func openCodeTransport(protocol string) (API, bool) {
	switch protocol {
	case "chat-completions":
		return APIOpenAICompletions, true
	case "responses":
		return APIOpenAIResponses, true
	case "messages":
		return APIAnthropicMessages, true
	case "generate-content":
		return APIGoogleGenerativeAI, true
	default:
		return "", false
	}
}

func openCodeOrderedAPIs(raw json.RawMessage) ([]openCodeAPIEntry, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	token, err := decoder.Token()
	if err != nil {
		return nil, false
	}
	opening, ok := token.(json.Delim)
	if !ok || opening != '{' {
		return nil, false
	}
	var entries []openCodeAPIEntry
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		protocol, ok := keyToken.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		var api openCodeAPIObject
		if err := json.Unmarshal(value, &api); err == nil {
			entries = append(entries, openCodeAPIEntry{protocol: protocol, api: api})
		}
	}
	return entries, true
}

func openCodeRecommendedAPI(raw json.RawMessage) string {
	var recommended string
	if err := json.Unmarshal(raw, &recommended); err != nil {
		return ""
	}
	return recommended
}

func openCodeInputModalities(input []string) []string {
	text, image := false, false
	for _, modality := range input {
		modality = strings.ToLower(strings.TrimSpace(modality))
		if modality == ModelInputText {
			text = true
		}
		if modality == ModelInputImage || strings.HasPrefix(modality, "image/") {
			image = true
		}
	}
	if !text {
		return nil
	}
	if image {
		return []string{ModelInputText, ModelInputImage}
	}
	return []string{ModelInputText}
}

func openCodeAPIBaseURL(transport API, raw, discoveryBase string) (string, bool) {
	base := strings.TrimSpace(raw)
	if base == "" {
		base = openCodeFallbackAPIBase(transport, discoveryBase)
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	if transport == APIAnthropicMessages && strings.HasSuffix(strings.ToLower(parsed.Path), "/v1") {
		parsed.Path = parsed.Path[:len(parsed.Path)-len("/v1")]
	}
	return parsed.String(), true
}

func openCodeFallbackAPIBase(transport API, discoveryBase string) string {
	base := strings.TrimRight(discoveryBase, "/")
	prefix, found := strings.CutSuffix(base, "/openai/v1")
	if !found {
		return base
	}
	switch transport {
	case APIAnthropicMessages:
		return prefix + "/anthropic"
	case APIGoogleGenerativeAI:
		return prefix + "/google/v1beta"
	default:
		return base
	}
}

func openCodeTokenCount(value *float64) int {
	if value == nil || *value <= 0 || *value > math.MaxInt || math.Trunc(*value) != *value {
		return 0
	}
	return int(*value)
}

// openCodeCost ports the v2 text-price normalization in OpenCode's
// models-dev.ts: per-token input/output prices only, context overrides as
// highest-threshold tiers, and the first cache-write TTL as the write price.
func openCodeCost(source *openCodeSourceCost) (input, output, cacheRead, cacheWrite float64, tiers []CostTier, priced bool) {
	if source == nil || source.Text == nil || source.Text.Input == nil || source.Text.Output == nil {
		return 0, 0, 0, 0, nil, false
	}
	textInput, textOutput := source.Text.Input, source.Text.Output
	if textInput.Price == nil || textOutput.Price == nil || !openCodePerToken(textInput.Unit) || !openCodePerToken(textOutput.Unit) {
		return 0, 0, 0, 0, nil, false
	}
	input, output = *textInput.Price, *textOutput.Price
	if textInput.Cache != nil && textInput.Cache.Read != nil {
		cacheRead = *textInput.Cache.Read
	}
	cacheWrite, _ = openCodeCacheWrite(textInput.Cache)
	tierBySize := map[float64]*CostTier{}
	var sizes []float64
	tier := func(when map[string]json.RawMessage) *CostTier {
		if len(when) != 1 {
			return nil
		}
		rawContext, ok := when["context"]
		if !ok {
			return nil
		}
		var condition struct {
			GT  *float64 `json:"gt"`
			GTE *float64 `json:"gte"`
		}
		if err := json.Unmarshal(rawContext, &condition); err != nil {
			return nil
		}
		sizeValue := condition.GT
		if sizeValue == nil {
			sizeValue = condition.GTE
		}
		if sizeValue == nil || *sizeValue < 0 || math.IsInf(*sizeValue, 0) || math.IsNaN(*sizeValue) {
			return nil
		}
		size := *sizeValue
		if existing := tierBySize[size]; existing != nil {
			return existing
		}
		created := &CostTier{InputTokensAbove: size, InputCostPer1M: input, OutputCostPer1M: output, CacheReadCostPer1M: cacheRead, CacheWriteCostPer1M: cacheWrite}
		tierBySize[size] = created
		sizes = append(sizes, size)
		return created
	}
	for _, override := range textInput.Overrides {
		entry := tier(override.When)
		if entry == nil {
			continue
		}
		if override.Price != nil {
			entry.InputCostPer1M = *override.Price
		}
		if override.Cache != nil {
			if override.Cache.Read != nil {
				entry.CacheReadCostPer1M = *override.Cache.Read
			}
			if write, ok := openCodeCacheWrite(override.Cache); ok {
				entry.CacheWriteCostPer1M = write
			}
		}
	}
	for _, override := range textOutput.Overrides {
		entry := tier(override.When)
		if entry != nil && override.Price != nil {
			entry.OutputCostPer1M = *override.Price
		}
	}
	for _, size := range sizes {
		tiers = append(tiers, *tierBySize[size])
	}
	return input, output, cacheRead, cacheWrite, tiers, true
}

func openCodePerToken(unit string) bool {
	return unit == "" || unit == "token"
}

func openCodeCacheWrite(cache *openCodeCachePrices) (float64, bool) {
	if cache == nil {
		return 0, false
	}
	if write, ok := openCodeFirstJSONNumber(cache.Write); ok {
		return write, true
	}
	if cache.Explicit != nil {
		return openCodeFirstJSONNumber(cache.Explicit.Write)
	}
	return 0, false
}

func openCodeFirstJSONNumber(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var number float64
	if err := json.Unmarshal(trimmed, &number); err == nil {
		return number, true
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	token, err := decoder.Token()
	if err != nil {
		return 0, false
	}
	opening, ok := token.(json.Delim)
	if !ok || opening != '{' {
		return 0, false
	}
	for decoder.More() {
		if _, err := decoder.Token(); err != nil {
			return 0, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return 0, false
		}
		if err := json.Unmarshal(value, &number); err == nil {
			return number, true
		}
	}
	return 0, false
}

func openCodeCostIsZero(input, output, cacheRead, cacheWrite float64, tiers []CostTier) bool {
	if input != 0 || output != 0 || cacheRead != 0 || cacheWrite != 0 {
		return false
	}
	for _, tier := range tiers {
		if tier.InputCostPer1M != 0 || tier.OutputCostPer1M != 0 || tier.CacheReadCostPer1M != 0 || tier.CacheWriteCostPer1M != 0 {
			return false
		}
	}
	return true
}

func openCodeReasoningMetadata(reasoning *openCodeReasoning, transport API, reference *GeneratedModel) (bool, ThinkingLevelMap) {
	if reasoning == nil || !reasoning.Supported {
		return false, nil
	}
	if reasoning.Effort == nil && reasoning.Budget != nil && reference != nil {
		return true, cloneThinkingLevelMap(reference.ThinkingLevelMap)
	}
	return true, openCodeThinkingLevelMap(reasoning, transport)
}

func openCodeThinkingLevelMap(reasoning *openCodeReasoning, transport API) ThinkingLevelMap {
	if len(reasoning.Effort) == 0 {
		// Pi's reasoning models without an effort control keep their ordinary
		// inert level list; there is no wire effort to restrict.
		return nil
	}
	levels := ThinkingLevelMap{}
	supported := map[ModelThinkingLevel]string{}
	for _, raw := range reasoning.Effort {
		effort := strings.ToLower(strings.TrimSpace(raw))
		var level ModelThinkingLevel
		ok := true
		switch effort {
		case "none", "off":
			level = ThinkingOff
		case "minimal":
			level = ThinkingMinimal
		case "low":
			level = ThinkingLow
		case "medium":
			level = ThinkingMedium
		case "high":
			level = ThinkingHigh
		case "xhigh":
			level = ThinkingXHigh
		case "max":
			level = ThinkingMax
		default:
			ok = false
		}
		if !ok {
			continue
		}
		supported[level] = effort
	}
	canonical := []ModelThinkingLevel{ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh}
	for _, level := range canonical {
		effort, ok := supported[level]
		if !ok {
			if level == ThinkingOff && reasoning.Toggle && (transport == APIAnthropicMessages || transport == APIGoogleGenerativeAI) {
				continue
			}
			levels[level] = nil
			continue
		}
		if level != ThinkingOff || transport == APIOpenAICompletions || transport == APIOpenAIResponses {
			levels[level] = new(effort)
		}
	}
	for _, level := range []ModelThinkingLevel{ThinkingXHigh, ThinkingMax} {
		if effort, ok := supported[level]; ok {
			levels[level] = new(effort)
		}
	}
	return levels
}

// openCodeReferenceCompat keeps provider quirks PiG learned from its catalog,
// while discarding fields the v2 endpoint owns. In particular omitted
// max_tokens_field or reasoning_field values must not resurrect stale static ones.
func openCodeReferenceCompat(reference *ModelCompat) *ModelCompat {
	compat := cloneCompat(reference)
	if compat == nil {
		return nil
	}
	compat.MaxTokensField = ""
	compat.RequiresReasoningContentOnAssistantMessages = nil
	compat.SupportsReasoningEffort = nil
	compat.SupportsStrictMode = nil
	compat.SupportsStrictTools = nil
	compat.SupportsOpenAIGrammarTools = nil
	compat.SupportsToolSearch = nil
	compat.SupportsTemperature = nil
	compat.SupportsMidConvoEffort = nil
	compat.SupportsMidConvoSystemMessages = nil
	compat.SupportsMidConvoToolAdditions = nil
	compat.SupportsMidConvoToolChanges = nil
	compat.ForceAdaptiveThinking = nil
	return compat
}

func openCodeEndpointCompat(compat *ModelCompat, transport API, api openCodeAPIObject, capabilities *openCodeModelCapabilities) *ModelCompat {
	ensure := func() *ModelCompat {
		if compat == nil {
			compat = &ModelCompat{}
		}
		return compat
	}
	if api.Compatibility != nil {
		if api.Compatibility.MaxTokensField == "max_tokens" || api.Compatibility.MaxTokensField == "max_completion_tokens" {
			ensure().MaxTokensField = api.Compatibility.MaxTokensField
		}
		if api.Compatibility.ReasoningField != "" {
			// Pi replays observed scalar reasoning under the field it arrived in. The
			// one compatibility boolean is the DeepSeek-style requirement that even an
			// assistant message without reasoning carries reasoning_content.
			ensure().RequiresReasoningContentOnAssistantMessages = new(api.Compatibility.ReasoningField == "reasoning_content")
		}
	}
	if capabilities.Temperature != nil {
		ensure().SupportsTemperature = new(*capabilities.Temperature)
	}
	if transport == APIOpenAICompletions || transport == APIOpenAIResponses {
		effortCount := 0
		if capabilities.Reasoning != nil {
			effortCount = len(capabilities.Reasoning.Effort)
		}
		ensure().SupportsReasoningEffort = new(effortCount > 0)
	}
	if transport == APIAnthropicMessages && capabilities.Reasoning != nil && capabilities.Reasoning.Supported {
		reasoning := capabilities.Reasoning
		if len(reasoning.Effort) > 0 || (reasoning.Toggle && reasoning.Budget == nil) {
			ensure().ForceAdaptiveThinking = new(true)
		}
	}
	if api.Capabilities == nil {
		return compat
	}
	// OpenCode's v2 normalization treats only a tested true as support; false
	// and unset both leave the transport's own detection in place.
	if api.Capabilities.EffortUpdates != nil && *api.Capabilities.EffortUpdates {
		ensure().SupportsMidConvoEffort = new(true)
	}
	if api.Capabilities.SystemUpdates != nil && *api.Capabilities.SystemUpdates {
		ensure().SupportsMidConvoSystemMessages = new(true)
	}
	tools := api.Capabilities.Tools
	if tools == nil {
		return compat
	}
	if tools.Strict != nil {
		if transport == APIAnthropicMessages {
			ensure().SupportsStrictTools = new(*tools.Strict)
		} else {
			ensure().SupportsStrictMode = new(*tools.Strict)
		}
	}
	if tools.Search != nil {
		ensure().SupportsToolSearch = new(*tools.Search)
	}
	if tools.Freeform != nil {
		freeform := slices.Contains(tools.Freeform, "lark") || slices.Contains(tools.Freeform, "regex")
		ensure().SupportsOpenAIGrammarTools = new(freeform)
	}
	if tools.Updates != nil {
		additions := false
		changes := false
		for _, update := range tools.Updates {
			switch update {
			case "add":
				additions = true
			case "remove", "replace":
				changes = true
			}
		}
		ensure().SupportsMidConvoToolAdditions = new(additions)
		ensure().SupportsMidConvoToolChanges = new(changes)
	}
	return compat
}

func openCodeDefaultImageInputLimits() *ModelInputLimits {
	return &ModelInputLimits{Images: &ModelImageInputLimits{Resize: &ModelImageResizeOptions{
		MaxWidth: openCodeDefaultImageWidth, MaxHeight: openCodeDefaultImageHeight,
		MaxBytes: openCodeDefaultImageMaxBytes, JPEGQuality: openCodeDefaultImageJPEGQuality,
	}}}
}
