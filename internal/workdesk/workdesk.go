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
	cmdRun    = "run"
	cmdResume = "resume"
	cmdStatus = "status"

	cmdEnable  = "enable"
	statusDone = "done"

	eventInput      = "input"
	eventToolCall   = "tool_call"
	eventToolResult = "tool_result"
	InputEntryKind  = "ompig.input"
	// State filenames are the on-disk contract shared by the workdesk host,
	// the link, and inspection: renaming one is a protocol change, so every
	// reader goes through these names.
	JobFile             = "job.json"
	SessionFile         = "session.sqlite"
	OwnerLockFile       = "owner.lock"
	DefaultEventsFile   = "events.jsonl"
	DefaultControlFile  = "control.jsonl"
	eventScanPageSize   = 256
	modelRefreshTimeout = 15 * time.Second
)

// assignment is the fsynced admission intent. Replaying its request ID bridges a
// crash between writing this file and admitting the input to the task journal.
// Version gates host policy changes independently of PiG's storage migrations.
// Version 1 never selects an extension; version 2 pins one by ID. Any other
// combination is an invalid assignment the host refuses rather than guessing.
type assignment struct {
	Version    int    `json:"version"`
	RequestID  string `json:"request_id"`
	Prompt     string `json:"prompt"`
	CWD        string `json:"cwd"`
	Model      string `json:"model"`
	MaxTurns   int    `json:"max_turns"`
	Resident   bool   `json:"resident,omitempty"`
	EventsFile string `json:"events_file,omitempty"`
	Extension  string `json:"extension,omitempty"`
}

func (a assignment) sameAssignment(other assignment) bool {
	return a.Version == other.Version &&
		a.RequestID == other.RequestID &&
		a.Prompt == other.Prompt &&
		a.CWD == other.CWD &&
		a.Model == other.Model &&
		a.MaxTurns == other.MaxTurns &&
		a.Resident == other.Resident &&
		a.EventsFile == other.EventsFile &&
		a.Extension == other.Extension
}

// Result is a committed submission receipt, not a claim that a PR is approved.
// Unanswered includes retry/turn-limit failures; pending needs a running host.
// Question is generic: the plain host never fills it, a selected extension
// projects it from committed state. fields carries the projection's flattened
// extras, which never override a canonical field.
type Result struct {
	RequestID    string        `json:"request_id"`
	Status       string        `json:"status"`
	Answer       string        `json:"answer,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	Usage        []UsageReport `json:"usage,omitempty"`
	Events       []WorkerEvent `json:"events,omitempty"`
	Turn         int           `json:"turn"`
	Waiting      bool          `json:"waiting"`
	Question     string        `json:"question"`
	LastSeq      int64         `json:"last_seq"`
	EventsOffset int64         `json:"events_offset"`
	fields       map[string]json.RawMessage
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

	extensionID string
	job         assignment
}

func parseRunOptions(args []string) (runOptions, error) {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return runOptions{help: true}, nil
		}
	}
	if len(args) == 0 {
		return runOptions{}, errors.New("usage: durable run|resume|status|enable --state DIR [options]")
	}
	opts := runOptions{command: args[0]}
	if opts.command != cmdRun && opts.command != cmdResume && opts.command != cmdStatus && opts.command != cmdEnable {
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
	if opts.command == cmdRun || opts.command == cmdStatus || opts.command == cmdEnable {
		flags.StringVar(&opts.extensionID, "extension", "", "durable extension ID to select or inspect with")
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
		if err := opts.finishRun(flags.Args()); err != nil {
			return runOptions{}, err
		}
		return opts, nil
	}
	if flags.NArg() != 0 {
		return runOptions{}, errors.New("resume/status/enable accept no prompt")
	}
	if opts.command == cmdEnable && opts.extensionID == "" {
		return runOptions{}, errors.New("enable requires --extension ID")
	}
	return opts, nil
}

func (opts *runOptions) finishRun(prompt []string) error {
	opts.job.Resident = opts.resident
	opts.job.EventsFile = opts.eventsPath
	opts.job.Prompt = strings.Join(prompt, " ")
	opts.job.Extension = opts.extensionID
	opts.job.Version = 1
	if opts.extensionID != "" {
		opts.job.Version = 2
	}
	if opts.job.CWD == "" || opts.job.Model == "" || strings.TrimSpace(opts.job.RequestID) == "" || strings.TrimSpace(opts.job.Prompt) == "" || opts.job.MaxTurns < 1 {
		return errors.New("run requires --cwd, --model, --request-id, a prompt, and --max-turns >= 1")
	}
	if _, _, ok := strings.Cut(opts.job.Model, "/"); !ok {
		return errors.New("--model must be provider/model")
	}
	cwd, err := filepath.Abs(opts.job.CWD)
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	opts.job.CWD = cwd
	return nil
}

// Run executes run/resume/status/enable with no extension: the plain host.
// It writes one JSON receipt per turn. Callers provide cancellation and handle
// errors; cancellation stops this host, not its durable assignment. Concurrent
// writers fail immediately; status never starts tasks.
func Run(ctx context.Context, args []string, out io.Writer) error {
	return RunWithExtension(ctx, args, out, Extension{})
}

// RunWithExtension is Run with one durable extension registered in the
// process. Selection is still explicit: only an assignment pinned to its ID
// (run --extension, or an enable migration) executes or projects through it.
// A pin the binary does not carry fails before inference or storage starts.
func RunWithExtension(ctx context.Context, args []string, out io.Writer, ext Extension) (runErr error) {
	opts, err := parseRunOptions(args)
	if err != nil {
		return err
	}
	if opts.help {
		if _, err = fmt.Fprintln(out, "usage: ompig-slim durable run --state DIR --cwd REPO --model PROVIDER/MODEL --request-id ID [--extension ID] [--max-turns 100] [--resident] [--events-file FILE] [--control-file FILE] PROMPT\n       ompig-slim durable resume --state DIR [--resident] [--events-file FILE] [--control-file FILE]\n       ompig-slim durable status --state DIR [--extension ID] [--events-file FILE]\n       ompig-slim durable enable --state DIR --extension ID"); err != nil {
			return fmt.Errorf("write durable usage: %w", err)
		}
		return nil
	}
	if err = validateExtensionContract(ext); err != nil {
		return err
	}
	if opts.command == cmdEnable {
		return enableExtension(opts, ext)
	}
	if opts.command == cmdStatus {
		job, loadErr := loadAssignment(opts.statePath)
		if loadErr != nil {
			return loadErr
		}
		projection, selErr := selectedForInspection(job, ext, opts.extensionID)
		if selErr != nil {
			return selErr
		}
		result, statusErr := status(ctx, opts.statePath, opts.eventsPath, job, projection)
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
	lock := flock.New(filepath.Join(opts.statePath, OwnerLockFile))
	owned, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("workdesk already has an active owner")
	}
	defer func() { runErr = errors.Join(runErr, lock.Close()) }()

	job, err := loadOrSaveAssignment(opts, ext)
	if err != nil {
		return err
	}
	selected, err := selectedForExecution(job, ext)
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
	return executeWorkdesk(ctx, opts, job, selected, out)
}

// Inspection is the read-only host view a link ships to its controller: the
// receipt, the workspace, and the resolved events file the offsets count into.
type Inspection struct {
	Result     Result
	CWD        string
	EventsPath string
}

// Inspect reads committed state without opening a scheduler, writing the
// store, or resolving model credentials. The extension argument is the
// explicit projection selection: a pinned workdesk must match it, an unpinned
// one projects through it. A workdesk that does not exist reports absence
// through errors.Is(err, os.ErrNotExist).
func Inspect(ctx context.Context, statePath, eventsPath string, ext Extension) (Inspection, error) {
	job, err := loadAssignment(statePath)
	if err != nil {
		return Inspection{}, err
	}
	projection, err := selectedForInspection(job, ext, ext.ID)
	if err != nil {
		return Inspection{}, err
	}
	resolved := resolveEventsPath(statePath, eventsPath, job)
	result, err := status(ctx, statePath, eventsPath, job, projection)
	return Inspection{Result: result, CWD: job.CWD, EventsPath: resolved}, err
}

// enableExtension migrates a version 1 workdesk to a pinned version 2
// assignment under the owner lock. It is idempotent for the same pin and
// never switches or removes one: rollback is restoring the pre-upgrade
// snapshot, not editing the assignment. A stopped workdesk may hold unsettled
// submissions: the pin names the same tools and checkpoint storage they were
// admitted with, so a resume continues them under the extension.
func enableExtension(opts runOptions, ext Extension) (runErr error) {
	if _, err := requireRegistered(opts.extensionID, ext); err != nil {
		return err
	}
	if err := privatefs.EnsurePrivateDir(opts.statePath); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(opts.statePath, OwnerLockFile))
	owned, err := lock.TryLock()
	if err != nil {
		return fmt.Errorf("lock workdesk for enable: %w", err)
	}
	if !owned {
		return errors.New("workdesk already has an active owner")
	}
	defer func() { runErr = errors.Join(runErr, lock.Close()) }()

	job, err := loadAssignment(opts.statePath)
	if err != nil {
		return err
	}
	if job.Version == 2 {
		if job.Extension == opts.extensionID {
			return nil
		}
		return fmt.Errorf("workdesk is pinned to extension %q; enable never switches a selection", job.Extension)
	}
	job.Version = 2
	job.Extension = opts.extensionID
	// The receipt stays silent: the assignment carries the immutable prompt,
	// which is not the enable invoker's to read back.
	return saveAssignment(opts.statePath, job)
}

func loadOrSaveAssignment(opts runOptions, ext Extension) (assignment, error) {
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
		// A fresh pinned assignment is validated before the first write: a
		// binary that cannot supply the pin must not admit work without it.
		if opts.job.Version == 2 {
			if _, selErr := requireRegistered(opts.job.Extension, ext); selErr != nil {
				return assignment{}, selErr
			}
		}
		if saveErr := saveAssignment(opts.statePath, opts.job); saveErr != nil {
			return assignment{}, saveErr
		}
		return opts.job, nil
	}
	return assignment{}, err
}

func executeWorkdesk(ctx context.Context, opts runOptions, job assignment, ext Extension, out io.Writer) (runErr error) {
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
	if ext.Build != nil {
		if err = registry.Install(ext.Build(job.RequestID)); err != nil {
			return fmt.Errorf("install extension %q: %w", ext.ID, err)
		}
	}
	root, err := h.Root(ctx, &harness.RootOptions{Agent: &harness.AgentChange{
		Model: harness.SetTo(durable.ModelRef{Provider: provider, ModelId: id}), Cwd: harness.SetTo(job.CWD),
		MaxTurns:     harness.SetTo(float64(job.MaxTurns)),
		Instructions: harness.SetTo("Work autonomously on the assigned objective. Inspect the repository instructions, implement the change, run relevant checks, and inspect the diff. Do not ask for routine confirmations. Never claim checks passed unless run. If a tool was interrupted, inspect its effects before deciding whether to retry. Report blockers honestly. Ticket orchestration, push and PR policy belong to the caller."),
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
			controlPath = filepath.Join(opts.statePath, DefaultControlFile)
		}
		stopCtx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		stopper := &residentStopper{
			busy: eventWriter.toolRunning,
			stop: func() { stop(errStopRequested) },
		}
		return residentExit(stopCtx, runResident(stopCtx, h, root, storage, eventWriter, opts.statePath, eventsPath, controlPath, job, ext, out, stopper))
	}
	return runOneShot(ctx, h, root, storage, eventWriter, opts.statePath, eventsPath, opts.controlPath, job, ext, out)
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
	ext Extension,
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
	offset, offsetErr := eventsFileOffset(statePath, eventsPath, job)
	if offsetErr != nil {
		return offsetErr
	}
	// The projection sees the settled record of the turn this receipt reports,
	// never a global latest document: a receipt cannot carry a later turn's
	// question.
	result, err := receipt(ctx, storage, settled, job, ext)
	if err != nil {
		return err
	}
	result.Turn = summary.turn
	result.Waiting = summary.waiting
	result.LastSeq = summary.lastSeq
	result.EventsOffset = offset
	if usage, usageErr := h.Usage(ctx); usageErr == nil {
		result.Usage = usageReportsFromState(usage)
	}
	if err = json.NewEncoder(out).Encode(result); err != nil {
		return err
	}
	// The exit follows the underlying submission, not the projected status: a
	// projected question ends a batch run successfully because its submission
	// settled done.
	if settled.Status != durable.SubmissionDone {
		return fmt.Errorf("workdesk ended %s: %s", settled.Status, result.Reason)
	}
	return nil
}

type ControlMessage struct {
	Seq     int64  `json:"seq,omitempty"`
	Content string `json:"content"`
	Text    string `json:"text,omitempty"`
	Stop    bool   `json:"stop,omitempty"` // end a resident worker
	offset  int64  // byte position of the line in the control file
}

func (m ControlMessage) messageText() string {
	if strings.TrimSpace(m.Content) != "" {
		return m.Content
	}
	return m.Text
}

func decodeControlMessages(data []byte, base int64) ([]ControlMessage, int64, []string) {
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		return nil, 0, nil
	}
	consumed := int64(last + 1)
	var messages []ControlMessage
	var problems []string
	next := base
	for _, line := range strings.Split(string(data[:last]), "\n") {
		offset := next
		next += int64(len(line)) + 1
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var message ControlMessage
		if json.Unmarshal([]byte(line), &message) != nil {
			problems = append(problems, fmt.Sprintf("control line at byte %d is not valid JSON", offset))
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
	return messages, consumed, problems
}

// openStorage opens PiG's canonical SQLite journal with FULL synchronization.
// Power-loss guarantees still depend on the volume honoring SQLite's fsyncs.
func openStorage(state string) (*durablesqlite.SqliteStorage, error) {
	path := filepath.Join(state, SessionFile)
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
// the recovery policy of an existing journal. Version 1 carries no extension
// pin and version 2 requires one; anything else never ran a supported host.
func loadAssignment(state string) (assignment, error) {
	var job assignment
	raw, err := os.ReadFile(filepath.Join(state, JobFile))
	if err != nil {
		return job, err
	}
	if err = json.Unmarshal(raw, &job); err != nil {
		return job, err
	}
	switch {
	case job.Version == 1 && job.Extension == "":
	case job.Version == 2 && job.Extension != "":
	case job.Version == 1 || job.Version == 2:
		return job, fmt.Errorf("invalid workdesk version %d combination", job.Version)
	default:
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
	return privatefs.WriteFileAtomic(filepath.Join(state, JobFile), raw, 0o600, nil)
}

// status reads committed records without opening a scheduler or using
// model credentials. An admission intent without a database is still pending
// work. The store opens read-only, so inspection never writes the journal.
func status(ctx context.Context, state, eventsPath string, job assignment, ext Extension) (result Result, err error) {
	offset, offsetErr := eventsFileOffset(state, eventsPath, job)
	result = Result{RequestID: job.RequestID, Status: "pending", EventsOffset: offset}
	if offsetErr != nil {
		return result, offsetErr
	}
	if _, statErr := os.Stat(filepath.Join(state, SessionFile)); errors.Is(statErr, os.ErrNotExist) {
		return result, nil
	} else if statErr != nil {
		return result, statErr
	}
	storage, openErr := openInspectionStorage(state)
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
	return receiptFromSummary(ctx, storage, summary, job, ext, offset)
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
		Kind: InputEntryKind,
		Data: map[string]any{"request_id": requestID},
	}
}

func inputRequestID(entry durable.EntryRecord) string {
	if entry.Kind != InputEntryKind {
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
	isInput := entry.Kind == InputEntryKind || entry.Kind == durable.UserEntry.Kind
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
	ext Extension,
	eventsOffset int64,
) (Result, error) {
	result := Result{
		RequestID:    job.RequestID,
		Status:       "pending",
		Turn:         summary.turn,
		Waiting:      summary.waiting,
		LastSeq:      summary.lastSeq,
		EventsOffset: eventsOffset,
	}
	if summary.latest == nil {
		return result, nil
	}
	rec, err := receipt(ctx, storage, *summary.latest, job, ext)
	if err != nil {
		return result, err
	}
	rec.Turn = summary.turn
	rec.Waiting = summary.waiting
	rec.LastSeq = summary.lastSeq
	rec.EventsOffset = eventsOffset
	return rec, nil
}

// receipt derives output from the canonical submission and immutable answer,
// then lets the selected extension project its view of that same submission.
func receipt(ctx context.Context, storage durable.Storage, record durable.SubmissionRecord, job assignment, ext Extension) (Result, error) {
	result := Result{RequestID: job.RequestID, Status: string(record.Status)}
	if record.Reason != nil {
		result.Reason = *record.Reason
	}
	if record.Answer != nil {
		entry, err := storage.Entry(ctx, *record.Answer)
		if err != nil {
			return result, err
		}
		if entry != nil {
			appendAnswer(&result, entry.Entry)
		}
	}
	if err := projectTurn(ctx, storage, ext, record, job, &result); err != nil {
		return result, err
	}
	return result, nil
}

func appendAnswer(result *Result, entry durable.EntryRecord) {
	for messageIndex, message := range entry.Model {
		for eventIndex, event := range workerEventsFromMessage(message) {
			event.ID = fmt.Sprintf("%d:%d:%d", entry.Id, messageIndex, eventIndex)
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
}
