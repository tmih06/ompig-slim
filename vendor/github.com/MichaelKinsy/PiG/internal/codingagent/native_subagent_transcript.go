package codingagent

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// subagentTranscriptBlock is one root-transcript component replayed inside the
// subagent inspector. Keeping the component, rather than flattening the message
// to styled text once, preserves the root conversation's markdown, user bubble,
// tool-card, expansion, and theme behavior.
type subagentTranscriptBlock struct {
	component    tui.Component
	disposable   interface{ Dispose() }
	expandable   interface{ SetExpanded(bool) }
	messageIndex int
}

// subagentTranscriptView incrementally replays a subagent JSONL transcript with
// the same components InteractiveMode mounts for the root conversation.
type subagentTranscriptView struct {
	m            *InteractiveMode
	blocks       []*subagentTranscriptBlock
	raws         []json.RawMessage
	assistants   map[int]*tui.AssistantMessageComponent
	pendingCalls map[string]ai.ToolCall
	tools        map[string]*tui.ToolExecutionComponent
	expanded     bool
}

func newSubagentTranscriptView(m *InteractiveMode, expanded bool) *subagentTranscriptView {
	return &subagentTranscriptView{
		m:            m,
		assistants:   map[int]*tui.AssistantMessageComponent{},
		pendingCalls: map[string]ai.ToolCall{},
		tools:        map[string]*tui.ToolExecutionComponent{},
		expanded:     expanded,
	}
}

func (v *subagentTranscriptView) dispose() {
	for _, block := range v.blocks {
		if block.disposable != nil {
			block.disposable.Dispose()
		}
	}
	v.blocks = nil
	v.raws = nil
	v.assistants = map[int]*tui.AssistantMessageComponent{}
	v.pendingCalls = map[string]ai.ToolCall{}
	v.tools = map[string]*tui.ToolExecutionComponent{}
}

func (v *subagentTranscriptView) rebuild(messages []json.RawMessage) {
	v.dispose()
	v.appendFrom(messages, 0)
}

func (v *subagentTranscriptView) sync(messages []json.RawMessage, expanded bool) {
	if expanded != v.expanded {
		v.expanded = expanded
		for _, block := range v.blocks {
			if block.expandable != nil {
				block.expandable.SetExpanded(expanded)
			}
		}
	}
	if len(messages) < len(v.raws) {
		v.rebuild(messages)
		return
	}
	for i := 0; i < len(v.raws); i++ {
		if bytes.Equal(v.raws[i], messages[i]) {
			continue
		}
		// The manager exposes the live assistant as a replaceable final partial.
		// Any other mutation is a rewrite, which restarts the projection.
		if i != len(messages)-1 || !v.updateLastAssistant(i, messages[i]) {
			v.rebuild(messages)
			return
		}
		v.raws[i] = slices.Clone(messages[i])
	}
	v.appendFrom(messages, len(v.raws))
}

func (v *subagentTranscriptView) appendFrom(messages []json.RawMessage, start int) {
	for i := start; i < len(messages); i++ {
		var msg agent.AgentMessage
		if json.Unmarshal(messages[i], &msg) == nil {
			v.appendMessage(i, msg)
		}
		v.raws = append(v.raws, slices.Clone(messages[i]))
	}
}

func (v *subagentTranscriptView) updateLastAssistant(index int, raw json.RawMessage) bool {
	block := v.assistants[index]
	if block == nil {
		return false
	}
	var msg agent.AgentMessage
	if json.Unmarshal(raw, &msg) != nil || msg.Assistant == nil {
		return false
	}
	updateAssistantMessageBlock(block, msg.Assistant)
	for _, content := range msg.Assistant.Content {
		call, ok := content.(ai.ToolCall)
		if !ok {
			continue
		}
		if card := v.tools[call.ID]; card != nil {
			args, _ := jsonNoEscape(call.Arguments)
			card.UpdateArgs(json.RawMessage(args))
			if msg.Assistant.StopReason != ai.StopReasonPending {
				card.SetArgsComplete()
			}
			continue
		}
		v.appendToolCall(index, msg.Assistant, call)
	}
	return true
}

func (v *subagentTranscriptView) addBlock(component tui.Component, disposable interface{ Dispose() }, messageIndex int) {
	if expandable, ok := component.(interface{ SetExpanded(bool) }); ok {
		expandable.SetExpanded(v.expanded)
	}
	block := &subagentTranscriptBlock{component: component, disposable: disposable, messageIndex: messageIndex}
	if expandable, ok := component.(interface{ SetExpanded(bool) }); ok {
		block.expandable = expandable
	}
	v.blocks = append(v.blocks, block)
}

func (v *subagentTranscriptView) appendMessage(index int, msg agent.AgentMessage) {
	switch {
	case msg.User != nil:
		text := extractAgentMessageText(msg)
		if text == "" {
			return
		}
		block, mentionRows := v.m.makeTranscriptUserMessageBlock(msg, text, messageMeta{}, v.expanded)
		v.addBlock(block, block, index)
		if len(mentionRows) > 0 {
			v.addBlock(&fileMentionCard{mentions: mentionRows, outputPad: v.m.outputPad}, nil, index)
		}
	case msg.Assistant != nil:
		block := v.m.makeAssistantMessageBlock(messageMeta{})
		block.FinishStreaming()
		updateAssistantMessageBlock(block, msg.Assistant)
		v.assistants[index] = block
		v.addBlock(block, block, index)
		for _, content := range msg.Assistant.Content {
			call, ok := content.(ai.ToolCall)
			if ok {
				v.appendToolCall(index, msg.Assistant, call)
			}
		}
	case msg.ToolResult != nil:
		result := msg.ToolResult
		call, pending := v.pendingCalls[result.ToolCallID]
		if !pending {
			return
		}
		delete(v.pendingCalls, result.ToolCallID)
		if card := v.tools[result.ToolCallID]; card != nil {
			applyRestoredToolResult(card, call, result)
		}
	case msg.Role() == agent.RoleBashExecution:
		command, _ := msg.Custom["command"].(string)
		excludeFromContext, _ := msg.Custom["excludeFromContext"].(bool)
		block := tui.NewBashExecutionComponent(command, v.m.tuiInst, excludeFromContext, v.m.outputPad)
		if output, _ := msg.Custom["output"].(string); output != "" {
			block.AppendOutput(output)
		}
		var exitCode *int
		if code, ok := msg.Custom["exitCode"].(float64); ok {
			value := int(code)
			exitCode = &value
		}
		cancelled, _ := msg.Custom["cancelled"].(bool)
		truncated, _ := msg.Custom["truncated"].(bool)
		fullOutputPath, _ := msg.Custom["fullOutputPath"].(string)
		var truncationResult *tui.TruncationResult
		if truncated {
			truncationResult = &tui.TruncationResult{Truncated: true}
		}
		block.SetComplete(exitCode, cancelled, truncationResult, fullOutputPath)
		v.addBlock(block, nil, index)
	case msg.Role() == agent.RoleCompactionSummary:
		summary, _ := msg.Custom["summary"].(string)
		tokensBefore, _ := msg.Custom["tokensBefore"].(float64)
		component := tui.NewCompactionSummaryMessageComponent(tui.CompactionSummaryMessage{Summary: summary, TokensBefore: int(tokensBefore)}, v.m.markdownThemeWithSettings(), v.m.outputPad)
		v.addBlock(component, nil, index)
	case msg.Role() == agent.RoleBranchSummary:
		summary, _ := msg.Custom["summary"].(string)
		component := tui.NewBranchSummaryMessageComponent(tui.BranchSummaryMessage{Summary: summary}, v.m.markdownThemeWithSettings(), v.m.outputPad)
		v.addBlock(component, nil, index)
	}
}

func (v *subagentTranscriptView) appendToolCall(messageIndex int, message *agent.AssistantMessage, call ai.ToolCall) {
	args, _ := jsonNoEscape(call.Arguments)
	rawArgs := json.RawMessage(args)
	card := v.m.makeToolCard(call.Name, call.ID, rawArgs)
	if message.StopReason != ai.StopReasonPending {
		card.SetArgsComplete()
	}
	card.BodyRenderer = toolBodyRendererForCall(call, agent.AgentToolResult{}, nil)
	v.m.applyTranscriptToolPresentation(card, call.ID, call.Name, rawArgs, false)
	card.SetExpanded(v.expanded)
	pending := true
	switch message.StopReason {
	case ai.StopReasonAborted:
		abortedText := v.m.abortedMessageText()
		result := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: abortedText}}, IsError: true}
		card.BodyRenderer = toolBodyRendererForCall(call, result, nil)
		card.SetResultValue(result)
		card.SetResult(abortedText, true, 0)
		card.MarkAborted()
		pending = false
	case ai.StopReasonError:
		errorMessage := message.ErrorMessage
		if errorMessage == "" {
			errorMessage = "Error"
		}
		result := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: errorMessage}}, IsError: true}
		card.BodyRenderer = toolBodyRendererForCall(call, result, nil)
		card.SetResultValue(result)
		card.SetResult(errorMessage, true, 0)
		pending = false
	}
	if pending {
		v.pendingCalls[call.ID] = call
	}
	v.tools[call.ID] = card
	v.addBlock(card, nil, messageIndex)
}

// render paints blocks in the root transcript's component form and then applies
// the upstream Agent Hub transcript spacing rule: bare edge rows are trimmed and
// visible blocks are separated by one blank row. It also reports the first row
// of each source message so hub activity can reveal its exact transcript entry.
func (v *subagentTranscriptView) render(width int) ([]string, map[int]int) {
	var rows []string
	messageRows := map[int]int{}
	for _, block := range v.blocks {
		painted := block.component.Render(width)
		start, end := 0, len(painted)
		for start < end && bareTranscriptRow(painted[start]) {
			start++
		}
		for end > start && bareTranscriptRow(painted[end-1]) {
			end--
		}
		if start == end {
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, "")
		}
		if _, ok := messageRows[block.messageIndex]; !ok {
			messageRows[block.messageIndex] = len(rows)
		}
		rows = append(rows, painted[start:end]...)
	}
	return rows, messageRows
}

func bareTranscriptRow(row string) bool {
	return !strings.Contains(row, "\x1b[48") && strings.TrimSpace(widthx.StripTerminalSequences(row)) == ""
}
