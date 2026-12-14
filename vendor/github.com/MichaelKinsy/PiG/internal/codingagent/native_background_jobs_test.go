package codingagent

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
	"github.com/MichaelKinsy/PiG/internal/subagents"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

type backgroundTreeSession struct {
	InteractiveSessionHandle
	agents *subagents.Manager
	jobs   *backgroundtasks.Manager
}

func (s backgroundTreeSession) Subagents() *subagents.Manager { return s.agents }
func (s backgroundTreeSession) BackgroundTasks() *backgroundtasks.Manager {
	return s.jobs
}

func backgroundTreeFixture(t *testing.T) (*InteractiveMode, *subagents.Manager, *backgroundtasks.Manager) {
	t.Helper()
	agents := subagents.New(subagents.Host{
		CWD: t.TempDir(), AgentDir: t.TempDir(), SessionID: "background-tree-test",
		Restore: func() []subagents.Record {
			return []subagents.Record{{ID: "agent_test", Type: "Explore", DisplayName: "Explore", Description: "agent row", Status: "running", StartedAt: time.Now().UnixMilli(), Background: true}}
		},
	})
	if err := agents.Update(map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}
	jobs := backgroundtasks.NewManager(backgroundtasks.Host{})
	m := &InteractiveMode{
		opts:       InteractiveModeOptions{SessionHandle: backgroundTreeSession{agents: agents, jobs: jobs}},
		tuiInst:    tui.NewWithOutput(io.Discard, 100, 24),
		editor:     tui.NewEditor(),
		subagentUI: &subagentUIState{manager: agents},
	}
	m.tuiInst.SetRenderDeadline(func(time.Time) {})
	t.Cleanup(func() {
		if m.backgroundUI != nil {
			if m.backgroundUI.expireTimer != nil {
				m.backgroundUI.expireTimer.Stop()
			}
			if m.backgroundUI.hub != nil {
				m.backgroundUI.hub.close()
			}
		}
		if m.subagentUI.expireTimer != nil {
			m.subagentUI.expireTimer.Stop()
		}
		jobs.Close()
		agents.Close()
	})
	return m, agents, jobs
}

func startBlockingBackgroundJob(t *testing.T, manager *backgroundtasks.Manager, summary string) string {
	t.Helper()
	snapshot, err := manager.Start(context.Background(), "bash", summary, func(ctx context.Context, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		<-ctx.Done()
		return backgroundtasks.TextResult("cancelled", true), ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.ID
}

func startFinishedBackgroundJob(t *testing.T, manager *backgroundtasks.Manager, summary, output string) string {
	t.Helper()
	snapshot, err := manager.Start(context.Background(), "bash", summary, func(context.Context, agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
		return backgroundtasks.TextResult(output, false), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stored, err := manager.Output(snapshot.ID)
		if err == nil && stored.Status == backgroundtasks.StatusCompleted {
			return snapshot.ID
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("background job %s did not complete", snapshot.ID)
	return ""
}

func TestBackgroundJobTreeShowsBesideSubagentTree(t *testing.T) {
	m, _, jobs := backgroundTreeFixture(t)
	runningID := startBlockingBackgroundJob(t, jobs, "sleep 60")
	finishedID := startFinishedBackgroundJob(t, jobs, "printf finished", "finished output")

	if !m.handleAgentKey("\x1b[B") {
		t.Fatal("Down did not open the combined tree")
	}
	if !m.handleAgentKey("\x1b[B") {
		t.Fatal("Down did not move from the agent row to a job row")
	}
	if !strings.HasPrefix(m.subagentUI.treeSelected, "job:") {
		t.Fatalf("selection did not reach the job section: %q", m.subagentUI.treeSelected)
	}
	text := widthx.StripTerminalSequences(strings.Join((&nativeAgentTree{m: m}).Render(110), "\n"))
	if m.backgroundUI == nil || m.backgroundUI.expireAt.IsZero() {
		t.Fatal("open tree did not arm a live refresh for the running job")
	}
	for _, want := range []string{"● Agents", "agent row", "● Background jobs", runningID, finishedID, "sleep 60", "running", "completed", "└─", "alt+j jobs hub"} {
		if !strings.Contains(text, want) {
			t.Fatalf("combined tree missing %q:\n%s", want, text)
		}
	}
	if strings.Index(text, runningID) > strings.Index(text, finishedID) {
		t.Fatalf("running job is not ranked before the completed job:\n%s", text)
	}
	if !m.handleAgentKey("\r") {
		t.Fatal("Enter did not consume the selected job")
	}
	if m.backgroundUI == nil || m.backgroundUI.hub == nil {
		t.Fatal("Enter on a job did not open the background jobs hub")
	}
}

func TestBackgroundJobHubShowsDetailsAndCancelsRunningJob(t *testing.T) {
	m, _, jobs := backgroundTreeFixture(t)
	runningID := startBlockingBackgroundJob(t, jobs, "sleep 60")
	finishedID := startFinishedBackgroundJob(t, jobs, "printf old", "old output")

	m.toggleBackgroundJobHub()
	if m.backgroundUI == nil || m.backgroundUI.hub == nil {
		t.Fatal("jobs hub did not open")
	}
	hub := m.backgroundUI.hub
	text := widthx.StripTerminalSequences(strings.Join(hub.Render(110), "\n"))
	for _, want := range []string{"Background Jobs", "2 total", runningID, finishedID, "sleep 60", "printf old", "old output", "running", "completed", "Selected job", "Command", "Output", "x cancel running"} {
		if !strings.Contains(text, want) {
			t.Fatalf("jobs hub missing %q:\n%s", want, text)
		}
	}
	if strings.Index(text, runningID) > strings.Index(text, finishedID) {
		t.Fatalf("running job is not ranked before the old completed job:\n%s", text)
	}
	if hub.selected != runningID {
		t.Fatalf("running job is not the initial selection: %q", hub.selected)
	}
	hub.HandleInput("x")
	if !strings.Contains(hub.notice, "Cancellation requested") {
		t.Fatalf("cancel notice missing: %q", hub.notice)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stored, err := jobs.Output(runningID)
		if err == nil && stored.Status == backgroundtasks.StatusCancelled {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("running job was not cancelled")
}

func TestWorkTreeSpinnerUsesLoaderCadence(t *testing.T) {
	first := backgroundJobSpinnerAt(24_000)
	second := backgroundJobSpinnerAt(24_080)
	third := backgroundJobSpinnerAt(24_160)
	if first == second || second == third {
		t.Fatalf("loader-cadence tree frames do not advance the job spinner: %q %q %q", first, second, third)
	}
	if backgroundJobSpinnerAt(24_079) != first {
		t.Fatal("job spinner advanced before one loader interval elapsed")
	}
}

func TestBackgroundJobsActiveTracksRunningJobs(t *testing.T) {
	m, _, jobs := backgroundTreeFixture(t)
	if m.backgroundJobsActive() {
		t.Fatal("background jobs active before any job started")
	}
	runningID := startBlockingBackgroundJob(t, jobs, "sleep 60")
	if !m.backgroundJobsActive() {
		t.Fatal("background jobs inactive while a job is running")
	}
	if _, err := jobs.Cancel(runningID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !jobs.HasRunning() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m.backgroundJobsActive() {
		t.Fatal("background jobs active after the running job cancelled")
	}
}

func TestFooterStatsShowBackgroundJobsGuide(t *testing.T) {
	text := widthx.StripTerminalSequences(footerStats(footerData{jobs: 2, jobsRunning: 1, autoCompactEnabled: true}, tui.ActiveSymbols()))
	if !strings.Contains(text, "2 background jobs · 1 running ↓") {
		t.Fatalf("footer does not guide Down to the background job tree: %q", text)
	}
}

func TestBackgroundJobHubKeybindingDefault(t *testing.T) {
	manager := DefaultKeybindingsManager()
	if keys := manager.GetKeys("app.jobs.hub"); len(keys) != 1 || keys[0] != "alt+j" {
		t.Fatalf("app.jobs.hub keys = %v", keys)
	}
}
