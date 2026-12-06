package loopguard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	_ "github.com/MichaelKinsy/PiG/ai/all"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

func TestVerifyTrackerTracksCodeEditsAndClearsOnBash(t *testing.T) {
	var v verifyTracker
	settle := &extension.AgentBeforeSettleEvent{
		Type:          "agent_before_settle",
		BoundaryState: extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
	}

	// Non-shell edit-only sessions (even multi-turn ones like tool-recovery
	// fixtures or --tools read,edit,write runs) must settle without a shell nudge.
	v.observe(completedTurn("write", map[string]any{"path": "README.md"}, false))
	v.observe(completedTurn("write", map[string]any{"path": "app.py"}, false))
	v.observe(completedTurn("edit", map[string]any{"path": "app.py"}, false))
	v.observe(completedTurn("edit", map[string]any{"path": "app.py"}, false))
	if _, ok := v.beforeSettle(settle); ok {
		t.Fatal("multi-turn edit session with no shell history should not trigger shell nudge")
	}

	// Once a session uses a shell command, subsequent unverified code edits
	// trigger one nudge, then allow settlement if the model stops again.
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, true))
	v.observe(completedTurn("edit", map[string]any{"path": "app.py"}, false))
	res, ok := v.beforeSettle(settle)
	if !ok || res.Continue == nil || !*res.Continue || res.Entries == nil || len(*res.Entries) != 1 {
		t.Fatalf("expected continue nudge, got ok=%v res=%#v", ok, res)
	}
	content, ok := (*res.Entries)[0].Content.(string)
	if !ok || !strings.Contains(content, "app.py") {
		t.Fatalf("reminder missing edited path: %#v", (*res.Entries)[0].Content)
	}
	if _, ok := v.beforeSettle(settle); ok {
		t.Fatal("same unverified batch should not nudge twice")
	}

	// Failing bash must NOT clear unverified edits.
	v.observe(completedTurn("write", map[string]any{"path": "other.py"}, false))
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, true))
	if _, ok := v.beforeSettle(settle); !ok {
		t.Fatal("failed bash should not clear unverified edits")
	}

	// Successful bash clears unverified state.
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, false))
	if _, ok := v.beforeSettle(settle); ok {
		t.Fatal("successful bash should clear unverified edits")
	}
}

func TestVerifyTrackerNudgesAfterFailingShellEvenOnTwoTurns(t *testing.T) {
	var v verifyTracker
	settle := &extension.AgentBeforeSettleEvent{
		Type:          "agent_before_settle",
		BoundaryState: extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
	}
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, true))
	v.observe(completedTurn("edit", map[string]any{"path": "fix.py"}, false))
	if _, ok := v.beforeSettle(settle); !ok {
		t.Fatal("edit after prior shell run should nudge even with < 3 tool turns")
	}
}

func TestVerifyTrackerSkipsQuestionAndAlreadyContinuing(t *testing.T) {
	var v verifyTracker
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, true))
	v.observe(completedTurn("edit", map[string]any{"path": "store.py"}, false))
	v.observe(extension.TurnEndEvent{
		BoundaryState: &extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
		Message: extension.AgentMessage{
			Assistant: &agent.AssistantMessage{
				Content: []ai.AssistantContentBlock{ai.TextContent{Text: "Should I also update the migration?"}},
			},
		},
	})
	settle := &extension.AgentBeforeSettleEvent{
		Type:          "agent_before_settle",
		BoundaryState: extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
	}
	if _, ok := v.beforeSettle(settle); ok {
		t.Fatal("question ending should not be overridden by verification nudge")
	}

	v.reset()
	v.observe(completedTurn("bash", map[string]any{"command": "pytest"}, true))
	v.observe(completedTurn("edit", map[string]any{"path": "store.py"}, false))
	alreadyContinuing := &extension.AgentBeforeSettleEvent{
		Type:          "agent_before_settle",
		BoundaryState: extension.BoundaryState{Outcome: extension.AgentActivityCompleted, Continue: true},
	}
	if _, ok := v.beforeSettle(alreadyContinuing); ok {
		t.Fatal("already-continuing settle boundary should not be nudged")
	}
}

func TestEditThrashFiresAtThresholdAcrossFailingBash(t *testing.T) {
	var thrash editThrash
	for i := 1; i < editThrashThreshold; i++ {
		if d := thrash.record(completedTurn("edit", map[string]any{"path": "./cron.py"}, false)); d != nil {
			t.Fatalf("unexpected thrash steer at edit %d", i)
		}
		if d := thrash.record(completedTurn("bash", map[string]any{"command": "python3 test.py"}, true)); d != nil {
			t.Fatalf("unexpected thrash steer on failing bash turn %d", i)
		}
	}
	d := thrash.record(completedTurn("edit", map[string]any{"path": "cron.py"}, false))
	if d == nil || d.Count != editThrashThreshold || d.FailedShells != editThrashThreshold-1 || d.TargetSummary != "cron.py" {
		t.Fatalf("got %#v, want count=%d failed=%d target=cron.py", d, editThrashThreshold, editThrashThreshold-1)
	}
	// Counter resets after steering so the next edit does not spam.
	if d := thrash.record(completedTurn("edit", map[string]any{"path": "cron.py"}, false)); d != nil {
		t.Fatalf("expected counter reset after thrash steer, got %#v", d)
	}
}

func TestEditThrashSkipsIncrementalBuildingAndResetsOnPassingBash(t *testing.T) {
	var thrash editThrash
	// Pure incremental edits with zero failing shell runs must not fire.
	for i := 0; i < editThrashThreshold+2; i++ {
		if d := thrash.record(completedTurn("edit", map[string]any{"path": "mica.py"}, false)); d != nil {
			t.Fatalf("incremental edit %d without failing shell should not fire thrash steer: %#v", i, d)
		}
	}
	// Passing bash checks between edits clear the counter even after prior failures.
	thrash.reset()
	for i := 0; i < editThrashThreshold+2; i++ {
		if d := thrash.record(completedTurn("edit", map[string]any{"path": "cron.py"}, false)); d != nil {
			t.Fatalf("edit %d after passing bash should not fire thrash steer: %#v", i, d)
		}
		_ = thrash.record(completedTurn("bash", map[string]any{"command": "pytest"}, true))
		_ = thrash.record(completedTurn("bash", map[string]any{"command": "pytest"}, false))
	}
}

func TestSessionNudgesBeforeSettlingWithUnverifiedCodeEdit(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	cwd, dir := t.TempDir(), t.TempDir()

	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, string(body))
		n := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			// Turn 1: initial shell check fails (reproducing a bug).
			emitToolTurn(w, "call_1", "bash", `{"command":"python3 -c 'import app'"}`)
		case 2:
			// Turn 2: write app.py to fix it.
			emitToolTurn(w, "call_2", "write", `{"path":"app.py","content":"x = 1\n"}`)
		case 3:
			// Turn 3: try to stop without re-running bash -> should be nudged!
			emitStopTurn(w, "Implemented app.py.")
		case 4:
			// Turn 4: after nudge, run bash verification.
			emitToolTurn(w, "call_4", "bash", `{"command":"python3 -c 'import app'"}`)
		default:
			emitStopTurn(w, "Verified app.py.")
		}
	}))
	defer server.Close()

	config, err := json.Marshal(map[string]any{"providers": map[string]any{"loop-fixture": map[string]any{
		"api": "openai-completions", "baseUrl": server.URL + "/v1", "apiKey": "fixture-key",
		"models": []any{map[string]any{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	settings := coding.NewInMemorySettingsManager(coding.Settings{})
	services, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: dir, SettingsManager: settings})
	if err != nil {
		t.Fatal(err)
	}
	defer services.Close()
	model, err := coding.BuildModel("loop-fixture/fixture", services)
	if err != nil {
		t.Fatal(err)
	}
	loader := coding.NewDefaultResourceLoader(coding.DefaultResourceLoaderOptions{
		CWD: cwd, AgentDir: dir, SettingsManager: settings,
		NoExtensions: true, NoContextFiles: true, NoSkills: true, NoThemes: true, NoPromptTemplates: true,
		ExtensionFactories: []extension.InlineExtension{extension.NamedInlineExtension{
			Name: "tool-call-loop-guard", Factory: Extension, Hidden: true,
		}},
	})
	if err := loader.Reload(); err != nil {
		t.Fatal(err)
	}
	defer loader.Close()
	session, err := coding.NewSession(services, coding.SessionOptions{
		Model: model, ResourceLoader: loader,
		AllowedTools: map[string]struct{}{"write": {}, "bash": {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := session.Send(ctx, "create app.py"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 5 {
		t.Fatalf("requests = %d, want 5 (failing bash -> write -> premature stop -> nudged bash -> final stop)", len(requests))
	}
	if !strings.Contains(requests[3], `reason=\"unverified_edits\"`) || !strings.Contains(requests[3], "app.py") {
		t.Fatalf("request 4 missing unverified_edits reminder: %s", requests[3])
	}
}

func TestVerifyAndThrashResetOnAgentStart(t *testing.T) {
	ctx := context.Background()
	api := &captureAPI{}
	if err := Extension(api); err != nil {
		t.Fatal(err)
	}
	if _, err := api.end(ctx, completedTurn("bash", map[string]any{"command": "pytest"}, true)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < editThrashThreshold-1; i++ {
		editEv := completedTurn("edit", map[string]any{"path": "core.py", "oldText": fmt.Sprintf("v%d", i)}, false)
		res, err := api.end(ctx, editEv)
		if err != nil || res.Entries != nil {
			t.Fatalf("turn %d: unexpected result %+v err %v", i, res, err)
		}
	}
	// Resetting on AgentStart must clear both unverified edits and thrash count.
	if err := api.start(ctx, extension.AgentStartEvent{}); err != nil {
		t.Fatal(err)
	}
	settle, err := api.beforeSettle(ctx, &extension.AgentBeforeSettleEvent{
		Type:          "agent_before_settle",
		BoundaryState: extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
	})
	if err != nil || settle.Continue != nil {
		t.Fatalf("expected clean settle after AgentStart reset, got %+v err %v", settle, err)
	}
	res, err := api.end(ctx, completedTurn("edit", map[string]any{"path": "core.py", "oldText": "fresh"}, false))
	if err != nil || res.Entries != nil {
		t.Fatalf("expected reset thrash counter after AgentStart, got %+v err %v", res, err)
	}
}

func completedTurn(tool string, args map[string]any, isError bool) extension.TurnEndEvent {
	return extension.TurnEndEvent{
		BoundaryState: &extension.BoundaryState{Outcome: extension.AgentActivityCompleted},
		Message: extension.AgentMessage{
			Assistant: &agent.AssistantMessage{
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "tc_1", Name: tool, Arguments: args},
				},
			},
		},
		ToolResults: []agent.ToolResultMessage{
			{ToolCallID: "tc_1", ToolName: tool, IsError: isError},
		},
	}
}

func emitToolTurn(w http.ResponseWriter, id, name, args string) {
	delta := map[string]any{
		"role": "assistant",
		"tool_calls": []any{map[string]any{
			"index": 0, "id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}},
	}
	raw, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
	fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", raw)
}

func emitStopTurn(w http.ResponseWriter, text string) {
	delta := map[string]any{"role": "assistant", "content": text}
	raw, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
	fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", raw)
}
