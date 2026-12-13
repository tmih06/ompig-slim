package codingagent

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
	"github.com/MichaelKinsy/PiG/internal/subagents"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

type backgroundUIState struct {
	hub         *backgroundJobHub
	expireAt    time.Time
	expireTimer *time.Timer
}

func (m *InteractiveMode) backgroundTaskManager() *backgroundtasks.Manager {
	if host, ok := m.opts.SessionHandle.(interface {
		BackgroundTasks() *backgroundtasks.Manager
	}); ok {
		return host.BackgroundTasks()
	}
	return nil
}

func backgroundJobRank(job backgroundtasks.Snapshot) int {
	if job.Status == backgroundtasks.StatusRunning {
		return 0
	}
	return 1
}

func backgroundJobFinishedAt(job backgroundtasks.Snapshot) time.Time {
	if job.Status == backgroundtasks.StatusRunning {
		return time.Time{}
	}
	if !job.FinishedAt.IsZero() {
		return job.FinishedAt
	}
	return job.StartedAt
}

func (m *InteractiveMode) backgroundJobTreeRecords() []backgroundtasks.Snapshot {
	manager := m.backgroundTaskManager()
	if manager == nil {
		m.armBackgroundJobTreeExpiry(time.Time{})
		return nil
	}
	now := time.Now()
	var nextExpiry time.Time
	hasRunning := false
	jobs := manager.List()
	rows := make([]backgroundtasks.Snapshot, 0, len(jobs))
	for i := len(jobs) - 1; i >= 0; i-- {
		job := jobs[i]
		if job.Status == backgroundtasks.StatusRunning {
			hasRunning = true
		}
		if finishedAt := backgroundJobFinishedAt(job); !finishedAt.IsZero() {
			expiry := finishedAt.Add(agentTreeFinishedTTL)
			if !now.Before(expiry) {
				continue
			}
			if nextExpiry.IsZero() || expiry.Before(nextExpiry) {
				nextExpiry = expiry
			}
		}
		rows = append(rows, job)
	}
	slices.SortStableFunc(rows, func(a, b backgroundtasks.Snapshot) int {
		return backgroundJobRank(a) - backgroundJobRank(b)
	})
	if hasRunning && m.subagentUI != nil && m.subagentUI.treeSelected != "" {
		refresh := now.Add(time.Second)
		if nextExpiry.IsZero() || refresh.Before(nextExpiry) {
			nextExpiry = refresh
		}
	}
	m.armBackgroundJobTreeExpiry(nextExpiry)
	return rows
}

func (m *InteractiveMode) armBackgroundJobTreeExpiry(next time.Time) {
	if m.backgroundUI == nil {
		if next.IsZero() {
			return
		}
		m.backgroundUI = &backgroundUIState{}
	}
	ui := m.backgroundUI
	if ui.expireAt.Equal(next) {
		return
	}
	ui.expireAt = next
	if ui.expireTimer != nil {
		ui.expireTimer.Stop()
		ui.expireTimer = nil
	}
	if next.IsZero() {
		return
	}
	ui.expireTimer = time.AfterFunc(time.Until(next), func() {
		if m.statusLine != nil {
			m.statusLine.Invalidate()
		}
		m.requestRender()
	})
}

func (m *InteractiveMode) backgroundJobCounts() (total, running int) {
	jobs := m.backgroundJobTreeRecords()
	for _, job := range jobs {
		if job.Status == backgroundtasks.StatusRunning {
			running++
		}
	}
	return len(jobs), running
}

type workTreeRowKind int

const (
	workTreeAgentRow workTreeRowKind = iota
	workTreeJobRow
)

type workTreeRow struct {
	id    string
	kind  workTreeRowKind
	agent subagents.Record
	job   backgroundtasks.Snapshot
}

func (m *InteractiveMode) workTreeRows() ([]workTreeRow, subagents.Settings) {
	agents, settings := m.agentTreeRecords()
	rows := make([]workTreeRow, 0, len(agents))
	for _, record := range agents {
		rows = append(rows, workTreeRow{id: record.ID, kind: workTreeAgentRow, agent: record})
	}
	for _, job := range m.backgroundJobTreeRecords() {
		rows = append(rows, workTreeRow{id: "job:" + job.ID, kind: workTreeJobRow, job: job})
	}
	return rows, settings
}

func workTreeRowsOfKind(rows []workTreeRow, kind workTreeRowKind) []workTreeRow {
	out := make([]workTreeRow, 0, len(rows))
	for _, row := range rows {
		if row.kind == kind {
			out = append(out, row)
		}
	}
	return out
}

func (m *InteractiveMode) workTreeIndex(rows []workTreeRow) int {
	for i, row := range rows {
		if row.id == m.subagentUI.treeSelected {
			return i
		}
	}
	return 0
}

func backgroundJobElapsed(job backgroundtasks.Snapshot) string {
	end := job.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	d := max(0, end.Sub(job.StartedAt))
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

func workTreeSpinnerAt(ms int64) string {
	frames := tui.ActiveSymbols().ActivityFrames()
	if len(frames) == 0 {
		return ""
	}
	frameDuration := int64(tui.DefaultLoaderIntervalMs)
	return frames[int((ms/frameDuration)%int64(len(frames)))]
}

func backgroundJobSpinnerAt(ms int64) string {
	return workTreeSpinnerAt(ms)
}

func (m *InteractiveMode) backgroundJobsActive() bool {
	manager := m.backgroundTaskManager()
	return manager != nil && manager.HasRunning()
}

func (m *InteractiveMode) workTreeAnimationActive() bool {
	return m.subagentsActive() || m.backgroundJobsActive()
}

func backgroundJobSpinner() string {
	return backgroundJobSpinnerAt(time.Now().UnixMilli())
}

func backgroundJobIcon(job backgroundtasks.Snapshot) string {
	theme := tui.ActiveTheme()
	if job.Status == backgroundtasks.StatusRunning {
		return theme.Fg("accent", backgroundJobSpinner())
	}
	icon, color := backgroundStatusVisual(string(job.Status))
	return theme.Fg(color, icon)
}

func backgroundJobRecordLines(job backgroundtasks.Snapshot, width int) []string {
	theme := tui.ActiveTheme()
	symbols := tui.SymbolsForWidth(width)
	separator := symbols.Symbol("sep.dot")
	header := theme.Fg("dim", symbols.Symbol("tree.branch")+" ") + backgroundJobIcon(job) + " " + tui.ChalkBold(job.ID)
	header += theme.Fg("dim", separator+job.Tool+separator+string(job.Status)+separator+backgroundJobElapsed(job))
	lines := []string{clampAgentLine(header, width)}
	summary := hubSingleLine(job.Summary)
	if summary == "" {
		summary = "(no command summary)"
	}
	lines = append(lines, clampAgentLine(theme.Fg("dim", symbols.Symbol("tree.vertical")+"    "+symbols.Symbol("tree.summaryHook")+"  "+summary), width))
	return lines
}

func renderWorkTreeSection(title string, rows []workTreeRow, selectedID string, budget int, width int, renderRow func(workTreeRow, int) []string) []string {
	if len(rows) == 0 || budget <= 0 {
		return nil
	}
	selected := -1
	for i, row := range rows {
		if row.id == selectedID {
			selected = i
			break
		}
	}
	anchor := max(0, selected)
	groups := [][]string{renderRow(rows[anchor], width)}
	groups[0] = groups[0][:min(len(groups[0]), budget)]
	start, end, used := anchor, anchor+1, len(groups[0])
	for end < len(rows) {
		group := renderRow(rows[end], width)
		if used+len(group) > budget {
			break
		}
		groups = append(groups, group)
		used += len(group)
		end++
	}
	for start > 0 {
		group := renderRow(rows[start-1], width)
		if used+len(group) > budget {
			break
		}
		groups = append([][]string{group}, groups...)
		used += len(group)
		start--
	}
	theme := tui.ActiveTheme()
	lines := []string{theme.Fg("accent", tui.ActiveSymbols().Symbol("status.enabled")+" "+title)}
	if start > 0 {
		lines = append(lines, theme.Fg("dim", fmt.Sprintf("%s %s %d above", tui.ActiveSymbols().Symbol("tree.branch"), tui.ActiveSymbols().Ellipsis(), start)))
	}
	for i, group := range groups {
		for j, line := range group {
			prefix := "  "
			if start+i == selected && j == 0 {
				prefix = theme.Fg("accent", tui.ActiveSymbols().Symbol("picker.cursor")) + " "
			}
			lines = append(lines, prefix+line)
		}
	}
	if below := len(rows) - end; below > 0 {
		lines = append(lines, theme.Fg("dim", fmt.Sprintf("%s %s %d below", tui.ActiveSymbols().Symbol("tree.last"), tui.ActiveSymbols().Ellipsis(), below)))
	} else {
		for i := len(lines) - 1; i > 0; i-- {
			symbols := tui.ActiveSymbols()
			branch, last, vertical := symbols.Symbol("tree.branch"), symbols.Symbol("tree.last"), symbols.Symbol("tree.vertical")
			if strings.Contains(lines[i], branch) {
				lines[i] = strings.Replace(lines[i], branch, last, 1)
				for tail := i + 1; tail < len(lines); tail++ {
					if strings.Contains(widthx.StripTerminalSequences(lines[tail]), vertical) {
						lines[tail] = strings.Replace(lines[tail], vertical, " ", 1)
					}
				}
				break
			}
		}
	}
	return lines
}

func renderCombinedWorkTree(m *InteractiveMode, rows []workTreeRow, settings subagents.Settings, width int) []string {
	budget := 10
	if m.tuiInst != nil {
		budget = max(1, min(budget, m.tuiInst.Height()-10))
	}
	agents := workTreeRowsOfKind(rows, workTreeAgentRow)
	jobs := workTreeRowsOfKind(rows, workTreeJobRow)
	agentBudget, jobBudget := budget, budget
	if len(agents) > 0 && len(jobs) > 0 {
		agentBudget = max(3, budget/2)
		jobBudget = max(3, budget-agentBudget)
	}
	var lines []string
	lines = append(lines, renderWorkTreeSection("Agents", agents, m.subagentUI.treeSelected, agentBudget, width, func(row workTreeRow, width int) []string {
		return m.agentRecordLines(row.agent, settings, width)
	})...)
	lines = append(lines, renderWorkTreeSection("Background jobs", jobs, m.subagentUI.treeSelected, jobBudget, width, func(row workTreeRow, width int) []string {
		return backgroundJobRecordLines(row.job, width)
	})...)
	lines = append(lines, tui.ActiveTheme().Fg("dim", tui.ActiveSymbols().Symbol("nav.arrowUp")+"/"+tui.ActiveSymbols().Symbol("nav.arrowDown")+" select"+tui.ActiveSymbols().Symbol("sep.dot")+"enter open"+tui.ActiveSymbols().Symbol("sep.dot")+"alt+j jobs hub"+tui.ActiveSymbols().Symbol("sep.dot")+"esc close"))
	for i := range lines {
		lines[i] = clampAgentLine(lines[i], width)
	}
	return lines
}

func backgroundJobOutputPreview(output string, linesWanted int) []string {
	clean := strings.TrimSpace(shellTextOutput(output))
	if clean == "" {
		return nil
	}
	lines := strings.Split(clean, "\n")
	if len(lines) > linesWanted {
		lines = append(lines[:linesWanted-1], tui.ActiveSymbols().Ellipsis()+" "+lines[len(lines)-1])
	}
	for i := range lines {
		lines[i] = hubSingleLine(lines[i])
	}
	return lines
}
