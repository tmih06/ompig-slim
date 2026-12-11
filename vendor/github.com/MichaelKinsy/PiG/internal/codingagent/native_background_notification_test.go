package codingagent

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func TestBackgroundNotificationCardHidesEnvelopeAndExpands(t *testing.T) {
	card := &backgroundNotificationCard{text: `<background-task-notification>
<task-id>bg_1</task-id>
<tool>bash</tool>
<status>completed</status>
<summary>printf one; sleep 1</summary>
<output>
one
two
three
four
five
six
</output>
Use background_task with action="output" for the exact stored output if needed.
</background-task-notification>`}
	collapsed := widthx.StripTerminalSequences(strings.Join(card.Render(72), "\n"))
	if strings.Contains(collapsed, "background-task-notification") || strings.Contains(collapsed, "<task-id>") {
		t.Fatalf("notification envelope leaked into rendering: %q", collapsed)
	}
	for _, want := range []string{"✓ Background task completed", "bg_1", "bash", "printf one; sleep 1", "one"} {
		if !strings.Contains(collapsed, want) {
			t.Fatalf("collapsed rendering missing %q: %q", want, collapsed)
		}
	}
	if strings.Contains(collapsed, "six") {
		t.Fatalf("collapsed rendering did not fold output: %q", collapsed)
	}
	card.expanded = true
	expanded := widthx.StripTerminalSequences(strings.Join(card.Render(72), "\n"))
	if !strings.Contains(expanded, "six") {
		t.Fatalf("expanded rendering missing folded output: %q", expanded)
	}
	for _, line := range card.Render(18) {
		if widthx.VisibleWidth(line) > 18 {
			t.Fatalf("notification overflow width 18: %q", line)
		}
	}
}

func TestBackgroundNotificationCardMarksTerminalStates(t *testing.T) {
	for status, want := range map[string]string{"completed": "✓", "cancelled": "■", "failed": "✗"} {
		card := &backgroundNotificationCard{text: `<background-task-notification><task-id>bg_1</task-id><tool>codemode</tool><status>` + status + `</status><summary>work</summary><output>out</output></background-task-notification>`}
		rendered := widthx.StripTerminalSequences(strings.Join(card.Render(72), "\n"))
		if !strings.HasPrefix(rendered, want+" Background task "+status) {
			t.Fatalf("status %q rendered %q, want prefix %q", status, rendered, want+" Background task "+status)
		}
	}
}
