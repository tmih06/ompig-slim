package backgroundtasks

import (
	"context"
	"encoding/xml"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func result(text string) agent.AgentToolResult {
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}
}

func TestBackgroundTaskCompletesAndNotifiesAtTurnBoundary(t *testing.T) {
	notifications := make(chan string, 1)
	m := NewManager(Host{
		Notify:        func(text string) { notifications <- text },
		ParentRunning: func() bool { return true },
	})
	defer m.Close()

	release := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
	defer closeRelease()
	started := make(chan struct{})
	snapshot, err := m.Start(context.Background(), "bash", "printf hello", func(ctx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		onUpdate(result("partial"))
		close(started)
		<-release
		return result("hello"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ID == "" || snapshot.Status != StatusRunning {
		t.Fatalf("unexpected start snapshot: %+v", snapshot)
	}
	<-started
	running, err := m.Output(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if running.Output != "partial" {
		t.Fatalf("partial output = %q", running.Output)
	}
	closeRelease()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		items := m.List()
		if len(items) == 1 && items[0].Status == StatusCompleted {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if items := m.List(); len(items) != 1 || items[0].Status != StatusCompleted {
		t.Fatalf("task did not complete: %+v", items)
	}
	select {
	case text := <-notifications:
		t.Fatalf("notified while parent was running: %q", text)
	case <-time.After(60 * time.Millisecond):
	}

	m.observeEvent(agent.TurnEndEvent{})
	select {
	case text := <-notifications:
		if !strings.Contains(text, "<background-task-notification>") || !strings.Contains(text, "hello") || !strings.Contains(text, snapshot.ID) {
			t.Fatalf("bad notification: %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing completion notification")
	}
	final, err := m.Output(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Output != "hello" || final.Status != StatusCompleted {
		t.Fatalf("final output = %+v", final)
	}
}

func TestQuiescenceWaitsForNotificationDelivery(t *testing.T) {
	notifyStarted := make(chan struct{})
	releaseNotify := make(chan struct{})
	m := NewManager(Host{
		Notify: func(string) {
			close(notifyStarted)
			<-releaseNotify
		},
		ParentRunning: func() bool { return false },
	})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(releaseNotify) }) }
	defer func() {
		closeRelease()
		m.Close()
	}()
	if _, err := m.Start(context.Background(), "bash", "printf done", func(context.Context, agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		return result("done"), nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notifyStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("notification delivery did not start")
	}
	quiescent := make(chan error, 1)
	go func() { quiescent <- m.WaitForQuiescence(context.Background()) }()
	select {
	case err := <-quiescent:
		t.Fatalf("quiescence returned during notification delivery: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	closeRelease()
	select {
	case err := <-quiescent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("quiescence did not observe completed notification delivery")
	}
}

func TestBackgroundTaskCancelPropagatesContext(t *testing.T) {
	m := NewManager(Host{})
	defer m.Close()
	started := make(chan struct{})
	snapshot, err := m.Start(context.Background(), "codemode", "await tools.read()", func(ctx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		close(started)
		<-ctx.Done()
		return result("cancelled"), ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := m.Cancel(snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.WaitForQuiescence(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := m.Output(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusCancelled {
		t.Fatalf("status = %s", got.Status)
	}
}

func TestManagerCloseCancelsRunningTasks(t *testing.T) {
	m := NewManager(Host{})
	started := make(chan struct{})
	finished := make(chan struct{})
	_, err := m.Start(context.Background(), "bash", "sleep 60", func(ctx context.Context, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		close(started)
		<-ctx.Done()
		close(finished)
		return result(""), ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	m.Close()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not cancel task")
	}
}

func TestNotificationXMLEscapesTerminalControlOutput(t *testing.T) {
	text := notificationXML(Snapshot{ID: "bg_1", Tool: "bash", Status: StatusCompleted, Summary: "ansi", Output: "\x1b[31mred\x00"})
	if strings.Contains(text, "\x1b") || strings.Contains(text, "\x00") {
		t.Fatalf("raw control bytes leaked into notification: %q", text)
	}
	if !strings.Contains(text, "␛[31mred�") {
		t.Fatalf("control bytes were not visibly escaped: %q", text)
	}
	var root struct {
		Output string `xml:"output"`
	}
	if err := xml.Unmarshal([]byte(text), &root); err != nil {
		t.Fatalf("notification is not valid XML: %v\n%s", err, text)
	}
}
