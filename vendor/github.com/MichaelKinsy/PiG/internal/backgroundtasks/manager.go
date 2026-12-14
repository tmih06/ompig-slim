package backgroundtasks

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

const (
	maxActiveTasks       = 16
	notificationDebounce = 40 * time.Millisecond
	previewHeadBytes     = 4096
	previewTailBytes     = 4096
)

type Status string

const (
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

type Host struct {
	Notify        func(text string)
	ParentRunning func() bool
	Subscribe     func(fn func(agent.AgentEvent)) func()
}

type ExecuteFunc func(ctx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error)

type task struct {
	id              string
	tool            string
	summary         string
	status          Status
	cancel          context.CancelFunc
	cancelRequested bool
	partial         agent.AgentToolResult
	result          agent.AgentToolResult
	err             error
	startedAt       time.Time
	finishedAt      time.Time
	consumed        bool
	announced       bool
}

type Snapshot struct {
	ID         string
	Tool       string
	Summary    string
	Status     Status
	Output     string
	StartedAt  time.Time
	FinishedAt time.Time
}

type Manager struct {
	host Host

	mu                sync.Mutex
	tasks             map[string]*task
	order             []string
	nextID            int
	closed            bool
	notificationQueue []string
	notificationTimer *time.Timer
	// notificationInFlight is the synchronous delivery of drained notifications.
	// It keeps quiescence waiting until the host has started the triggered turn;
	// otherwise print mode can observe no queue before that turn marks the Session busy.
	notificationInFlight int
	changed              chan struct{}
	detachEvents         func()
	wg                   sync.WaitGroup
}

func NewManager(host Host) *Manager {
	m := &Manager{host: host, tasks: map[string]*task{}, changed: make(chan struct{})}
	if host.Subscribe != nil {
		m.detachEvents = host.Subscribe(m.observeEvent)
	}
	return m
}

func (m *Manager) Start(ctx context.Context, tool, summary string, execute ExecuteFunc) (Snapshot, error) {
	if execute == nil {
		return Snapshot{}, errors.New("background task execute function is nil")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Snapshot{}, errors.New("background task manager is closed")
	}
	active := 0
	for _, existing := range m.tasks {
		if existing.status == StatusRunning {
			active++
		}
	}
	if active >= maxActiveTasks {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("too many active background tasks: %d", maxActiveTasks)
	}
	m.nextID++
	id := fmt.Sprintf("bg_%d", m.nextID)
	base := context.WithoutCancel(ctx)
	taskCtx, cancel := context.WithCancel(base)
	t := &task{id: id, tool: tool, summary: summary, status: StatusRunning, cancel: cancel, startedAt: time.Now()}
	m.tasks[id] = t
	m.order = append(m.order, id)
	snapshot := Snapshot{ID: id, Tool: tool, Summary: summary, Status: StatusRunning, StartedAt: t.startedAt}
	m.signalLocked()
	m.wg.Add(1)
	m.mu.Unlock()

	go m.run(t, taskCtx, execute)
	return snapshot, nil
}

func (m *Manager) run(t *task, ctx context.Context, execute ExecuteFunc) {
	defer m.wg.Done()
	defer t.cancel()
	result, err := execute(ctx, func(partial agent.AgentToolResult) {
		m.mu.Lock()
		t.partial = partial
		m.mu.Unlock()
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	t.finishedAt = time.Now()
	t.result = result
	t.err = err
	switch {
	case t.cancelRequested:
		t.status = StatusCancelled
	case err != nil || result.IsError:
		t.status = StatusFailed
	default:
		t.status = StatusCompleted
	}
	m.enqueueNotificationLocked(t)
	m.signalLocked()
}

func (m *Manager) observeEvent(event agent.AgentEvent) {
	switch e := event.(type) {
	case agent.TurnEndEvent:
		if e.Message.Assistant == nil || e.Message.Assistant.StopReason != "error" && e.Message.Assistant.StopReason != "aborted" {
			m.flushNotifications()
		}
	case agent.AgentEndEvent, agent.AgentSettledEvent:
		m.mu.Lock()
		if len(m.notificationQueue) > 0 && m.notificationTimer == nil && !m.closed {
			m.notificationTimer = time.AfterFunc(notificationDebounce, m.flushNotifications)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) enqueueNotificationLocked(t *task) {
	if t.consumed || t.announced || m.closed {
		return
	}
	m.notificationQueue = append(m.notificationQueue, t.id)
	if m.notificationTimer == nil && (m.host.ParentRunning == nil || !m.host.ParentRunning()) {
		m.notificationTimer = time.AfterFunc(notificationDebounce, m.flushNotifications)
	}
}

func (m *Manager) flushNotifications() {
	m.mu.Lock()
	if m.notificationTimer != nil {
		m.notificationTimer.Stop()
		m.notificationTimer = nil
	}
	if m.closed || len(m.notificationQueue) == 0 {
		m.mu.Unlock()
		return
	}
	ids := append([]string(nil), m.notificationQueue...)
	m.notificationQueue = nil
	m.notificationInFlight++
	var parts []string
	for _, id := range ids {
		t := m.tasks[id]
		if t == nil || t.consumed || t.announced {
			continue
		}
		t.announced = true
		parts = append(parts, notificationXML(m.snapshotOf(t)))
	}
	m.mu.Unlock()
	if len(parts) > 0 && m.host.Notify != nil {
		m.host.Notify(strings.Join(parts, "\n"))
	}
	m.mu.Lock()
	m.notificationInFlight--
	m.signalLocked()
	m.mu.Unlock()
}

func notificationXML(s Snapshot) string {
	output := clipHeadTail(strings.TrimSpace(s.Output), previewHeadBytes, previewTailBytes)
	if output == "" {
		output = "(no output)"
	}
	return "<background-task-notification>\n<task-id>" + notificationText(s.ID) + "</task-id>\n<tool>" + notificationText(s.Tool) + "</tool>\n<status>" + notificationText(string(s.Status)) + "</status>\n<summary>" + notificationText(s.Summary) + "</summary>\n<output>\n" + notificationText(output) + "\n</output>\nUse background_task with action=\"output\" for the exact stored output if needed.\n</background-task-notification>"
}

// notificationText makes arbitrary terminal output valid XML character data
// without letting its control bytes repaint the transcript. The exact output
// remains available through background_task output; only the notification
// preview is escaped this way.
func notificationText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return r
		case r == '\x1b':
			return '␛'
		case r < 0x20 || r == 0x7f:
			return '�'
		default:
			return r
		}
	}, s)
	return html.EscapeString(s)
}

func clipHeadTail(s string, head, tail int) string {
	if len(s) <= head+tail+80 {
		return s
	}
	for head > 0 && !utf8.ValidString(s[:head]) {
		head--
	}
	start := len(s) - tail
	for start < len(s) && !utf8.ValidString(s[start:]) {
		start++
	}
	omitted := start - head
	return s[:head] + fmt.Sprintf("\n\n[... %d bytes omitted ...]\n\n", omitted) + s[start:]
}

func (m *Manager) snapshotOf(t *task) Snapshot {
	output := t.partial.Text()
	finished := !t.finishedAt.IsZero()
	if finished {
		output = t.result.Text()
		if output == "" && t.err != nil {
			output = t.err.Error()
		}
	}
	return Snapshot{ID: t.id, Tool: t.tool, Summary: t.summary, Status: t.status, Output: output, StartedAt: t.startedAt, FinishedAt: t.finishedAt}
}

func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.order))
	for _, id := range m.order {
		if t := m.tasks[id]; t != nil {
			out = append(out, m.snapshotOf(t))
		}
	}
	return out
}

func (m *Manager) Output(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[id]
	if t == nil {
		return Snapshot{}, fmt.Errorf("background task not found: %s", id)
	}
	s := m.snapshotOf(t)
	if t.status != StatusRunning {
		t.consumed = true
		m.removeQueuedNotificationLocked(id)
		m.signalLocked()
	}
	return s, nil
}

func (m *Manager) removeQueuedNotificationLocked(id string) {
	for i, queued := range m.notificationQueue {
		if queued == id {
			m.notificationQueue = append(m.notificationQueue[:i], m.notificationQueue[i+1:]...)
			return
		}
	}
}

func (m *Manager) Cancel(id string) (Snapshot, error) {
	m.mu.Lock()
	t := m.tasks[id]
	if t == nil {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("background task not found: %s", id)
	}
	if t.status == StatusRunning {
		t.cancelRequested = true
		t.cancel()
	}
	s := m.snapshotOf(t)
	m.mu.Unlock()
	return s, nil
}

func (m *Manager) hasRunningLocked() bool {
	for _, t := range m.tasks {
		if t.status == StatusRunning {
			return true
		}
	}
	return false
}

// HasRunning reports whether any task is still executing.
func (m *Manager) HasRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasRunningLocked()
}

func (m *Manager) WorkOutstanding() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.notificationQueue) > 0 || m.notificationTimer != nil || m.notificationInFlight > 0 {
		return true
	}
	return m.hasRunningLocked()
}

func (m *Manager) WaitForQuiescence(ctx context.Context) error {
	for {
		m.mu.Lock()
		outstanding := len(m.notificationQueue) > 0 || m.notificationTimer != nil || m.notificationInFlight > 0 || m.hasRunningLocked()
		changed := m.changed
		m.mu.Unlock()
		if !outstanding {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (m *Manager) signalLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	if m.notificationTimer != nil {
		m.notificationTimer.Stop()
		m.notificationTimer = nil
	}
	for _, t := range m.tasks {
		if t.status == StatusRunning {
			t.cancelRequested = true
			t.cancel()
		}
	}
	m.signalLocked()
	m.mu.Unlock()
	if m.detachEvents != nil {
		m.detachEvents()
	}
	m.wg.Wait()
}

func TextResult(text string, isError bool) agent.AgentToolResult {
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}, IsError: isError}
}
