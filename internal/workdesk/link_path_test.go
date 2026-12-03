package workdesk

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAnAnswerForAnotherEventsFileMovesNoOffset(t *testing.T) {
	state := t.TempDir()
	other := filepath.Join(state, "elsewhere.jsonl")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// While the request is held, the assignment lands naming another file,
		// and the status cannot be read yet.
		if err := saveAssignment(state, assignment{Version: 1, EventsFile: other}); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(filepath.Join(state, "session.sqlite"), []byte("not a database, not yet"), 0o600); err != nil {
			t.Error(err)
		}
		time.Sleep(300 * time.Millisecond)
		if _, err := w.Write([]byte(`{"ackedOffset":100}`)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	link := testLinker(t, state, server.URL)

	if _, err := link.exchange(t.Context()); err != nil {
		t.Fatal(err)
	}
	if link.eventsPath != other {
		t.Fatalf("the link never looked: events path %q", link.eventsPath)
	}
	if link.acked != 0 {
		t.Errorf("acked = %d from the other file's answer, want 0", link.acked)
	}
}
