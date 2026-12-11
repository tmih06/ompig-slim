package ai

import "testing"

func TestClassifyTestFauxRequestSkipsHiddenContextForRunTrigger(t *testing.T) {
	messages := []Message{
		UserMessage{Content: UserText("Run: expr 20 + 22")},
		UserMessage{Content: UserText("Selected provider: test-faux\nSelected model: faux-1")},
	}
	kind, _, calls := classifyTestFauxRequest(messages)
	if kind != "tool" || len(calls) != 1 || calls[0].Name != "bash" {
		t.Fatalf("kind=%q calls=%#v", kind, calls)
	}
}

func TestClassifyTestFauxRequestUsesLatestUserWithoutRunTrigger(t *testing.T) {
	messages := []Message{
		UserMessage{Content: UserText("ordinary question")},
		UserMessage{Content: UserText("Selected provider: test-faux\nSelected model: faux-1")},
	}
	kind, text, _ := classifyTestFauxRequest(messages)
	if kind != "error" || text == "" {
		t.Fatalf("kind=%q text=%q", kind, text)
	}
}

func TestClassifyTestFauxRequestFollowsToolResultOnce(t *testing.T) {
	messages := []Message{
		UserMessage{Content: UserText("Run: expr 20 + 22")},
		UserMessage{Content: UserText("Selected provider: test-faux\nSelected model: faux-1")},
		ToolResultMessage{ToolName: "bash", Content: []ToolResultMessageContent{TextContent{Text: "42"}}},
	}
	kind, text, calls := classifyTestFauxRequest(messages)
	if kind != "text" || text != "42" || len(calls) != 0 {
		t.Fatalf("kind=%q text=%q calls=%#v", kind, text, calls)
	}
}

func TestClassifyTestFauxRequestDoesNotReusePriorRunTrigger(t *testing.T) {
	messages := []Message{
		UserMessage{Content: UserText("Run: expr 20 + 22")},
		UserMessage{Content: UserText("Selected provider: test-faux\nSelected model: faux-1")},
		ToolResultMessage{ToolName: "bash", Content: []ToolResultMessageContent{TextContent{Text: "42"}}},
		UserMessage{Content: UserText("ordinary question")},
		UserMessage{Content: UserText("Selected provider: test-faux\nSelected model: faux-1")},
	}
	kind, _, calls := classifyTestFauxRequest(messages)
	if kind == "tool" || len(calls) != 0 {
		t.Fatalf("prior trigger produced tool calls: kind=%q calls=%#v", kind, calls)
	}
}
