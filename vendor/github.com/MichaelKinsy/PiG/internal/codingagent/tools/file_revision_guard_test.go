package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pigagent "github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func executeRevisionGuardTool(t *testing.T, ctx context.Context, tool pigagent.AgentTool, args any) pigagent.AgentToolResult {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Execute(ctx, "call", raw, nil)
	if err != nil {
		t.Fatalf("%s execute: %v", tool.Name(), err)
	}
	return result
}

func revisionGuardText(t *testing.T, result pigagent.AgentToolResult) string {
	t.Helper()
	if len(result.Content) == 0 {
		t.Fatalf("tool result has no content: %+v", result)
	}
	text, ok := result.Content[0].(ai.TextContent)
	if !ok {
		t.Fatalf("tool result content is %T, want text", result.Content[0])
	}
	return text.Text
}

func TestFileRevisionGuardEvictionRequiresReread(t *testing.T) {
	dir := t.TempDir()
	ctx := pigagent.WithToolEnvironment(context.Background(), pigagent.ToolEnvironment{SessionID: "revision-guard-eviction"})
	revision := [32]byte{1}
	first := filepath.Join(dir, "first.txt")
	rememberFileRevision(ctx, first, revision)
	for i := 0; i < maxTrackedFileRevisions; i++ {
		rememberFileRevision(ctx, filepath.Join(dir, fmt.Sprintf("f%04d.txt", i)), revision)
	}
	if comparison := compareFileRevision(ctx, first, []byte("first")); comparison != fileRevisionUnread {
		t.Fatalf("evicted revision comparison=%v, want unread", comparison)
	}
}

func TestFileRevisionGuardRejectsUnreadAndStaleMutations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.txt")
	if err := os.WriteFile(path, []byte("original\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := pigagent.WithToolEnvironment(context.Background(), pigagent.ToolEnvironment{SessionID: "revision-guard-main"})
	readTool := CreateReadTool(dir, nil)
	editTool := CreateEditTool(dir, nil)
	writeTool := CreateWriteTool(dir, nil)

	editArgs := func(oldText, newText string) editParams {
		return editParams{Path: "source.txt", Edits: []editEntry{{OldText: oldText, NewText: newText}}}
	}

	result := executeRevisionGuardTool(t, ctx, editTool, editArgs("original", "unread"))
	if !result.IsError || !strings.Contains(revisionGuardText(t, result), "has not been read in this session") {
		t.Fatalf("unread edit was not rejected: %+v", result)
	}
	result = executeRevisionGuardTool(t, ctx, writeTool, writeParams{Path: "source.txt", Content: "unread write\n"})
	if !result.IsError || !strings.Contains(revisionGuardText(t, result), "has not been read in this session") {
		t.Fatalf("unread write was not rejected: %+v", result)
	}

	limit := 1.0
	result = executeRevisionGuardTool(t, ctx, readTool, readParams{Path: "source.txt", Limit: &limit})
	if result.IsError {
		t.Fatalf("read failed: %s", revisionGuardText(t, result))
	}
	result = executeRevisionGuardTool(t, ctx, editTool, editArgs("second", "edited"))
	if result.IsError {
		t.Fatalf("fresh edit failed: %s", revisionGuardText(t, result))
	}

	if err := os.WriteFile(path, []byte("external\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result = executeRevisionGuardTool(t, ctx, editTool, editArgs("external", "lost"))
	if !result.IsError || !strings.Contains(revisionGuardText(t, result), "changed since it was last read") {
		t.Fatalf("stale edit was not rejected: %+v", result)
	}
	result = executeRevisionGuardTool(t, ctx, writeTool, writeParams{Path: "source.txt", Content: "lost\n"})
	if !result.IsError || !strings.Contains(revisionGuardText(t, result), "changed since it was last read") {
		t.Fatalf("stale write was not rejected: %+v", result)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "external\n" {
		t.Fatalf("stale mutation overwrote external work: %q", contents)
	}

	result = executeRevisionGuardTool(t, ctx, readTool, readParams{Path: "source.txt"})
	if result.IsError {
		t.Fatalf("reread failed: %s", revisionGuardText(t, result))
	}
	result = executeRevisionGuardTool(t, ctx, writeTool, writeParams{Path: "source.txt", Content: "rewritten\n"})
	if result.IsError {
		t.Fatalf("write after reread failed: %s", revisionGuardText(t, result))
	}

	otherCtx := pigagent.WithToolEnvironment(context.Background(), pigagent.ToolEnvironment{SessionID: "revision-guard-other"})
	result = executeRevisionGuardTool(t, otherCtx, editTool, editArgs("rewritten", "other"))
	if !result.IsError || !strings.Contains(revisionGuardText(t, result), "has not been read in this session") {
		t.Fatalf("another session inherited the read revision: %+v", result)
	}

	result = executeRevisionGuardTool(t, ctx, writeTool, writeParams{Path: "new.txt", Content: "created\n"})
	if result.IsError {
		t.Fatalf("new-file write failed: %s", revisionGuardText(t, result))
	}
	contents, err = os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil || string(contents) != "created\n" {
		t.Fatalf("new-file write contents=%q err=%v", contents, err)
	}
}
