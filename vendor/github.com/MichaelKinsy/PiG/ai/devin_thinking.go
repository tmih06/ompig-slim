package ai

import (
	"fmt"
	"hash/maphash"
	"strings"
)

// devinThinkingStallBytes is how much reasoning may stream without one new
// sentence before the response is cut off. A looping swe model repeats itself
// until the output limit, hundreds of KiB later; observed loops that ended by
// themselves did so within 87 KiB.
const devinThinkingStallBytes = 128 << 10

// devinThinking tracks one response's reasoning across thinking blocks.
type devinThinking struct {
	text       strings.Builder
	cumulative bool

	scanned, sentence, lastNew int
	seed                       maphash.Seed
	seen                       map[uint64]struct{}
}

// accept returns the part of fragment that earlier fragments have not covered.
// As with tool-call arguments, a fragment may be incremental or a snapshot of
// everything so far. A repeat of the whole text counts as a resent snapshot
// only once the stream has sent a longer one, so a model that really does
// repeat its first line is not hidden.
func (t *devinThinking) accept(fragment string) string {
	previous := t.text.String()
	switch {
	case previous == "":
	case len(fragment) > len(previous) && strings.HasPrefix(fragment, previous):
		t.cumulative = true
		fragment = fragment[len(previous):]
	case t.cumulative && fragment == previous:
		return ""
	}
	t.text.WriteString(fragment)
	return fragment
}

// stalled reports a loop the model is producing itself: nothing but sentences
// it has already sent for devinThinkingStallBytes.
func (t *devinThinking) stalled() error {
	text := t.text.String()
	if t.seen == nil {
		t.seed, t.seen = maphash.MakeSeed(), map[uint64]struct{}{}
	}
	for ; t.scanned < len(text); t.scanned++ {
		end := text[t.scanned] == '\n' ||
			text[t.scanned] == ' ' && t.scanned > 0 && strings.IndexByte(".!?", text[t.scanned-1]) >= 0
		if !end {
			continue
		}
		if sentence := strings.TrimSpace(text[t.sentence:t.scanned]); sentence != "" {
			hash := maphash.String(t.seed, sentence)
			if _, ok := t.seen[hash]; !ok {
				t.seen[hash] = struct{}{}
				t.lastNew = t.scanned
			}
		}
		t.sentence = t.scanned + 1
	}
	if len(text)-t.lastNew < devinThinkingStallBytes {
		return nil
	}
	return &providerFailureError{
		cause: fmt.Errorf("Devin thinking loop: the last %d KiB of reasoning added no new sentence; response stopped",
			devinThinkingStallBytes>>10),
		failure: ProviderFailure{Kind: "transient", Code: "thinking_loop"},
	}
}
