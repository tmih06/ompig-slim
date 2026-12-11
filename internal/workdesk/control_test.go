package workdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

// flakyConversation fails the next failures admissions of any line but the first.
type flakyConversation struct {
	harness.Conversation

	failures   int
	requestIDs []string
}

func (c *flakyConversation) Submit(_ context.Context, draft durable.SubmissionDraft) (durable.Submission, error) {
	c.requestIDs = append(c.requestIDs, *draft.RequestId)
	if *draft.RequestId != "job/offset-0" && c.failures > 0 {
		c.failures--
		return nil, errors.New("journal unavailable")
	}
	return nil, nil
}

func TestControlWatcherReportsSubmitFailureAndRetriesWithSameID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.jsonl")
	first := `{"content":"first"}` + "\r\n"
	if err := os.WriteFile(path, []byte(first+`{"content":"second"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conversation := &flakyConversation{failures: 2}
	var diagnostics bytes.Buffer
	notify := make(chan struct{}, 1)
	watcher := &controlWatcher{conversation: conversation, path: path, baseRequestID: "job", notify: notify, diagnostics: &diagnostics}

	watcher.poll(context.Background())
	if len(notify) != 1 {
		t.Fatal("the admitted line before the failure did not notify")
	}
	watcher.poll(context.Background())
	if n := strings.Count(diagnostics.String(), "\n"); n != 1 {
		t.Fatalf("diagnostics=%d want 1 for a repeated failure: %s", n, diagnostics.String())
	}
	var diagnostic map[string]string
	if err := json.Unmarshal(diagnostics.Bytes(), &diagnostic); err != nil || !strings.Contains(diagnostic["error"], "journal unavailable") {
		t.Fatalf("diagnostic=%q err=%v", diagnostics.String(), err)
	}

	second := "job/offset-" + strconv.Itoa(len(first))
	want := []string{"job/offset-0", second, "job/offset-0", second}
	if !slices.Equal(conversation.requestIDs, want) {
		t.Fatalf("request IDs=%q want %q", conversation.requestIDs, want)
	}
}

func TestControlWatcherDeduplicatesAllProblemsWhileAdmissionRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.jsonl")
	input := "not json\nalso not json\n{\"content\":\"second\"}\n"
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	conversation := &flakyConversation{failures: 2}
	var diagnostics bytes.Buffer
	watcher := &controlWatcher{conversation: conversation, path: path, baseRequestID: "job", diagnostics: &diagnostics}

	watcher.poll(context.Background())
	watcher.poll(context.Background())
	if n := strings.Count(diagnostics.String(), "\n"); n != 3 {
		t.Fatalf("diagnostics=%d want two decode problems and one admission failure without repeats: %s", n, diagnostics.String())
	}
	for _, token := range []string{"byte 0", "byte 9", "journal unavailable"} {
		if !strings.Contains(diagnostics.String(), token) {
			t.Fatalf("diagnostics missing %q: %s", token, diagnostics.String())
		}
	}
}

func TestControlWatcherReportsUnreadableFileButNotMissingFile(t *testing.T) {
	var diagnostics bytes.Buffer
	watcher := &controlWatcher{path: filepath.Join(t.TempDir(), "absent.jsonl"), diagnostics: &diagnostics}
	watcher.poll(context.Background())
	if diagnostics.Len() != 0 {
		t.Fatalf("missing control file was reported: %s", diagnostics.String())
	}
	watcher.path = "invalid\x00path"
	watcher.poll(context.Background())
	if !strings.Contains(diagnostics.String(), "stat control file") {
		t.Fatalf("stat failure was not reported: %q", diagnostics.String())
	}
}

func TestDecodeControlMessagesDoesNotConsumePartialJSONL(t *testing.T) {
	messages, consumed, _ := decodeControlMessages([]byte(`{"content":"first"}
{"content":"partial"`), 0)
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
	messages, consumed, problems := decodeControlMessages([]byte(input), 0)
	wantConsumed := int64(len(input) - len(`{"seq":5,"text":"partial"`))
	if consumed != wantConsumed {
		t.Fatalf("consumed=%d want %d", consumed, wantConsumed)
	}
	if len(messages) != 3 {
		t.Fatalf("len(messages)=%d want 3: %+v", len(messages), messages)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "not valid JSON") {
		t.Fatalf("problems=%v, want one invalid-JSON report for the garbage line", problems)
	}
	if messages[0].Seq != 1 || messages[0].Content != "from content" {
		t.Fatalf("messages[0]=%+v", messages[0])
	}
	if messages[1].Seq != 2 || messages[1].Content != "from text" {
		t.Fatalf("messages[1]=%+v", messages[1])
	}
	if messages[2].Seq != 3 || messages[2].Content != "fallback text" {
		t.Fatalf("messages[2]=%+v", messages[2])
	}
}

func TestResolveEventsPathUsesRecordedFile(t *testing.T) {
	state := t.TempDir()
	if got, err := ResolveEventsPath(state, ""); err != nil || got != filepath.Join(state, DefaultEventsFile) {
		t.Fatalf("no job: ResolveEventsPath = %q, %v", got, err)
	}
	if got, err := ResolveEventsPath(state, "flag.jsonl"); err != nil || got != "flag.jsonl" {
		t.Fatalf("flag did not win without a job: %q, %v", got, err)
	}
	job := assignment{Version: 1, RequestID: "resolve-test", EventsFile: filepath.Join(state, "recorded.jsonl")}
	if err := saveAssignment(state, job); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveEventsPath(state, ""); err != nil || got != job.EventsFile {
		t.Fatalf("recorded events file ignored: %q, %v, want %q", got, err, job.EventsFile)
	}
	if got, err := ResolveEventsPath(state, "flag.jsonl"); err != nil || got != "flag.jsonl" {
		t.Fatalf("flag did not win over the recorded file: %q, %v", got, err)
	}
	// A corrupt job must not fall back to partially decoded fields or the
	// default: guessing here would send the link to the wrong file while
	// Inspect hard-fails on the same job.
	if err := os.WriteFile(filepath.Join(state, JobFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveEventsPath(state, ""); err == nil || got != "" {
		t.Fatalf("corrupt job: ResolveEventsPath = %q, %v, want an error", got, err)
	}
}

func TestSameAssignmentIncludesEventsFile(t *testing.T) {
	a := assignment{Version: 1, RequestID: "r", EventsFile: "a.jsonl"}
	b := a
	b.EventsFile = "b.jsonl"
	if a.sameAssignment(b) {
		t.Fatal("assignments with different events files compared equal")
	}
	if !a.sameAssignment(a) {
		t.Fatal("an assignment does not compare equal to itself")
	}
}
