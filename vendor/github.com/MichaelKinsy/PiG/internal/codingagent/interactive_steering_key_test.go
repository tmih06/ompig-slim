package codingagent

import (
	"context"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func testSteeringAgent(t *testing.T) *agent.Agent {
	t.Helper()
	queuedAgent, err := agent.NewAgent(agent.AgentOptions{StreamFn: func(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		panic("queued input must not start a model stream")
	}})
	if err != nil {
		t.Fatal(err)
	}
	return queuedAgent
}

func TestSteerKeyQueuesDraftInSteeringLane(t *testing.T) {
	mode := resetWiringTest(t, nil)
	mode.agent = testSteeringAgent(t)
	mode.turnActive.Store(true)
	t.Cleanup(func() { mode.turnActive.Store(false) })
	mode.editor.SetText("change direction now")

	if err := mode.handleEditorAction(context.Background(), actionSteer, "\x1bm"); err != nil {
		t.Fatal(err)
	}
	steering, followUps := mode.agent.PendingMessages()
	if len(steering) != 1 || len(followUps) != 0 {
		t.Fatalf("queued %d steering and %d follow-up messages", len(steering), len(followUps))
	}
	if got := queuedMessageSource(steering[0]); got != "change direction now" {
		t.Fatalf("steering text = %q", got)
	}
	if got := mode.editor.Text(); got != "" {
		t.Fatalf("draft remained in editor: %q", got)
	}
}

func TestSteerKeyWhileIdleSubmits(t *testing.T) {
	mode := resetWiringTest(t, nil)
	var submitted []string
	mode.editor.OnSubmit = func(text string) { submitted = append(submitted, text) }
	mode.editor.SetText("ordinary prompt")

	if err := mode.handleEditorAction(context.Background(), actionSteer, "\x1bm"); err != nil {
		t.Fatal(err)
	}
	if len(submitted) != 1 || submitted[0] != "ordinary prompt" {
		t.Fatalf("submitted %q", submitted)
	}
	if got := mode.editor.Text(); got != "" {
		t.Fatalf("draft remained in editor: %q", got)
	}
}

func TestSteerKeyDuringCompactionQueuesSteering(t *testing.T) {
	mode := resetWiringTest(t, nil)
	mode.slashRegistry = NewSlashRegistry()
	mode.isCompacting = true
	mode.editor.SetText("redirect after compacting")

	if err := mode.handleEditorAction(context.Background(), actionSteer, "\x1bm"); err != nil {
		t.Fatal(err)
	}
	if len(mode.compactionQueue) != 1 {
		t.Fatalf("compaction queue length = %d", len(mode.compactionQueue))
	}
	queued := mode.compactionQueue[0]
	if queued.text != "redirect after compacting" || queued.mode != compactionQueueSteer {
		t.Fatalf("compaction queued %+v", queued)
	}
}

func TestCollapsedStartupHelpShowsSteerHint(t *testing.T) {
	bindings := tui.NewKeybindingsManager(keybindingDefinitions(), nil)
	lines := drawBuiltInHeader(builtInHeaderKey{
		width: 120, theme: tui.ActiveTheme(), bindings: bindings, showLogo: false,
	}, bindings)
	text := widthx.StripAnsi(strings.Join(lines, "\n"))
	want := tui.FormatKeyText("alt+m", false) + " steer"
	if !strings.Contains(text, want) {
		t.Fatalf("collapsed startup help missing steering hint %q: %q", want, text)
	}
}
