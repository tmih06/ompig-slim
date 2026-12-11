package codingagent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func transcriptRaw(t *testing.T, text string) json.RawMessage {
	t.Helper()
	return json.RawMessage(text)
}

func TestSubagentTranscriptUpdatesLiveAssistantWithoutDuplicatingBlocks(t *testing.T) {
	m, _ := observerFixture(t)
	view := newSubagentTranscriptView(m, false)
	first := []json.RawMessage{
		transcriptRaw(t, `{"role":"assistant","content":[{"type":"text","text":"Hel"}],"stopReason":"pending","timestamp":1}`),
	}
	view.sync(first, false)
	second := []json.RawMessage{
		transcriptRaw(t, `{"role":"assistant","content":[{"type":"text","text":"Hello"},{"type":"toolCall","id":"read-1","name":"read","arguments":{"path":"auth.go"}}],"stopReason":"toolUse","timestamp":1}`),
	}
	view.sync(second, false)
	rows := view.container.Render(80)
	plain := widthx.StripTerminalSequences(strings.Join(rows, "\n"))
	if strings.Count(plain, "Hello") != 1 {
		t.Fatalf("live assistant update duplicated its block: %q", plain)
	}
	if !strings.Contains(plain, "Read auth.go") {
		t.Fatalf("live assistant update did not mount the root tool card: %q", plain)
	}

	second = append(second, transcriptRaw(t, `{"role":"toolResult","toolCallId":"read-1","toolName":"read","content":[{"type":"text","text":"package auth\n"}],"details":{"path":"auth.go"},"timestamp":2}`))
	view.sync(second, false)
	rows = view.container.Render(80)
	plain = widthx.StripTerminalSequences(strings.Join(rows, "\n"))
	if !strings.Contains(plain, "✔ Read auth.go") {
		t.Fatalf("tool result did not complete the root tool card: %q", plain)
	}
	view.dispose()
}

func TestSubagentTranscriptRewritesRebuildInsteadOfMixingBlocks(t *testing.T) {
	m, _ := observerFixture(t)
	view := newSubagentTranscriptView(m, false)
	view.sync([]json.RawMessage{
		transcriptRaw(t, `{"role":"user","content":"before","timestamp":1}`),
		transcriptRaw(t, `{"role":"assistant","content":[{"type":"text","text":"old"}],"stopReason":"stop","timestamp":2}`),
	}, false)
	view.sync([]json.RawMessage{
		transcriptRaw(t, `{"role":"user","content":"after","timestamp":1}`),
	}, false)
	rows := view.container.Render(80)
	plain := widthx.StripTerminalSequences(strings.Join(rows, "\n"))
	if strings.Contains(plain, "before") || strings.Contains(plain, "old") || !strings.Contains(plain, "after") {
		t.Fatalf("transcript rewrite mixed old and new blocks: %q", plain)
	}
	view.dispose()
}
