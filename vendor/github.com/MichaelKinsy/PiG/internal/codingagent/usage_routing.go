package codingagent

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// FetchAccountSessionUsage reads the shared Codex usage cache for one model. It
// propagates store and caller errors, while unavailable endpoint reports yield
// no facts and therefore leave credential-plan routing unchanged.
func (service *UsageService) FetchAccountSessionUsage(ctx context.Context, provider, modelID string) ([]ai.AccountSessionUsage, error) {
	if provider != "openai-codex" && provider != "codex-json" && !ai.IsACPProvider(provider) {
		return nil, nil
	}
	snapshot, err := service.fetchSnapshot(ctx, false, nil, provider, true, true)
	if err != nil {
		return nil, err
	}
	now := service.now()
	facts := make([]ai.AccountSessionUsage, 0, len(snapshot.Reports))
	for _, report := range snapshot.Reports {
		if report.Provider != provider || report.FetchedAt <= 0 || report.FetchedAt > now.UnixMilli() || now.Sub(time.UnixMilli(report.FetchedAt)) > UsageReportTTL {
			continue
		}
		fact, ok := accountSessionUsageFromReport(report, provider, modelID)
		if ok {
			facts = append(facts, fact)
		}
	}
	return facts, nil
}

// SetUsageProviders installs the application's additional quota probes for
// usage-aware account routing. The built-in providers are always included;
// the callback follows MainOptions.UsageProviders ownership and must be cheap
// and safe to call after installation.
func (r *ModelRegistry) SetUsageProviders(providers func() []*ai.UsageProvider) {
	r.accountRouterMu.Lock()
	defer r.accountRouterMu.Unlock()
	r.usageProviders = providers
	// The next preflight rebuilds the service so it sees the new provider set.
	r.accountUsageService = nil
}

func (r *ModelRegistry) routingUsageProviders() []*ai.UsageProvider {
	r.accountRouterMu.Lock()
	callback := r.usageProviders
	r.accountRouterMu.Unlock()
	providers := ai.DefaultUsageProviders()
	if callback != nil {
		providers = append(providers, callback()...)
	}
	return providers
}

func (r *ModelRegistry) accountSessionUsageService() (*UsageService, uint64) {
	generation := r.credentialStoreGeneration.Load()
	providers := r.routingUsageProviders()
	providersFingerprint := usageProvidersFingerprint(providers)
	r.accountRouterMu.Lock()
	defer r.accountRouterMu.Unlock()
	if r.accountUsageService == nil || r.accountUsageServiceGeneration != generation || r.accountUsageProvidersFingerprint != providersFingerprint {
		r.accountUsageService = NewUsageService(UsageServiceOptions{
			Credentials:      registryCredentials{registry: r},
			Accounts:         registryCredentialAccounts{registry: r},
			AccountRouter:    r.accountRouter,
			DisableAutoReset: true,
			Providers:        providers,
			GetAuth: func(ctx context.Context, providerID string, overrides ai.AuthResolutionOverrides) (*ai.AuthResult, error) {
				return r.ResolveRegistryProviderAuth(ctx, providerID, overrides)
			},
			BaseURLFor: func(providerID string) string {
				if provider := r.GetProvider(providerID); provider != nil {
					return provider.BaseURL
				}
				return ""
			},
		})
		r.accountUsageServiceGeneration = generation
		r.accountUsageProvidersFingerprint = providersFingerprint
	}
	return r.accountUsageService, generation
}

// usageProvidersFingerprint identifies the currently discovered probe set. ACP
// harnesses appear asynchronously after registry construction, so discovery must
// rebuild the routing service even when the credential store did not change.
func usageProvidersFingerprint(providers []*ai.UsageProvider) string {
	var fingerprint strings.Builder
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		fingerprint.WriteString(provider.ID)
		fingerprint.WriteByte('\x00')
	}
	return fingerprint.String()
}

func (r *ModelRegistry) invalidateAccountSessionUsage(providerID string, accountKey *string) {
	r.accountRouterMu.Lock()
	service := r.accountUsageService
	r.accountRouterMu.Unlock()
	if service != nil {
		service.invalidateUsageAfterReset(providerID, ai.CredentialAccountInfo{ProviderID: providerID, AccountKey: accountKey})
	}
}

func (r *ModelRegistry) accountSessionUsage(ctx context.Context, providerID, modelID string) ([]ai.AccountSessionUsage, error) {
	if !ModelNetworkEnabled() {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	service, generation := r.accountSessionUsageService()
	if generation != r.credentialStoreGeneration.Load() {
		return nil, nil
	}
	// Reuse the existing usage-probe budget so routing adds no new timeout configuration.
	preflight, cancel := context.WithTimeout(ctx, UsageRequestTimeout)
	defer cancel()
	facts, err := service.FetchAccountSessionUsage(preflight, providerID, modelID)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if errors.Is(err, context.DeadlineExceeded) && context.Cause(preflight) != nil {
		return nil, nil
	}
	if err != nil {
		// Usage is advisory for routing. A failed probe must not make the
		// account preview disappear or block a request; the router falls back
		// to the credential's saved plan and selected-account policy.
		return nil, nil
	}
	if context.Cause(preflight) != nil || generation != r.credentialStoreGeneration.Load() {
		return nil, nil
	}
	return facts, nil
}

func accountSessionUsageFromReport(report ai.UsageReport, provider, modelID string) (ai.AccountSessionUsage, bool) {
	if !report.AccountKeySet {
		return ai.AccountSessionUsage{}, false
	}
	fact := ai.AccountSessionUsage{AccountKey: report.AccountKey, AccountKeySet: true, FetchedAt: report.FetchedAt}
	if plan, ok := report.Metadata["planType"].(string); ok {
		if normalized, recognized := ai.NormalizeCodexAccountPlan(plan); recognized {
			fact.Plan = normalized
		}
	}
	for _, limit := range report.Limits {
		window, ok := accountSessionUsageWindow(limit, provider, modelID)
		if ok {
			fact.Windows = append(fact.Windows, window)
		}
	}
	return fact, fact.Plan != "" || len(fact.Windows) > 0
}

func accountSessionUsageWindow(limit ai.UsageLimit, provider, modelID string) (ai.AccountSessionUsageWindow, bool) {
	if limit.Scope.Provider != provider || limit.Window == nil || limit.Amount.Unit != ai.UsageUnitPercent || !accountSessionLimitMatchesModel(limit, provider, modelID) {
		return ai.AccountSessionUsageWindow{}, false
	}
	windowID := limit.ID[strings.LastIndex(limit.ID, ":")+1:]
	if ai.IsACPProvider(provider) {
		windowID = acpSessionWindowID(limit)
	} else if windowID != "primary" && windowID != "secondary" {
		return ai.AccountSessionUsageWindow{}, false
	}
	window := ai.AccountSessionUsageWindow{ID: windowID, Exhausted: ai.IsUsageLimitExhausted(limit)}
	if limit.Amount.RemainingFraction != nil {
		fraction := *limit.Amount.RemainingFraction
		if !math.IsNaN(fraction) && !math.IsInf(fraction, 0) && fraction >= 0 && fraction <= 1 {
			window.RemainingFraction = new(fraction)
		}
	} else if limit.Amount.UsedFraction != nil {
		fraction := 1 - *limit.Amount.UsedFraction
		if !math.IsNaN(fraction) && !math.IsInf(fraction, 0) && fraction >= 0 && fraction <= 1 {
			window.RemainingFraction = new(fraction)
		}
	}
	if limit.Window.ResetsAt != nil {
		window.ResetsAt = new(*limit.Window.ResetsAt)
	}
	if limit.Window.DurationMs != nil && *limit.Window.DurationMs > 0 {
		window.DurationMs = new(*limit.Window.DurationMs)
	}
	return window, window.Exhausted || window.RemainingFraction != nil || window.ResetsAt != nil
}

// acpSessionWindowID maps a harness quota window into the primary/secondary
// shape account routing already understands. The shorter rolling window is
// primary; weekly and unknown longer windows are secondary.
func acpSessionWindowID(limit ai.UsageLimit) string {
	windowID := limit.Scope.WindowID
	if windowID == "" && limit.Window != nil {
		windowID = limit.Window.ID
	}
	if windowID == "5h" {
		return "primary"
	}
	if limit.Window != nil && limit.Window.DurationMs != nil && *limit.Window.DurationMs > 0 && *limit.Window.DurationMs <= (6*time.Hour).Milliseconds() {
		return "primary"
	}
	return "secondary"
}

func accountSessionLimitMatchesModel(limit ai.UsageLimit, provider, modelID string) bool {
	if ai.IsACPProvider(provider) {
		return acpSessionLimitMatchesModel(limit, provider, modelID)
	}
	if limit.Scope.Tier == "credits" {
		return false
	}
	requestedModel := ai.AccountPolicyModelID(modelID)
	limitModel := ai.AccountPolicyModelID(limit.Scope.ModelID)
	if limitModel != "" && limitModel != requestedModel {
		return false
	}
	if ai.AccountQuotaScope(provider, modelID) == "spark" {
		return limit.Scope.Tier == "spark" || (limitModel != "" && limitModel == requestedModel)
	}
	if limit.Scope.Tier == "spark" {
		return false
	}
	return limit.Scope.Tier == "" || limitModel == requestedModel
}

// acpSessionLimitMatchesModel applies a model-group quota only to the harness
// models that share it. Harness groups are vendor labels, not canonical model
// IDs, so matching is deliberately limited to the families they spell out.
func acpSessionLimitMatchesModel(limit ai.UsageLimit, provider, modelID string) bool {
	tier := strings.ToLower(strings.TrimSpace(limit.Scope.Tier))
	if tier == "" {
		return true
	}
	model := strings.ToLower(ai.AccountPolicyModelID(modelID))
	switch provider {
	case "acp-claude":
		// five_hour/seven_day are shared by every Claude model; only a window
		// whose tier names a family (currently Opus) is model-specific.
		tierFamily := claudeModelFamily(tier)
		return tierFamily == "" || tierFamily == claudeModelFamily(model)
	case "acp-agy":
		group := agyModelGroup(model)
		return group != "" && strings.Contains(tier, group)
	default:
		return false
	}
}

func claudeModelFamily(text string) string {
	for _, family := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(text, family) {
			return family
		}
	}
	return ""
}

func agyModelGroup(model string) string {
	switch {
	case strings.Contains(model, "gemini"):
		return "gemini"
	case strings.Contains(model, "gpt"):
		return "gpt"
	case strings.Contains(model, "claude"), strings.Contains(model, "opus"), strings.Contains(model, "sonnet"):
		return "claude"
	default:
		return ""
	}
}
