package ai

// The routed chat, image and classifier operations of an AccountRouter. Each drives the same
// candidate list, block check, same-account OAuth refresh retry and rotation policy, and each
// keeps one hard boundary: nothing a failed attempt already delivered is ever replayed.

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// StreamRoutes runs one chat request across the provider's stored accounts and returns at once
// with the stream of the attempt that produced a response.
//
// Only a rejection that arrives before any content escapes is retried on a sibling account: the
// attempt's start event is held until a real event follows it, and an error event with no
// content, no abort and no caller cancellation blocks the account and rotates. Once any content
// is emitted, a failure is reported as it is — rotating would replay a partial answer.
//
// A request the router does not route opens once against the provider's selected account,
// exactly as an unpooled request.
func (r *AccountRouter) StreamRoutes(ctx context.Context, model AnyModel, request AccountRouteRequest, open AccountAttemptStream) *AssistantMessageEventStream {
	outer := NewAssistantMessageEventStream()
	ctx = outer.ObservationContext(ctx)
	go r.streamRoutes(ctx, outer, model, request, open)
	return outer
}

func (r *AccountRouter) streamRoutes(ctx context.Context, outer *AssistantMessageEventStream, model AnyModel, request AccountRouteRequest, open AccountAttemptStream) {
	candidates, err := r.candidates(ctx, model, request, true)
	if err != nil {
		if context.Cause(ctx) != nil {
			err = AbortReason(ctx)
		}
		pushAccountSetupError(outer, model, err)
		return
	}
	if candidates == nil {
		// An unpooled request still consumes its provider through the bounded attempt reader, so a
		// provider that closes without resolving a result cannot hang the consumer here.
		observed := newObservedResponse()
		stream, openErr := open(ctx, AccountSelection{}, observed.record, false)
		if openErr != nil {
			if context.Cause(ctx) != nil {
				openErr = AbortReason(ctx)
			}
			pushAccountSetupError(outer, model, openErr)
			return
		}
		if stream == nil {
			pushAccountSetupError(outer, model, errors.New("provider returned no stream"))
			return
		}
		r.driveAttempt(ctx, outer, model, nil, request, stream, observed, false)
		return
	}
	var lastFailure *ErrorEvent
	var lastSetupError error
	var previous *accountFailure
	for _, account := range candidates.accounts {
		if context.Cause(ctx) != nil {
			pushAccountSetupError(outer, model, AbortReason(ctx))
			return
		}
		until, blockErr := r.BlockedUntil(ctx, model, account)
		if blockErr != nil {
			pushAccountSetupError(outer, model, blockErr)
			return
		}
		if until != nil && *until > r.nowMillis() {
			continue
		}
		if previous != nil {
			r.reportRotation(model.ProviderID(), model.ModelID(), *previous, account, request)
		}
		if err := r.setSessionAccount(ctx, model, account, request, candidates.usage); err != nil {
			pushAccountSetupError(outer, model, err)
			return
		}
		step := r.streamAccountAttempt(ctx, outer, model, account, request, open)
		if step.finished {
			return
		}
		if step.rotated {
			previous = step.failure
			lastFailure, lastSetupError = step.event, step.setupError
		}
	}
	earliest, err := r.nearestQuotaReset(ctx, model, candidates.accounts)
	if err != nil {
		pushAccountSetupError(outer, model, err)
		return
	}
	if earliest != nil {
		pushAccountSetupError(outer, model, accountUnavailableError(model.ProviderID(), model.ModelID(), earliest, r.now()))
		return
	}
	if lastFailure != nil {
		_ = outer.Push(*lastFailure)
		return
	}
	if lastSetupError != nil {
		pushAccountSetupError(outer, model, lastSetupError)
		return
	}
	pushAccountSetupError(outer, model, accountUnavailableError(model.ProviderID(), model.ModelID(), earliest, r.now()))
}

// accountStreamStep is what one account's streaming attempts decided. The attempt lifecycle
// ends before the router rotates, so a completed rejection cannot hide the confirmed route.
type accountStreamStep struct {
	finished   bool
	rotated    bool
	failure    *accountFailure
	event      *ErrorEvent
	setupError error
}

func (r *AccountRouter) streamAccountAttempt(ctx context.Context, outer *AssistantMessageEventStream, model AnyModel, account *CredentialAccountInfo, request AccountRouteRequest, open AccountAttemptStream) accountStreamStep {
	finishAttempt := r.trackAccountAttempt(model, account, request)
	defer finishAttempt()
	for refresh := range 2 {
		attemptCtx, selection := r.attemptContext(ctx, account)
		observed := newObservedResponse()
		attemptCtx = withAccountResponseObserver(attemptCtx, observed.record)
		stream, openErr := open(attemptCtx, selection, observed.record, refresh == 1)
		if openErr != nil {
			if context.Cause(ctx) != nil {
				pushAccountSetupError(outer, model, AbortReason(ctx))
				return accountStreamStep{finished: true}
			}
			block := r.FailError(ctx, model, account, openErr, observed.get())
			if block == nil {
				pushAccountSetupError(outer, model, openErr)
				return accountStreamStep{finished: true}
			}
			return accountStreamStep{rotated: true, failure: &accountFailure{account: account, scope: block.Scope}, setupError: openErr}
		}
		if stream == nil {
			pushAccountSetupError(outer, model, errors.New("provider returned no stream"))
			return accountStreamStep{finished: true}
		}
		outcome := r.driveAttempt(ctx, outer, model, account, request, stream, observed, refresh == 1)
		switch {
		case outcome.delivered:
			return accountStreamStep{finished: true}
		case outcome.retryRefresh:
			continue
		case outcome.rotated:
			return accountStreamStep{rotated: true, failure: outcome.failure, event: outcome.event}
		}
		break
	}
	return accountStreamStep{}
}

// accountStreamOutcome is what one attempt's event run decided.
type accountStreamOutcome struct {
	// delivered reports that the attempt was delivered and the request is finished.
	delivered bool
	// retryRefresh reports that the same account must be retried after a forced token refresh.
	retryRefresh bool
	// rotated reports that this account was retired and a sibling should be tried.
	rotated bool
	failure *accountFailure
	event   *ErrorEvent
}

// driveAttempt consumes one attempt's stream, holding its start event until a real event follows.
func (r *AccountRouter) driveAttempt(ctx context.Context, outer *AssistantMessageEventStream, model AnyModel, account *CredentialAccountInfo, request AccountRouteRequest, stream *AssistantMessageEventStream, observed *observedResponse, forceOAuthRefresh bool) accountStreamOutcome {
	var start *StartEvent
	// partial is the last message the consumer saw, so a cancellation terminal reports the same
	// content instead of discarding it.
	var partial *AssistantMessage
	emitted := false
	terminal := false
	for event := range stream.Events(ctx) {
		if emittedContent, ok := event.(StartEvent); ok && !emitted {
			copied := emittedContent
			start = &copied
			partial = copied.Partial
			continue
		}
		if current := eventPartial(event); current != nil {
			partial = current
		}
		if failure, ok := event.(ErrorEvent); ok && !emitted && errorEventIsEmpty(failure) && failure.Reason != StopReasonAborted && context.Cause(ctx) == nil && account != nil {
			if shouldRetryWithRefresh(account, forceOAuthRefresh, observed.get()) {
				return accountStreamOutcome{retryRefresh: true}
			}
			block := r.failMessage(ctx, model, account, failure.Error, observed.get())
			if block != nil && !failure.Error.ReplayUnsafe {
				return accountStreamOutcome{rotated: true, failure: &accountFailure{account: account, scope: block.Scope}, event: &failure}
			}
		}
		if !emitted {
			if _, failure := event.(ErrorEvent); !failure {
				r.confirmAccountAttempt(model, account, request)
			}
		}
		if start != nil {
			_ = outer.Push(*start)
			start = nil
			emitted = true
		}
		emitted = true
		switch event.(type) {
		case DoneEvent:
			terminal = true
			// A successful turn pins the account for this session and model (account-pool.ts
			// stream `if (event.type === "done") this.pin(...)`).
			if account != nil {
				r.pin(model.ProviderID(), model.ModelID(), account.AccountKey, request)
			}
		case ErrorEvent:
			terminal = true
		}
		_ = outer.Push(event)
	}
	if terminal {
		// A terminal event resolved the stream's result before it reached the consumer. Ending
		// without a result would leave the consumer's Result pending forever, so an unreachable
		// resolution still ends with a terminal message.
		if result, ok := stream.ResultResolved(); ok && result != nil {
			outer.End(result)
		} else {
			_ = outer.Push(ErrorEvent{Reason: StopReasonError, Error: accountTerminalMessage(model, errors.New("provider stream ended without a result"), StopReasonError)})
		}
		return accountStreamOutcome{delivered: true}
	}
	// The attempt's event iterator closed without a terminal event. A provider that ended its
	// iterator after ending the stream still has a result; one that closed on our cancellation, or
	// ended without any result, does not, and waiting for it would hang this router goroutine and
	// the consumer forever (Pi's EventStream.end() with no argument leaves result() pending).
	message, resolved := stream.ResultResolved()
	if !resolved || message == nil {
		// A cancelled request reports its abort; a live request whose provider closed without a
		// result is a stream failure, not a success and not a cancellation.
		if err := AbortReason(ctx); err != nil {
			pushAccountAbort(outer, model, err, StopReasonAborted, partial)
		} else {
			pushAccountAbort(outer, model, errors.New("provider stream ended without a result"), StopReasonError, partial)
		}
		return accountStreamOutcome{delivered: true}
	}
	if message.StopReason == StopReasonError || message.StopReason == StopReasonAborted {
		event := ErrorEvent{Reason: message.StopReason, Error: message}
		// Classify every terminal account failure, even one that cannot be retried
		// because content or hidden side effects already escaped. The block protects
		// later requests; only rotation of this request is unsafe.
		var block *AccountFailureScope
		if account != nil && message.StopReason != StopReasonAborted && context.Cause(ctx) == nil {
			block = r.failMessage(ctx, model, account, message, observed.get())
		}
		if emitted || message.ReplayUnsafe || message.StopReason == StopReasonAborted || context.Cause(ctx) != nil {
			_ = outer.Push(event)
			outer.End(message)
			return accountStreamOutcome{delivered: true}
		}
		if block != nil {
			return accountStreamOutcome{rotated: true, failure: &accountFailure{account: account, scope: block.Scope}, event: &event}
		}
		_ = outer.Push(event)
		outer.End(message)
		return accountStreamOutcome{delivered: true}
	}
	reason := message.StopReason
	if reason == StopReasonPending {
		reason = StopReasonDeferred
	}
	if start != nil {
		_ = outer.Push(*start)
	}
	_ = outer.Push(DoneEvent{Reason: reason, Message: message})
	outer.End(message)
	if account != nil {
		r.pin(model.ProviderID(), model.ModelID(), account.AccountKey, request)
	}
	return accountStreamOutcome{delivered: true}
}

// pushAccountAbort ends a routed stream that has no usable terminal result: aborted when the
// request was cancelled, an error when the provider closed without a result. It never reports a
// success and never discards content the consumer already saw.
func pushAccountAbort(stream *AssistantMessageEventStream, model AnyModel, reason error, stopReason StopReason, partial *AssistantMessage) {
	var message *AssistantMessage
	if partial != nil {
		// Keep what the consumer already saw: the terminal reports the same content with the real
		// stop reason instead of a fabricated success.
		copied := new(*partial)
		copied.StopReason = stopReason
		copied.ErrorMessage = reason.Error()
		copied.ErrorBeforeTimestamp = true
		message = copied
	} else {
		message = accountTerminalMessage(model, reason, stopReason)
	}
	_ = stream.Push(ErrorEvent{Reason: stopReason, Error: message})
	stream.End(message)
}

// errorEventIsEmpty reports that a failed attempt carried no visible content. ReplayUnsafe
// is not part of this predicate: hidden work forbids rotation, but the failure still
// classifies the account for later requests.
func errorEventIsEmpty(event ErrorEvent) bool {
	return event.Error == nil || len(event.Error.Content) == 0
}

// errorMessageOf is the failure text of an error event.
func errorMessageOf(event ErrorEvent) string {
	if event.Error == nil {
		return ""
	}
	return event.Error.ErrorMessage
}

// ImagesRoutes runs one image-generation request across the provider's stored accounts. A result
// that produced any image is returned as it is; only an error result with no output rotates.
func (r *AccountRouter) ImagesRoutes(ctx context.Context, model AnyModel, request AccountRouteRequest, attempt AccountAttemptImages) (AssistantImages, error) {
	return routeAccountResult(ctx, r, model, request, attempt, func(result AssistantImages) accountOneShotOutcome {
		return accountOneShotOutcome{stopReason: string(result.StopReason), output: len(result.Output) > 0, message: result.ErrorMessage}
	})
}

// ClassifyRoutes runs one classification request across the provider's stored accounts. A result
// that answered any question is returned as it is; only an error result with no answer rotates.
func (r *AccountRouter) ClassifyRoutes(ctx context.Context, model AnyModel, request AccountRouteRequest, attempt AccountAttemptClassify) (ClassifierResult, error) {
	return routeAccountResult(ctx, r, model, request, attempt, func(result ClassifierResult) accountOneShotOutcome {
		return accountOneShotOutcome{stopReason: string(result.StopReason), output: len(result.Answers) > 0, message: result.ErrorMessage}
	})
}

// accountOneShotOutcome is the routing view of one image or classifier result.
type accountOneShotOutcome struct {
	stopReason string
	// output reports that the result carries something the caller would see.
	output  bool
	message string
}

func (outcome accountOneShotOutcome) failed() bool {
	return outcome.stopReason == string(StopReasonError)
}

func (outcome accountOneShotOutcome) success() bool {
	return outcome.stopReason == string(StopReasonStop)
}

// accountOneShotStep is what one account's one-shot attempts decided. Its attempt lifecycle ends before the router rotates or returns.
type accountOneShotStep[T any] struct {
	value      T
	done       bool
	err        error
	rotated    bool
	failure    *accountFailure
	lastValue  T
	lastFailed bool
	lastError  error
}

func routeAccountResultAttempt[T any](
	ctx context.Context,
	router *AccountRouter,
	model AnyModel,
	account *CredentialAccountInfo,
	request AccountRouteRequest,
	attempt func(context.Context, AccountSelection, AccountObserve, bool) (T, error),
	adapt func(T) accountOneShotOutcome,
) accountOneShotStep[T] {
	finishAttempt := router.trackAccountAttempt(model, account, request)
	defer finishAttempt()
	for refresh := range 2 {
		attemptCtx, selection := router.attemptContext(ctx, account)
		observed := newObservedResponse()
		attemptCtx = withAccountResponseObserver(attemptCtx, observed.record)
		value, attemptErr := attempt(attemptCtx, selection, observed.record, refresh == 1)
		if attemptErr != nil {
			if err := context.Cause(ctx); err != nil {
				return accountOneShotStep[T]{err: err}
			}
			block := router.FailError(ctx, model, account, attemptErr, observed.get())
			if block == nil {
				return accountOneShotStep[T]{err: attemptErr}
			}
			return accountOneShotStep[T]{rotated: true, failure: &accountFailure{account: account, scope: block.Scope}, lastError: attemptErr}
		}
		outcome := adapt(value)
		if !outcome.failed() {
			if outcome.success() {
				router.pin(model.ProviderID(), model.ModelID(), account.AccountKey, request)
			}
			return accountOneShotStep[T]{value: value, done: true}
		}
		if outcome.output || context.Cause(ctx) != nil {
			return accountOneShotStep[T]{value: value, done: true}
		}
		if shouldRetryWithRefresh(account, refresh == 1, observed.get()) {
			continue
		}
		block := router.Fail(ctx, model, account, outcome.message, observed.get())
		if block == nil {
			return accountOneShotStep[T]{value: value, done: true}
		}
		return accountOneShotStep[T]{rotated: true, failure: &accountFailure{account: account, scope: block.Scope}, lastValue: value, lastFailed: true}
	}
	return accountOneShotStep[T]{}
}

// routeAccountResult drives one one-shot operation across the candidate accounts. A failed
// attempt that produced no output rotates; one that produced any output is delivered unchanged.
func routeAccountResult[T any](
	ctx context.Context,
	router *AccountRouter,
	model AnyModel,
	request AccountRouteRequest,
	attempt func(context.Context, AccountSelection, AccountObserve, bool) (T, error),
	adapt func(T) accountOneShotOutcome,
) (T, error) {
	var zero T
	candidates, err := router.candidates(ctx, model, request, true)
	if err != nil {
		return zero, err
	}
	if candidates == nil {
		return attempt(ctx, AccountSelection{}, nil, false)
	}
	var last T
	lastFailed := false
	var lastError error
	var previous *accountFailure
	for _, account := range candidates.accounts {
		if err := context.Cause(ctx); err != nil {
			return zero, err
		}
		until, blockErr := router.BlockedUntil(ctx, model, account)
		if blockErr != nil {
			return zero, blockErr
		}
		if until != nil && *until > router.nowMillis() {
			continue
		}
		if previous != nil {
			router.reportRotation(model.ProviderID(), model.ModelID(), *previous, account, request)
		}
		if err := router.setSessionAccount(ctx, model, account, request, candidates.usage); err != nil {
			return zero, err
		}
		step := routeAccountResultAttempt(ctx, router, model, account, request, attempt, adapt)
		if step.err != nil {
			return zero, step.err
		}
		if step.done {
			return step.value, nil
		}
		if step.rotated {
			previous = step.failure
			last, lastFailed, lastError = step.lastValue, step.lastFailed, step.lastError
		}
	}
	earliest, err := router.nearestQuotaReset(ctx, model, candidates.accounts)
	if err != nil {
		return zero, err
	}
	if earliest != nil {
		return zero, accountUnavailableError(model.ProviderID(), model.ModelID(), earliest, router.now())
	}
	if lastFailed {
		return last, nil
	}
	if lastError != nil {
		return zero, lastError
	}
	return zero, accountUnavailableError(model.ProviderID(), model.ModelID(), earliest, router.now())
}

// attemptContext marks the context of one attempt with the account it resolves, so every auth
// resolution the attempt performs selects that account.
func (r *AccountRouter) attemptContext(ctx context.Context, account *CredentialAccountInfo) (context.Context, AccountSelection) {
	selection := AccountSelection{AccountKey: account.AccountKey, AccountKeySet: true}
	return WithAccountRequest(ctx, AccountRequest{AccountKey: account.AccountKey, AccountKeySet: true}), selection
}

// observedResponse records the provider response of the current attempt, so a rejection can be
// classified by status and Retry-After.
type observedResponse struct {
	current atomic.Pointer[ProviderResponse]
}

func newObservedResponse() *observedResponse { return &observedResponse{} }

func (observed *observedResponse) record(response ProviderResponse) {
	copied := response
	observed.current.Store(&copied)
}

func (observed *observedResponse) get() *ProviderResponse {
	if observed == nil {
		return nil
	}
	return observed.current.Load()
}

// pushAccountSetupError ends a routed stream with the setup failure, built the way a lazy setup
// rejection is (errorMessage before timestamp).
func pushAccountSetupError(stream *AssistantMessageEventStream, model AnyModel, err error) {
	_ = stream.Push(ErrorEvent{Reason: StopReasonError, Error: accountTerminalMessage(model, err, StopReasonError)})
}

// accountTerminalMessage builds the terminal message a routed stream reports, errorMessage before
// timestamp as a lazy setup rejection does.
func accountTerminalMessage(model AnyModel, err error, reason StopReason) *AssistantMessage {
	message := &AssistantMessage{Content: []AssistantContentBlock{}, StopReason: reason, ErrorBeforeTimestamp: true, Timestamp: time.Now().UnixMilli()}
	if err != nil {
		message.ErrorMessage = err.Error()
		RecordProviderFailure(message, err)
	}
	if model != nil {
		message.Provider = model.ProviderID()
		message.Model = model.ModelID()
		if chat, ok := model.(*Model); ok {
			message.API = chat.ProviderMeta.API
		}
	}
	return message
}
