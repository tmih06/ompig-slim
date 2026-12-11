package ai

// Request-local account routing across the stored accounts of one provider: model-plan gates,
// OMP-compatible persisted blocks, a same-account OAuth refresh retry, and replay-safe fallback
// that never lets a partial response escape twice.
//
// Ports packages/coding-agent/src/core/account-pool.ts. The router is transport-agnostic: the
// caller supplies an attempt that opens one try for one account, so chat streams, image
// generation and classification share the same selection, blocking and fallback policy.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// AccountRotation is one account handoff, as sessions and the JSON/RPC event protocols report it.
type AccountRotation struct {
	ProviderID     string  `json:"providerId"`
	FromAccountKey *string `json:"fromAccountKey"`
	ToAccountKey   *string `json:"toAccountKey"`
	// Reason is "quota", "policy" or "auth".
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	SessionID string `json:"sessionId,omitempty"`
}

// AccountRouteRequest is what one request tells the router about itself.
type AccountRouteRequest struct {
	// SessionID keeps assignments sticky per model within the router's plan priority.
	// Assignments are durable when the store implements AccountSessionStore.
	SessionID string
	// APIKeySet reports that the request carries an explicit key. An explicit key is the caller's
	// account decision: routing is bypassed so it is never rotated past.
	APIKeySet bool
}

// AccountSelection is the stored account one attempt resolves. AccountKeySet is always true for
// a routed attempt: an explicit nil key addresses the identity-less account, which is not the
// provider's selected one.
type AccountSelection struct {
	AccountKey    *string `json:"accountKey"`
	AccountKeySet bool    `json:"accountKeySet"`
}

// AccountObserve receives the provider response of the current attempt, so a rejection can be
// classified by status and Retry-After. A nil observer records nothing.
type AccountObserve func(ProviderResponse)

// AccountAttemptStream opens one chat attempt for one account.
type AccountAttemptStream func(ctx context.Context, selection AccountSelection, observe AccountObserve, forceOAuthRefresh bool) (*AssistantMessageEventStream, error)

// AccountAttemptImages opens one image-generation attempt for one account.
type AccountAttemptImages func(ctx context.Context, selection AccountSelection, observe AccountObserve, forceOAuthRefresh bool) (AssistantImages, error)

// AccountAttemptClassify opens one classification attempt for one account.
type AccountAttemptClassify func(ctx context.Context, selection AccountSelection, observe AccountObserve, forceOAuthRefresh bool) (ClassifierResult, error)

// AccountModelAvailability reports whether an authoritative model roster decides this account's membership.
type AccountModelAvailability func(AnyModel, *Credential) (known, available bool)

// AccountUsability reports whether this process can use one stored credential.
// A nil error means usable. The error is user-facing and must not contain
// credential material. Unlike model roster availability, an unusable account is
// excluded without implying anything about the model itself.
type AccountUsability func(AnyModel, *Credential) error

// accountKeyValue is a comparable projection of a nullable account key.
type accountKeyValue struct {
	key string
	set bool
}

func accountKeyOf(accountKey *string) accountKeyValue {
	if accountKey == nil {
		return accountKeyValue{}
	}
	return accountKeyValue{key: *accountKey, set: true}
}

// accountBackoff retains failed writes locally; mirrored deadlines yield to store resets.
type accountBackoff struct {
	until     int64
	resetAt   int64
	persisted bool
}

// AccountRouter routes independent requests without changing the provider's persistent selected
// account. A store without the account methods yields a router that never routes.
type AccountRouter struct {
	credentials AccountCredentialStore
	now         func() time.Time

	mu              sync.Mutex
	activeRoutes    map[accountRouteIdentity]map[uint64]*string
	confirmedRoutes map[accountRouteIdentity]*string
	routeSequence   uint64
	// affinity is provider → session → model → the account key that session's last success used.
	affinity map[string]map[string]map[string]*string
	// localBlocks holds this run's blocks by provider → account → scope, so an account stays
	// retired even when the store cannot persist the block.
	localBlocks map[string]map[accountKeyValue]map[string]accountBackoff
	// listeners observe handoffs.
	listeners []*accountRotationListener
	// sessionUsageSource runs before durable reservations, never inside their transaction.
	usageSource AccountSessionUsageSource
	// sessionUsageInvalidator drops cached route usage after a confirmed reset.
	sessionUsageInvalidator func(providerID string, accountKey *string)
	modelAvailability       AccountModelAvailability
	accountUsability        AccountUsability
}

// NewAccountRouter builds a router over store. A nil or single-account store never routes.
func NewAccountRouter(store CredentialStore) *AccountRouter {
	router := &AccountRouter{now: time.Now, affinity: map[string]map[string]map[string]*string{}, localBlocks: map[string]map[accountKeyValue]map[string]accountBackoff{}}
	if store != nil {
		if accounts, ok := store.(AccountCredentialStore); ok {
			router.credentials = accounts
		}
	}
	return router
}

// Pooled reports whether the store holds several accounts per provider.
func (r *AccountRouter) Pooled() bool { return r != nil && r.credentials != nil }

// SetModelAvailability installs an in-memory provider roster check for pooled routing.
func (r *AccountRouter) SetModelAvailability(check AccountModelAvailability) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.modelAvailability = check
	r.mu.Unlock()
}

// SetAccountUsability installs a process-local credential usability check.
// Machine-local credential artifacts use this hook: their absence must not be
// treated as a provider failure or synchronized to sibling machines.
func (r *AccountRouter) SetAccountUsability(check AccountUsability) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.accountUsability = check
	r.mu.Unlock()
}

// SetClock replaces the router's clock (tests).
func (r *AccountRouter) SetClock(now func() time.Time) {
	if now != nil {
		r.now = now
	}
}

// OnRotation subscribes to account handoffs and returns the detach function.
func (r *AccountRouter) OnRotation(listener func(AccountRotation)) func() {
	if r == nil || listener == nil {
		return func() {}
	}
	detach := &accountRotationListener{listener: listener}
	r.mu.Lock()
	r.listeners = append(r.listeners, detach)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.listeners = slices.DeleteFunc(r.listeners, func(existing *accountRotationListener) bool { return existing == detach })
		r.mu.Unlock()
	}
}

// ClearProvider drops this runtime's successful-request affinity for a provider, so the next
// request uses the selected account within the router's plan priority.
func (r *AccountRouter) ClearProvider(providerID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.affinity, providerID)
	for identity := range r.confirmedRoutes {
		if identity.provider == providerID {
			delete(r.confirmedRoutes, identity)
		}
	}
}

// PeekAccountKey reports the account this provider's recent requests were pinned to, for
// read-only display. present is false when the session has no pin for the provider, session and
// model; a present nil key is the identity-less account.
func (r *AccountRouter) PeekAccountKey(providerID, sessionID, modelID string) (*string, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.affinity[providerID]
	if sessions == nil {
		return nil, false
	}
	if sessionID == "" {
		for _, models := range sessions {
			for _, accountKey := range models {
				return accountKey, true
			}
		}
		return nil, false
	}
	models := sessions[sessionID]
	if models == nil {
		return nil, false
	}
	if modelID != "" {
		accountKey, ok := models[modelID]
		return accountKey, ok
	}
	for _, accountKey := range models {
		return accountKey, true
	}
	return nil, false
}

func (r *AccountRouter) pin(providerID, modelID string, accountKey *string, request AccountRouteRequest) {
	if request.SessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := r.affinity[providerID]
	if sessions == nil {
		sessions = map[string]map[string]*string{}
		r.affinity[providerID] = sessions
	}
	models := sessions[request.SessionID]
	if models == nil {
		models = map[string]*string{}
		sessions[request.SessionID] = models
	}
	models[modelID] = accountKey
	r.confirmRouteLocked(accountRouteIdentity{providerID, request.SessionID, modelID}, accountKey)
}

func (r *AccountRouter) reportRotation(providerID, modelID string, failed accountFailure, next *CredentialAccountInfo, request AccountRouteRequest) {
	reason := accountFailureReason(failed.scope)
	label := "another stored account"
	if next.Label != "" {
		label = next.Label
	} else if next.AccountKey != nil {
		label = *next.AccountKey
	}
	r.mu.Lock()
	listeners := slices.Clone(r.listeners)
	r.mu.Unlock()
	for _, subscription := range listeners {
		subscription.listener(AccountRotation{
			ProviderID:     providerID,
			FromAccountKey: failed.account.AccountKey,
			ToAccountKey:   next.AccountKey,
			Reason:         reason,
			Message:        fmt.Sprintf("Switched %s account to %s after a %s rejection.", providerID, label, reason),
			SessionID:      request.SessionID,
		})
	}
}

// accountFailureReason maps a block scope to the reported rotation reason.
func accountFailureReason(scope string) string {
	switch {
	case scope == "auth":
		return "auth"
	case scope == "account-policy" || strings.HasPrefix(scope, "model-policy:"):
		return "policy"
	}
	return "quota"
}

// accountRotationListener is one rotation subscription, kept as a pointer so a detach compares
// identity rather than function values.
type accountRotationListener struct {
	listener func(AccountRotation)
}

// accountFailure is an account this request gave up on, and why.
type accountFailure struct {
	account *CredentialAccountInfo
	scope   string
}

// Candidates returns the accounts one request may use, best first: eligible Codex free-tier
// accounts, then other eligible accounts. Within each group, the session's assignment
// precedes the provider's selected account, then row order. Durable stores preview
// the next assignment without reserving it. Accounts whose Codex plan
// cannot serve the model are dropped up front; accounts whose plan cannot be read follow every
// known-eligible account. It returns nil when the router does not route this request.
func (r *AccountRouter) Candidates(ctx context.Context, model AnyModel, request AccountRouteRequest) ([]*CredentialAccountInfo, error) {
	candidates, err := r.candidates(ctx, model, request, false)
	if candidates == nil {
		return nil, err
	}
	return candidates.accounts, err
}

type accountRouteCandidates struct {
	accounts []*CredentialAccountInfo
	usage    []AccountSessionUsage
}

func (r *AccountRouter) candidates(ctx context.Context, model AnyModel, request AccountRouteRequest, reserve bool) (*accountRouteCandidates, error) {
	if !r.Pooled() || request.APIKeySet || model == nil {
		return nil, nil
	}
	if _, routed := AccountRequestFromContext(ctx); routed {
		// This request already carries its account decision.
		return nil, nil
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	all, err := r.credentials.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	providerID, modelID := model.ProviderID(), model.ModelID()
	accounts := make([]*CredentialAccountInfo, 0, len(all))
	for i := range all {
		if all[i].ProviderID == providerID {
			account := all[i]
			accounts = append(accounts, &account)
		}
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	usage := r.accountSessionUsage(ctx, providerID, modelID, accounts)
	if usage.err != nil {
		return nil, usage.err
	}
	pinned, pinnedSet := r.PeekAccountKey(providerID, request.SessionID, modelID)
	route := AccountSessionRoute{SessionID: request.SessionID, ModelID: modelID, Usage: usage.facts}
	if store, ok := r.sessionStore(request); ok {
		selection, err := store.ResolveSessionAccount(ctx, providerID, route, reserve)
		if err != nil {
			return nil, err
		}
		pinnedSet = selection != nil
		if pinnedSet {
			pinned = selection.AccountKey
		}
	}
	usageByKey := make(map[accountKeyValue]*AccountSessionUsage, len(usage.facts))
	for i := range usage.facts {
		fact := usage.facts[i]
		usageByKey[accountKeyOf(fact.AccountKey)] = &fact
	}
	slices.SortStableFunc(accounts, func(left, right *CredentialAccountInfo) int {
		leftRank := accountRank(left, pinned, pinnedSet)
		rightRank := accountRank(right, pinned, pinnedSet)
		if leftRank == 2 || rightRank == 2 {
			return rightRank - leftRank
		}
		leftRemaining := shortestWindowRemaining(usageByKey[accountKeyOf(left.AccountKey)])
		rightRemaining := shortestWindowRemaining(usageByKey[accountKeyOf(right.AccountKey)])
		if leftRemaining != rightRemaining {
			return cmp.Compare(rightRemaining, leftRemaining)
		}
		return rightRank - leftRank
	})
	r.mu.Lock()
	modelAvailability := r.modelAvailability
	accountUsability := r.accountUsability
	r.mu.Unlock()
	var freeTier, eligible, unknown []*CredentialAccountInfo
	var exhaustedEligible bool
	var earliestUsageReset *int64
	var usabilityErr error
	unusable := false
	rosterExcluded := false
	for _, account := range accounts {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		sessionUsage := usesAccountSessionUsageRouting(providerID)
		needsCredential := (sessionUsage && account.Type == CredentialOAuth) || modelAvailability != nil || accountUsability != nil
		if !needsCredential {
			eligible = append(eligible, account)
			continue
		}
		credential, err := r.credentials.ReadAccount(ctx, providerID, account.AccountKey)
		if err != nil {
			return nil, err
		}
		if credential == nil {
			continue
		}
		if modelAvailability != nil {
			known, available := modelAvailability(model, credential)
			if known && !available {
				rosterExcluded = true
				continue
			}
		}
		if accountUsability != nil {
			if err := accountUsability(model, credential); err != nil {
				unusable = true
				if usabilityErr == nil {
					usabilityErr = err
				}
				continue
			}
		}
		if !sessionUsage || account.Type != CredentialOAuth {
			eligible = append(eligible, account)
			continue
		}
		accountUsage := usageByKey[accountKeyOf(account.AccountKey)]
		plan := accountPlanPriorityWithUsage(providerID, modelID, *credential, accountUsage)
		if plan == accountPlanIneligible {
			continue
		}
		if accountSessionUsageExhausted(accountUsage) {
			exhaustedEligible = true
			if reset := accountUsageReadyAt(accountUsage); reset != nil {
				blocked, err := r.BlockedUntil(ctx, model, account)
				if err != nil {
					return nil, err
				}
				if blocked == nil || *blocked <= *reset {
					earliestUsageReset = earliestDeadline(earliestUsageReset, *reset)
				}
			}
			continue
		}
		switch plan {
		case accountPlanFree:
			freeTier = append(freeTier, account)
		case accountPlanEligible:
			eligible = append(eligible, account)
		case accountPlanUnknown:
			unknown = append(unknown, account)
		}
	}
	eligible = append(freeTier, eligible...)
	eligible = append(eligible, unknown...)
	if len(eligible) == 0 {
		if exhaustedEligible {
			return nil, accountUnavailableError(providerID, modelID, earliestUsageReset, r.now())
		}
		if unusable && usabilityErr != nil {
			return nil, usabilityErr
		}
		if rosterExcluded {
			return nil, fmt.Errorf("No stored account's model roster contains %s/%s.", providerID, modelID)
		}
		return nil, fmt.Errorf("No stored account meets the plan requirement for %s/%s. Sign in with an eligible account.", providerID, modelID)
	}
	return &accountRouteCandidates{accounts: eligible, usage: usage.facts}, nil
}

type accountSessionUsageResult struct {
	facts []AccountSessionUsage
	err   error
}

func (r *AccountRouter) accountSessionUsage(ctx context.Context, providerID, modelID string, accounts []*CredentialAccountInfo) accountSessionUsageResult {
	if !usesAccountSessionUsageRouting(providerID) {
		return accountSessionUsageResult{}
	}
	managedOAuth := false
	for _, account := range accounts {
		if account.Type == CredentialOAuth {
			managedOAuth = true
			break
		}
	}
	if !managedOAuth {
		return accountSessionUsageResult{}
	}
	source := r.sessionUsageSource()
	if source == nil {
		return accountSessionUsageResult{}
	}
	facts, err := source(ctx, providerID, modelID)
	if err != nil {
		return accountSessionUsageResult{err: err}
	}
	now := r.now()
	byKey := make(map[accountKeyValue]AccountSessionUsage, len(facts))
	for _, fact := range facts {
		normalized, ok := normalizeAccountSessionUsage(fact, now)
		if !ok {
			continue
		}
		key := accountKeyOf(normalized.AccountKey)
		current, exists := byKey[key]
		if !exists || normalized.FetchedAt > current.FetchedAt {
			byKey[key] = normalized
		}
	}
	filtered := make([]AccountSessionUsage, 0, len(byKey))
	for _, account := range accounts {
		if account.Type != CredentialOAuth {
			continue
		}
		if fact, ok := byKey[accountKeyOf(account.AccountKey)]; ok {
			filtered = append(filtered, fact)
		}
	}
	return accountSessionUsageResult{facts: filtered}
}

// accountRank scores a candidate: the session's pinned account, else the provider's selected
// account, else row order.
func accountRank(account *CredentialAccountInfo, pinned *string, pinnedSet bool) int {
	switch {
	case pinnedSet && accountKeyOf(account.AccountKey) == accountKeyOf(pinned):
		return 2
	case account.Active:
		return 1
	}
	return 0
}

// ResolveAccount reports the account a request would use, for model-scoped credential exports.
// present is false for a request the router does not route.
func (r *AccountRouter) ResolveAccount(ctx context.Context, model AnyModel, request AccountRouteRequest) (accountKey *string, present bool, err error) {
	accounts, err := r.Candidates(ctx, model, request)
	if err != nil || accounts == nil {
		return nil, false, err
	}
	var earliest *int64
	for _, account := range accounts {
		if err := context.Cause(ctx); err != nil {
			return nil, false, err
		}
		until, err := r.BlockedUntil(ctx, model, account)
		if err != nil {
			return nil, false, err
		}
		if until == nil || *until <= r.nowMillis() {
			return account.AccountKey, true, nil
		}
		reset, err := r.quotaResetAt(ctx, model, account)
		if err != nil {
			return nil, false, err
		}
		if reset != nil && *reset > r.nowMillis() {
			earliest = earliestDeadline(earliest, *reset)
		}
	}
	return nil, false, accountUnavailableError(model.ProviderID(), model.ModelID(), earliest, r.now())
}

func (r *AccountRouter) nowMillis() int64 { return r.now().UnixMilli() }

func (r *AccountRouter) nearestQuotaReset(ctx context.Context, model AnyModel, accounts []*CredentialAccountInfo) (*int64, error) {
	var earliest *int64
	for _, account := range accounts {
		reset, err := r.quotaResetAt(ctx, model, account)
		if err != nil {
			return nil, err
		}
		if reset != nil {
			earliest = earliestDeadline(earliest, *reset)
		}
	}
	return earliest, nil
}

func (r *AccountRouter) quotaResetAt(ctx context.Context, model AnyModel, account *CredentialAccountInfo) (*int64, error) {
	until, err := r.BlockedUntil(ctx, model, account)
	if err != nil || until == nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes := append([]string{""}, AccountRequestBlockScopes(model.ProviderID(), model.ModelID())...)
	blocks := r.localBlocks[model.ProviderID()][accountKeyOf(account.AccountKey)]
	reset := int64(0)
	for _, scope := range scopes {
		block := blocks[scope]
		if block.until == *until && block.resetAt > reset {
			reset = block.resetAt
		}
	}
	if reset <= r.nowMillis() || reset < *until {
		return nil, nil
	}
	return &reset, nil
}

// BlockedUntil reports the latest live block deadline of one account for this request's scopes,
// read from the store each time so blocks another process wrote hold too.
func (r *AccountRouter) BlockedUntil(ctx context.Context, model AnyModel, account *CredentialAccountInfo) (*int64, error) {
	scopes := AccountRequestBlockScopes(model.ProviderID(), model.ModelID())
	// Snapshot before I/O so a concurrent failure recorded after the read
	// started cannot be mistaken for a block removed by a reset.
	r.mu.Lock()
	mirrored := make(map[string]accountBackoff)
	for _, scope := range append([]string{""}, scopes...) {
		if block := r.localBlocks[model.ProviderID()][accountKeyOf(account.AccountKey)][scope]; block.persisted {
			mirrored[scope] = block
		}
	}
	r.mu.Unlock()
	stored, err := r.credentials.GetAccountBlockedUntil(ctx, model.ProviderID(), account.AccountKey, append([]string{""}, scopes...))
	if err != nil {
		return nil, err
	}
	now := r.nowMillis()
	until := int64(0)
	if stored != nil && *stored > now {
		until = *stored
	}
	// A successful store read supersedes mirrored local deadlines after a sibling
	// clears or replaces them. The aggregate is enough: a local deadline hidden
	// by a longer stored scope cannot affect eligibility until a later read.
	r.mu.Lock()
	blocks := r.localBlocks[model.ProviderID()][accountKeyOf(account.AccountKey)]
	for scope, block := range mirrored {
		if blocks[scope] == block && block.until > until {
			delete(blocks, scope)
		}
	}
	r.mu.Unlock()
	if local := r.localBlockedUntil(model.ProviderID(), account.AccountKey, scopes, now); local > until {
		until = local
	}
	if until == 0 {
		return nil, nil
	}
	return &until, nil
}

func (r *AccountRouter) localBlockedUntil(providerID string, accountKey *string, scopes []string, now int64) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	accounts := r.localBlocks[providerID]
	if accounts == nil {
		return 0
	}
	key := accountKeyOf(accountKey)
	blocks := accounts[key]
	if blocks == nil {
		return 0
	}
	until := int64(0)
	for _, scope := range append([]string{""}, scopes...) {
		deadline := blocks[scope].until
		if deadline <= now {
			delete(blocks, scope)
			continue
		}
		if deadline > until {
			until = deadline
		}
	}
	if len(blocks) == 0 {
		delete(accounts, key)
	}
	return until
}

func (r *AccountRouter) rememberBlock(providerID string, accountKey *string, scope string, until, resetAt int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	accounts := r.localBlocks[providerID]
	if accounts == nil {
		accounts = map[accountKeyValue]map[string]accountBackoff{}
		r.localBlocks[providerID] = accounts
	}
	key := accountKeyOf(accountKey)
	blocks := accounts[key]
	if blocks == nil {
		blocks = map[string]accountBackoff{}
		accounts[key] = blocks
	}
	if until > blocks[scope].until {
		blocks[scope] = accountBackoff{until: until, resetAt: resetAt}
	}
}

// Fail classifies a rejected attempt, records the block it earns, and returns the block. A nil
// block means a sibling account cannot repair the failure.
func (r *AccountRouter) Fail(ctx context.Context, model AnyModel, account *CredentialAccountInfo, message string, response *ProviderResponse) *AccountFailureScope {
	if account == nil {
		// An unpooled request has no account to retire; its failure is reported, never blocked.
		return nil
	}
	status := 0
	var retryAfter *int64
	if response != nil {
		status = response.Status
		retryAfter = retryAfterDelay(response.Headers, r.now())
	}
	failure := classifyProviderFailureAt(errors.New(message), r.now())
	failure.Status = status
	return r.fail(ctx, model, account, message, failure, retryAfter)
}

func (r *AccountRouter) failMessage(ctx context.Context, model AnyModel, account *CredentialAccountInfo, message *AssistantMessage, response *ProviderResponse) *AccountFailureScope {
	if message == nil {
		return r.Fail(ctx, model, account, "", response)
	}
	failure := ProviderFailureForMessage(*message)
	status := failure.Status
	var delay *int64
	if failure.RetryAt > r.nowMillis() {
		delay = new(failure.RetryAt - r.nowMillis())
	}
	if response != nil {
		status = response.Status
		if observed := retryAfterDelay(response.Headers, r.now()); observed != nil && (delay == nil || *observed > *delay) {
			delay = observed
		}
	}
	failure.Status = status
	return r.fail(ctx, model, account, message.ErrorMessage, failure, delay)
}

// FailError is Fail for a rejection carried by a Go error: classification reads status and
// retry timing off the error chain, so the response observer enriches classification rather
// than being its only source.
func (r *AccountRouter) FailError(ctx context.Context, model AnyModel, account *CredentialAccountInfo, err error, response *ProviderResponse) *AccountFailureScope {
	if account == nil {
		return nil
	}
	failure, retryAfter := r.accountFailureResponse(err, response)
	return r.fail(ctx, model, account, accountErrorText(err), failure, retryAfter)
}

// accountFailureResponse merges the observed provider response with metadata the error chain
// carries. The observed status wins when both report one; stated retry delays accumulate.
func (r *AccountRouter) accountFailureResponse(err error, response *ProviderResponse) (failure ProviderFailure, retryAfterMs *int64) {
	now := r.now()
	failure = classifyProviderFailureAt(err, now)
	if failure.RetryAt > now.UnixMilli() {
		retryAfterMs = new(failure.RetryAt - now.UnixMilli())
	}
	if response != nil {
		failure.Status = response.Status
		if observed := retryAfterDelay(response.Headers, now); observed != nil && (retryAfterMs == nil || *observed > *retryAfterMs) {
			retryAfterMs = observed
		}
	}
	return failure, retryAfterMs
}

func (r *AccountRouter) fail(ctx context.Context, model AnyModel, account *CredentialAccountInfo, message string, failure ProviderFailure, retryAfter *int64) *AccountFailureScope {
	block := accountFailureBlockAt(model.ProviderID(), model.ModelID(), message, failure.Status, retryAfter, r.nowMillis(), failure.Kind)
	if block == nil || (failure.Kind == "rate_limit" || failure.Kind == "transient") && block.Scope == AccountQuotaScope(model.ProviderID(), model.ModelID()) {
		return nil
	}
	r.rememberBlock(model.ProviderID(), account.AccountKey, block.Scope, block.Until, block.RetryAt)
	r.invalidateConfirmedRoutes(model.ProviderID(), account.AccountKey, block.Scope)
	if context.Cause(ctx) == nil && r.credentials != nil {
		// A store failure leaves the in-memory block in place, so this run still retires the
		// account.
		if err := r.credentials.BlockAccount(ctx, model.ProviderID(), account.AccountKey, block.Scope, block.Until); err == nil {
			// Some stores accept writes without persisting them. Only trust a
			// reset after reading back coverage of this deadline successfully.
			stored, err := r.credentials.GetAccountBlockedUntil(ctx, model.ProviderID(), account.AccountKey, []string{block.Scope})
			if err == nil && stored != nil && *stored >= block.Until {
				r.mu.Lock()
				blocks := r.localBlocks[model.ProviderID()][accountKeyOf(account.AccountKey)]
				if current := blocks[block.Scope]; current.until == block.Until {
					current.persisted = true
					blocks[block.Scope] = current
				}
				r.mu.Unlock()
			}
		}
	}
	return block
}

// ClearResetBlocks drops exactly the local scopes healed by a confirmed saved
// reset. It does not establish access or change affinity: the next real request
// must still succeed before the account is confirmed. Call after the matching
// persisted blocks have been cleared. Empty scopes is a no-op.
func (r *AccountRouter) ClearResetBlocks(providerID string, accountKey *string, scopes []string) {
	if r == nil || len(scopes) == 0 {
		return
	}
	r.mu.Lock()
	blocks := r.localBlocks[providerID][accountKeyOf(accountKey)]
	for _, scope := range scopes {
		delete(blocks, scope)
	}
	invalidateUsage := r.sessionUsageInvalidator
	r.mu.Unlock()
	if invalidateUsage != nil {
		invalidateUsage(providerID, accountKey)
	}
}

// retryAfterDelay reads positive retry headers relative to the router's clock.
func retryAfterDelay(headers map[string]string, now time.Time) *int64 {
	if len(headers) == 0 {
		return nil
	}
	record := http.Header{}
	for name, value := range headers {
		record.Set(name, value)
	}
	delay := retryAfterFromHeadersAt(record, now.UnixMilli()).Milliseconds()
	if delay <= 0 {
		return nil
	}
	return &delay
}

func accountUnavailableError(providerID, modelID string, earliest *int64, now time.Time) error {
	failure := ProviderFailure{Kind: "quota"}
	if earliest != nil {
		failure.RetryAt = *earliest
	}
	return &providerFailureError{cause: errors.New(accountUnavailableMessage(providerID, modelID, earliest, now)), failure: failure}
}

func accountUnavailableMessage(providerID, modelID string, earliest *int64, now time.Time) string {
	reset := ""
	if earliest != nil {
		if delay := *earliest - now.UnixMilli(); delay > 0 {
			reset = fmt.Sprintf(" Try again in %s when the quota resets.", accountRetryWait(delay))
		}
	}
	return fmt.Sprintf("All eligible accounts for %s/%s are temporarily unavailable.%s", providerID, modelID, reset)
}

func accountRetryWait(delayMs int64) string {
	if delayMs < 60_000 {
		return fmt.Sprintf("%ds", max(int64(1), (delayMs+999)/1000))
	}
	return fmt.Sprintf("%d min", (delayMs+59_999)/60_000)
}

func earliestDeadline(current *int64, candidate int64) *int64 {
	if current == nil || candidate < *current {
		return &candidate
	}
	return current
}

// accountErrorText is the message a failed attempt reports, with its cause chain appended, so a
// wrapped provider error still classifies.
func accountErrorText(err error) string {
	if err == nil {
		return ""
	}
	reason := err.Error()
	for cause, depth := errors.Unwrap(err), 0; cause != nil && depth < 6; cause, depth = errors.Unwrap(cause), depth+1 {
		reason += ": " + cause.Error()
	}
	return reason
}

// shouldRetryWithRefresh reports whether one rejected OAuth request deserves a forced token
// refresh on the same account before the router moves on: a provider can reject a token the
// store still considers valid, and only the same account can fix that.
func shouldRetryWithRefresh(account *CredentialAccountInfo, forceOAuthRefresh bool, response *ProviderResponse) bool {
	return !forceOAuthRefresh && account != nil && account.Type == CredentialOAuth && response != nil && response.Status == 401
}

// Router returns the account router this collection routes its requests through.
func (m *Models) Router() *AccountRouter { return m.accounts }

// ObserveOnResponse composes a routing observer under an existing response hook: the observer
// records the response first, then the caller's hook runs.
func ObserveOnResponse(existing func(context.Context, ProviderResponse, *Model) error, observe AccountObserve) func(context.Context, ProviderResponse, *Model) error {
	if observe == nil {
		return existing
	}
	return func(ctx context.Context, response ProviderResponse, responseModel *Model) error {
		observe(response)
		if existing != nil {
			return existing(ctx, response, responseModel)
		}
		return nil
	}
}

// SetStore replaces the credential store the router routes over and drops the affinity and
// blocks that belonged to the previous one. A collection that already captured this router keeps
// working: the pointer stays valid, its state follows the new store.
func (r *AccountRouter) SetStore(store CredentialStore) {
	if r == nil {
		return
	}
	var accounts AccountCredentialStore
	if store != nil {
		accounts, _ = store.(AccountCredentialStore)
	}
	r.mu.Lock()
	r.credentials = accounts
	r.affinity = map[string]map[string]map[string]*string{}
	r.activeRoutes = nil
	r.confirmedRoutes = nil
	r.localBlocks = map[string]map[accountKeyValue]map[string]accountBackoff{}
	r.mu.Unlock()
}
