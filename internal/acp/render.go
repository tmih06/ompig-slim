package acp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable/tools"
)

// ACP tool kinds the bridge treats specially.
const (
	kindExecute = "execute"
	kindRead    = "read"
	kindEdit    = "edit"
	kindDelete  = "delete"
	kindMove    = "move"
)

const contentThinking = "thinking"

// toolKinds are the ACP tool kinds, in the order their cards are registered.
func toolKinds() []string {
	return []string{kindExecute, kindRead, kindEdit, kindDelete, kindMove, "search", "fetch", "think", "other"}
}

// toolName is the display name of a harness tool call of an ACP kind. The
// names are distinct from ompig-slim's own tools, so a harness call can never
// run a local tool, and the TUI draws the common kinds with built-in cards.
func toolName(kind string) string {
	switch kind {
	case kindExecute:
		return "Bash"
	case kindRead:
		return "Read"
	case kindEdit:
		return "Edit"
	case kindDelete:
		return "Delete"
	case kindMove:
		return "Move"
	case "search":
		return "Search"
	case "fetch":
		return "Fetch"
	case "think":
		return "Think"
	}
	return "Tool"
}

// builtInRenderer names the built-in card that draws a harness tool kind.
func builtInRenderer(kind string) string {
	switch kind {
	case kindExecute:
		return "bash"
	case kindRead, kindEdit:
		return kind
	}
	return ""
}

// toolArguments is the pi-side argument object recorded for a harness call: the
// fields the built-in renderers read, plus the harness's own title and input.
func toolArguments(track toolTrack) ai.JsonObject {
	var input map[string]any
	if json.Unmarshal(track.rawInput, &input) != nil {
		input = nil
	}
	args := ai.JsonObject{}
	switch track.kind {
	case kindExecute:
		command := firstString(input, "command", "cmd", "CommandLine", "commandLine", "script")
		if command == "" {
			command = track.title
		}
		args["command"] = command
		if track.title != "" && track.title != command {
			args["description"] = track.title
		}
		return args
	case kindRead, kindEdit, kindDelete, kindMove:
		path := ""
		if len(track.locations) > 0 {
			path = track.locations[0].Path
		}
		if path == "" {
			path = firstString(input, "file_path", "path", "filePath", "AbsolutePath", "TargetFile", "filename")
		}
		if path != "" {
			args["path"] = path
		}
	}
	if track.title != "" {
		args["title"] = track.title
	}
	if len(input) > 0 && track.kind != kindEdit {
		args["input"] = input
	}
	return args
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		switch value := values[key].(type) {
		case string:
			if value != "" {
				return value
			}
		case []any:
			parts := make([]string, 0, len(value))
			for _, part := range value {
				if text, ok := part.(string); ok {
					parts = append(parts, text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, " ")
			}
		}
	}
	return ""
}

const maxToolResultChars = 60000

// toolResult is the pi tool result of a harness call: its text output, and a
// unified diff for edits so the Edit card renders it.
func toolResult(track toolTrack) ai.ExternalToolResult {
	texts := []string{}
	diffs := []string{}
	for _, item := range track.content {
		switch item.Type {
		case "content":
			if item.Content == nil {
				continue
			}
			switch {
			case item.Content.Text != "":
				texts = append(texts, item.Content.Text)
			case item.Content.Resource != nil && item.Content.Resource.Text != "":
				texts = append(texts, item.Content.Resource.Text)
			}
		case "diff":
			old := ""
			if item.OldText != nil {
				old = *item.OldText
			}
			diff, _ := tools.GenerateDiffString(old, item.NewText)
			if diff != "" {
				diffs = append(diffs, diff)
			}
			verb := "Edited"
			if item.OldText == nil {
				verb = "Wrote"
			}
			texts = append(texts, verb+" "+item.Path)
		}
	}
	if len(texts) == 0 {
		if output := rawOutputText(track.rawOutput); output != "" {
			texts = append(texts, output)
		}
	}
	text := strings.Join(texts, "\n")
	if strings.TrimSpace(text) == "" {
		switch track.status {
		case statusFailed:
			text = "Failed"
		case statusCompleted:
			text = "Done"
		default:
			text = "The harness ended its turn before this tool reported a result."
		}
	}
	result := ai.ExternalToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: trimmed(text, maxToolResultChars)}}, IsError: track.status == statusFailed}
	if len(diffs) > 0 {
		result.Details = map[string]any{"diff": strings.Join(diffs, "\n")}
	}
	return result
}

func rawOutputText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == jsonNull {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var object map[string]any
	if json.Unmarshal(raw, &object) == nil {
		if output := firstString(object, "output", "stdout", "content", "result", "text", "formatted_output"); output != "" {
			return output
		}
	}
	return string(raw)
}

// messageFingerprint identifies a transcript message across requests.
func messageFingerprint(message ai.Message) string {
	switch m := message.(type) {
	case ai.UserMessage:
		return fmt.Sprintf("user:%d:%d", m.Timestamp, len(userText(m.Content)))
	case *ai.UserMessage:
		return messageFingerprint(*m)
	case ai.AssistantMessage:
		return fmt.Sprintf("assistant:%d:%s", m.Timestamp, m.ResponseID)
	case *ai.AssistantMessage:
		return messageFingerprint(*m)
	case ai.ToolResultMessage:
		return fmt.Sprintf("tool:%d:%s", m.Timestamp, m.ToolCallID)
	case *ai.ToolResultMessage:
		return messageFingerprint(*m)
	case ai.SystemMessage:
		return fmt.Sprintf("system:%d", m.Timestamp)
	case *ai.SystemMessage:
		return messageFingerprint(*m)
	}
	return ""
}

func userText(content ai.UserContent) string {
	switch c := content.(type) {
	case ai.UserText:
		return string(c)
	case ai.UserContentBlocks:
		parts := []string{}
		for _, block := range c {
			if text, ok := block.(ai.TextContent); ok {
				parts = append(parts, text.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func userImages(content ai.UserContent) []ai.ImageContent {
	blocks, ok := content.(ai.UserContentBlocks)
	if !ok {
		return nil
	}
	images := []ai.ImageContent{}
	for _, block := range blocks {
		if image, ok := block.(ai.ImageContent); ok {
			images = append(images, image)
		}
	}
	return images
}

func systemText(content ai.SystemContent) string {
	switch c := content.(type) {
	case ai.SystemText:
		return string(c)
	case ai.SystemTextBlocks:
		parts := []string{}
		for _, block := range c {
			parts = append(parts, block.Text)
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// asUser returns the user message a transcript entry is, if it is one.
func asUser(message ai.Message) (ai.UserMessage, bool) {
	switch m := message.(type) {
	case ai.UserMessage:
		return m, true
	case *ai.UserMessage:
		return *m, true
	}
	return ai.UserMessage{}, false
}

// renderHistory writes transcript messages the harness has not seen as a plain
// text record: what was said, what tools ran, and what they returned.
func renderHistory(messages []ai.Message) string {
	var out strings.Builder
	for _, message := range messages {
		switch m := message.(type) {
		case ai.UserMessage:
			renderUser(&out, m)
		case *ai.UserMessage:
			renderUser(&out, *m)
		case ai.AssistantMessage:
			renderAssistant(&out, m)
		case *ai.AssistantMessage:
			renderAssistant(&out, *m)
		case ai.ToolResultMessage:
			renderToolResult(&out, m)
		case *ai.ToolResultMessage:
			renderToolResult(&out, *m)
		}
	}
	return out.String()
}

func renderUser(out *strings.Builder, m ai.UserMessage) {
	text := userText(m.Content)
	if images := len(userImages(m.Content)); images > 0 {
		text += fmt.Sprintf("\n[%d image(s) attached]", images)
	}
	fmt.Fprintf(out, "[user]\n%s\n\n", trimmed(text, 20000))
}

func renderAssistant(out *strings.Builder, m ai.AssistantMessage) {
	if len(m.Content) == 0 {
		return
	}
	fmt.Fprintf(out, "[assistant · %s/%s]\n", m.Provider, m.Model)
	for _, block := range m.Content {
		switch b := block.(type) {
		case ai.TextContent:
			if strings.TrimSpace(b.Text) != "" {
				out.WriteString(trimmed(b.Text, 20000) + "\n")
			}
		case ai.ToolCall:
			args, err := json.Marshal(b.Arguments)
			if err != nil {
				args = []byte("{}")
			}
			fmt.Fprintf(out, "→ called %s %s\n", b.Name, trimmed(string(args), 2000))
		}
	}
	out.WriteString("\n")
}

func renderToolResult(out *strings.Builder, m ai.ToolResultMessage) {
	parts := []string{}
	for _, block := range m.Content {
		if text, ok := block.(ai.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	status := "result"
	if m.IsError {
		status = "error"
	}
	fmt.Fprintf(out, "[%s %s]\n%s\n\n", m.ToolName, status, trimmed(strings.Join(parts, "\n"), 4000))
}

// buildPrompt is the ACP prompt for one turn: unseen history as a context
// block, then the user's new messages.
func buildPrompt(history, users []ai.Message, preamble string, caps agentCapabilities) []contentBlock {
	blocks := []contentBlock{}
	if preamble != "" {
		blocks = append(blocks, contentBlock{Type: contentText, Text: preamble})
	}
	if record := strings.TrimSpace(renderHistory(history)); record != "" {
		blocks = append(blocks, contentBlock{Type: contentText, Text: "<conversation_history>\nThe conversation so far, including turns another model or tool handled. You did not see these turns; use them as context and do not repeat finished work.\n\n" + record + "\n</conversation_history>"})
	}
	for _, message := range users {
		user, ok := asUser(message)
		if !ok {
			continue
		}
		if text := userText(user.Content); text != "" {
			blocks = append(blocks, contentBlock{Type: contentText, Text: text})
		}
		for _, image := range userImages(user.Content) {
			if caps.PromptCapabilities.Image {
				blocks = append(blocks, contentBlock{Type: "image", MimeType: image.MimeType, Data: image.Data})
			} else {
				blocks = append(blocks, contentBlock{Type: contentText, Text: "[an image was attached, but this harness does not accept images]"})
			}
		}
	}
	if len(users) == 0 {
		blocks = append(blocks, contentBlock{Type: contentText, Text: "Continue."})
	}
	return blocks
}

// messageWriter publishes one assistant message on a stream as it is built.
type messageWriter struct {
	stream       *ai.AssistantMessageEventStream
	msg          ai.AssistantMessage
	started      bool
	open         string // contentText or contentThinking while a block is open
	buf          strings.Builder
	broken       bool
	replayUnsafe bool
}

func newMessageWriter(stream *ai.AssistantMessageEventStream, model *ai.Model, responseID string) *messageWriter {
	return &messageWriter{stream: stream, msg: ai.AssistantMessage{
		Content: []ai.AssistantContentBlock{}, API: ai.APIACP, Provider: model.ProviderMeta.ProviderID, Model: model.ID,
		ResponseID: responseID, StopReason: ai.StopReasonPending, Timestamp: time.Now().UnixMilli(),
	}}
}

func (w *messageWriter) partial() *ai.AssistantMessage {
	snapshot := w.msg
	snapshot.Content = slices.Clone(w.msg.Content)
	return &snapshot
}

// push publishes an event. A rejected event ends the stream with the
// rejection as the response's error, so the turn fails visibly instead of
// hanging on a stream that will never terminate.
func (w *messageWriter) push(event ai.AssistantMessageEvent) {
	if w.broken {
		return
	}
	if err := w.stream.Push(event); err != nil {
		w.broken = true
		failed := *w.partial()
		failed.StopReason = ai.StopReasonError
		failed.ErrorMessage = "acp: " + err.Error()
		w.stream.End(&failed)
	}
}

// diagnose records a non-fatal problem on the response, such as a harness
// session that could not be closed.
func (w *messageWriter) diagnose(kind string, err error) {
	if err != nil {
		w.msg.Diagnostics = append(w.msg.Diagnostics, ai.AssistantMessageDiagnostic{Type: kind, Error: &ai.DiagnosticErrorInfo{Message: err.Error()}})
	}
}

func (w *messageWriter) start() {
	if !w.started {
		w.started = true
		w.push(ai.StartEvent{Partial: w.partial()})
	}
}

func (w *messageWriter) delta(kind, text string) {
	w.start()
	if w.open != kind {
		w.closeBlock()
		w.open = kind
		w.buf.Reset()
		index := len(w.msg.Content)
		if kind == contentText {
			w.msg.Content = append(w.msg.Content, ai.TextContent{})
			w.push(ai.TextStartEvent{ContentIndex: index, Partial: w.partial()})
		} else {
			w.msg.Content = append(w.msg.Content, ai.ThinkingContent{})
			w.push(ai.ThinkingStartEvent{ContentIndex: index, Partial: w.partial()})
		}
	}
	w.buf.WriteString(text)
	index := len(w.msg.Content) - 1
	if kind == contentText {
		w.msg.Content[index] = ai.TextContent{Text: w.buf.String()}
		w.push(ai.TextDeltaEvent{ContentIndex: index, Delta: text, Partial: w.partial()})
	} else {
		w.msg.Content[index] = ai.ThinkingContent{Thinking: w.buf.String()}
		w.push(ai.ThinkingDeltaEvent{ContentIndex: index, Delta: text, Partial: w.partial()})
	}
}

func (w *messageWriter) closeBlock() {
	if w.open == "" {
		return
	}
	index := len(w.msg.Content) - 1
	if w.open == contentText {
		w.push(ai.TextEndEvent{ContentIndex: index, Content: w.buf.String(), Partial: w.partial()})
	} else {
		w.push(ai.ThinkingEndEvent{ContentIndex: index, Content: w.buf.String(), Partial: w.partial()})
	}
	w.open = ""
}

func (w *messageWriter) toolCall(call ai.ToolCall) {
	w.start()
	w.closeBlock()
	index := len(w.msg.Content)
	w.msg.Content = append(w.msg.Content, call)
	w.push(ai.ToolCallStartEvent{ContentIndex: index, Partial: w.partial()})
	if args, err := json.Marshal(call.Arguments); err == nil {
		w.push(ai.ToolCallDeltaEvent{ContentIndex: index, Delta: string(args), Partial: w.partial()})
	}
	w.push(ai.ToolCallEndEvent{ContentIndex: index, ToolCall: call, Partial: w.partial()})
}

func (w *messageWriter) done(reason ai.StopReason, usage ai.Usage) {
	w.closeBlock()
	w.start()
	w.msg.StopReason, w.msg.Usage = reason, usage
	w.push(ai.DoneEvent{Reason: reason, Message: &w.msg})
}

func (w *messageWriter) fail(reason ai.StopReason, err error) {
	w.closeBlock()
	w.start()
	w.msg.StopReason = reason
	w.msg.ErrorMessage = err.Error()
	w.msg.ReplayUnsafe = w.replayUnsafe
	w.push(ai.ErrorEvent{Reason: reason, Error: &w.msg})
}
