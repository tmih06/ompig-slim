package codingagent

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

type interruptGestureSession struct {
	InteractiveSessionHandle
	aborts              int
	compactionAborts    int
	branchSummaryAborts int
	retryAborts         int
}

func (s *interruptGestureSession) RequestAbort()       { s.aborts++ }
func (s *interruptGestureSession) AbortCompaction()    { s.compactionAborts++ }
func (s *interruptGestureSession) AbortBranchSummary() { s.branchSummaryAborts++ }
func (s *interruptGestureSession) AbortRetry()         { s.retryAborts++ }

func newInterruptGestureTestMode(t *testing.T, keybindings *KeybindingsManager) (*InteractiveMode, *interruptGestureSession) {
	t.Helper()
	if keybindings == nil {
		keybindings = DefaultKeybindingsManager()
	}
	session := &interruptGestureSession{}
	editor := tui.NewEditor()
	editor.EmbedWorkingStatus = true
	m := &InteractiveMode{
		opts:            InteractiveModeOptions{SessionHandle: session},
		chatContainer:   tui.NewContainer(),
		statusContainer: tui.NewContainer(),
		tuiInst:         tui.NewWithOutput(io.Discard, 120, 40),
		uiTaskCh:        make(chan func(), 8),
		editor:          editor,
		workingVisible:  true,
		isIdle:          false,
		keybindings:     keybindings,
		runGen:          1,
	}
	m.turnActive.Store(true)
	m.startWorkingLoader()
	t.Cleanup(func() { m.clearStatusIndicator("") })
	return m, session
}

func pressInterruptTestKey(t *testing.T, m *InteractiveMode, data string) {
	t.Helper()
	if err := m.handleCustomEditorKey(context.Background(), data); err != nil {
		t.Fatal(err)
	}
}

func interruptTestBorder(m *InteractiveMode) string {
	return widthx.StripAnsi(m.editor.Render(120)[0])
}

func TestWorkingEscapeRequiresQuickSecondPress(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)

	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatal("first Escape aborted the run")
	}
	if border := interruptTestBorder(m); !strings.Contains(border, "Press escape again to interrupt") {
		t.Fatalf("interrupt guide missing from working status: %q", border)
	}

	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 1 {
		t.Fatalf("quick second Escape aborted %d times, want 1", session.aborts)
	}
}

func TestWorkingInterruptGuideExpires(t *testing.T) {
	m, _ := newInterruptGestureTestMode(t, nil)

	pressInterruptTestKey(t, m, "\x1b")
	if border := interruptTestBorder(m); !strings.Contains(border, "Press escape again to interrupt") {
		t.Fatalf("interrupt guide missing from working status: %q", border)
	}
	m.interruptGesture.at = time.Now().Add(-501 * time.Millisecond)
	m.tickStatusIndicators(time.Now())
	border := interruptTestBorder(m)
	if strings.Contains(border, "Press escape again to interrupt") {
		t.Fatalf("expired interrupt guide is still visible: %q", border)
	}
	if !strings.Contains(border, "Working") {
		t.Fatalf("normal working label missing after guide expiry: %q", border)
	}
	want := m.keybindings.KeyText("app.message.steer") + " to steer"
	if !strings.Contains(border, want) {
		t.Fatalf("steering hint %q missing after guide expiry: %q", want, border)
	}
}

func TestWorkingStatusShowsSteerHint(t *testing.T) {
	m, _ := newInterruptGestureTestMode(t, nil)

	want := m.keybindings.KeyText("app.message.steer") + " to steer"
	if border := interruptTestBorder(m); !strings.Contains(border, want) {
		t.Fatalf("steering hint %q missing from working status: %q", want, border)
	}
}

func TestCustomSteerBindingUsesKeyTextInWorkingHint(t *testing.T) {
	keybindings := NewKeybindingsManagerFromBindings(map[string][]KeyID{
		"app.message.steer": {"ctrl+x"},
	}, "")
	m, _ := newInterruptGestureTestMode(t, keybindings)

	if border := interruptTestBorder(m); !strings.Contains(border, "ctrl+x to steer") {
		t.Fatalf("custom steering key text missing from working status: %q", border)
	}
}

func TestTypingResetsArmedInterrupt(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)

	pressInterruptTestKey(t, m, "\x1b")
	pressInterruptTestKey(t, m, "x")
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatalf("Escape after ordinary typing aborted %d times, want 0", session.aborts)
	}
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 1 {
		t.Fatalf("second consecutive Escape after rearming aborted %d times, want 1", session.aborts)
	}
}

func TestRetryWaitUsesSameDoublePressConfirmation(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.retryCountdownStop = func() {}

	pressInterruptTestKey(t, m, "\x1b")
	if session.retryAborts != 0 {
		t.Fatal("first Escape cancelled the retry wait")
	}
	pressInterruptTestKey(t, m, "\x1b")
	if session.retryAborts != 1 {
		t.Fatalf("second Escape cancelled the retry wait %d times, want 1", session.retryAborts)
	}
	if session.aborts != 0 {
		t.Fatal("retry cancellation aborted the run")
	}
}

func TestWorkingCtrlCClearsDraftThenInterrupts(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.editor.SetText("draft")

	pressInterruptTestKey(t, m, "\x03")
	if got := m.editor.Text(); got != "" {
		t.Fatalf("first Ctrl+C left editor text %q", got)
	}
	if session.aborts != 0 {
		t.Fatal("Ctrl+C that cleared a draft aborted the run")
	}
	if border := interruptTestBorder(m); !strings.Contains(border, "Press ctrl+c again to interrupt") {
		t.Fatalf("Ctrl+C interrupt guide missing from working status: %q", border)
	}

	pressInterruptTestKey(t, m, "\x03")
	if session.aborts != 1 {
		t.Fatalf("quick second Ctrl+C with an empty editor aborted %d times, want 1", session.aborts)
	}
}

func TestWorkingCtrlCClearingWinsAndRearms(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.editor.SetText("first draft")

	pressInterruptTestKey(t, m, "\x03")
	m.editor.SetText("second draft")
	pressInterruptTestKey(t, m, "\x03")
	if got := m.editor.Text(); got != "" {
		t.Fatalf("second Ctrl+C with a new draft left editor text %q", got)
	}
	if session.aborts != 0 {
		t.Fatal("Ctrl+C with a new draft confirmed the earlier gesture")
	}

	pressInterruptTestKey(t, m, "\x03")
	if session.aborts != 1 {
		t.Fatalf("Ctrl+C after the rearmed clear aborted %d times, want 1", session.aborts)
	}
}

func TestMixedInterruptKeysBreakTheSequence(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)

	pressInterruptTestKey(t, m, "\x1b")
	pressInterruptTestKey(t, m, "\x03")
	if session.aborts != 0 {
		t.Fatal("Ctrl+C confirmed the Escape gesture")
	}
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatal("Escape confirmed the replacement Ctrl+C gesture")
	}
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 1 {
		t.Fatalf("second consecutive Escape aborted %d times, want 1", session.aborts)
	}
}

func TestUserBashCtrlCKeepsClearThenExit(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.turnActive.Store(false)
	m.isIdle = false
	m.bashCancel = func() {}
	m.editor.SetText("draft")

	pressInterruptTestKey(t, m, "\x03")
	if got := m.editor.Text(); got != "" {
		t.Fatalf("bash-state Ctrl+C left editor text %q", got)
	}
	pressInterruptTestKey(t, m, "\x03")
	if !m.requestExit.Load() {
		t.Fatal("second Ctrl+C during user bash did not keep idle exit behavior")
	}
	if session.aborts != 0 {
		t.Fatal("Ctrl+C during user bash aborted an agent run")
	}
}

func TestIdleCtrlCKeepsClearThenExit(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.turnActive.Store(false)
	m.isIdle = true
	m.editor.SetText("draft")

	pressInterruptTestKey(t, m, "\x03")
	if got := m.editor.Text(); got != "" {
		t.Fatalf("idle Ctrl+C left editor text %q", got)
	}
	if m.requestExit.Load() {
		t.Fatal("first idle Ctrl+C exited")
	}

	pressInterruptTestKey(t, m, "\x03")
	if !m.requestExit.Load() {
		t.Fatal("second idle Ctrl+C did not exit")
	}
	if session.aborts != 0 {
		t.Fatal("idle Ctrl+C aborted a run")
	}
}

func TestIdleEscapeDoesNotArmWorkingInterrupt(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.turnActive.Store(false)
	m.isIdle = true
	pressInterruptTestKey(t, m, "\x1b")

	m.turnActive.Store(true)
	m.isIdle = false
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatal("idle Escape counted as the first working interrupt press")
	}
	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 1 {
		t.Fatalf("second working Escape aborted %d times, want 1", session.aborts)
	}
}

func TestCompactionEscapeDoesNotArmWorkingInterrupt(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.isCompacting = true

	pressInterruptTestKey(t, m, "\x1b")
	if session.compactionAborts != 1 {
		t.Fatalf("Escape aborted compaction %d times, want 1", session.compactionAborts)
	}
	if session.aborts != 0 {
		t.Fatal("compaction Escape aborted the run")
	}
	if border := interruptTestBorder(m); strings.Contains(border, "Press escape again to interrupt") {
		t.Fatalf("compaction Escape armed the interrupt guide: %q", border)
	}
}

func TestInterruptGuideFallsBackWhenStatusHidden(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.clearStatusIndicator("")

	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatal("first Escape without a status indicator aborted the run")
	}
	transcript := widthx.StripAnsi(strings.Join(m.chatContainer.Render(120), "\n"))
	if !strings.Contains(transcript, "Press escape again within half a second to interrupt") {
		t.Fatalf("hidden-status interrupt guide missing from transcript: %q", transcript)
	}
}

func TestInterruptGuideFallsBackWhenStatusCannotRenderHint(t *testing.T) {
	m, session := newInterruptGestureTestMode(t, nil)
	m.editor.SetWorkingStatusIndicator(nil)
	m.activeWorkingIndicatorEmbedded = false

	pressInterruptTestKey(t, m, "\x1b")
	if session.aborts != 0 {
		t.Fatal("first Escape with an unembedded status indicator aborted the run")
	}
	transcript := widthx.StripAnsi(strings.Join(m.chatContainer.Render(120), "\n"))
	if !strings.Contains(transcript, "Press escape again within half a second to interrupt") {
		t.Fatalf("unembedded-status interrupt guide missing from transcript: %q", transcript)
	}
}

func TestRetryWaitShowsInterruptGuide(t *testing.T) {
	m, _ := newInterruptGestureTestMode(t, nil)
	m.showRetryStatusIndicator(1, 2, 3000, "fixture quota reset")

	pressInterruptTestKey(t, m, "\x1b")
	if border := interruptTestBorder(m); !strings.Contains(border, "Press escape again to interrupt") {
		t.Fatalf("retry interrupt guide missing from status border: %q", border)
	}
}

func TestResetWorkingStatusHintSurvivesStatusTicks(t *testing.T) {
	m, _ := newInterruptGestureTestMode(t, nil)

	m.resetWorkingStatus()
	if border := interruptTestBorder(m); !strings.Contains(border, "press escape twice to interrupt") {
		t.Fatalf("reset working hint missing from status border: %q", border)
	}
	m.tickStatusIndicators(time.Now())
	if border := interruptTestBorder(m); !strings.Contains(border, "press escape twice to interrupt") {
		t.Fatalf("status tick removed the reset working hint: %q", border)
	}
}

func TestCustomInterruptBindingUsesGestureAndKeyText(t *testing.T) {
	keybindings := NewKeybindingsManagerFromBindings(map[string][]KeyID{
		"app.interrupt": {"ctrl+x"},
	}, "")
	m, session := newInterruptGestureTestMode(t, keybindings)

	pressInterruptTestKey(t, m, "\x18")
	if session.aborts != 0 {
		t.Fatal("first custom interrupt key aborted the run")
	}
	if border := interruptTestBorder(m); !strings.Contains(border, "Press ctrl+x again to interrupt") {
		t.Fatalf("custom interrupt key text missing from working status: %q", border)
	}
	pressInterruptTestKey(t, m, "\x18")
	if session.aborts != 1 {
		t.Fatalf("second custom interrupt key aborted %d times, want 1", session.aborts)
	}
}
