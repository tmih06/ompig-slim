package loopguard

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	verifyCustomType   = "unverified-edits-reminder"
	maxVerifyNudges    = 2
	maxVerifyPaths     = 5
	minVerifyToolTurns = 3
)

// verifyTracker remembers modified non-doc files that have not yet been
// followed by a successful shell verification command in the current run.
type verifyTracker struct {
	unverified        map[string]struct{}
	toolTurns         int
	sawShell          bool
	nudges            int
	nudgedBatch       bool
	lastAssistantText string
}

func (v *verifyTracker) reset() {
	*v = verifyTracker{}
}

func (v *verifyTracker) observe(event extension.TurnEndEvent) {
	v.lastAssistantText = assistantVisibleText(event.Message.Assistant)
	calls := assistantToolCalls(event.Message.Assistant)
	if len(calls) == 0 {
		return
	}
	v.toolTurns++
	byID := make(map[string]agent.ToolResultMessage, len(event.ToolResults))
	for _, result := range event.ToolResults {
		byID[result.ToolCallID] = result
	}
	for _, call := range calls {
		result, ok := byID[call.ID]
		if !ok {
			continue
		}
		if call.Name == toolCodemode {
			if result.NestedCalls == nil {
				continue
			}
			for _, nested := range result.NestedCalls.Calls {
				if isShellTool(nested.Name) {
					v.sawShell = true
				}
				if nested.Status != ai.NestedToolCallOK {
					continue
				}
				v.applyAction(nested.Name, nested.Arguments)
			}
			continue
		}
		if isShellTool(call.Name) {
			v.sawShell = true
		}
		if result.IsError {
			continue
		}
		v.applyAction(call.Name, call.Arguments)
	}
}

func (v *verifyTracker) applyAction(tool string, args map[string]any) {
	switch {
	case isShellTool(tool):
		if len(v.unverified) > 0 {
			clear(v.unverified)
			v.nudgedBatch = false
		}
	case tool == toolEdit || tool == toolWrite:
		path, ok := cleanPathArg(args)
		if !ok || isDocOnlyPath(path) {
			return
		}
		if v.unverified == nil {
			v.unverified = map[string]struct{}{}
		}
		v.unverified[summarize(path, 200)] = struct{}{}
		v.nudgedBatch = false
	}
}

func isShellTool(name string) bool {
	return name == "bash" || name == "powershell"
}

func (v *verifyTracker) beforeSettle(event *extension.AgentBeforeSettleEvent) (extension.AgentBeforeSettleEventResult, bool) {
	if event == nil || event.Outcome != extension.AgentActivityCompleted || event.Continue {
		return extension.AgentBeforeSettleEventResult{}, false
	}
	if len(v.unverified) == 0 || v.nudgedBatch || v.nudges >= maxVerifyNudges {
		return extension.AgentBeforeSettleEventResult{}, false
	}
	if !v.sawShell && v.toolTurns < minVerifyToolTurns {
		return extension.AgentBeforeSettleEventResult{}, false
	}
	if endsWithQuestion(v.lastAssistantText) {
		return extension.AgentBeforeSettleEventResult{}, false
	}
	paths := make([]string, 0, len(v.unverified))
	for path := range v.unverified {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	v.nudges++
	v.nudgedBatch = true
	entries := append([]extension.SessionBoundaryDraft(nil), event.Entries...)
	entries = append(entries, extension.SessionBoundaryDraft{
		Type:       extension.SessionBoundaryDraftCustomMessage,
		CustomType: verifyCustomType,
		Content:    renderVerifyReminder(paths),
		Details:    map[string]any{"paths": paths, "nudge": v.nudges},
	})
	continueTurn := true
	return extension.AgentBeforeSettleEventResult{
		Entries:  &entries,
		Continue: &continueTurn,
	}, true
}

func renderVerifyReminder(paths []string) string {
	shown := paths
	extra := ""
	if len(shown) > maxVerifyPaths {
		extra = fmt.Sprintf(" (and %d more)", len(shown)-maxVerifyPaths)
		shown = shown[:maxVerifyPaths]
	}
	return fmt.Sprintf(
		"<system-interrupt reason=\"unverified_edits\">\nYou modified %s%s without running a shell verification check afterward.\n\nBefore finishing, run the relevant tests or executable checks against every requirement and edge case, and fix any failures. If no check can be run in this environment, briefly explain why and finish.\n</system-interrupt>",
		strings.Join(shown, ", "), extra,
	)
}

func cleanPathArg(args map[string]any) (string, bool) {
	if args == nil {
		return "", false
	}
	path, ok := args["path"].(string)
	if !ok || strings.TrimSpace(path) == "" {
		return "", false
	}
	return filepath.Clean(path), true
}

func isDocOnlyPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".txt", ".rst", ".adoc":
		return true
	default:
		return false
	}
}

func assistantToolCalls(message *agent.AssistantMessage) []ai.ToolCall {
	if message == nil {
		return nil
	}
	var calls []ai.ToolCall
	for _, block := range message.Content {
		if call, ok := block.(ai.ToolCall); ok {
			calls = append(calls, call)
		}
	}
	return calls
}

func assistantVisibleText(message *agent.AssistantMessage) string {
	if message == nil {
		return ""
	}
	var text strings.Builder
	for _, block := range message.Content {
		if part, ok := block.(ai.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

func endsWithQuestion(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasSuffix(trimmed, "?")
}
