package codingagent

// Native presentation port of pi-subagents src/ui/{agent-widget,
// conversation-viewer}.ts. All component mutation runs on the TUI owner loop.
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/subagents"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

type subagentUIState struct {
	manager      *subagents.Manager
	hub          *agentHub
	lastLeftTap  time.Time
	viewer       *subagentViewer
	treeSelected string
	// expireTimer is re-armed at the soonest finished record's cleanup
	// deadline so the tree and counts drop it without input.
	expireAt    time.Time
	expireTimer *time.Timer
}

// agentTreeFinishedTTL is how long a finished record stays listed before the
// tree and footer counts clean it up. The manager keeps the record.
const agentTreeFinishedTTL = 30 * time.Second

func (m *InteractiveMode) subagentManager() *subagents.Manager {
	if host, ok := m.opts.SessionHandle.(interface{ Subagents() *subagents.Manager }); ok {
		return host.Subagents()
	}
	return nil
}
func (m *InteractiveMode) bindSubagentUI() {
	manager := m.subagentManager()
	if m.subagentUI != nil && m.subagentUI.manager == manager {
		return
	}
	if m.subagentUI != nil {
		if m.subagentUI.manager != nil {
			m.subagentUI.manager.SetChanged(nil)
		}
		if m.subagentUI.hub != nil {
			m.subagentUI.hub.close()
		}
		for m.subagentUI.viewer != nil {
			m.subagentUI.viewer.close()
		}
		if m.subagentUI.expireTimer != nil {
			m.subagentUI.expireTimer.Stop()
		}
	}
	m.subagentUI = &subagentUIState{manager: manager}
	if manager != nil {
		footer := m.statusLine
		manager.SetChanged(func() {
			m.wakeSpinner()
			if footer != nil {
				footer.Invalidate()
			}
			m.requestRender()
		})
	}
}
func (m *InteractiveMode) subagentsActive() bool {
	manager := m.subagentManager()
	if manager == nil || !manager.Settings().Enabled {
		return false
	}
	now := time.Now().UnixMilli()
	for _, r := range manager.Records() {
		if r.TopLevel() && (r.Active() || now-r.CompletedAt < 4000) {
			return true
		}
	}
	for _, w := range manager.Workflows() {
		if w.Active() {
			return true
		}
	}
	return false
}

func subagentCompact(n int64) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}
func subagentElapsed(r subagents.Record) string {
	end := r.CompletedAt
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	d := time.Duration(max(0, end-r.StartedAt)) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

func subagentIcon(r subagents.Record) string {
	theme := tui.ActiveTheme()
	symbols := tui.ActiveSymbols()
	switch r.Status {
	case "running":
		frames := symbols.ActivityFrames()
		if len(frames) == 0 {
			return ""
		}
		return theme.Fg("accent", frames[time.Now().UnixMilli()/100%int64(len(frames))])
	case "queued":
		return theme.Fg("muted", symbols.Symbol("status.queued"))
	case "completed":
		return theme.Fg("success", symbols.Symbol("status.check"))
	case "steered":
		return theme.Fg("warning", symbols.Symbol("status.check"))
	case "stopped":
		return theme.Fg("dim", symbols.Symbol("status.stopped"))
	}
	return theme.Fg("error", symbols.Symbol("status.cross"))
}
func subagentName(r subagents.Record) string {
	name := subagentIdentity(r)
	if r.Color != "" {
		return subagentBadge(name, r.Color)
	}
	return tui.ChalkBold(name)
}

func subagentIdentity(r subagents.Record) string {
	if r.Alias != "" {
		return r.Alias
	}
	if r.Handle != "" {
		return r.Handle
	}
	if r.DisplayName != "" {
		return r.DisplayName
	}
	if r.Type != "" {
		return r.Type
	}
	return r.ID
}

func subagentProjectLabel(r subagents.Record) string {
	name := hubSingleLine(subagentIdentity(r))
	description := hubSingleLine(r.Description)
	if description == "" || description == name {
		return name
	}
	return name + " · " + description
}

func (m *InteractiveMode) subagentRow(r subagents.Record) string {
	if role := m.subagentRoleSelector(r.Params.Role); role != "" {
		return role + " " + subagentName(r)
	}
	return subagentName(r)
}
func subagentStats(r subagents.Record, s subagents.Settings) string {
	var parts []string
	theme := tui.ActiveTheme()
	if s.ShowModel && r.ModelName != "" {
		parts = append(parts, r.ModelName, "thinking: "+r.Thinking)
	}
	turns := fmt.Sprintf("%d turns", r.Turns)
	if r.MaxTurns > 0 {
		turns = fmt.Sprintf("%d/%d turns", r.Turns, r.MaxTurns)
	}
	parts = append(parts, turns, fmt.Sprintf("%d tool uses", r.ToolUses))
	if r.Tokens > 0 {
		tokens := subagentCompact(r.Tokens) + " token"
		var signals []string
		if r.ContextWindow > 0 && r.ContextTokens > 0 {
			percent := float64(r.ContextTokens) * 100 / float64(r.ContextWindow)
			color := "dim"
			if percent >= 85 {
				color = "error"
			} else if percent >= 70 {
				color = "warning"
			}
			signals = append(signals, theme.Fg(color, fmt.Sprintf("%.0f%%", percent))+theme.GetFgAnsi("dim"))
		}
		if r.Compactions > 0 {
			signals = append(signals, fmt.Sprintf("%s%d", tui.ActiveSymbols().Symbol("agent.compact"), r.Compactions))
		}
		if len(signals) > 0 {
			tokens += " (" + strings.Join(signals, tui.ActiveSymbols().Symbol("sep.dot")) + ")"
		}
		parts = append(parts, tokens)
	}
	if s.ShowCost && r.Cost > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", r.Cost))
	}
	return strings.Join(append(parts, subagentElapsed(r)), tui.ActiveSymbols().Symbol("sep.dot"))
}
func clampAgentLine(s string, width int) string {
	return widthx.TruncateToWidth(s, max(1, width), tui.ActiveSymbols().Ellipsis(), false)
}

func (m *InteractiveMode) agentTreeRecords() ([]subagents.Record, subagents.Settings) {
	manager := m.subagentManager()
	if manager == nil {
		return nil, subagents.Settings{}
	}
	s := manager.Settings()
	if !s.Enabled || s.WidgetMode == "off" {
		m.armAgentTreeExpiry(time.Time{})
		return nil, s
	}
	records := manager.Records()
	rows := records[:0]
	nowMs := time.Now().UnixMilli()
	var nextExpiry time.Time
	for _, r := range records {
		if !r.TopLevel() || s.WidgetMode == "background" && !r.Background {
			continue
		}
		if finishedAt := agentTreeFinishedAt(r); finishedAt > 0 {
			expiry := time.UnixMilli(finishedAt + agentTreeFinishedTTL.Milliseconds())
			if nowMs >= expiry.UnixMilli() {
				continue
			}
			if nextExpiry.IsZero() || expiry.Before(nextExpiry) {
				nextExpiry = expiry
			}
		}
		rows = append(rows, r)
	}
	m.armAgentTreeExpiry(nextExpiry)
	return rows, s
}

// agentTreeFinishedAt is when a finished record's cleanup counts from:
// CompletedAt, or StartedAt when none was recorded.
func agentTreeFinishedAt(r subagents.Record) int64 {
	if r.Outcome() == subagents.OutcomeRunning {
		return 0
	}
	return max(r.CompletedAt, r.StartedAt)
}

// armAgentTreeExpiry keeps one owner-loop timer armed at the earliest pending
// cleanup; its callback only requests a frame, which re-runs the projection.
func (m *InteractiveMode) armAgentTreeExpiry(next time.Time) {
	ui := m.subagentUI
	if ui == nil {
		return
	}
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

func (m *InteractiveMode) subagentCounts() (total, working int) {
	rows, _ := m.agentTreeRecords()
	for _, r := range rows {
		if r.Status == "running" {
			working++
		}
	}
	return len(rows), working
}

func (m *InteractiveMode) agentTreeIndex(rows []subagents.Record) int {
	for i, r := range rows {
		if r.ID == m.subagentUI.treeSelected {
			return i
		}
	}
	return 0
}

func (m *InteractiveMode) agentRecordLines(r subagents.Record, s subagents.Settings, width int) []string {
	theme := tui.ActiveTheme()
	symbols := tui.SymbolsForWidth(width)
	separator := symbols.Symbol("sep.dot")
	lines := []string{theme.Fg("dim", symbols.Symbol("tree.branch")+" ") + subagentIcon(r) + " " + m.subagentRow(r) + "  " + theme.Fg("muted", r.Description) + theme.Fg("dim", separator+subagentStats(r, s))}
	if r.Status == "running" {
		activity := r.Activity
		if activity == "" {
			activity = "thinking" + symbols.Ellipsis()
		}
		lines = append(lines, theme.Fg("dim", symbols.Symbol("tree.vertical")+"    "+symbols.Symbol("tree.summaryHook")+"  "+activity))
		if thinking := subagentThinkingPreview(m.subagentManager(), r.ID); thinking != "" {
			lines = append(lines, theme.Fg("dim", symbols.Symbol("tree.vertical")+"       ")+subagentThinkingLine(thinking, max(1, width-10)))
		}
	}
	return lines
}

type nativeAgentTree struct{ m *InteractiveMode }

func (w *nativeAgentTree) Invalidate() {}
func (w *nativeAgentTree) Render(width int) []string {
	if w.m.editor == nil || w.m.subagentUI == nil {
		return nil
	}
	if w.m.editor.Text() != "" {
		w.m.subagentUI.treeSelected = ""
		return nil
	}
	if w.m.subagentUI.treeSelected == "" {
		return nil
	}
	workRows, s := w.m.workTreeRows()
	if len(workRows) == 0 {
		w.m.subagentUI.treeSelected = ""
		return nil
	}
	if len(workTreeRowsOfKind(workRows, workTreeJobRow)) > 0 {
		selected := w.m.workTreeIndex(workRows)
		w.m.subagentUI.treeSelected = workRows[selected].id
		return renderCombinedWorkTree(w.m, workRows, s, width)
	}

	rows := make([]subagents.Record, 0, len(workRows))
	for _, row := range workRows {
		rows = append(rows, row.agent)
	}
	budget := 10
	if w.m.tuiInst != nil {
		// Reserve the prompt, footer, transcript, header, hint, and overflow markers.
		budget = max(1, min(budget, w.m.tuiInst.Height()-10))
	}
	selected := w.m.agentTreeIndex(rows)
	w.m.subagentUI.treeSelected = rows[selected].ID
	groups := [][]string{w.m.agentRecordLines(rows[selected], s, width)}
	groups[0] = groups[0][:min(len(groups[0]), budget)]
	start, end, used := selected, selected+1, len(groups[0])
	for end < len(rows) {
		group := w.m.agentRecordLines(rows[end], s, width)
		if used+len(group) > budget {
			break
		}
		groups = append(groups, group)
		used += len(group)
		end++
	}
	for start > 0 {
		group := w.m.agentRecordLines(rows[start-1], s, width)
		if used+len(group) > budget {
			break
		}
		groups = append([][]string{group}, groups...)
		used += len(group)
		start--
	}
	theme := tui.ActiveTheme()
	lines := []string{theme.Fg("accent", tui.ActiveSymbols().Symbol("status.enabled")+" Agents")}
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
	below := len(rows) - end
	if below > 0 {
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
	lines = append(lines, theme.Fg("dim", tui.ActiveSymbols().Symbol("nav.arrowUp")+"/"+tui.ActiveSymbols().Symbol("nav.arrowDown")+" select"+tui.ActiveSymbols().Symbol("sep.dot")+"enter inspect"+tui.ActiveSymbols().Symbol("sep.dot")+"esc close"))
	for i := range lines {
		lines[i] = clampAgentLine(lines[i], width)
	}
	return lines
}

func (m *InteractiveMode) handleAgentKey(data string) bool {
	manager := m.subagentManager()
	agentsEnabled := manager != nil && manager.Settings().Enabled
	if agentsEnabled && tui.MatchesKeyID(data, "ctrl+b") && manager.Background("") {
		m.requestRender()
		return true
	}
	matches := func(action, fallback string) bool {
		if m.keybindings != nil {
			return m.keybindings.Matches(data, action)
		}
		return tui.MatchesKeyID(data, fallback)
	}
	if agentsEnabled && (matches("app.agents.hub", "alt+a") || matches("app.session.observe", "ctrl+s")) {
		m.toggleAgentHub()
		return true
	}
	if matches("app.jobs.hub", "alt+j") && m.backgroundTaskManager() != nil {
		m.toggleBackgroundJobHub()
		return true
	}
	if m.editor == nil || m.subagentUI == nil {
		return false
	}
	if m.editor.Text() != "" {
		m.subagentUI.lastLeftTap = time.Time{}
		m.subagentUI.treeSelected = ""
		return false
	}
	if m.subagentUI.treeSelected != "" {
		rows, _ := m.workTreeRows()
		if len(rows) == 0 {
			m.subagentUI.treeSelected = ""
		} else {
			index := m.workTreeIndex(rows)
			switch {
			case tui.MatchesKeyID(data, "escape"):
				m.subagentUI.treeSelected = ""
			case tui.MatchesKeyID(data, "up"):
				if index == 0 {
					m.subagentUI.treeSelected = ""
				} else {
					m.subagentUI.treeSelected = rows[index-1].id
				}
			case tui.MatchesKeyID(data, "down"):
				m.subagentUI.treeSelected = rows[min(index+1, len(rows)-1)].id
			case tui.MatchesKeyID(data, "enter"):
				row := rows[index]
				m.subagentUI.treeSelected = ""
				if row.kind == workTreeJobRow {
					m.toggleBackgroundJobHub()
				} else {
					m.openSubagentViewer(row.agent.ID, false, true)
				}
				return true
			default:
				m.subagentUI.treeSelected = ""
				if !tui.MatchesKeyID(data, "left") {
					m.requestRender()
					return false
				}
			}
			m.requestRender()
			if !tui.MatchesKeyID(data, "left") {
				return true
			}
		}
	}
	if tui.MatchesKeyID(data, "down") && !m.editor.AutocompleteOpen() {
		rows, _ := m.workTreeRows()
		if len(rows) > 0 {
			m.subagentUI.treeSelected = rows[0].id
			m.requestRender()
			return true
		}
	}
	if agentsEnabled && tui.MatchesKeyID(data, "left") && len(manager.Records()) > 0 {
		now := time.Now()
		if !m.subagentUI.lastLeftTap.IsZero() && now.Sub(m.subagentUI.lastLeftTap) <= 500*time.Millisecond {
			m.subagentUI.lastLeftTap = time.Time{}
			m.toggleAgentHub()
		} else {
			m.subagentUI.lastLeftTap = now
		}
		return true
	}
	m.subagentUI.lastLeftTap = time.Time{}
	return false
}

func (m *InteractiveMode) subagentsCommand(ctx context.Context, args string) error {
	manager := m.subagentManager()
	if manager == nil {
		return fmt.Errorf("subagents are unavailable")
	}
	args = strings.TrimSpace(args)
	switch args {
	case "", "on", "off":
		enabled := !manager.Settings().Enabled
		if args == "on" {
			enabled = true
		}
		if args == "off" {
			enabled = false
		}
		if err := manager.Update(map[string]any{"enabled": enabled}); err != nil {
			return err
		}
		m.showStatus("Subagents " + map[bool]string{true: "enabled", false: "disabled"}[enabled])
		m.requestRender()
		return nil
	case "hub":
		m.toggleAgentHub()
		return nil
	case "status":
		s := manager.Settings()
		m.showStatus(fmt.Sprintf("Subagents enabled=%t · %d background slots · %d agents", s.Enabled, s.MaxConcurrent, len(manager.Records())))
		return nil
	case "menu", "settings":
	default:
		return fmt.Errorf("usage: /subagents [on|off|status|menu|settings]")
	}
	for {
		options := []string{"Agent Hub", "Agent types", "Workflows", "Scheduled jobs", "Settings"}
		choice, ok := m.askSelector(ctx, "Agents", options)
		if args == "settings" {
			choice = "Settings"
			ok = true
		}
		if !ok {
			return nil
		}
		switch choice {
		case "Agent Hub":
			m.toggleAgentHub()
			return nil
		case "Workflows":
			var labels []string
			workflows := manager.Workflows()
			for _, w := range workflows {
				labels = append(labels, w.Meta.Name+" · "+w.Status+" · "+w.ID)
			}
			picked, ok := m.askSelector(ctx, "Workflows", labels)
			if ok {
				for i, label := range labels {
					if label == picked {
						m.openSubagentViewer(workflows[i].ID, true)
						return nil
					}
				}
			}
		case "Scheduled jobs":
			jobs := manager.Jobs()
			var labels []string
			for _, j := range jobs {
				if !j.Cancelled {
					labels = append(labels, j.ID+" · "+j.Schedule+" · "+j.Params.Description)
				}
			}
			picked, ok := m.askSelector(ctx, "Scheduled jobs (select to cancel)", labels)
			if ok {
				if err := manager.CancelJob(strings.Split(picked, " · ")[0]); err != nil {
					return err
				}
			}
		case "Agent types":
			configs := manager.Configs()
			var labels []string
			for _, c := range configs {
				labels = append(labels, c.Name+" · "+c.Source+" · "+c.Description)
			}
			labels = append(labels, "Create agent")
			picked, ok := m.askSelector(ctx, "Agent types", labels)
			if !ok {
				continue
			}
			if picked == "Create agent" {
				name, ok := m.askEditor(ctx, "Agent name", "")
				if !ok {
					continue
				}
				path := filepath.Join(m.opts.CWD, ".pi", "agents", name+".md")
				body := "---\nname: " + name + "\ndescription: Custom agent\n---\nYou are a helpful specialist."
				if _, err := subagents.ParseConfig(path, []byte(body)); err != nil {
					return err
				}
				if _, err := os.Stat(path); err == nil {
					return fmt.Errorf("agent file already exists")
				}
				edited, ok := m.askEditor(ctx, "Create agent", body)
				if !ok {
					continue
				}
				if _, err := subagents.ParseConfig(path, []byte(edited)); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return err
				}
				if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
					return err
				}
				if err := manager.Update(map[string]any{}); err != nil {
					return err
				}
			} else {
				for i, label := range labels[:len(labels)-1] {
					if picked != label {
						continue
					}
					c := configs[i]
					if c.Source == "package" {
						action, ok := m.askSelector(ctx, c.Name+" · installed package (read-only)", []string{"View", "Eject to project", "Disable for project"})
						if !ok {
							continue
						}
						if action == "View" {
							m.showStatus(c.Description + " · " + c.SourcePath + "\n" + c.SystemPrompt)
						} else {
							path, err := manager.EjectConfig(c, action == "Disable for project")
							if err != nil {
								return err
							}
							m.showStatus("Project override saved: " + path)
						}
						continue
					}
					if c.SourcePath == "" {
						m.showStatus(c.Description + " · define .pi/agents/" + c.Name + ".md to override")
						continue
					}
					b, err := os.ReadFile(c.SourcePath)
					if err != nil {
						return err
					}
					edited, ok := m.askEditor(ctx, c.Name, string(b))
					if !ok {
						continue
					}
					if _, err := subagents.ParseConfig(c.SourcePath, []byte(edited)); err != nil {
						return err
					}
					if err := os.WriteFile(c.SourcePath, []byte(edited), 0600); err != nil {
						return err
					}
					if err := manager.Update(map[string]any{}); err != nil {
						return err
					}
				}
			}
		case "Settings":
			if err := m.subagentSettings(ctx, manager); err != nil {
				return err
			}
			if args == "settings" {
				return nil
			}
		}
	}
}
func (m *InteractiveMode) subagentSettings(ctx context.Context, manager *subagents.Manager) error {
	selectedID := ""
	for {
		settings := manager.Settings()
		b, _ := json.Marshal(settings)
		var raw map[string]any
		_ = json.Unmarshal(b, &raw)
		specs := []struct {
			id, label, description string
			values                 []string
		}{
			{"enabled", "Enabled", "Built-in subagents. Turning off stops and drains active agents.", nil},
			{"maxConcurrent", "Max concurrency", "Max concurrent background agents (Enter to type)", nil},
			{"maxConcurrentForeground", "Max foreground concurrency", "Max concurrent foreground agents (0 = unlimited, Enter to type)", nil},
			{"defaultMaxTurns", "Default max turns", "Default turns before wrap-up (0 = unlimited, Enter to type)", nil},
			{"graceTurns", "Grace turns", "Grace turns after wrap-up steer (Enter to type)", nil},
			{"maxSubagentDepth", "Nested depth", "Hard cap on nested delegation; main is 0 (Enter to type)", nil},
			{"defaultJoinMode", "Join mode", "smart = batch siblings while parent is idle; group = always batch (up to 30s)", []string{"smart", "group"}},
			{"backgroundByDefault", "Background by default", "A new_subagent call that omits run_in_background runs detached", nil},
			{"schedulingEnabled", "Scheduling", "Schedule agents using cron, intervals, or one-shot timestamps", nil},
			{"workflowsEnabled", "Workflows", "Deterministic scripted workflow orchestration", nil},
			{"packageAgents", "Package agents", "Load agents declared by installed packages; local agents override them", nil},
			{"packageWorkflows", "Package workflows", "Load workflows declared by installed packages", nil},
			{"strictAgentFiles", "Strict agent files", "Refuse activation when a local agent file is invalid", nil},
			{"agentMentions", "Agent mentions", "direct = start immediately without an orchestration model call; off = file mentions only", []string{"direct", "off"}},
			{"rememberAgents", "Remember agents", "Keep completed agents addressable across session reloads", nil},
			{"widgetMode", "Widget", "Which agents the tree below the status line lists", []string{"background", "all", "off"}},
			{"toolDescriptionMode", "Tool description", "Compact by default; full or project-authored descriptions are opt-in", []string{"full", "compact", "custom"}},
			{"outputTranscript", "Output transcript", "Write streaming JSONL .output files", nil},
			{"worktreeIsolation", "Worktree isolation", "Allow temporary git worktrees for parallel edits", nil},
			{"reportUsage", "Report usage", "Include subagent token usage in tool results", nil},
			{"showCost", "Show cost", "Show estimated cost in agent displays", nil},
			{"showModel", "Show model", "Show model and thinking level in agent displays", nil},
			{"fallbackSubagent", "Fallback agent", "Agent used when a type is unknown, disabled, or ambiguous", nil},
		}
		var items []tui.SettingItem
		for _, spec := range specs {
			value := fmt.Sprint(raw[spec.id])
			values := spec.values
			if v, ok := raw[spec.id].(bool); ok {
				value = map[bool]string{true: "on", false: "off"}[v]
				values = []string{"on", "off"}
			}
			if spec.id == "packageAgents" || spec.id == "packageWorkflows" {
				value = "on"
				if b, ok := raw[spec.id].(bool); ok && !b {
					value = "off"
				}
				values = []string{"on", "off"}
			}
			if spec.id == "fallbackSubagent" {
				for _, c := range manager.Configs() {
					if c.Enabled == nil || *c.Enabled {
						values = append(values, c.Name)
					}
				}
				values = append(values, "none")
			}
			if len(values) == 0 {
				values = []string{value}
			}
			items = append(items, tui.SettingItem{ID: spec.id, Label: spec.label, Description: spec.description, CurrentValue: value, Values: values})
		}
		done := false
		id, newValue := "", ""
		list := tui.NewSettingsList(items, 12, tui.GetSettingsListTheme(), func(key, value string) { id, newValue = key, value; done = true }, func() { done = true })
		if selectedID != "" {
			list.SelectItem(selectedID)
		}
		component := tui.NewContainer(tui.NewPaddedText("Subagent settings", 0, 0, nil), tui.NewSpacer(1), list)
		m.runEditorSlotComponent(component, list.HandleInput, func() bool { return done })
		if id == "" {
			return nil
		}
		selectedID = id
		var next any = newValue
		if old, ok := raw[id].(float64); ok {
			answer, accepted := m.askEditor(ctx, id+" (0 = unlimited where supported)", strconv.Itoa(int(old)))
			if !accepted {
				continue
			}
			n, err := strconv.Atoi(strings.TrimSpace(answer))
			if err != nil {
				m.showWarning("Enter an integer")
				continue
			}
			next = n
		} else if _, ok := raw[id].(bool); ok {
			next = newValue == "on"
		} else if id == "packageAgents" || id == "packageWorkflows" {
			next = newValue == "on"
		}
		if err := manager.Update(map[string]any{id: next}); err != nil {
			m.showWarning(err.Error())
		}
	}
}

type subagentViewer struct {
	focusSession    bool
	anchorMessage   int
	seekAnchor      bool
	lastLeftTap     time.Time
	m               *InteractiveMode
	manager         *subagents.Manager
	id              string
	workflow        bool
	handle          *tui.OverlayHandle
	scroll          int
	follow          bool
	expanded        bool
	confirmStop     bool
	composer        *tui.Editor
	maxScroll       int
	viewport        int
	transcript      *subagentTranscriptView
	document        *subagentTranscriptDocument
	layoutRoot      tui.Component
	scrollView      *tui.ScrollView
	messageRows     map[int]int
	layoutFrame     *tui.LayoutFrame
	selectedAgent   int
	showWorkflowLog bool
	previous        *subagentViewer
}

func (v *subagentViewer) Invalidate()                 {}
func (v *subagentViewer) SetFocused(bool)             {}
func (v *subagentViewer) CapturesViewportInput() bool { return true }
func (v *subagentViewer) close() {
	if v.handle != nil {
		v.handle.Hide()
	}
	if v.transcript != nil {
		v.transcript.dispose()
		v.transcript = nil
	}
	if v.scrollView != nil {
		v.scrollView.Dispose()
		v.scrollView = nil
	}
	if v.m.subagentUI != nil {
		v.m.subagentUI.viewer = v.previous
	}
	v.m.requestRender()
}
func (m *InteractiveMode) openSubagentViewer(id string, workflow bool, focus ...bool) {
	manager := m.subagentManager()
	if manager == nil || m.tuiInst == nil {
		return
	}
	if m.subagentUI != nil {
		m.subagentUI.treeSelected = ""
	}
	v := &subagentViewer{m: m, manager: manager, id: id, workflow: workflow, follow: true}
	if len(focus) > 0 && focus[0] {
		v.focusSession = true
	}
	if !workflow {
		v.composer = m.editor
	}
	if m.subagentUI != nil {
		v.previous = m.subagentUI.viewer
	}
	options := tui.OverlaySpec{Width: &tui.OverlayValue{Value: 100, Percent: true}, MaxHeight: &tui.OverlayValue{Value: 100, Percent: true}, Margin: tui.OverlayMarginAll(0)}.Options()
	options.Fullscreen = m.altScreen != nil
	if workflow {
		options = tui.OverlaySpec{Width: &tui.OverlayValue{Value: 90, Percent: true}, MaxHeight: &tui.OverlayValue{Value: 90, Percent: true}, Anchor: "center"}.Options()
	}
	v.handle = m.tuiInst.ShowOverlay(v, options)
	if m.subagentUI != nil {
		m.subagentUI.viewer = v
	}
	m.requestRender()
}

// renderHeight fills the viewport; the upstream transcript inspector is a
// terminal-sized screen rather than a centered modal.
func (v *subagentViewer) renderHeight() int {
	return max(8, v.m.tuiInst.Height())
}

func (v *subagentViewer) transcriptView() *subagentTranscriptView {
	if v.transcript == nil {
		v.transcript = newSubagentTranscriptView(v.m, v.expanded)
	}
	return v.transcript
}

type subagentFooterComponent struct {
	footer *FooterComponent
	viewer *subagentViewer
}

func (c *subagentFooterComponent) Render(width int) []string {
	record, ok := c.viewer.manager.FindTranscript(c.viewer.id)
	if !ok {
		return c.footer.Render(width)
	}
	return c.footer.renderProjectLabel(width, subagentProjectLabel(record))
}

func (c *subagentFooterComponent) Invalidate() { c.footer.Invalidate() }
func (c *subagentFooterComponent) IsDirty() bool {
	return c.footer.IsDirty()
}
func (c *subagentFooterComponent) NeedsRedraw() bool { return c.footer.NeedsRedraw() }

// subagentTranscriptDocument is the scroll document behind the focused child
// view. It deliberately has no inspector chrome: the main screen's layout owns
// all spacing, the editor, widgets, and status rows.
type subagentTranscriptDocument struct {
	tui.BaseComponent
	viewer   *subagentViewer
	revision uint64
}

func (d *subagentTranscriptDocument) IsDirty() bool {
	if d.BaseComponent.IsDirty() {
		return true
	}
	return d.viewer.manager.TranscriptRevision(d.viewer.id) != d.revision
}

func (d *subagentTranscriptDocument) NeedsRedraw() bool {
	redraw := d.BaseComponent.NeedsRedraw()
	revision := d.viewer.manager.TranscriptRevision(d.viewer.id)
	if revision != d.revision {
		d.revision = revision
		redraw = true
	}
	return redraw
}

func (d *subagentTranscriptDocument) Render(width int) []string {
	v := d.viewer
	messages, err := v.manager.Transcript(v.id)
	if err != nil {
		v.messageRows = map[int]int{}
		return []string{tui.ActiveTheme().Fg("dim", tui.SanitizeDisplayLine(err.Error()))}
	}
	view := v.transcriptView()
	view.sync(messages, v.expanded)
	if v.seekAnchor {
		v.messageRows = view.messageRowMap(width)
	}
	return view.container.Render(width)
}

func (m *InteractiveMode) newSubagentComposer() *tui.Editor {
	paddingX := m.opts.Settings.GetEditorPaddingX()
	autocompleteMaxVisible := m.opts.Settings.GetAutocompleteMaxVisible()
	return NewEditorWithOptions(CustomEditorOptions{UI: m.tuiInst, PaddingX: &paddingX, AutocompleteMaxVisible: &autocompleteMaxVisible, EmbedWorkingStatus: true})
}

func subagentLayoutContainer(component *tui.Container) tui.Component {
	if component != nil {
		return component
	}
	return tui.NewContainer()
}

func (v *subagentViewer) mainScreenLayout() tui.Component {
	if v.layoutRoot != nil {
		return v.layoutRoot
	}
	v.document = &subagentTranscriptDocument{viewer: v}
	var editorComponent tui.Component
	if v.m.editorContainer != nil {
		editorComponent = v.m.editorContainer
	} else {
		host := tui.NewContainer()
		if v.composer != nil {
			host.Add(v.composer)
		}
		editorComponent = host
	}
	v.m.ensureLoadedResourcesContainer()
	documentChildren := []tui.Component{}
	if v.m.startupHeaderPending || v.m.extHeader != nil {
		documentChildren = append(documentChildren, v.m.headerContainer())
	}
	documentChildren = append(documentChildren, v.m.loadedResourcesContainer, v.document)
	document := tui.NewContainer(documentChildren...)
	footerChildren := []tui.Component{}
	if v.m.extFooter != nil {
		footerChildren = append(footerChildren, v.m.extFooter)
	}
	if v.m.statusLine != nil {
		footerChildren = append(footerChildren, &subagentFooterComponent{footer: v.m.statusLine, viewer: v})
	}
	footerChildren = append(footerChildren, &nativeAgentTree{m: v.m})
	viewport := CreateChatViewport(ChatViewportOptions{
		Document:            document,
		PendingMessages:     subagentLayoutContainer(v.m.pendingMessagesContainer),
		Status:              subagentLayoutContainer(v.m.statusContainer),
		WidgetsAbove:        subagentLayoutContainer(v.m.widgetContainer),
		Editor:              editorComponent,
		WidgetsBelow:        subagentLayoutContainer(v.m.widgetContainerBelow),
		Footer:              tui.NewContainer(footerChildren...),
		InfoWidgets:         v.m.ensureInfoWidgets(),
		Scrollbar:           (&SettingsManager{merged: v.m.opts.Settings}).GetFullscreenScrollbar(),
		ScrollbarTrackStyle: themedScrollbarTrackStyle,
		ScrollbarThumbStyle: themedScrollbarThumbStyle,
	})
	v.m.bindInfoWidgetControl()
	v.scrollView = viewport.Transcript
	v.layoutRoot = viewport.Root
	return v.layoutRoot
}

// Render puts the child transcript in the main screen's transcript viewport
// and keeps the main screen's dock shape: no inspector title, rules, keyhint
// rows, or separate status chrome.
func (v *subagentViewer) Render(width int) []string {
	if v.workflow {
		return v.renderWorkflowInspector(width)
	}
	width = max(1, width)
	height := v.renderHeight()
	root := v.mainScreenLayout()
	if v.seekAnchor && v.scrollView != nil {
		v.document.Render(v.scrollView.GetContentWidth(width))
		if row, ok := v.messageRows[v.anchorMessage]; ok {
			v.scrollView.ScrollTo(row, tui.ScrollViewScrollToOptions{DisableFollow: true})
		}
		v.seekAnchor = false
	}
	frame := tui.RenderLayoutFrame(root, width, height, v.m.requestRender)
	v.layoutFrame = &frame
	return frame.Lines
}

func (v *subagentViewer) submitComposer() {
	message := strings.TrimSpace(v.composer.Text())
	if message == "" {
		return
	}
	var err error
	if v.focusSession {
		err = v.manager.PromptObserved(v.id, message)
	} else {
		err = v.manager.SteerObserved(v.id, message)
	}
	if err != nil {
		v.m.showWarning(err.Error())
		return
	}
	v.composer.Clear()
	if v.scrollView != nil {
		v.scrollView.ScrollToEnd()
	}
}

func (v *subagentViewer) scrollToPrompt(direction int) {
	if v.layoutFrame == nil || v.scrollView == nil {
		return
	}
	box := tui.GetScrollViewBox(*v.layoutFrame, v.scrollView)
	if box == nil {
		return
	}
	for row := v.scrollView.ScrollTop() + direction; row >= 0 && row < len(box.ScrollContentLines); row += direction {
		if strings.HasPrefix(box.ScrollContentLines[row], "\x1b]133;A") {
			v.scrollView.ScrollTo(row)
			return
		}
	}
}

func (v *subagentViewer) handleViewportKey(data string) bool {
	if v.scrollView == nil {
		return false
	}
	keys := tui.GetKeybindings()
	viewportHeight := max(1, v.scrollView.ViewportHeight())
	match := func(action tui.TUIKeybinding, fallback string) bool {
		return tui.ActionMatches(keys, data, action, fallback)
	}
	switch {
	case match(tui.KBAltScreenPageUp, "pageUp"):
		v.scrollView.ScrollBy(-max(1, viewportHeight-4))
	case match(tui.KBAltScreenPageDown, "pageDown"):
		v.scrollView.ScrollBy(max(1, viewportHeight-4))
	case match(tui.KBAltScreenHalfPageUp, ""):
		v.scrollView.ScrollBy(-max(1, viewportHeight/2))
	case match(tui.KBAltScreenHalfPageDown, ""):
		v.scrollView.ScrollBy(max(1, viewportHeight/2))
	case match(tui.KBAltScreenLineUp, ""):
		v.scrollView.ScrollBy(-1)
	case match(tui.KBAltScreenLineDown, ""):
		v.scrollView.ScrollBy(1)
	case match(tui.KBAltScreenPreviousPrompt, "ctrl+up"):
		v.scrollToPrompt(-1)
	case match(tui.KBAltScreenNextPrompt, "ctrl+down"):
		v.scrollToPrompt(1)
	case match(tui.KBAltScreenTop, "ctrl+home"):
		v.scrollView.ScrollToStart()
	case match(tui.KBAltScreenBottom, "ctrl+end"):
		v.scrollView.ScrollToEnd()
	default:
		return false
	}
	v.m.requestRender()
	return true
}

func (v *subagentViewer) handleWorkflowInput(data string) {
	if v.composer != nil {
		if tui.MatchesKeyID(data, "escape") {
			v.composer = nil
		} else if tui.MatchesKeyID(data, "enter") {
			message := strings.TrimSpace(v.composer.Text())
			if message != "" {
				if err := v.manager.SteerObserved(v.id, message); err != nil {
					v.m.showWarning(err.Error())
				} else {
					v.composer.SetText("")
				}
			}
		} else {
			v.composer.HandleInput(data)
		}
		v.m.requestRender()
		return
	}
	if v.handleWorkflowInspector(data) {
		return
	}
	switch {
	case tui.MatchesKeyID(data, "escape"):
		if v.confirmStop {
			v.confirmStop = false
		} else {
			v.close()
		}
	case tui.MatchesKeyID(data, "up"), data == "k":
		v.follow = false
		v.scroll = max(0, v.scroll-1)
	case tui.MatchesKeyID(data, "pageUp"):
		v.follow = false
		v.scroll = max(0, v.scroll-max(1, v.viewport))
	case tui.MatchesKeyID(data, "down"), data == "j":
		v.follow = false
		v.scroll++
	case tui.MatchesKeyID(data, "pageDown"):
		v.follow = false
		v.scroll += max(1, v.viewport)
	case tui.MatchesKeyID(data, "end"), tui.MatchesKeyID(data, "ctrl+end"), data == "G":
		v.follow = true
	case tui.MatchesKeyID(data, "home"), data == "g":
		v.follow = false
		v.scroll = 0
	case data == "x":
		if v.confirmStop {
			_ = v.manager.StopWorkflow(v.id)
			v.confirmStop = false
		} else {
			v.confirmStop = true
		}
	case data == "b":
		v.manager.Background(v.id)
	case tui.MatchesKeyID(data, "ctrl+o"):
		v.expanded = !v.expanded
	case tui.MatchesKeyID(data, "enter"):
		if r, ok := v.manager.Observe(v.id); ok && r.Active() {
			v.composer = v.m.newSubagentComposer()
		}
	}
	v.m.requestRender()
}

func (v *subagentViewer) HandleInput(data string) {
	if v.workflow {
		v.handleWorkflowInput(data)
		return
	}
	if tui.MatchesKeyID(data, "alt+a") || tui.MatchesKeyID(data, "ctrl+s") {
		v.close()
		v.m.toggleAgentHub()
		return
	}
	if tui.MatchesKeyID(data, "ctrl+o") {
		v.expanded = !v.expanded
		if v.document != nil {
			v.document.Invalidate()
		}
		v.m.requestRender()
		return
	}
	if v.handleViewportKey(data) {
		return
	}
	if v.composer == nil {
		if tui.MatchesKeyID(data, "escape") {
			v.close()
		}
		v.m.requestRender()
		return
	}
	if tui.MatchesKeyID(data, "escape") {
		if v.composer.AutocompleteOpen() {
			v.composer.AutocompleteCancel()
		} else if strings.TrimSpace(v.composer.Text()) != "" {
			v.composer.SetText("")
		} else {
			v.close()
		}
		v.m.requestRender()
		return
	}
	if v.composer.Text() == "" && tui.MatchesKeyID(data, "left") {
		now := time.Now()
		if !v.lastLeftTap.IsZero() && now.Sub(v.lastLeftTap) < 500*time.Millisecond {
			v.close()
			return
		}
		v.lastLeftTap = now
		v.m.requestRender()
		return
	}
	v.lastLeftTap = time.Time{}
	if tui.ActionMatches(tui.GetKeybindings(), data, tui.KBInputSubmit, "enter") {
		if v.composer.AutocompleteOpen() {
			v.composer.AcceptAutocomplete(func(submit bool) {
				if submit {
					v.submitComposer()
				}
				v.m.requestRender()
			})
			return
		}
		v.submitComposer()
		v.m.requestRender()
		return
	}
	v.composer.HandleInput(data)
	v.m.requestRender()
}
func (v *subagentViewer) HandleMouse(event tui.TuiMouseEvent) *tui.TuiMouseDispatchResult {
	if event.Type == tui.MouseWheel {
		if v.workflow {
			v.follow = false
			v.scroll = max(0, v.scroll+event.WheelDelta*3)
		} else if v.scrollView != nil {
			v.scrollView.ScrollBy(event.WheelDelta * 3)
		}
		v.m.requestRender()
	}
	render := true
	return &tui.TuiMouseDispatchResult{TuiMouseEventResult: tui.TuiMouseEventResult{Handled: true, Render: &render}}
}

func (m *InteractiveMode) handleAgentMention(prompt string) bool {
	manager := m.subagentManager()
	if manager == nil || !manager.Settings().Enabled || manager.Settings().AgentMentions == "off" || !strings.HasPrefix(prompt, "@") {
		return false
	}
	parts := strings.SplitN(prompt, " ", 2)
	if len(parts) != 2 {
		return false
	}
	handle := strings.TrimPrefix(parts[0], "@")
	if strings.EqualFold(handle, "main") {
		return false
	}
	if _, ok := manager.Find(handle); ok {
		err := manager.Mention(handle, parts[1])
		if err != nil {
			m.showWarning(err.Error())
		} else {
			m.showStatus("Sent to @" + handle)
		}
		return true
	}
	for _, c := range manager.Configs() {
		if strings.EqualFold(c.Name, handle) {
			err := manager.Mention(handle, parts[1])
			if err != nil {
				m.showWarning(err.Error())
			}
			return true
		}
	}
	return false
}

// WithSubagentRenderers keeps delegation calls to one descriptive line. The
// agent tree and Hub own progress, results, and session navigation.
func WithSubagentRenderers(def extension.ToolDefinition) extension.ToolDefinition {
	if def.Name == "new_subagent" {
		def.RenderShell = extension.ToolRenderShellDefault
		def.RenderCall = subagentRenderCall
		def.RenderResult = subagentRenderResult
	}
	if def.Name == "get_subagent_result" {
		def.RenderShell = extension.ToolRenderShellDefault
		def.RenderCall = subagentResultRenderCall
		def.RenderResult = subagentResultRenderResult
	}
	return def
}
func subagentRenderCall(args json.RawMessage, _ extension.Theme, _ extension.ToolRenderContext) extension.Component {
	var p subagents.Params
	_ = json.Unmarshal(args, &p)
	label := strings.TrimSpace(hubSingleLine(p.Name))
	if label == "" {
		label = "New Subagent"
	}
	text := tui.ChalkBold(label)
	if description := hubSingleLine(p.Description); description != "" {
		text += "  " + tui.ActiveTheme().Fg("muted", description)
	}
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		return []string{clampAgentLine(text, width)}
	}}
}
func subagentRenderResult(_ extension.AgentToolResult, _ extension.ToolRenderResultOptions, _ extension.Theme, _ extension.ToolRenderContext) extension.Component {
	// A non-nil, empty component suppresses the generic result fallback.
	return linesComponent{render: func(int) []string { return nil }}
}

func subagentResultRenderCall(args json.RawMessage, _ extension.Theme, _ extension.ToolRenderContext) extension.Component {
	id, _ := stringArg(args, "agent_id")
	text := tui.ChalkBold("Get Agent Result")
	if id = hubSingleLine(id); id != "" {
		text += "  " + tui.ActiveTheme().Fg("muted", id)
	}
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		return []string{clampAgentLine(text, width)}
	}}
}

const subagentResultPreviewLines = 4

// Folding is visual only; the model always receives the complete text.
func subagentResultRenderResult(result extension.AgentToolResult, options extension.ToolRenderResultOptions, _ extension.Theme, context extension.ToolRenderContext) extension.Component {
	value := renderResultValue(result)
	id, outcome := subagentResultIdentity(value.Details)
	icon, color := "\u2026", "dim"
	switch {
	case context.IsError || outcome == subagents.OutcomeFailed || outcome == subagents.OutcomeCanceled || outcome == subagents.OutcomeExhausted:
		icon, color = "\u2717", "error"
	case outcome == subagents.OutcomeCompleted:
		icon, color = "\u2713", "success"
	}
	theme := tui.ActiveTheme()
	header := theme.Fg(color, icon+" ") + tui.ChalkBold("Get Agent Result")
	if id != "" {
		header += "  " + theme.Fg("muted", id)
	}
	text := value.Text()
	// Text, expansion and theme are fixed for this component; only width varies.
	cachedWidth, cached := -1, []string(nil)
	return linesComponent{render: func(width int) []string {
		if width <= 0 {
			return nil
		}
		if width == cachedWidth {
			return cached
		}
		lines := []string{clampAgentLine(header, width)}
		if text == "" {
			return append(lines, clampAgentLine(theme.Fg("dim", "  \u23bf (empty)"), width))
		}
		var body []string
		for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
			body = append(body, widthx.WrapTextWithAnsi(line, max(1, width-4))...)
		}
		hidden := 0
		if !options.Expanded && len(body) > subagentResultPreviewLines {
			hidden = len(body) - subagentResultPreviewLines
			body = body[:subagentResultPreviewLines]
		}
		for _, line := range body {
			lines = append(lines, clampAgentLine(theme.Fg("dim", "  \u23bf ")+line, width))
		}
		if hidden > 0 {
			lines = append(lines, clampAgentLine(theme.Fg("dim", fmt.Sprintf("    \u2026 %d more lines (ctrl+o to expand)", hidden)), width))
		}
		cached, cachedWidth = lines, width
		return cached
	}}
}

// subagentResultIdentity reads the canonical id and outcome out of the
// details a result request returns: an OutcomeEnvelope for an agent, a
// workflow snapshot, or their decoded forms after a reload.
func subagentResultIdentity(details any) (string, subagents.Outcome) {
	switch d := detailsObject(details).(type) {
	case subagents.OutcomeEnvelope:
		return d.AgentID, d.Outcome
	case *subagents.OutcomeEnvelope:
		if d != nil {
			return d.AgentID, d.Outcome
		}
	case subagents.Workflow:
		if d.Active() {
			return d.ID, subagents.OutcomeRunning
		}
		if d.Status == "completed" {
			return d.ID, subagents.OutcomeCompleted
		}
		return d.ID, subagents.OutcomeFailed
	case map[string]any:
		if id, _ := d["agentId"].(string); id != "" {
			return id, subagents.Outcome(fmt.Sprint(d["outcome"]))
		}
		if id, _ := d["id"].(string); id != "" {
			switch status, _ := d["status"].(string); status {
			case "running", "paused":
				return id, subagents.OutcomeRunning
			case "completed":
				return id, subagents.OutcomeCompleted
			}
			return id, subagents.OutcomeFailed
		}
	}
	return "", ""
}
