package agent

import "testing"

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
