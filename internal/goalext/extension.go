// Package goalext exposes the goal tracker through PiG's slash-command and lifecycle seams.
package goalext

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"ompig-slim/internal/goal"
	"slices"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// Extension returns a hidden inline extension for the goal lifecycle surfaces
// that are not tool declarations: /goal, the status widget, and automatic
// continuation. The model-facing tool itself is a native built-in.
func Extension(api extension.API) error {
	return extensionWithTrackerResolver(api, func(ctx context.Context) *goal.Tracker {
		cwd := ""
		if extCtx := extension.FromContext(ctx); extCtx != nil {
			if value, err := extCtx.CWD(); err == nil {
				cwd = value
			}
		}
		return goal.TrackerForCWD(cwd)
	})
}

// extensionWithTracker is Extension over a caller-supplied tracker, so a test
// can observe the state the command and lifecycle hooks report.
func extensionWithTracker(api extension.API, tracker *goal.Tracker) error {
	return extensionWithTrackerResolver(api, func(context.Context) *goal.Tracker { return tracker })
}

func extensionWithTrackerResolver(api extension.API, resolveTracker func(context.Context) *goal.Tracker) error {
	var mu sync.Mutex
	api.RegisterCommand("goal", extension.CommandOptions{Description: "Set, inspect, pause, resume, complete, or drop the autonomous goal.", GetArgumentCompletions: goalCompletions, Handler: func(ctx context.Context, args string) error {
		mu.Lock()
		defer mu.Unlock()
		return handleGoalCommand(ctx, args, resolveTracker)
	}})
	api.OnSessionStart(func(ctx context.Context, event extension.SessionStartEvent) error {
		tracker := resolveTracker(ctx)
		if event.Reason == "new" {
			if state := tracker.Get(); state != nil && state.Status == goal.StatusComplete {
				_ = tracker.Drop()
			}
		}
		updateGoalWidget(ctx, tracker.Get())
		return nil
	})
	api.OnToolResult(func(ctx context.Context, event extension.ToolResultEvent) (extension.ToolResultEventResult, error) {
		custom, ok := event.(extension.CustomToolResultEvent)
		if !ok || custom.ToolName != "goal" {
			return extension.ToolResultEventResult{}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		tracker := resolveTracker(ctx)
		state := tracker.Get()
		updateGoalWidget(ctx, state)
		if state != nil && state.Status == goal.StatusPaused && state.BlockerCount == goal.BlockerThreshold {
			notify(ctx, pausedNotice(state), "warning")
		}
		return extension.ToolResultEventResult{}, nil
	})
	extension.OnAgentBeforeSettleSummary(api, func(ctx context.Context, event *extension.AgentBeforeSettleEvent) (extension.AgentBeforeSettleEventResult, error) {
		mu.Lock()
		defer mu.Unlock()
		tracker := resolveTracker(ctx)
		if state := tracker.Get(); event.Outcome == extension.AgentActivityError && state != nil && state.Status == goal.StatusActive {
			_ = tracker.Pause()
			updateGoalWidget(ctx, resolveTracker(ctx).Get())
			notify(ctx, "Goal paused after a model error. Resolve the error, then run /goal resume.", "error")
			return extension.AgentBeforeSettleEventResult{}, nil
		}
		return continueActiveGoal(ctx, tracker, api.SendMessage), nil
	})
	api.OnAgentSettled(func(ctx context.Context, event extension.AgentSettledEvent) error {
		mu.Lock()
		defer mu.Unlock()
		tracker := resolveTracker(ctx)
		pauseAbortedGoal(tracker, event.Aborted)
		updateGoalWidget(ctx, resolveTracker(ctx).Get())
		if state := tracker.Get(); state == nil || state.Status != goal.StatusActive {
			setWorkingMessage(ctx, "")
		}
		return nil
	})
	return nil
}

func rollbackCreatedGoal(tracker *goal.Tracker, cause error) error {
	if dropErr := tracker.Drop(); dropErr != nil {
		return errors.Join(cause, fmt.Errorf("roll back the created goal: %w", dropErr))
	}
	return cause
}

// ensureGoalToolActive puts the native control surface in the model's active
// loadout for the duration of this session. A user can still remove it later;
// starting or resuming an autonomous objective is itself an explicit request
// for that control surface.
func ensureGoalToolActive(ctx context.Context) error {
	extCtx := extension.FromContext(ctx)
	if extCtx == nil {
		return errors.New("goal command context is unavailable")
	}
	active := extCtx.GetActiveTools()
	if slices.Contains(active, "goal") {
		return nil
	}
	extCtx.SetActiveTools(append(slices.Clone(active), "goal"))
	if !slices.Contains(extCtx.GetActiveTools(), "goal") {
		return errors.New("the goal tool is unavailable in this session")
	}
	return nil
}

func handleGoalCommand(ctx context.Context, args string, resolveTracker func(context.Context) *goal.Tracker) error {
	command, err := parseGoalCommand(args)
	if err != nil {
		notify(ctx, err.Error(), "error")
		return err
	}
	tracker := resolveTracker(ctx)
	start := func(objective string) error {
		if err := tracker.Create(objective); err != nil {
			return err
		}
		commandContext := extension.CommandContextFromContext(ctx)
		if commandContext == nil {
			return rollbackCreatedGoal(tracker, errors.New("goal command context is unavailable"))
		}
		if err := ensureGoalToolActive(ctx); err != nil {
			return rollbackCreatedGoal(tracker, err)
		}
		if err := commandContext.SendUserMessage(objective, &extension.SendUserMessageOptions{ExpandPromptTemplates: new(true)}); err != nil {
			return rollbackCreatedGoal(tracker, err)
		}
		return nil
	}
	switch command.op {
	case goalOpSet, goalOpPrompt:
		if err := start(command.objective); err != nil {
			return err
		}
		updateGoalWidget(ctx, tracker.Get())
		notify(ctx, "Goal started.", "info")
	case goalOpShow:
		updateGoalWidget(ctx, tracker.Get())
		presentGoal(ctx, render(tracker.Get()), "info")
	case goalOpPause:
		if err := tracker.Pause(); err != nil {
			return err
		}
		updateGoalWidget(ctx, tracker.Get())
		notify(ctx, "Goal paused.", "info")
	case goalOpResume:
		if err := resumeGoal(tracker, func(objective string) error {
			commandContext := extension.CommandContextFromContext(ctx)
			if commandContext == nil {
				return errors.New("goal command context is unavailable")
			}
			if err := ensureGoalToolActive(ctx); err != nil {
				return err
			}
			return commandContext.SendUserMessage(objective, &extension.SendUserMessageOptions{ExpandPromptTemplates: new(true)})
		}); err != nil {
			return err
		}
		updateGoalWidget(ctx, tracker.Get())
		notify(ctx, "Goal resumed.", "info")
		setWorkingMessage(ctx, "")
	case goalOpComplete:
		if err := tracker.Complete(); err != nil {
			return err
		}
		updateGoalWidget(ctx, tracker.Get())
		notify(ctx, "Goal complete.", "info")
	case goalOpDrop:
		if err := tracker.Drop(); err != nil {
			return err
		}
		updateGoalWidget(ctx, tracker.Get())
		notify(ctx, "Goal dropped.", "info")
	case goalOpHelp:
		presentGoal(ctx, goalUsage, "info")
	}
	return nil
}

const goalUsage = "Usage: /goal [show|status|get|set <objective>|pause|resume|complete|drop|help]"

type goalOp uint8

const (
	goalOpShow goalOp = iota
	goalOpSet
	goalOpPrompt
	goalOpPause
	goalOpResume
	goalOpComplete
	goalOpDrop
	goalOpHelp
)

type goalCommand struct {
	op        goalOp
	objective string
}

// goalControlWords is the whole command vocabulary: the parser and the completion list both read
// it, so a verb cannot exist in one and be missing from the other.
var goalControlWords = map[string]goalOp{
	"show": goalOpShow, "status": goalOpShow, "get": goalOpShow,
	"set": goalOpSet, "create": goalOpSet, "pause": goalOpPause,
	"resume": goalOpResume, "complete": goalOpComplete, "drop": goalOpDrop,
	"help": goalOpHelp,
}

func parseGoalCommand(args string) (goalCommand, error) {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return goalCommand{op: goalOpShow}, nil
	}
	head, rest := trimmed, ""
	if index := strings.IndexAny(trimmed, " \t\r\n"); index >= 0 {
		head, rest = trimmed[:index], strings.TrimSpace(trimmed[index:])
	}
	if op, ok := goalControlWords[strings.ToLower(head)]; ok {
		switch op {
		case goalOpSet:
			if rest == "" {
				return goalCommand{}, errors.New("usage: /goal set <objective>")
			}
			return goalCommand{op: op, objective: rest}, nil
		case goalOpShow, goalOpPause, goalOpResume, goalOpComplete, goalOpDrop, goalOpHelp:
			if rest != "" {
				return goalCommand{}, fmt.Errorf("/goal %s does not take arguments", strings.ToLower(head))
			}
			return goalCommand{op: op}, nil
		}
	}
	return goalCommand{op: goalOpPrompt, objective: trimmed}, nil
}

func goalCompletions(prefix string) ([]extension.AutocompleteItem, error) {
	if strings.ContainsAny(prefix, " \t\r\n") {
		return nil, nil
	}
	prefix = strings.ToLower(prefix)
	words := slices.Sorted(maps.Keys(goalControlWords))
	items := make([]extension.AutocompleteItem, 0, len(words))
	for _, word := range words {
		if strings.HasPrefix(word, prefix) {
			items = append(items, extension.AutocompleteItem{Value: word, Label: word})
		}
	}
	return items, nil
}

// goalWidgetRows bounds the widget below the prompt box, so a long objective
// cannot flood the screen; /goal shows the full status.
const goalWidgetRows = 2

// goalStatusWidget renders the one-line goal status wrapped at the host's
// width, capped at goalWidgetRows rows. A SetWidget text line wraps with no row
// cap, so the bound lives in the extension's own component.
type goalStatusWidget struct {
	tui.BaseComponent

	line string
}

func (w *goalStatusWidget) Render(width int) []string {
	// The same side margin the host's text widget uses (tui text.go).
	paddingX := min(1, max(0, (width-1)/2))
	contentWidth := max(1, width-2*paddingX)
	rows := widthx.WrapTextWithAnsi(w.line, contentWidth)
	truncated := len(rows) > goalWidgetRows
	if truncated {
		rows = rows[:goalWidgetRows]
	}
	margin := strings.Repeat(" ", paddingX)
	out := make([]string, len(rows))
	for i, row := range rows {
		if truncated && i == len(rows)-1 {
			// The ellipsis marks dropped rows, so it is appended even when the
			// kept row already fits.
			row = widthx.TruncateToWidth(row, max(0, contentWidth-1), "", false) + "…"
		}
		padded := margin + row + margin
		out[i] = padded + strings.Repeat(" ", max(0, width-widthx.VisibleWidth(padded)))
	}
	return out
}

// Dispose is a no-op: the widget holds nothing to release.
func (*goalStatusWidget) Dispose() {}

func goalWidgetLine(state *goal.State) string {
	if state == nil {
		return ""
	}
	line := fmt.Sprintf("◆ Goal · %s · %s", state.Status, strings.Join(strings.Fields(state.Objective), " "))
	if state.Blocker != "" {
		line += " · blocker: " + strings.Join(strings.Fields(state.Blocker), " ")
	}
	return line
}

func presentGoal(ctx context.Context, text, kind string) {
	if extCtx := extension.FromContext(ctx); extCtx != nil {
		if ui, err := extCtx.UI(); err == nil {
			if hasUI, _ := extCtx.HasUI(); hasUI {
				ui.Notify(text, kind)
				return
			}
		}
	}
	fmt.Println(text)
}

func updateGoalWidget(ctx context.Context, state *goal.State) {
	if extCtx := extension.FromContext(ctx); extCtx != nil {
		if ui, err := extCtx.UI(); err == nil {
			ui.SetWidgetFactory("goal", goalWidgetFactory(state), &extension.ExtensionWidgetOptions{Placement: extension.WidgetPlacementBelowEditor})
		}
	}
}

// goalWidgetFactory builds the below-editor widget for state, nil when there is
// no goal to show, which removes the widget. It is a component factory rather
// than text lines because the row cap applies after wrapping at the host's
// width.
func goalWidgetFactory(state *goal.State) extension.WidgetFactory {
	line := goalWidgetLine(state)
	if line == "" {
		return nil
	}
	return func(tui.TUI, *tui.Theme) extension.DisposableComponent {
		return &goalStatusWidget{line: line}
	}
}

// resumeGoal reactivates a paused goal and starts its objective, so an explicit
// resume works from an idle session instead of waiting for a turn that would
// reach the settlement boundary. It starts nothing when the goal was already
// active, so repeated resumes cannot duplicate the objective.
func resumeGoal(tracker *goal.Tracker, submit func(objective string) error) error {
	state := tracker.Get()
	if state == nil {
		return errors.New("there is no active goal")
	}
	restart, err := tracker.Resume()
	if err != nil || !restart {
		return err
	}
	if err := submit(state.Objective); err != nil {
		// A resume that cannot start work must not report the goal as running.
		_ = tracker.Pause()
		return err
	}
	return nil
}

// pauseAbortedGoal prevents an Escape/cancellation from being mistaken for a
// completed goal. The next run must be an explicit resume, not an automatic poke.
func pauseAbortedGoal(tracker *goal.Tracker, aborted bool) {
	if aborted {
		_ = tracker.Pause()
	}
}

// setWorkingMessage exposes the poke count beside the live working indicator in
// interactive mode. Other modes bind a no-op UI, so the goal lifecycle remains
// independent of presentation.
func setWorkingMessage(ctx context.Context, message string) {
	if extCtx := extension.FromContext(ctx); extCtx != nil {
		if ui, err := extCtx.UI(); err == nil {
			ui.SetWorkingMessage(message)
		}
	}
}

// continueActiveGoal queues a follow-up at the settlement boundary. Returning
// continuation lets the active run consume it without waiting for a user prompt.
func continueActiveGoal(ctx context.Context, tracker *goal.Tracker, send func(extension.SendMessagePayload, *extension.SendMessageOptions)) extension.AgentBeforeSettleEventResult {
	state := tracker.Get()
	if state == nil || state.Status != goal.StatusActive {
		return extension.AgentBeforeSettleEventResult{}
	}
	pokes := tracker.Poke()
	setWorkingMessage(ctx, fmt.Sprintf("Working · goal pokes: %d", pokes))
	send(extension.SendMessagePayload{
		CustomType: "goal-continuation",
		Content:    fmt.Sprintf("Goal poke %d: Continue working toward this goal: %s", pokes, state.Objective),
		Display:    true,
	}, &extension.SendMessageOptions{DeliverAs: extension.DeliverAsFollowUp})
	continueTurn := true
	return extension.AgentBeforeSettleEventResult{Continue: &continueTurn}
}

// pausedNotice is the one actionable message a threshold pause shows. It names
// what the goal is missing and the exact command that resumes it.
func pausedNotice(state *goal.State) string {
	return fmt.Sprintf("Goal paused after %d reports of the same blocker: %s. Supply it, then run /goal resume.", state.BlockerCount, state.Blocker)
}

// toolResult formats a goal response. extra carries a one-time notice, so the
// transition that paused the goal explains itself without repeating on a read.
func toolResult(state *goal.State, extra string) extension.AgentToolResult {
	text := render(state)
	if extra != "" {
		text += "\n\n" + extra
	}
	return extension.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}, Details: state}
}

// notify shows a human-facing notice. Every other mode binds a no-op UI, so the
// goal lifecycle stays independent of presentation.
func notify(ctx context.Context, message, kind string) {
	if extCtx := extension.FromContext(ctx); extCtx != nil {
		if ui, err := extCtx.UI(); err == nil {
			ui.Notify(message, kind)
		}
	}
}

// render formats the compact model and command response shared by both surfaces.
func render(state *goal.State) string {
	if state == nil {
		return "No active goal."
	}
	out := fmt.Sprintf("Goal: %s\nStatus: %s\nPokes: %d", state.Objective, state.Status, state.Pokes)
	if state.Blocker != "" {
		// The text outlives the streak: it is the explanation of why the goal
		// paused, and a resumed goal still needs it in its status.
		out += "\nBlocker: " + state.Blocker
		if state.BlockerCount > 0 {
			out += fmt.Sprintf(" (reported %d×)", state.BlockerCount)
		}
	}
	return out
}
