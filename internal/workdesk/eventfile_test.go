package workdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

var errDisk = errors.New("no space left on device")

// failingFile fails its next writes halfway through the line, and its next
// syncs, as a full disk does.
type failingFile struct {
	eventFile

	writes, syncs int
}

func (f *failingFile) Write(p []byte) (int, error) {
	if f.writes == 0 {
		return f.eventFile.Write(p)
	}
	f.writes--
	n, err := f.eventFile.Write(p[:len(p)/2])
	return n, errors.Join(err, errDisk)
}

func (f *failingFile) Sync() error {
	if f.syncs == 0 {
		return f.eventFile.Sync()
	}
	f.syncs--
	return errDisk
}

// oneEntry is a store holding one assistant reply, or one that cannot be read.
type oneEntry struct {
	durable.Storage

	err error
}

func (s oneEntry) ScanEntries(
	_ context.Context,
	query durable.EntryQuery,
	_ int,
	_ durable.Cursor,
) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	var page durable.Page[durable.EntryRecord, durable.Cursor]
	if query.MinEntryId != nil && *query.MinEntryId > 1 {
		return page, s.err
	}
	page.Items = []durable.EntryRecord{{Id: 1, Model: []ai.Message{
		ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: "the reply"}}},
	}}}
	return page, s.err
}

func testEventWriter(t *testing.T, storage durable.Storage) (*workerEventWriter, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	writer, err := newWorkerEventWriter(path, storage, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writer.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	return writer, path
}

func TestAFailedWriteLeavesNoTornEvent(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{})
	writer.file = &failingFile{eventFile: writer.file, writes: 1}

	if err := writer.sync(t.Context()); !errors.Is(err, errDisk) {
		t.Fatalf("sync = %v, want the write's failure", err)
	}
	if err := writer.sync(t.Context()); err != nil {
		t.Fatalf("retried sync: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event WorkerEvent
	if lines := strings.Count(string(raw), "\n"); lines != 1 {
		t.Fatalf("file has %d lines, want 1: %q", lines, raw)
	}
	if err := json.Unmarshal(raw, &event); err != nil || event.Content != "the reply" {
		t.Errorf("event = %q (%v)", raw, err)
	}
}

func TestAFailedFlushIsRetried(t *testing.T) {
	writer, _ := testEventWriter(t, oneEntry{})
	file := &failingFile{eventFile: writer.file, syncs: 2}
	writer.file = file

	for range 2 {
		if err := writer.sync(t.Context()); !errors.Is(err, errDisk) {
			t.Fatalf("sync = %v, want the flush's failure", err)
		}
	}
	if err := writer.sync(t.Context()); err != nil || file.syncs != 0 || writer.unsynced {
		t.Errorf("retried sync = %v, unsynced %v", err, writer.unsynced)
	}
}

func TestASyncResumesAfterTheLastEntryWritten(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{})
	if err := writer.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Without the ids it has seen, only where it resumes keeps the entry from
	// being written again.
	clear(writer.seenEvents)
	if err := writer.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(raw), "\n"); lines != 1 {
		t.Errorf("file has %d lines, want 1: %q", lines, raw)
	}
}

// A failure a later sync made good leaves the file whole, so the host's exit
// does not report it.
func TestCloseReportsOnlyWhatStillFails(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{})
	writer.file = &failingFile{eventFile: writer.file, writes: 1}
	writer.Advance(t.Context(), durable.WatchCall[harness.ConversationView]{Kind: durable.WatchCallValue})

	if err := writer.Close(t.Context()); err != nil {
		t.Errorf("Close = %v after its sync wrote everything", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(raw), "\n"); lines != 1 {
		t.Errorf("file has %d lines, want 1: %q", lines, raw)
	}
}

func TestAnUnremovablePartialEventStopsTheWriter(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{})
	writer.file = &failingFile{eventFile: writer.file, writes: 1}
	writer.path = filepath.Join(t.TempDir(), "gone")

	if err := writer.sync(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync = %v, want the failed cut", err)
	}
	torn, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.sync(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("next sync = %v, want the writer stopped", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, torn) {
		t.Errorf("appended after a partial event: %q", after)
	}
}

func TestNoReceiptUntilTheEventsFileHoldsTheTurn(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{err: errDisk})
	result, err := buildTurnResult(t.Context(), nil, nil, writer, submissionSummary{}, filepath.Dir(path), path, assignment{}, Extension{})
	if !errors.Is(err, errDisk) {
		t.Errorf("receipt = %+v, error %v; want the sync's failure", result, err)
	}
}
