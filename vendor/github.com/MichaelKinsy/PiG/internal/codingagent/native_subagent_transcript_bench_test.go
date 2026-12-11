package codingagent

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

func benchmarkSubagentTranscriptMessages(turns int) []json.RawMessage {
	messages := []json.RawMessage{json.RawMessage(`{"role":"user","content":"inspect the implementation","timestamp":1}`)}
	for i := 0; i < turns; i++ {
		messages = append(messages,
			json.RawMessage(fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":"inspection step %d"},{"type":"toolCall","id":"read-%d","name":"read","arguments":{"path":"auth.go"}}],"stopReason":"toolUse","timestamp":%d}`, i, i, i*2+2)),
			json.RawMessage(fmt.Sprintf(`{"role":"toolResult","toolCallId":"read-%d","toolName":"read","content":[{"type":"text","text":"package auth\n"}],"details":{"path":"auth.go"},"timestamp":%d}`, i, i*2+3)),
		)
	}
	messages = append(messages, json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"pending","timestamp":1000}`))
	return messages
}

func BenchmarkSubagentTranscriptLiveRepaint(b *testing.B) {
	m := &InteractiveMode{tuiInst: tui.NewWithOutput(io.Discard, 100, 24)}
	messages := benchmarkSubagentTranscriptMessages(30)
	view := newSubagentTranscriptView(m, false)
	b.Cleanup(view.dispose)
	view.sync(messages, false)
	lines := view.container.Render(100)
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		messages[len(messages)-1] = json.RawMessage(fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":"partial %d"}],"stopReason":"pending","timestamp":1000}`, i))
		i++
		view.sync(messages, false)
		lines = view.container.Render(100)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "partial") {
		b.Fatal("repaint omitted the live assistant partial")
	}
}
