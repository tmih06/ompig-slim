package workdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

// fakeController answers link requests the way Nightshift does: it stores each
// event once per offset and sends the messages above after.
type fakeController struct {
	mu       sync.Mutex
	requests []linkRequest
	times    []time.Time
	stored   map[int64]int // offset -> times stored
	acked    int64
	messages []string
	stop     bool
	fail     []int // statuses to answer first
	drop     int   // answers to lose after storing
	hold     time.Duration
}

func (c *fakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer placeholder" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var request linkRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.requests = append(c.requests, request)
	c.times = append(c.times, time.Now())
	if len(c.fail) > 0 {
		status := c.fail[0]
		c.fail = c.fail[1:]
		c.mu.Unlock()
		w.WriteHeader(status)
		return
	}
	for _, raw := range request.Events {
		var event struct {
			Offset int64 `json:"offset"`
		}
		if json.Unmarshal(raw, &event) == nil && event.Offset > c.acked {
			c.stored[event.Offset]++
			c.acked = event.Offset
		}
	}
	var messages []map[string]any
	for i, text := range c.messages {
		if seq := int64(i + 1); seq > request.After {
			messages = append(messages, map[string]any{"seq": seq, "id": text, "text": text})
		}
	}
	reply := map[string]any{"ackedOffset": c.acked, "messages": messages, "stop": c.stop}
	dropped := c.drop > 0
	if dropped {
		c.drop--
	}
	hold := c.hold
	c.mu.Unlock()
	if dropped {
		panic(http.ErrAbortHandler)
	}
	if len(messages) == 0 && len(request.Events) == 0 && !c.stop {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(hold):
		}
	}
	// The client may have abandoned a held request.
	_ = json.NewEncoder(w).Encode(reply)
}

func (c *fakeController) seen() []linkRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.requests)
}

func (c *fakeController) storedCounts() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := make([]int, 0, len(c.stored))
	for _, n := range c.stored {
		counts = append(counts, n)
	}
	return counts
}

func startController(t *testing.T) (*fakeController, string) {
	t.Helper()
	controller := &fakeController{stored: map[int64]int{}, hold: 10 * time.Second}
	server := httptest.NewServer(controller)
	t.Cleanup(server.Close)
	return controller, server.URL
}

func testLinker(t *testing.T, state, url string) *linker {
	t.Helper()
	token := filepath.Join(state, "token")
	if err := os.WriteFile(token, []byte("placeholder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := newLinker(runOptions{statePath: state, linkURL: url, tokenPath: token}, io.Discard)
	l.look, l.backoffMin, l.backoffMax = 10*time.Millisecond, 20*time.Millisecond, 80*time.Millisecond
	return l
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// runLink runs l until the returned stop is called.
func runLink(t *testing.T, l *linker) (stop func(), done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- l.run(ctx)
	}()
	stop = func() {
		cancel()
		<-finished
	}
	t.Cleanup(stop)
	return stop, result
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(raw)
}

func TestLinkSurvivesADroppedResponseAndARestart(t *testing.T) {
	controller, url := startController(t)
	controller.messages, controller.drop = []string{"first"}, 1
	state := t.TempDir()
	events := filepath.Join(state, defaultEventsFile)
	control := filepath.Join(state, defaultControlFile)
	writeFile(t, events, `{"id":"1","type":"text"}`+"\n"+`{"id":"2","type":"text"}`+"\n"+`{"id":"3"`)

	stop, _ := runLink(t, testLinker(t, state, url))
	eventually(t, "the message", func() bool { return strings.Contains(readFile(t, control), "first") })
	stop()
	// A restarted link resends from the start and asks for nothing it has.
	stop, _ = runLink(t, testLinker(t, state, url))
	writeFile(t, events, `,"type":"text"}`+"\n")
	eventually(t, "the third event", func() bool { return len(controller.storedCounts()) == 3 })
	stop()

	if got := controller.storedCounts(); !slices.Equal(got, []int{1, 1, 1}) {
		t.Errorf("events stored %v times each", got)
	}
	if got := strings.Count(readFile(t, control), "\n"); got != 1 {
		t.Errorf("control file has %d lines: %q", got, readFile(t, control))
	}
	requests := controller.seen()
	if last := requests[len(requests)-1]; last.After != 1 {
		t.Errorf("after = %d, want the applied seq", last.After)
	}
}

func TestLinkAbandonsAHeldRequestForNews(t *testing.T) {
	controller, url := startController(t)
	state := t.TempDir()
	runLink(t, testLinker(t, state, url))
	eventually(t, "the first request", func() bool { return len(controller.seen()) == 1 })
	writeFile(t, filepath.Join(state, defaultEventsFile), `{"id":"1","type":"text"}`+"\n")
	started := time.Now()
	eventually(t, "the event", func() bool { return len(controller.storedCounts()) == 1 })
	if waited := time.Since(started); waited > time.Second {
		t.Errorf("a new event took %v while a request was held", waited)
	}
}

func TestIdleLinkSendsNothingMore(t *testing.T) {
	controller, url := startController(t)
	runLink(t, testLinker(t, t.TempDir(), url))
	time.Sleep(300 * time.Millisecond)
	if got := len(controller.seen()); got != 1 {
		t.Errorf("an idle link sent %d requests during one hold", got)
	}
}

// Reading the status touches the database's WAL. A link that took that for
// news would reread it, and run git, for as long as it lived.
func TestAnIdleLinkStopsRereadingItsOwnWorkdesk(t *testing.T) {
	state := t.TempDir()
	worker, err := openStorage(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := worker.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := saveAssignment(state, assignment{Version: 1, RequestID: "idle", CWD: state}); err != nil {
		t.Fatal(err)
	}
	l := testLinker(t, state, "http://127.0.0.1:1")
	reads := make([]bool, 0, 8)
	for range 8 {
		reads = append(reads, l.refresh(t.Context()))
		time.Sleep(20 * time.Millisecond) // past the file system's mtime grain
	}
	if slices.Contains(reads[3:], true) {
		t.Errorf("an unchanged workdesk was reread: %v", reads)
	}
}

func TestLinkExitsOnARefusedToken(t *testing.T) {
	controller, url := startController(t)
	controller.fail = []int{http.StatusUnauthorized}
	_, done := runLink(t, testLinker(t, t.TempDir(), url))
	select {
	case err := <-done:
		if !errors.Is(err, errLinkRefused) {
			t.Errorf("run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the link retried a refused token")
	}
	if got := len(controller.seen()); got != 1 {
		t.Errorf("sent %d requests after a 401", got)
	}
}

func TestLinkBacksOffOnServerAndConnectionErrors(t *testing.T) {
	controller, url := startController(t)
	controller.fail = []int{500, 502, 503, 500, 500}
	runLink(t, testLinker(t, t.TempDir(), url))
	eventually(t, "recovery", func() bool { return len(controller.seen()) == 6 })
	controller.mu.Lock()
	defer controller.mu.Unlock()
	ms := time.Millisecond
	for i, want := range []time.Duration{20 * ms, 40 * ms, 80 * ms, 80 * ms, 80 * ms} {
		if gap := controller.times[i+1].Sub(controller.times[i]); gap < want {
			t.Errorf("retry %d after %v, want at least %v", i+1, gap, want)
		}
	}
	unreachable := testLinker(t, t.TempDir(), "http://127.0.0.1:1")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := unreachable.run(ctx); err != nil {
		t.Errorf("a connection error ended the link: %v", err)
	}
}

func TestLinkStopTellsTheWorkerAndUploadsTheRest(t *testing.T) {
	controller, url := startController(t)
	controller.stop = true
	state := t.TempDir()
	control := filepath.Join(state, defaultControlFile)
	writeFile(t, control, `{"seq":1,"content":"unfinished`)
	worker := flock.New(filepath.Join(state, "owner.lock"))
	if owned, err := worker.TryLock(); err != nil || !owned {
		t.Fatalf("lock: %v %v", owned, err)
	}
	_, done := runLink(t, testLinker(t, state, url))
	eventually(t, "the stop line", func() bool { return strings.Contains(readFile(t, control), `"stop":true`) })
	writeFile(t, filepath.Join(state, defaultEventsFile), `{"id":"last","type":"tool_result"}`+"\n")
	select {
	case err := <-done:
		t.Fatalf("the link left before the worker: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := worker.Unlock(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the link outlived the worker")
	}
	if got := controller.storedCounts(); len(got) != 1 {
		t.Errorf("stored %d events, want the last one", len(got))
	}
	messages, _ := decodeControlMessages([]byte(readFile(t, control)), 0)
	if len(messages) != 1 || !messages[0].Stop {
		t.Errorf("control file reads %+v", messages)
	}
}

func TestStopWaitsForTheRunningTool(t *testing.T) {
	path := filepath.Join(t.TempDir(), defaultControlFile)
	writeFile(t, path, `{"stop":true}`+"\n"+`{"seq":9,"content":"too late"}`+"\n")
	busy, stopped := true, 0
	watcher := &controlWatcher{path: path, diagnostics: io.Discard, stopper: &residentStopper{
		busy: func() bool { return busy },
		stop: func() { stopped++ },
	}}
	watcher.poll(t.Context())
	if stopped != 0 {
		t.Fatal("stopped during a tool call")
	}
	busy = false
	watcher.poll(t.Context())
	if stopped == 0 {
		t.Error("did not stop once the tool finished")
	}
}

func TestLinkRetriesEveryAnswerButARefusalAndFollowsNoRedirect(t *testing.T) {
	followed := false
	for name, reply := range map[string]http.HandlerFunc{
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				followed = true
			}
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		},
		"forbidden": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
		"malformed": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "not json") },
		"oversized": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"messages":[{"seq":1,"text":"`+strings.Repeat("x", linkMaxReply)+`"}]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(reply)
			defer server.Close()
			_, err := testLinker(t, t.TempDir(), server.URL).post(t.Context(), linkRequest{})
			if err == nil || errors.Is(err, errLinkRefused) {
				t.Errorf("post = %v, want an error the link retries", err)
			}
		})
	}
	if followed {
		t.Error("the link followed a redirect")
	}
}

func TestLinkBatchesStayWithinTheControllersLimits(t *testing.T) {
	line := func(size int) string {
		return `{"type":"text","content":"` + strings.Repeat("x", size) + `"}` + "\n"
	}
	for name, test := range map[string]struct {
		events string
		want   int
	}{
		"by count": {strings.Repeat(line(1), linkMaxEvents+1), linkMaxEvents},
		// Each line is under linkMaxEvent, so it goes whole.
		"by bytes": {strings.Repeat(line(linkMaxEvent-100), 4), 3},
		"no junk":  {"not json\n" + line(1), 1},
	} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			writeFile(t, filepath.Join(state, defaultEventsFile), test.events)
			events, err := testLinker(t, state, "http://unused").readEvents()
			if err != nil {
				t.Fatal(err)
			}
			size := 0
			for _, event := range events {
				size += len(event)
			}
			if len(events) != test.want {
				t.Errorf("%d events, want %d", len(events), test.want)
			}
			if len(events) > linkMaxEvents || size > linkMaxBytes {
				t.Errorf("a batch of %d events and %d bytes", len(events), size)
			}
		})
	}
}

func TestLinkCutsAHugeEventShort(t *testing.T) {
	huge := strings.Repeat("x", linkMaxEvent)
	raw, ok := encodeLinkEvent([]byte(`{"id":"1","input":{"a":"b"},"content":"`+huge+`","output":"`+huge+`"}`), 7)
	if !ok || len(raw) > 3*linkMaxText {
		t.Fatalf("encoded %v, %d bytes", ok, len(raw))
	}
	var event map[string]any
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	if _, kept := event["input"]; kept || event["id"] != "1" || event["offset"] != float64(7) {
		t.Errorf("event = id %v, offset %v, input kept %v", event["id"], event["offset"], kept)
	}
	if cut, ok := event["truncated"].(bool); !ok || !cut {
		t.Errorf("a cut event is not marked: %v", event["truncated"])
	}
}

func TestStopExitsCleanlyOnlyForItsOwnCancellation(t *testing.T) {
	stopped, stop := context.WithCancelCause(t.Context())
	stop(errStopRequested)
	shutdown, cancel := context.WithCancelCause(t.Context())
	cancel(nil)
	lost := errors.New("write the receipt: broken pipe")
	for name, test := range map[string]struct {
		ctx       context.Context
		err, want error
	}{
		"stop cancels the wait":  {stopped, fmt.Errorf("wait: %w", context.Canceled), nil},
		"stop cancels the model": {stopped, fmt.Errorf("model: %w", errStopRequested), nil},
		"stop between turns":     {stopped, nil, nil},
		"a failure after a stop": {stopped, lost, lost},
		"a cancel without stop":  {shutdown, context.Canceled, context.Canceled},
	} {
		if got := residentExit(test.ctx, test.err); !errors.Is(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

// Each batch says where it starts, so a controller can tell the next batch
// from one that skips events it never received.
func TestLinkSaysWhereEachBatchStarts(t *testing.T) {
	controller, url := startController(t)
	state := t.TempDir()
	events := filepath.Join(state, defaultEventsFile)
	first, second := `{"id":"1","type":"text"}`+"\n", `{"id":"2","type":"text"}`+"\n"
	writeFile(t, events, first)
	stop, _ := runLink(t, testLinker(t, state, url))
	defer stop()
	eventually(t, "the first event", func() bool { return len(controller.storedCounts()) == 1 })
	writeFile(t, events, second)
	eventually(t, "the second event", func() bool { return len(controller.storedCounts()) == 2 })

	var starts []int64
	for _, request := range controller.seen() {
		if len(request.Events) > 0 {
			starts = append(starts, request.From)
		}
	}
	if want := []int64{0, int64(len(first))}; !slices.Equal(starts, want) {
		t.Errorf("batches start at %v, want %v", starts, want)
	}
}

// A link started before run records its events file must still find it: run,
// resume, and status all resolve --events-file, then job.json's path, then the
// state directory's default.
func TestLinkReadsTheEventsFileJobRecorded(t *testing.T) {
	controller, url := startController(t)
	state := t.TempDir()
	events := filepath.Join(state, "custom-events.jsonl")

	stop, _ := runLink(t, testLinker(t, state, url))
	defer stop()
	eventually(t, "the first request", func() bool { return len(controller.seen()) == 1 })

	// The assignment lands after the link started, naming a non-default file.
	if err := saveAssignment(state, assignment{Version: 1, RequestID: "job-events", CWD: state, EventsFile: events}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, events, `{"id":"1","type":"text"}`+"\n"+`{"id":"2","type":"text"}`+"\n")
	eventually(t, "the events", func() bool { return len(controller.storedCounts()) == 2 })
}

func TestLinkPrefersTheEventsFileFlag(t *testing.T) {
	controller, url := startController(t)
	state := t.TempDir()
	flagged := filepath.Join(state, "flagged.jsonl")
	if err := saveAssignment(state, assignment{Version: 1, RequestID: "job-events", CWD: state, EventsFile: filepath.Join(state, "job.jsonl")}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(state, "job.jsonl"), `{"id":"job","type":"text"}`+"\n")
	writeFile(t, flagged, `{"id":"flag","type":"text"}`+"\n")

	l := testLinker(t, state, url)
	l.eventsFlag = flagged
	stop, _ := runLink(t, l)
	defer stop()
	eventually(t, "the flagged event", func() bool { return len(controller.storedCounts()) == 1 })
	var got strings.Builder
	for _, request := range controller.seen() {
		for _, raw := range request.Events {
			got.Write(raw)
		}
	}
	if !strings.Contains(got.String(), `"id":"flag"`) || strings.Contains(got.String(), `"id":"job"`) {
		t.Errorf("the flag's file was not the one read: %s", got.String())
	}
}
