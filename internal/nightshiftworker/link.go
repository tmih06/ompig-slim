package nightshiftworker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"ompig-slim/internal/privatefs"
	"ompig-slim/internal/workdesk"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// The link joins a resident worker to its controller over one outbound HTTP
// long poll: inbox messages go to the control file, committed events and the
// durable status go up. It holds nothing of its own, so killing it at any point
// only makes it resend, and the receiver drops what it already has.
const (
	linkMaxEvents    = 256
	linkMaxBytes     = 768 << 10 // the controller takes 1 MiB per request
	linkMaxEvent     = 256 << 10
	linkMaxText      = 16 << 10
	linkMaxReply     = 4 << 20
	linkHTTPTimeout  = 40 * time.Second // above the controller's 25 s hold
	linkFlushTimeout = 3 * time.Second
	linkGitTimeout   = 5 * time.Second
	linkLookPeriod   = 500 * time.Millisecond
	linkBackoffMin   = time.Second
	linkBackoffMax   = 30 * time.Second
)

var errLinkRefused = errors.New("the controller refused the link token (401)")

type linkRequest struct {
	After int64 `json:"after"`
	// From is where the first of Events starts in the file, so the controller
	// can tell a batch that follows what it holds from one that skips ahead.
	From   int64             `json:"from"`
	Events []json.RawMessage `json:"events"`
	Status map[string]any    `json:"status"`
}

type linkResponse struct {
	AckedOffset int64 `json:"ackedOffset"`
	Messages    []struct {
		Seq  int64  `json:"seq"`
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"messages"`
	Stop bool `json:"stop"`
}

type linker struct {
	statePath, eventsFlag, eventsPath, controlPath string
	url, tokenPath                                 string

	client                 *http.Client
	diagnostics            io.Writer
	look                   time.Duration
	backoffMin, backoffMax time.Duration

	after       int64  // highest inbox seq in the control file
	acked       int64  // highest event offset the controller holds
	sent        []byte // the status it last acknowledged
	status      map[string]any
	seen        string // the state files when status was read
	lastFailure string
}

type linkOptions struct {
	statePath   string
	eventsPath  string
	controlPath string
	url         string
	tokenPath   string
}

func newLinker(opts linkOptions, diagnostics io.Writer) *linker {
	control := opts.controlPath
	if control == "" {
		control = filepath.Join(opts.statePath, workdesk.DefaultControlFile)
	}
	// Construction has no established reader yet, so a missing admission uses the
	// default. An invalid admission is reported by refresh, which never replaces
	// an established path after that resolution fails.
	eventsPath, err := workdesk.ResolveEventsPath(opts.statePath, opts.eventsPath)
	if err != nil {
		eventsPath = filepath.Join(opts.statePath, workdesk.DefaultEventsFile)
	}
	return &linker{
		statePath: opts.statePath, controlPath: control,
		eventsFlag: opts.eventsPath, eventsPath: eventsPath,
		url: opts.url, tokenPath: opts.tokenPath,
		// The URL is the link's only peer, so a redirect is not followed.
		client: &http.Client{
			Timeout:       linkHTTPTimeout,
			Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		diagnostics: diagnostics,
		look:        linkLookPeriod,
		backoffMin:  linkBackoffMin,
		backoffMax:  linkBackoffMax,
	}
}

// run links until ctx ends, the controller says stop, or it refuses the token.
// When ctx ends, what the worker committed is uploaded before returning.
func (l *linker) run(ctx context.Context) error {
	after, err := workdesk.HighestControlSeq(l.controlPath)
	if err != nil {
		return err
	}
	l.after = after
	backoff := l.backoffMin
	for ctx.Err() == nil {
		stop, err := l.exchange(ctx)
		switch {
		case errors.Is(err, errLinkRefused):
			return err
		case err != nil && ctx.Err() == nil:
			l.report(err)
			if !sleep(ctx, backoff) {
				break
			}
			backoff = min(2*backoff, l.backoffMax)
		case stop:
			return l.stopWorker(ctx)
		default:
			backoff, l.lastFailure = l.backoffMin, ""
		}
	}
	l.flush(context.WithoutCancel(ctx))
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// report writes one JSON diagnostic per distinct failure. The error text
// carries the endpoint and the failure, never the token.
func (l *linker) report(failure error) {
	if failure.Error() == l.lastFailure {
		return
	}
	l.lastFailure = failure.Error()
	// A diagnostic that cannot be written has nowhere else to go.
	_ = json.NewEncoder(l.diagnostics).Encode(struct {
		Level  string `json:"level"`
		Source string `json:"source"`
		Error  string `json:"error"`
	}{"error", "link", l.lastFailure})
}

// exchange sends one request and applies its answer. A request with no events
// is one the controller holds; a change in the worker abandons it so that the
// next one carries the news.
func (l *linker) exchange(ctx context.Context) (stop bool, err error) {
	// Each request rereads, so a change no file shows waits one hold at most.
	l.seen = ""
	if _, err := l.refresh(ctx); err != nil {
		return false, err
	}
	source := l.eventsPath
	events, err := l.readEvents()
	if err != nil {
		return false, err
	}
	status, err := json.Marshal(l.status)
	if err != nil {
		return false, fmt.Errorf("encode status: %w", err)
	}

	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		response linkResponse
		err      error
	}
	done := make(chan answer, 1)
	request := linkRequest{After: l.after, From: l.acked, Events: events, Status: l.status}
	go func() {
		response, err := l.post(requestCtx, request)
		done <- answer{response, err}
	}()

	ticker := time.NewTicker(l.look)
	defer ticker.Stop()
	for {
		select {
		case got := <-done:
			if got.err != nil {
				return false, got.err
			}
			l.sent = status
			// The offset counts bytes of the file this request read. A look
			// during the request may have switched to another.
			if l.eventsPath != source {
				got.response.AckedOffset = 0
			}
			return got.response.Stop, l.apply(got.response)
		case <-ticker.C:
			if len(events) == 0 && l.changed(ctx, status) {
				cancel()
				<-done
				return false, nil
			}
		}
	}
}

// changed is whether the worker has news since status was sent.
func (l *linker) changed(ctx context.Context, status []byte) bool {
	refreshed, err := l.refresh(ctx)
	if err != nil || !refreshed {
		return false
	}
	if events, err := l.readEvents(); err == nil && len(events) > 0 {
		return true
	}
	now, err := json.Marshal(l.status)
	return err == nil && !bytes.Equal(now, status)
}

// signature changes when the worker may have news. Reading the status opens the
// database, which touches the WAL, so the WAL counts by its size alone.
func (l *linker) signature() string {
	var signature strings.Builder
	for _, path := range []string{
		l.eventsPath,
		filepath.Join(l.statePath, workdesk.JobFile),
		filepath.Join(l.statePath, workdesk.SessionFile),
	} {
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(&signature, "%d %d;", info.Size(), info.ModTime().UnixNano())
		} else {
			signature.WriteString("-;")
		}
	}
	if info, err := os.Stat(filepath.Join(l.statePath, workdesk.SessionFile+"-wal")); err == nil {
		fmt.Fprintf(&signature, "%d", info.Size())
	}
	return signature.String()
}

// refresh rereads the status if the signature changed since the last read, so an
// idle link does nothing but stat.
func (l *linker) refresh(ctx context.Context) (bool, error) {
	// Re-resolve on every look: admission may have landed since the last one
	// naming a different events file, and job.json is in the signature below,
	// so a switch is caught here rather than as a side effect of a read that
	// may fail. The old file's acknowledged offset cannot apply to the new one.
	resolved, err := workdesk.ResolveEventsPath(l.statePath, l.eventsFlag)
	if err != nil {
		return false, fmt.Errorf("resolve events file: %w", err)
	}
	if resolved != l.eventsPath {
		l.eventsPath, l.acked = resolved, 0
	}
	signature := l.signature()
	if l.status != nil && signature == l.seen {
		return false, nil
	}
	status, err := l.readStatus(ctx)
	if err != nil {
		// The worker may be mid-write; the next look tries again.
		l.report(err)
		if l.status == nil {
			l.status = map[string]any{}
		}
		return false, nil
	}
	l.status, l.seen = status, signature
	return true, nil
}

// readStatus is the host's inspection plus the clone's branch and diff
// summary, bounded to what a controller keeps.
func (l *linker) readStatus(ctx context.Context) (map[string]any, error) {
	inspection, err := workdesk.Inspect(ctx, l.statePath, l.eventsFlag, Extension())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	// refresh resolved l.eventsPath before this read; Inspect resolves the
	// same way, so the two agree without a switch side effect here.
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(inspection.Result)
	if err != nil {
		return nil, fmt.Errorf("encode status: %w", err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode status: %w", err)
	}
	delete(out, "events")
	delete(out, "usage")
	if answer, ok := out["answer"].(string); ok {
		out["answer"] = truncateText(answer, linkMaxText)
	}
	addClone(ctx, inspection.CWD, out)
	return out, nil
}

// addClone adds the branch and diff summary of the clone in dir, which a
// controller otherwise has to exec for. A directory that is not one adds none.
func addClone(ctx context.Context, dir string, out map[string]any) {
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, linkGitTimeout)
	defer cancel()
	for key, command := range map[string]*exec.Cmd{
		"branch":   exec.CommandContext(ctx, "git", "--no-optional-locks", "rev-parse", "--abbrev-ref", "HEAD"),
		"diffStat": exec.CommandContext(ctx, "git", "--no-optional-locks", "diff", "--stat"),
	} {
		command.Dir = dir
		if raw, err := command.Output(); err == nil {
			out[key] = truncateText(strings.TrimSpace(string(raw)), linkMaxText)
		}
	}
}

func truncateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + " [truncated]"
}

// readEvents is the next batch of whole lines above acked. An event's offset is
// where its line ends in the file.
func (l *linker) readEvents() ([]json.RawMessage, error) {
	events := []json.RawMessage{}
	file, err := os.Open(l.eventsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return events, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open events: %w", err)
	}
	defer file.Close()
	if _, err := file.Seek(l.acked, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek events: %w", err)
	}
	reader := bufio.NewReader(file)
	offset, size := l.acked, 0
	for len(events) < linkMaxEvents {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return events, nil // a line still being written has no newline
		}
		if err != nil {
			return nil, fmt.Errorf("read events: %w", err)
		}
		offset += int64(len(line))
		event, ok := encodeLinkEvent(line, offset)
		if !ok {
			continue
		}
		if size += len(event); size > linkMaxBytes && len(events) > 0 {
			return events, nil
		}
		events = append(events, event)
	}
	return events, nil
}

func encodeLinkEvent(line []byte, offset int64) (json.RawMessage, bool) {
	var event map[string]any
	if json.Unmarshal(line, &event) != nil || event == nil {
		return nil, false
	}
	event["offset"] = offset
	if len(line) > linkMaxEvent {
		// The events file keeps the whole event; the receiver must know that
		// this copy does not.
		event["truncated"] = true
		delete(event, "input")
		for _, key := range []string{"content", "output"} {
			if text, ok := event[key].(string); ok {
				event[key] = truncateText(text, linkMaxText)
			}
		}
	}
	raw, err := json.Marshal(event)
	return raw, err == nil
}

// post sends one request. The token never enters an error or a diagnostic:
// it is read into the Authorization header and nothing else.
func (l *linker) post(ctx context.Context, body linkRequest) (linkResponse, error) {
	var response linkResponse
	token, err := os.ReadFile(l.tokenPath)
	if err != nil {
		return response, fmt.Errorf("read the link token: %w", err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return response, fmt.Errorf("encode the link request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, l.url, bytes.NewReader(raw))
	if err != nil {
		return response, fmt.Errorf("build the link request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	request.Header.Set("Content-Type", "application/json")
	reply, err := l.client.Do(request)
	if err != nil {
		return response, fmt.Errorf("link: %w", err)
	}
	defer reply.Body.Close()
	switch reply.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return response, errLinkRefused
	default:
		return response, fmt.Errorf("link: HTTP %d", reply.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(reply.Body, linkMaxReply)).Decode(&response); err != nil {
		return response, fmt.Errorf("decode the link response: %w", err)
	}
	return response, nil
}

// apply writes new messages to the control file before after moves past them,
// and a stop after them.
func (l *linker) apply(response linkResponse) error {
	l.acked = max(l.acked, response.AckedOffset)
	var lines bytes.Buffer
	encoder := json.NewEncoder(&lines)
	after := l.after
	for _, message := range response.Messages {
		if message.Seq <= after {
			continue
		}
		after = message.Seq
		if err := encoder.Encode(workdesk.ControlMessage{Seq: message.Seq, Content: message.Text}); err != nil {
			return fmt.Errorf("encode message %d: %w", message.Seq, err)
		}
	}
	if response.Stop {
		if err := encoder.Encode(workdesk.ControlMessage{Stop: true}); err != nil {
			return fmt.Errorf("encode stop: %w", err)
		}
	}
	if lines.Len() == 0 {
		return nil
	}
	if err := appendControl(l.controlPath, lines.Bytes()); err != nil {
		return err
	}
	l.after = after
	return nil
}

// appendControl appends whole lines, closing off any a crash left unfinished.
func appendControl(path string, lines []byte) (err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open the control file: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if err := privatefs.RestrictFile(file); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat the control file: %w", err)
	}
	if size := info.Size(); size > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, size-1); err != nil {
			return fmt.Errorf("read the control file: %w", err)
		}
		if last[0] != '\n' {
			lines = append([]byte{'\n'}, lines...)
		}
	}
	if _, err := file.Write(lines); err != nil {
		return fmt.Errorf("write the control file: %w", err)
	}
	return file.Sync()
}

// stopWorker waits for the worker to act on the stop line and let go of its
// workdesk, then uploads the rest.
func (l *linker) stopWorker(ctx context.Context) error {
	lock := flock.New(filepath.Join(l.statePath, workdesk.OwnerLockFile))
	for ctx.Err() == nil {
		free, err := lock.TryLock()
		if err != nil {
			return fmt.Errorf("watch the worker: %w", err)
		}
		if free {
			if err := lock.Unlock(); err != nil {
				return fmt.Errorf("release the workdesk: %w", err)
			}
			break
		}
		sleep(ctx, l.look)
	}
	l.flush(context.WithoutCancel(ctx))
	return nil
}

// flush uploads what is left, as far as the controller answers in time. It
// applies nothing: no worker is left to read a message.
func (l *linker) flush(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, linkFlushTimeout)
	defer cancel()
	for ctx.Err() == nil {
		l.seen = ""
		if _, err := l.refresh(ctx); err != nil {
			l.report(err)
			return
		}
		events, err := l.readEvents()
		if err != nil {
			l.report(err)
			return
		}
		status, err := json.Marshal(l.status)
		if err != nil || (len(events) == 0 && bytes.Equal(status, l.sent)) {
			return
		}
		response, err := l.post(ctx, linkRequest{After: l.after, From: l.acked, Events: events, Status: l.status})
		if err != nil {
			// A request with only a status is held; the controller has recorded
			// it before the deadline cuts it off.
			if len(events) > 0 {
				l.report(err)
			}
			return
		}
		l.acked, l.sent = max(l.acked, response.AckedOffset), status
		if len(events) == 0 {
			return
		}
	}
}
