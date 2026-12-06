package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestProviderFailureClassification(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		kind    string
		retry   bool
		wait    time.Duration
	}{
		{"openai quota", 429, `{"error":{"code":"usage_limit_reached"}}`, http.Header{"Retry-After": {"2"}}, "quota", true, 2 * time.Second},
		{"anthropic rate limit", 429, `{"error":{"type":"rate_limit_error"}}`, http.Header{"Retry-After-Ms": {"2500"}}, "rate_limit", true, 2500 * time.Millisecond},
		{"google retry info", 429, `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"3s"}]}}`, nil, "rate_limit", true, 3 * time.Second},
		{"unknown quota", 429, `{"error":{"code":"insufficient_quota"}}`, nil, "quota", false, 0},
		{"auth", 401, `{"error":{"message":"bad key"}}`, http.Header{"Retry-After": {"1"}}, "auth", false, time.Second},
		{"permission", 403, "permission denied", nil, "permission", false, 0},
		{"billing", 402, "payment required", nil, "billing", false, 0},
		{"invalid", 422, "bad request", nil, "invalid", false, 0},
		{"invalid mentioning server", 400, "invalid request describing a 503 server error", nil, "invalid", false, 0},
		{"numeric quota code", 429, `{"error":{"code":1308,"message":"limit"}}`, nil, "quota", false, 0},
		{"overflow hint with valid header", 429, "rate limit", http.Header{"Retry-After-Ms": {"10000000000000"}, "Retry-After": {"2"}}, "rate_limit", true, 2 * time.Second},
		{"server", 503, "service unavailable", nil, "transient", true, 0},
		{"stream concurrency", 200, `{"error":{"code":"concurrency_limit","message":"concurrent request limit reached"}}`, nil, "rate_limit", true, 0},
		{"no retry", 503, "service unavailable", http.Header{"X-Should-Retry": {"false"}}, "permanent", false, 0},
		{"malformed delay", 429, "rate_limit_error", http.Header{"Retry-After": {"NaN"}}, "rate_limit", true, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := time.Now().UnixMilli()
			err := fmt.Errorf("adapter: %w", openAIHTTPError(test.status, []byte(test.body), test.headers))
			message := AssistantMessage{StopReason: StopReasonError, ErrorMessage: err.Error()}
			RecordProviderFailure(&message, err)
			encoded, marshalErr := json.Marshal(message)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			var restored AssistantMessage
			if decodeErr := json.Unmarshal(encoded, &restored); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			failure := ProviderFailureForMessage(restored)
			if failure.Kind != test.kind || failure.Status != test.status || IsRetryableAssistantError(restored) != test.retry {
				t.Fatalf("failure=%+v retry=%v, want kind=%s retry=%v", failure, IsRetryableAssistantError(restored), test.kind, test.retry)
			}
			if test.wait > 0 && failure.RetryAt < before+test.wait.Milliseconds() {
				t.Fatalf("deadline too early: %+v", failure)
			}
			if test.wait == 0 && failure.RetryAt != 0 {
				t.Fatalf("invented reset: %+v", failure)
			}
		})
	}
	if failure := ClassifyProviderFailure(context.Canceled); failure.Kind != "cancelled" || failure.Retryable() {
		t.Fatalf("cancelled failure=%+v", failure)
	}
}

func TestProviderRequestHonorsBodyOnlyReset(t *testing.T) {
	calls := 0
	status := 429
	failure := &ClassifierHTTPError{Status: &status, Body: `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"3s"}]}}`, Message: "rate limited"}
	_, err := RetryProviderRequest(t.Context(), func() (string, error) {
		calls++
		return "", failure
	}, ProviderRetryOptions{MaxRetries: new(3), MaxRetryDelayMs: new(1)})
	if err == nil || calls != 1 || ClassifyProviderFailure(err).RetryAt < time.Now().Add(2*time.Second).UnixMilli() {
		t.Fatalf("body reset shortened: calls=%d err=%v", calls, err)
	}
}

func TestProviderFailurePreservesCodexAbsoluteReset(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	err := codexHTTPError(429, "Too Many Requests", []byte(fmt.Sprintf(`{"error":{"code":"usage_limit_reached","resets_at":%d}}`, reset)))
	failure := ClassifyProviderFailure(err)
	if failure.Kind != "quota" || failure.RetryAt != reset*1000 {
		t.Fatalf("absolute reset lost: %+v", failure)
	}
}

func TestProviderFailureUsageResetEvidenceSurvivesDiagnostics(t *testing.T) {
	text := "Devin stream error resource_exhausted: Reached free model rate limit. Please switch to a different model. Your limit will reset in 22 minutes (at 14:36 UTC)."
	message := AssistantMessage{StopReason: StopReasonError, ErrorMessage: text}
	RecordProviderFailure(&message, errors.New(text))
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var restored AssistantMessage
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	failure := ProviderFailureForMessage(restored)
	if failure.Kind != "rate_limit" {
		t.Fatalf("failure kind = %q, want rate_limit", failure.Kind)
	}
	if failure.RetryAt == 0 {
		t.Fatalf("usage reset deadline missing: %+v", failure)
	}
	if rule := ProviderFailureRetryRuleFor(failure, restored.ErrorMessage); !rule.AllowBeyondMaxWait {
		t.Fatalf("usage reset rate limit cannot use waitForUsageReset: %+v", rule)
	}

	ordinary := AssistantMessage{StopReason: StopReasonError, ErrorMessage: "Devin stream error resource_exhausted: Too many requests. Retry in 22 minutes."}
	RecordProviderFailure(&ordinary, errors.New(ordinary.ErrorMessage))
	ordinaryFailure := ProviderFailureForMessage(ordinary)
	if ordinaryFailure.RetryAt == 0 {
		t.Fatalf("ordinary retry deadline missing: %+v", ordinaryFailure)
	}
	if rule := ProviderFailureRetryRuleFor(ordinaryFailure, ordinary.ErrorMessage); rule.AllowBeyondMaxWait {
		t.Fatalf("ordinary rate-limit hint must not use waitForUsageReset: %+v", rule)
	}
}

func TestRetryLongQuotaWaitAndCancellation(t *testing.T) {
	if got := retryTimerDuration(30 * 24 * 60 * 60 * 1000); got != 30*24*time.Hour {
		t.Fatalf("long wait shortened: %v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := 0
	message, err := RetryAssistantCall(ctx, func() (AssistantMessage, error) {
		calls++
		return AssistantMessage{StopReason: StopReasonError, ErrorMessage: "quota exceeded; try again in 720 hours"}, nil
	}, &RetryPolicy{Enabled: true, MaxRetries: 2, BaseDelayMs: 1}, RetryCallbacks{})
	if err != nil || message.StopReason != StopReasonAborted || calls != 1 {
		t.Fatalf("cancelled retry calls=%d message=%+v err=%v", calls, message, err)
	}
}

func TestHarnessQuotaReachedClassifiesAsAccountQuota(t *testing.T) {
	failure := ClassifyProviderFailure(errors.New("Antigravity stopped this turn because of an error. Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 14m59s."))
	if failure.Kind != "quota" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestRetryDelayCapsTransientOverloadHint(t *testing.T) {
	policy := RetryPolicy{BaseDelayMs: 500, MaxAgentDelayMs: new(8_000)}

	longOverload := AssistantMessage{StopReason: StopReasonError, ErrorMessage: "Codex error: Our servers are currently overloaded. Please try again later."}
	RecordProviderFailure(&longOverload, providerWireError(longOverload.ErrorMessage, `{"type":"error","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later.","retry_after":361}}`))
	if got := RetryDelayForAssistant(policy, 1, longOverload); got != maxOverloadedRetryDelayMs {
		t.Fatalf("long overload delay = %dms, want %dms", got, maxOverloadedRetryDelayMs)
	}

	shortOverload := AssistantMessage{StopReason: StopReasonError, ErrorMessage: "Codex error: Our servers are currently overloaded. Please try again later."}
	RecordProviderFailure(&shortOverload, providerWireError(shortOverload.ErrorMessage, `{"type":"error","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later.","retry_after":3}}`))
	if got := RetryDelayForAssistant(policy, 1, shortOverload); got < 2_500 || got > 3_000 {
		t.Fatalf("short overload delay = %dms, want ~3000ms", got)
	}

	plainOverload := AssistantMessage{StopReason: StopReasonError, ErrorMessage: "Selected model is at capacity; retry in 5 min"}
	if got := RetryDelayForAssistant(policy, 1, plainOverload); got != maxOverloadedRetryDelayMs {
		t.Fatalf("plain-text capacity overload delay = %dms, want %dms", got, maxOverloadedRetryDelayMs)
	}

	rateLimitRule := ProviderFailureRetryRuleFor(ProviderFailure{Kind: "rate_limit"}, "")
	if !rateLimitRule.Retryable || rateLimitRule.MinUnstatedDelayMs != 30_000 || rateLimitRule.MaxProviderDelayMs != 0 {
		t.Fatalf("unexpected rate_limit rule: %+v", rateLimitRule)
	}
	for _, kind := range []string{"auth", "permission", "billing", "invalid", "permanent", "cancelled", "unknown"} {
		if rule := ProviderFailureRetryRuleFor(ProviderFailure{Kind: kind}, ""); rule.Retryable {
			t.Fatalf("non-retryable kind %q marked retryable: %+v", kind, rule)
		}
	}

	quota := AssistantMessage{StopReason: StopReasonError, ErrorMessage: "You have hit your ChatGPT usage limit."}
	reset := time.Now().Add(2 * time.Hour).Unix()
	RecordProviderFailure(&quota, codexHTTPError(429, "Too Many Requests", []byte(fmt.Sprintf(`{"error":{"code":"usage_limit_reached","resets_at":%d}}`, reset))))
	if got := RetryDelayForAssistant(policy, 1, quota); got < int((time.Hour).Milliseconds()) {
		t.Fatalf("quota delay was capped: %dms", got)
	}
}
