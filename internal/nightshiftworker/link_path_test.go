package nightshiftworker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnAnswerForAnotherEventsFileMovesNoOffset(t *testing.T) {
	state := t.TempDir()
	other := filepath.Join(state, "elsewhere.jsonl")
	sent := make(chan linkRequest, 1)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 1 {
			var request linkRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			sent <- request
			if _, err := w.Write([]byte(`{}`)); err != nil {
				t.Error(err)
			}
			return
		}
		// While the request is held, the assignment lands naming another file,
		// and the status cannot be read yet.
		if err := saveLinkTestJob(state, testJob{Version: 1, EventsFile: other}); err != nil {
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
	const line = `{"id":"e1","type":"text","content":"in the other file"}`
	writeFile(t, other, line+"\n")
	if _, err := link.exchange(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := <-sent
	if next.From != 0 || len(next.Events) != 1 || !strings.Contains(string(next.Events[0]), "in the other file") {
		t.Errorf("then sent from %d: %s; want the other file from its start", next.From, next.Events)
	}
}
