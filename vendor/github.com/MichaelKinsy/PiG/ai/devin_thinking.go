package ai

import (
	"fmt"
	"hash/maphash"
	"strings"
	"unicode/utf8"
)

const (
	// devinThinkingWindowBytes is the sliding window over completed sentences
	// used to catch repetition loops promptly. Across all 12 recorded Devin
	// CLI frontier runs (up to 471 KiB) and healthy long ompig-slim turns
	// (up to 275 KiB), 4 KiB at >=85% duplicate sentences has zero false
	// positives while catching 100% of recorded loops within seconds of onset.
	devinThinkingWindowBytes      = 4 << 10
	devinThinkingWindowDupPct     = 85
	devinThinkingMinSentenceBytes = 25

	// devinThinkingStallBytes is the fallback exact no-new-sentence bound for
	// loops made of very short (<25-byte) repeated lines.
	devinThinkingStallBytes = 16 << 10

	// Exact suffix-cycle detector bounds (ported from oh-my-pi thinking-loop).
	devinThinkingExactTailWindow   = 4096
	devinThinkingExactMaxUnit      = 1024
	devinThinkingExactMinUnit      = 30
	devinThinkingExactStride       = 128
	devinThinkingExactShortMaxUnit = 60
	devinThinkingExactShortMinRun  = 180
	devinThinkingExactLongMinRun   = 2048

	// devinThinkingProgressMaxBytes bounds how much pre-loop reasoning is
	// carried forward into an in-turn continuation request.
	devinThinkingProgressMaxBytes = 64 << 10
)

type devinThinkingSpan struct {
	start  int
	length int
	dup    bool
}

// devinThinking tracks one response's reasoning across thinking blocks.
type devinThinking struct {
	text       strings.Builder
	cumulative bool

	scanned, sentence, lastNew int
	lastExactScan              int
	loopStart                  int
	loopSet                    bool

	seed     maphash.Seed
	seen     map[uint64]struct{}
	win      []devinThinkingSpan
	winHead  int
	winTotal int
	winDup   int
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

// progress returns the clean reasoning generated before a detected loop began,
// capped to the trailing devinThinkingProgressMaxBytes on a UTF-8 boundary.
func (t *devinThinking) progress() string {
	if !t.loopSet || t.loopStart <= 0 {
		return ""
	}
	text := t.text.String()
	end := min(t.loopStart, len(text))
	clean := strings.TrimSpace(text[:end])
	if len(clean) <= devinThinkingProgressMaxBytes {
		return clean
	}
	start := len(clean) - devinThinkingProgressMaxBytes
	for start < len(clean) && !utf8.RuneStart(clean[start]) {
		start++
	}
	return strings.TrimSpace(clean[start:])
}

// stalled reports a loop the model is producing itself via exact suffix cycles,
// sliding-window duplicate sentences, or the fallback no-new-sentence cap.
func (t *devinThinking) stalled() error {
	text := t.text.String()
	if err := t.checkExactCycle(text); err != nil {
		return err
	}
	if t.seen == nil {
		t.seed, t.seen = maphash.MakeSeed(), map[uint64]struct{}{}
	}
	for ; t.scanned < len(text); t.scanned++ {
		end := text[t.scanned] == '\n' ||
			text[t.scanned] == ' ' && t.scanned > 0 && strings.IndexByte(".!?", text[t.scanned-1]) >= 0
		if !end {
			continue
		}
		trimmed := strings.TrimSpace(text[t.sentence:t.scanned])
		spanLen := t.scanned - t.sentence + 1
		isDup := false
		if trimmed != "" {
			hash := maphash.String(t.seed, trimmed)
			if _, ok := t.seen[hash]; ok {
				if len(trimmed) >= devinThinkingMinSentenceBytes {
					isDup = true
				}
			} else {
				t.seen[hash] = struct{}{}
				t.lastNew = t.scanned
			}
		}
		t.pushSpan(devinThinkingSpan{start: t.sentence, length: spanLen, dup: isDup})
		t.sentence = t.scanned + 1
		if t.winTotal >= devinThinkingWindowBytes && t.winDup*100 >= devinThinkingWindowDupPct*t.winTotal {
			t.loopStart = t.firstWindowDupStart()
			t.loopSet = true
			return devinThinkingLoopError(fmt.Sprintf(
				"Devin thinking loop: %d%% of the last %d KiB of reasoning repeated earlier sentences; response stopped",
				t.winDup*100/t.winTotal, t.winTotal>>10,
			))
		}
	}
	if len(text)-t.lastNew >= devinThinkingStallBytes {
		t.loopStart = t.lastNew
		t.loopSet = true
		return devinThinkingLoopError(fmt.Sprintf(
			"Devin thinking loop: the last %d KiB of reasoning added no new sentence; response stopped",
			devinThinkingStallBytes>>10,
		))
	}
	return nil
}

func (t *devinThinking) pushSpan(span devinThinkingSpan) {
	t.win = append(t.win, span)
	t.winTotal += span.length
	if span.dup {
		t.winDup += span.length
	}
	for t.winHead < len(t.win) && t.winTotal-t.win[t.winHead].length >= devinThinkingWindowBytes {
		dropped := t.win[t.winHead]
		t.winHead++
		t.winTotal -= dropped.length
		if dropped.dup {
			t.winDup -= dropped.length
		}
	}
	if t.winHead >= 256 && t.winHead*2 >= len(t.win) {
		remaining := copy(t.win, t.win[t.winHead:])
		t.win = t.win[:remaining]
		t.winHead = 0
	}
}

func (t *devinThinking) firstWindowDupStart() int {
	for i := t.winHead; i < len(t.win); i++ {
		if t.win[i].dup {
			return t.win[i].start
		}
	}
	if t.winHead < len(t.win) {
		return t.win[t.winHead].start
	}
	return t.lastNew
}

func (t *devinThinking) checkExactCycle(text string) error {
	if len(text) < devinThinkingExactShortMinRun || len(text)-t.lastExactScan < devinThinkingExactStride {
		return nil
	}
	t.lastExactScan = len(text)
	tailStart := max(0, len(text)-devinThinkingExactTailWindow)
	tail := text[tailStart:]
	n := len(tail)
	maxUnit := min(devinThinkingExactMaxUnit, n/3)
	for unit := devinThinkingExactMinUnit; unit <= maxUnit; unit++ {
		pattern := tail[n-unit:]
		if tail[n-2*unit:n-unit] != pattern || tail[n-3*unit:n-2*unit] != pattern {
			continue
		}
		reps := 3
		for (reps+1)*unit <= n && tail[n-(reps+1)*unit:n-reps*unit] == pattern {
			reps++
		}
		run := reps * unit
		shortMatch := unit <= devinThinkingExactShortMaxUnit && !strings.Contains(pattern, "\n") && reps >= 4 && run >= devinThinkingExactShortMinRun
		longMatch := run >= devinThinkingExactLongMinRun
		if shortMatch || longMatch {
			t.loopStart = max(0, len(text)-run)
			t.loopSet = true
			return devinThinkingLoopError(fmt.Sprintf(
				"Devin thinking loop: repeated an exact %d-byte cycle %dx back-to-back; response stopped",
				unit, reps,
			))
		}
	}
	return nil
}

func devinThinkingLoopError(message string) error {
	return &providerFailureError{
		cause:   fmt.Errorf("%s", message),
		failure: ProviderFailure{Kind: "transient", Code: "thinking_loop"},
	}
}
