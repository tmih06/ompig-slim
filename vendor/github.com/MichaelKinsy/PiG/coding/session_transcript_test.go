package coding

import (
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// TestRequestUpdateForUnchangedContext pins the ownership decision behind the
// allocation optimization: an unchanged projection is not replaced, while any
// message or executable-tool change still refreshes the loop context.
func TestRequestUpdateForUnchangedContext(t *testing.T) {
	tool := &backgroundFakeTool{}
	message := agent.AgentMessage{User: &agent.UserMessage{}}
	messages := []agent.AgentMessage{message}
	tools := []agent.AgentTool{tool}
	input := agent.AgentContext{Messages: messages, Tools: tools}
	context := &agent.AgentContext{Messages: messages, Tools: []agent.AgentTool{tool}}
	model := &ai.Model{}
	update := requestUpdateFor(input, context, model, ai.ModelThinkingLevel("off"))
	if update == nil || update.Context != nil || update.Model != model || update.ThinkingLevel == nil {
		t.Fatal("unchanged context was replaced or model update lost", update)
	}

	changedMessages := &agent.AgentContext{Messages: []agent.AgentMessage{{User: &agent.UserMessage{}}}, Tools: context.Tools}
	if update := requestUpdateFor(input, changedMessages, model, ai.ModelThinkingLevel("off")); update.Context == nil {
		t.Fatal("changed message identity did not refresh context")
	}
	changedTools := &agent.AgentContext{Messages: messages, Tools: []agent.AgentTool{&backgroundFakeTool{}}}
	if update := requestUpdateFor(input, changedTools, model, ai.ModelThinkingLevel("off")); update.Context == nil {
		t.Fatal("changed tool identity did not refresh context")
	}
}

// TestVisibleContextMessagesExtendsCachedPrefix pins the append-only cache
// contract: one backing array scans only its suffix, while a replaced backing
// array filters its system messages again.
func TestVisibleContextMessagesExtendsCachedPrefix(t *testing.T) {
	session := &Session{}
	system := agent.AgentMessage{System: &ai.SystemMessage{}}
	user := agent.AgentMessage{User: &agent.UserMessage{}}
	assistant := agent.AgentMessage{Assistant: &agent.AssistantMessage{}}
	messages := make([]agent.AgentMessage, 0, 4)
	messages = append(messages, system, user)
	first := session.visibleContextMessages(messages)
	if len(first) != 1 || first[0].User != user.User {
		t.Fatal("initial visible projection is wrong", first)
	}
	messages = append(messages, assistant)
	second := session.visibleContextMessages(messages)
	if len(second) != 2 || second[1].Assistant != assistant.Assistant || &second[0] != &first[0] {
		t.Fatal("append did not extend the cached visible projection", first, second)
	}

	replacement := []agent.AgentMessage{system, assistant}
	third := session.visibleContextMessages(replacement)
	if len(third) != 1 || third[0].Assistant != assistant.Assistant {
		t.Fatal("replacement reused a stale visible projection", third)
	}
}
