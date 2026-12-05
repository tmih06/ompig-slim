package contextprune

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

func toolMsg(id, name, text string) extension.AgentMessage {
	return extension.AgentMessage{
		ToolResult: &agent.ToolResultMessage{
			ToolCallID: id,
			ToolName:   name,
			Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		},
	}
}

func userMsg(text string) extension.AgentMessage {
	return extension.AgentMessage{
		User: &agent.UserMessage{
			Role:    "user",
			Content: ai.UserContentBlocks{ai.TextContent{Text: text}},
		},
	}
}

func TestPrunerLeavesSmallContextUntouched(t *testing.T) {
	p := pruner{cfg: policy{
		triggerPercent:        55,
		targetPercent:         40,
		minTriggerTokens:      1_000,
		keepRecentTokens:      200,
		keepRecentToolResults: 2,
		minPruneBytes:         200,
	}}
	msgs := []extension.AgentMessage{
		userMsg("hello"),
		toolMsg("tc_1", "read", strings.Repeat("a", 500)),
		toolMsg("tc_2", "bash", strings.Repeat("b", 500)),
	}
	updated, changed := p.apply(msgs, 4_000)
	if changed || updated != nil {
		t.Fatalf("expected no change below watermark, got changed=%v len=%d", changed, len(updated))
	}
}

func TestPrunerWatermarkStickyAndNonMutating(t *testing.T) {
	p := pruner{cfg: policy{
		triggerPercent:        50,
		targetPercent:         35,
		minTriggerTokens:      500,
		keepRecentTokens:      200,
		keepRecentToolResults: 2,
		minPruneBytes:         200,
	}}
	bigA := strings.Repeat("line-a\n", 150) // ~1050 bytes (~263 tok)
	bigB := strings.Repeat("line-b\n", 150)
	bigC := strings.Repeat("line-c\n", 150)
	bigD := strings.Repeat("line-d\n", 150)
	small := "ok"

	msgs := []extension.AgentMessage{
		userMsg("solve task"),
		toolMsg("tc_1", "read", bigA),
		toolMsg("tc_2", "edit", small),
		toolMsg("tc_3", "bash", bigB),
		toolMsg("tc_4", "read", bigC),
		toolMsg("tc_5", "bash", bigD),
	}

	// Context window 1600 -> trigger 800, target 560.
	// Current total ~1055 tokens >= 800. Recent 2 tool results (tc_4, tc_5) are protected.
	updated, changed := p.apply(msgs, 1_600)
	if !changed || len(updated) != len(msgs) {
		t.Fatalf("expected pruning to trigger, got changed=%v len=%d", changed, len(updated))
	}
	// Original messages must never be mutated in place.
	if got := msgs[1].ToolResult.Content[0].(ai.TextContent).Text; got != bigA {
		t.Fatalf("original tool result mutated in place")
	}
	// Old large tool result tc_1 must be pruned; small tc_2 and recent tc_4/tc_5 kept.
	pruned1 := updated[1].ToolResult.Content[0].(ai.TextContent).Text
	if !strings.Contains(pruned1, "Output pruned to save context: read result") {
		t.Fatalf("expected tc_1 placeholder, got %q", pruned1)
	}
	if got := updated[2].ToolResult.Content[0].(ai.TextContent).Text; got != small {
		t.Fatalf("small result should not be pruned: %q", got)
	}
	if got := updated[4].ToolResult.Content[0].(ai.TextContent).Text; got != bigC {
		t.Fatalf("protected recent tc_4 was pruned: %q", got)
	}
	if got := updated[5].ToolResult.Content[0].(ai.TextContent).Text; got != bigD {
		t.Fatalf("protected recent tc_5 was pruned: %q", got)
	}

	// Next turn adds a modest user message, staying below the next watermark:
	// sticky placeholders must stay byte-for-byte identical (no new IDs pruned).
	prunedCountBefore := len(p.pruned)
	msgsNext := append(append([]extension.AgentMessage(nil), msgs...), userMsg("next step"))
	updatedNext, changedNext := p.apply(msgsNext, 1_600)
	if !changedNext {
		t.Fatalf("expected sticky placeholders to remain applied")
	}
	if len(p.pruned) != prunedCountBefore {
		t.Fatalf("expected cache-stable sticky set size %d, grew to %d", prunedCountBefore, len(p.pruned))
	}
	if got := updatedNext[1].ToolResult.Content[0].(ai.TextContent).Text; got != pruned1 {
		t.Fatalf("placeholder drifted between turns: %q != %q", got, pruned1)
	}

	// After compaction / reset removes old IDs, sticky map drops them cleanly.
	fresh := []extension.AgentMessage{userMsg("after compact"), toolMsg("tc_99", "read", "short")}
	if _, changed := p.apply(fresh, 1_600); changed || len(p.pruned) != 0 {
		t.Fatalf("expected stale IDs cleared after compaction, changed=%v pruned=%v", changed, p.pruned)
	}
}

func TestPrunerSkipsImageToolResults(t *testing.T) {
	p := pruner{cfg: policy{
		triggerPercent:        50,
		targetPercent:         30,
		minTriggerTokens:      100,
		keepRecentTokens:      50,
		keepRecentToolResults: 1,
		minPruneBytes:         100,
	}}
	imgMsg := extension.AgentMessage{
		ToolResult: &agent.ToolResultMessage{
			ToolCallID: "tc_img",
			ToolName:   "read",
			Content: []ai.ToolResultMessageContent{
				ai.TextContent{Text: strings.Repeat("x", 600)},
				ai.ImageContent{MimeType: "image/png", Data: "AAAA"},
			},
		},
	}
	msgs := []extension.AgentMessage{imgMsg, toolMsg("tc_tail", "bash", strings.Repeat("y", 400))}
	if updated, changed := p.apply(msgs, 400); changed || updated != nil {
		t.Fatalf("image-bearing tool result should never be pruned")
	}
}

type captureContextAPI struct {
	extension.API

	onContext func(context.Context, extension.ContextEvent) (extension.ContextEventResult, error)
}

func (a *captureContextAPI) OnContext(handler extension.ExtensionHandler[extension.ContextEvent, extension.ContextEventResult]) func() {
	a.onContext = handler
	return func() {}
}

func TestExtensionRegistersContextHandler(t *testing.T) {
	api := &captureContextAPI{}
	if err := register(api, policy{
		triggerPercent:        50,
		targetPercent:         30,
		minTriggerTokens:      200,
		keepRecentTokens:      100,
		keepRecentToolResults: 1,
		minPruneBytes:         200,
	}); err != nil {
		t.Fatal(err)
	}
	if api.onContext == nil {
		t.Fatal("OnContext handler was not registered")
	}
	msgs := make([]extension.AgentMessage, 0, 8)
	for i := 0; i < 4; i++ {
		msgs = append(msgs, toolMsg(fmt.Sprintf("tc_%d", i), "bash", strings.Repeat("log line\n", 10_000)))
	}
	res, err := api.onContext(context.Background(), extension.ContextEvent{Type: "context", Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != len(msgs) {
		t.Fatalf("expected pruned messages slice, got len=%d", len(res.Messages))
	}
	if got := res.Messages[0].ToolResult.Content[0].(ai.TextContent).Text; !strings.Contains(got, "Output pruned to save context") {
		t.Fatalf("expected oldest huge result pruned, got len=%d", len(got))
	}
}

func assistantCallMsg(id, name, path string) extension.AgentMessage {
	return extension.AgentMessage{
		Assistant: &agent.AssistantMessage{
			Role: "assistant",
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: id, Name: name, Arguments: map[string]any{"path": path}},
			},
		},
	}
}

func TestPrunerPrioritizesSupersededReadsOverUniqueOutputs(t *testing.T) {
	p := pruner{cfg: policy{
		triggerPercent:        50,
		targetPercent:         42,
		minTriggerTokens:      400,
		keepRecentTokens:      150,
		keepRecentToolResults: 2,
		minPruneBytes:         200,
	}}
	bigBash := strings.Repeat("test-log\n", 120) // ~1080B (~270 tok)
	bigRead := strings.Repeat("old-code\n", 120) // ~1080B (~270 tok)
	recent := strings.Repeat("recent\n", 80)     // ~560B (~140 tok)

	msgs := []extension.AgentMessage{
		userMsg("fix mica.py"),
		// Older unique bash output (index 1)
		toolMsg("tc_bash_old", "bash", bigBash),
		// Later read of mica.py (index 3) that gets superseded by an edit at index 4
		assistantCallMsg("tc_read_old", "read", "./mica.py"),
		toolMsg("tc_read_old", "read", bigRead),
		assistantCallMsg("tc_edit", "edit", "mica.py"),
		toolMsg("tc_edit", "edit", "Successfully replaced 1 block(s) in mica.py."),
		// Protected recent tail
		toolMsg("tc_tail_1", "bash", recent),
		toolMsg("tc_tail_2", "bash", recent),
	}

	// Window 1600 -> trigger 800, target 672. Current total ~860 tokens.
	// Pruning ONLY tc_read_old (~240 tok saved) drops total below 672,
	// so the earlier unique bash output (tc_bash_old) must stay intact.
	updated, changed := p.apply(msgs, 1_600)
	if !changed {
		t.Fatal("expected pruning to trigger")
	}
	if got := updated[1].ToolResult.Content[0].(ai.TextContent).Text; got != bigBash {
		t.Fatalf("earlier unique bash output should remain intact while superseded read is pruned first; got %q", got)
	}
	if got := updated[3].ToolResult.Content[0].(ai.TextContent).Text; !strings.Contains(got, "Superseded read pruned to save context: mica.py") {
		t.Fatalf("expected superseded read placeholder, got %q", got)
	}
}

func assistantReadSliceMsg(id, path string, offset, limit int) extension.AgentMessage {
	return extension.AgentMessage{
		Assistant: &agent.AssistantMessage{
			Role: "assistant",
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{
					ID:   id,
					Name: "read",
					Arguments: map[string]any{
						"path":   path,
						"offset": float64(offset),
						"limit":  float64(limit),
					},
				},
			},
		},
	}
}

func TestRangedReadsOfDifferentSlicesAreNotSuperseded(t *testing.T) {
	msgs := []extension.AgentMessage{
		assistantReadSliceMsg("tc_slice_1", "big.py", 1, 50),
		toolMsg("tc_slice_1", "read", "lines 1-50"),
		assistantReadSliceMsg("tc_slice_2", "big.py", 51, 50),
		toolMsg("tc_slice_2", "read", "lines 51-100"),
	}
	superseded := findSupersededReads(msgs)
	if len(superseded) != 0 {
		t.Fatalf("disjoint ranged reads should not supersede each other, got %#v", superseded)
	}

	// Re-reading the exact same slice supersedes the earlier one.
	msgsSameSlice := append(append([]extension.AgentMessage(nil), msgs...),
		assistantReadSliceMsg("tc_slice_1_again", "big.py", 1, 50),
		toolMsg("tc_slice_1_again", "read", "lines 1-50 again"),
	)
	superseded = findSupersededReads(msgsSameSlice)
	if superseded["tc_slice_1"] != "big.py" || superseded["tc_slice_2"] != "" {
		t.Fatalf("expected only tc_slice_1 superseded by same-slice re-read, got %#v", superseded)
	}

	// Editing the file supersedes all earlier ranged reads of that file.
	msgsEdited := append(append([]extension.AgentMessage(nil), msgs...),
		assistantCallMsg("tc_edit", "edit", "big.py"),
		toolMsg("tc_edit", "edit", "ok"),
	)
	superseded = findSupersededReads(msgsEdited)
	if superseded["tc_slice_1"] != "big.py" || superseded["tc_slice_2"] != "big.py" {
		t.Fatalf("expected both ranged reads superseded after edit, got %#v", superseded)
	}
}

func TestEstimateMessageTokensCountsToolCallArguments(t *testing.T) {
	payload := strings.Repeat("code line\n", 400) // 4000 bytes -> ~1000 tokens
	msg := extension.AgentMessage{
		Assistant: &agent.AssistantMessage{
			Role: "assistant",
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{
					ID:   "tc_write",
					Name: "write",
					Arguments: map[string]any{
						"path":    "big.py",
						"content": payload,
					},
				},
			},
		},
	}
	got := estimateMessageTokens(msg)
	if got < 1000 {
		t.Fatalf("estimateMessageTokens(write 4KB) = %d, want >= 1000", got)
	}
}
