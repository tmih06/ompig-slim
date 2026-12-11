package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type eventKind int

const (
	eventText eventKind = iota
	eventThought
	eventTool
	eventDone
)

// sessionEvent is what a prompt turn produces, in wire order. Tool progress is
// not an event: it updates the tool's track, which its executor watches.
type sessionEvent struct {
	kind   eventKind
	text   string
	toolID string
	result promptResponse
	err    error
}

// toolTrack is the latest known state of one harness tool call.
type toolTrack struct {
	id, title, kind, status string
	rawInput, rawOutput     json.RawMessage
	locations               []toolLocation
	content                 []toolCallContent
	version                 int
}

func (t *toolTrack) settled() bool { return t.status == statusCompleted || t.status == statusFailed }

// errOperationAborted reports a harness tool whose wait the user cancelled.
var errOperationAborted = errors.New("operation aborted")

// turnUsage accumulates what a harness reports about one prompt turn.
type turnUsage struct {
	used, size            int
	costStart, cost       float64
	costKnown             bool
	metaInput, metaOutput int
}

// session is one ACP session on a process.
type session struct {
	proc   *process
	id     string
	events *queue[sessionEvent]

	mu       sync.Mutex
	options  []configOption
	models   *modelState
	tracks   map[string]*toolTrack
	turnOver bool
	usage    turnUsage
	changed  chan struct{}
}

func newSession(p *process, response newSessionResponse) *session {
	return &session{proc: p, id: response.SessionID, events: newQueue[sessionEvent](), options: response.ConfigOptions, models: response.Models, tracks: map[string]*toolTrack{}, changed: make(chan struct{})}
}

func (s *session) broadcastLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// apply folds one session/update into the session. It runs on the read loop.
func (s *session) apply(update sessionUpdate) {
	switch update.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk":
		var block contentBlock
		if json.Unmarshal(update.Content, &block) != nil || block.Type != contentText || block.Text == "" {
			return
		}
		kind := eventText
		if update.SessionUpdate == "agent_thought_chunk" {
			kind = eventThought
		}
		s.events.push(sessionEvent{kind: kind, text: block.Text})
	case "tool_call", "tool_call_update":
		if update.ToolCallID == "" {
			return
		}
		s.mu.Lock()
		track, known := s.tracks[update.ToolCallID]
		if !known {
			track = &toolTrack{id: update.ToolCallID, status: statusPending}
			s.tracks[update.ToolCallID] = track
		}
		mergeTrack(track, update)
		s.broadcastLocked()
		s.mu.Unlock()
		if !known {
			s.events.push(sessionEvent{kind: eventTool, toolID: update.ToolCallID})
		}
	case "usage_update":
		s.mu.Lock()
		if update.Used != nil {
			s.usage.used = *update.Used
		}
		if update.Size != nil {
			s.usage.size = *update.Size
		}
		if update.Cost != nil {
			s.usage.cost, s.usage.costKnown = update.Cost.Amount, true
		}
		s.usage.addMeta(update.Meta)
		s.mu.Unlock()
	case "config_option_update":
		if update.ConfigOptions != nil {
			s.mu.Lock()
			s.options = update.ConfigOptions
			s.mu.Unlock()
		}
	}
}

// addMeta reads Devin's per-request token counts. Each request is reported for
// the root agent and once more tagged with its sub-agent context.
func (u *turnUsage) addMeta(meta map[string]json.RawMessage) {
	if meta == nil {
		return
	}
	if _, nested := meta["cognition.ai/subagent_context"]; nested {
		return
	}
	var input, output int
	if json.Unmarshal(meta["cognition.ai/inputTokens"], &input) == nil {
		u.metaInput += input
	}
	if json.Unmarshal(meta["cognition.ai/outputTokens"], &output) == nil {
		u.metaOutput += output
	}
}

func mergeTrack(track *toolTrack, update sessionUpdate) {
	track.version++
	if update.Title != nil && *update.Title != "" {
		track.title = *update.Title
	}
	if update.Kind != nil && *update.Kind != "" {
		track.kind = *update.Kind
	}
	if update.Status != nil && *update.Status != "" {
		track.status = *update.Status
	}
	if len(update.RawInput) > 0 && string(update.RawInput) != jsonNull {
		track.rawInput = update.RawInput
	}
	if len(update.RawOutput) > 0 && string(update.RawOutput) != jsonNull {
		track.rawOutput = update.RawOutput
	}
	if update.Locations != nil {
		track.locations = update.Locations
	}
	var content []toolCallContent
	if len(update.Content) > 0 && json.Unmarshal(update.Content, &content) == nil && content != nil {
		track.content = content
	}
}

func (s *session) configOptions() []configOption {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.options
}

func (s *session) modelState() *modelState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.models
}

func (s *session) setConfig(ctx context.Context, configID, value string) error {
	var response struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	request := struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}{s.id, configID, value}
	if err := s.proc.conn.call(ctx, "session/set_config_option", request, &response); err != nil {
		return err
	}
	if response.ConfigOptions != nil {
		s.mu.Lock()
		s.options = response.ConfigOptions
		s.mu.Unlock()
	}
	return nil
}

func (s *session) setModel(ctx context.Context, modelID string) error {
	request := struct {
		SessionID string `json:"sessionId"`
		ModelID   string `json:"modelId"`
	}{s.id, modelID}
	if err := s.proc.conn.call(ctx, "session/set_model", request, nil); err != nil {
		return err
	}
	s.mu.Lock()
	if s.models != nil {
		s.models.CurrentModelID = modelID
	}
	s.mu.Unlock()
	return nil
}

// prompt starts a turn. It returns at once; the turn's output arrives as
// events, ending with eventDone. The turn outlives the request that started
// it (it spans the agent loop's tool round trips), so it ignores ctx's
// cancellation; session/cancel stops it.
func (s *session) prompt(ctx context.Context, blocks []contentBlock) {
	s.mu.Lock()
	s.turnOver = false
	s.tracks = map[string]*toolTrack{}
	s.usage = turnUsage{used: s.usage.used, size: s.usage.size, cost: s.usage.cost, costStart: s.usage.cost, costKnown: s.usage.costKnown}
	s.mu.Unlock()
	p := s.proc
	turnCtx := context.WithoutCancel(ctx)
	request := struct {
		SessionID string         `json:"sessionId"`
		Prompt    []contentBlock `json:"prompt"`
	}{s.id, blocks}
	p.tasks.Add(1)
	p.turnMu.Lock()
	p.turns++
	p.turnMu.Unlock()
	go func() {
		defer p.tasks.Done()
		defer func() {
			p.turnMu.Lock()
			p.turns--
			if p.turns == 0 {
				p.turnsEmpty.Broadcast()
			}
			p.turnMu.Unlock()
		}()
		var response promptResponse
		err := p.conn.call(turnCtx, "session/prompt", request, &response)
		if errors.Is(err, errConnClosed) {
			select {
			case <-p.exited:
				err = fmt.Errorf("acp: session/prompt: %w", p.exitError())
			default:
			}
		}
		if err == nil {
			err = response.failure()
		}
		s.mu.Lock()
		s.turnOver = true
		s.broadcastLocked()
		s.mu.Unlock()
		s.events.push(sessionEvent{kind: eventDone, result: response, err: err})
	}()
}

// cancel asks the harness to stop the running turn; the turn still ends with
// eventDone (stop reason "cancelled"). An error means the agent can no longer
// be reached, which also ends the turn.
func (s *session) cancel() error {
	return s.proc.conn.notify("session/cancel", sessionRef{SessionID: s.id})
}

// awaitTools waits until each tool has meaningful input to display: the harness
// started it (permission granted, arguments complete) or reported output.
func (s *session) awaitTools(ctx context.Context, ids []string, limit time.Duration) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		s.mu.Lock()
		ready := s.turnOver
		if !ready {
			ready = true
			for _, id := range ids {
				if track := s.tracks[id]; track != nil && track.status == statusPending && len(track.content) == 0 {
					ready = false
				}
			}
		}
		changed := s.changed
		s.mu.Unlock()
		if ready {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-changed:
		}
	}
}

func (s *session) track(id string) toolTrack {
	s.mu.Lock()
	defer s.mu.Unlock()
	if track := s.tracks[id]; track != nil {
		return *track
	}
	return toolTrack{id: id}
}

// awaitTool follows one tool call until the harness settles it or its turn
// ends, reporting progress as it arrives.
func (s *session) awaitTool(ctx context.Context, id string, onUpdate func(toolTrack)) (toolTrack, error) {
	seen := -1
	for {
		s.mu.Lock()
		track := s.tracks[id]
		var snapshot toolTrack
		if track != nil {
			snapshot = *track
		} else {
			snapshot = toolTrack{id: id, status: statusFailed}
		}
		over := s.turnOver
		changed := s.changed
		s.mu.Unlock()
		if snapshot.settled() || over {
			return snapshot, nil
		}
		if snapshot.version != seen && onUpdate != nil {
			seen = snapshot.version
			onUpdate(snapshot)
		}
		select {
		case <-ctx.Done():
			return snapshot, errors.Join(errOperationAborted, s.cancel())
		case <-s.proc.unavailable:
			return snapshot, s.proc.exitError()
		case <-changed:
		}
	}
}

func (s *session) usageSnapshot() turnUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage
}

// queue is an unbounded FIFO with a blocking pop, so the read loop never
// blocks on a slow consumer.
type queue[T any] struct {
	mu    sync.Mutex
	items []T
	ready chan struct{}
}

func newQueue[T any]() *queue[T] { return &queue[T]{ready: make(chan struct{}, 1)} }

func (q *queue[T]) push(item T) {
	q.mu.Lock()
	q.items = append(q.items, item)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// pop returns the next item, waiting for one. Items queued before closed is
// signalled are still delivered.
func (q *queue[T]) pop(ctx context.Context, closed <-chan struct{}) (T, error) {
	for {
		if item, ok := q.popIf(func(T) bool { return true }); ok {
			return item, nil
		}
		select {
		case <-ctx.Done():
			var zero T
			return zero, fmt.Errorf("acp: waiting for the harness: %w", ctx.Err())
		case <-closed:
			if item, ok := q.popIf(func(T) bool { return true }); ok {
				return item, nil
			}
			var zero T
			return zero, errConnClosed
		case <-q.ready:
		}
	}
}

// popIf removes the head item when match accepts it, without waiting.
func (q *queue[T]) popIf(match func(T) bool) (T, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var zero T
	if len(q.items) == 0 || !match(q.items[0]) {
		return zero, false
	}
	item := q.items[0]
	q.items[0] = zero
	q.items = q.items[1:]
	return item, true
}

// trimmed is s cut to limit runes with a marker, for transcript text.
func trimmed(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n… (truncated)"
}
