// Package workdesk hosts PiG Durable independently of the daily coding runtime.
// A state directory owns one immutable assignment and one SQLite task journal.
package workdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"ompig-slim/internal/modelcontext"
	"ompig-slim/internal/privatefs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/env"
	envnode "github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/MichaelKinsy/PiG/durable/harness"
	durablesqlite "github.com/MichaelKinsy/PiG/durable/storage/sqlite"
	sqlitenode "github.com/MichaelKinsy/PiG/durable/storage/sqlite/node"
	"github.com/MichaelKinsy/PiG/durable/tools"
	"github.com/gofrs/flock"
)

const (
	cmdRun     = "run"
	cmdResume  = "resume"
	cmdStatus  = "status"
	cmdLink    = "link"
	statusDone = "done"

	eventInput          = "input"
	eventToolCall       = "tool_call"
	eventToolResult     = "tool_result"
	inputEntryKind      = "ompig.input"
	eventScanPageSize   = 256
	modelRefreshTimeout = 15 * time.Second
)

// assignment is the fsynced admission intent. Replaying its request ID bridges a
// crash between writing this file and admitting the input to the task journal.
// Version gates host policy changes independently of PiG's storage migrations.
type assignment struct {
	Version    int    `json:"version"`
	RequestID  string `json:"request_id"`
	Prompt     string `json:"prompt"`
	CWD        string `json:"cwd"`
	Model      string `json:"model"`
	MaxTurns   int    `json:"max_turns"`
	Resident   bool   `json:"resident,omitempty"`
	EventsFile string `json:"events_file,omitempty"`
}

func (a assignment) sameAssignment(other assignment) bool {
	return a.Version == other.Version &&
		a.RequestID == other.RequestID &&
		a.Prompt == other.Prompt &&
		a.CWD == other.CWD &&
		a.Model == other.Model &&
		a.MaxTurns == other.MaxTurns &&
		a.Resident == other.Resident
}

// Result is a committed submission receipt, not a claim that a PR is approved.
// Unanswered includes retry/turn-limit failures; pending needs a running host.
type Result struct {
	RequestID    string        `json:"request_id"`
	Status       string        `json:"status"`
	Answer       string        `json:"answer,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	Usage        []UsageReport `json:"usage,omitempty"`
	Events       []WorkerEvent `json:"events,omitempty"`
	Progress     ProgressView  `json:"progress"`
	Turn         int           `json:"turn"`
	Waiting      bool          `json:"waiting"`
	Question     string        `json:"question"`
	LastSeq      int64         `json:"last_seq"`
	EventsOffset int64         `json:"events_offset"`
}

// WorkerEvent is a provider-neutral transcript event suitable for a daemon
// adapter: an admitted input, assistant text, a tool call or result, or the
// usage of one model response.
type WorkerEvent struct {
	ID      string         `json:"id,omitempty"`
	Type    string         `json:"type"`
	CallID  string         `json:"call_id,omitempty"`
	Tool    string         `json:"tool,omitempty"`
	Content string         `json:"content,omitempty"`
	Input   map[string]any `json:"input,omitempty"`
	Output  string         `json:"output,omitempty"`
	Usage   *UsageReport   `json:"usage,omitempty"`
	// RequestID is the submission's deduplication key on input events, so a
	// reader can match the message to the inbox seq that carried it. It is
	// empty on inputs PiG writes itself, such as a continuation.
	RequestID string `json:"request_id,omitempty"`
	// StopReason is why the model response ended, on usage events. "stop" and
	// "length" end a turn; "toolUse" continues it.
	StopReason string `json:"stop_reason,omitempty"`
	// At is the committed message's time in Unix milliseconds.
	At int64 `json:"at,omitempty"`
}

// UsageReport is the provider usage attached to one durable worker receipt.
// It intentionally uses Multica's daemon usage vocabulary so a factory can
// forward it without guessing provider-specific fields.
type UsageReport struct {
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	InputTokens      int     `json:"input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CacheReadTokens  int     `json:"cache_read_tokens"`
	CacheWriteTokens int     `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
}

type runOptions struct {
	help        bool
	command     string
	statePath   string
	eventsPath  string
	controlPath string
	resident    bool
	linkURL     string
	tokenPath   string
	job         assignment
}

func parseRunOptions(args []string) (runOptions, error) {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return runOptions{help: true}, nil
		}
	}
	if len(args) == 0 {
		return runOptions{}, errors.New("usage: durable run|resume|status|link --state DIR [options]")
	}
	opts := runOptions{command: args[0]}
	if opts.command != cmdRun && opts.command != cmdResume && opts.command != cmdStatus && opts.command != cmdLink {
		return runOptions{}, fmt.Errorf("unknown durable command %q", opts.command)
	}
	flags := flag.NewFlagSet("durable "+opts.command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var state string
	flags.StringVar(&state, "state", "", "persistent workdesk directory (required)")
	flags.StringVar(&opts.eventsPath, "events-file", "", "append committed worker events as JSONL")
	flags.StringVar(&opts.controlPath, "control-file", "", "read supplemental prompts as JSONL")
	if opts.command == cmdRun || opts.command == cmdResume {
		flags.BoolVar(&opts.resident, "resident", false, "keep the worker alive across turns")
	}
	if opts.command == cmdLink {
		flags.StringVar(&opts.linkURL, "url", "", "controller link endpoint (required)")
		flags.StringVar(&opts.tokenPath, "token-file", "", "file holding the bearer token (required)")
	}
	if opts.command == cmdRun {
		flags.StringVar(&opts.job.CWD, "cwd", "", "repository directory (required)")
		flags.StringVar(&opts.job.Model, "model", "", "provider/model (required)")
		flags.StringVar(&opts.job.RequestID, "request-id", "", "stable assignment identity (required)")
		flags.IntVar(&opts.job.MaxTurns, "max-turns", 100, "maximum tool rounds, retained across restart")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return runOptions{}, fmt.Errorf("parse durable %s flags: %w", opts.command, err)
	}
	if state == "" {
		return runOptions{}, errors.New("--state is required")
	}
	var err error
	if opts.statePath, err = filepath.Abs(state); err != nil {
		return runOptions{}, err
	}
	if opts.eventsPath != "" {
		if opts.eventsPath, err = filepath.Abs(opts.eventsPath); err != nil {
			return runOptions{}, err
		}
	}
	if opts.command == cmdRun {
		opts.job.Version = 1
		opts.job.Resident = opts.resident
		opts.job.EventsFile = opts.eventsPath
		opts.job.Prompt = strings.Join(flags.Args(), " ")
		if opts.job.CWD == "" || opts.job.Model == "" || strings.TrimSpace(opts.job.RequestID) == "" || strings.TrimSpace(opts.job.Prompt) == "" || opts.job.MaxTurns < 1 {
			return runOptions{}, errors.New("run requires --cwd, --model, --request-id, a prompt, and --max-turns >= 1")
		}
		if _, _, ok := strings.Cut(opts.job.Model, "/"); !ok {
			return runOptions{}, errors.New("--model must be provider/model")
		}
		if opts.job.CWD, err = filepath.Abs(opts.job.CWD); err != nil {
			return runOptions{}, err
		}
	} else if flags.NArg() != 0 {
		return runOptions{}, errors.New("resume/status/link accept no prompt")
	}
	if opts.command == cmdLink && (opts.linkURL == "" || opts.tokenPath == "") {
		return runOptions{}, errors.New("link requires --url and --token-file")
	}
	return opts, nil
}

// Run executes run/resume/status and writes one JSON receipt. Callers provide
// cancellation and handle errors; cancellation stops this host, not its durable
// assignment. Concurrent writers fail immediately; status never starts tasks.
func Run(ctx context.Context, args []string, out io.Writer) (runErr error) {
	opts, err := parseRunOptions(args)
	if err != nil {
		return err
	}
	if opts.help {
		if _, err = fmt.Fprintln(out, "usage: ompig-slim durable run --state DIR --cwd REPO --model PROVIDER/MODEL --request-id ID [--max-turns 100] [--resident] [--events-file FILE] [--control-file FILE] PROMPT\n       ompig-slim durable resume --state DIR [--resident] [--events-file FILE] [--control-file FILE]\n       ompig-slim durable status --state DIR [--events-file FILE]\n       ompig-slim durable link --state DIR --url URL --token-file FILE [--events-file FILE] [--control-file FILE]"); err != nil {
			return fmt.Errorf("write durable usage: %w", err)
		}
		return nil
	}
	if opts.command == cmdLink {
		return newLinker(opts, os.Stderr).run(ctx)
	}
	if opts.command == cmdStatus {
		job, loadErr := loadAssignment(opts.statePath)
		if loadErr != nil {
			return loadErr
		}
		result, statusErr := status(ctx, opts.statePath, opts.eventsPath, job)
		if statusErr != nil {
			return statusErr
		}
		return json.NewEncoder(out).Encode(result)
	}
	if opts.command == cmdResume {
		if _, err = os.Stat(opts.statePath); err != nil {
			return err
		}
	}
	if err = privatefs.EnsurePrivateDir(opts.statePath); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(opts.statePath, "owner.lock"))
	owned, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("workdesk already has an active owner")
	}
	defer func() { runErr = errors.Join(runErr, lock.Close()) }()

	job, err := loadOrSaveAssignment(opts)
	if err != nil {
		return err
	}
	info, err := os.Stat(job.CWD)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("saved --cwd is not a directory")
	}
	return executeWorkdesk(ctx, opts, job, out)
}

func loadOrSaveAssignment(opts runOptions) (assignment, error) {
	saved, err := loadAssignment(opts.statePath)
	if err == nil {
		if opts.command == cmdRun && !saved.sameAssignment(opts.job) {
			return assignment{}, errors.New("state belongs to another assignment; use resume or a new state directory")
		}
		if opts.command == cmdResume && opts.resident && !saved.Resident {
			return assignment{}, errors.New("--resident requires a resident assignment; resume without it or use a new state directory")
		}
		return saved, nil
	}
	if opts.command == cmdRun && errors.Is(err, os.ErrNotExist) {
		if saveErr := saveAssignment(opts.statePath, opts.job); saveErr != nil {
			return assignment{}, saveErr
		}
		return opts.job, nil
	}
	return assignment{}, err
}

func executeWorkdesk(ctx context.Context, opts runOptions, job assignment, out io.Writer) (runErr error) {
	cleanupCtx := context.WithoutCancel(ctx)
	models, err := coding.CreateModelRuntime(ctx, coding.CreateModelRuntimeOptions{})
	if err != nil {
		return err
	}
	defer models.Close()
	provider, id, _ := strings.Cut(job.Model, "/")
	if models.GetModel(provider, id) == nil {
		refreshCtx, cancel := context.WithTimeout(ctx, modelRefreshTimeout)
		models.Refresh(refreshCtx, ai.ModelsRefreshOptions{Providers: []string{provider}})
		cancel()
	}
	if models.GetModel(provider, id) == nil {
		return fmt.Errorf("model %s is unavailable; restore its provider configuration before resuming", job.Model)
	}
	storage, err := openStorage(opts.statePath)
	if err != nil {
		return err
	}
	registry := harness.CreateRegistry()
	if err = registry.Install(tools.CodingTools); err != nil {
		return errors.Join(err, storage.Close(cleanupCtx))
	}
	h, err := harness.OpenHarness(ctx, storage, harness.HarnessOptions{
		Models: models, Registry: registry,
		Identity: &ai.ClientIdentity{AttributionNull: true},
		Env: func(_ context.Context, _ harness.EnvTarget) (env.ExecutionEnv, error) {
			return envnode.NewNodeExecutionEnv(envnode.NodeExecutionEnvOptions{Cwd: job.CWD}), nil
		},
	})
	if err != nil {
		return errors.Join(err, storage.Close(cleanupCtx))
	}
	defer func() { runErr = errors.Join(runErr, h.Close(cleanupCtx)) }()
	if err = registry.Install(modelcontext.DurableExtension()); err != nil {
		return err
	}
	if err = registry.Install(newProgressExtension(job)); err != nil {
		return err
	}
	if err = registry.Install(newAskLeadExtension()); err != nil {
		return err
	}
	root, err := h.Root(ctx, &harness.RootOptions{Agent: &harness.AgentChange{
		Model: harness.SetTo(durable.ModelRef{Provider: provider, ModelId: id}), Cwd: harness.SetTo(job.CWD),
		MaxTurns:     harness.SetTo(float64(job.MaxTurns)),
		Instructions: harness.SetTo("Work autonomously on the assigned objective. Inspect the repository instructions, implement the change, run relevant checks, and inspect the diff. Use update_progress after meaningful milestones. When blocked on a decision only the lead can make, call ask_lead once with the question and stop; treat the next user message as the answer. Do not ask for routine confirmations. Never claim checks passed unless run. If a tool was interrupted, inspect its effects before deciding whether to retry. Report blockers honestly. Ticket orchestration, push and PR policy belong to the caller."),
	}})
	if err != nil {
		return err
	}
	// Every assignment keeps its transcript, so the events file alone can
	// rebuild the conversation; a resident worker also reads tool state from it.
	eventsPath := resolveEventsPath(opts.statePath, opts.eventsPath, job)
	eventWriter, err := newWorkerEventWriter(eventsPath, storage, root.Id())
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, eventWriter.Close(cleanupCtx)) }()
	// A crash may have left entries committed but not yet written.
	if err = eventWriter.sync(ctx); err != nil {
		return err
	}
	observation, err := h.ObserveConversation(ctx, root.Id(), eventWriter, nil)
	if err != nil {
		return err
	}
	defer observation.Detach()
	if job.Resident {
		controlPath := opts.controlPath
		if controlPath == "" {
			controlPath = filepath.Join(opts.statePath, defaultControlFile)
		}
		stopCtx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		stopper := &residentStopper{
			busy: eventWriter.toolRunning,
			stop: func() { stop(errStopRequested) },
		}
		return residentExit(stopCtx, runResident(stopCtx, h, root, storage, eventWriter, opts.statePath, eventsPath, controlPath, job, out, stopper))
	}
	return runOneShot(ctx, h, root, storage, eventWriter, opts.statePath, eventsPath, opts.controlPath, job, out)
}

func runOneShot(
	ctx context.Context,
	h harness.Harness,
	root harness.Conversation,
	storage durable.Storage,
	eventWriter *workerEventWriter,
	statePath string,
	eventsPath string,
	controlPath string,
	job assignment,
	out io.Writer,
) error {
	if controlPath != "" {
		loopCtx, cancelLoop := context.WithCancel(ctx)
		var wg sync.WaitGroup
		defer func() {
			cancelLoop()
			wg.Wait()
		}()
		records, err := scanAllSubmissions(ctx, storage)
		if err != nil {
			return err
		}
		summary := summarizeSubmissions(records, job)
		startControlWatcher(loopCtx, &wg, root, controlPath, job.RequestID, summary.admittedSeq, nil, nil)
	}
	submission, err := root.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText(job.Prompt), RequestId: &job.RequestID, InputEntry: inputEntry(job.RequestID)})
	if err != nil {
		return err
	}
	settled, err := submission.Wait(ctx)
	if err != nil {
		return err
	}
	if err = root.WaitForIdle(ctx); err != nil {
		return err
	}
	// As in a resident turn: no receipt before the file holds the turn.
	if err = eventWriter.sync(ctx); err != nil {
		return err
	}
	records, err := scanAllSubmissions(ctx, storage)
	if err != nil {
		return err
	}
	summary := summarizeSubmissions(records, job)
	offset := eventsFileOffset(statePath, eventsPath, job)
	result, err := receipt(ctx, storage, settled, job)
	if err != nil {
		return err
	}
	result.Turn = summary.turn
	result.Waiting = summary.waiting
	result.Question, err = questionOf(ctx, storage, settled.ConversationId, summary.lastInputEntry)
	if err != nil {
		return err
	}
	endAsQuestion(&result, job)
	result.LastSeq = summary.lastSeq
	result.EventsOffset = offset
	if usage, usageErr := h.Usage(ctx); usageErr == nil {
		result.Usage = usageReportsFromState(usage)
	}
	if err = json.NewEncoder(out).Encode(result); err != nil {
		return err
	}
	if result.Status != statusDone && result.Status != questionStatus {
		return fmt.Errorf("workdesk ended %s: %s", result.Status, result.Reason)
	}
	return nil
}

type controlMessage struct {
	Seq     int64  `json:"seq,omitempty"`
	ID      string `json:"id,omitempty"`
	Content string `json:"content"`
	Text    string `json:"text,omitempty"`
	Stop    bool   `json:"stop,omitempty"` // end a resident worker
	offset  int64  // byte position of the line in the control file
}

func (m controlMessage) messageText() string {
	if strings.TrimSpace(m.Content) != "" {
		return m.Content
	}
	return m.Text
}

func decodeControlMessages(data []byte, base int64) ([]controlMessage, int64) {
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		return nil, 0
	}
	consumed := int64(last + 1)
	var messages []controlMessage
	next := base
	for _, line := range strings.Split(string(data[:last]), "\n") {
		offset := next
		next += int64(len(line)) + 1
		line = strings.TrimSuffix(line, "\r")
		var message controlMessage
		if json.Unmarshal([]byte(line), &message) != nil {
			continue
		}
		text := message.messageText()
		if strings.TrimSpace(text) == "" && !message.Stop {
			continue
		}
		message.Content = text
		message.offset = offset
		messages = append(messages, message)
	}
	return messages, consumed
}

// openStorage opens PiG's canonical SQLite journal with FULL synchronization.
// Power-loss guarantees still depend on the volume honoring SQLite's fsyncs.
func openStorage(state string) (*durablesqlite.SqliteStorage, error) {
	path := filepath.Join(state, "session.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = errors.Join(file.Chmod(0o600), file.Close())
	if err != nil {
		return nil, err
	}
	db, err := sqlitenode.OpenNodeSqliteDatabase(path, sqlitenode.NodeSqliteDatabaseOptions{})
	if err != nil {
		return nil, err
	}
	if err = db.Exec("PRAGMA synchronous = FULL"); err != nil {
		db.Close()
		return nil, err
	}
	store, err := durablesqlite.Open(db)
	if err != nil {
		db.Close()
	}
	return store, err
}

// loadAssignment refuses unknown host versions rather than silently changing
// the recovery policy of an existing journal.
func loadAssignment(state string) (assignment, error) {
	var job assignment
	raw, err := os.ReadFile(filepath.Join(state, "job.json"))
	if err != nil {
		return job, err
	}
	if err = json.Unmarshal(raw, &job); err != nil {
		return job, err
	}
	if job.Version != 1 {
		return job, fmt.Errorf("unsupported workdesk version %d", job.Version)
	}
	return job, nil
}

// saveAssignment publishes admission intent atomically and syncs its file plus
// the directory entry where supported. A crash may leave an unused temp file.
func saveAssignment(state string, job assignment) error {
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(state, ".job-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0o600); err == nil {
		_, err = file.Write(raw)
	}
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(state, "job.json")); err != nil {
		return err
	}
	return privatefs.SyncDir(state)
}

// status reads committed records without opening a scheduler or using model
// credentials. An admission intent without a database is still pending work.
func status(ctx context.Context, state, eventsPath string, job assignment) (result Result, err error) {
	offset := eventsFileOffset(state, eventsPath, job)
	result = Result{RequestID: job.RequestID, Status: "pending", Progress: ProgressView{}, EventsOffset: offset}
	if _, statErr := os.Stat(filepath.Join(state, "session.sqlite")); errors.Is(statErr, os.ErrNotExist) {
		return result, nil
	} else if statErr != nil {
		return result, statErr
	}
	storage, openErr := openStorage(state)
	if openErr != nil {
		return result, openErr
	}
	cleanupCtx := context.WithoutCancel(ctx)
	defer func() {
		err = errors.Join(err, storage.Close(cleanupCtx))
	}()
	records, scanErr := scanAllSubmissions(ctx, storage)
	if scanErr != nil {
		return result, scanErr
	}
	if len(records) == 0 {
		return result, nil
	}
	summary := summarizeSubmissions(records, job)
	return receiptFromSummary(ctx, storage, summary, job, offset)
}

// eventFile is the events file as its writer uses it, open for appending.
type eventFile interface {
	io.WriteCloser
	Sync() error
}

// workerEventWriter appends the root conversation's committed entries to the
// events file. It reads them from storage, not from the view's window, so a
// resume or a slow observer never skips one.
type workerEventWriter struct {
	mu   sync.Mutex
	path string
	file eventFile
	// size is the bytes of whole events in the file.
	size     int64
	unsynced bool
	// broken holds why a partial event could not be removed; appending after it
	// would corrupt the next one, so nothing more is written.
	broken       error
	storage      durable.Storage
	conversation durable.ConversationId
	// next is the oldest entry that may still have events to write.
	next       durable.EntryId
	seenEvents map[string]struct{}
	running    map[string]struct{} // tool calls without a result yet
}

func newWorkerEventWriter(path string, storage durable.Storage, conversation durable.ConversationId) (*workerEventWriter, error) {
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := privatefs.EnsurePrivateDir(dir); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	seenEvents, whole, err := seedSeenEvents(path)
	if err != nil {
		return nil, err
	}
	// A crash mid-write leaves a line without its newline. Appending after it
	// would corrupt the next event, so it is cut; storage still has its entry.
	if info, statErr := os.Stat(path); statErr == nil && info.Size() > whole {
		if err := os.Truncate(path, whole); err != nil {
			return nil, fmt.Errorf("drop the unfinished event: %w", err)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := privatefs.RestrictFile(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return &workerEventWriter{
		path:         path,
		file:         file,
		size:         whole,
		storage:      storage,
		conversation: conversation,
		seenEvents:   seenEvents,
		running:      make(map[string]struct{}),
	}, nil
}

func (w *workerEventWriter) Advance(ctx context.Context, call durable.WatchCall[harness.ConversationView]) {
	if call.Kind != durable.WatchCallValue {
		return
	}
	// Nobody waits on a notification, so a failure is not kept: the next sync
	// retries, and Close syncs once more and returns what still fails.
	if err := w.sync(ctx); err != nil {
		return
	}
}

// sync appends every committed entry the file does not have yet, oldest first,
// and flushes them. A failure leaves the file ending at a whole event and next
// in place, so the following sync retries.
func (w *workerEventWriter) sync(ctx context.Context) (err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broken != nil {
		return w.broken
	}
	defer func() { err = errors.Join(err, w.flush()) }()
	ascending := durable.ScanAscending
	query := durable.EntryQuery{ConversationId: w.conversation, Order: &ascending}
	if from := w.next; from > 0 {
		query.MinEntryId = &from
	}
	var cursor durable.Cursor
	for {
		page, err := w.storage.ScanEntries(ctx, query, eventScanPageSize, cursor)
		if err != nil {
			return fmt.Errorf("read entries for the events file: %w", err)
		}
		for _, entry := range page.Items {
			if err := w.appendEntry(entry); err != nil {
				return err
			}
			w.next = entry.Id + 1
		}
		if page.Next == nil {
			return nil
		}
		cursor = *page.Next
	}
}

func (w *workerEventWriter) flush() error {
	if !w.unsynced {
		return nil
	}
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("sync the events file: %w", err)
	}
	w.unsynced = false
	return nil
}

// appendEntry writes the events of one entry that the file does not have.
func (w *workerEventWriter) appendEntry(entry durable.EntryRecord) error {
	for _, event := range workerEventsFromEntry(entry) {
		switch event.Type {
		case eventToolCall:
			w.running[event.CallID] = struct{}{}
		case eventToolResult:
			delete(w.running, event.CallID)
		}
		if _, dup := w.seenEvents[event.ID]; dup {
			continue
		}
		raw, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("encode event %s: %w", event.ID, err)
		}
		raw = append(raw, '\n')
		if _, err := w.file.Write(raw); err != nil {
			return errors.Join(fmt.Errorf("write event %s: %w", event.ID, err), w.dropPartial())
		}
		w.size += int64(len(raw))
		w.unsynced = true
		w.seenEvents[event.ID] = struct{}{}
	}
	return nil
}

// dropPartial cuts what a failed write left behind. It truncates by path:
// Windows refuses to truncate through a handle open for appending.
func (w *workerEventWriter) dropPartial() error {
	if err := os.Truncate(w.path, w.size); err != nil {
		w.broken = fmt.Errorf("drop the partial event: %w", err)
	}
	return w.broken
}

func (w *workerEventWriter) toolRunning() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.running) > 0
}

func (w *workerEventWriter) End(durable.WatchEnd) {}

// Close writes what is committed and not yet in the file, then closes it.
func (w *workerEventWriter) Close(ctx context.Context) error {
	err := w.sync(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	return errors.Join(err, w.file.Close())
}

// inputEntry places an admitted input as an application entry whose data
// names the submission request ID, so the events file can attribute the
// message to the inbox seq that carried it.
func inputEntry(requestID string) *durable.InputEntry {
	return &durable.InputEntry{
		Kind: inputEntryKind,
		Data: map[string]any{"request_id": requestID},
	}
}

// inputRequestID is the request ID an input entry carries, or "".
func inputRequestID(entry durable.EntryRecord) string {
	if entry.Kind != inputEntryKind {
		return ""
	}
	data, err := durable.FromJsonValue[struct {
		RequestID string `json:"request_id"`
	}](entry.Data)
	if err != nil {
		return ""
	}
	return data.RequestID
}

// workerEventsFromEntry is one entry's events. A user message is an input only
// on an input entry: compaction summaries and reset handoffs are also stored as
// user messages, and no lead sent them.
func workerEventsFromEntry(entry durable.EntryRecord) []WorkerEvent {
	isInput := entry.Kind == inputEntryKind || entry.Kind == durable.UserEntry.Kind
	var events []WorkerEvent
	for messageIndex, message := range entry.Model {
		for eventIndex, event := range workerEventsFromMessage(message) {
			if event.Type == eventInput {
				if !isInput {
					continue
				}
				event.RequestID = inputRequestID(entry)
			}
			event.ID = fmt.Sprintf("%d:%d:%d", entry.Id, messageIndex, eventIndex)
			events = append(events, event)
		}
	}
	return events
}

func workerEventsFromMessage(message ai.Message) []WorkerEvent {
	switch value := message.(type) {
	case ai.UserMessage:
		return []WorkerEvent{{Type: eventInput, Content: userContentText(value.Content), At: value.Timestamp}}
	case ai.AssistantMessage:
		events := make([]WorkerEvent, 0, len(value.Content))
		for _, block := range value.Content {
			switch block := block.(type) {
			case ai.TextContent:
				events = append(events, WorkerEvent{Type: "text", Content: block.Text, At: value.Timestamp})
			case ai.ToolCall:
				events = append(events, WorkerEvent{Type: eventToolCall, CallID: block.ID, Tool: block.Name, Input: block.Arguments, At: value.Timestamp})
			}
		}
		if value.Provider != "" || value.Model != "" || value.Usage.TotalTokens > 0 {
			events = append(events, WorkerEvent{Type: "usage", StopReason: string(value.StopReason), At: value.Timestamp, Usage: &UsageReport{
				Provider: value.Provider, Model: value.Model,
				InputTokens: value.Usage.Input, OutputTokens: value.Usage.Output,
				CacheReadTokens: value.Usage.CacheRead, CacheWriteTokens: value.Usage.CacheWrite,
				CostUSD: value.Usage.Cost.Total,
			}})
		}
		return events
	case ai.ToolResultMessage:
		payload, err := json.Marshal(value.Content)
		if err != nil {
			payload = []byte("[]") // the call still needs its result recorded
		}
		return []WorkerEvent{{Type: eventToolResult, CallID: value.ToolCallID, Tool: value.ToolName, Output: string(payload), At: value.Timestamp}}
	default:
		return nil
	}
}

// userContentText is the text a user message carries, for the events file.
func userContentText(content ai.UserContent) string {
	switch value := content.(type) {
	case ai.UserText:
		return string(value)
	case ai.UserContentBlocks:
		var text strings.Builder
		for _, block := range value {
			if t, ok := block.(ai.TextContent); ok {
				text.WriteString(t.Text)
			}
		}
		return text.String()
	default:
		return ""
	}
}

func usageReportsFromState(state harness.UsageState) []UsageReport {
	reports := make([]UsageReport, 0, len(state.Models))
	for modelRef, usage := range state.Models {
		provider, model, _ := strings.Cut(modelRef, "/")
		reports = append(reports, UsageReport{
			Provider: provider, Model: model,
			InputTokens: usage.Input, OutputTokens: usage.Output,
			CacheReadTokens: usage.CacheRead, CacheWriteTokens: usage.CacheWrite,
			CostUSD: usage.Cost.Total,
		})
	}
	return reports
}

func receiptFromSummary(
	ctx context.Context,
	storage durable.Storage,
	summary submissionSummary,
	job assignment,
	eventsOffset int64,
) (Result, error) {
	result := Result{
		RequestID:    job.RequestID,
		Status:       "pending",
		Progress:     ProgressView{},
		Turn:         summary.turn,
		Waiting:      summary.waiting,
		Question:     "",
		LastSeq:      summary.lastSeq,
		EventsOffset: eventsOffset,
	}
	if summary.latest == nil {
		return result, nil
	}
	rec, err := receipt(ctx, storage, *summary.latest, job)
	if err != nil {
		return result, err
	}
	rec.Turn = summary.turn
	rec.Waiting = summary.waiting
	question, err := questionOf(ctx, storage, summary.latest.ConversationId, summary.lastInputEntry)
	if err != nil {
		return rec, err
	}
	rec.Question = question
	rec.LastSeq = summary.lastSeq
	rec.EventsOffset = eventsOffset
	endAsQuestion(&rec, job)
	return rec, nil
}

// endAsQuestion reports a non-resident receipt whose turn ended in a question
// as the terminal question status: asking the lead is the designed end of a
// batch run, not a failure. A resident worker keeps reporting done on a
// question turn because it stays alive for the answer.
func endAsQuestion(result *Result, job assignment) {
	if !job.Resident && result.Status == statusDone && result.Question != "" {
		result.Status = questionStatus
	}
}

// receipt derives output from the canonical submission and immutable answer.
func receipt(ctx context.Context, storage durable.Storage, record durable.SubmissionRecord, job assignment) (Result, error) {
	result := Result{RequestID: job.RequestID, Status: string(record.Status), Progress: ProgressView{}}
	var err error
	result.Progress, err = readProgress(ctx, storage, record.ConversationId, job.RequestID)
	if err != nil {
		return result, err
	}
	if record.Reason != nil {
		result.Reason = *record.Reason
	}
	if record.Answer == nil {
		return result, nil
	}
	entry, err := storage.Entry(ctx, *record.Answer)
	if err != nil || entry == nil {
		return result, err
	}
	for messageIndex, message := range entry.Entry.Model {
		for eventIndex, event := range workerEventsFromMessage(message) {
			event.ID = fmt.Sprintf("%d:%d:%d", entry.Entry.Id, messageIndex, eventIndex)
			result.Events = append(result.Events, event)
		}
		assistant, ok := message.(ai.AssistantMessage)
		if !ok {
			continue
		}
		for _, block := range assistant.Content {
			if value, ok := block.(ai.TextContent); ok {
				result.Answer += value.Text
			}
		}
		if assistant.Provider != "" || assistant.Model != "" || assistant.Usage.TotalTokens > 0 {
			result.Usage = append(result.Usage, UsageReport{
				Provider: assistant.Provider, Model: assistant.Model,
				InputTokens: assistant.Usage.Input, OutputTokens: assistant.Usage.Output,
				CacheReadTokens: assistant.Usage.CacheRead, CacheWriteTokens: assistant.Usage.CacheWrite,
				CostUSD: assistant.Usage.Cost.Total,
			})
		}
	}
	return result, nil
}
