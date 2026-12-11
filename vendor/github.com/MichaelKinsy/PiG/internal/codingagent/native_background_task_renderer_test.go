package codingagent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func renderBackgroundResultForTest(result extension.AgentToolResult, expanded bool, width int) string {
	component := backgroundTaskRenderResult(result, extension.ToolRenderResultOptions{Expanded: expanded}, nil, extension.ToolRenderContext{})
	return widthx.StripTerminalSequences(strings.Join(component.Render(width), "\n"))
}

func TestBackgroundTaskListRendererUsesCompactCards(t *testing.T) {
	result := backgroundtasks.TextResult("Background tasks:\n- bg_1 [running] bash: sleep 7", false)
	result.Details = map[string]any{"action": "list", "tasks": []map[string]any{{
		"id": "bg_1", "tool": "bash", "status": "running", "summary": "sleep 7",
	}}}
	rendered := renderBackgroundResultForTest(result, false, 72)
	for _, want := range []string{"Background tasks", "… bg_1", "running · bash", "sleep 7"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("list rendering missing %q: %q", want, rendered)
		}
	}
	if strings.Contains(rendered, "- bg_1 [running]") {
		t.Fatalf("raw list text leaked into rendering: %q", rendered)
	}
}

func TestBackgroundTaskOutputRendererHidesMetadataAndExpands(t *testing.T) {
	text := "task_id: bg_1\ntool: bash\nstatus: completed\noutput:\none\ntwo\nthree\nfour\nfive\nsix"
	result := backgroundtasks.TextResult(text, false)
	result.Details = map[string]any{"action": "output", "task": map[string]any{
		"id": "bg_1", "tool": "bash", "status": "completed", "summary": "printf lines",
	}}
	collapsed := renderBackgroundResultForTest(result, false, 72)
	for _, unwanted := range []string{"task_id:", "tool:", "status:"} {
		if strings.Contains(collapsed, unwanted) {
			t.Fatalf("raw metadata %q leaked into rendering: %q", unwanted, collapsed)
		}
	}
	for _, want := range []string{"✓ bg_1", "completed · bash", "printf lines", "one"} {
		if !strings.Contains(collapsed, want) {
			t.Fatalf("output rendering missing %q: %q", want, collapsed)
		}
	}
	if strings.Contains(collapsed, "six") {
		t.Fatalf("collapsed output rendering did not fold: %q", collapsed)
	}
	expanded := renderBackgroundResultForTest(result, true, 72)
	if !strings.Contains(expanded, "six") {
		t.Fatalf("expanded output rendering missing folded lines: %q", expanded)
	}
}

func TestBackgroundTaskCancelRendererExplainsCancellation(t *testing.T) {
	result := backgroundtasks.TextResult("Cancellation requested for bg_2. You will be notified when it exits.", false)
	result.Details = map[string]any{"action": "cancel", "requested": true, "task": map[string]any{
		"id": "bg_2", "tool": "bash", "status": "running", "summary": "sleep 100",
	}}
	rendered := renderBackgroundResultForTest(result, false, 72)
	if !strings.Contains(rendered, "■ Cancellation requested") || !strings.Contains(rendered, "bg_2") || !strings.Contains(rendered, "notified when it exits") {
		t.Fatalf("bad cancel rendering: %q", rendered)
	}
	call := backgroundTaskRenderCall(json.RawMessage(`{"action":"cancel","task_id":"bg_2"}`), nil, extension.ToolRenderContext{})
	if rendered := widthx.StripTerminalSequences(strings.Join(call.Render(72), "\n")); !strings.Contains(rendered, "Cancel Background Task") || !strings.Contains(rendered, "bg_2") {
		t.Fatalf("bad cancel call rendering: %q", rendered)
	}
}

func TestBackgroundTaskRenderersResolveWithoutExtensions(t *testing.T) {
	var mode InteractiveMode
	renderers := mode.resolveToolRenderers("background_task")
	if renderers == nil || renderers.RenderCall == nil || renderers.RenderResult == nil {
		t.Fatalf("background_task renderers did not resolve: %#v", renderers)
	}
	if body := toolBodyRenderer("background_task", backgroundtasks.TextResult("ok", false), nil); body == nil {
		t.Fatal("background_task legacy body renderer did not resolve")
	}
}

func TestBackgroundReceiptRendererHidesRawMetadata(t *testing.T) {
	result := backgroundtasks.TextResult("Background task started.\ntask_id: bg_1\ntool: bash\nYou will be notified when it completes.", false)
	result.Details = map[string]any{"background_task_id": "bg_1", "tool": "bash", "status": "running"}
	for name, render := range map[string]extension.ToolRenderResultFunc{
		"bash":     shellRenderResult,
		"codemode": codemodeRenderResult,
	} {
		component := render(result, extension.ToolRenderResultOptions{}, nil, extension.ToolRenderContext{})
		rendered := widthx.StripTerminalSequences(strings.Join(component.Render(72), "\n"))
		if strings.Contains(rendered, "task_id:") {
			t.Fatalf("%s receipt leaked raw metadata: %q", name, rendered)
		}
		for _, want := range []string{"… Background task started", "bg_1", "bash", "background_task list, output, or cancel"} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("%s receipt rendering missing %q: %q", name, want, rendered)
			}
		}
	}
	if body := toolBodyRenderer("bash", result, nil); body == nil || strings.Contains(widthx.StripTerminalSequences(strings.Join(body(72, false), "\n")), "task_id:") {
		t.Fatalf("legacy bash receipt did not use polished renderer")
	}
}
