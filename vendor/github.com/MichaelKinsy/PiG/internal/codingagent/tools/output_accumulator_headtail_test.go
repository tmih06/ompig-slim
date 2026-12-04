package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestOutputAccumulatorHeadTailByLines(t *testing.T) {
	acc := newOutputAccumulator(10, 64*1024, "test-headtail-lines")
	var full strings.Builder
	for i := 1; i <= 30; i++ {
		line := fmt.Sprintf("line-%02d: payload\n", i)
		full.WriteString(line)
		if err := acc.Append([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	acc.Finish()
	snap := acc.Snapshot(true)
	if err := acc.CloseTempFile(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if snap.FullOutputPath != "" {
			_ = os.Remove(snap.FullOutputPath)
		}
	})

	if !snap.Truncation.Truncated || snap.Truncation.TruncatedBy != "lines" {
		t.Fatalf("unexpected truncation metadata: %+v", snap.Truncation)
	}
	if snap.HeadLines != 5 || snap.TailLines != 5 || snap.Truncation.OutputLines != 10 || snap.Truncation.TotalLines != 30 {
		t.Fatalf("head=%d tail=%d out=%d total=%d", snap.HeadLines, snap.TailLines, snap.Truncation.OutputLines, snap.Truncation.TotalLines)
	}
	for _, want := range []string{"line-01: payload", "line-05: payload", "[... 20 lines omitted ...]", "line-26: payload", "line-30: payload"} {
		if !strings.Contains(snap.Content, want) {
			t.Fatalf("missing %q in snapshot:\n%s", want, snap.Content)
		}
	}
	for _, forbidden := range []string{"line-06: payload", "line-25: payload"} {
		if strings.Contains(snap.Content, forbidden) {
			t.Fatalf("unexpected middle line %q in snapshot:\n%s", forbidden, snap.Content)
		}
	}
	text, details := formatShellOutput(snap, acc.LastLineBytes(), "(no output)")
	if details == nil || details.FullOutputPath == "" {
		t.Fatalf("expected details with FullOutputPath, got %+v", details)
	}
	if !strings.Contains(text, "[Showing first 5 and last 5 of 30 lines. Full output: "+snap.FullOutputPath+"]") {
		t.Fatalf("unexpected notice in formatted output:\n%s", text)
	}
	raw, err := os.ReadFile(snap.FullOutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != full.String() {
		t.Fatalf("temp file length %d != full %d", len(raw), full.Len())
	}
}

func TestOutputAccumulatorHeadTailByBytesUTF8Safe(t *testing.T) {
	acc := newOutputAccumulator(1000, 300, "test-headtail-bytes")
	for i := 1; i <= 25; i++ {
		chunk := fmt.Sprintf("err-%02d: 界界界 %s\n", i, strings.Repeat("x", 24))
		// Feed in awkward small chunks to exercise streaming UTF-8 boundaries.
		for j := 0; j < len(chunk); j += 5 {
			end := min(j+5, len(chunk))
			if err := acc.Append([]byte(chunk[j:end])); err != nil {
				t.Fatal(err)
			}
		}
	}
	acc.Finish()
	snap := acc.Snapshot(true)
	if err := acc.CloseTempFile(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if snap.FullOutputPath != "" {
			_ = os.Remove(snap.FullOutputPath)
		}
	})

	if !snap.Truncation.Truncated || snap.Truncation.TruncatedBy != "bytes" {
		t.Fatalf("expected byte truncation, got %+v", snap.Truncation)
	}
	if snap.HeadLines == 0 || snap.TailLines == 0 {
		t.Fatalf("expected both head and tail lines, got head=%d tail=%d", snap.HeadLines, snap.TailLines)
	}
	if !utf8.ValidString(snap.Content) {
		t.Fatalf("truncated content is not valid UTF-8")
	}
	if !strings.Contains(snap.Content, "err-01:") || !strings.Contains(snap.Content, "err-25:") || !strings.Contains(snap.Content, "lines omitted") {
		t.Fatalf("missing head, tail, or omission marker:\n%s", snap.Content)
	}
	text, _ := formatShellOutput(snap, acc.LastLineBytes(), "(no output)")
	if !strings.Contains(text, "(300B limit)") {
		t.Fatalf("expected byte-limit notice, got:\n%s", text)
	}
}

func TestOutputAccumulatorSingleHugeLineFallsBackToTailPartial(t *testing.T) {
	acc := newOutputAccumulator(100, 128, "test-headtail-single-line")
	payload := strings.Repeat("a", 500) + "TAIL_END"
	if err := acc.Append([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	acc.Finish()
	snap := acc.Snapshot(true)
	if err := acc.CloseTempFile(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if snap.FullOutputPath != "" {
			_ = os.Remove(snap.FullOutputPath)
		}
	})

	if !snap.Truncation.Truncated || !snap.Truncation.LastLinePartial {
		t.Fatalf("expected LastLinePartial fallback, got %+v", snap.Truncation)
	}
	if snap.HeadLines != 0 || snap.TailLines != 0 {
		t.Fatalf("expected tail-only fallback without head/tail split, got head=%d tail=%d", snap.HeadLines, snap.TailLines)
	}
	if !strings.HasSuffix(snap.Content, "TAIL_END") {
		t.Fatalf("missing tail end in %q", snap.Content)
	}
}

type stubBashOps struct {
	lines int
}

func (s stubBashOps) Exec(_ context.Context, _, _ string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	for i := 1; i <= s.lines; i++ {
		opts.OnData([]byte(fmt.Sprintf("out-%04d\n", i)))
	}
	code := 0
	return BashOperationsResult{ExitCode: &code}, nil
}

func TestBashToolExecuteTruncatesHeadAndTail(t *testing.T) {
	dir := t.TempDir()
	tool := &BashTool{CWD: dir, Operations: stubBashOps{lines: DefaultMaxLinesUpstream + 200}}
	rawParams, err := json.Marshal(map[string]any{"command": "stub"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), "tc_1", rawParams, nil)
	if err != nil || res.IsError {
		t.Fatalf("unexpected error: err=%v res=%+v", err, res)
	}
	details, ok := res.Details.(*BashDetails)
	if !ok || details == nil || details.FullOutputPath == "" {
		t.Fatalf("expected BashDetails with FullOutputPath, got %#v", res.Details)
	}
	t.Cleanup(func() { _ = os.Remove(details.FullOutputPath) })

	text := res.Content[0].(ai.TextContent).Text
	for _, want := range []string{"out-0001", "[... 200 lines omitted ...]", fmt.Sprintf("out-%04d", DefaultMaxLinesUpstream+200), "Showing first 1000 and last 1000"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in bash output (len=%d)", want, len(text))
		}
	}
}
