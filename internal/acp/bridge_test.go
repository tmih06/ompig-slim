package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

type testConversation struct {
	t        *testing.T
	bridge   *bridge
	model    *ai.Model
	session  string
	thinking ai.ThinkingLevel
}

func newTestConversation(t *testing.T) *testConversation {
	t.Helper()
	b := newBridge(harness{id: "fake", name: "Fake"}, fakeLaunch(), &rosterCache{})
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	models := roster{Models: []rosterModel{{ID: "m1"}, {ID: "m2"}}, Levels: map[string]string{"low": "low", "high": "high"}}.models("acp-fake")
	return &testConversation{t: t, bridge: b, model: models[0], session: "pi-session-1"}
}

func (c *testConversation) send(ctx context.Context, messages ...ai.Message) *ai.AssistantMessage {
	c.t.Helper()
	stream, err := c.bridge.stream(ctx, c.model, ai.NormalizeContext(ai.Context{Messages: messages}), ai.StreamOptions{SessionID: c.session, Thinking: c.thinking})
	if err != nil {
		c.t.Fatalf("stream: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	message, err := stream.ResultContext(waitCtx)
	if err != nil {
		c.t.Fatalf("result: %v", err)
	}
	return message
}

func user(text string, at int64) ai.UserMessage {
	return ai.UserMessage{Content: ai.UserText(text), Timestamp: at}
}

func textOf(message *ai.AssistantMessage) string {
	parts := []string{}
	for _, block := range message.Content {
		if text, ok := block.(ai.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "")
}

func TestHarnessToolCallsBecomeSettledPiToolCalls(t *testing.T) {
	c := newTestConversation(t)
	ask := user("please TOOL", 1)
	first := c.send(t.Context(), ask)
	if first.StopReason != ai.StopReasonToolUse || first.Provider != "acp-fake" || first.API != ai.APIACP {
		t.Fatalf("first response = %+v, want an acp-fake toolUse message", first)
	}
	call, ok := first.Content[len(first.Content)-1].(ai.ToolCall)
	if !ok || call.Name != "Bash" || call.Arguments["command"] != "echo hi" || !strings.HasPrefix(call.ID, "acp_fake_") {
		t.Fatalf("tool call = %+v, want Bash {command: echo hi} with a bridge ID", first.Content)
	}
	execute := ai.TakeExternalToolCall(call.ID)
	if execute == nil {
		t.Fatal("the bridge did not claim its tool call")
	}
	result, err := execute(t.Context(), nil)
	if err != nil || result.IsError || len(result.Content) != 1 || result.Content[0].(ai.TextContent).Text != "hi via yes" {
		t.Fatalf("tool result = %+v, %v; want the harness output after an allow_once grant", result, err)
	}
	toolResult := ai.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: result.Content, Timestamp: 3}
	final := c.send(t.Context(), ask, *first, toolResult)
	if final.StopReason != ai.StopReasonStop || textOf(final) != "finished" {
		t.Fatalf("final response = %q (%s), want the harness's closing text", textOf(final), final.StopReason)
	}
	usage := final.Usage
	if usage.Input != 10 || usage.Output != 7 || usage.CacheRead != 7 || usage.TotalTokens != 300 || usage.Cost.Total != 0.25 {
		t.Fatalf("usage = %+v, want the turn's reported tokens, context size and cost", usage)
	}
}

func TestOtherModelsTurnsReachTheHarnessOnce(t *testing.T) {
	c := newTestConversation(t)
	hello := user("hello", 1)
	first := c.send(t.Context(), hello)
	if !strings.Contains(textOf(first), "hello") {
		t.Fatalf("first reply = %q", textOf(first))
	}
	foreign := ai.AssistantMessage{Provider: "openai", Model: "gpt", Content: []ai.AssistantContentBlock{ai.TextContent{Text: "FOREIGN-ANSWER"}}, StopReason: ai.StopReasonStop, Timestamp: 5}
	reply := textOf(c.send(t.Context(), hello, *first, user("next question", 4), foreign, user("follow up", 6)))
	for _, want := range []string{"<conversation_history>", "next question", "FOREIGN-ANSWER", "follow up"} {
		if !strings.Contains(reply, want) {
			t.Errorf("harness prompt %q lacks %q", reply, want)
		}
	}
	if strings.Contains(reply, "hello") {
		t.Errorf("harness prompt %q repeats a message it already received", reply)
	}
}

func TestRequestSelectsModelAndThinkingLevel(t *testing.T) {
	c := newTestConversation(t)
	c.model = roster{Models: []rosterModel{{ID: "m1"}, {ID: "m2"}}, Levels: map[string]string{"low": "low", "high": "high"}}.models("acp-fake")[1]
	c.thinking = ai.ThinkingLevelHigh
	if reply := textOf(c.send(t.Context(), user("hi", 1))); !strings.Contains(reply, "[s1 model=m2 thought=high cwd=") {
		t.Fatalf("reply = %q, want model m2 at high thinking", reply)
	}
}

func TestSessionFailureRecordFailsTheTurnAsQuota(t *testing.T) {
	c := newTestConversation(t)
	reply := c.send(t.Context(), user("LIMITFAIL", 1))
	if reply.StopReason != ai.StopReasonError || !ai.IsAccountQuotaErrorMessage(reply.ErrorMessage) {
		t.Fatalf("reply = %+v, want a quota-classified harness failure", reply)
	}
}

func TestAbortingAHarnessToolCancelsItsTurn(t *testing.T) {
	c := newTestConversation(t)
	slow := user("SLOW please", 1)
	first := c.send(t.Context(), slow)
	call, ok := first.Content[len(first.Content)-1].(ai.ToolCall)
	if !ok {
		t.Fatalf("first response = %+v, want a tool call", first.Content)
	}
	execute := ai.TakeExternalToolCall(call.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := execute(ctx, nil); err == nil {
		t.Fatal("an aborted harness tool reported success")
	}
	aborted := ai.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "Operation aborted"}}, IsError: true, Timestamp: 2}
	if reply := textOf(c.send(t.Context(), slow, *first, aborted, user("after", 3))); !strings.Contains(reply, "after") {
		t.Fatalf("reply after abort = %q, want the harness to answer the new message", reply)
	}
}

func TestSteeringMessageInterruptsTheRunningTurn(t *testing.T) {
	c := newTestConversation(t)
	ask := user("please TOOL", 1)
	first := c.send(t.Context(), ask)
	call, ok := first.Content[len(first.Content)-1].(ai.ToolCall)
	if !ok {
		t.Fatalf("first response = %+v, want a tool call", first.Content)
	}
	result, err := ai.TakeExternalToolCall(call.ID)(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	toolResult := ai.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: result.Content, Timestamp: 3}
	reply := textOf(c.send(t.Context(), ask, *first, toolResult, user("change of plan", 4)))
	if !strings.Contains(reply, "[s1 ") || !strings.Contains(reply, "change of plan") || strings.Contains(reply, "finished") {
		t.Fatalf("reply = %q, want the same harness session answering the steering message", reply)
	}
}

func TestWedgedTurnAbandonsItsHarnessSession(t *testing.T) {
	c := newTestConversation(t)
	c.bridge.interruptTimeout = 200 * time.Millisecond
	wedged := user("please WEDGE", 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := c.bridge.stream(ctx, c.model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{wedged}}), ai.StreamOptions{SessionID: c.session})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	// The harness turn wedges (a subprocess it cannot interrupt). Cancelling
	// the request must not leave the session behind: every later prompt would
	// queue behind the wedged turn and never be answered. Wait until the turn
	// is actually wedged before cancelling so slow subprocess startup cannot
	// abort before WEDGE runs and leave the replay to wedge instead.
	waitCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	sawWedging := false
	for event := range stream.Events(waitCtx) {
		if delta, ok := event.(ai.TextDeltaEvent); ok && delta.Delta == "wedging" {
			sawWedging = true
			cancel()
		}
	}
	if !sawWedging {
		t.Fatal("wedged turn never started")
	}
	if _, err := stream.ResultContext(waitCtx); err != nil {
		t.Fatalf("cancelled wedged turn never settled: %v", err)
	}
	reply := textOf(c.send(t.Context(), wedged, user("after the wedge", 2)))
	if !strings.Contains(reply, "[s2 ") || !strings.Contains(reply, "after the wedge") {
		t.Fatalf("reply = %q, want a fresh harness session answering after the wedged turn was abandoned", reply)
	}
}

func TestDivergedTranscriptRestartsTheHarnessSession(t *testing.T) {
	c := newTestConversation(t)
	original := user("original", 1)
	first := c.send(t.Context(), original)
	summary := user("SUMMARY of earlier work", 10)
	reply := textOf(c.send(t.Context(), summary, user("continue", 11)))
	if !strings.Contains(reply, "[s2 ") || !strings.Contains(reply, "SUMMARY") || strings.Contains(reply, "original") {
		t.Fatalf("reply = %q, want a new harness session seeded from the compacted transcript (first %q)", reply, textOf(first))
	}
}

func TestOneShotRequestsUseAThrowawaySession(t *testing.T) {
	c := newTestConversation(t)
	c.session = ""
	system := ai.SystemMessage{Content: ai.SystemText("Summarize precisely."), Timestamp: 0}
	reply := textOf(c.send(t.Context(), system, user("conversation text", 1)))
	if !strings.Contains(reply, "Summarize precisely.") || !strings.Contains(reply, "conversation text") {
		t.Fatalf("one-shot reply = %q, want the instructions and the request", reply)
	}
}
func TestHarnessSessionUsesTheOwningSessionWorkingDirectory(t *testing.T) {
	c := newTestConversation(t)
	work := filepath.Join(t.TempDir(), "isolated work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	stream, err := c.bridge.stream(t.Context(), c.model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("where", 1)}}), ai.StreamOptions{SessionID: c.session, WorkingDir: work})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := stream.ResultContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(reply), "cwd="+filepath.Clean(work)) {
		t.Fatalf("reply = %q, want ACP session cwd %q", textOf(reply), work)
	}
}

func TestOneShotFlagOverridesRoutingSessionID(t *testing.T) {
	c := newTestConversation(t)
	send := func() string {
		stream, err := c.bridge.stream(t.Context(), c.model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("summary", 1)}}), ai.StreamOptions{SessionID: c.session, OneShot: true})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := stream.ResultContext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return textOf(reply)
	}
	first, second := send(), send()
	if !strings.Contains(first, "[s1 ") || !strings.Contains(second, "[s2 ") {
		t.Fatalf("one-shot replies %q then %q continued a harness session", first, second)
	}
}

func TestOneShotFailureAfterHarnessToolIsReplayUnsafe(t *testing.T) {
	c := newTestConversation(t)
	stream, err := c.bridge.stream(t.Context(), c.model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("please TOOLFAIL", 1)}}), ai.StreamOptions{SessionID: c.session, OneShot: true})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := stream.ResultContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if reply.StopReason != ai.StopReasonError || !reply.ReplayUnsafe {
		t.Fatalf("one-shot failure = %+v, want replay-unsafe terminal error", reply)
	}
}

func TestContinuationFailureAfterHarnessToolIsReplayUnsafe(t *testing.T) {
	c := newTestConversation(t)
	ask := user("please TOOLFAIL", 1)
	first := c.send(t.Context(), ask)
	call, ok := first.Content[len(first.Content)-1].(ai.ToolCall)
	if !ok {
		t.Fatalf("first response = %+v, want a tool call", first.Content)
	}
	result, err := ai.TakeExternalToolCall(call.ID)(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	toolResult := ai.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: result.Content, Timestamp: 3}
	second := c.send(t.Context(), ask, *first, toolResult)
	if second.StopReason != ai.StopReasonError || !second.ReplayUnsafe {
		t.Fatalf("continuation failure = %+v, want replay-unsafe terminal error", second)
	}
}

func TestSteeringAfterAWedgedToolTurnReplaysTheWholeTranscript(t *testing.T) {
	c := newTestConversation(t)
	c.bridge.interruptTimeout = 200 * time.Millisecond
	ask := user("please STALLCALL", 1)
	first := c.send(t.Context(), ask)
	if first.StopReason != ai.StopReasonToolUse {
		t.Fatalf("first response = %+v, want the stalled tool call", first)
	}
	reply := textOf(c.send(t.Context(), ask, *first, user("steer after the wedge", 3)))
	if !strings.Contains(reply, "[s2 ") || !strings.Contains(reply, "STALLCALL") || !strings.Contains(reply, "steer after the wedge") {
		t.Fatalf("reply = %q, want the replacement harness session seeded with the full transcript", reply)
	}
}

func TestRoutedAccountsUseSeparateHarnessProcesses(t *testing.T) {
	c := newTestConversation(t)
	c.bridge.spec.id = harnessClaude
	c.session = ""
	send := func(key, dir string) string {
		t.Helper()
		stream, err := c.bridge.stream(t.Context(), c.model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("hello", 1)}}), ai.StreamOptions{Env: testAccountEnv(c.bridge, key, dir)})
		if err != nil {
			t.Fatalf("stream: %v", err)
		}
		waitCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		message, err := stream.ResultContext(waitCtx)
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		return textOf(message)
	}
	first := send("acct-a", "/profiles/a")
	second := send("acct-a", "/profiles/a")
	third := send("acct-b", "/profiles/b")
	if !strings.Contains(first, "cfg=/profiles/a") || !strings.Contains(second, "cfg=/profiles/a") || !strings.Contains(third, "cfg=/profiles/b") {
		t.Fatalf("profile replies = %q / %q / %q", first, second, third)
	}
	c.bridge.mu.Lock()
	processes := len(c.bridge.procs)
	c.bridge.mu.Unlock()
	if processes != 2 {
		t.Fatalf("harness processes = %d, want one per routed account", processes)
	}
}

func TestHarnessExitDrainsFinalReply(t *testing.T) {
	spec := fakeLaunch()
	spec.env = append(spec.env, "ACP_FAKE_EXIT_WITH_BACKLOG=1")
	b := newBridge(harness{id: "fake", name: "Fake"}, spec, &rosterCache{})
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	model := roster{Models: []rosterModel{{ID: "m1"}}}.models("acp-fake")[0]
	stream, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("final answer", 1)}}), ai.StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	reply, err := stream.ResultContext(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if reply.StopReason != ai.StopReasonStop || !strings.Contains(textOf(reply), "final answer") {
		t.Fatalf("final reply after harness exit = %+v", reply)
	}
}

func TestCloseAfterHarnessExitIsIdempotent(t *testing.T) {
	spec := fakeLaunch()
	spec.env = append(spec.env, "ACP_FAKE_EXIT_WITH_BACKLOG=1")
	b := newBridge(harness{id: "fake", name: "Fake"}, spec, &rosterCache{})
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	model := roster{Models: []rosterModel{{ID: "m1"}}}.models("acp-fake")[0]
	stream, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("final answer", 1)}}), ai.StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := stream.ResultContext(waitCtx); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("first close after harness exit: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("second close after harness exit: %v", err)
	}
}

func TestHarnessExitWithoutReplyReportsStderr(t *testing.T) {
	spec := fakeLaunch()
	spec.env = append(spec.env, "ACP_FAKE_EXIT_WITHOUT_REPLY=1")
	b := newBridge(harness{id: "fake", name: "Fake"}, spec, &rosterCache{})
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	model := roster{Models: []rosterModel{{ID: "m1"}}}.models("acp-fake")[0]
	stream, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("auth failing prompt", 1)}}), ai.StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	reply, err := stream.ResultContext(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if reply.StopReason != ai.StopReasonError || !strings.Contains(reply.ErrorMessage, "authentication failed: token expired") {
		t.Fatalf("harness exit error = %+v", reply)
	}
	if block := ai.AccountFailureBlock("acp-fake", "m1", reply.ErrorMessage, 0, nil); block == nil || block.Scope != "auth" {
		t.Fatalf("harness exit error did not earn an auth block: %+v", block)
	}
}

func TestCloseDoesNotWaitOnAGrandchildHoldingStdout(t *testing.T) {
	b, pidFile, marker := startOrphanHarness(t)
	done := make(chan error, 1)
	go func() { done <- b.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("closing a harness waited on a grandchild holding its stdout pipe")
	}
	assertOrphanHeartbeatStopped(t, marker)
	cleanupOrphan(pidFile)
}

func startOrphanHarness(t *testing.T) (*bridge, string, string) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	marker := filepath.Join(dir, "heartbeat")
	spec := fakeLaunch()
	spec.env = append(spec.env, "ACP_FAKE_ORPHAN_PID_FILE="+pidFile, "ACP_FAKE_ORPHAN_MARKER="+marker)
	b := newBridge(harness{id: "fake", name: "Fake"}, spec, &rosterCache{})
	model := roster{Models: []rosterModel{{ID: "m1"}}}.models("acp-fake")[0]
	if _, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("ORPHAN", 1)}}), ai.StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, pidFile, "fake harness never started its pipe-holding grandchild")
	waitForFile(t, marker, "pipe-holding grandchild never wrote a heartbeat")
	return b, pidFile, marker
}

func waitForFile(t *testing.T, path, failure string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertOrphanHeartbeatStopped(t *testing.T, marker string) {
	t.Helper()
	before, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	after, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("harness grandchild kept running after the harness closed")
	}
}

func cleanupOrphan(pidFile string) {
	if data, err := os.ReadFile(pidFile); err == nil {
		if pid, err := strconv.Atoi(string(data)); err == nil {
			if process, err := os.FindProcess(pid); err == nil {
				_ = process.Kill()
			}
		}
	}
}

func TestCredentialCleanupStopsHarnessProcess(t *testing.T) {
	agentDir := t.TempDir()
	b := newBridge(harness{id: harnessClaude, name: "Claude Code"}, fakeLaunch(), &rosterCache{path: filepath.Join(agentDir, rosterCacheName)})
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	accountKey := "account-cleanup"
	profile := profileForAccount(profileRoot(agentDir), harnessClaude, accountKey)
	writeFixtureFile(t, filepath.Join(profile.dir, ".credentials.json"), `{"fixture":"token"}`)
	model := roster{Models: []rosterModel{{ID: "m1"}}}.models(ai.ACPProviderPrefix + harnessClaude)[0]
	stream, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("hello", 1)}}), ai.StreamOptions{Env: testAccountEnv(b, accountKey, profile.dir)})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
	defer cancel()
	first, err := stream.ResultContext(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(first), "[s1 ") {
		t.Fatalf("first harness reply = %q, want its first session", textOf(first))
	}
	credential := ai.Credential{
		Type:      ai.CredentialOAuth,
		AccountID: accountKey,
		Extra: map[string]json.RawMessage{
			credentialHarnessKey: jsonClaim(harnessClaude),
			credentialProfileKey: jsonClaim(filepath.ToSlash(profile.rel)),
			"acpAccountKey":      jsonClaim(accountKey),
		},
	}
	manager := &Manager{cache: b.cache, bridges: []*bridge{b}}
	registerArtifactHandlers(manager)
	if err := ai.CleanupCredentialArtifacts(t.Context(), agentDir, ai.ACPProviderPrefix+harnessClaude, credential); err != nil {
		t.Fatal(err)
	}
	secondStream, err := b.stream(t.Context(), model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{user("again", 2)}}), ai.StreamOptions{Env: testAccountEnv(b, accountKey, profile.dir)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := secondStream.ResultContext(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOf(second), "[s1 ") {
		t.Fatalf("cleanup did not restart the harness process: %q", textOf(second))
	}
	if _, err := os.Stat(profile.dir); !os.IsNotExist(err) {
		t.Fatalf("profile survived cleanup: %v", err)
	}
}
