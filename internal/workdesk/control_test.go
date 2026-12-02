package workdesk

import "testing"

func TestDecodeControlMessagesDoesNotConsumePartialJSONL(t *testing.T) {
	messages, consumed := decodeControlMessages([]byte(`{"content":"first"}
{"content":"partial"`))
	if len(messages) != 1 || messages[0].Content != "first" || consumed != int64(len(`{"content":"first"}
`)) {
		t.Fatalf("messages=%+v consumed=%d", messages, consumed)
	}
}

func TestDecodeControlMessagesNormalizesTextAndSkipsBlank(t *testing.T) {
	input := `{"seq":1,"id":"m1","content":"from content"}
{"seq":2,"id":"m2","text":"from text"}
{"seq":3,"content":"   ","text":"fallback text"}
{"seq":4,"content":"   ","text":"  "}
not json
{"seq":5,"text":"partial"`
	messages, consumed := decodeControlMessages([]byte(input))
	wantConsumed := int64(len(input) - len(`{"seq":5,"text":"partial"`))
	if consumed != wantConsumed {
		t.Fatalf("consumed=%d want %d", consumed, wantConsumed)
	}
	if len(messages) != 3 {
		t.Fatalf("len(messages)=%d want 3: %+v", len(messages), messages)
	}
	if messages[0].Seq != 1 || messages[0].ID != "m1" || messages[0].Content != "from content" {
		t.Fatalf("messages[0]=%+v", messages[0])
	}
	if messages[1].Seq != 2 || messages[1].ID != "m2" || messages[1].Content != "from text" {
		t.Fatalf("messages[1]=%+v", messages[1])
	}
	if messages[2].Seq != 3 || messages[2].Content != "fallback text" {
		t.Fatalf("messages[2]=%+v", messages[2])
	}
}
