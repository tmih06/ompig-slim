package codingagent

import "testing"

// TestModelCommandRouting keeps persistent model management dispatch on /model.
func TestModelCommandRouting(t *testing.T) {
	registry := NewSlashRegistry()
	hub := 0
	sc := &SlashContext{ShowModelHub: func() { hub++ }, Append: func(string) {}}
	if err := registry.DispatchHeadless(sc, "/model", nil); err != nil {
		t.Fatal(err)
	}
	if hub != 1 {
		t.Fatalf("manager=%d", hub)
	}
}
