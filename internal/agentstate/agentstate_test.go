package agentstate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// readDocument reads the document a publisher wrote into dir.
func readDocument(t *testing.T, dir string) Document {
	t.Helper()
	doc, err := Read(filepath.Join(dir, "status.json"))
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	return doc
}

func TestPublishWritesTheDocumentAtTheFixedPath(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "state", "agent")

	publisher := NewPublisherAt(root)
	publisher.Publish(Document{State: Working, Agent: "ompig-slim"})

	doc := readDocument(t, root)
	if doc.State != Working || doc.Agent != "ompig-slim" {
		t.Fatalf("document = %+v", doc)
	}
	if doc.Version != Version {
		t.Fatalf("version = %d, want %d", doc.Version, Version)
	}
	if doc.ProcessID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", doc.ProcessID, os.Getpid())
	}
	if _, err := time.Parse(time.RFC3339Nano, doc.UpdatedAt); err != nil {
		t.Fatalf("updated_at %q is not RFC 3339: %v", doc.UpdatedAt, err)
	}
}

func TestPathIsPerProcessUnderTheConfigurationRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PIG_HOME", root)

	path, err := Path()
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want := filepath.Join(root, "state", "agent", strconv.Itoa(os.Getpid()), "status.json")
	if path != want {
		t.Fatalf("Path() = %q, want %q", path, want)
	}

	other, err := pathForPID(4242)
	if err != nil {
		t.Fatalf("pathForPID: %v", err)
	}
	if other == path {
		t.Fatal("two processes must not share a document")
	}
}

func TestPublisherFollowsPigHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PIG_HOME", root)

	publisher := NewPublisher()
	if !publisher.Enabled() {
		t.Fatal("a resolvable configuration root must enable publishing")
	}
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})

	doc := readDocument(t, filepath.Join(root, "state", "agent", strconv.Itoa(os.Getpid())))
	if doc.State != Idle {
		t.Fatalf("state = %q", doc.State)
	}
}

func TestPublishIsAtomicAndNeverLeavesAPartialDocument(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})

	// A reader running concurrently must always see a complete document.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(filepath.Join(root, "status.json"))
			if err != nil {
				continue
			}
			var doc Document
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Errorf("read a partial document: %v", err)
				return
			}
			if doc.State == "" {
				t.Error("read a document with no state")
				return
			}
		}
	}()
	for i := 0; i < 40; i++ {
		state := Working
		if i%2 == 0 {
			state = Idle
		}
		publisher.Publish(Document{State: state, Agent: "ompig-slim"})
	}
	close(stop)
	wg.Wait()
}

func TestPublishSkipsARepeatedDocument(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})

	path := filepath.Join(root, "status.json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	// Repeating the same content must not rewrite the file: a watcher would
	// wake for a change that did not happen, and the timestamp would lie about
	// when the state last changed.
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("an identical document was rewritten: %v -> %v", before.ModTime(), after.ModTime())
	}

	// A real change still writes.
	publisher.Publish(Document{State: Working, Agent: "ompig-slim"})
	if got := readDocument(t, root).State; got != Working {
		t.Fatalf("state = %q, want working", got)
	}
}

func TestPublishKeepsEveryField(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	publisher.Publish(Document{
		State:       Blocked,
		Agent:       "ompig-slim",
		SessionID:   "session-1",
		SessionFile: "/home/u/.pi/agent/sessions/s.jsonl",
		Cwd:         "/home/u/code/thing",
		Mode:        "tui",
		Detail:      "Allow write to /tmp?",
		BlockedKind: "permission",
	})

	doc := readDocument(t, root)
	if doc.State != Blocked || doc.Detail != "Allow write to /tmp?" || doc.BlockedKind != "permission" {
		t.Fatalf("document = %+v", doc)
	}
	if doc.SessionFile != "/home/u/.pi/agent/sessions/s.jsonl" || doc.Cwd != "/home/u/code/thing" || doc.Mode != "tui" {
		t.Fatalf("session fields lost: %+v", doc)
	}
}

func TestPublishWithoutADestinationDoesNothing(t *testing.T) {
	var nilPublisher *Publisher
	nilPublisher.Publish(Document{State: Working})
	if nilPublisher.Enabled() {
		t.Fatal("a nil publisher must be disabled")
	}

	disabled := NewPublisherAt("")
	disabled.Publish(Document{State: Working})
	if disabled.Enabled() {
		t.Fatal("an empty destination must be disabled")
	}
}

func TestPublishToAnUnwritableDirWritesNothing(t *testing.T) {
	// A directory path where a directory cannot be created: the parent is a
	// regular file. Publish must stay silent (it returns nothing) and must
	// not leave a document behind.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	publisher := NewPublisherAt(filepath.Join(blocker, "state"))
	publisher.Publish(Document{State: Working})

	if _, err := Read(filepath.Join(publisher.dir, "status.json")); err == nil {
		t.Fatal("failed publish left a readable document behind")
	}
}

func TestRemoveDropsTheDocument(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})
	publisher.Remove()

	if _, err := Read(filepath.Join(root, "status.json")); !errors.Is(err, errNoState) {
		t.Fatalf("read after Remove = %v, want errNoState", err)
	}
}

func TestReadDistinguishesMissingFromCorrupt(t *testing.T) {
	dir := t.TempDir()
	if _, err := Read(filepath.Join(dir, "absent.json")); !errors.Is(err, errNoState) {
		t.Fatalf("missing file = %v, want errNoState", err)
	}

	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{"), 0o644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := Read(corrupt); err == nil || errors.Is(err, errNoState) {
		t.Fatalf("corrupt file = %v, want a decode error", err)
	}
}

func TestDocumentJSONUsesStableFieldNames(t *testing.T) {
	data, err := json.Marshal(Document{State: Working, Agent: "ompig-slim", Detail: "why"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(data)
	for _, field := range []string{`"state":"working"`, `"agent":"ompig-slim"`, `"detail":"why"`} {
		if !strings.Contains(text, field) {
			t.Fatalf("document JSON %s lacks %s", text, field)
		}
	}
	// Empty optional fields are omitted, so a consumer sees absence rather than
	// an empty string it has to special-case.
	if strings.Contains(text, `"session_id"`) {
		t.Fatalf("an empty session_id must be omitted: %s", text)
	}
}

// TestClockIsInjectable pins that Publish stamps the injected time, which is what
// lets a caller reason about document age without a real sleep.
func TestClockIsInjectable(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	fixed := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	publisher.clock = func() time.Time { return fixed }
	publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})

	if got, want := readDocument(t, root).UpdatedAt, fixed.Format(time.RFC3339Nano); got != want {
		t.Fatalf("updated_at = %q, want %q", got, want)
	}
}

// TestConcurrentSessionsKeepSeparateDocuments is the regression test for the
// defect that motivated per-process directories: with one shared file, the second
// session's publish overwrote the first, so a consumer watching a pane could see
// a rival session's state.
// TestRefreshRestampsAnUnchangedDocument pins the writer's half of the heartbeat
// contract.
//
// Publish deliberately suppresses a write whose content matches the last one, so
// an idle agent leaves a timestamp that ages. A reader applying [HeartbeatAfter]
// would then call a healthy agent unknown — which is what happened in practice: a
// session whose document stopped being written showed as busy or gone instead of
// idle. Refresh re-stamps the last document without changing its state, and
// invents nothing when the publisher has never published.
func TestRefreshRestampsAnUnchangedDocument(t *testing.T) {
	root := t.TempDir()
	publisher := NewPublisherAt(root)
	start := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	now := start
	publisher.clock = func() time.Time { return now }

	// Before any publish there is nothing to refresh.
	publisher.Refresh()
	if _, err := os.Stat(filepath.Join(root, "status.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Refresh invented a document: %v", err)
	}

	publisher.Publish(Document{State: Working, Agent: "ompig-slim"})
	if got := readDocument(t, root); got.State != Working || got.UpdatedAt != start.Format(time.RFC3339Nano) {
		t.Fatalf("published document = %+v", got)
	}

	now = start.Add(HeartbeatInterval)
	publisher.Refresh()
	refreshed := readDocument(t, root)
	if refreshed.State != Working {
		t.Fatalf("Refresh changed the state: %q", refreshed.State)
	}
	if refreshed.UpdatedAt != now.Format(time.RFC3339Nano) {
		t.Fatalf("updated_at = %q, want the refresh time", refreshed.UpdatedAt)
	}
	if staleAt(refreshed, now) {
		t.Fatal("a freshly refreshed document counted as stale")
	}
}

// TestStaleTracksDocumentAge pins the reader-side rule: a document older than its
// heartbeat window no longer describes its writer, and one without a readable
// timestamp never did.
func TestStaleTracksDocumentAge(t *testing.T) {
	now := time.Now()
	fresh := Document{UpdatedAt: now.Format(time.RFC3339Nano)}
	if staleAt(fresh, now) {
		t.Fatal("a current document counted as stale")
	}
	edge := Document{UpdatedAt: now.Add(-HeartbeatAfter).Format(time.RFC3339Nano)}
	if staleAt(edge, now) {
		t.Fatal("a document at the staleness edge counted as stale")
	}
	// The slack a second of RFC 3339 rounding needs must not become license for a
	// document that genuinely missed a beat.
	for name, doc := range map[string]Document{
		"missed a heartbeat": {UpdatedAt: now.Add(-HeartbeatAfter - 2*time.Second).Format(time.RFC3339Nano)},
		"no timestamp":       {},
		"unparseable":        {UpdatedAt: "yesterday"},
	} {
		if !staleAt(doc, now) {
			t.Fatalf("%s: a document that cannot prove it is current counted as fresh", name)
		}
	}
}

func TestConcurrentSessionsKeepSeparateDocuments(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PIG_HOME", root)

	firstDir := filepath.Join(root, "state", "agent", "1111")
	secondDir := filepath.Join(root, "state", "agent", "2222")
	first := NewPublisherAt(firstDir)
	second := NewPublisherAt(secondDir)
	first.Publish(Document{State: Working, Agent: "ompig-slim", SessionID: "s1", Cwd: "/a"})
	second.Publish(Document{State: Blocked, Agent: "ompig-slim", SessionID: "s2", Cwd: "/b"})

	if got := readDocument(t, firstDir); got.SessionID != "s1" || got.State != Working {
		t.Fatalf("first session's document was disturbed: %+v", got)
	}
	if got := readDocument(t, secondDir); got.SessionID != "s2" || got.State != Blocked {
		t.Fatalf("second session's document = %+v", got)
	}
}

func TestNewPublisherSweepsDeadProcessDirectories(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PIG_HOME", root)
	deadDir := filepath.Join(root, "state", "agent", "2147483646")
	NewPublisherAt(deadDir).Publish(Document{State: Working, Agent: "ompig-slim"})

	preserved := map[string]func(t *testing.T) string{
		"another live process": func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(root, "state", "agent", strconv.Itoa(os.Getppid()))
			NewPublisherAt(dir).Publish(Document{State: Idle, Agent: "ompig-slim"})
			return filepath.Join(dir, "status.json")
		},
		"missing document": func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(root, "state", "agent", "2147483645")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			return dir
		},
		"malformed document": func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(root, "state", "agent", "2147483644")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "status.json")
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"non-process entry": func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(root, "state", "agent", "not-a-process")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "status.json")
			if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		},
	}
	paths := map[string]string{}
	for name, setup := range preserved {
		paths[name] = setup(t)
	}

	_ = NewPublisher()

	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("dead process directory survived the sweep: %v", err)
	}
	for name, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s was swept: %v", name, err)
		}
	}
}

// TestPublisherKeepsPIDAndDirectoryInAgreement pins the invariant readers depend on:
// the document's pid is the directory it lives in, whether the publisher was built
// from the live process or for another one.
func TestPublisherKeepsPIDAndDirectoryInAgreement(t *testing.T) {
	for _, pid := range []int{os.Getpid(), 4242} {
		dir := filepath.Join(t.TempDir(), strconv.Itoa(pid))
		publisher := NewPublisherAt(dir)
		publisher.Publish(Document{State: Idle, Agent: "ompig-slim"})
		if got := readDocument(t, dir).ProcessID; got != pid {
			t.Fatalf("document pid = %d, want the directory's %d", got, pid)
		}
	}
}
