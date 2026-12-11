package codingagent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

type backgroundReceiptRenderDetails struct {
	ID     string `json:"background_task_id"`
	Tool   string `json:"tool"`
	Status string `json:"status"`
}

func backgroundReceiptDetails(details any) (backgroundReceiptRenderDetails, bool) {
	var out backgroundReceiptRenderDetails
	raw, err := json.Marshal(detailsObject(details))
	if err != nil || json.Unmarshal(raw, &out) != nil || out.ID == "" {
		return backgroundReceiptRenderDetails{}, false
	}
	return out, true
}

func renderBackgroundReceiptLines(receipt backgroundReceiptRenderDetails, width int) []string {
	theme := tui.ActiveTheme()
	icon, color := backgroundStatusVisual(receipt.Status)
	header := theme.Fg(color, icon+" ") + tui.ChalkBold("Background task started")
	header += "  " + theme.Fg("muted", receipt.ID)
	if receipt.Tool != "" {
		header += theme.Fg("dim", tui.ActiveSymbols().Symbol("sep.dot")+receipt.Tool)
	}
	return []string{
		clampAgentLine(header, width),
		clampAgentLine(theme.Fg("dim", "  Completion will arrive as a notification."), width),
		clampAgentLine(theme.Fg("dim", "  Use background_task list, output, or cancel to inspect or stop it."), width),
	}
}

func backgroundReceiptComponent(details any) extension.Component {
	receipt, _ := backgroundReceiptDetails(details)
	cachedWidth, cached := -1, []string(nil)
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		if width != cachedWidth {
			cached = renderBackgroundReceiptLines(receipt, width)
			cachedWidth = width
		}
		return cached
	}}
}

type backgroundTaskRenderItem struct {
	ID      string `json:"id"`
	Tool    string `json:"tool"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

type backgroundTaskRenderDetails struct {
	Action    string                     `json:"action"`
	Tasks     []backgroundTaskRenderItem `json:"tasks"`
	Task      backgroundTaskRenderItem   `json:"task"`
	Requested bool                       `json:"requested"`
}

func backgroundTaskDetails(details any) (backgroundTaskRenderDetails, bool) {
	var out backgroundTaskRenderDetails
	raw, err := json.Marshal(detailsObject(details))
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Action == "" {
		return backgroundTaskRenderDetails{}, false
	}
	return out, true
}

func backgroundTaskRenderCall(args json.RawMessage, _ extension.Theme, context extension.ToolRenderContext) extension.Component {
	fields := callFields(args, context)
	action, _ := stringField(fields, "action")
	id, _ := stringField(fields, "task_id")
	title := "Background Tasks"
	switch action {
	case "output":
		title = "Background Task Output"
	case "cancel":
		title = "Cancel Background Task"
	case "list":
		title = "List Background Tasks"
	}
	text := tui.ChalkBold(title)
	if id = hubSingleLine(id); id != "" {
		text += "  " + tui.ActiveTheme().Fg("muted", id)
	}
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		return []string{clampAgentLine(text, width)}
	}}
}

func backgroundTaskRenderResult(result extension.AgentToolResult, options extension.ToolRenderResultOptions, _ extension.Theme, context extension.ToolRenderContext) extension.Component {
	value := renderResultValue(result)
	details, ok := backgroundTaskDetails(value.Details)
	text := value.Text()
	cachedWidth, cached := -1, []string(nil)
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		if width == cachedWidth {
			return cached
		}
		var lines []string
		if ok {
			switch details.Action {
			case "list":
				lines = renderBackgroundTaskList(details.Tasks, width)
			case "output":
				lines = renderBackgroundTaskOutput(details.Task, text, options.Expanded, width)
			case "cancel":
				lines = renderBackgroundTaskCancel(details.Task, details.Requested, width)
			}
		}
		if len(lines) == 0 {
			lines = renderBackgroundTaskFallback(text, context.IsError, options.Expanded, width)
		}
		cached, cachedWidth = lines, width
		return cached
	}}
}

func renderBackgroundTaskList(tasks []backgroundTaskRenderItem, width int) []string {
	theme := tui.ActiveTheme()
	if len(tasks) == 0 {
		return []string{clampAgentLine(theme.Fg("dim", "No background tasks in this session."), width)}
	}
	lines := []string{clampAgentLine(tui.ChalkBold("Background tasks"), width)}
	for _, task := range tasks {
		icon, color := backgroundStatusVisual(task.Status)
		line := "  " + theme.Fg(color, icon+" ") + tui.ChalkBold(task.ID)
		line += "  " + theme.Fg("muted", task.Status+tui.ActiveSymbols().Symbol("sep.dot")+task.Tool)
		lines = append(lines, clampAgentLine(line, width))
		if summary := hubSingleLine(task.Summary); summary != "" {
			lines = append(lines, clampAgentLine(theme.Fg("dim", "    "+summary), width))
		}
	}
	return lines
}

func renderBackgroundTaskOutput(task backgroundTaskRenderItem, text string, expanded bool, width int) []string {
	theme := tui.ActiveTheme()
	icon, color := backgroundStatusVisual(task.Status)
	header := theme.Fg(color, icon+" ") + tui.ChalkBold(task.ID)
	header += "  " + theme.Fg("muted", task.Status+tui.ActiveSymbols().Symbol("sep.dot")+task.Tool)
	lines := []string{clampAgentLine(header, width)}
	if summary := hubSingleLine(task.Summary); summary != "" {
		lines = append(lines, clampAgentLine(theme.Fg("dim", "  "+summary), width))
	}
	output := backgroundOutputText(text)
	if output == "" {
		return append(lines, clampAgentLine(theme.Fg("dim", "  "+tui.ActiveSymbols().Symbol("tree.summaryHook")+" (no output yet)"), width))
	}
	return append(lines, renderBackgroundOutputBody(output, expanded, width)...)
}

func renderBackgroundTaskCancel(task backgroundTaskRenderItem, requested bool, width int) []string {
	theme := tui.ActiveTheme()
	icon, color := tui.ActiveSymbols().Symbol("status.stopped"), "warning"
	title := "Cancellation requested"
	if !requested {
		icon, color = backgroundStatusVisual(task.Status)
		title = "Already " + task.Status
	}
	header := theme.Fg(color, icon+" ") + tui.ChalkBold(title)
	if task.ID != "" {
		header += "  " + theme.Fg("muted", task.ID)
	}
	if task.Tool != "" {
		header += theme.Fg("dim", tui.ActiveSymbols().Symbol("sep.dot")+task.Tool)
	}
	lines := []string{clampAgentLine(header, width)}
	if requested {
		lines = append(lines, clampAgentLine(theme.Fg("dim", "  You will be notified when it exits."), width))
	}
	return lines
}

func renderBackgroundTaskFallback(text string, isError, expanded bool, width int) []string {
	theme := tui.ActiveTheme()
	symbols := tui.ActiveSymbols()
	icon, color := symbols.Symbol("status.check"), "success"
	if isError {
		icon, color = symbols.Symbol("status.cross"), "error"
	}
	lines := []string{clampAgentLine(theme.Fg(color, icon+" ")+tui.ChalkBold("Background task"), width)}
	if strings.TrimSpace(text) == "" {
		return append(lines, clampAgentLine(theme.Fg("dim", "  "+symbols.Symbol("tree.summaryHook")+" (empty)"), width))
	}
	return append(lines, renderBackgroundOutputBody(text, expanded, width)...)
}

func backgroundOutputText(text string) string {
	if strings.Contains(text, "output: (none yet)") {
		return ""
	}
	_, output, found := strings.Cut(text, "output:\n")
	if !found {
		return ""
	}
	return strings.TrimSpace(output)
}

func renderBackgroundOutputBody(output string, expanded bool, width int) []string {
	theme := tui.ActiveTheme()
	output = shellTextOutput(output)
	var body []string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		body = append(body, widthx.WrapTextWithAnsi(line, max(1, width-4))...)
	}
	hidden := 0
	if !expanded && len(body) > subagentResultPreviewLines {
		hidden = len(body) - subagentResultPreviewLines
		body = body[:subagentResultPreviewLines]
	}
	lines := make([]string, 0, len(body)+1)
	for _, line := range body {
		lines = append(lines, clampAgentLine(theme.Fg("dim", "  "+tui.ActiveSymbols().Symbol("tree.summaryHook")+" ")+line, width))
	}
	if hidden > 0 {
		lines = append(lines, clampAgentLine(theme.Fg("dim", fmt.Sprintf("    %s %d more lines (ctrl+o to expand)", tui.ActiveSymbols().Ellipsis(), hidden)), width))
	}
	return lines
}
