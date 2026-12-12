package codingagent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/internal/backgroundtasks"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

const backgroundJobHubCardRows = 5

type backgroundJobHub struct {
	m          *InteractiveMode
	manager    *backgroundtasks.Manager
	handle     *tui.OverlayHandle
	closeOnce  sync.Once
	cancelTick context.CancelFunc
	tickWG     sync.WaitGroup
	jobs       []backgroundtasks.Snapshot
	selected   string
	index      int
	height     int
	hitRows    map[int]int
	notice     string
}

func (m *InteractiveMode) toggleBackgroundJobHub() {
	manager := m.backgroundTaskManager()
	if m.tuiInst == nil || manager == nil {
		return
	}
	if m.backgroundUI == nil {
		m.backgroundUI = &backgroundUIState{}
	}
	if m.backgroundUI.hub != nil {
		m.backgroundUI.hub.close()
		return
	}
	if m.subagentUI != nil {
		if m.subagentUI.hub != nil {
			m.subagentUI.hub.close()
		}
		for m.subagentUI.viewer != nil {
			m.subagentUI.viewer.close()
		}
		m.subagentUI.treeSelected = ""
	}
	h := &backgroundJobHub{m: m, manager: manager, hitRows: map[int]int{}}
	m.backgroundUI.hub = h
	options := tui.OverlaySpec{Width: &tui.OverlayValue{Value: 100, Percent: true}, MaxHeight: &tui.OverlayValue{Value: 100, Percent: true}, Margin: tui.OverlayMarginAll(0)}.Options()
	options.Fullscreen = m.altScreen != nil
	h.handle = m.tuiInst.ShowOverlay(h, options)
	if m.runCtx != nil {
		ctx, cancel := context.WithCancel(m.runCtx)
		h.cancelTick = cancel
		h.tickWG.Add(1)
		go func() {
			defer h.tickWG.Done()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					m.wakeSpinner()
					m.requestRender()
				}
			}
		}()
	}
	m.requestRender()
}

func (h *backgroundJobHub) Invalidate()                 {}
func (h *backgroundJobHub) SetFocused(bool)             {}
func (h *backgroundJobHub) CapturesViewportInput() bool { return true }

func (h *backgroundJobHub) close() {
	h.closeOnce.Do(func() {
		if h.cancelTick != nil {
			h.cancelTick()
		}
		h.tickWG.Wait()
		if h.handle != nil {
			h.handle.Hide()
		}
		if h.m.backgroundUI != nil && h.m.backgroundUI.hub == h {
			h.m.backgroundUI.hub = nil
		}
		h.m.requestRender()
	})
}

func (h *backgroundJobHub) refresh() {
	listed := h.manager.List()
	jobs := make([]backgroundtasks.Snapshot, 0, len(listed))
	for i := len(listed) - 1; i >= 0; i-- {
		jobs = append(jobs, listed[i])
	}
	slices.SortStableFunc(jobs, func(a, b backgroundtasks.Snapshot) int {
		if rankA, rankB := backgroundJobRank(a), backgroundJobRank(b); rankA != rankB {
			return rankA - rankB
		}
		return b.StartedAt.Compare(a.StartedAt)
	})
	h.jobs = jobs
	if len(jobs) == 0 {
		h.index = 0
		h.selected = ""
		return
	}
	for i, job := range jobs {
		if job.ID == h.selected {
			h.index = i
			return
		}
	}
	h.index = min(max(0, h.index), len(jobs)-1)
	h.selected = jobs[h.index].ID
}

func backgroundJobTimeLine(job backgroundtasks.Snapshot) string {
	started := "started " + job.StartedAt.Format("15:04:05")
	if job.Status == backgroundtasks.StatusRunning {
		return started + tui.ActiveSymbols().Symbol("sep.dot") + "running " + backgroundJobElapsed(job)
	}
	finished := backgroundJobFinishedAt(job)
	if finished.IsZero() {
		return started + tui.ActiveSymbols().Symbol("sep.dot") + string(job.Status)
	}
	return started + tui.ActiveSymbols().Symbol("sep.dot") + "finished " + finished.Format("15:04:05") + tui.ActiveSymbols().Symbol("sep.dot") + backgroundJobElapsed(job)
}

func (h *backgroundJobHub) jobCardLines(job backgroundtasks.Snapshot, selected bool, width int) []string {
	theme := tui.ActiveTheme()
	icon, color := backgroundStatusVisual(string(job.Status))
	if job.Status == backgroundtasks.StatusRunning {
		icon = backgroundJobSpinner()
		color = "accent"
	}
	cursor := " "
	if selected {
		cursor = theme.Fg("accent", tui.ActiveSymbols().Symbol("picker.cursor"))
	}
	title := cursor + " " + theme.Fg(color, icon) + " " + tui.ChalkBold(job.ID) + theme.Fg("dim", tui.ActiveSymbols().Symbol("sep.dot")+job.Tool)
	status := hubStatus(string(job.Status), string(job.Status))
	if widthx.VisibleWidth(title)+widthx.VisibleWidth(status)+2 <= width {
		title += strings.Repeat(" ", width-widthx.VisibleWidth(title)-widthx.VisibleWidth(status)) + status
	} else {
		title += theme.Fg("dim", tui.ActiveSymbols().Symbol("sep.dot")) + status
	}
	if selected {
		title = hubHoverLine(title, width)
	}
	summary := hubSingleLine(job.Summary)
	if summary == "" {
		summary = "(no command summary)"
	}
	lines := []string{
		title,
		theme.Fg("muted", "    "+summary),
		theme.Fg("dim", "    "+backgroundJobTimeLine(job)),
	}
	preview := backgroundJobOutputPreview(job.Output, 2)
	if len(preview) == 0 {
		label := "no output yet"
		if job.Status != backgroundtasks.StatusRunning {
			label = "no output"
		}
		lines = append(lines, theme.Fg("dim", "    output: "+label))
	} else {
		lines = append(lines, theme.Fg("dim", "    output: ")+preview[0])
		if len(preview) > 1 {
			lines = append(lines, theme.Fg("dim", "            ")+preview[1])
		}
	}
	for len(lines) < backgroundJobHubCardRows {
		lines = append(lines, "")
	}
	for i := range lines {
		lines[i] = clampAgentLine(lines[i], width)
	}
	return lines
}

func wrapBackgroundJobText(text string, width, maxLines int) []string {
	clean := strings.TrimSpace(shellTextOutput(text))
	if clean == "" || maxLines <= 0 {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(clean, "\n") {
		if line == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, widthx.WrapTextWithAnsi(line, max(1, width))...)
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		lines[maxLines-1] = strings.TrimSpace(lines[maxLines-1]) + " " + tui.ActiveSymbols().Ellipsis()
	}
	return lines
}

func (h *backgroundJobHub) selectedDetailLines(width, budget int) []string {
	if len(h.jobs) == 0 || h.index < 0 || h.index >= len(h.jobs) || budget < 7 {
		return nil
	}
	job := h.jobs[h.index]
	theme := tui.ActiveTheme()
	lines := []string{
		"",
		hubHeading("Selected job"),
		hubStatus(string(job.Status), string(job.Status)) + theme.Fg("dim", tui.ActiveSymbols().Symbol("sep.dot")+job.ID+tui.ActiveSymbols().Symbol("sep.dot")+job.Tool+tui.ActiveSymbols().Symbol("sep.dot")+backgroundJobTimeLine(job)),
		theme.Fg("dim", "Command"),
	}
	remaining := budget - len(lines) - 1
	commandLines := wrapBackgroundJobText(job.Summary, width-2, min(3, max(1, remaining/4)))
	if len(commandLines) == 0 {
		commandLines = []string{"(no command summary)"}
	}
	for _, line := range commandLines {
		lines = append(lines, "  "+line)
	}
	if len(lines) >= budget-1 {
		return lines[:budget]
	}
	lines = append(lines, theme.Fg("dim", "Output"))
	outputBudget := budget - len(lines)
	outputLines := wrapBackgroundJobText(job.Output, width-2, outputBudget)
	if len(outputLines) == 0 {
		label := "(no output)"
		if job.Status == backgroundtasks.StatusRunning {
			label = "(no output yet)"
		}
		outputLines = []string{theme.Fg("dim", label)}
	}
	for _, line := range outputLines {
		lines = append(lines, "  "+line)
	}
	return lines[:min(len(lines), budget)]
}

func (h *backgroundJobHub) summaryLines(width int) []string {
	counts := map[backgroundtasks.Status]int{}
	for _, job := range h.jobs {
		counts[job.Status]++
	}
	var parts []string
	for _, status := range []backgroundtasks.Status{backgroundtasks.StatusRunning, backgroundtasks.StatusCompleted, backgroundtasks.StatusFailed, backgroundtasks.StatusCancelled} {
		if counts[status] > 0 {
			parts = append(parts, hubStatus(string(status), fmt.Sprintf("%d %s", counts[status], status)))
		}
	}
	header := tui.ChalkBold("Jobs") + tui.ActiveTheme().Fg("dim", fmt.Sprintf("%s%d total", tui.ActiveSymbols().Symbol("sep.dot"), len(h.jobs)))
	if len(parts) > 0 {
		header += tui.ActiveSymbols().Symbol("sep.dot") + strings.Join(parts, tui.ActiveSymbols().Symbol("sep.dot"))
	}
	return []string{clampAgentLine(header, width), ""}
}

func (h *backgroundJobHub) Render(width int) []string {
	h.refresh()
	if h.m.tuiInst != nil {
		h.height = max(6, h.m.tuiInst.Height())
	} else {
		h.height = 24
	}
	h.hitRows = map[int]int{}
	if width < 8 {
		return []string{clampAgentLine("Background Jobs", width)}
	}
	theme := tui.ActiveTheme()
	inner := width - 4
	bodyRows := max(1, h.height-5)
	symbols := tui.SymbolsForWidth(width)
	box := symbols.Box()
	separator := symbols.Symbol("sep.dot")
	border := func(text string) string { return theme.Fg("border", text) }
	lines := []string{
		hubPad(border(box.TopLeft+box.Horizontal+" ")+hubHeading("Background Jobs")+border(" "+strings.Repeat(box.Horizontal, max(0, width-22))+box.TopRight), width),
		hubPad(border(box.Vertical+" ")+hubPad(theme.Fg("dim", "running first"+separator+"then newest"), inner)+border(" "+box.Vertical), width),
	}
	var body []string
	body = append(body, h.summaryLines(inner)...)
	if len(h.jobs) == 0 {
		body = append(body, tui.ChalkBold("No background jobs yet"), theme.Fg("dim", "Ask the agent to run shell or codemode work in the background."))
	} else {
		visible := max(1, (bodyRows-len(body))/backgroundJobHubCardRows)
		start := max(0, min(h.index-visible/2, len(h.jobs)-visible))
		end := min(len(h.jobs), start+visible)
		if start > 0 {
			body = append(body, theme.Fg("dim", fmt.Sprintf("%s %d newer above", tui.ActiveSymbols().Ellipsis(), start)))
		}
		for i := start; i < end; i++ {
			card := h.jobCardLines(h.jobs[i], i == h.index, inner)
			for _, line := range card {
				if len(body) >= bodyRows {
					break
				}
				h.hitRows[2+len(body)] = i
				body = append(body, line)
			}
		}
		if end < len(h.jobs) && len(body) < bodyRows {
			body = append(body, theme.Fg("dim", fmt.Sprintf("%s %d older below", tui.ActiveSymbols().Ellipsis(), len(h.jobs)-end)))
		}
		if len(body) < bodyRows {
			body = append(body, h.selectedDetailLines(inner, bodyRows-len(body))...)
		}
	}
	for i := 0; i < bodyRows; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		lines = append(lines, hubPad(border(box.Vertical+" ")+hubPad(line, inner)+border(" "+box.Vertical), width))
	}
	footer := "j/k or " + tui.ActiveSymbols().Symbol("nav.arrowUp") + "/" + tui.ActiveSymbols().Symbol("nav.arrowDown") + " select" + tui.ActiveSymbols().Symbol("sep.dot") + "x cancel running" + tui.ActiveSymbols().Symbol("sep.dot") + "esc close"
	if h.notice != "" {
		footer = h.notice + tui.ActiveSymbols().Symbol("sep.dot") + footer
	}
	lines = append(lines,
		hubPad(border(box.TeeRight+strings.Repeat(box.Horizontal, width-2)+box.TeeLeft), width),
		hubPad(border(box.Vertical+" ")+hubPad(theme.Fg("dim", footer), inner)+border(" "+box.Vertical), width),
		hubPad(border(box.BottomLeft+strings.Repeat(box.Horizontal, width-2)+box.BottomRight), width),
	)
	for i := range lines {
		lines[i] = clampAgentLine(lines[i], width)
	}
	return lines
}

func (h *backgroundJobHub) selectRow(index int) {
	if len(h.jobs) == 0 {
		return
	}
	h.index = min(max(0, index), len(h.jobs)-1)
	h.selected = h.jobs[h.index].ID
	h.notice = ""
}

func (h *backgroundJobHub) HandleInput(data string) {
	h.refresh()
	if tui.MatchesKeyID(data, "alt+j") || tui.MatchesKeyID(data, "escape") || tui.MatchesKeyID(data, "ctrl+c") {
		h.close()
		return
	}
	switch {
	case data == "j" || tui.MatchesKeyID(data, "down"):
		h.selectRow(h.index + 1)
	case data == "k" || tui.MatchesKeyID(data, "up"):
		h.selectRow(h.index - 1)
	case tui.MatchesKeyID(data, "home"):
		h.selectRow(0)
	case tui.MatchesKeyID(data, "end"):
		h.selectRow(len(h.jobs) - 1)
	case data == "x" && len(h.jobs) > 0:
		job := h.jobs[h.index]
		if job.Status != backgroundtasks.StatusRunning {
			h.notice = job.ID + " is already " + string(job.Status)
		} else if _, err := h.manager.Cancel(job.ID); err != nil {
			h.notice = err.Error()
		} else {
			h.notice = "Cancellation requested for " + job.ID
		}
	}
	h.m.requestRender()
}

func (h *backgroundJobHub) HandleMouse(event tui.TuiMouseEvent) *tui.TuiMouseDispatchResult {
	if event.Type == tui.MouseWheel {
		h.refresh()
		h.selectRow(h.index + event.WheelDelta)
	} else if event.Type == tui.MouseClick {
		h.refresh()
		if index, ok := h.hitRows[event.Y]; ok && index >= 0 && index < len(h.jobs) {
			h.selectRow(index)
		}
	}
	h.m.requestRender()
	return &tui.TuiMouseDispatchResult{TuiMouseEventResult: tui.TuiMouseEventResult{Handled: true}}
}
