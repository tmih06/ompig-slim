package codingagent

import (
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func workingTimeClockSeconds(border string) (int, bool) {
	match := regexp.MustCompile(`\b(\d+):(\d{2})\b`).FindStringSubmatch(border)
	if match == nil {
		return 0, false
	}
	minutes, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	seconds, err := strconv.Atoi(match[2])
	if err != nil {
		return 0, false
	}
	return minutes*60 + seconds, true
}

func TestWorkingTimeContinuesAcrossRetryWait(t *testing.T) {
	editor := tui.NewEditor()
	editor.EmbedWorkingStatus = true
	m := &InteractiveMode{
		chatContainer:   tui.NewContainer(),
		statusContainer: tui.NewContainer(),
		tuiInst:         tui.NewWithOutput(io.Discard, 120, 40),
		uiTaskCh:        make(chan func(), 8),
		editor:          editor,
		workingVisible:  true,
		workStart:       time.Now().Add(-8 * time.Second),
	}
	t.Cleanup(func() { m.clearStatusIndicator("") })
	border := func() string {
		return widthx.StripAnsi(editor.Render(120)[0])
	}

	m.handleAgentEvent(agent.AgentStartEvent{})
	initialBorder := border()
	if got, ok := workingTimeClockSeconds(initialBorder); !ok || got < 8 {
		t.Errorf("initial working clock = %ds, present %v, want at least 8s: %q", got, ok, initialBorder)
	}

	m.handleAgentEvent(agent.AgentEndEvent{WillRetry: true})
	m.handleAgentEvent(agent.AutoRetryStartEvent{Attempt: 1, MaxAttempts: 2, DelayMs: 3000, Reason: "fixture quota reset"})
	retryBorder := border()
	if !strings.Contains(retryBorder, "Waiting for fixture quota reset") {
		t.Fatalf("retry status missing from border: %q", retryBorder)
	}
	if got, ok := workingTimeClockSeconds(retryBorder); !ok || got < 8 {
		t.Errorf("retry clock = %ds, present %v, want at least 8s: %q", got, ok, retryBorder)
	}

	m.handleAgentEvent(agent.AutoRetryEndEvent{Success: true, Attempt: 1})
	m.handleAgentEvent(agent.AgentStartEvent{})
	continuedBorder := border()
	if !strings.Contains(continuedBorder, "Working") {
		t.Fatalf("working status missing after retry: %q", continuedBorder)
	}
	if got, ok := workingTimeClockSeconds(continuedBorder); !ok || got < 8 {
		t.Errorf("continued working clock = %ds, present %v, want at least 8s: %q", got, ok, continuedBorder)
	}
}
