package backgroundtasks

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
)

func TestBackgroundTaskToolResultsIncludeStructuredDetails(t *testing.T) {
	m := NewManager(Host{})
	defer m.Close()
	snapshot, err := m.Start(context.Background(), "bash", "printf hi", func(ctx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		return result("hi"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WaitForQuiescence(context.Background()); err != nil {
		t.Fatal(err)
	}
	tool := &Tool{Manager: m}

	list, err := tool.Execute(context.Background(), "call_list", json.RawMessage(`{"action":"list"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	listDetails, ok := list.Details.(map[string]any)
	if !ok || listDetails["action"] != "list" {
		t.Fatalf("list details = %#v", list.Details)
	}
	tasks, ok := listDetails["tasks"].([]map[string]any)
	if !ok || len(tasks) != 1 || tasks[0]["id"] != snapshot.ID || tasks[0]["status"] != "completed" {
		t.Fatalf("list task details = %#v", listDetails["tasks"])
	}

	output, err := tool.Execute(context.Background(), "call_output", json.RawMessage(`{"action":"output","task_id":"`+snapshot.ID+`"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	outputDetails, ok := output.Details.(map[string]any)
	if !ok || outputDetails["action"] != "output" {
		t.Fatalf("output details = %#v", output.Details)
	}
	task, ok := outputDetails["task"].(map[string]any)
	if !ok || task["id"] != snapshot.ID || task["tool"] != "bash" || task["status"] != "completed" {
		t.Fatalf("output task details = %#v", outputDetails["task"])
	}
}
