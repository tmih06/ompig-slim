package codingagent

// Ports packages/coding-agent/src/core/provider-usage.ts: provider quota
// fetching across every stored account plus ambient auth, with the upstream
// per-(provider, endpoint, account) cache, failure cool-down, in-flight
// coalescing, waiter cancellation and credential-only refresh.

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// Upstream service constants (provider-usage.ts).
const (
	// UsageRequestTimeout is the upstream default request budget.
	UsageRequestTimeout = 10 * time.Second
	// UsageReportTTL is the upstream report TTL before refresh.
	UsageReportTTL = ai.AccountSessionUsageFreshness
	// usageFailureCoolDown is the per-credential cool-down after a failure.
	usageFailureCoolDown = 10 * time.Second
	// UsageLastGoodRetention is how long a failed probe may serve its last good
	// report.
	UsageLastGoodRetention = 24 * time.Hour
	// usageOAuthRefreshSkew refreshes a token this close to expiry.
	usageOAuthRefreshSkew = 5 * time.Minute
	// NoConfiguredCredential is the reason marker for a provider with no stored,
	// runtime or environment credential.
	NoConfiguredCredential = "no configured credential"
)

// UsageServiceOptions configures a UsageService.
type UsageServiceOptions struct {
	// Credentials is the account-aware credential store. A store without
	// ListAccounts falls back to the single-credential List/Read surface.
	Credentials ai.CredentialStore
	// Accounts, when set, is the multi-account view of the same store.
	Accounts ai.AccountCredentialStore
	// AccountRouter owns request-local backoffs; a confirmed reset heals the
	// same scopes there as in the persisted store. Nil keeps local blocks intact.
	AccountRouter *ai.AccountRouter
	// GetAuth resolves request auth, refreshing one account's OAuth token near
	// expiry or after a Codex JSON usage 401. Overrides carry the account scope,
	// distinguishing an explicit identity-less account from the selected one.
	// The resolver owns lifecycle changes, including retirement of dead imports.
	GetAuth func(ctx context.Context, providerID string, overrides ai.AuthResolutionOverrides) (*ai.AuthResult, error)
	// BaseURLFor reports a configured provider base URL.
	BaseURLFor func(providerID string) string
	// HTTPClient is the client every probe uses. Nil means http.DefaultClient.
	HTTPClient *http.Client
	// Logger receives probe warnings.
	Logger ai.UsageLogger
	// Providers overrides the built-in registry (tests, extension providers).
	Providers []*ai.UsageProvider
	// Now reports the current time; nil means time.Now.
	Now func() time.Time
	// Random returns a float in [0,1) for cache jitter; nil means math/rand.
	Random func() float64
	// AutoResetProviderDefault reads the persisted provider default for new accounts.
	AutoResetProviderDefault func(providerID string) bool
	// SetAutoResetProviderDefault persists the provider default for new accounts.
	SetAutoResetProviderDefault func(providerID string, enabled bool) error
	// DisableAutoReset keeps observational routing preflights from redeeming resets.
	DisableAutoReset bool
}

// UsageService caches quota reports for the usage dashboard or account routing.
type UsageService struct {
	options   UsageServiceOptions
	providers []*ai.UsageProvider

	mu         sync.Mutex
	cache      map[string]*usageCacheEntry
	cacheEpoch map[string]uint64
	inFlight   map[string]*usageSharedProbe

	// resetRedeemMu guards redeemInFlight, the per-account redemption slots that
	// keep one account from spending two saved resets at once.
	resetRedeemMu  sync.Mutex
	redeemInFlight map[string]*redeemInFlight
}

// usageCacheEntry is one cached probe result.
type usageCacheEntry struct {
	report      *ai.UsageReport
	expiresAt   time.Time
	reason      string
	unsupported bool
	lastGood    *usageLastGood
	// cacheVersion records the provider's cache shape when the entry was built.
	cacheVersion int
}

// usageLastGood is the last successful report of one cache key.
type usageLastGood struct {
	report    ai.UsageReport
	fetchedAt time.Time
}

// usageProbeResult is the outcome of one credential probe.
type usageProbeResult struct {
	report *ai.UsageReport
	reason string
	// unsupported marks a fetcher that declined the credential shape, so an
	// ambient probe is not reported as a failed account.
	unsupported bool
	// authRejected preserves a 401 through the probe/cache boundary so stored
	// imports can recover through auth resolution, not usage-owned deletion.
	authRejected bool
}

// usageSharedProbe is one in-flight upstream probe shared by every caller.
type usageSharedProbe struct {
	done       chan struct{}
	result     usageProbeResult
	cacheEpoch uint64
	waiters    atomic.Int64
	settled    atomic.Bool
	cancel     context.CancelFunc
	contextErr error
}

// usageProbeTarget is what to probe for one stored account or ambient key.
type usageProbeTarget struct {
	provider   string
	accountKey *string
	impl       *ai.UsageProvider
	baseURL    string
	credential ai.UsageCredential
}

// usageProviderProbe is one provider's probe work: specific accounts, or
// ambient auth when none is stored.
type usageProviderProbe struct {
	provider string
	impl     *ai.UsageProvider
	baseURL  string
	accounts []ai.CredentialAccountInfo
}

// NewUsageService builds a quota service. A nil store probes ambient auth only.
func NewUsageService(options UsageServiceOptions) *UsageService {
	providers := options.Providers
	if providers == nil {
		providers = ai.DefaultUsageProviders()
	}
	return &UsageService{
		options:    options,
		providers:  providers,
		cache:      map[string]*usageCacheEntry{},
		cacheEpoch: map[string]uint64{},
		inFlight:   map[string]*usageSharedProbe{},
	}
}

// now reports the service clock.
func (service *UsageService) now() time.Time {
	if service.options.Now != nil {
		return service.options.Now()
	}
	return time.Now()
}

// random returns the jitter source.
func (service *UsageService) random() float64 {
	if service.options.Random != nil {
		return service.options.Random()
	}
	return defaultUsageRandom()
}

// FetchSnapshot probes configured accounts concurrently and returns the final
// snapshot in provider/account order. force bypasses freshness for user refresh.
func (service *UsageService) FetchSnapshot(ctx context.Context, force bool) (ai.UsageSnapshot, error) {
	return service.FetchSnapshotProgress(ctx, force, nil)
}

type usageSnapshotLabel struct {
	probe   *usageProviderProbe
	account *ai.CredentialAccountInfo
}

// FetchSnapshotProgress publishes completed accounts as they arrive, so an
// unavailable endpoint cannot hide healthy providers behind its timeout. Each
// push is a new snapshot in stable provider/account order. Cached accounts are
// published immediately without network when force is false. The caller owns
// push and receives no calls after this method returns.
func (service *UsageService) FetchSnapshotProgress(ctx context.Context, force bool, push func(ai.UsageSnapshot)) (ai.UsageSnapshot, error) {
	return service.fetchSnapshot(ctx, force, push, "", false, false)
}

// FetchProviderSnapshot shares the dashboard cache and account probe logic but
// never contacts unrelated providers during a model's usage-aware preflight.
func (service *UsageService) FetchProviderSnapshot(ctx context.Context, provider string, force bool) (ai.UsageSnapshot, error) {
	return service.fetchSnapshot(ctx, force, nil, provider, false, false)
}

// fetchSnapshot owns cancellation, parallel account probes and ordered reporting.
func (service *UsageService) fetchSnapshot(ctx context.Context, force bool, push func(ai.UsageSnapshot), provider string, strictStoreErrors, oauthOnly bool) (ai.UsageSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return ai.UsageSnapshot{}, err
	}
	probes, err := service.collectProbes(ctx)
	if err != nil {
		return ai.UsageSnapshot{}, err
	}
	var labels []usageSnapshotLabel
	for _, probe := range probes {
		if provider != "" && probe.provider != provider {
			continue
		}
		if oauthOnly {
			for i := range probe.accounts {
				if probe.accounts[i].Type == ai.CredentialOAuth {
					labels = append(labels, usageSnapshotLabel{probe: probe, account: &probe.accounts[i]})
				}
			}
			continue
		}
		if len(probe.accounts) == 0 {
			labels = append(labels, usageSnapshotLabel{probe: probe})
			continue
		}
		for i := range probe.accounts {
			labels = append(labels, usageSnapshotLabel{probe: probe, account: &probe.accounts[i]})
		}
	}
	results := make([]usageProbeResult, len(labels))
	completed := make([]bool, len(labels))
	type response struct {
		index  int
		result usageProbeResult
		err    error
	}
	responses := make(chan response, len(labels))
	workCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	// provider-usage.ts starts all account requests before Promise.all. Keep
	// the same independence, including accounts belonging to one provider.
	for index := range labels {
		workers.Go(func() {
			if workCtx.Err() != nil {
				return
			}
			label := labels[index]
			var result usageProbeResult
			var err error
			if label.account == nil {
				result, err = service.fetchAmbient(workCtx, label.probe, force)
			} else {
				result, err = service.fetchAccount(workCtx, label.probe, *label.account, force, strictStoreErrors)
			}
			responses <- response{index, result, err}
		})
	}
	defer func() { cancel(); workers.Wait() }()
	for range labels {
		select {
		case <-ctx.Done():
			return ai.UsageSnapshot{}, context.Cause(ctx)
		case response := <-responses:
			if response.err != nil {
				return ai.UsageSnapshot{}, response.err
			}
			results[response.index], completed[response.index] = response.result, true
			if push != nil && response.result.reason != NoConfiguredCredential && !(labels[response.index].account == nil && response.result.unsupported) {
				push(service.usageSnapshot(labels, results, completed))
			}
		}
	}
	return service.usageSnapshot(labels, results, completed), nil
}

func (service *UsageService) usageSnapshot(labels []usageSnapshotLabel, results []usageProbeResult, completed []bool) ai.UsageSnapshot {
	snapshot := ai.UsageSnapshot{Reports: make([]ai.UsageReport, 0, len(results))}
	for index := range results {
		if !completed[index] {
			continue
		}
		result := results[index]
		if result.report != nil {
			snapshot.Reports = append(snapshot.Reports, *result.report)
			continue
		}
		// A provider nothing is configured for was never asked; reporting it would
		// invent a failure.
		if result.reason == NoConfiguredCredential {
			continue
		}
		entry := labels[index]
		// An ambient key the endpoint does not accept is not a failed account.
		if entry.account == nil && result.unsupported {
			continue
		}
		reason := result.reason
		if reason == "" {
			reason = "no usage reported"
		}
		unavailable := ai.UsageUnavailableAccount{Provider: entry.probe.provider, Reason: reason}
		if entry.probe.impl.SelfAuthenticated {
			unavailable.Label = entry.probe.provider
		} else if entry.account == nil {
			unavailable.Label = entry.probe.provider + " (environment)"
			unavailable.Ambient = true
		} else {
			accountKey := entry.account.AccountKey
			if accountKey != nil {
				copied := *accountKey
				unavailable.AccountKey = &copied
			}
			unavailable.Label = service.unavailableLabel(entry.probe.provider, entry.account)
		}
		snapshot.UnavailableAccounts = append(snapshot.UnavailableAccounts, unavailable)
	}
	return snapshot
}

// SelfAuthenticated reports whether a provider signs its quota probe in by
// itself, so it has one account and no route to resolve. It reads no
// credentials and is safe on the UI loop. ompig-slim addition.
func (service *UsageService) SelfAuthenticated(providerID string) bool {
	return slices.ContainsFunc(service.providers, func(provider *ai.UsageProvider) bool {
		return provider != nil && provider.ID == providerID && provider.SelfAuthenticated
	})
}

// ActiveAccount reads the identity of the account a provider currently uses,
// without selecting or refreshing anything.
func (service *UsageService) ActiveAccount(ctx context.Context, providerID string, accountKey ...*string) (ai.UsageActiveAccount, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	var key *string
	if len(accountKey) > 0 {
		// One argument names the exact account; a nil key is an identity-less
		// account, not the store's selection.
		key = accountKey[0]
		if service.options.Accounts == nil {
			return ai.UsageActiveAccount{}, false
		}
		credential, err := service.options.Accounts.ReadAccount(ctx, providerID, key)
		if err != nil || credential == nil {
			return ai.UsageActiveAccount{}, false
		}
		return service.activeAccount(credential, key)
	}
	// No argument asks for the store's selected account. A self-signing
	// provider falls back to its ambient sign-in only when no stored account
	// exists; an imported account is the active account once present.
	if service.options.Credentials == nil {
		return ai.UsageActiveAccount{}, service.SelfAuthenticated(providerID)
	}
	credential, err := service.options.Credentials.Read(ctx, providerID)
	if err != nil {
		return ai.UsageActiveAccount{}, false
	}
	if credential == nil {
		return ai.UsageActiveAccount{}, service.SelfAuthenticated(providerID)
	}
	// Read resolves the selection, which may be a named account: report its key
	// when the store can describe it.
	if service.options.Accounts != nil {
		if accounts, err := service.options.Accounts.ListAccounts(ctx); err == nil {
			for _, account := range accounts {
				if account.ProviderID != providerID || !account.Active {
					continue
				}
				key = account.AccountKey
				break
			}
		}
	}
	return service.activeAccount(credential, key)
}

// activeAccount renders the non-secret identity of one credential.
func (service *UsageService) activeAccount(credential *ai.Credential, key *string) (ai.UsageActiveAccount, bool) {
	active := ai.UsageActiveAccount{AccountKey: key}
	if settings := ai.AccountCredentialSettings(*credential); settings != nil {
		active.Email = settings.Email
		active.AccountID = settings.AccountID
		active.OrgID = settings.OrgID
		active.OrgName = settings.OrgName
	}
	return active, true
}

// collectProbes lists every account of every provider with a usage endpoint.
func (service *UsageService) collectProbes(ctx context.Context) ([]*usageProviderProbe, error) {
	configured := make(map[string]*ai.UsageProvider, len(service.providers))
	order := make([]string, 0, len(service.providers))
	for _, provider := range service.providers {
		if provider == nil || provider.FetchUsage == nil {
			continue
		}
		if _, seen := configured[provider.ID]; seen {
			continue
		}
		configured[provider.ID] = provider
		order = append(order, provider.ID)
	}
	accountsByProvider := map[string][]ai.CredentialAccountInfo{}
	if service.options.Accounts != nil {
		accounts, err := service.options.Accounts.ListAccounts(ctx)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			if _, ok := configured[account.ProviderID]; !ok {
				continue
			}
			accountsByProvider[account.ProviderID] = append(accountsByProvider[account.ProviderID], account)
		}
	} else if service.options.Credentials != nil {
		// A single-account store reports one credential per provider through
		// List; address it with a nil key.
		entries, err := service.options.Credentials.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if _, ok := configured[entry.ProviderID]; !ok {
				continue
			}
			accountsByProvider[entry.ProviderID] = []ai.CredentialAccountInfo{{
				ProviderID: entry.ProviderID,
				Type:       entry.Type,
				AccountKey: nil,
				Active:     true,
			}}
		}
	}
	probes := make([]*usageProviderProbe, 0, len(order))
	for _, providerID := range order {
		impl := configured[providerID]
		probe := &usageProviderProbe{
			provider: providerID,
			impl:     impl,
			accounts: accountsByProvider[providerID],
		}
		if service.options.BaseURLFor != nil {
			probe.baseURL = service.options.BaseURLFor(providerID)
		}
		probes = append(probes, probe)
	}
	return probes, nil
}

// unavailableLabel renders the label of an account that produced no report.
func (service *UsageService) unavailableLabel(providerID string, account *ai.CredentialAccountInfo) string {
	if account == nil {
		return providerID + " (environment)"
	}
	if account.Label != "" {
		return account.Label
	}
	if credential := service.readCredentialSync(providerID, account.AccountKey); credential != nil {
		if settings := ai.AccountCredentialSettings(*credential); settings != nil {
			for _, candidate := range []string{settings.Email, settings.AccountID, settings.ProjectID} {
				if candidate != "" {
					return candidate
				}
			}
		}
	}
	if account.AccountKey != nil && *account.AccountKey != "" {
		return *account.AccountKey
	}
	return "account"
}

// readCredentialSync reads an account credential for labeling, without refresh.
func (service *UsageService) readCredentialSync(providerID string, accountKey *string) *ai.Credential {
	credential, err := service.readCredentialFor(context.Background(), providerID, accountKey)
	if err != nil {
		return nil
	}
	return credential
}

// readCredentialFor reads one account or the store's active credential.
func (service *UsageService) readCredentialFor(ctx context.Context, providerID string, accountKey *string) (*ai.Credential, error) {
	if service.options.Accounts != nil {
		return service.options.Accounts.ReadAccount(ctx, providerID, accountKey)
	}
	if service.options.Credentials == nil {
		return nil, nil
	}
	return service.options.Credentials.Read(ctx, providerID)
}

// fetchAccount probes one stored account, refreshing only that account's OAuth
// token near expiry or once after a broker-owned/Codex JSON usage 401. Retirement
// is owned by auth resolution; permission failures alone never remove credentials.
func (service *UsageService) fetchAccount(ctx context.Context, probe *usageProviderProbe, account ai.CredentialAccountInfo, force, strictStoreErrors bool) (usageProbeResult, error) {
	credential, err := service.readCredentialFor(ctx, probe.provider, account.AccountKey)
	if err != nil {
		if ctx.Err() != nil {
			return usageProbeResult{}, context.Cause(ctx)
		}
		if strictStoreErrors {
			return usageProbeResult{}, err
		}
		return usageProbeResult{reason: err.Error()}, nil
	}
	if credential == nil {
		return usageProbeResult{reason: NoConfiguredCredential}, nil
	}
	target := usageProbeTarget{
		provider:   probe.provider,
		accountKey: account.AccountKey,
		impl:       probe.impl,
		baseURL:    probe.baseURL,
		credential: ai.UsageCredentialFromStored(credential),
	}
	key := usageCacheKey(target, "store:"+usageAccountKeyText(account.AccountKey)+":"+ai.UsageCacheIdentity(target.credential))
	// Quota freshness does not depend on token freshness. A cached report
	// must not wait for OAuth renewal that is only needed for a network probe.
	if !force {
		if cached, ok := service.cachedUsage(key, target.impl.CacheVersion); ok {
			return usageAccountResult(cached, account.AccountKey), nil
		}
	}
	if credential.Type == ai.CredentialOAuth && credential.HasExpires() &&
		service.now().Add(usageOAuthRefreshSkew).UnixMilli() >= credential.Expires {
		// A transient refresh failure keeps the stored token in play. The auth
		// resolver may retire a dead import; never probe its stale local copy.
		// Scope is the exact account, so a sibling cannot replace it.
		if service.options.GetAuth != nil {
			refreshed, readErr := service.refreshUsageAccount(ctx, probe.provider, account.AccountKey, false)
			if readErr != nil {
				if ctx.Err() != nil {
					return usageProbeResult{}, context.Cause(ctx)
				}
				if strictStoreErrors {
					return usageProbeResult{}, readErr
				}
				return usageProbeResult{reason: readErr.Error()}, nil
			}
			if refreshed == nil {
				return usageProbeResult{reason: NoConfiguredCredential}, nil
			}
			credential = refreshed
		}
	}
	target.credential = ai.UsageCredentialFromStored(credential)
	key = usageCacheKey(target, "store:"+usageAccountKeyText(account.AccountKey)+":"+ai.UsageCacheIdentity(target.credential))
	result, err := service.fetchCached(ctx, key, target, force)
	if err == nil && result.authRejected && (probe.provider == "codex-json" || credential.Refresh == ai.RemoteRefreshSentinel) && credential.Type == ai.CredentialOAuth && service.options.GetAuth != nil {
		// Revocation or a broker rotation can precede the observed expiry. Let
		// scoped auth resolve the owner's current grant; never refresh locally
		// with the broker marker. A usage 401 alone cannot retire an account.
		// Retry only a changed bearer, once; 403 and transient failures do not
		// spend a refresh token or overwrite account selection.
		refreshed, readErr := service.refreshUsageAccount(ctx, probe.provider, account.AccountKey, true)
		if readErr != nil {
			if ctx.Err() != nil {
				return usageProbeResult{}, context.Cause(ctx)
			}
			if strictStoreErrors {
				return usageProbeResult{}, readErr
			}
			return usageProbeResult{reason: readErr.Error()}, nil
		}
		if refreshed == nil {
			return usageProbeResult{reason: NoConfiguredCredential}, nil
		}
		if refreshed.Access != credential.Access {
			target.credential = ai.UsageCredentialFromStored(refreshed)
			key = usageCacheKey(target, "store:"+usageAccountKeyText(account.AccountKey)+":"+ai.UsageCacheIdentity(target.credential))
			result, err = service.fetchCached(ctx, key, target, true)
		}
	}
	return usageAccountResult(result, account.AccountKey), err
}

// refreshUsageAccount delegates lifecycle changes to scoped auth resolution and
// rereads authoritative storage even on refresh failure. Transient failures keep
// credentials available; a retired import returns nil, never its old bearer.
// The caller must supply GetAuth and handle storage errors and cancellation.
func (service *UsageService) refreshUsageAccount(ctx context.Context, provider string, key *string, force bool) (*ai.Credential, error) {
	overrides := accountOverrides(key)
	overrides.ForceOAuthRefresh = force
	_, _ = service.options.GetAuth(ctx, provider, overrides)
	return service.readCredentialFor(ctx, provider, key)
}

func usageAccountResult(result usageProbeResult, accountKey *string) usageProbeResult {
	if result.report != nil {
		report := usageWithAccountKey(*result.report, accountKey)
		report.AccountKeySet = true
		if accountKey != nil {
			report.AccountKey = new(*accountKey)
		}
		result.report = &report
	}
	return result
}

// fetchAmbient probes the environment/runtime key when no account is stored.
func (service *UsageService) fetchAmbient(ctx context.Context, probe *usageProviderProbe, force bool) (usageProbeResult, error) {
	if probe.impl.SelfAuthenticated {
		target := usageProbeTarget{provider: probe.provider, impl: probe.impl}
		return service.fetchCached(ctx, usageCacheKey(target, "self"), target, force)
	}
	if service.options.GetAuth == nil {
		return usageProbeResult{reason: NoConfiguredCredential}, nil
	}
	resolution, err := service.options.GetAuth(ctx, probe.provider, ai.AuthResolutionOverrides{})
	if err != nil || resolution == nil || resolution.Auth.APIKey == "" {
		if ctx.Err() != nil {
			return usageProbeResult{}, context.Cause(ctx)
		}
		return usageProbeResult{reason: NoConfiguredCredential}, nil
	}
	target := usageProbeTarget{
		provider:   probe.provider,
		impl:       probe.impl,
		baseURL:    probe.baseURL,
		credential: ai.UsageCredential{Type: ai.CredentialAPIKey, APIKey: resolution.Auth.APIKey},
	}
	key := usageCacheKey(target, "ambient:"+ai.UsageCacheIdentity(target.credential))
	return service.fetchCached(ctx, key, target, force)
}

// accountOverrides scopes auth resolution to one stored account, preserving an
// identity-less account as an explicit nil key.
func accountOverrides(accountKey *string) ai.AuthResolutionOverrides {
	return ai.WithAccountKey(ai.AuthResolutionOverrides{}, accountKey)
}

// usageAccountKeyText renders a nil key as the empty string.
func usageAccountKeyText(key *string) string {
	if key == nil {
		return ""
	}
	return *key
}

// usageCacheKey is provider, endpoint and account identity.
func usageCacheKey(target usageProbeTarget, identity string) string {
	return target.provider + "\x00" + target.baseURL + "\x00" + identity
}

// usageWithAccountKey preserves the display label for a stored named account.
func usageWithAccountKey(report ai.UsageReport, accountKey *string) ai.UsageReport {
	if accountKey == nil {
		return report
	}
	if current, ok := report.Metadata["accountKey"].(string); ok && current == *accountKey {
		return report
	}
	metadata := make(map[string]any, len(report.Metadata)+1)
	for key, value := range report.Metadata {
		metadata[key] = value
	}
	metadata["accountKey"] = *accountKey
	report.Metadata = metadata
	return report
}

// fetchCached serves a fresh cached report, or shares one upstream probe with
// every other caller refreshing the same account. force only ignores freshness;
// the cached last-good report and its retention survive so a failed refresh can
// still render the last known quota.
func (service *UsageService) fetchCached(ctx context.Context, key string, target usageProbeTarget, force bool) (usageProbeResult, error) {
	if err := context.Cause(ctx); err != nil {
		return usageProbeResult{}, err
	}
	cacheVersion := target.impl.CacheVersion
	if !force {
		if cached, ok := service.cachedUsage(key, cacheVersion); ok {
			return cached, nil
		}
	}
	shared := service.sharedProbe(key, target, cacheVersion, force)
	defer func() {
		// Only the last interested caller cancels upstream work: an aborted
		// dashboard must not poison a refresh another caller is awaiting.
		service.mu.Lock()
		defer service.mu.Unlock()
		if shared.waiters.Add(-1) == 0 && !shared.settled.Load() {
			shared.contextErr = context.Canceled
			shared.cancel()
		}
	}()
	select {
	case <-shared.done:
		service.mu.Lock()
		invalidated := service.cacheEpoch[key] != shared.cacheEpoch
		result := shared.result
		service.mu.Unlock()
		if invalidated {
			return usageProbeResult{}, nil
		}
		return result, nil
	case <-ctx.Done():
		return usageProbeResult{}, context.Cause(ctx)
	}
}

// cachedUsage reads only fresh entries from the matching provider cache shape.
func (service *UsageService) cachedUsage(key string, version int) (usageProbeResult, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	cached := service.cache[key]
	if cached == nil || cached.cacheVersion != version || !cached.expiresAt.After(service.now()) {
		return usageProbeResult{}, false
	}
	return usageProbeResult{report: cached.report, reason: cached.reason, unsupported: cached.unsupported}, true
}

// sharedProbe returns the in-flight probe for a key, starting one when needed.
func (service *UsageService) sharedProbe(key string, target usageProbeTarget, cacheVersion int, force bool) *usageSharedProbe {
	service.mu.Lock()
	defer service.mu.Unlock()
	if existing, ok := service.inFlight[key]; ok && existing.contextErr == nil {
		existing.waiters.Add(1)
		return existing
	}
	// Another request may finish between fetchCached's initial lookup and
	// admission here. Recheck under the same lock that starts a shared probe.
	if cached := service.cache[key]; !force && cached != nil && cached.cacheVersion == cacheVersion && cached.expiresAt.After(service.now()) {
		done := make(chan struct{})
		close(done)
		ready := &usageSharedProbe{done: done, cacheEpoch: service.cacheEpoch[key], result: usageProbeResult{report: cached.report, reason: cached.reason, unsupported: cached.unsupported}}
		ready.settled.Store(true)
		ready.waiters.Store(1)
		return ready
	}
	probeCtx, cancel := context.WithCancel(context.Background())
	entry := &usageSharedProbe{done: make(chan struct{}), cacheEpoch: service.cacheEpoch[key], cancel: cancel}
	entry.waiters.Store(1)
	service.inFlight[key] = entry
	go func() {
		result := service.probe(probeCtx, key, target, cacheVersion, entry.cacheEpoch)
		entry.result = result
		entry.settled.Store(true)
		service.mu.Lock()
		if service.inFlight[key] == entry {
			delete(service.inFlight, key)
		}
		service.mu.Unlock()
		cancel()
		close(entry.done)
	}()
	return entry
}

// maybeAutoReset redeems one available saved reset after an opted-in account
// reports an exhausted quota. It is intentionally synchronous with the usage
// probe so the exhausted report is never cached after a successful redemption.
func (service *UsageService) maybeAutoReset(ctx context.Context, target usageProbeTarget, report *ai.UsageReport) bool {
	if report == nil || (!target.credential.AutoReset && !service.providerAutoResetDefault(target.provider)) {
		return false
	}
	exhausted := false
	for _, limit := range report.Limits {
		if ai.IsUsageLimitExhausted(limit) {
			exhausted = true
			break
		}
	}
	if !exhausted {
		return false
	}
	entry := service.listAccountResetCredits(ctx, ai.CredentialAccountInfo{ProviderID: target.provider, AccountKey: target.accountKey})
	credit := selectedResetCredit(entry.Credits)
	if credit == nil {
		return false
	}
	outcome, err := service.RedeemResetCredit(ctx, UsageResetTarget{ProviderID: target.provider, AccountKey: target.accountKey, CreditID: credit.ID})
	return err == nil && outcome.Ok
}

// probe performs one upstream fetch, caching the report or last-good fallback.
func (service *UsageService) probe(ctx context.Context, key string, target usageProbeTarget, cacheVersion int, cacheEpoch uint64) usageProbeResult {
	params := ai.UsageFetchParams{
		Provider:   target.provider,
		Credential: target.credential,
		AccountKey: target.accountKey,
		BaseURL:    target.baseURL,
	}
	if !target.impl.SupportsCredential(params) {
		kind := "API key"
		if target.credential.Type == ai.CredentialOAuth {
			kind = "OAuth"
		}
		reason := "does not support " + kind + " credentials"
		service.store(key, &usageCacheEntry{
			expiresAt:    service.now().Add(usageFailureCoolDown),
			reason:       reason,
			unsupported:  true,
			cacheVersion: cacheVersion,
		}, cacheEpoch)
		return usageProbeResult{reason: reason, unsupported: true}
	}
	service.mu.Lock()
	var previous *usageLastGood
	if cached := service.cache[key]; cached != nil && cached.lastGood != nil {
		value := *cached.lastGood
		previous = &value
	}
	service.mu.Unlock()

	fctx := ai.UsageFetchContext{HTTPClient: service.options.HTTPClient, Logger: service.options.Logger}
	if previous != nil {
		copied := previous.report
		fctx.PreviousReport = &copied
	}
	// A hard request budget bounds a hung endpoint; the caller's context is the
	// shared probe's, which the last waiter cancels.
	requestCtx, cancel := context.WithTimeout(ctx, UsageRequestTimeout)
	defer cancel()
	report, err := target.impl.FetchUsage(requestCtx, params, fctx)
	if ctx.Err() != nil {
		return usageProbeResult{reason: context.Cause(ctx).Error()}
	}
	var reason string
	if err != nil {
		report = nil
		reason = err.Error()
		var httpErr *ai.UsageHTTPError
		if errors.As(err, &httpErr) && (httpErr.Status == 401 || httpErr.Status == 403) {
			// A rejected credential must not keep rendering stale quota as
			// healthy. Purging the cache says nothing about the credential's
			// lifecycle: only the auth resolver may retire the account.
			service.purgeIfCurrent(key, cacheEpoch)
			return usageProbeResult{reason: reason, authRejected: httpErr.Status == 401}
		}
	} else if report == nil {
		reason = "no usage reported"
	}
	now := service.now()
	if report != nil {
		ai.AttributeUsageReport(report, target.credential)
		if !service.options.DisableAutoReset && service.maybeAutoReset(requestCtx, target, report) {
			// Do not cache the exhausted pre-reset report. The next request must
			// observe the newly restored quota rather than spend the same credit again.
			return usageProbeResult{report: report}
		}
		ttl := UsageReportTTL + usageJitter(service.random(), UsageReportTTL)
		service.store(key, &usageCacheEntry{
			report:       report,
			expiresAt:    now.Add(ttl),
			lastGood:     &usageLastGood{report: *report, fetchedAt: now},
			cacheVersion: cacheVersion,
		}, cacheEpoch)
		return usageProbeResult{report: report}
	}
	var lastGood *ai.UsageReport
	if target.impl.RetainsLastGoodOnFailure() && previous != nil && now.Sub(previous.fetchedAt) < UsageLastGoodRetention {
		copied := previous.report
		lastGood = &copied
	}
	backoff := usageFailureCoolDown
	if target.impl.FailureBackoffMs > 0 {
		backoff = time.Duration(target.impl.FailureBackoffMs) * time.Millisecond
	}
	entry := &usageCacheEntry{
		report:       lastGood,
		expiresAt:    now.Add(backoff + usageJitter(service.random(), backoff)),
		reason:       reason,
		lastGood:     previous,
		cacheVersion: cacheVersion,
	}
	service.store(key, entry, cacheEpoch)
	return usageProbeResult{report: lastGood, reason: reason}
}

// usageJitter is the ±25% spread applied to a TTL or cool-down.
func usageJitter(random float64, base time.Duration) time.Duration {
	return time.Duration((random*0.5 - 0.25) * float64(base))
}

// store caches one probe entry.
func (service *UsageService) store(key string, entry *usageCacheEntry, cacheEpoch uint64) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.cacheEpoch[key] == cacheEpoch {
		service.cache[key] = entry
	}
}

// purgeIfCurrent drops a rejected credential's entry without deleting a newer probe's result.
func (service *UsageService) purgeIfCurrent(key string, cacheEpoch uint64) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.cacheEpoch[key] == cacheEpoch {
		delete(service.cache, key)
	}
}

func (service *UsageService) invalidateUsageCachePrefix(prefix string) {
	service.mu.Lock()
	keys := map[string]struct{}{}
	for key := range service.cache {
		if strings.HasPrefix(key, prefix) {
			keys[key] = struct{}{}
		}
	}
	var cancel []context.CancelFunc
	for key, shared := range service.inFlight {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		keys[key] = struct{}{}
		shared.contextErr = context.Canceled
		delete(service.inFlight, key)
		cancel = append(cancel, shared.cancel)
	}
	for key := range keys {
		service.cacheEpoch[key]++
		delete(service.cache, key)
	}
	service.mu.Unlock()
	for _, cancelProbe := range cancel {
		cancelProbe()
	}
}

// defaultUsageRandom is the cache jitter source, matching Math.random.
func defaultUsageRandom() float64 { return rand.Float64() }

// UsageSnapshotProviders lists the provider ids this service probes, sorted.
func (service *UsageService) UsageSnapshotProviders() []string {
	out := make([]string, 0, len(service.providers))
	for _, provider := range service.providers {
		if provider == nil || provider.FetchUsage == nil {
			continue
		}
		out = append(out, provider.ID)
	}
	sort.Strings(out)
	return out
}
