package ai

// Ports packages/ai/src/utils/account-policy.ts: the model entitlements and failure
// scopes used when routing one request across the stored accounts of a provider.

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/internal/jsstring"
	"github.com/MichaelKinsy/PiG/internal/lazyregexp"
)

// jsSpaceBody is jsSpaceClass without its brackets, for patterns that add their own
// characters to the class (JavaScript's \s, which Go's \s does not spell).
var jsSpaceBody = jsSpaceClass[1 : len(jsSpaceClass)-1]

// Codex plan tiers, matched against the normalized chatgpt_plan_type claim exactly as
// account-policy.ts does: the tier must sit between the separators, so "pro" does not match
// "professional" and "go" does not match "gpt".
var (
	codexProPlan  = lazyregexp.New(`(?:^|_)pro(?:_|$)`)
	codexPaidPlan = lazyregexp.New(`(?:^|_)(?:plus|business|team|enterprise|edu|education|teacher|teachers|health|gov|government)(?:_|$)`)
	codexFreePlan = lazyregexp.New(`(?:^|_)free(?:_|$)`)
	codexGoPlan   = lazyregexp.New(`(?:^|_)go(?:_|$)`)
)

// codexPlanSeparators folds the space and hyphen runs of a plan tier into one underscore, as
// account-policy.ts's `replace(/[\s-]+/g, "_")` does.
var codexPlanSeparators = lazyregexp.New(`[` + jsSpaceBody + `-]+`)

// codexPaidModels are the catalog models a ChatGPT paid plan is required for. Node-compatible
// projection of pi-catalog rules/runtime/behavior.kdl (account-policy.ts CODEX_PAID_MODELS).
var codexPaidModels = map[string]bool{
	"gpt-5.6":          true,
	"gpt-5.6-sol":      true,
	"gpt-5.6-sol-pro":  true,
	"gpt-5.6-luna":     true,
	"gpt-5.6-luna-pro": true,
	"gpt-6.1-sol":      true,
}

// AccountPolicyModelID is the canonical bare model identity used by OMP's model-policy
// blocks: the last path segment, JavaScript-trimmed and lowercased.
func AccountPolicyModelID(modelID string) string {
	index := strings.LastIndex(modelID, "/")
	return jsstring.ToLower(jsstring.Trim(modelID[index+1:]))
}

// AccountMeetsModelPlan reports whether a known Codex plan satisfies the catalog requirement
// for modelID. A nil result means the effective plan cannot be read or has an unknown
// tier: the account stays probeable, ranked after every known-eligible account.
//
// Codex OAuth credentials (browser logins and JSON imports) carry a plan;
// every other provider and every API key is eligible.
func AccountMeetsModelPlan(provider, modelID string, credential Credential) *bool {
	return accountMeetsModelPlan(provider, modelID, credential, "")
}

func accountMeetsModelPlan(provider, modelID string, credential Credential, usagePlan string) *bool {
	if !isCodexAccountProvider(provider) || credential.Type != CredentialOAuth {
		return new(true)
	}
	id := AccountPolicyModelID(modelID)
	requirement := "none"
	switch {
	case strings.Contains(id, "-spark"):
		requirement = "pro"
	case codexPaidModels[id] || strings.HasPrefix(id, "gpt-6.1-terra"):
		requirement = "paid"
	}
	if requirement == "none" {
		return new(true)
	}
	plan, ok := codexAccountPlan(credential)
	if normalized, recognized := NormalizeCodexAccountPlan(usagePlan); recognized {
		plan, ok = normalized, true
	}
	if !ok {
		return nil
	}
	switch codexAccountPlanTierOf(plan) {
	case codexAccountPlanPro:
		return new(true)
	case codexAccountPlanPaid, codexAccountPlanPaidLite:
		return new(requirement == "paid")
	case codexAccountPlanFree, codexAccountPlanGo:
		return new(false)
	default:
		return nil
	}
}

// NormalizeCodexAccountPlan returns the canonical spelling of a recognized
// Codex plan for routing facts. Unknown plans remain eligible only where the
// model has no catalog plan requirement.
func NormalizeCodexAccountPlan(plan string) (string, bool) {
	normalized := normalizeCodexAccountPlan(plan)
	return normalized, codexAccountPlanTierOf(normalized) != codexAccountPlanUnknown
}

type codexAccountPlanTier uint8

const (
	codexAccountPlanUnknown codexAccountPlanTier = iota
	codexAccountPlanFree
	codexAccountPlanPaid
	codexAccountPlanPro
	codexAccountPlanPaidLite
	codexAccountPlanGo
)

func codexAccountPlanTierOf(plan string) codexAccountPlanTier {
	switch {
	case plan == "prolite" || plan == "pro_lite":
		return codexAccountPlanPaidLite
	case codexProPlan.MatchString(plan):
		return codexAccountPlanPro
	case codexPaidPlan.MatchString(plan):
		return codexAccountPlanPaid
	case codexFreePlan.MatchString(plan):
		return codexAccountPlanFree
	case codexGoPlan.MatchString(plan):
		return codexAccountPlanGo
	default:
		return codexAccountPlanUnknown
	}
}

// codexAccountPlan prefers the access-token plan, falling back to the orgName
// metadata login retains from the ID token when access/refresh tokens omit it.
// Neither source guarantees backend entitlement; unreadable plans stay unknown.
func codexAccountPlan(credential Credential) (string, bool) {
	plan := codexClaimString(codexJWTProfile(credential.Access), codexJWTClaimPath, "chatgpt_plan_type")
	if jsstring.Trim(plan) == "" {
		plan = stringClaim(credential, "orgName")
	}
	normalized := normalizeCodexAccountPlan(plan)
	return normalized, normalized != ""
}

func normalizeCodexAccountPlan(plan string) string {
	normalized := codexPlanSeparators.ReplaceAllString(jsstring.ToLower(jsstring.Trim(plan)), "_")
	return strings.TrimPrefix(normalized, "chatgpt_")
}

// decodeJWTPayload decodes a base64url JWT segment the way atob does after the caller's
// -/+ and _// mapping: ASCII whitespace is ignored, and missing padding is accepted.
func decodeJWTPayload(segment string) ([]byte, error) {
	text := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\v', '\f', '\r':
			return -1
		}
		return r
	}, segment)
	text = strings.NewReplacer("-", "+", "_", "/").Replace(text)
	if index := strings.IndexByte(text, '='); index >= 0 {
		text = text[:index]
	}
	return base64.RawStdEncoding.DecodeString(text)
}

// AccountQuotaScope is OMP's quota scope for one model, keeping Codex chat and Spark meters
// separate and isolating Mistral free-tier models from paid budget exhaustion. Providers
// without a per-model meter use the unscoped ("") block.
func AccountQuotaScope(provider, modelID string) string {
	if provider == mistralProviderID {
		if mistralIsFreeModelID(AccountPolicyModelID(modelID)) {
			return "free"
		}
		return "paid"
	}
	if IsACPProvider(provider) {
		return acpQuotaScope(provider, modelID)
	}
	if !isCodexAccountProvider(provider) {
		return ""
	}
	if strings.Contains(AccountPolicyModelID(modelID), "-spark") {
		return "spark"
	}
	return "chat"
}

// ompig-slim addition: acpQuotaScope is the model meter one harness request spends. Claude exposes
// family-specific weekly windows beside shared windows; Antigravity groups its
// model quota by vendor family. An unknown shape remains account-wide rather
// than inventing a meter the harness did not report.
func acpQuotaScope(provider, modelID string) string {
	model := strings.ToLower(AccountPolicyModelID(modelID))
	switch provider {
	case "acp-claude":
		if family := claudeQuotaFamily(model); family != "" {
			return "claude:" + family
		}
	case "acp-agy":
		switch {
		case strings.Contains(model, "gemini"):
			return "agy:gemini"
		case strings.Contains(model, "gpt"):
			return "agy:gpt"
		case strings.Contains(model, "claude"), strings.Contains(model, "opus"), strings.Contains(model, "sonnet"):
			return "agy:claude"
		}
	}
	return ""
}

func claudeQuotaFamily(text string) string {
	for _, family := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(text, family) {
			return family
		}
	}
	return ""
}

// accountQuotaFailureScope scopes a harness quota failure to the meter its own
// message names. A generic session/account rejection stays unscoped so it still
// blocks every model, while "Opus limit" does not burn Sonnet capacity and
// "quota on this model" does not burn an unrelated Antigravity family.
func accountQuotaFailureScope(provider, modelID, message string) string {
	if !IsACPProvider(provider) {
		return AccountQuotaScope(provider, modelID)
	}
	lower := strings.ToLower(message)
	if provider == "acp-claude" {
		if family := claudeQuotaFamily(lower); family != "" {
			return "claude:" + family
		}
		return ""
	}
	if provider == "acp-agy" && strings.Contains(lower, "on this model") {
		return AccountQuotaScope(provider, modelID)
	}
	return ""
}

// AccountRequestBlockScopes lists the persisted OMP block scopes a request must honor.
func AccountRequestBlockScopes(provider, modelID string) []string {
	id := AccountPolicyModelID(modelID)
	scopes := []string{"auth", "account-policy", AccountQuotaScope(provider, modelID)}
	if isCodexAccountProvider(provider) {
		scopes = append(scopes, "shared")
	}
	if isCodexAccountProvider(provider) || provider == "cursor" || provider == mistralProviderID {
		scopes = append(scopes, "model-policy:"+id)
	}
	return scopes
}

// MinAccountBlockMs suppresses rejections without a provider-stated reset.
// Explicit deadlines must not be extended beyond the provider's reset.
const MinAccountBlockMs = int64(60_000)

var (
	// accountPolicyDeniedModel matches Codex's "The '<model>' model is not supported when
	// using Codex with a ChatGPT account." rejection.
	accountPolicyDeniedModel = lazyregexp.NewJSIgnoreCase(`\bThe ['"]([^'"\r\n]+)['"] model is not supported when using Codex with a ChatGPT account\.`)
	// accountPolicyCursorDenial and accountPolicyCursorDetail match Cursor's changeable
	// rate-limit wording for a model the account's plan cannot use.
	accountPolicyCursorDenial = lazyregexp.NewJSIgnoreCase(`\bERROR_RATE_LIMITED_CHANGEABLE\b`)
	accountPolicyCursorDetail = lazyregexp.NewJSIgnoreCase(`Named models unavailable|Model unavailable on|Free plans can only use`)
	// accountPolicyDeniedAccount matches provider wording for an account the vendor disabled.
	accountPolicyDeniedAccount = lazyregexp.NewJSIgnoreCase(`cyber_policy|account.*(?:deactivated|suspended)|organization.*(?:restricted|disabled)`)
	// accountPolicyConcurrency matches a transient 429: a sibling account would not help.
	accountPolicyConcurrency = lazyregexp.NewJSIgnoreCase(`too many requests|per.?minute|tokens per min|requests per min|concurren`)
	// accountPolicyAuthFailure matches rejections another account can repair.
	accountPolicyAuthFailure = lazyregexp.NewJSIgnoreCase(`invalidated oauth token|invalid_grant|OAuth refresh (?:failed|lease)|token (?:has been )?(?:expired|revoked)|authentication (?:failed|required)|invalid (?:api key|access token)`)
	// accountPolicyRetryMinutes and accountPolicyRetrySeconds read the provider's own wait out
	// of the message, which account-policy.ts spells case-sensitively.
	accountPolicyRetryMinutes = lazyregexp.New(`try again in[` + jsSpaceBody + `]*~?[` + jsSpaceBody + `]*(\d+(?:\.\d+)?)[` + jsSpaceBody + `]*min`)
	accountPolicyRetrySeconds = lazyregexp.New(`retry (?:after|in)[` + jsSpaceBody + `]*(\d+(?:\.\d+)?)[` + jsSpaceBody + `]*s`)
)

// accountQuotaMessagePattern classifies error text that means the account is exhausted rather
// than the request being throttled or the provider failing. It is the full source list
// (retry.ts NON_RETRYABLE_PROVIDER_LIMIT_ERROR_PATTERN) plus the exhausted-account prose Codex
// sends mid-stream (pig divergence, see below).
var accountQuotaMessagePattern = buildProviderErrorPattern([]string{
	"GoUsageLimitError",
	"FreeUsageLimitError",
	"Monthly usage limit reached",
	"available balance",
	"insufficient_quota",
	"out of budget",
	`quota (?:exceeded|exhausted|reached)`,
	"billing",
	"subscription_sharing_usage_limit_exceeded",
	"usage_limit_reached",
	"usage_not_included",
	"You have hit your ChatGPT usage limit",
	"out of credits",
	"subscription_sharing_workplace_individual_usage_limit_exceeded",
	`"code"` + jsSpaceClass + `*:` + jsSpaceClass + `*"?1308([^0-9]|$)`,
	// pig additive (D251): Codex accepts the request with HTTP 200 and then ends the stream with an
	// `error` event whose message is prose, not the `usage_limit_reached` code the classifier above
	// keys on. mapCodexEvent keeps only that prose ("Codex error: " + message), so an exhausted
	// account reached the router unclassified: no block was recorded and the request stopped on the
	// first account instead of rotating to a sibling. These spell the account-exhausted sentence
	// without accepting rate/throttle wording, which a sibling account cannot repair.
	`usage limit (?:has been |was |is )?reached`,
	`(?:(?:you(?:'ve| have)) ?)?(?:hit|reached) your (?:ChatGPT )?usage limit`,
	`usage limit (?:exceeded|exhausted)`,
	// ACP harness account exhaustion is prose, not an HTTP status or a stable
	// machine code. Claude names its subscription windows directly; Antigravity
	// reports the model group's exhausted quota. These phrases exclude the
	// harnesses' transient per-minute/overload wording, which must not burn
	// every sibling account on one burst.
	`(?:you(?:'ve| have)) hit your (?:session|weekly|opus|sonnet) limit`,
	`Claude usage limit reached`,
	`exhausted your (?:quota|capacity)`,
	`prepaid balance is insufficient`,
})

// IsAccountQuotaErrorMessage reports whether provider error text describes an exhausted account
// rather than transient throttling. These errors do not clear by waiting, so only another
// stored account can repair them.
func IsAccountQuotaErrorMessage(message string) bool {
	return accountQuotaMessagePattern.MatchString(message)
}

// AccountFailureScope is the block an account rejection earns.
type AccountFailureScope struct {
	// Scope is the persisted OMP block scope: "auth", "account-policy", a quota scope ("chat",
	// "spark", or "" for every scope), or "model-policy:<model>".
	Scope string
	// Until is the block deadline in epoch milliseconds.
	Until int64
	// RetryAt is zero for heuristic suppression, auth, and policy blocks.
	RetryAt int64
}

// AccountFailureBlock classifies a failed request as a rejection of the account, or of the
// model under this account, and reports the block it earns. A nil result means a sibling
// credential cannot repair the failure (a transient transport failure, a server error, or an
// invalid request), so the request must not rotate.
//
// status is the response status, or 0 when no response arrived. retryAfterMs is the parsed
// Retry-After delay, or nil.
func AccountFailureBlock(provider, modelID, message string, status int, retryAfterMs *int64) *AccountFailureScope {
	return accountFailureBlockAt(provider, modelID, message, status, retryAfterMs, nowMillis(), "")
}

func accountFailureBlockAt(provider, modelID, message string, status int, retryAfterMs *int64, now int64, kind string) *AccountFailureScope {
	id := AccountPolicyModelID(modelID)
	if match := accountPolicyDeniedModel.FindStringSubmatch(message); match != nil {
		if !isCodexAccountProvider(provider) || AccountPolicyModelID(match[1]) != id {
			return nil
		}
		return &AccountFailureScope{Scope: "model-policy:" + id, Until: now + MinAccountBlockMs}
	}
	if provider == "cursor" && accountPolicyCursorDenial.MatchString(message) && accountPolicyCursorDetail.MatchString(message) {
		return &AccountFailureScope{Scope: "model-policy:" + id, Until: now + MinAccountBlockMs}
	}
	if kind == "auth" {
		return &AccountFailureScope{Scope: "auth", Until: now + MinAccountBlockMs}
	}
	if kind == "permission" || status == 403 || accountPolicyDeniedAccount.MatchString(message) {
		if provider == mistralProviderID && !accountPolicyDeniedAccount.MatchString(message) {
			return &AccountFailureScope{Scope: "model-policy:" + id, Until: now + MinAccountBlockMs}
		}
		return &AccountFailureScope{Scope: "account-policy", Until: now + MinAccountBlockMs}
	}
	if kind == "quota" || IsAccountQuotaErrorMessage(message) || (status == 429 && !accountPolicyConcurrency.MatchString(message)) {
		stated := ProviderRetryHintDelay(message).Milliseconds()
		if retryAfterMs != nil && *retryAfterMs > stated {
			stated = *retryAfterMs
		}
		if minutes := accountPolicyRetryMinutes.FindStringSubmatch(message); minutes != nil {
			stated = max(stated, providerDelay(minutes[1], time.Minute).Milliseconds())
		}
		if seconds := accountPolicyRetrySeconds.FindStringSubmatch(message); seconds != nil {
			stated = max(stated, providerDelay(seconds[1], time.Second).Milliseconds())
		}
		delay := MinAccountBlockMs
		if stated > 0 {
			delay = stated
		}
		block := &AccountFailureScope{Scope: accountQuotaFailureScope(provider, modelID, message), Until: now + delay}
		if stated > 0 && (kind == "" || kind == "unknown" || kind == "quota") {
			block.RetryAt = block.Until
		}
		return block
	}
	if status == 401 || accountPolicyAuthFailure.MatchString(message) {
		return &AccountFailureScope{Scope: "auth", Until: now + MinAccountBlockMs}
	}
	return nil
}
