package ai

import "testing"

func TestCollapseSingleSystemMessageReplaysNumericSections(t *testing.T) {
	ten, two := "ten", "two"
	context := newTranscriptContext([]Message{SystemMessage{
		Content: SystemText("base"),
		Sections: OrderedSections{
			{Name: "10", Value: &ten},
			{Name: "2", Value: &two},
		},
	}})

	collapsed := CollapseSystemMessages(context)
	if collapsed.Len() != 1 {
		t.Fatalf("collapsed length = %d", collapsed.Len())
	}
	message, ok := collapsed.At(0).(SystemMessage)
	if !ok {
		t.Fatalf("collapsed message type = %T", collapsed.At(0))
	}
	if len(message.Sections) != 2 || message.Sections[0].Name != "2" || message.Sections[1].Name != "10" {
		t.Fatalf("sections were not replayed in JavaScript object order: %#v", message.Sections)
	}
}

func TestCollapseSinglePlainSystemMessageBorrowsTranscript(t *testing.T) {
	context := newTranscriptContext([]Message{
		SystemMessage{Content: SystemText("base")},
		UserMessage{Content: UserText("hello")},
	})

	collapsed := CollapseSystemMessages(context)
	if collapsed.Len() != context.Len() || &collapsed.messages[0] != &context.messages[0] {
		t.Fatal("plain single-system transcript was rebuilt")
	}
}
