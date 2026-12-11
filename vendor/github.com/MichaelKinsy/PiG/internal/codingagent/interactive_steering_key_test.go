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

func TestSteerKeyQueuesDraftInSteeringLane(t *testing.T) {
	mode := resetWiringTest(t, nil)
	queuedAgent, err := agent.NewAgent(agent.AgentOptions{StreamFn: func(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		panic("queued input must not start a model stream")
	}})
	if err != nil {
		t.Fatal(err)
	}
	mode.agent = queuedAgent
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

func TestQueueHintShowsSteerKey(t *testing.T) {
	previous := tui.GetTUIKeybindings()
	tui.SetKeybindings(tui.NewKeybindingsManager(keybindingDefinitions(), nil))
	t.Cleanup(func() { tui.SetKeybindings(previous) })

	line := strings.Join(queueHintLine{resetWiringTest(t, nil)}.Render(120), "\n")
	want := tui.FormatKeyText("alt+m", true) + " steers immediately"
	if !strings.Contains(widthx.StripAnsi(line), want) {
		t.Fatalf("queue hint missing %q: %q", want, widthx.StripAnsi(line))
	}
}
