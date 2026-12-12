package subagents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func TestCostDefaultsAndCompactToolDescriptions(t *testing.T) {
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir()})
	defer m.Close()
	if s := m.Settings(); s.AgentMentions != "direct" || s.ToolDescriptionMode != "compact" {
		t.Fatalf("cost-saving defaults missing: mentions=%q descriptions=%q", s.AgentMentions, s.ToolDescriptionMode)
	}
	compact := m.toolDescriptionForRoles(m.agentRoles())
	if len(compact) > 5000 || !strings.Contains(compact, "direct") {
		t.Fatalf("tool description is oversized or omits direct-tool guidance: %d bytes", len(compact))
	}
	m.mu.Lock()
	m.settings.ToolDescriptionMode = "full"
	m.mu.Unlock()
	full := m.toolDescriptionForRoles(m.agentRoles())
	if len(compact)*2 >= len(full) {
		t.Fatalf("expected at least 50%% description reduction: compact=%d full=%d", len(compact), len(full))
	}
	t.Logf("description bytes: %d -> %d", len(full), len(compact))
}

func TestAgentSchemaAdvertisesRolesAndTools(t *testing.T) {
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir()})
	defer m.Close()
	for _, mode := range []string{"compact", "full"} {
		t.Run(mode, func(t *testing.T) {
			m.mu.Lock()
			m.settings.ToolDescriptionMode = mode
			m.mu.Unlock()
			schema := (&Tool{Manager: m, ToolName: "new_subagent"}).Schema()
			for _, path := range []string{".pi/agents", m.host.AgentDir} {
				if strings.Contains(schema.Description, path) {
					t.Fatalf("tool description advertises filesystem discovery: %s", path)
				}
			}
			props := schema.Parameters["properties"].(map[string]any)
			for _, name := range []string{"role", "tool"} {
				if _, ok := props[name]; !ok {
					t.Fatalf("missing required %s parameter", name)
				}
			}
			if got := props["role"].(map[string]any)["enum"]; !slices.Equal(got.([]string), []string{"@task", "@smol", "@slow"}) {
				t.Fatalf("new_subagent must offer the three default roles: %v", got)
			}
			for _, name := range agentRoleNames(m.agentRoles()) {
				if !strings.Contains(schema.Description, name) {
					t.Fatalf("%s description omits role %s: %s", mode, name, schema.Description)
				}
			}
			for _, absent := range []string{"@default", "@review", "Available model roles"} {
				if strings.Contains(schema.Description, absent) {
					t.Fatalf("%s description advertises a configured role: %s", mode, schema.Description)
				}
			}
			required := schema.Parameters["required"].([]string)
			if slices.Contains(required, "role") || slices.Contains(required, "tool") {
				t.Fatalf("role and tool should be optional with task/session defaults: %v", required)
			}
			if _, ok := props["model"]; ok {
				t.Fatal("legacy model parameter remains")
			}
			if _, ok := props["run_in_background"]; !ok {
				t.Fatal("new_subagent must expose run_in_background for codemode orchestration")
			}
			if _, ok := props["max_turns"]; ok {
				t.Fatal("new_subagent must not expose max_turns")
			}
		})
	}
}

func TestAgentSchemaUsesConfiguredSubagentRoles(t *testing.T) {
	config := modelroles.Config{ModelTags: map[string]modelroles.Tag{}}
	research := modelroles.Tag{Name: "Research"}
	research.SetSubagent(true)
	research.SetSystemPrompt("Research deeply.")
	hiddenTask := modelroles.Tag{}
	hiddenTask.SetSubagent(false)
	config.ModelTags["research"] = research
	config.ModelTags["task"] = hiddenTask
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), RoleConfig: func() modelroles.Config { return config }})
	defer m.Close()
	schema := (&Tool{Manager: m, ToolName: "new_subagent"}).Schema()
	props := schema.Parameters["properties"].(map[string]any)
	got := props["role"].(map[string]any)["enum"].([]string)
	if !slices.Equal(got, []string{"@smol", "@slow", "@research"}) {
		t.Fatalf("configured subagent roles missing: %v", got)
	}
	if !strings.Contains(schema.Description, "@research") {
		t.Fatalf("description omits custom role: %s", schema.Description)
	}
	created := make(chan string, 1)
	m.mu.Lock()
	m.settings.Enabled = true
	m.mu.Unlock()
	m.host.Create = func(_ context.Context, inv Invocation) (Child, error) {
		created <- inv.Params.Model
		return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
	}
	tool := &Tool{Manager: m, ToolName: "new_subagent"}
	if _, err := tool.Execute(context.Background(), "call", json.RawMessage(`{"prompt":"inspect","description":"Inspect code"}`), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-created:
		if got != "@smol" {
			t.Fatalf("hidden @task remained the default role: %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("child did not start")
	}
}

func TestAgentDescriptionNamesEveryRolePurposeInAllModes(t *testing.T) {
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".pi", "agent-tool-description.md"), []byte("Custom agent description. AgentDir {{agentDir}}."), 0o600); err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	m := New(Host{CWD: cwd, AgentDir: agentDir})
	defer m.Close()
	for _, mode := range []string{"compact", "full", "custom"} {
		t.Run(mode, func(t *testing.T) {
			m.mu.Lock()
			m.settings.ToolDescriptionMode = mode
			m.mu.Unlock()
			description := m.toolDescriptionForRoles(m.agentRoles())
			if mode == "custom" {
				if !strings.HasPrefix(description, "Custom agent description.") {
					t.Fatalf("custom mode ignored the authored description: %s", description)
				}
				if !strings.Contains(description, "AgentDir "+agentDir+".") || strings.Contains(description, "{{agentDir}}") {
					t.Fatalf("custom mode did not expand agentDir: %s", description)
				}
			}
			for _, role := range m.agentRoles() {
				if !strings.Contains(description, role.Name+". "+role.Purpose) {
					t.Fatalf("%s description omits the purpose of %s: %s", mode, role.Name, description)
				}
			}
		})
	}
}

func TestAgentAcceptsWorkerRoles(t *testing.T) {
	for _, role := range []string{"@task", "@smol", "@slow"} {
		t.Run(role, func(t *testing.T) {
			created := make(chan string, 1)
			m := testManager(t, func(_ context.Context, inv Invocation) (Child, error) {
				created <- inv.Params.Model
				return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
			})
			tool := &Tool{Manager: m, ToolName: "new_subagent"}
			args := json.RawMessage(`{"prompt":"inspect","description":"Inspect code","role":"` + role + `","tool":["read"]}`)
			parameters, err := json.Marshal(tool.Schema().Parameters)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ai.ValidateToolArgumentsJSON("new_subagent", parameters, args); err != nil {
				t.Fatal(err)
			}
			if _, err := tool.Execute(context.Background(), "call", args, nil); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-created:
				if got != role {
					t.Fatalf("child model = %q, want %q", got, role)
				}
			case <-time.After(time.Second):
				t.Fatal("child did not start")
			}
		})
	}
}

func TestAgentExecuteRejectsUnlistedRoleBeforeSpawn(t *testing.T) {
	for _, role := range []string{"@default", "@review", "@TASK", "task", "@task:high", " @task", "@task ", "provider/model"} {
		t.Run(role, func(t *testing.T) {
			var spawned atomic.Bool
			m := testManager(t, func(context.Context, Invocation) (Child, error) {
				spawned.Store(true)
				return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
			})
			tool := &Tool{Manager: m, ToolName: "new_subagent"}
			_, err := tool.Execute(context.Background(), "call", json.RawMessage(`{"prompt":"inspect","description":"Inspect code","role":"`+role+`","tool":["read"]}`), nil)
			if err == nil || !strings.Contains(err.Error(), "@task, @smol, @slow") {
				t.Fatalf("new_subagent accepted role %s: %v", role, err)
			}
			if spawned.Load() {
				t.Fatalf("role %s reached Spawn", role)
			}
		})
	}
}

func TestAgentToolHonorsForegroundAndUsesConfiguredTurnPolicy(t *testing.T) {
	created := make(chan Invocation, 1)
	m := testManager(t, func(_ context.Context, inv Invocation) (Child, error) {
		created <- inv
		return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
	})
	tool := &Tool{Manager: m, ToolName: "new_subagent"}
	result, err := tool.Execute(context.Background(), "call", json.RawMessage(`{"prompt":"finish the task","description":"Finish task","role":"@task","tool":["read"],"run_in_background":false,"max_turns":1}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("agent tool returned an error: %+v", result)
	}
	select {
	case got := <-created:
		if got.Params.Background == nil || *got.Params.Background || got.Params.MaxTurns != nil {
			t.Fatalf("tool policy was not enforced: %+v", got.Params)
		}
	case <-time.After(time.Second):
		t.Fatal("agent was not started")
	}
}

func TestAgentToolForegroundReturnsExactResult(t *testing.T) {
	full := "RESULT_HEAD " + strings.Repeat("exact fan-in text ", maxToolResultPreview/8) + "RESULT_TAIL"
	if len(full) <= maxToolResultPreview {
		t.Fatal("fixture must exceed the preview bound")
	}
	m := testManager(t, func(_ context.Context, inv Invocation) (Child, error) {
		return &fakeChild{send: func(context.Context, string) (string, error) { return full, nil }}, nil
	})
	tool := &Tool{Manager: m, ToolName: "new_subagent"}
	result, err := tool.Execute(context.Background(), "call", json.RawMessage(`{"prompt":"finish the task","description":"Finish task","role":"@task","run_in_background":false}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Content[0].(ai.TextContent).Text; got != full {
		t.Fatalf("foreground result length=%d, want exact length=%d", len(got), len(full))
	}
}

func TestAgentToolDefaultFollowsBackgroundSetting(t *testing.T) {
	created := make(chan Invocation, 1)
	m := testManager(t, func(_ context.Context, inv Invocation) (Child, error) {
		created <- inv
		return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
	})
	m.mu.Lock()
	m.settings.BackgroundByDefault = false
	m.mu.Unlock()
	tool := &Tool{Manager: m, ToolName: "new_subagent"}
	if _, err := tool.Execute(context.Background(), "call", json.RawMessage(`{"prompt":"finish the task","description":"Finish task","role":"@task"}`), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-created:
		if got.Params.Background == nil || *got.Params.Background {
			t.Fatalf("backgroundByDefault=false was ignored: %+v", got.Params)
		}
	case <-time.After(time.Second):
		t.Fatal("agent was not started")
	}
}

func TestAgentSchemaRequiresPromptAndDescription(t *testing.T) {
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir()})
	defer m.Close()
	schema := (&Tool{Manager: m, ToolName: "new_subagent"}).Schema()
	parameters, err := json.Marshal(schema.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{
		`{"description":"Inspect code"}`,
		`{"prompt":"inspect"}`,
	} {
		if _, err := ai.ValidateToolArgumentsJSON("new_subagent", parameters, json.RawMessage(args)); err == nil {
			t.Fatalf("malformed new_subagent arguments were accepted: %s", args)
		}
	}
	if _, err := ai.ValidateToolArgumentsJSON("new_subagent", parameters, json.RawMessage(`{"prompt":"inspect","description":"Inspect code"}`)); err != nil {
		t.Fatalf("minimal new_subagent arguments were rejected: %v", err)
	}
}

func TestLegacyModelMentionUsesDirectDispatch(t *testing.T) {
	created := make(chan Invocation, 1)
	m := testManager(t, func(_ context.Context, inv Invocation) (Child, error) {
		created <- inv
		return &fakeChild{send: func(context.Context, string) (string, error) { return "auth.go", nil }}, nil
	})
	agentsDir := filepath.Join(m.host.CWD, ".pi", "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "researcher.md"), []byte("---\nname: researcher\ndescription: Research code\n---\nResearch."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Update(map[string]any{"agentMentions": "model"}); err != nil {
		t.Fatal(err)
	}
	if m.Settings().AgentMentions != "direct" {
		t.Fatal("legacy model mode still permits an orchestration-only model call")
	}
	if err := m.Mention("researcher", "find the auth handler"); err != nil {
		t.Fatal(err)
	}
	select {
	case inv := <-created:
		if inv.Params.Prompt != "find the auth handler" || inv.Config.Name != "researcher" {
			t.Errorf("mention dispatch = %+v", inv)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mention did not dispatch the configured agent")
	}
	if err := m.Mention("definitely-not-a-configured-agent", "find the auth handler"); err == nil {
		t.Fatal("unknown agent type was accepted")
	}
}

func TestHumanAgentRunsDoNotWakeParentModel(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(map[bool]string{false: "delegated", true: "human"}[detached], func(t *testing.T) {
			var notifications atomic.Int32
			m := testManager(t, func(context.Context, Invocation) (Child, error) {
				return &fakeChild{send: func(context.Context, string) (string, error) { return "done", nil }}, nil
			})
			m.host.ParentRunning = func() bool { return true } // Own the flush explicitly.
			m.host.Notify = func(string) { notifications.Add(1) }
			if _, err := m.Spawn(context.Background(), Params{Prompt: "task", Background: new(true), Detached: detached}, "", ""); err != nil {
				t.Fatal(err)
			}
			await(t, func() bool { rows := m.Records(); return len(rows) == 1 && !rows[0].Active() })
			m.flushNotifications()
			want := int32(1)
			if detached {
				want = 0
			}
			if notifications.Load() != want {
				t.Fatalf("parent wakeups=%d; want %d", notifications.Load(), want)
			}
		})
	}
}

func TestCompletionNotificationRequestsFetchOnlyForTruncation(t *testing.T) {
	for _, size := range []int{1500, 1501} {
		var notification string
		m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), Restore: func() []Record {
			return []Record{{ID: "a", Status: "completed", Result: strings.Repeat("界", size), CompletedAt: 1}}
		}, Notify: func(text string) { notification = text }})
		m.mu.Lock()
		m.runs[0].consumed = false
		m.notifications = []completion{{id: "a", at: 1}}
		m.mu.Unlock()
		m.flushNotifications()
		m.Close()
		if notification == "" || strings.Contains(notification, "use get_subagent_result") != (size > 1500) {
			t.Fatalf("incorrect retrieval hint for %d-character result", size)
		}
	}
}

func TestAgentResultDoesNotDuplicateIdenticalErrors(t *testing.T) {
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), Restore: func() []Record {
		return []Record{{ID: "failed", Status: "error", Result: "command failed", Error: "command failed"}}
	}})
	defer m.Close()
	if err := m.Update(map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}
	tool := Tool{Manager: m, ToolName: "get_subagent_result"}
	result, err := tool.Execute(context.Background(), "result", []byte(`{"agent_id":"failed"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := result.Content[0].(ai.TextContent).Text; strings.Count(text, "command failed") != 1 {
		t.Fatal("identical result and error duplicated in model context", text)
	}
}

func TestGetAgentResultReturnsExactResultWithoutTranscript(t *testing.T) {
	const transcriptOnly = "transcript-only tool call"
	exact := strings.Repeat("result ", 400)
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), Restore: func() []Record {
		return []Record{{ID: "exact", Status: "completed", Result: exact}}
	}})
	defer m.Close()
	if err := m.Update(map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.runs[0].transcript = []json.RawMessage{json.RawMessage(`{"content":"transcript-only tool call"}`)}
	m.mu.Unlock()
	tool := Tool{Manager: m, ToolName: "get_subagent_result"}
	result, err := tool.Execute(context.Background(), "result", []byte(`{"agent_id":"exact", "verbose":true}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	text := result.Content[0].(ai.TextContent).Text
	if text != exact || strings.Contains(text, transcriptOnly) {
		t.Fatalf("get_subagent_result did not return only the exact result: %q", text)
	}
}

func TestSmartNotificationPreservesResponsiveness(t *testing.T) {
	for _, test := range []struct {
		name, mode    string
		parentRunning bool
		age           time.Duration
	}{
		{"active parent", "smart", true, 0},
		{"liveness bound", "smart", false, 31 * time.Second},
		{"explicit async", "async", false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			at := time.Now().Add(-test.age).UnixMilli()
			var notifications atomic.Int32
			m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), ParentRunning: func() bool { return test.parentRunning }, Restore: func() []Record {
				return []Record{{ID: "a", Status: "completed", Background: true, CompletedAt: at}, {ID: "b", Status: "completed", Background: true}}
			}, Notify: func(string) { notifications.Add(1) }})
			defer m.Close()
			m.mu.Lock()
			m.settings.DefaultJoinMode = test.mode
			m.runs[0].consumed = false
			m.runs[1].Status = "running"
			m.notifications = []completion{{id: "a", at: at}}
			m.mu.Unlock()
			m.flushNotifications()
			if notifications.Load() != 1 {
				t.Fatal("cost batching blocked a notification that should be delivered")
			}
		})
	}
}

func TestSmartNotificationsBatchSiblingCompletions(t *testing.T) {
	now := time.Now().UnixMilli()
	var mu sync.Mutex
	var messages []string
	m := New(Host{CWD: t.TempDir(), AgentDir: t.TempDir(), Restore: func() []Record {
		return []Record{{ID: "a", Status: "completed", Background: true, CompletedAt: now, Result: "auth.go"}, {ID: "b", Status: "completed", Background: true}}
	}, Notify: func(text string) { mu.Lock(); messages = append(messages, text); mu.Unlock() }})
	defer m.Close()
	m.mu.Lock()
	m.runs[0].consumed, m.runs[1].consumed = false, false
	m.runs[1].Status = "running"
	m.notifications = []completion{{id: "a", at: now}}
	m.mu.Unlock()
	m.flushNotifications()
	mu.Lock()
	count := len(messages)
	mu.Unlock()
	if count != 0 {
		t.Fatal("smart join woke the parent before its sibling completed")
	}
	m.mu.Lock()
	m.runs[1].Status = "completed"
	m.runs[1].CompletedAt = now
	m.runs[1].Result = "config.go"
	m.notifications = append(m.notifications, completion{id: "b", at: now})
	m.mu.Unlock()
	m.flushNotifications()
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 1 || !strings.Contains(messages[0], "auth.go") || !strings.Contains(messages[0], "config.go") {
		t.Fatal("siblings were not delivered together", messages)
	}
	if strings.Contains(messages[0], "Use get_subagent_result") {
		t.Fatal("complete short results unnecessarily request another retrieval")
	}
}
