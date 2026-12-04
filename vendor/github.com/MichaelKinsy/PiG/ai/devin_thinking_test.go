package ai

import (
	"fmt"
	"strings"
	"testing"
)

// devinTestThinking streams the fragments as thinking deltas and returns the
// run plus the reasoning as seen live (events) and as kept (final message).
func devinTestThinking(t *testing.T, fragments ...string) (result devinTestResult, live, kept string) {
	t.Helper()
	messages := make([][]byte, len(fragments))
	for i, fragment := range fragments {
		messages[i] = devinTestChatMessage(func(w *devinPbWriter) { w.appendString(9, fragment) })
	}
	fake := newDevinFakeServer(t)
	fake.chatFrames = devinTestStreamFrames(messages...)
	provider := devinTestProvider(t, fake, devinTestModel(fake.URL, nil), "key")
	defer provider.Close()
	result = devinTestRunStream(t, provider, devinTestTranscript(), StreamOptions{})

	var deltas, final strings.Builder
	for _, event := range result.events {
		if delta, ok := event.(ThinkingDeltaEvent); ok {
			deltas.WriteString(delta.Delta)
		}
	}
	message := result.final
	if message == nil {
		message = result.streamErr
	}
	if message == nil {
		t.Fatal("stream ended without a message")
	}
	for _, block := range message.Content {
		if thinking, ok := block.(ThinkingContent); ok {
			final.WriteString(thinking.Thinking)
		}
	}
	return result, deltas.String(), final.String()
}

func TestDevinThinkingFragmentsAreKeptOnce(t *testing.T) {
	// Identical lines followed by lines that each extend the previous one.
	var lines []string
	for range 40 {
		lines = append(lines, "Let me check the conflict logic again.\n")
	}
	for i := range 40 {
		lines = append(lines, "Wait"+strings.Repeat(", once more", i)+".\n")
	}
	want := strings.Join(lines, "")
	var incremental, cumulative, mixed []string
	snapshot := ""
	for i, line := range lines {
		snapshot += line
		incremental = append(incremental, line)
		cumulative = append(cumulative, snapshot)
		switch i % 3 {
		case 0:
			mixed = append(mixed, line)
		case 1:
			mixed = append(mixed, snapshot)
		default:
			mixed = append(mixed, line, snapshot) // the snapshot is resent
		}
	}
	// The mixed stream must prove it sends snapshots before a resend counts.
	mixed = append(mixed, snapshot)

	for name, fragments := range map[string][]string{"incremental": incremental, "cumulative": cumulative, "mixed": mixed} {
		t.Run(name, func(t *testing.T) {
			result, live, kept := devinTestThinking(t, fragments...)
			if result.streamErr != nil {
				t.Fatalf("stream error: %s", result.streamErr.ErrorMessage)
			}
			if live != want || kept != want {
				t.Fatalf("live %d bytes, kept %d bytes, want %d", len(live), len(kept), len(want))
			}
		})
	}
}

func TestDevinThinkingLoopStopsRetryably(t *testing.T) {
	paragraph := "I am reconsidering the propagation logic for absent packages.\nWait, the conflict check seems off.\n"
	fragments := make([]string, 3*devinThinkingStallBytes/len(paragraph))
	for i := range fragments {
		fragments[i] = paragraph
	}
	result, live, kept := devinTestThinking(t, fragments...)
	if result.streamErr == nil {
		t.Fatal("looping reasoning was not stopped")
	}
	message := *result.streamErr
	if !strings.Contains(message.ErrorMessage, "thinking loop") || !IsRetryableAssistantError(message) {
		t.Fatalf("error %q, retryable %v", message.ErrorMessage, IsRetryableAssistantError(message))
	}
	if failure := ProviderFailureForMessage(message); failure.Code != "thinking_loop" {
		t.Fatalf("diagnostic %#v", failure)
	}
	// Exact-cycle detection stops a verbatim back-to-back loop promptly (~2 KiB).
	if live != kept || len(kept) < devinThinkingExactLongMinRun || len(kept) > devinThinkingWindowBytes {
		t.Fatalf("live %d bytes, kept %d bytes, want in [%d, %d]", len(live), len(kept), devinThinkingExactLongMinRun, devinThinkingWindowBytes)
	}
}

func TestDevinThinkingWindowLoopPreservesPreLoopProgress(t *testing.T) {
	// Distinct analysis followed by non-contiguous repetition of earlier paragraphs
	// (no back-to-back exact suffix cycle, so the 24 KiB sliding window catches it).
	var th devinThinking
	preLoop := "Step 1: parse the five cron fields and validate numeric ranges.\nStep 2: resolve DST gaps by firing once at the transition instant.\n"
	th.accept(preLoop)
	if err := th.stalled(); err != nil {
		t.Fatalf("unexpected early stall: %v", err)
	}
	variants := []string{
		"Wait, I need to re-verify how skipped times map to UTC during spring forward.\n",
		"However, the transition itself is at T minus offset so the boundary looks subtle.\n",
		"Let me double-check the ambiguous overlap rule for fall-back local timestamps.\n",
	}
	// Alternate variants in a non-periodic order until the 24 KiB duplicate window trips.
	var tripped error
	for i := 0; i < 600 && tripped == nil; i++ {
		idx := (i + (i/3)%2) % len(variants)
		th.accept(variants[idx])
		tripped = th.stalled()
	}
	if tripped == nil {
		t.Fatal("sliding-window duplicate loop was not detected")
	}
	progress := th.progress()
	if !strings.Contains(progress, "Step 1: parse the five cron fields") {
		t.Fatalf("progress lost pre-loop analysis: %q", progress)
	}
	if len(progress) >= devinThinkingWindowBytes {
		t.Fatalf("progress unexpectedly large: %d bytes", len(progress))
	}
}

func TestDevinThinkingThatKeepsProgressingIsNotStopped(t *testing.T) {
	// Long genuine reasoning with occasional repeated check lines stays well
	// below the 85% duplicate ratio and is never cut off.
	var fragments []string
	for i := range 900 {
		fragments = append(fragments,
			fmt.Sprintf("Analyzing case %d: verify boundary condition and state transition for item %d.\n", i, i),
		)
		if i%10 == 0 {
			fragments = append(fragments, "Let me verify the schedule once more.\n")
		}
	}
	result, _, kept := devinTestThinking(t, fragments...)
	if result.streamErr != nil {
		t.Fatalf("stream error: %s", result.streamErr.ErrorMessage)
	}
	if want := strings.Join(fragments, ""); kept != want {
		t.Fatalf("kept %d bytes, want %d", len(kept), len(want))
	}
}
