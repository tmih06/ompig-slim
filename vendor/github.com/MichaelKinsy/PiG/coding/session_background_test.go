package coding

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension/builtin/codemode"
	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/tools"
)

type backgroundFakeTool struct {
	started  chan struct{}
	finished chan struct{}
}

func (t *backgroundFakeTool) Name() string  { return "bash" }
func (t *backgroundFakeTool) Label() string { return "Bash" }
func (t *backgroundFakeTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{Name: "bash", Parameters: map[string]any{"type": "object"}}
}
func (t *backgroundFakeTool) ExecutionMode() agent.ToolExecutionMode { return agent.ToolModeParallel }
func (t *backgroundFakeTool) Execute(ctx context.Context, toolCallID string, params json.RawMessage, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	close(t.started)
	<-ctx.Done()
	close(t.finished)
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "done"}}}, ctx.Err()
}

func TestSessionBoundToolRunInBackgroundReturnsReceiptAndCancelReachesTool(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD: t.TempDir(), AgentDir: t.TempDir(), SettingsManager: icodingagent.NewInMemorySettingsManager(Settings{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { services.Close() })
	session, err := NewSession(services, SessionOptions{NoSession: true, ResourceLoader: NoResources})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	session.backgroundTasks.Close()
	manager := backgroundtasks.NewManager(backgroundtasks.Host{})
	session.backgroundTasks = manager
	fake := &backgroundFakeTool{started: make(chan struct{}), finished: make(chan struct{})}
	bound := session.bindTool(fake)

	receipt, err := bound.Execute(context.Background(), "call_1", json.RawMessage(`{"command":"sleep 60","run_in_background":true}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	text := receipt.Text()
	if !strings.Contains(text, "Background task started.") || !strings.Contains(text, "task_id: bg_") {
		t.Fatalf("unexpected receipt: %q", text)
	}
	select {
	case <-fake.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background tool did not start")
	}
	items := manager.List()
	if len(items) != 1 {
		t.Fatalf("tasks = %+v", items)
	}
	if _, err := manager.Cancel(items[0].ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not reach background tool")
	}
	manager.Close()
}

func TestReplaceInnerCancelsBackgroundTask(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD: t.TempDir(), AgentDir: t.TempDir(), SettingsManager: icodingagent.NewInMemorySettingsManager(Settings{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { services.Close() })
	session, err := NewSession(services, SessionOptions{NoSession: true, ResourceLoader: NoResources})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	session.backgroundTasks.Close()
	manager := backgroundtasks.NewManager(backgroundtasks.Host{})
	session.backgroundTasks = manager
	fake := &backgroundFakeTool{started: make(chan struct{}), finished: make(chan struct{})}
	bound := session.bindTool(fake)

	if _, err := bound.Execute(context.Background(), "call_replace", json.RawMessage(`{"command":"sleep 60","run_in_background":true}`), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background tool did not start")
	}
	session.ReplaceInner(icodingagent.NewSession("replacement", services.CWD()))
	select {
	case <-fake.finished:
	default:
		t.Fatal("ReplaceInner returned before cancellation reached the background tool")
	}
	if session.backgroundTasks == manager {
		t.Fatal("ReplaceInner retained the closed background task manager")
	}
}

func TestBackgroundTaskToolIsRegisteredInDefaultSession(t *testing.T) {
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PIG_HOME", t.TempDir())
	services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD: t.TempDir(), AgentDir: t.TempDir(), SettingsManager: icodingagent.NewInMemorySettingsManager(Settings{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { services.Close() })
	session, err := NewSession(services, SessionOptions{NoSession: true, ResourceLoader: NoResources})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	for _, name := range session.ActiveToolNames() {
		if name == backgroundtasks.ToolName {
			return
		}
	}
	t.Fatalf("active tools omit %s: %v", backgroundtasks.ToolName, session.ActiveToolNames())
}

func TestBackgroundCapableToolSchemasDeclareRunInBackground(t *testing.T) {
	bashSchema := (&tools.BashTool{}).Schema()
	parameters, err := json.Marshal(bashSchema.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(parameters), "run_in_background") {
		t.Fatalf("bash schema omits run_in_background: %s", parameters)
	}
	codemodeSchema, err := json.Marshal(codemode.Definition(codemode.Options{}).Parameters)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(codemodeSchema), "run_in_background") {
		t.Fatalf("codemode schema omits run_in_background: %s", codemodeSchema)
	}
}
