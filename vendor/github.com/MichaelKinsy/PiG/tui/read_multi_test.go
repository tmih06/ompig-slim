package tui

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func TestToolDetailFieldsReadPathArray(t *testing.T) {
	got := ToolDetailFields("read", map[string]any{"path": []any{"one.txt", "two.txt"}})
	if got != "one.txt, two.txt" {
		t.Fatalf("read detail = %q, want both paths", got)
	}
}

func TestRenderToolPathFromArgsReadPathArray(t *testing.T) {
	got := widthx.StripTerminalSequences(renderToolPathFromArgs(map[string]any{"path": []any{"one.txt", "two.txt"}}, ""))
	if !strings.Contains(got, "one.txt") || !strings.Contains(got, "two.txt") || strings.Contains(got, "[invalid arg]") {
		t.Fatalf("read path array header = %q, want both valid paths", got)
	}
}
