package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestEditUniqueIndentShiftedFallbackPreservesIndentation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "solver.py")
	source := "class Solver:\n    def check(self, x):\n        if x > 0:\n            return x\n        return 0\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	// Model passes oldText shifted left by 4 spaces.
	args, err := json.Marshal(editParams{
		Path: "solver.py",
		Edits: []editEntry{{
			OldText: "    if x > 0:\n        return x",
			NewText: "    if x > 0:\n        return x + 1",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&EditTool{CWD: dir}).Execute(context.Background(), "tc_indent", args, nil)
	if err != nil || res.IsError {
		t.Fatalf("expected indent-shifted edit to succeed, err=%v res=%+v", err, res)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "class Solver:\n    def check(self, x):\n        if x > 0:\n            return x + 1\n        return 0\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestEditIndentFallbackRejectsAmbiguousAndNonUniform(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dup.py")
	source := "def a():\n    if x > 0:\n        return x\n\ndef b():\n        if x > 0:\n            return x\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	// Ambiguous indent-shifted block (matches in both a() and b()) must fail cleanly.
	args, _ := json.Marshal(editParams{
		Path: "dup.py",
		Edits: []editEntry{{
			OldText: "if x > 0:\n    return x",
			NewText: "if x > 0:\n    return x + 1",
		}},
	})
	res, err := (&EditTool{CWD: dir}).Execute(context.Background(), "tc_ambig", args, nil)
	if err != nil || !res.IsError {
		t.Fatalf("ambiguous indent-shifted edit must fail, err=%v res=%+v", err, res)
	}
	// File bytes must remain untouched.
	got, _ := os.ReadFile(path)
	if string(got) != source {
		t.Fatalf("rejected edit modified file")
	}
}

func TestEditUnmatchedErrorIncludesBoundedCandidateSnippet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.py")
	source := "def compute(value):\n    step_one = value * 2\n    step_two = step_one + 1\n    return step_two\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(editParams{
		Path: "app.py",
		Edits: []editEntry{{
			OldText: "def compute(value):\n    step_one = value * 999\n    return step_one",
			NewText: "def compute(value):\n    return value",
		}},
	})
	res, err := (&EditTool{CWD: dir}).Execute(context.Background(), "tc_snip", args, nil)
	if err != nil || !res.IsError {
		t.Fatalf("expected unmatched edit error, err=%v res=%+v", err, res)
	}
	msg := res.Content[0].(ai.TextContent).Text
	for _, want := range []string{"Could not find the exact text in app.py.", "current lines around app.py:1:", "step_one = value * 2", "step_two = step_one + 1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in error message:\n%s", want, msg)
		}
	}
	if len(msg) > 1200 {
		t.Fatalf("error message exceeded 1200-byte bound: len=%d", len(msg))
	}
}
