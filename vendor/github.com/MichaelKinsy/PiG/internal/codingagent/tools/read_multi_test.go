package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestReadSchemaAcceptsSingleAndMultiplePaths(t *testing.T) {
	schema, err := json.Marshal((&ReadTool{}).Schema().Parameters)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args string
		want string
	}{
		{args: `{"path":"one.txt"}`, want: `{"path":"one.txt"}`},
		{args: `{"path":["one.txt","two.txt"]}`, want: `{"path":["one.txt","two.txt"]}`},
	} {
		validated, err := ai.ValidateToolArgumentsJSON("read", schema, json.RawMessage(test.args))
		if err != nil {
			t.Errorf("ValidateToolArgumentsJSON(%s) = %v", test.args, err)
			continue
		}
		if string(validated) != test.want {
			t.Errorf("ValidateToolArgumentsJSON(%s) = %s, want %s", test.args, validated, test.want)
		}
	}
	// pi-schema's existing coercion turns scalar values into strings and array
	// elements into strings before Execute; the array contract only needs to
	// reject a shape no coercion can satisfy.
	for _, args := range []string{
		`{"path":[]}`,
	} {
		if _, err := ai.ValidateToolArgumentsJSON("read", schema, json.RawMessage(args)); err == nil {
			t.Errorf("ValidateToolArgumentsJSON(%s) succeeded, want an error", args)
		}
	}
}

func TestReadMultiplePathsJoinsResultsInInputOrder(t *testing.T) {
	cwd := t.TempDir()
	parityWrite(t, cwd, "one.txt", []byte("one"))
	parityWrite(t, cwd, "two.txt", []byte("two"))

	result := parityExecute(t, &ReadTool{CWD: cwd}, map[string]any{"path": []string{"one.txt", "missing.txt", "two.txt"}})
	if !result.IsError {
		t.Fatalf("multi-read with one missing path IsError = false, result = %#v", result)
	}
	text := result.Text()
	one := strings.Index(text, "--- one.txt ---\none\n\n--- missing.txt")
	missing := strings.Index(text, "--- missing.txt (error) ---\n")
	two := strings.Index(text, "\n\n--- two.txt ---\ntwo")
	if one < 0 || missing < 0 || two < 0 || !(one < missing && missing < two) {
		t.Fatalf("multi-read text = %q, want input-order sections separated by blank lines", text)
	}
	if len(result.Content) != 1 {
		t.Fatalf("text-only multi-read content blocks = %d, want one joined text block", len(result.Content))
	}

	var entries []struct {
		Path   string          `json:"path"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(result.StructuredContent, &entries); err != nil {
		t.Fatalf("structured content = %s: %v", result.StructuredContent, err)
	}
	if len(entries) != 3 || entries[0].Path != "one.txt" || entries[1].Path != "missing.txt" || entries[2].Path != "two.txt" {
		t.Fatalf("structured entries = %#v", entries)
	}
	if string(entries[0].Result) != `"one"` || string(entries[2].Result) != `"two"` {
		t.Fatalf("structured results = %s and %s", entries[0].Result, entries[2].Result)
	}
	if entries[0].Error != "" || entries[1].Error == "" || entries[2].Error != "" {
		t.Fatalf("structured errors = %#v", entries)
	}
}

func TestReadMultiplePathsRunsReadsConcurrently(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})
	ops := &ReadOperations{
		Access: func(string) error { return nil },
		ReadFile: func(path string) ([]byte, error) {
			name := filepath.Base(path)
			entered <- name
			<-release
			return []byte("content-" + name), nil
		},
	}
	tool := &ReadTool{CWD: t.TempDir(), Operations: ops}
	type execution struct {
		result agent.AgentToolResult
		err    error
	}
	done := make(chan execution, 1)
	go func() {
		result, err := tool.Execute(context.Background(), "test", json.RawMessage(`{"path":["one.txt","two.txt"]}`), nil)
		done <- execution{result: result, err: err}
	}()

	started := make(map[string]bool, 2)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for len(started) < 2 {
		select {
		case name := <-entered:
			started[name] = true
		case <-timer.C:
			close(release)
			outcome := <-done
			t.Fatalf("reads did not overlap; started = %#v, outcome = %#v, err = %v", started, outcome.result, outcome.err)
		}
	}
	close(release)
	outcome := <-done
	if outcome.err != nil || outcome.result.IsError {
		t.Fatalf("parallel multi-read result = %#v, err = %v", outcome.result, outcome.err)
	}
	if !strings.Contains(outcome.result.Text(), "content-one.txt") || !strings.Contains(outcome.result.Text(), "content-two.txt") {
		t.Fatalf("parallel multi-read text = %q", outcome.result.Text())
	}
}

func TestReadMultiplePathsPreservesImageContentAndStructuredOutput(t *testing.T) {
	pixel, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	ops := &ReadOperations{
		Access: func(string) error { return nil },
		ReadFile: func(path string) ([]byte, error) {
			if strings.HasSuffix(path, "pixel.png") {
				return pixel, nil
			}
			return []byte("note"), nil
		},
		DetectImageMimeType: func(path string) (string, error) {
			if strings.HasSuffix(path, "pixel.png") {
				return "image/png", nil
			}
			return "", nil
		},
	}
	result := parityExecute(t, &ReadTool{CWD: t.TempDir(), Operations: ops}, map[string]any{"path": []string{"pixel.png", "note.txt"}})
	if result.IsError {
		t.Fatalf("mixed multi-read result = %#v", result)
	}
	if images := result.Images(); len(images) != 1 || images[0].MimeType != "image/png" || images[0].Data == "" {
		t.Fatalf("mixed multi-read images = %#v", images)
	}

	var entries []struct {
		Path   string          `json:"path"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(result.StructuredContent, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("structured entries = %s", result.StructuredContent)
	}
	var image struct {
		Type     string `json:"type"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
		Note     string `json:"note"`
	}
	if err := json.Unmarshal(entries[0].Result, &image); err != nil {
		t.Fatalf("image structured result = %s: %v", entries[0].Result, err)
	}
	if image.Type != "image" || image.Data == "" || image.MimeType != "image/png" || !strings.Contains(image.Note, "Read image file") {
		t.Fatalf("image structured result = %#v", image)
	}
	if string(entries[1].Result) != `"note"` {
		t.Fatalf("text structured result = %s", entries[1].Result)
	}
}

func TestReadSinglePathKeepsSingleResultShape(t *testing.T) {
	cwd := t.TempDir()
	parityWrite(t, cwd, "one.txt", []byte("one"))
	var structured any
	result := parityExecute(t, &ReadTool{CWD: cwd}, map[string]any{"path": "one.txt"})
	if result.IsError || result.Text() != "one" {
		t.Fatalf("single read result = %#v", result)
	}
	if err := json.Unmarshal(result.StructuredContent, &structured); err != nil {
		t.Fatal(err)
	}
	if structured != "one" {
		t.Fatalf("single read structured content = %#v, want text string", structured)
	}
}

func TestReadRejectsInvalidPathArrays(t *testing.T) {
	tool := &ReadTool{CWD: t.TempDir()}
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"path":[]}`),
		json.RawMessage(`{"path":["one.txt",2]}`),
	} {
		if _, err := tool.Execute(context.Background(), "test", raw, nil); err == nil {
			t.Errorf("Execute(%s) succeeded, want an invalid-params error", raw)
		}
	}
}

func TestReadMultiPanicInOnePathBecomesEntryError(t *testing.T) {
	var calls atomic.Int32
	ops := &ReadOperations{
		Access: func(string) error { return nil },
		ReadFile: func(path string) ([]byte, error) {
			if strings.HasSuffix(path, "bad.txt") {
				panic("boom")
			}
			calls.Add(1)
			return []byte("good"), nil
		},
	}
	result := parityExecute(t, &ReadTool{CWD: t.TempDir(), Operations: ops}, map[string]any{"path": []string{"good.txt", "bad.txt"}})
	if !result.IsError || !strings.Contains(result.Text(), "boom") || !strings.Contains(result.Text(), "good") {
		t.Fatalf("panic-containing multi-read result = %#v", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("successful reads = %d, want 1", calls.Load())
	}
}
