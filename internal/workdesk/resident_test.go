package workdesk_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ompig-slim/internal/workdesk"
)

type lineRecorder struct {
	mu    sync.Mutex
	lines []string
	buf   []byte
	ch    chan string
}

func newLineRecorder() *lineRecorder {
	return &lineRecorder{ch: make(chan string, 32)}
}

func (r *lineRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	for {
		idx := bytes.IndexByte(r.buf, '\n')
		if idx < 0 {
			break
		}
		line := string(r.buf[:idx])
		r.buf = r.buf[idx+1:]
		r.lines = append(r.lines, line)
		r.ch <- line
	}
	return len(p), nil
}

func (r *lineRecorder) nextResult(t *testing.T) workdesk.Result {
	t.Helper()
	select {
	case line := <-r.ch:
		var res workdesk.Result
		if err := json.Unmarshal([]byte(line), &res); err != nil {
			t.Fatalf("unmarshal receipt %q: %v", line, err)
		}
		return res
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for resident turn receipt")
		return workdesk.Result{}
	}
}

func appendControlLine(t *testing.T, path string, msg map[string]any) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

func readStatus(t *testing.T, state string) workdesk.Result {
	t.Helper()
	var out bytes.Buffer
	if err := workdesk.Run(context.Background(), []string{"status", "--state", state}, &out); err != nil {
		t.Fatalf("status failed: %v", err)
	}
	var res workdesk.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("status unmarshal %q: %v", out.String(), err)
	}
	return res
}

func waitForStatus(t *testing.T, state string, timeout time.Duration, pred func(workdesk.Result) bool) workdesk.Result {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last workdesk.Result
	var lastErr error
	for time.Now().Before(deadline) {
		var out bytes.Buffer
		err := workdesk.Run(context.Background(), []string{"status", "--state", state}, &out)
		if err != nil {
			lastErr = err
			time.Sleep(25 * time.Millisecond)
			continue
		}
		if err := json.Unmarshal(out.Bytes(), &last); err != nil {
			t.Fatalf("status unmarshal %q: %v", out.String(), err)
		}
		lastErr = nil
		if pred(last) {
			return last
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for status predicate; last=%+v err=%v", last, lastErr)
	return last
}

func assertNoDuplicateEvents(t *testing.T, eventsPath string) int {
	t.Helper()
	f, err := os.Open(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := make(map[string]int)
	count := 0
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var ev struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(line, &ev); err != nil {
				t.Fatalf("invalid event JSON %q: %v", line, err)
			}
			if ev.ID == "" {
				t.Fatalf("missing event id in %q", line)
			}
			seen[ev.ID]++
			if seen[ev.ID] > 1 {
				t.Fatalf("duplicate event id %q in %s", ev.ID, eventsPath)
			}
			count++
		}
		if readErr == io.EOF {
			return count
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
	}
}

func TestResidentMultiTurnAndContextRecall(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		n := calls.Add(1)
		answer(w, fmt.Sprintf("reply-turn-%d", n))
	})

	eventsPath := filepath.Join(state, "worker-events.jsonl")
	controlPath := filepath.Join(state, "control.jsonl")
	args := []string{
		"run", "--resident",
		"--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture",
		"--request-id", "res-multi",
		"--events-file", eventsPath,
		"initial-token-ALPHA",
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(ctx, args, rec)
	}()

	r1 := rec.nextResult(t)
	if r1.Status != "done" || r1.Turn != 1 || !r1.Waiting || r1.Question != "" || r1.LastSeq != 0 || r1.EventsOffset <= 0 {
		t.Fatalf("turn 1 receipt = %+v", r1)
	}
	st1 := readStatus(t, state)
	if st1.Status != "done" || st1.Turn != 1 || !st1.Waiting || st1.Question != "" || st1.LastSeq != 0 || st1.EventsOffset <= 0 {
		t.Fatalf("turn 1 status = %+v", st1)
	}

	// Append 3 sequential follow-up messages (covering both content and text fields).
	followUps := []map[string]any{
		{"seq": 1, "id": "m1", "content": "follow-up-one"},
		{"seq": 2, "id": "m2", "text": "follow-up-two"},
		{"seq": 3, "id": "m3", "content": "follow-up-three"},
	}
	prevOffset := st1.EventsOffset
	for i, msg := range followUps {
		appendControlLine(t, controlPath, msg)
		wantTurn := i + 2
		wantSeq := int64(i + 1)
		res := rec.nextResult(t)
		if res.Status != "done" || res.Turn != wantTurn || !res.Waiting || res.Question != "" || res.LastSeq != wantSeq {
			t.Fatalf("turn %d receipt = %+v", wantTurn, res)
		}
		st := readStatus(t, state)
		if st.Turn != wantTurn || !st.Waiting || st.LastSeq != wantSeq || st.EventsOffset <= prevOffset {
			t.Fatalf("turn %d status = %+v (prevOffset=%d)", wantTurn, st, prevOffset)
		}
		prevOffset = st.EventsOffset
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("clean shutdown while waiting returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resident worker did not exit on cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 4 {
		t.Fatalf("provider calls = %d, want 4", len(bodies))
	}
	turn2Text := requestText(t, bodies[1])
	if !strings.Contains(turn2Text, "initial-token-ALPHA") || !strings.Contains(turn2Text, "reply-turn-1") || !strings.Contains(turn2Text, "follow-up-one") {
		t.Fatalf("turn 2 omitted turn 1 context: %s", turn2Text)
	}

	// Conflicting --resident flag on repeat run must be rejected.
	conflictArgs := []string{
		"run", "--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture",
		"--request-id", "res-multi",
		"initial-token-ALPHA",
	}
	if err := workdesk.Run(context.Background(), conflictArgs, new(bytes.Buffer)); err == nil {
		t.Fatal("conflicting --resident flag was accepted")
	}

	// Identical repeat run --resident must be idempotent without re-running work.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	rec2 := newLineRecorder()
	done2 := make(chan error, 1)
	go func() {
		done2 <- workdesk.Run(ctx2, args, rec2)
	}()
	repeatRes := rec2.nextResult(t)
	if repeatRes.Turn != 4 || !repeatRes.Waiting || repeatRes.LastSeq != 3 {
		t.Fatalf("repeat run receipt = %+v", repeatRes)
	}
	cancel2()
	if err := <-done2; err != nil {
		t.Fatalf("repeat run shutdown error: %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("repeat run re-executed work: calls=%d", calls.Load())
	}
	assertNoDuplicateEvents(t, eventsPath)
}

func TestResidentDeduplicatesSeqLiveAndAfterRestart(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		answer(w, fmt.Sprintf("dedup-reply-%d", n))
	})
	eventsPath := filepath.Join(state, "events.jsonl")
	controlPath := filepath.Join(state, "control.jsonl")

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	rec1 := newLineRecorder()
	done1 := make(chan error, 1)
	go func() {
		done1 <- workdesk.Run(ctx1, []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "res-dedup",
			"--events-file", eventsPath,
			"turn 1",
		}, rec1)
	}()

	r1 := rec1.nextResult(t)
	if r1.Turn != 1 {
		t.Fatalf("turn 1 = %+v", r1)
	}

	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "first follow-up"})
	r2 := rec1.nextResult(t)
	if r2.Turn != 2 || r2.LastSeq != 1 {
		t.Fatalf("turn 2 = %+v", r2)
	}

	// Replay seq=1 live alongside a fresh seq=2.
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "duplicate seq 1 live"})
	appendControlLine(t, controlPath, map[string]any{"seq": 2, "content": "fresh seq 2"})
	r3 := rec1.nextResult(t)
	if r3.Turn != 3 || r3.LastSeq != 2 {
		t.Fatalf("turn 3 = %+v", r3)
	}
	if calls.Load() != 3 {
		t.Fatalf("live duplicate seq executed: calls=%d", calls.Load())
	}

	cancel1()
	if err := <-done1; err != nil {
		t.Fatalf("shutdown 1: %v", err)
	}

	// Append another replay of seq=2 plus new seq=3 before resuming.
	appendControlLine(t, controlPath, map[string]any{"seq": 2, "content": "duplicate seq 2 offline"})
	appendControlLine(t, controlPath, map[string]any{"seq": 3, "content": "fresh seq 3"})

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	rec2 := newLineRecorder()
	done2 := make(chan error, 1)
	go func() {
		done2 <- workdesk.Run(ctx2, []string{"resume", "--resident", "--state", state}, rec2)
	}()

	// First emitted receipt on resume is the already-settled turn 3, then turn 4 for seq=3.
	resumed := rec2.nextResult(t)
	if resumed.Turn != 3 || resumed.LastSeq != 2 {
		t.Fatalf("resumed receipt = %+v", resumed)
	}
	r4 := rec2.nextResult(t)
	if r4.Turn != 4 || r4.LastSeq != 3 || !r4.Waiting {
		t.Fatalf("turn 4 = %+v", r4)
	}
	if calls.Load() != 4 {
		t.Fatalf("replayed seq executed after restart: calls=%d", calls.Load())
	}

	cancel2()
	if err := <-done2; err != nil {
		t.Fatalf("shutdown 2: %v", err)
	}
	if n := assertNoDuplicateEvents(t, eventsPath); n == 0 {
		t.Fatal("expected committed events")
	}
}

func TestResidentMidTurnSteering(t *testing.T) {
	firstReached := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	var secondBody string
	var calls atomic.Int32

	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		switch calls.Add(1) {
		case 1:
			firstReached <- struct{}{}
			select {
			case <-r.Context().Done():
				return
			case <-releaseFirst:
			}
			toolCall(w, "write", map[string]any{"path": "steered.txt", "content": "step1\n"})
		default:
			mu.Lock()
			secondBody = body
			mu.Unlock()
			answer(w, "steered-complete")
		}
	})
	t.Cleanup(func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	})

	controlPath := filepath.Join(state, "control.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(ctx, []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "res-steer",
			"start long work",
		}, rec)
	}()

	select {
	case <-firstReached:
	case <-time.After(15 * time.Second):
		t.Fatal("turn 1 never reached model")
	}

	// Send steering message while turn 1 is still active (blocked in model call).
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "STEER_DIRECTIVE_42"})
	busyStatus := waitForStatus(t, state, 10*time.Second, func(s workdesk.Result) bool {
		return s.LastSeq == 1
	})
	if busyStatus.Waiting {
		t.Fatalf("expected busy status while steering, got waiting=true: %+v", busyStatus)
	}

	close(releaseFirst)

	res := rec.nextResult(t)
	if res.Status != "done" || !res.Waiting || res.LastSeq != 1 || res.Answer != "steered-complete" {
		t.Fatalf("steered result = %+v", res)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown error: %v", err)
	}

	mu.Lock()
	body := secondBody
	mu.Unlock()
	if calls.Load() != 2 {
		t.Fatalf("calls=%d, want 2 (steer should inject into active run after tool round)", calls.Load())
	}
	if !strings.Contains(requestText(t, body), "STEER_DIRECTIVE_42") {
		t.Fatalf("second model request did not receive steering message: %s", body)
	}
}

func TestResidentCrashAndResume(t *testing.T) {
	turn2Reached := make(chan struct{}, 1)
	releaseTurn2 := make(chan struct{})
	var calls atomic.Int32

	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = ioReadBody(r)
		switch calls.Add(1) {
		case 1:
			answer(w, "turn-1-ok")
		case 2:
			turn2Reached <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-releaseTurn2:
			}
		case 3:
			answer(w, "turn-2-recovered")
		default:
			answer(w, "turn-3-after-resume")
		}
	})
	t.Cleanup(func() { close(releaseTurn2) })

	eventsPath := filepath.Join(state, "events.jsonl")
	controlPath := filepath.Join(state, "control.jsonl")

	first, _ := startHost(t, []string{
		"run", "--resident",
		"--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture",
		"--request-id", "res-crash",
		"--events-file", eventsPath,
		"initial work",
	})

	// Wait for turn 1 to settle into waiting state and flush its committed events.
	st1 := waitForStatus(t, state, 15*time.Second, func(s workdesk.Result) bool {
		return s.Turn == 1 && s.Waiting && s.EventsOffset > 0
	})
	if st1.LastSeq != 0 {
		t.Fatalf("expected last_seq == 0 after turn 1: %+v", st1)
	}

	// Trigger turn 2 and SIGKILL the resident process mid-turn.
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "work that crashes"})
	select {
	case <-turn2Reached:
	case <-time.After(15 * time.Second):
		t.Fatal("turn 2 never reached model")
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()

	crashedStatus := readStatus(t, state)
	if crashedStatus.Waiting || crashedStatus.Turn != 2 || crashedStatus.LastSeq != 1 {
		t.Fatalf("crashed status = %+v", crashedStatus)
	}

	// Resume in resident mode; seq=1 is already in control.jsonl and must not be re-admitted.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(ctx, []string{"resume", "--resident", "--state", state}, rec)
	}()

	r2 := rec.nextResult(t)
	if r2.Status != "done" || r2.Turn != 2 || !r2.Waiting || r2.LastSeq != 1 || r2.Answer != "turn-2-recovered" {
		t.Fatalf("recovered turn 2 receipt = %+v", r2)
	}

	// Send seq=2 and verify turn 3 runs cleanly.
	appendControlLine(t, controlPath, map[string]any{"seq": 2, "content": "next turn after recovery"})
	r3 := rec.nextResult(t)
	if r3.Status != "done" || r3.Turn != 3 || !r3.Waiting || r3.LastSeq != 2 || r3.Answer != "turn-3-after-resume" {
		t.Fatalf("turn 3 receipt = %+v", r3)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("resumed shutdown error: %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("calls=%d want 4 (1 turn1 + 1 crashed turn2 + 1 recovered turn2 + 1 turn3)", calls.Load())
	}
	assertNoDuplicateEvents(t, eventsPath)
}

func TestResidentDeduplicatesUnsequencedMessagesAfterRestart(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, fmt.Sprintf("reply-%d", calls.Add(1)))
	})
	controlPath := filepath.Join(state, "control.jsonl")
	start := func(args ...string) (*lineRecorder, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		rec := newLineRecorder()
		done := make(chan error, 1)
		go func() { done <- workdesk.Run(ctx, args, rec) }()
		return rec, func() {
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		}
	}

	rec, stop := start("run", "--resident", "--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture", "--request-id", "res-unseq", "turn 1")
	rec.nextResult(t)
	appendControlLine(t, controlPath, map[string]any{"content": "unsequenced"})
	if res := rec.nextResult(t); res.Turn != 2 {
		t.Fatalf("turn 2 = %+v", res)
	}
	stop()

	rec, stop = start("resume", "--resident", "--state", state)
	rec.nextResult(t)
	appendControlLine(t, controlPath, map[string]any{"content": "after restart"})
	if res := rec.nextResult(t); res.Turn != 3 {
		t.Fatalf("replayed line ran again: %+v", res)
	}
	stop()
	if calls.Load() != 3 {
		t.Fatalf("calls=%d want 3", calls.Load())
	}
}

func TestResumeRejectsResidentForOneShotAssignment(t *testing.T) {
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, "once") })
	run := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "one-shot", "work"}
	if err := workdesk.Run(context.Background(), run, new(bytes.Buffer)); err != nil {
		t.Fatal(err)
	}
	// Bounded so a regression that enters resident mode fails instead of hanging.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := workdesk.Run(ctx, []string{"resume", "--resident", "--state", state}, new(bytes.Buffer))
	if err == nil || !strings.Contains(err.Error(), "resident assignment") {
		t.Fatalf("resume --resident error = %v", err)
	}
}

func TestResidentStopFinishesTheToolWithoutAnEventsFile(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			answer(w, "done")
			return
		}
		toolCall(w, "bash", map[string]any{"command": "touch started; sleep 1; touch finished"})
	})
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(t.Context(), []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "res-stop",
			"run the slow tool",
		}, io.Discard)
	}()

	started := time.NewTicker(10 * time.Millisecond)
	defer started.Stop()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for waiting := true; waiting; {
		select {
		case <-started.C:
			_, err := os.Stat(filepath.Join(cwd, "started"))
			waiting = err != nil
		case <-deadline.C:
			t.Fatal("the tool never started")
		}
	}
	appendControlLine(t, filepath.Join(state, "control.jsonl"), map[string]any{"stop": true})

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
	case <-deadline.C:
		t.Fatal("the worker did not stop")
	}
	if _, err := os.Stat(filepath.Join(cwd, "finished")); err != nil {
		t.Errorf("stop cut the running tool off: %v", err)
	}
}

func TestResidentStopDuringAModelCallExitsCleanly(t *testing.T) {
	asked := make(chan struct{}, 1)
	state, cwd := fixture(t, func(_ http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		asked <- struct{}{}
		<-r.Context().Done() // never answers
	})
	done := make(chan error, 1)
	go func() {
		done <- workdesk.Run(t.Context(), []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "res-stop-model",
			"think forever",
		}, io.Discard)
	}()

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	select {
	case <-asked:
	case <-deadline.C:
		t.Fatal("the model was never asked")
	}
	appendControlLine(t, filepath.Join(state, "control.jsonl"), map[string]any{"stop": true})
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stop during a model call: %v", err)
		}
	case <-deadline.C:
		t.Fatal("the worker did not stop")
	}
}
