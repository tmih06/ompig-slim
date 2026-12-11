package codingagent

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// backgroundNotificationCard keeps the model's machine-readable envelope in
// the transcript while presenting the completion as a compact task card.
type backgroundNotificationCard struct {
	text     string
	expanded bool
}

func (c *backgroundNotificationCard) Invalidate() {}
func (c *backgroundNotificationCard) Render(width int) []string {
	var root struct {
		Tasks []struct {
			ID      string `xml:"task-id"`
			Tool    string `xml:"tool"`
			Status  string `xml:"status"`
			Summary string `xml:"summary"`
			Output  string `xml:"output"`
		} `xml:"background-task-notification"`
	}
	if xml.Unmarshal([]byte("<notifications>"+c.text+"</notifications>"), &root) != nil || len(root.Tasks) == 0 {
		return widthx.WrapTextWithAnsi(c.text, max(1, width))
	}
	theme := tui.ActiveTheme()
	symbols := tui.ActiveSymbols()
	var lines []string
	for _, task := range root.Tasks {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		icon, color := backgroundStatusVisual(task.Status)
		header := theme.Fg(color, icon+" ") + tui.ChalkBold("Background task "+task.Status)
		if task.ID != "" {
			header += "  " + theme.Fg("muted", task.ID)
		}
		if task.Tool != "" {
			header += theme.Fg("dim", symbols.Symbol("sep.dot")+task.Tool)
		}
		lines = append(lines, clampAgentLine(header, width))
		if summary := hubSingleLine(task.Summary); summary != "" {
			lines = append(lines, clampAgentLine(theme.Fg("dim", "  "+summary), width))
		}
		output := strings.TrimSpace(task.Output)
		if output == "" || output == "(no output)" {
			lines = append(lines, clampAgentLine(theme.Fg("dim", "  "+symbols.Symbol("tree.summaryHook")+" (no output)"), width))
			continue
		}
		var body []string
		for _, line := range strings.Split(output, "\n") {
			body = append(body, widthx.WrapTextWithAnsi(line, max(1, width-4))...)
		}
		hidden := 0
		if !c.expanded && len(body) > subagentResultPreviewLines {
			hidden = len(body) - subagentResultPreviewLines
			body = body[:subagentResultPreviewLines]
		}
		for _, line := range body {
			lines = append(lines, clampAgentLine(theme.Fg("dim", "  "+symbols.Symbol("tree.summaryHook")+" ")+line, width))
		}
		if hidden > 0 {
			lines = append(lines, clampAgentLine(theme.Fg("dim", fmt.Sprintf("    %s %d more lines (ctrl+o to expand)", symbols.Ellipsis(), hidden)), width))
		}
	}
	return lines
}

func backgroundStatusVisual(status string) (string, string) {
	symbols := tui.ActiveSymbols()
	switch status {
	case "completed":
		return symbols.Symbol("status.check"), "success"
	case "cancelled":
		return symbols.Symbol("status.stopped"), "warning"
	case "running":
		return symbols.Ellipsis(), "warning"
	default:
		return symbols.Symbol("status.cross"), "error"
	}
}
