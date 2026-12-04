package workdesk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ompig-slim/internal/nightshiftworker"
	"ompig-slim/internal/workdesk"
)

func runWorker(ctx context.Context, args []string, out io.Writer) error {
	if args[0] == "run" {
		args = append([]string{"run", "--extension", nightshiftworker.ExtensionID}, args[1:]...)
	}
	return workdesk.RunWithExtension(ctx, args, out, nightshiftworker.Extension())
}

func readWorkerStatus(t *testing.T, state string) workdesk.Result {
	t.Helper()
	var out bytes.Buffer
	if err := runWorker(t.Context(), []string{"status", "--state", state}, &out); err != nil {
		t.Fatal(err)
	}
	var result workdesk.Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("status %q: %v", out.String(), err)
	}
	return result
}

// answerWithToolCall emits an assistant message that carries report text beside
// the tool call, as a model does when it reports and asks in one message.
func answerWithToolCall(w http.ResponseWriter, text string, args map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	raw, _ := json.Marshal(args)
	contentDelta, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}}})
	toolDelta, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "fixture-call", "type": "function", "function": map[string]any{"name": "ask_lead", "arguments": string(raw)}}}}, "finish_reason": nil}}})
	fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", contentDelta, toolDelta)
}

// TestAskLeadEndsTheTurnAndWaitsForAnAnswer drives the resident question
// contract: the turn ends at ask_lead, status exposes the question, the next
// control message is the answer, and it reaches the model of the next turn.
func TestAskLeadEndsTheTurnAndWaitsForAnAnswer(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		switch calls.Add(1) {
		case 1:
			answerWithToolCall(w, "Found a blocking fork in the design.", map[string]any{"question": "Use the existing table or add a new one?"})
		default:
			answer(w, "Added the column to the existing table.")
		}
	})

	controlPath := filepath.Join(state, "control.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- runWorker(ctx, []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "ask-resident",
			"schema change",
		}, rec)
	}()

	r1 := rec.nextResult(t)
	if r1.Status != "done" || !r1.Waiting || r1.Question != "Use the existing table or add a new one?" {
		t.Fatalf("question receipt = %+v", r1)
	}
	if r1.Answer != "Found a blocking fork in the design." {
		t.Fatalf("report text did not survive the terminate round: %+v", r1)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("ask_lead did not end the turn: %d model rounds", got)
	}
	st := readWorkerStatus(t, state)
	if st.Status != "done" || !st.Waiting || st.Question != r1.Question || st.Turn != 1 {
		t.Fatalf("question status = %+v", st)
	}

	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "Use the existing table."})
	r2 := rec.nextResult(t)
	if r2.Status != "done" || !r2.Waiting || r2.Question != "" || r2.Turn != 2 || r2.LastSeq != 1 {
		t.Fatalf("answer receipt = %+v", r2)
	}
	st2 := readWorkerStatus(t, state)
	if st2.Question != "" || st2.Turn != 2 || !st2.Waiting {
		t.Fatalf("answered status = %+v", st2)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("model rounds = %d, want 2", len(bodies))
	}
	turn2 := requestText(t, bodies[1])
	if !strings.Contains(turn2, "Use the existing table or add a new one?") {
		t.Fatalf("the answer turn lost the question: %s", turn2)
	}
	if !strings.Contains(turn2, "Use the existing table.") {
		t.Fatalf("the answer did not reach the next turn: %s", turn2)
	}
}

// TestAskLeadOneShotEndsWithStatusQuestion checks the batch contract: without
// --resident the run exits after reporting status question, and status agrees.
func TestAskLeadOneShotEndsWithStatusQuestion(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		answerWithToolCall(w, "", map[string]any{"question": "Deploy to staging or production?"})
	})
	var out bytes.Buffer
	run := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "ask-batch", "deploy the service"}
	if err := runWorker(context.Background(), run, &out); err != nil {
		t.Fatalf("a question is the designed end of a batch run, not a failure: %v", err)
	}
	var result workdesk.Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if result.Status != "question" || result.Question != "Deploy to staging or production?" {
		t.Fatalf("batch receipt = %+v", result)
	}
	if result.Waiting {
		t.Fatalf("a one-shot run does not wait: %+v", result)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("ask_lead did not end the turn: %d model rounds", got)
	}
	st := readWorkerStatus(t, state)
	if st.Status != "question" || st.Question != "Deploy to staging or production?" {
		t.Fatalf("batch status = %+v", st)
	}
}

// TestAskLeadQueuedMessageAnswersTheQuestion covers the race the transcript
// order resolves: a control message admitted while the question turn is still
// running is the next inbox message, so it is the answer once it is placed.
func TestAskLeadQueuedMessageAnswersTheQuestion(t *testing.T) {
	reached := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var bodies []string
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := ioReadBody(r)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		switch calls.Add(1) {
		case 1:
			reached <- struct{}{}
			select {
			case <-r.Context().Done():
				return
			case <-release:
			}
			answerWithToolCall(w, "", map[string]any{"question": "Which region?"})
		default:
			answer(w, "Deployed to eu-west.")
		}
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	controlPath := filepath.Join(state, "control.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLineRecorder()
	done := make(chan error, 1)
	go func() {
		done <- runWorker(ctx, []string{
			"run", "--resident",
			"--state", state, "--cwd", cwd,
			"--model", "desk-fixture/fixture",
			"--request-id", "ask-race",
			"deploy somewhere",
		}, rec)
	}()

	select {
	case <-reached:
	case <-time.After(15 * time.Second):
		t.Fatal("turn 1 never reached the model")
	}
	// The answer is admitted before the question is even asked: it queues.
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "eu-west"})
	close(release)

	res := rec.nextResult(t)
	if res.Status != "done" {
		t.Fatalf("receipt = %+v", res)
	}
	final := res
	if final.Turn == 1 {
		final = rec.nextResult(t)
	}
	if final.Turn != 2 || !final.Waiting {
		t.Fatalf("answer receipt = %+v", final)
	}
	if final.Question != "" {
		t.Fatalf("the queued answer left the question pending: %+v", final)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("model rounds = %d, want 2", len(bodies))
	}
	if !strings.Contains(requestText(t, bodies[1]), "eu-west") {
		t.Fatalf("the queued answer never reached the answer turn: %s", requestText(t, bodies[1]))
	}
}

// TestAskLeadQuestionSurvivesReopen reopens the workdesk after the question
// turn: the derivation is a pure function of the durable store, so a resumed
// resident worker reports the same question and the same answer consumes it.
func TestAskLeadQuestionSurvivesReopen(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			answerWithToolCall(w, "", map[string]any{"question": "Merge as one commit or two?"})
			return
		}
		answer(w, "Merged as two commits.")
	})
	controlPath := filepath.Join(state, "control.jsonl")
	run := func(args ...string) (*lineRecorder, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		rec := newLineRecorder()
		done := make(chan error, 1)
		go func() { done <- runWorker(ctx, args, rec) }()
		return rec, func() {
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		}
	}

	rec, stop := run("run", "--resident", "--state", state, "--cwd", cwd,
		"--model", "desk-fixture/fixture", "--request-id", "ask-reopen", "merge the branches")
	r1 := rec.nextResult(t)
	if r1.Question != "Merge as one commit or two?" {
		t.Fatalf("question receipt = %+v", r1)
	}
	stop()

	rec, stop = run("resume", "--resident", "--state", state)
	resumed := rec.nextResult(t)
	if resumed.Turn != 1 || !resumed.Waiting || resumed.Question != "Merge as one commit or two?" {
		t.Fatalf("resumed receipt lost the question: %+v", resumed)
	}
	appendControlLine(t, controlPath, map[string]any{"seq": 1, "content": "two commits"})
	r2 := rec.nextResult(t)
	if r2.Turn != 2 || r2.Question != "" || !r2.Waiting {
		t.Fatalf("answer after reopen = %+v", r2)
	}
	stop()
	if got := calls.Load(); got != 2 {
		t.Fatalf("the reopen re-ran work: %d model rounds", got)
	}
}

// TestAskLeadValidatesItsQuestion rejects the questions the contract cannot
// carry without ending the turn or corrupting the store.
func TestAskLeadValidatesItsQuestion(t *testing.T) {
	var calls atomic.Int32
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			answerWithToolCall(w, "", map[string]any{"question": ""})
		case 2:
			answerWithToolCall(w, "", map[string]any{"question": "   "})
		default:
			answer(w, "recovered")
		}
	})
	var out bytes.Buffer
	if err := runWorker(context.Background(), []string{
		"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture",
		"--request-id", "ask-invalid", "ask invalid questions",
	}, &out); err != nil {
		t.Fatal(err)
	}
	st := readWorkerStatus(t, state)
	if st.Question != "" {
		t.Fatalf("an invalid question was committed: %+v", st)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("the turn did not continue after a rejected question: %d rounds", got)
	}
}

// TestAskLeadIsOfferedAndExplained proves the durable run offers the tool the
// issue contracts, by its exact name, and that the worker instructions mention
// it, which the acceptance smoke run's ambiguous task leans on.
func TestAskLeadIsOfferedAndExplained(t *testing.T) {
	var mu sync.Mutex
	var body string
	state, cwd := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := ioReadBody(r)
		mu.Lock()
		body = raw
		mu.Unlock()
		answer(w, "done")
	})
	var out bytes.Buffer
	if err := runWorker(context.Background(), []string{
		"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture",
		"--request-id", "ask-offered", "look at the tools",
	}, &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var request struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("request body: %v", err)
	}
	names := make([]string, 0, len(request.Tools))
	for _, tool := range request.Tools {
		names = append(names, tool.Function.Name)
	}
	for _, want := range []string{"ask_lead", "update_progress", "bash"} {
		found := false
		for _, name := range names {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("tool %s not offered; got %v", want, names)
		}
	}
	if !strings.Contains(requestText(t, body), "ask_lead") {
		t.Fatal("the system prompt never mentions ask_lead")
	}
}
