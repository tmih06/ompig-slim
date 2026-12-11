package workdesk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

const (
	controlPollPeriod  = 250 * time.Millisecond
	submissionPageSize = 256
)

type residentPhase int

const (
	phaseStarting residentPhase = iota
	phaseRunning
	phaseWaiting
	phaseStopping
)

type submissionSummary struct {
	latest      *durable.SubmissionRecord
	unsettled   []durable.SubmissionRecord
	admittedSeq map[int64]struct{}
	hasInitial  bool
	turn        int
	lastSeq     int64
	waiting     bool
}

func controlRequestID(baseRequestID string, seq int64) string {
	return baseRequestID + "/" + strconv.FormatInt(seq, 10)
}

func parseControlSeq(baseRequestID string, requestID *string) (int64, bool) {
	if requestID == nil {
		return 0, false
	}
	suffix, ok := strings.CutPrefix(*requestID, baseRequestID+"/")
	if !ok || suffix == "" {
		return 0, false
	}
	seq, err := strconv.ParseInt(suffix, 10, 64)
	if err != nil || seq <= 0 {
		return 0, false
	}
	return seq, true
}

func scanAllSubmissions(ctx context.Context, storage durable.Storage) ([]durable.SubmissionRecord, error) {
	var all []durable.SubmissionRecord
	var cursor durable.Cursor
	for {
		page, err := storage.ScanSubmissions(ctx, durable.SubmissionQuery{}, submissionPageSize, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			return all, nil
		}
		cursor = *page.Next
	}
}

func summarizeSubmissions(records []durable.SubmissionRecord, job assignment) submissionSummary {
	summary := submissionSummary{
		admittedSeq: make(map[int64]struct{}),
	}
	hasDone := false
	for i := range records {
		rec := records[i]
		if rec.RequestId != nil && *rec.RequestId == job.RequestID {
			summary.hasInitial = true
		}
		if seq, ok := parseControlSeq(job.RequestID, rec.RequestId); ok {
			summary.admittedSeq[seq] = struct{}{}
			if seq > summary.lastSeq {
				summary.lastSeq = seq
			}
		}
		if rec.Type == durable.SubmissionTypeInput {
			summary.turn++
		}
		switch rec.Status {
		case durable.SubmissionQueued, durable.SubmissionPlaced:
			summary.unsettled = append(summary.unsettled, rec)
		case durable.SubmissionDone:
			hasDone = true
		case durable.SubmissionUnanswered:
		}
	}
	if len(records) > 0 {
		latest := records[len(records)-1]
		summary.latest = &latest
	}
	summary.waiting = job.Resident &&
		hasDone &&
		len(summary.unsettled) == 0 &&
		summary.latest != nil &&
		summary.latest.Status == durable.SubmissionDone
	return summary
}

func resolveEventsPath(statePath, flagPath string, job assignment) string {
	if flagPath != "" {
		return flagPath
	}
	if job.EventsFile != "" {
		return job.EventsFile
	}
	return filepath.Join(statePath, DefaultEventsFile)
}

// ResolveEventsPath resolves the events file for a state directory without a
// loaded assignment: the flag wins, then the job's recorded events file,
// then <state>/events.jsonl. A missing job falls back to the flag/default so
// callers can resolve before admission exists; an unreadable or invalid job is
// an error because guessing a default can switch an established reader to the
// wrong file.
func ResolveEventsPath(statePath, flagPath string) (string, error) {
	if flagPath != "" {
		return flagPath, nil
	}
	job, err := loadAssignment(statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Join(statePath, DefaultEventsFile), nil
		}
		return "", fmt.Errorf("load workdesk assignment: %w", err)
	}
	return resolveEventsPath(statePath, flagPath, job), nil
}

// eventsFileOffset reports the events file size, or 0 when it does not exist
// yet. A file that exists but cannot be stated is an error, never silently 0:
// a receipt reporting offset 0 for an unreadable file would restart a reader
// from byte zero without saying why.
func eventsFileOffset(statePath, flagPath string, job assignment) (int64, error) {
	path := resolveEventsPath(statePath, flagPath, job)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("stat events file %s: %w", path, err)
	}
	return info.Size(), nil
}

// seedSeenEvents reads the IDs on the events file's whole lines, and how many
// bytes those lines take. An unfinished last line counts for neither.
func seedSeenEvents(path string) (seen map[string]struct{}, whole int64, err error) {
	seen = make(map[string]struct{})
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return seen, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			return seen, whole, nil
		}
		if readErr != nil {
			return nil, 0, fmt.Errorf("read events file %s: %w", path, readErr)
		}
		whole += int64(len(line))
		var entry struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.ID != "" {
			seen[entry.ID] = struct{}{}
		}
	}
}

func readNewControlMessages(path string, offset int64) ([]ControlMessage, int64, []string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, offset, nil, nil
	}
	if err != nil {
		return nil, offset, nil, fmt.Errorf("stat control file: %w", err)
	}
	size := info.Size()
	if size < offset {
		offset = 0
	}
	if size <= offset {
		return nil, offset, nil, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, offset, nil, nil
	}
	if err != nil {
		return nil, offset, nil, fmt.Errorf("open control file: %w", err)
	}
	defer file.Close()
	if offset > 0 {
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return nil, offset, nil, fmt.Errorf("seek control file: %w", err)
		}
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, offset, nil, fmt.Errorf("read control file: %w", err)
	}
	messages, consumed, problems := decodeControlMessages(data, offset)
	return messages, offset + consumed, problems, nil
}

type controlWatcher struct {
	conversation     harness.Conversation
	path             string
	baseRequestID    string
	admittedSeqs     map[int64]struct{}
	notify           chan<- struct{}
	diagnostics      io.Writer
	lastFailure      string
	reportedProblems map[string]struct{}
	offset           int64
	stopper          *residentStopper // nil outside resident mode
	stopping         bool
}

var errStopRequested = errors.New("the controller asked the worker to stop")

// residentStopper ends a resident worker on a stop line in the control file.
// The tool call in progress finishes first, so it is not left half done.
type residentStopper struct {
	busy func() bool
	stop func()
}

// residentExit is what a resident run reports. The cancellation a stop line
// causes is success; any other failure is still a failure.
func residentExit(stopCtx context.Context, err error) error {
	cancelled := errors.Is(err, context.Canceled) || errors.Is(err, errStopRequested)
	if cancelled && errors.Is(context.Cause(stopCtx), errStopRequested) {
		return nil
	}
	return err
}

// finishStop stops once no tool is running. It reports whether a stop is
// pending, after which no more messages are admitted.
func (w *controlWatcher) finishStop() bool {
	if w.stopping && !w.stopper.busy() {
		w.stopper.stop()
	}
	return w.stopping
}

func startControlWatcher(
	ctx context.Context,
	wg *sync.WaitGroup,
	conversation harness.Conversation,
	path string,
	baseRequestID string,
	admittedSeqs map[int64]struct{},
	notify chan<- struct{},
	stopper *residentStopper,
) {
	seen := make(map[int64]struct{}, len(admittedSeqs))
	for seq := range admittedSeqs {
		seen[seq] = struct{}{}
	}
	watcher := &controlWatcher{
		conversation:  conversation,
		path:          path,
		baseRequestID: baseRequestID,
		admittedSeqs:  seen,
		notify:        notify,
		diagnostics:   os.Stderr,
		stopper:       stopper,
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		watcher.run(ctx)
	}()
}

func (w *controlWatcher) run(ctx context.Context) {
	w.poll(ctx)
	ticker := time.NewTicker(controlPollPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.poll(ctx)
		}
	}
}

// poll admits new control lines. A failure leaves the offset in place so the
// next tick retries; stable request IDs make the replayed lines idempotent.
func (w *controlWatcher) poll(ctx context.Context) {
	if w.finishStop() {
		return
	}
	messages, nextOffset, problems, err := readNewControlMessages(w.path, w.offset)
	if err != nil {
		w.report(ctx, err)
		return
	}
	for _, problem := range problems {
		w.reportProblem(ctx, problem)
	}
	admittedAny := false
	for _, msg := range messages {
		if ctx.Err() != nil {
			return
		}
		if msg.Stop {
			if w.stopper == nil {
				continue
			}
			w.stopping = true
			break
		}
		var admitted bool
		if admitted, err = w.admit(ctx, msg); err != nil {
			break
		}
		admittedAny = admittedAny || admitted
	}
	if err != nil {
		w.report(ctx, err)
	} else {
		w.offset = nextOffset
		w.lastFailure = ""
		clear(w.reportedProblems)
	}
	if admittedAny && w.notify != nil {
		select {
		case w.notify <- struct{}{}:
		default:
		}
	}
	w.finishStop()
}

// report writes one JSON diagnostic per distinct failure, not one per tick.
func (w *controlWatcher) report(ctx context.Context, failure error) {
	if ctx.Err() != nil || failure.Error() == w.lastFailure {
		return
	}
	w.lastFailure = failure.Error()
	w.encodeDiagnostic(w.lastFailure)
}

// reportProblem reports each decode problem in the unconsumed control range
// once. When admission fails before the offset advances, the same lines are
// decoded again on the retry and must not produce another diagnostic every tick.
func (w *controlWatcher) reportProblem(ctx context.Context, problem string) {
	if ctx.Err() != nil {
		return
	}
	if w.reportedProblems == nil {
		w.reportedProblems = map[string]struct{}{}
	}
	if _, reported := w.reportedProblems[problem]; reported {
		return
	}
	w.reportedProblems[problem] = struct{}{}
	w.encodeDiagnostic(problem)
}

func (w *controlWatcher) encodeDiagnostic(errorText string) {
	// A diagnostic that cannot be written has nowhere else to go; polling continues.
	_ = json.NewEncoder(w.diagnostics).Encode(struct {
		Level       string `json:"level"`
		Source      string `json:"source"`
		ControlFile string `json:"control_file"`
		Error       string `json:"error"`
	}{"error", "control", w.path, errorText})
}

func (w *controlWatcher) admit(ctx context.Context, msg ControlMessage) (bool, error) {
	var requestID string
	if msg.Seq > 0 {
		if _, exists := w.admittedSeqs[msg.Seq]; exists {
			return false, nil
		}
		requestID = controlRequestID(w.baseRequestID, msg.Seq)
	} else {
		requestID = w.baseRequestID + "/offset-" + strconv.FormatInt(msg.offset, 10)
	}
	draft := durable.SubmissionDraft{
		Type:       durable.SubmissionTypeInput,
		Content:    ai.UserText(msg.Content),
		RequestId:  &requestID,
		WhenBusy:   durable.WhenBusySteer,
		InputEntry: inputEntry(requestID),
	}
	if _, err := w.conversation.Submit(ctx, draft); err != nil {
		return false, fmt.Errorf("submit control message %s: %w", requestID, err)
	}
	if msg.Seq > 0 {
		w.admittedSeqs[msg.Seq] = struct{}{}
	}
	return true, nil
}

func waitForUnsettled(ctx context.Context, h harness.Harness, root harness.Conversation, unsettled []durable.SubmissionRecord) error {
	for _, rec := range unsettled {
		sub, err := h.Submission(ctx, rec.Id)
		if err != nil {
			return err
		}
		if sub == nil {
			continue
		}
		if _, err := sub.Wait(ctx); err != nil {
			return err
		}
	}
	return root.WaitForIdle(ctx)
}

func buildTurnResult(
	ctx context.Context,
	h harness.Harness,
	storage durable.Storage,
	eventWriter *workerEventWriter,
	summary submissionSummary,
	statePath string,
	eventsPath string,
	job assignment,
	ext Extension,
) (Result, error) {
	// The receipt's events_offset covers the turn it reports, so a turn the
	// file does not hold yet gets no receipt; a resume writes it and reports it.
	if err := eventWriter.sync(ctx); err != nil {
		return Result{}, err
	}
	offset, err := eventsFileOffset(statePath, eventsPath, job)
	if err != nil {
		return Result{}, err
	}
	result, err := receiptFromSummary(ctx, storage, summary, job, ext, offset)
	if err != nil {
		return result, err
	}
	if usage, usageErr := h.Usage(ctx); usageErr == nil {
		result.Usage = usageReportsFromState(usage)
	}
	return result, nil
}

type residentRunner struct {
	h           harness.Harness
	root        harness.Conversation
	storage     durable.Storage
	eventWriter *workerEventWriter
	statePath   string
	eventsPath  string
	controlPath string
	job         assignment
	ext         Extension
	out         io.Writer
	stopper     *residentStopper
}

func runResident(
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
	stopper *residentStopper,
) error {
	loopCtx, cancelLoop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancelLoop()
		wg.Wait()
	}()

	runner := residentRunner{
		h:           h,
		root:        root,
		storage:     storage,
		eventWriter: eventWriter,
		statePath:   statePath,
		eventsPath:  eventsPath,
		controlPath: controlPath,
		job:         job,
		ext:         ext,
		out:         out,
		stopper:     stopper,
	}

	notify := make(chan struct{}, 1)
	phase := phaseStarting
	var lastEmittedID durable.SubmissionId

	for {
		switch phase {
		case phaseStarting:
			nextPhase, emittedID, err := runner.start(ctx, loopCtx, &wg, notify)
			if err != nil {
				return err
			}
			lastEmittedID = emittedID
			phase = nextPhase

		case phaseRunning:
			nextPhase, emittedID, err := runner.runTurn(ctx, lastEmittedID)
			if err != nil {
				return err
			}
			lastEmittedID = emittedID
			phase = nextPhase

		case phaseWaiting:
			select {
			case <-ctx.Done():
				phase = phaseStopping
			case <-notify:
				phase = phaseRunning
			}

		case phaseStopping:
			return nil
		}
	}
}

func (r residentRunner) start(
	ctx context.Context,
	loopCtx context.Context,
	wg *sync.WaitGroup,
	notify chan<- struct{},
) (residentPhase, durable.SubmissionId, error) {
	records, err := scanAllSubmissions(ctx, r.storage)
	if err != nil {
		return phaseStopping, 0, err
	}
	summary := summarizeSubmissions(records, r.job)
	needsRun := false
	if !summary.hasInitial {
		reqID := r.job.RequestID
		if _, err := r.root.Submit(ctx, durable.SubmissionDraft{
			Type:       durable.SubmissionTypeInput,
			Content:    ai.UserText(r.job.Prompt),
			RequestId:  &reqID,
			InputEntry: inputEntry(reqID),
		}); err != nil {
			return phaseStopping, 0, err
		}
		needsRun = true
	} else if len(summary.unsettled) > 0 {
		r.h.Resume()
		needsRun = true
	}

	if needsRun {
		if r.controlPath != "" {
			startControlWatcher(loopCtx, wg, r.root, r.controlPath, r.job.RequestID, summary.admittedSeq, notify, r.stopper)
		}
		return phaseRunning, 0, nil
	}
	var emittedID durable.SubmissionId
	if summary.latest != nil {
		result, err := buildTurnResult(ctx, r.h, r.storage, r.eventWriter, summary, r.statePath, r.eventsPath, r.job, r.ext)
		if err != nil {
			return phaseStopping, 0, err
		}
		if err := json.NewEncoder(r.out).Encode(result); err != nil {
			return phaseStopping, 0, err
		}
		if result.Status != statusDone {
			return phaseStopping, summary.latest.Id, fmt.Errorf("workdesk ended %s: %s", result.Status, result.Reason)
		}
		emittedID = summary.latest.Id
	}
	if r.controlPath != "" {
		startControlWatcher(loopCtx, wg, r.root, r.controlPath, r.job.RequestID, summary.admittedSeq, notify, r.stopper)
	}
	return phaseWaiting, emittedID, nil
}

func (r residentRunner) runTurn(ctx context.Context, lastEmittedID durable.SubmissionId) (residentPhase, durable.SubmissionId, error) {
	for {
		records, err := scanAllSubmissions(ctx, r.storage)
		if err != nil {
			return phaseStopping, lastEmittedID, err
		}
		summary := summarizeSubmissions(records, r.job)
		if len(summary.unsettled) > 0 {
			if err := waitForUnsettled(ctx, r.h, r.root, summary.unsettled); err != nil {
				return phaseStopping, lastEmittedID, err
			}
			continue
		}
		if err := r.root.WaitForIdle(ctx); err != nil {
			return phaseStopping, lastEmittedID, err
		}
		records, err = scanAllSubmissions(ctx, r.storage)
		if err != nil {
			return phaseStopping, lastEmittedID, err
		}
		summary = summarizeSubmissions(records, r.job)
		if len(summary.unsettled) > 0 {
			continue
		}
		if summary.latest == nil || summary.latest.Id == lastEmittedID {
			return phaseWaiting, lastEmittedID, nil
		}
		result, err := buildTurnResult(ctx, r.h, r.storage, r.eventWriter, summary, r.statePath, r.eventsPath, r.job, r.ext)
		if err != nil {
			return phaseStopping, lastEmittedID, err
		}
		if err := json.NewEncoder(r.out).Encode(result); err != nil {
			return phaseStopping, lastEmittedID, err
		}
		if result.Status != statusDone {
			return phaseStopping, summary.latest.Id, fmt.Errorf("workdesk ended %s: %s", result.Status, result.Reason)
		}
		return phaseWaiting, summary.latest.Id, nil
	}
}
