package agent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestApplyUpdateCopyFollowsHookContract(t *testing.T) {
	messages := []AgentMessage{{User: &UserMessage{}}}
	context := &AgentContext{Messages: messages}

	ordinary := &loopRun{h: &loopHost{}}
	ordinary.applyUpdate(context, nil, nil, false)
	if len(ordinary.context) != 1 || &ordinary.context[0] == &messages[0] {
		t.Fatal("ordinary hook replacement was not copied")
	}

	readOnly := &loopRun{h: &loopHost{}}
	readOnly.applyUpdate(context, nil, nil, true)
	if len(readOnly.context) != 1 || &readOnly.context[0] != &messages[0] {
		t.Fatal("read-only hook replacement was copied")
	}
}

func TestLLMMemoReturnedTranscriptIsStable(t *testing.T) {
	previousFloor := llmMemoMinMessages
	llmMemoMinMessages = 2
	defer func() { llmMemoMinMessages = previousFloor }()
	user := func(text string) *UserMessage {
		return &UserMessage{Role: RoleUser, Content: ai.UserText(text)}
	}
	memo := llmMemo{}
	first := memo.convert([]AgentMessage{{User: user("one")}, {User: user("two")}})
	memo.convert([]AgentMessage{{User: user("changed")}, {User: user("two")}})
	content, ok := first[0].(ai.UserMessage).Content.(ai.UserText)
	if !ok || string(content) != "one" {
		t.Fatalf("returned transcript changed after a later conversion: %#v", first[0])
	}
}
