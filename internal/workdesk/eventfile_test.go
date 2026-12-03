package workdesk

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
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

func (s oneEntry) ScanEntries(context.Context, durable.EntryQuery, int, durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	var page durable.Page[durable.EntryRecord, durable.Cursor]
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
		if err := writer.file.Close(); err != nil {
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

func TestNoReceiptUntilTheEventsFileHoldsTheTurn(t *testing.T) {
	writer, path := testEventWriter(t, oneEntry{err: errDisk})
	result, err := buildTurnResult(t.Context(), nil, nil, writer, submissionSummary{}, filepath.Dir(path), path, assignment{})
	if !errors.Is(err, errDisk) {
		t.Errorf("receipt = %+v, error %v; want the sync's failure", result, err)
	}
}
