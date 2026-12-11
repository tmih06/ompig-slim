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

var subagentSpinners = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func subagentIcon(r subagents.Record) string {
	theme := tui.ActiveTheme()
	switch r.Status {
	case "running":
		return theme.Fg("accent", subagentSpinners[time.Now().UnixMilli()/100%10])
	case "queued":
		return theme.Fg("muted", "◦")
	case "completed":
		return theme.Fg("success", "✓")
	case "steered":
		return theme.Fg("warning", "✓")
	case "stopped":
		return theme.Fg("dim", "■")
	}
	return theme.Fg("error", "✗")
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
			signals = append(signals, fmt.Sprintf("⇊%d", r.Compactions))
		}
		if len(signals) > 0 {
			tokens += " (" + strings.Join(signals, " · ") + ")"
		}
		parts = append(parts, tokens)
	}
	if s.ShowCost && r.Cost > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", r.Cost))
	}
	return strings.Join(append(parts, subagentElapsed(r)), " · ")
}
func clampAgentLine(s string, width int) string {
	return widthx.TruncateToWidth(s, max(1, width), "…", false)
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
	lines := []string{theme.Fg("dim", "├─ ") + subagentIcon(r) + " " + m.subagentRow(r) + "  " + theme.Fg("muted", r.Description) + theme.Fg("dim", " · "+subagentStats(r, s))}
	if r.Status == "running" {
		activity := r.Activity
		if activity == "" {
			activity = "thinking…"
		}
		lines = append(lines, theme.Fg("dim", "│    ⎿  "+activity))
		if thinking := subagentThinkingPreview(m.subagentManager(), r.ID); thinking != "" {
			lines = append(lines, theme.Fg("dim", "│       ")+subagentThinkingLine(thinking, max(1, width-10)))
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
	rows, s := w.m.agentTreeRecords()
	if len(rows) == 0 {
		w.m.subagentUI.treeSelected = ""
		return nil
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
	lines := []string{theme.Fg("accent", "● Agents")}
	if start > 0 {
		lines = append(lines, theme.Fg("dim", fmt.Sprintf("├─ … %d above", start)))
	}
	for i, group := range groups {
		for j, line := range group {
			prefix := "  "
			if start+i == selected && j == 0 {
				prefix = theme.Fg("accent", "›") + " "
			}
			lines = append(lines, prefix+line)
		}
	}
	below := len(rows) - end
	if below > 0 {
		lines = append(lines, theme.Fg("dim", fmt.Sprintf("└─ … %d below", below)))
	} else {
		for i := len(lines) - 1; i > 0; i-- {
			if strings.Contains(lines[i], "├─") {
				lines[i] = strings.Replace(lines[i], "├─", "└─", 1)
				for tail := i + 1; tail < len(lines); tail++ {
					if strings.Contains(widthx.StripTerminalSequences(lines[tail]), "│") {
						lines[tail] = strings.Replace(lines[tail], "│", " ", 1)
					}
				}
				break
			}
		}
	}
	lines = append(lines, theme.Fg("dim", "↑/↓ select · enter inspect · esc close"))
	for i := range lines {
		lines[i] = clampAgentLine(lines[i], width)
	}
	return lines
}

func (m *InteractiveMode) handleAgentKey(data string) bool {
	manager := m.subagentManager()
	if manager == nil || !manager.Settings().Enabled {
		return false
	}
	if tui.MatchesKeyID(data, "ctrl+b") && manager.Background("") {
		m.requestRender()
		return true
	}
	matches := func(action, fallback string) bool {
		if m.keybindings != nil {
			return m.keybindings.Matches(data, action)
		}
		return tui.MatchesKeyID(data, fallback)
	}
	if matches("app.agents.hub", "alt+a") || matches("app.session.observe", "ctrl+s") {
		m.toggleAgentHub()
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
		rows, _ := m.agentTreeRecords()
		if len(rows) == 0 {
			m.subagentUI.treeSelected = ""
		} else {
			index := m.agentTreeIndex(rows)
			switch {
			case tui.MatchesKeyID(data, "escape"):
				m.subagentUI.treeSelected = ""
			case tui.MatchesKeyID(data, "up"):
				if index == 0 {
					m.subagentUI.treeSelected = ""
				} else {
					m.subagentUI.treeSelected = rows[index-1].ID
				}
			case tui.MatchesKeyID(data, "down"):
				m.subagentUI.treeSelected = rows[min(index+1, len(rows)-1)].ID
			case tui.MatchesKeyID(data, "enter"):
				m.subagentUI.treeSelected = ""
				m.openSubagentViewer(rows[index].ID, false, true)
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
		rows, _ := m.agentTreeRecords()
		if len(rows) > 0 {
			m.subagentUI.treeSelected = rows[0].ID
			m.requestRender()
			return true
		}
	}
	if tui.MatchesKeyID(data, "left") && len(manager.Records()) > 0 {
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
			{"backgroundByDefault", "Background by default", "An Agent call that doesn't say runs detached", nil},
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
	notice          string
	composer        *tui.Editor
	maxScroll       int
	viewport        int
	transcript      *subagentTranscriptView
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
		v.composer = tui.NewEditor()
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

func subagentViewerStatusColor(status string) string {
	switch status {
	case "running":
		return "success"
	case "queued", "idle":
		return "accent"
	case "completed", "steered":
		return "muted"
	case "stopped", "aborted":
		return "error"
	}
	return "muted"
}

func (v *subagentViewer) transcriptPlaceholder(record subagents.Record, ok bool, err error, count int) string {
	if err != nil {
		return err.Error()
	}
	if count > 0 {
		return ""
	}
	if ok && record.SessionFile == "" {
		return "No transcript recorded for this agent."
	}
	return "No messages yet."
}

// Render mirrors upstream Agent Hub's transcript chrome: one terminal-filling
// card, rules around the header and footer, the same transcript components as
// the root conversation, the composer in the editor frame, stats, key hints,
// and a scrollbar in the final column when the transcript overflows.
func (v *subagentViewer) Render(width int) []string {
	if v.workflow {
		return v.renderWorkflowInspector(width)
	}
	height := v.renderHeight()
	theme := tui.ActiveTheme()
	width = max(1, width)
	contentWidth := max(1, width-1)
	chromeWidth := max(1, width-2)
	chrome := func(line string) string {
		return " " + widthx.TruncateToWidth(line, max(0, width-1), "", false)
	}

	record, ok := v.manager.Observe(v.id)
	header := []string{theme.Fg("accent", "Agent Hub · "+v.id)}
	if ok {
		kind := record.Type
		if kind == "" {
			kind = "agent"
		}
		if record.ParentID != "" {
			kind += " · of " + record.ParentID
		}
		model := ""
		if record.ModelName != "" {
			model = theme.Fg("muted", "·"+record.ModelName)
		}
		header = append(header, tui.ChalkBold(v.id)+" "+theme.Fg(subagentViewerStatusColor(record.Status), record.Status)+theme.Fg("dim", " "+kind)+model)
	}

	messages, transcriptErr := v.manager.Transcript(v.id)
	var body []string
	messageRows := map[int]int{}
	if transcriptErr == nil {
		v.transcriptView().sync(messages, v.expanded)
		body, messageRows = v.transcriptView().render(contentWidth)
	}
	if len(body) == 0 {
		body = []string{" " + theme.Fg("dim", widthx.TruncateToWidth(v.transcriptPlaceholder(record, ok, transcriptErr, len(messages)), max(10, contentWidth-1), "…", false))}
	}
	if v.seekAnchor {
		if row, ok := messageRows[v.anchorMessage]; ok {
			v.scroll = row
		}
		v.seekAnchor = false
		v.follow = false
	}

	footer := []string{}
	if v.notice != "" {
		footer = append(footer, theme.Fg("error", widthx.TruncateToWidth(tui.SanitizeDisplayLine(v.notice), chromeWidth, "…", false)))
	}
	if v.composer != nil {
		for _, row := range v.composer.Render(chromeWidth) {
			footer = append(footer, row)
		}
	}
	if ok {
		footer = append(footer, theme.Fg("dim", subagentStats(record, v.manager.Settings())))
	}
	hints := "esc:close  ctrl+o:expand  j/k:scroll  g/G:top/bottom"
	if v.composer != nil {
		hints = "enter:send  " + hints
	} else {
		hints += "  enter:steer"
	}
	if !v.focusSession {
		hints += "  x:stop"
	}
	if v.confirmStop {
		hints = "Press x again to stop · esc cancel"
	}
	footer = append(footer, theme.Fg("dim", hints))

	bodyHeight := max(3, height-len(header)-len(footer)-3)
	maxScroll := max(0, len(body)-bodyHeight)
	v.maxScroll = maxScroll
	v.viewport = bodyHeight
	if v.follow {
		v.scroll = maxScroll
	}
	v.scroll = min(max(0, v.scroll), maxScroll)
	if v.scroll == maxScroll {
		v.follow = true
	}

	window := make([]string, 0, bodyHeight)
	if maxScroll == 0 {
		for row := 0; row < bodyHeight; row++ {
			line := ""
			if row < len(body) {
				line = body[row]
			}
			window = append(window, widthx.TruncateToWidth(line, width, "", false))
		}
	} else {
		inner := max(0, width-1)
		thumbHeight := max(1, min(bodyHeight, bodyHeight*bodyHeight/max(1, len(body))))
		thumbStart := 0
		if maxScroll > 0 {
			thumbStart = int(float64(v.scroll) / float64(maxScroll) * float64(bodyHeight-thumbHeight))
		}
		for row := 0; row < bodyHeight; row++ {
			line := ""
			if idx := v.scroll + row; idx < len(body) {
				line = body[idx]
			}
			line = widthx.TruncateToWidth(line, inner, "", false)
			line += strings.Repeat(" ", max(0, inner-widthx.VisibleWidth(line)))
			bar := theme.Fg("dim", "│")
			if row >= thumbStart && row < thumbStart+thumbHeight {
				bar = theme.Fg("accent", "█")
			}
			window = append(window, line+bar)
		}
	}

	rule := theme.Fg("border", strings.Repeat("─", width))
	lines := []string{rule}
	for _, line := range header {
		lines = append(lines, chrome(line))
	}
	lines = append(lines, rule)
	lines = append(lines, window...)
	for _, line := range footer {
		lines = append(lines, chrome(line))
	}
	lines = append(lines, rule)
	return lines
}

func (v *subagentViewer) HandleInput(data string) {
	if v.focusSession {
		if v.composer == nil {
			v.composer = tui.NewEditor()
		}
		if tui.MatchesKeyID(data, "alt+a") || tui.MatchesKeyID(data, "ctrl+s") {
			v.close()
			v.m.toggleAgentHub()
			return
		}
		if tui.MatchesKeyID(data, "ctrl+o") {
			v.expanded = !v.expanded
			v.m.requestRender()
			return
		}
		if (tui.MatchesKeyID(data, "pageUp") || tui.MatchesKeyID(data, "pageDown")) && v.composer.Text() == "" {
			direction := 1
			if tui.MatchesKeyID(data, "pageUp") {
				direction = -1
			}
			v.follow = false
			v.scroll = max(0, v.scroll+direction*max(1, v.viewport))
			v.m.requestRender()
			return
		}
		if v.composer.Text() == "" && tui.MatchesKeyID(data, "escape") {
			v.close()
			return
		}
		if v.composer.Text() == "" && tui.MatchesKeyID(data, "left") {
			now := time.Now()
			if !v.lastLeftTap.IsZero() && now.Sub(v.lastLeftTap) < 500*time.Millisecond {
				v.close()
				return
			}
			v.lastLeftTap = now
			return
		}
		if v.composer.Text() == "" {
			switch {
			case tui.MatchesKeyID(data, "up") || data == "k":
				v.follow = false
				v.scroll--
				v.m.requestRender()
				return
			case tui.MatchesKeyID(data, "down") || data == "j":
				v.follow = false
				v.scroll++
				v.m.requestRender()
				return
			case tui.MatchesKeyID(data, "shift+up"):
				v.follow = false
				v.scroll -= 5
				v.m.requestRender()
				return
			case tui.MatchesKeyID(data, "shift+down"):
				v.follow = false
				v.scroll += 5
				v.m.requestRender()
				return
			case tui.MatchesKeyID(data, "home") || data == "g":
				v.follow = false
				v.scroll = 0
				v.m.requestRender()
				return
			case tui.MatchesKeyID(data, "end") || data == "G":
				v.follow = true
				v.m.requestRender()
				return
			}
		}
		v.lastLeftTap = time.Time{}
	}
	if v.composer != nil {
		if tui.MatchesKeyID(data, "escape") {
			if v.focusSession {
				v.composer.SetText("")
			} else {
				v.composer = nil
			}
		} else if tui.MatchesKeyID(data, "enter") {
			message := strings.TrimSpace(v.composer.Text())
			if message != "" {
				var err error
				if v.focusSession {
					err = v.manager.PromptObserved(v.id, message)
				} else {
					err = v.manager.SteerObserved(v.id, message)
				}
				if err != nil {
					v.notice = err.Error()
					v.m.requestRender()
					return
				}
				v.notice = ""
				v.follow = true
			}
			if v.focusSession {
				v.composer.SetText("")
			} else {
				v.composer = nil
			}
		} else {
			v.composer.HandleInput(data)
		}
		v.m.requestRender()
		return
	}

	if v.workflow && v.handleWorkflowInspector(data) {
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
			if v.workflow {
				_ = v.manager.StopWorkflow(v.id)
			} else {
				_ = v.manager.StopObserved(v.id)
			}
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
			v.composer = tui.NewEditor()
		}
	}
	v.m.requestRender()
}
func (v *subagentViewer) HandleMouse(event tui.TuiMouseEvent) *tui.TuiMouseDispatchResult {
	if event.Type == tui.MouseWheel {
		v.follow = false
		v.scroll = max(0, v.scroll+event.WheelDelta*3)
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
	if def.Name == "Agent" {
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
		label = "Agent"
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
