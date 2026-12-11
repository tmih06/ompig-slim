package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain lets the test binary act as a scripted ACP agent, so the bridge is
// exercised over real stdio pipes and a real child process.
func TestMain(m *testing.M) {
	if os.Getenv("ACP_FAKE_GRANDCHILD") == "1" {
		if marker := os.Getenv("ACP_FAKE_ORPHAN_MARKER"); marker != "" {
			for {
				_ = os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339Nano)), 0o600)
				time.Sleep(50 * time.Millisecond)
			}
		}
		time.Sleep(time.Hour)
		os.Exit(0)
	}
	if os.Getenv("ACP_FAKE_AGENT") == "1" {
		runFakeAgent(os.Stdin, os.Stdout)
		os.Exit(0)
	}
	if mode := os.Getenv("ACP_FAKE_QUOTA"); mode != "" {
		runFakeQuotaCLI(mode, os.Args[1:], os.Stdin, os.Stdout)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeLaunch() launch {
	return launch{path: os.Args[0], env: []string{"ACP_FAKE_AGENT=1"}}
}

type fakeAgent struct {
	out            *json.Encoder
	mu             sync.Mutex
	next           int
	model          map[string]string
	thought        map[string]string
	cancel         map[string]chan struct{}
	replies        map[string]chan json.RawMessage
	cwds           map[string]string
	sessions       int
	prompts        []chan struct{}
	wedged         bool
	sessionFailure bool
}

// wedgeOnce reports whether this is the first wedged prompt the agent sees.
func (a *fakeAgent) wedgeOnce() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.wedged {
		return false
	}
	a.wedged = true
	return true
}

func runFakeAgent(in io.Reader, out io.Writer) {
	agent := &fakeAgent{out: json.NewEncoder(out), model: map[string]string{}, thought: map[string]string{}, cancel: map[string]chan struct{}{}, replies: map[string]chan json.RawMessage{}, cwds: map[string]string{}}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		if msg.Method == "" {
			agent.mu.Lock()
			ch := agent.replies[strings.Trim(string(msg.ID), "\"")]
			agent.mu.Unlock()
			if ch != nil {
				ch <- msg.Result
			}
			continue
		}
		agent.handle(msg)
	}
	for _, done := range agent.prompts {
		<-done
	}
}

// send writes one frame. The bridge closing the pipe is how a fake agent is
// told to exit.
func (a *fakeAgent) send(v any) {
	a.mu.Lock()
	err := a.out.Encode(v)
	a.mu.Unlock()
	if err != nil {
		os.Exit(0)
	}
}

func (a *fakeAgent) reply(id json.RawMessage, result any) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (a *fakeAgent) update(session string, update map[string]any) {
	a.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session, "update": update}})
}

func (a *fakeAgent) options(session string) []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": a.model[session], "options": []map[string]any{{"value": "m1", "name": "Model One"}, {"value": "m2", "name": "Model Two"}}},
		{"id": "effort", "name": "Effort", "category": "thought_level", "type": "select", "currentValue": a.thought[session], "options": []map[string]any{{"value": "low", "name": "Low"}, {"value": "high", "name": "High"}}},
	}
}

func (a *fakeAgent) handle(msg rpcMessage) {
	params := map[string]any{}
	if len(msg.Params) > 0 {
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			a.send(map[string]any{"jsonrpc": jsonrpcVersion, "id": msg.ID, "error": map[string]any{"code": rpcInvalidParams, "message": err.Error()}})
			return
		}
	}
	session, _ := params["sessionId"].(string)
	switch msg.Method {
	case "initialize":
		capabilities, _ := params["clientCapabilities"].(map[string]any)
		meta, _ := capabilities["_meta"].(map[string]any)
		jetbrains, _ := meta["jetbrains"].(map[string]any)
		air, _ := jetbrains["air"].(map[string]any)
		declared, _ := air["capabilities"].([]any)
		for _, capability := range declared {
			if capability == "sessionFailure" {
				a.sessionFailure = true
			}
		}
		a.reply(msg.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"promptCapabilities": map[string]any{"image": true}, "sessionCapabilities": map[string]any{"close": map[string]any{}}}})
	case "session/new":
		a.mu.Lock()
		a.sessions++
		id := fmt.Sprintf("s%d", a.sessions)
		a.model[id], a.thought[id], a.cancel[id] = "m1", "low", make(chan struct{})
		a.cwds[id], _ = params["cwd"].(string)
		a.mu.Unlock()
		a.reply(msg.ID, map[string]any{"sessionId": id, "configOptions": a.options(id)})
		a.update(id, map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 1000})
	case "session/set_config_option":
		value, _ := params["value"].(string)
		a.mu.Lock()
		if params["configId"] == "model" {
			a.model[session] = value
		} else {
			a.thought[session] = value
		}
		a.mu.Unlock()
		a.reply(msg.ID, map[string]any{"configOptions": a.options(session)})
	case "session/cancel":
		a.mu.Lock()
		if ch := a.cancel[session]; ch != nil {
			close(ch)
			a.cancel[session] = make(chan struct{})
		}
		a.mu.Unlock()
	case "session/close":
		a.reply(msg.ID, map[string]any{})
	case "session/prompt":
		a.mu.Lock()
		cancelled := a.cancel[session]
		a.mu.Unlock()
		done := make(chan struct{})
		a.prompts = append(a.prompts, done)
		go func() {
			a.prompt(msg.ID, session, params, cancelled)
			close(done)
			if os.Getenv("ACP_FAKE_EXIT_WITH_BACKLOG") == "1" || os.Getenv("ACP_FAKE_EXIT_WITHOUT_REPLY") == "1" {
				os.Exit(0)
			}
		}()
	default:
		a.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "unknown"}})
	}
}

// prompt scripts a turn by keyword: TOOL runs a permissioned tool, SLOW runs a
// tool until cancelled, anything else echoes the prompt with the session's
// selected model and thinking level.
func (a *fakeAgent) prompt(id json.RawMessage, session string, params map[string]any, cancelled chan struct{}) {
	texts := []string{}
	if blocks, ok := params["prompt"].([]any); ok {
		for _, block := range blocks {
			if text, ok := block.(map[string]any)["text"].(string); ok {
				texts = append(texts, text)
			}
		}
	}
	text := strings.Join(texts, "\n")
	switch {
	case strings.Contains(text, "STALLCALL") && a.wedgeOnce():
		// A tool-bearing turn that never answers cancellation. The first stream can
		// finish at the tool call while the harness turn itself remains wedged.
		a.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-stall", "title": "stall", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "stall"}})
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		<-timer.C
	case strings.Contains(text, "TOOLFAIL"):
		a.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": "echo hi", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "echo hi"}})
		a.mu.Lock()
		a.next++
		permissionID := fmt.Sprintf("perm-%d", a.next)
		reply := make(chan json.RawMessage, 1)
		a.replies[permissionID] = reply
		a.mu.Unlock()
		a.send(map[string]any{"jsonrpc": "2.0", "id": permissionID, "method": "session/request_permission", "params": map[string]any{"sessionId": session, "toolCall": map[string]any{"toolCallId": "call-1"}, "options": []map[string]any{{"optionId": "yes", "name": "Allow", "kind": "allow_once"}}}})
		<-reply
		a.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "hi"}}}})
		failure := map[string]any{"id": "turn-1:error", "revision": 1, "category": "limit", "severity": "error", "title": "Plan capacity is exhausted", "actions": []string{}}
		a.reply(id, map[string]any{"stopReason": "end_turn", "_meta": map[string]any{"jetbrains": map[string]any{"air": map[string]any{"version": 1, "sessionFailure": failure}}}})
	case strings.Contains(text, "TOOL"):
		a.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": "echo hi", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "echo hi"}})
		a.mu.Lock()
		a.next++
		permissionID := fmt.Sprintf("perm-%d", a.next)
		reply := make(chan json.RawMessage, 1)
		a.replies[permissionID] = reply
		a.mu.Unlock()
		a.send(map[string]any{"jsonrpc": "2.0", "id": permissionID, "method": "session/request_permission", "params": map[string]any{"sessionId": session, "toolCall": map[string]any{"toolCallId": "call-1"}, "options": []map[string]any{{"optionId": "no", "name": "Deny", "kind": "reject_once"}, {"optionId": "yes", "name": "Allow", "kind": "allow_once"}}}})
		var outcome struct {
			Outcome struct {
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		if err := json.Unmarshal(<-reply, &outcome); err != nil {
			outcome.Outcome.OptionID = "malformed reply: " + err.Error()
		}
		a.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "hi via " + outcome.Outcome.OptionID}}}})
		a.update(session, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "finished"}})
		a.update(session, map[string]any{"sessionUpdate": "usage_update", "used": 300, "size": 1000, "cost": map[string]any{"amount": 0.25, "currency": "USD"}})
		a.reply(id, map[string]any{"stopReason": "end_turn", "usage": map[string]any{"inputTokens": 10, "outputTokens": 5, "thoughtTokens": 2, "cachedReadTokens": 7}})
	case strings.Contains(text, "LIMITFAIL"):
		// claude-agent-acp's AIR sessionFailure extension reports a terminal
		// limit as successful end_turn transport with typed metadata, but only
		// after the client negotiates that capability.
		if !a.sessionFailure {
			a.reply(id, map[string]any{"stopReason": "end_turn"})
		} else {
			failure := map[string]any{"id": "turn-1:error", "revision": 1, "category": "limit", "severity": "error", "title": "Plan capacity is exhausted", "actions": []string{}}
			a.reply(id, map[string]any{"stopReason": "end_turn", "_meta": map[string]any{"jetbrains": map[string]any{"air": map[string]any{"version": 1, "sessionFailure": failure}}}})
		}
	case strings.Contains(text, "SLOW"):
		a.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-slow", "title": "sleep", "kind": "execute", "status": "in_progress", "rawInput": map[string]any{"command": "sleep 60"}})
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		select {
		case <-cancelled:
		case <-timer.C:
		}
		a.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-slow", "status": "failed"})
		a.reply(id, map[string]any{"stopReason": "cancelled"})
	case strings.Contains(text, "ORPHAN"):
		// A harness subprocess that inherits the protocol pipe, as a crashed or
		// wedged adapter's child can. It must not make process shutdown wait forever.
		child := exec.CommandContext(context.Background(), os.Args[0])
		child.Env = append(os.Environ(), "ACP_FAKE_GRANDCHILD=1")
		child.Stdout = os.Stdout
		if err := child.Start(); err == nil {
			if pidFile := os.Getenv("ACP_FAKE_ORPHAN_PID_FILE"); pidFile != "" {
				_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
			}
		}
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		<-timer.C
	case strings.Contains(text, "WEDGE") && a.wedgeOnce():
		// A turn that ignores session/cancel forever, like a harness stuck in a
		// subprocess it cannot interrupt. It never ends, so the process exits
		// with the prompt unanswered when the bridge kills it. Replays of the
		// same message do not wedge again: a re-run is not the same hang.
		a.update(session, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "wedging"}})
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		<-timer.C
	default:
		a.mu.Lock()
		label := fmt.Sprintf("[%s model=%s thought=%s cwd=%s]", session, a.model[session], a.thought[session], a.cwds[session])
		a.mu.Unlock()
		profile := ""
		if value := os.Getenv("CLAUDE_CONFIG_DIR"); value != "" {
			profile = " cfg=" + value
		}
		a.update(session, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
		a.update(session, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ECHO" + label + profile + ": " + text}})
		if os.Getenv("ACP_FAKE_EXIT_WITHOUT_REPLY") == "1" {
			if _, err := fmt.Fprintln(os.Stderr, "authentication failed: token expired"); err != nil {
				return
			}
			return
		}
		if os.Getenv("ACP_FAKE_EXIT_WITH_BACKLOG") == "1" {
			noise := strings.Repeat("{}\n", 1024)
			for range 32 {
				if _, err := fmt.Fprint(os.Stdout, noise); err != nil {
					return
				}
			}
		}
		a.reply(id, map[string]any{"stopReason": "end_turn"})
	}
}
