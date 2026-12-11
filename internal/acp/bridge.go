package acp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// errRequestAborted ends a response the user cancelled.
var errRequestAborted = errors.New("request was aborted")

// bridge serves one harness as a pi provider. It owns one running agent
// process per routed harness account, shared by that account's conversations,
// and maps each pi session to its own ACP session.
type bridge struct {
	spec   harness
	launch launch
	cache  *rosterCache

	// interruptTimeout bounds how long a harness turn is given to end after
	// session/cancel before its session is abandoned as wedged.
	interruptTimeout time.Duration

	mu    sync.Mutex
	procs map[string]*process
	convs map[string]*conversation

	rosterMu    sync.Mutex
	roster      roster
	rosterModel []*ai.Model
	// rosterDirty marks a learned context window not yet written to the cache.
	rosterDirty    bool
	discovering    chan struct{}
	discoverErr    error
	cancelDiscover context.CancelFunc

	seq   atomic.Int64
	tasks sync.WaitGroup

	// accountSecret authenticates the internal account handoff through
	// StreamOptions.Env. It is process-local and never persisted.
	accountSecret string
}

// conversation is the ACP side of one pi session. lock serializes requests;
// the agent loop never overlaps them for one session, but a subagent restart
// or retry could.
type conversation struct {
	lock chan struct{}
	sess *session
	// known holds the fingerprints of transcript messages the ACP session has
	// accounted for: sent, produced, or deliberately skipped.
	known map[string]bool
	// required are the user messages the harness received. If one disappears
	// from the transcript (compaction, branch navigation), the harness context
	// no longer matches and the conversation restarts from the transcript.
	required []string
	// issued maps pi tool call IDs to the harness tool calls they stand for.
	issued map[string]string
	// accountKey is the routed harness account whose process owns sess. The
	// empty key is the harness's ambient sign-in.
	accountKey string
	inTurn     bool
}

func newBridge(spec harness, command launch, cache *rosterCache) *bridge {
	return &bridge{spec: spec, launch: command, cache: cache, procs: map[string]*process{}, convs: map[string]*conversation{}, interruptTimeout: 15 * time.Second, accountSecret: rand.Text()}
}

func (b *bridge) providerID() string { return ai.ACPProviderPrefix + b.spec.id }

func (b *bridge) setRoster(found roster) roster {
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	found = mergeLearnedContextWindows(b.roster, found)
	b.roster, b.rosterModel, b.rosterDirty = found, found.models(b.providerID()), false
	return found
}

// mergeLearnedContextWindows carries per-model measurements across a
// rediscovery. Discovery reports the roster fallback, not a measurement for
// every model, so replacing the roster wholesale would forget what live
// sessions already taught the bridge.
func mergeLearnedContextWindows(previous, found roster) roster {
	if len(previous.Models) == 0 || len(found.Models) == 0 {
		return found
	}
	learned := make(map[string]int, len(previous.Models))
	for _, model := range previous.Models {
		if model.ContextWindow > 0 {
			learned[model.ID] = model.ContextWindow
		}
	}
	for i, model := range found.Models {
		if model.ContextWindow == 0 && learned[model.ID] > 0 {
			found.Models[i].ContextWindow = learned[model.ID]
		}
	}
	return found
}

func (b *bridge) models() []*ai.Model {
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	return b.rosterModel
}

func (b *bridge) checkedAt() int64 {
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	return b.roster.CheckedAt
}

// discoverInBackground starts a discovery unless one is running and returns a
// channel closed when it settles. Close cancels it.
func (b *bridge) discoverInBackground(ctx context.Context) <-chan struct{} {
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	if b.discovering != nil {
		return b.discovering
	}
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(ctx)
	b.discovering, b.cancelDiscover = done, cancel
	b.tasks.Add(1)
	go func() {
		defer b.tasks.Done()
		defer cancel()
		found, err := discover(ctx, b.spec, b.launch)
		if err == nil {
			found = b.setRoster(found)
			err = b.cache.store(b.spec.id, found)
		}
		b.rosterMu.Lock()
		b.discovering, b.discoverErr, b.cancelDiscover = nil, err, nil
		b.rosterMu.Unlock()
		close(done)
	}()
	return done
}

// discoverNow runs (or joins) a discovery and waits for it, for a forced
// refresh the user is watching. The discovery finishes even if the wait is
// abandoned, so its roster is not lost.
func (b *bridge) discoverNow(ctx context.Context) error {
	done := b.discoverInBackground(context.WithoutCancel(ctx))
	select {
	case <-done:
	case <-ctx.Done():
		return fmt.Errorf("acp: %s discovery: %w", b.spec.name, ctx.Err())
	}
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	if b.discoverErr != nil {
		return fmt.Errorf("%s: %w", b.spec.name, b.discoverErr)
	}
	return nil
}

// learnContextWindow keeps the context size a harness reported for a model,
// so context usage and compaction use the harness's real limit. Close
// persists it.
func (b *bridge) learnContextWindow(modelID string, size int) {
	b.rosterMu.Lock()
	defer b.rosterMu.Unlock()
	updated, changed := b.roster.withContextWindow(modelID, size)
	if changed {
		b.roster, b.rosterModel, b.rosterDirty = updated, updated.models(b.providerID()), true
	}
}

// process returns the running agent for one account launch, starting or
// restarting it as needed. Agents outlive the requests that start them; Close
// stops the pool.
func (b *bridge) process(ctx context.Context, key string, spec launch) (*process, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var reapErr error
	if current := b.procs[key]; current != nil {
		if current.alive() {
			return current, nil
		}
		reapErr = current.Close()
		delete(b.procs, key)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("acp: working directory: %w", err), reapErr)
	}
	proc, err := startProcess(context.WithoutCancel(ctx), spec, cwd)
	if err != nil {
		return nil, errors.Join(err, reapErr)
	}
	b.procs[key] = proc
	return proc, nil
}

// retireAccount stops every harness process owned by accountKey. Logout uses
// it before deleting the machine-local profile so the harness cannot refresh
// its in-memory token back onto disk. Conversations are not edited here: their
// next request observes the dead process and resets through the normal path.
func (b *bridge) retireAccount(accountKey string) error {
	prefix := accountKey + "\x00"
	b.mu.Lock()
	retired := []*process{}
	for key, proc := range b.procs {
		if strings.HasPrefix(key, prefix) {
			retired = append(retired, proc)
			delete(b.procs, key)
		}
	}
	b.mu.Unlock()
	var err error
	for _, proc := range retired {
		err = errors.Join(err, proc.Close())
	}
	return err
}

// Close stops discovery and the agent and persists a learned roster.
func (b *bridge) Close() error {
	b.rosterMu.Lock()
	if b.cancelDiscover != nil {
		b.cancelDiscover()
	}
	b.rosterMu.Unlock()
	b.mu.Lock()
	procs := b.procs
	b.procs = map[string]*process{}
	b.mu.Unlock()
	var err error
	for _, proc := range procs {
		err = errors.Join(err, proc.Close())
	}
	b.tasks.Wait()
	b.rosterMu.Lock()
	dirty, learned := b.rosterDirty, b.roster
	b.rosterMu.Unlock()
	if dirty {
		err = errors.Join(err, b.cache.store(b.spec.id, learned))
	}
	return err
}

func (b *bridge) conversation(key string) *conversation {
	b.mu.Lock()
	defer b.mu.Unlock()
	conv := b.convs[key]
	if conv == nil {
		conv = &conversation{lock: make(chan struct{}, 1)}
		b.convs[key] = conv
	}
	return conv
}

// launchForOptions resolves the account routed for this request and derives
// its process launch. Internal routing keys never reach the harness. Other
// resolved provider env is passed through, with the account's own isolation
// values applied last so a request cannot escape its routed profile.
func (b *bridge) launchForOptions(values map[string]string) (string, launch, accountProfile, error) {
	account, err := b.accountFromEnv(values)
	if err != nil {
		return "", launch{}, accountProfile{}, err
	}
	resolved := b.launch
	resolved.env = mergeEnvSlice(resolved.env, envPairs(values))
	resolved = resolved.forAccount(b.spec, account)
	fingerprint := shortSecretHash(strings.Join(resolved.args, "\x00") + "\x01" + strings.Join(sortedStrings(resolved.env), "\x00"))
	if account.key == "" {
		return "ambient\x00" + fingerprint, resolved, account, nil
	}
	return account.key + "\x00" + fingerprint, resolved, account, nil
}

func envPairs(values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		if key == accountKeyEnv || key == accountDirEnv || key == accountSigEnv {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

func mergeEnvSlice(base, overlay []string) []string {
	out := append([]string(nil), base...)
	for _, entry := range overlay {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out = mergeEnv(out, key, value)
	}
	return out
}

func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

// stream is the provider's StreamSimple: it answers on the returned stream
// while the request runs on a bridge-owned goroutine.
func (b *bridge) stream(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, opts ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	stream := ai.NewAssistantMessageEventStream()
	w := newMessageWriter(stream, model, fmt.Sprintf("%s-%d-%d", b.providerID(), time.Now().UnixMilli(), b.seq.Add(1)))
	messages := transcript.Messages()
	b.tasks.Add(1)
	go func() {
		defer b.tasks.Done()
		if opts.OneShot || opts.SessionID == "" {
			b.oneShot(ctx, model, messages, opts, w)
			return
		}
		b.respond(ctx, model, messages, opts, w)
	}()
	return stream, nil
}

// respond continues the pi session's ACP conversation by one assistant message.
func (b *bridge) respond(ctx context.Context, model *ai.Model, messages []ai.Message, opts ai.StreamOptions, w *messageWriter) {
	conv := b.conversation(opts.SessionID)
	select {
	case conv.lock <- struct{}{}:
	case <-ctx.Done():
		w.fail(ai.StopReasonAborted, errRequestAborted)
		return
	}
	defer func() { <-conv.lock }()

	processKey, processLaunch, account, routeErr := b.launchForOptions(opts.Env)
	if routeErr != nil {
		w.fail(ai.StopReasonError, routeErr)
		return
	}
	proc, err := b.process(ctx, processKey, processLaunch)
	if err != nil {
		w.fail(ai.StopReasonError, err)
		return
	}
	if conv.sess != nil && (conv.sess.proc != proc || conv.accountKey != account.key || !conv.inSync(messages)) {
		w.diagnose("acp_session_close", conv.reset(ctx))
	}
	history, users := conv.pending(messages)
	if conv.inTurn && (len(history) > 0 || len(users) > 0) {
		// New input while the harness is mid-turn (a steering message): stop the
		// turn and continue with the new input, as an interrupt in its own UI does.
		w.diagnose("acp_cancel", b.interrupt(ctx, conv))
		// A wedged interrupt resets the conversation, so the pending calculation
		// from before the interrupt is stale: every earlier transcript message must
		// be replayed into the replacement session.
		history, users = conv.pending(messages)
	}
	startedTurn := false
	if !conv.inTurn {
		if err := b.startTurn(ctx, proc, conv, account, model, opts, history, users); err != nil {
			w.fail(ai.StopReasonError, err)
			return
		}
		startedTurn = true
	}
	b.consume(ctx, conv, model, w, !startedTurn)
	conv.known[messageFingerprint(w.msg)] = true
}

// startTurn opens the conversation's session if needed, selects the model and
// thinking level, and sends the unseen history and new user input.
func (b *bridge) startTurn(ctx context.Context, proc *process, conv *conversation, account accountProfile, model *ai.Model, opts ai.StreamOptions, history, users []ai.Message) error {
	if conv.sess == nil {
		cwd, err := requestWorkingDir(opts)
		if err != nil {
			return fmt.Errorf("acp: working directory: %w", err)
		}
		sess, err := proc.newSession(ctx, cwd)
		if err != nil {
			return err
		}
		conv.sess = sess
	}
	if conv.accountKey != account.key {
		// A new session after a reset belongs to the request's routed account.
		bindAccount(conv, account)
	}
	if err := configure(ctx, conv.sess, model, opts.Thinking); err != nil {
		return err
	}
	conv.markSent(history, users)
	conv.sess.prompt(ctx, buildPrompt(history, users, "", proc.caps))
	conv.inTurn = true
	return nil
}

// bindAccount records which routed account owns the conversation's session.
func bindAccount(conv *conversation, account accountProfile) {
	conv.accountKey = account.key
}

// consume streams the running turn into w until the harness calls a tool or
// ends the turn.
func (b *bridge) consume(ctx context.Context, conv *conversation, model *ai.Model, w *messageWriter, continuation bool) {
	// A continuation is already inside harness work even when this stream has
	// not emitted a block yet: the previous stream ended at a tool call. Marking
	// its failures replay-unsafe keeps account rotation from repeating that work.
	w.replayUnsafe = continuation
	sess := conv.sess
	for {
		event, err := sess.events.pop(ctx, sess.proc.unavailable)
		if err != nil {
			if ctx.Err() != nil {
				w.diagnose("acp_cancel", b.interrupt(ctx, conv))
				w.fail(ai.StopReasonAborted, errRequestAborted)
				return
			}
			conv.inTurn = false
			w.fail(ai.StopReasonError, sess.proc.exitError())
			return
		}
		switch event.kind {
		case eventText:
			w.delta(contentText, event.text)
		case eventThought:
			w.delta(contentThinking, event.text)
		case eventTool:
			ids := []string{event.toolID}
			for {
				next, ok := sess.events.popIf(func(e sessionEvent) bool { return e.kind == eventTool })
				if !ok {
					break
				}
				ids = append(ids, next.toolID)
			}
			sess.awaitTools(ctx, ids, 2*time.Second)
			for _, id := range ids {
				w.toolCall(b.claim(conv, id))
			}
			w.done(ai.StopReasonToolUse, ai.Usage{TotalTokens: sess.usageSnapshot().used})
			return
		case eventDone:
			conv.inTurn = false
			usage := sess.usageSnapshot()
			b.learnContextWindow(model.ID, usage.size)
			finishTurn(model, usage, event, w)
			return
		}
	}
}

func finishTurn(model *ai.Model, usage turnUsage, event sessionEvent, w *messageWriter) {
	if event.err != nil {
		w.fail(ai.StopReasonError, event.err)
		return
	}
	result := turnResult(model, usage, event.result)
	switch event.result.StopReason {
	case "cancelled":
		w.msg.Usage = result
		w.fail(ai.StopReasonAborted, errRequestAborted)
	case "refusal":
		w.msg.Usage = result
		w.fail(ai.StopReasonError, errors.New("the harness refused to continue this request"))
	case "max_tokens":
		w.done(ai.StopReasonLength, result)
	default:
		w.done(ai.StopReasonStop, result)
	}
}

// turnResult is the usage of a whole harness turn, carried by its final
// message. Intermediate tool-use messages carry only the context size.
func turnResult(model *ai.Model, usage turnUsage, response promptResponse) ai.Usage {
	result := ai.Usage{}
	if reported := response.Usage; reported != nil {
		result.Input = reported.InputTokens
		result.Output = reported.OutputTokens + reported.ThoughtTokens
		result.CacheRead = reported.CachedReadTokens
		result.CacheWrite = reported.CachedWriteTokens
		if reported.ThoughtTokens > 0 {
			result.Reasoning = new(reported.ThoughtTokens)
		}
	} else {
		result.Input, result.Output = usage.metaInput, usage.metaOutput
	}
	result.TotalTokens = usage.used
	if result.TotalTokens == 0 {
		result.TotalTokens = result.Input + result.Output + result.CacheRead + result.CacheWrite
	}
	result.Cost = ai.CalculateCost(model, &result)
	if spent := usage.cost - usage.costStart; usage.costKnown && spent > 0 {
		result.Cost = ai.UsageCost{Total: spent, TotalFromProvider: new(true)}
	}
	return result
}

var unsafeIDChars = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// claim turns a harness tool call into a pi tool call that the agent loop
// settles by waiting on the harness.
func (b *bridge) claim(conv *conversation, harnessID string) ai.ToolCall {
	sess := conv.sess
	track := sess.track(harnessID)
	tail := unsafeIDChars.ReplaceAllString(harnessID, "")
	if len(tail) > 32 {
		tail = tail[len(tail)-32:]
	}
	id := fmt.Sprintf("acp_%s_%d_%s", b.spec.id, b.seq.Add(1), tail)
	conv.issued[id] = harnessID
	ai.ClaimExternalToolCall(id, func(ctx context.Context, onUpdate func(ai.ExternalToolResult)) (ai.ExternalToolResult, error) {
		final, err := sess.awaitTool(ctx, harnessID, func(progress toolTrack) {
			if onUpdate != nil && len(progress.content) > 0 {
				onUpdate(toolResult(progress))
			}
		})
		if err != nil {
			return ai.ExternalToolResult{}, err
		}
		return toolResult(final), nil
	})
	return ai.ToolCall{ID: id, Name: toolName(track.kind), Arguments: toolArguments(track)}
}

// interrupt cancels the running turn and waits (bounded) for the harness to
// end it. The wait outlives a cancelled request: the turn must be over before
// the session takes new input. A harness that does not end its turn is wedged
// (a subprocess it cannot interrupt) and would queue every later prompt
// behind it, so its session is abandoned; the next request replays the
// transcript into a fresh one.
func (b *bridge) interrupt(ctx context.Context, conv *conversation) error {
	if !conv.inTurn {
		return nil
	}
	sess := conv.sess
	err := sess.cancel()
	wait, stop := context.WithTimeout(context.WithoutCancel(ctx), b.interruptTimeout)
	defer stop()
	for {
		event, popErr := sess.events.pop(wait, sess.proc.unavailable)
		if popErr != nil {
			return errors.Join(err, conv.reset(ctx))
		}
		if event.kind == eventDone {
			break
		}
	}
	conv.inTurn = false
	return err
}

// oneShot answers a request outside any pi session (compaction summaries and
// other single completions) in a throwaway ACP session. Tool calls the harness
// makes stay inside the harness; only its text is returned.
func (b *bridge) oneShot(ctx context.Context, model *ai.Model, messages []ai.Message, opts ai.StreamOptions, w *messageWriter) {
	processKey, processLaunch, _, routeErr := b.launchForOptions(opts.Env)
	if routeErr != nil {
		w.fail(ai.StopReasonError, routeErr)
		return
	}
	proc, err := b.process(ctx, processKey, processLaunch)
	if err != nil {
		w.fail(ai.StopReasonError, err)
		return
	}
	cwd, err := requestWorkingDir(opts)
	if err != nil {
		w.fail(ai.StopReasonError, fmt.Errorf("acp: working directory: %w", err))
		return
	}
	sess, err := proc.newSession(ctx, cwd)
	if err != nil {
		w.fail(ai.StopReasonError, err)
		return
	}
	event, err := b.runOneShot(ctx, sess, model, messages, opts.Thinking, w)
	w.diagnose("acp_session_close", proc.forget(context.WithoutCancel(ctx), sess))
	switch {
	case err == nil:
		finishTurn(model, sess.usageSnapshot(), event, w)
	case ctx.Err() != nil:
		w.diagnose("acp_cancel", sess.cancel())
		w.fail(ai.StopReasonAborted, errRequestAborted)
	default:
		w.fail(ai.StopReasonError, err)
	}
}

func (b *bridge) runOneShot(ctx context.Context, sess *session, model *ai.Model, messages []ai.Message, thinking ai.ThinkingLevel, w *messageWriter) (sessionEvent, error) {
	if err := configure(ctx, sess, model, thinking); err != nil {
		return sessionEvent{}, err
	}
	var preamble strings.Builder
	history, users := []ai.Message{}, []ai.Message{}
	for i, message := range messages {
		if text := systemPrompt(message); text != "" {
			preamble.WriteString(text + "\n")
			continue
		}
		if _, ok := asUser(message); ok && i == len(messages)-1 {
			users = append(users, message)
			continue
		}
		history = append(history, message)
	}
	sess.prompt(ctx, buildPrompt(history, users, preamble.String(), sess.proc.caps))
	for {
		event, err := sess.events.pop(ctx, sess.proc.unavailable)
		if err != nil {
			if ctx.Err() != nil {
				return sessionEvent{}, err
			}
			return sessionEvent{}, sess.proc.exitError()
		}
		switch event.kind {
		case eventText:
			w.delta(contentText, event.text)
		case eventThought:
			w.delta(contentThinking, event.text)
		case eventTool:
			// The harness may already have performed its own tool work even though
			// a stateless completion does not surface that call. Never let account
			// rotation repeat it after a later failure.
			w.replayUnsafe = true
		case eventDone:
			return event, nil
		}
	}
}

// requestWorkingDir is the workspace of the owning pi session. ACP requires
// an absolute session cwd; requests without one (tests and detached simple
// calls) use the process cwd as before.
func requestWorkingDir(opts ai.StreamOptions) (string, error) {
	if opts.WorkingDir != "" {
		return filepath.Abs(opts.WorkingDir)
	}
	return os.Getwd()
}

func systemPrompt(message ai.Message) string {
	switch m := message.(type) {
	case ai.SystemMessage:
		return systemText(m.Content)
	case *ai.SystemMessage:
		return systemText(m.Content)
	}
	return ""
}

// configure selects the request's model and thinking level on the session.
func configure(ctx context.Context, sess *session, model *ai.Model, thinking ai.ThinkingLevel) error {
	if err := selectModel(ctx, sess, model.ID); err != nil {
		return fmt.Errorf("acp: select model %s: %w", model.ID, err)
	}
	level := ai.ModelThinkingLevel(thinking)
	if thinking == "" {
		level = ai.ThinkingOff
	}
	value, ok := model.ThinkingLevelMap[level]
	if !ok || value == nil {
		return nil
	}
	option := optionByCategory(sess.configOptions(), "thought_level")
	if option == nil || option.current() == *value {
		return nil
	}
	if err := sess.setConfig(ctx, option.ID, *value); err != nil {
		return fmt.Errorf("acp: set thinking level %s: %w", *value, err)
	}
	return nil
}

func selectModel(ctx context.Context, sess *session, modelID string) error {
	if option := optionByCategory(sess.configOptions(), "model"); option != nil {
		if option.current() == modelID {
			return nil
		}
		return sess.setConfig(ctx, option.ID, modelID)
	}
	if state := sess.modelState(); state != nil && state.CurrentModelID != modelID {
		return sess.setModel(ctx, modelID)
	}
	return nil
}

// inSync reports whether the transcript still contains every user message the
// harness received.
func (c *conversation) inSync(messages []ai.Message) bool {
	present := map[string]bool{}
	for _, message := range messages {
		present[messageFingerprint(message)] = true
	}
	for _, fingerprint := range c.required {
		if !present[fingerprint] {
			return false
		}
	}
	return true
}

// pending splits the messages the harness has not accounted for into history
// (everything up to the last non-user message) and the trailing user input.
func (c *conversation) pending(messages []ai.Message) (history, users []ai.Message) {
	if c.known == nil {
		c.known, c.issued = map[string]bool{}, map[string]string{}
	}
	unseen := []ai.Message{}
	for _, message := range messages {
		fingerprint := messageFingerprint(message)
		if c.known[fingerprint] {
			continue
		}
		if c.accountsFor(message) {
			c.known[fingerprint] = true
			continue
		}
		unseen = append(unseen, message)
	}
	split := len(unseen)
	for split > 0 {
		if _, ok := asUser(unseen[split-1]); !ok {
			break
		}
		split--
	}
	return unseen[:split], unseen[split:]
}

// accountsFor reports messages the harness already has in its own form: the
// results of its own tool calls, and system prompts it does not take.
func (c *conversation) accountsFor(message ai.Message) bool {
	switch m := message.(type) {
	case ai.ToolResultMessage:
		_, ours := c.issued[m.ToolCallID]
		return ours
	case *ai.ToolResultMessage:
		_, ours := c.issued[m.ToolCallID]
		return ours
	case ai.SystemMessage, *ai.SystemMessage:
		return true
	}
	return false
}

func (c *conversation) markSent(history, users []ai.Message) {
	for _, message := range append(append([]ai.Message{}, history...), users...) {
		fingerprint := messageFingerprint(message)
		c.known[fingerprint] = true
		if _, ok := asUser(message); ok {
			c.required = append(c.required, fingerprint)
		}
	}
}

// reset abandons the ACP session; the next request replays the transcript
// into a new one. The error reports a session the harness could not close.
func (c *conversation) reset(ctx context.Context) error {
	var err error
	if c.sess != nil {
		if c.inTurn {
			err = c.sess.cancel()
		}
		err = errors.Join(err, c.sess.proc.forget(context.WithoutCancel(ctx), c.sess))
	}
	for id := range c.issued {
		ai.ReleaseExternalToolCall(id)
	}
	c.sess, c.inTurn = nil, false
	c.known, c.issued, c.required = map[string]bool{}, map[string]string{}, nil
	return err
}
