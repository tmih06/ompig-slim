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
