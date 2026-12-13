package goal

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/goal"
)

func TestGoalToolRecordsBlockerAndProgress(t *testing.T) {
	tracker := goal.New()
	definition := definition(tracker)
	call := func(args string) (extension.AgentToolResult, error) {
		return definition.Execute(context.Background(), "call", json.RawMessage(args), nil)
	}
	if err := tracker.Create("ship the fix"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= goal.BlockerThreshold; i++ {
		result, err := call(`{"op":"blocked","reason":"needs the staging API token"}`)
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatalf("report %d failed: %+v", i, result.Content)
		}
	}
	if result, _ := call(`{"op":"progress"}`); !result.IsError {
		t.Fatal("a paused goal accepted a progress report")
	}
	if result, _ := call(`{"op":"resume"}`); !result.IsError {
		t.Fatal("the goal tool accepted a resume, which belongs to the human command")
	}
	if result, _ := call(`{"op":"blocked","reason":" "}`); !result.IsError {
		t.Fatal("a blank blocker was accepted")
	}
}

func TestToolShowsThePauseNoticeOnce(t *testing.T) {
	tracker := goal.New()
	definition := definition(tracker)
	call := func(args string) string {
		t.Helper()
		result, err := definition.Execute(context.Background(), "call", json.RawMessage(args), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.Content[0].(ai.TextContent).Text
	}
	if err := tracker.Create("ship the fix"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < goal.BlockerThreshold; i++ {
		text := call(`{"op":"blocked","reason":"needs the staging API token"}`)
		if strings.Contains(text, "/goal resume") {
			t.Fatalf("report %d showed the pause notice early:\n%s", i, text)
		}
		if !strings.Contains(text, fmt.Sprintf("reported %d×", i)) {
			t.Fatalf("report %d omitted its consecutive count:\n%s", i, text)
		}
	}
	paused := call(`{"op":"blocked","reason":"needs the staging API token"}`)
	if !strings.Contains(paused, "/goal resume") {
		t.Fatalf("the paused report did not show the notice:\n%s", paused)
	}
	if reread := call(`{"op":"get"}`); strings.Contains(reread, "/goal resume") {
		t.Fatalf("a status read repeated the pause notice:\n%s", reread)
	}
}

func TestGoalToolOmitsHumanLifecycleControls(t *testing.T) {
	definition := definition(goal.New())
	for _, op := range []string{"create", "resume", "drop"} {
		for _, surface := range []string{definition.Description, definition.PromptSnippet, string(definition.Parameters)} {
			if strings.Contains(surface, op) {
				t.Fatalf("the goal tool tells the model about %q: %s", op, surface)
			}
		}
		args, err := json.Marshal(map[string]string{"op": op})
		if err != nil {
			t.Fatal(err)
		}
		result, err := definition.Execute(context.Background(), "call", args, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsError {
			t.Fatalf("the goal tool accepted %q", op)
		}
	}
}
