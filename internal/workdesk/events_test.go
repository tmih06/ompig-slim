package workdesk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ompig-slim/internal/workdesk"
)

// fileEvents decodes an events file. Every line must be a whole event with an
// ID that appears once.
func fileEvents(t *testing.T, path string) []workdesk.WorkerEvent {
	t.Helper()
	assertNoDuplicateEvents(t, path)
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open events file: %v", err)
	}
	defer f.Close()
	var events []workdesk.WorkerEvent
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(line) > 0 {
				t.Fatalf("unfinished last line %q", line)
			}
			return events
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
		var ev workdesk.WorkerEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatalf("invalid event JSON %q: %v", line, err)
		}
		events = append(events, ev)
	}
}

// inputs is "request_id content" of each input event, in file order.
func inputs(events []workdesk.WorkerEvent) []string {
	var got []string
	for _, ev := range events {
		if ev.Type == "input" {
			got = append(got, ev.RequestID+" "+ev.Content)
		}
	}
	return got
}

func readBytes(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A two-turn conversation is rebuilt from the events file alone: each input
// with its request ID, the reply after it, and the usage that ends the turn.
func TestEventsFileAloneRebuildsTheConversation(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, []string{"", "reply-one", "reply-two"}[calls.Add(1)])
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(ctx, []string{
			"run", "--resident", "--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture", "--request-id", "res-events", "first question",
		}, rec)
	}()
	rec.nextResult(t)
	appendControlLine(t, filepath.Join(state, "control.jsonl"), map[string]any{"seq": 1, "content": "second question"})
	rec.nextResult(t)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resident worker did not exit on cancel")
	}

	var got []string
	for _, ev := range fileEvents(t, filepath.Join(state, "events.jsonl")) {
		if ev.At <= 0 {
			t.Errorf("event without a time: %+v", ev)
		}
		switch ev.Type {
		case "input":
			got = append(got, "input "+ev.RequestID+" "+ev.Content)
		case "text":
			got = append(got, "text "+ev.Content)
		case "usage":
			got = append(got, "usage "+ev.StopReason)
		}
	}
	want := []string{
		"input res-events first question", "text reply-one", "usage stop",
		"input res-events/1 second question", "text reply-two", "usage stop",
	}
	if !slices.Equal(got, want) {
		t.Errorf("conversation = %q, want %q", got, want)
	}
}

// A resume writes what the file lacks from the durable store, however far back,
// and a plain run keeps an events file without being asked.
func TestResumeRebuildsALostEventsFile(t *testing.T) {
	var calls atomic.Int32
	// Enough tool rounds that the conversation outgrows one view window.
	const rounds = 40
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= rounds {
			toolCall(w, "bash", map[string]any{"command": "true"})
			return
		}
		answer(w, "all rounds done")
	})
	var out strings.Builder
	if err := workdesk.Run(t.Context(), []string{
		"run", "--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture", "--request-id", "req-rebuild", "do the rounds",
	}, &out); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	path := filepath.Join(state, "events.jsonl")
	want := readBytes(t, path)
	if got := inputs(fileEvents(t, path)); !slices.Equal(got, []string{"req-rebuild do the rounds"}) {
		t.Fatalf("inputs = %q", got)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := workdesk.Run(t.Context(), []string{"resume", "--state", state}, &out); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if got := readBytes(t, path); got != want {
		t.Errorf("rebuilt events file differs: %d bytes, want %d", len(got), len(want))
	}
}

// Killing the worker while a tool runs, with a steering message admitted and a
// half-written line left behind, loses and repeats nothing on resume.
func TestKillMidTurnKeepsEveryEvent(t *testing.T) {
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		text := requestText(t, body)
		switch {
		case strings.Contains(text, "steer the tool turn"):
			answer(w, "steered")
		case strings.Contains(text, "start the slow tool") && !strings.Contains(body, `"role":"tool"`):
			toolCall(w, "bash", map[string]any{"command": "touch started && sleep 2; echo done > finished"})
		default:
			answer(w, "ok")
		}
	})
	control := filepath.Join(state, "control.jsonl")
	path := filepath.Join(state, "events.jsonl")
	first, _ := startHost(t, []string{
		"run", "--resident", "--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture", "--request-id", "res-kill", "hello",
	})
	waitForStatus(t, state, 15*time.Second, func(s workdesk.Result) bool { return s.Turn == 1 && s.Waiting })
	appendControlLine(t, control, map[string]any{"seq": 1, "content": "start the slow tool"})
	waitForFile(t, filepath.Join(state, "events.jsonl"))
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(cwd, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tool never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	appendControlLine(t, control, map[string]any{"seq": 2, "content": "steer the tool turn"})
	waitForStatus(t, state, 10*time.Second, func(s workdesk.Result) bool { return s.LastSeq == 2 })
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()
	writeTorn(t, path, `{"id":"999:0:0","type":"te`)

	resumeUntilReceipt(t, state)
	events := fileEvents(t, path)
	want := []string{"res-kill hello", "res-kill/1 start the slow tool", "res-kill/2 steer the tool turn"}
	if got := inputs(events); !slices.Equal(got, want) {
		t.Errorf("inputs = %q, want %q", got, want)
	}

	// The file is exactly what the durable store holds: nothing lost or added.
	kept := readBytes(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	resumeUntilReceipt(t, state)
	if got := readBytes(t, path); got != kept {
		t.Errorf("events file differs from the store:\n%s\nstore:\n%s", kept, got)
	}
	// The killed host's shell outlives it and holds cwd, which Windows cannot
	// remove while it runs.
	waitForFile(t, filepath.Join(cwd, "finished"))
}

func writeTorn(t *testing.T, path, partial string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(partial)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// resumeUntilReceipt resumes a resident workdesk, waits for it to settle, and
// stops it.
func resumeUntilReceipt(t *testing.T, state string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() { done <- workdesk.Run(ctx, []string{"resume", "--resident", "--state", state}, rec) }()
	if r := rec.nextResult(t); r.Status != "done" {
		t.Fatalf("resumed receipt = %+v", r)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("resumed shutdown error: %v", err)
	}
}
