package codingagent

import (
	"testing"
	"time"
)

func TestInterruptGestureConfirmMatrix(t *testing.T) {
	start := time.Unix(100, 0)

	t.Run("same key inside the window confirms once", func(t *testing.T) {
		var gesture interruptGesture
		gesture.arm(interruptGestureEscape, 7, start)
		if !gesture.confirm(interruptGestureEscape, 7, start.Add(499*time.Millisecond)) {
			t.Fatal("same key inside 500ms did not confirm")
		}
		if gesture.confirm(interruptGestureEscape, 7, start.Add(499*time.Millisecond)) {
			t.Fatal("confirmation did not consume the gesture")
		}
	})

	t.Run("the window end does not confirm", func(t *testing.T) {
		var gesture interruptGesture
		gesture.arm(interruptGestureEscape, 7, start)
		if gesture.confirm(interruptGestureEscape, 7, start.Add(500*time.Millisecond)) {
			t.Fatal("key at the 500ms boundary confirmed")
		}
	})

	t.Run("a different key breaks the sequence", func(t *testing.T) {
		var gesture interruptGesture
		gesture.arm(interruptGestureEscape, 7, start)
		if gesture.confirm(interruptGestureCtrlC, 7, start.Add(100*time.Millisecond)) {
			t.Fatal("Ctrl+C confirmed an Escape gesture")
		}
		gesture.arm(interruptGestureCtrlC, 7, start.Add(100*time.Millisecond))
		if gesture.confirm(interruptGestureEscape, 7, start.Add(200*time.Millisecond)) {
			t.Fatal("Escape confirmed after Ctrl+C replaced the gesture")
		}
		if !gesture.confirm(interruptGestureCtrlC, 7, start.Add(200*time.Millisecond)) {
			t.Fatal("the replacement Ctrl+C gesture did not confirm")
		}
	})

	t.Run("a new run generation does not confirm", func(t *testing.T) {
		var gesture interruptGesture
		gesture.arm(interruptGestureEscape, 7, start)
		if gesture.confirm(interruptGestureEscape, 8, start.Add(100*time.Millisecond)) {
			t.Fatal("key from a new run generation confirmed the old gesture")
		}
	})

	t.Run("reset disarms", func(t *testing.T) {
		var gesture interruptGesture
		gesture.arm(interruptGestureCtrlC, 7, start)
		gesture.reset()
		if gesture.confirm(interruptGestureCtrlC, 7, start.Add(100*time.Millisecond)) {
			t.Fatal("reset gesture confirmed")
		}
	})
}

func TestResolveOutcomeInterruptGestures(t *testing.T) {
	for _, test := range []struct {
		name        string
		action      keyAction
		idle        bool
		editorEmpty bool
		want        dispatchOutcome
	}{
		{"idle interrupt", actionInterrupt, true, true, outcomeNop},
		{"working interrupt empty editor", actionInterrupt, false, true, outcomeWorkingInterrupt},
		{"working interrupt with draft", actionInterrupt, false, false, outcomeWorkingInterrupt},
		{"idle clear empty editor", actionClearEditor, true, true, outcomeClearEditor},
		{"idle clear with draft", actionClearEditor, true, false, outcomeClearEditor},
		{"working clear empty editor", actionClearEditor, false, true, outcomeWorkingClearOrInterrupt},
		{"working clear with draft", actionClearEditor, false, false, outcomeWorkingClearOrInterrupt},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := resolveOutcome(test.action, test.idle, test.editorEmpty); got != test.want {
				t.Fatalf("resolveOutcome = %v, want %v", got, test.want)
			}
		})
	}
}
