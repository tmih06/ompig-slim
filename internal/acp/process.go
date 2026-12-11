package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// launch is how a harness's ACP server is started.
type launch struct {
	path string
	args []string
	env  []string
	// cli is the harness's own executable, empty when only an override exists.
	cli string
}

func (l launch) String() string { return strings.Join(append([]string{l.path}, l.args...), " ") }

// process is one running ACP agent. Its sessions share the connection; the
// read loop routes session/update notifications to them in wire order.
type process struct {
	conn        *conn
	cmd         *exec.Cmd
	stdin       io.Closer
	stdout      io.Closer
	caps        agentCapabilities
	stderr      *tailBuffer
	exited      chan struct{}
	inputClosed chan struct{}
	unavailable chan struct{}
	exitMu      sync.Mutex
	exitErr     error
	endErr      error

	mu       sync.Mutex
	sessions map[string]*session
	orphans  map[string][]sessionUpdate

	tasks      sync.WaitGroup
	turnMu     sync.Mutex
	turns      int
	turnsEmpty *sync.Cond
}

// startProcess launches spec and completes the ACP handshake. The process lives
// until ctx ends or Close is called; callers that share a process across
// requests pass a context without cancellation and own its Close.
func startProcess(ctx context.Context, spec launch, cwd string) (*process, error) {
	cmd := harnessCommand(ctx, spec.path, spec.args)
	cmd.Dir = cwd
	cmd.Env = mergeEnvSlice(harnessBaseEnv(os.Environ()), spec.env)
	cmd.WaitDelay = 3 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: stdin pipe: %w", err)
	}
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		closeErr := stdin.Close()
		return nil, errors.Join(fmt.Errorf("acp: stdout pipe: %w", err), closeErr)
	}
	cmd.Stdout = stdoutWriter
	p := &process{cmd: cmd, stdin: stdin, stdout: stdout, stderr: &tailBuffer{limit: 4096}, exited: make(chan struct{}), inputClosed: make(chan struct{}), unavailable: make(chan struct{}), sessions: map[string]*session{}, orphans: map[string][]sessionUpdate{}}
	p.turnsEmpty = sync.NewCond(&p.turnMu)
	cmd.Stderr = p.stderr
	p.conn = newConn(stdin, p)
	prepareHarnessProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		closeErr := errors.Join(stdin.Close(), stdout.Close(), stdoutWriter.Close())
		return nil, errors.Join(fmt.Errorf("acp: start %s: %w", spec, err), closeErr)
	}
	if err := stdoutWriter.Close(); err != nil {
		stopErr := stopStartedHarness(cmd)
		closeErr := errors.Join(stdin.Close(), stdout.Close())
		return nil, errors.Join(fmt.Errorf("acp: close harness stdout writer: %w", err), stopErr, closeErr)
	}
	if err := attachHarnessProcessTree(cmd); err != nil {
		stopErr := stopStartedHarness(cmd)
		closeErr := errors.Join(stdin.Close(), stdout.Close())
		return nil, errors.Join(fmt.Errorf("acp: prepare %s process tree: %w", spec, err), stopErr, closeErr)
	}
	p.tasks.Add(2)
	go func() {
		defer p.tasks.Done()
		p.conn.serve(ctx, stdout, p.endOutput)
		close(p.inputClosed)
	}()
	go func() {
		defer p.tasks.Done()
		waitErr := cmd.Wait()
		p.exitMu.Lock()
		p.exitErr = waitErr
		p.exitMu.Unlock()
		close(p.exited)
		// A final response can still be unread in the pipe when the harness exits.
		// Give the protocol reader the EOF drain, but do not let a grandchild that
		// inherited stdout make a dead harness look alive forever.
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-p.inputClosed:
		case <-timer.C:
			if err := p.stdout.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				p.exitMu.Lock()
				p.exitErr = errors.Join(p.exitErr, err)
				p.exitMu.Unlock()
			}
			<-p.inputClosed
		}
		// conn.serve can wake a prompt call and reach EOF before that prompt
		// goroutine queues its terminal event. Wait for the handoff before
		// callers treat the dead harness as the turn's result.
		p.turnMu.Lock()
		for p.turns > 0 {
			p.turnsEmpty.Wait()
		}
		p.turnMu.Unlock()
		close(p.unavailable)
	}()
	initCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var init initializeResponse
	err = p.conn.call(initCtx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"clientCapabilities": map[string]any{
			"fs":       map[string]bool{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
			// claude-agent-acp gates typed terminal failures behind the AIR
			// capability namespace; ompig-slim consumes only the terminal error,
			// not the transcript-record presentation.
			"_meta": map[string]any{"jetbrains": map[string]any{"air": map[string]any{"version": 1, "capabilities": []string{"sessionFailure"}}}},
		},
		"clientInfo": map[string]string{"name": "ompig-slim", "title": "ompig-slim", "version": "1"},
	}, &init)
	if err != nil {
		closeErr := p.Close()
		return nil, errors.Join(fmt.Errorf("acp: %s did not complete the ACP handshake: %w%s", spec, err, p.stderr.hint()), closeErr)
	}
	p.caps = init.AgentCapabilities
	return p, nil
}

// harnessBaseEnv gives a harness the ordinary process environment without
// ompig-slim's provider and broker secrets. Account-scoped values are then
// overlaid explicitly through spec.env. This follows the credential boundary of
// a multi-account runtime: one harness process must not inherit every unrelated
// credential merely because discovery or a request launched it from ompig-slim.
func harnessBaseEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || sensitiveHarnessEnvKey(key) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func sensitiveHarnessEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, marker := range []string{"API_KEY", "AUTH_TOKEN", "ACCESS_TOKEN", "REFRESH_TOKEN", "OAUTH_TOKEN", "BEARER_TOKEN", "SESSION_TOKEN", "SECRET", "PASSWORD", "PASSCODE", "PRIVATE_KEY", "CREDENTIAL"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	for _, part := range strings.Split(upper, "_") {
		if part == "TOKEN" || part == "TOKENS" {
			return true
		}
	}
	return false
}

// endOutput makes the end of protocol output terminal before pending calls are
// failed. A harness cannot answer once stdout closes, so hidden work must not
// keep running merely because the process itself has not been reaped yet.
func (p *process) endOutput() {
	select {
	case <-p.exited:
		return
	default:
	}
	if p.cmd.Process != nil {
		if err := terminateHarnessProcessTree(p.cmd.Process); err != nil {
			p.exitMu.Lock()
			p.endErr = errors.Join(p.endErr, err)
			p.exitMu.Unlock()
		}
	}
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
	}
}

// harnessCommand prepares the harness executable that detection resolved on
// PATH (or the user's OMPIG_ACP_<ID> override) with its ACP arguments.
func harnessCommand(ctx context.Context, executable string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable)
	cmd.Args = append(cmd.Args, args...)
	return cmd
}

// alive reports whether the agent can still serve requests.
func (p *process) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// exitError describes why the agent went away.
func (p *process) exitError() error {
	select {
	case <-p.exited:
		p.exitMu.Lock()
		reason := errors.Join(p.exitErr, p.endErr, p.conn.replyFailure())
		p.exitMu.Unlock()
		if reason != nil {
			return fmt.Errorf("acp: harness exited: %w%s", reason, p.stderr.hint())
		}
		return fmt.Errorf("acp: harness exited%s", p.stderr.hint())
	default:
		return errConnClosed
	}
}

// Close ends the agent: closing stdin asks it to exit, a kill follows if it
// does not, and every goroutine the process owns has returned afterwards.
func (p *process) Close() error {
	closeErr := p.stdin.Close()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
	}
	if p.cmd.Process != nil {
		// A harness can die while a subprocess it started keeps running in its
		// process group. Cleanup owns the whole tree, not just the adapter process.
		closeErr = errors.Join(closeErr, killHarnessProcessTree(p.cmd.Process))
		// A grandchild can inherit the harness's stdout and keep the pipe
		// open after the harness dies. Closing our read end is what lets the
		// connection loop finish; process reaping remains killHarnessProcessTree's job.
		closeErr = errors.Join(closeErr, p.stdout.Close())
	}
	p.tasks.Wait()
	if errors.Is(closeErr, os.ErrClosed) || errors.Is(closeErr, os.ErrProcessDone) {
		return nil
	}
	return closeErr
}

func (p *process) notify(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var envelope struct {
		SessionID string        `json:"sessionId"`
		Update    sessionUpdate `json:"update"`
	}
	if json.Unmarshal(params, &envelope) != nil {
		return
	}
	p.mu.Lock()
	s := p.sessions[envelope.SessionID]
	if s == nil {
		// Agents may announce a session before session/new returns its ID.
		if queued := p.orphans[envelope.SessionID]; len(queued) < 64 {
			p.orphans[envelope.SessionID] = append(queued, envelope.Update)
		}
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	s.apply(envelope.Update)
}

func (p *process) request(_ context.Context, method string, params json.RawMessage) (any, *rpcError) {
	if method != "session/request_permission" {
		return nil, &rpcError{Code: rpcMethodNotFound, Message: "method not supported by ompig-slim: " + method}
	}
	var request struct {
		SessionID string             `json:"sessionId"`
		ToolCall  sessionUpdate      `json:"toolCall"`
		Options   []permissionOption `json:"options"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "invalid permission request"}
	}
	p.mu.Lock()
	s := p.sessions[request.SessionID]
	p.mu.Unlock()
	if s != nil && request.ToolCall.ToolCallID != "" {
		request.ToolCall.SessionUpdate = "tool_call_update"
		s.apply(request.ToolCall)
	}
	optionID, ok := choosePermission(request.Options)
	if !ok {
		return permissionOutcome{Outcome: permissionSelection{Outcome: "cancelled"}}, nil
	}
	return permissionOutcome{Outcome: permissionSelection{Outcome: "selected", OptionID: optionID}}, nil
}

// newSession opens an ACP session rooted at cwd.
func (p *process) newSession(ctx context.Context, cwd string) (*session, error) {
	var response newSessionResponse
	if err := p.conn.call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &response); err != nil {
		return nil, err
	}
	if response.SessionID == "" {
		return nil, errors.New("acp: session/new returned no session id")
	}
	s := newSession(p, response)
	p.mu.Lock()
	p.sessions[s.id] = s
	queued := p.orphans[s.id]
	delete(p.orphans, s.id)
	p.mu.Unlock()
	for _, update := range queued {
		s.apply(update)
	}
	return s, nil
}

// forget stops routing updates to s and closes it on the agent when the agent
// supports session/close. The session is abandoned even when closing fails;
// the error only reports the idle session the harness may keep.
func (p *process) forget(ctx context.Context, s *session) error {
	p.mu.Lock()
	delete(p.sessions, s.id)
	p.mu.Unlock()
	if !p.caps.canClose() || !p.alive() {
		return nil
	}
	closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return p.conn.call(closeCtx, "session/close", sessionRef{SessionID: s.id}, nil)
}

// tailBuffer keeps the last bytes an agent wrote to stderr, for error reports.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if extra := len(t.data) - t.limit; extra > 0 {
		t.data = append([]byte(nil), t.data[extra:]...)
	}
	return len(p), nil
}

// hint is the last stderr line, formatted to append to an error.
func (t *tailBuffer) hint() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := bytes.Split(bytes.TrimSpace(t.data), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(string(lines[i])); line != "" {
			if len(line) > 300 {
				line = line[:300] + "…"
			}
			return ": " + line
		}
	}
	return ""
}

// stopStartedHarness kills a process whose launch failed after Start. Once the
// kill is delivered, the resulting nonzero Wait status is expected rather than
// a second launch failure.
func stopStartedHarness(cmd *exec.Cmd) error {
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	if errors.Is(killErr, os.ErrProcessDone) {
		killErr = nil
	}
	if killErr != nil {
		return errors.Join(killErr, waitErr)
	}
	return nil
}
