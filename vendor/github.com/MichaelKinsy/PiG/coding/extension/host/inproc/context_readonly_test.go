package inproc

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

// TestContextReadOnlyAvoidsDefensiveCopy pins the explicit read-only fast
// path: a compliant handler inspects the caller's list, while an ordinary
// handler still receives the deep copy its mutation contract requires.
func TestContextReadOnlyAvoidsDefensiveCopy(t *testing.T) {
	messages := []extension.AgentMessage{{Custom: map[string]any{"value": "original"}}}
	var readonly extension.Extension
	readonly.AddContextReadOnlyHandler(1, func(args ...any) (any, error) {
		event := args[0].(extension.ContextEvent)
		if &event.Messages[0] != &messages[0] {
			t.Fatal("read-only handler received a defensive copy")
		}
		return nil, nil
	})
	runner := NewRunner([]extension.Extension{readonly}, t.TempDir())
	out, replaced, err := runner.EmitContextTracked(context.Background(), messages)
	if err != nil || replaced || &out[0] != &messages[0] {
		t.Fatal(out, replaced, err)
	}
	publicOut, err := runner.EmitContext(context.Background(), messages)
	if err != nil || &publicOut[0] == &messages[0] || publicOut[0].Custom["value"] != "original" {
		t.Fatal("public dispatch did not preserve its deep-copy result", publicOut, err)
	}
	publicOut[0].Custom["value"] = "copy"
	if messages[0].Custom["value"] != "original" {
		t.Fatal("public dispatch returned the caller's nested message data")
	}
	runner.Shutdown()

	var ordinary extension.Extension
	ordinary.AddEventHandler("context", 1, func(args ...any) (any, error) {
		event := args[0].(extension.ContextEvent)
		if &event.Messages[0] == &messages[0] {
			t.Fatal("ordinary handler received the caller's mutable list")
		}
		event.Messages[0].Custom["value"] = "changed"
		return nil, nil
	})
	runner = NewRunner([]extension.Extension{ordinary}, t.TempDir())
	defer runner.Shutdown()
	if _, _, err := runner.EmitContextTracked(context.Background(), messages); err != nil {
		t.Fatal(err)
	}
	if messages[0].Custom["value"] != "original" {
		t.Fatal("ordinary handler mutated the caller's message", messages[0])
	}
}
