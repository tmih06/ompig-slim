package workdesk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ompig-slim/internal/workdesk"
)

// fileEvent is the part of an events-file line the transcript contract keeps.
type fileEvent struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Content   string `json:"content"`
	RequestID string `json:"request_id"`
}

func readFileEvents(t *testing.T, path string) []fileEvent {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open events file: %v", err)
	}
	defer f.Close()
	var events []fileEvent
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var ev fileEvent
			if err := json.Unmarshal(line, &ev); err != nil {
				t.Fatalf("invalid event JSON %q: %v", line, err)
			}
			events = append(events, ev)
		}
		if readErr != nil {
			break
		}
	}
	return events
}

// inputIndexes returns the positions of the input events in order.
func inputIndexes(events []fileEvent) []int {
	var indexes []int
	for i, ev := range events {
		if ev.Type == "input" {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

// TestEventsFileRecordsEachAdmittedInput proves the events file alone rebuilds
// the conversation: every admitted message lands as an input event carrying its
// request ID, in order, with the turn's output between inputs.
func TestEventsFileRecordsEachAdmittedInput(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		answer(w, fmt.Sprintf("reply-%d", n))
	})

	controlPath := filepath.Join(state, "control.jsonl")
	args := []string{
		"run", "--resident",
		"--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture",
		"--request-id", "res-events",
		"initial-token-EVENTS",
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(ctx, args, rec)
	}()

	if r := rec.nextResult(t); r.Status != "done" || r.Turn != 1 {
		t.Fatalf("turn 1 receipt = %+v", r)
	}
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "id": "m1", "content": "follow-up-EVENTS-1"})
	if r := rec.nextResult(t); r.Status != "done" || r.Turn != 2 || r.LastSeq != 1 {
		t.Fatalf("turn 2 receipt = %+v", r)
	}
	appendControlLine(t, controlPath, map[string]any{"seq": 2, "id": "m2", "content": "follow-up-EVENTS-2"})
	if r := rec.nextResult(t); r.Status != "done" || r.Turn != 3 || r.LastSeq != 2 {
		t.Fatalf("turn 3 receipt = %+v", r)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resident worker did not exit on cancel")
	}

	eventsPath := filepath.Join(state, "events.jsonl")
	events := readFileEvents(t, eventsPath)
	indexes := inputIndexes(events)
	if len(indexes) != 3 {
		t.Fatalf("input events = %d, want 3; events: %+v", len(indexes), events)
	}

	wantContents := []string{"initial-token-EVENTS", "follow-up-EVENTS-1", "follow-up-EVENTS-2"}
	wantRequests := []string{"res-events", "res-events/1", "res-events/2"}
	for i, idx := range indexes {
		ev := events[idx]
		if ev.Content != wantContents[i] {
			t.Errorf("input %d content = %q, want %q", i, ev.Content, wantContents[i])
		}
		if ev.RequestID != wantRequests[i] {
			t.Errorf("input %d request_id = %q, want %q", i, ev.RequestID, wantRequests[i])
		}
		if i > 0 {
			// The events between two inputs are the previous turn's output:
			// at least one text event carrying that turn's reply.
			found := false
			for _, mid := range events[indexes[i-1]+1 : idx] {
				if mid.Type == "text" && strings.Contains(mid.Content, "reply-") {
					found = true
				}
			}
			if !found {
				t.Errorf("no reply text between input %d and input %d", i-1, i)
			}
		}
	}
	assertNoDuplicateEvents(t, eventsPath)
}

// TestOneShotRunKeepsADefaultEventsFile proves a plain run, with no
// --events-file, still leaves a transcript the controller can page.
func TestOneShotRunKeepsADefaultEventsFile(t *testing.T) {
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		answer(w, "one-shot-reply")
	})

	var out strings.Builder
	err := workdesk.Run(context.Background(), []string{
		"run",
		"--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture",
		"--request-id", "req-one-shot",
		"one-shot-prompt",
	}, &out)
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}

	events := readFileEvents(t, filepath.Join(state, "events.jsonl"))
	indexes := inputIndexes(events)
	if len(indexes) != 1 {
		t.Fatalf("input events = %d, want 1; events: %+v", len(indexes), events)
	}
	if got := events[indexes[0]]; got.Content != "one-shot-prompt" || got.RequestID != "req-one-shot" {
		t.Errorf("input event = %+v", got)
	}
}
