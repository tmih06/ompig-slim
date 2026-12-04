package tui

import (
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// SetWorkingStatusIndicator selects the status displayed by an opted-in editor.
func (e *Editor) SetWorkingStatusIndicator(indicator *StatusIndicator) {
	e.workingStatusIndicator = indicator
	e.Invalidate()
}

// IsDirty reports whether the editor's rendered lines changed since the last
// consume. The right border label can change with its data source. The embedded status indicator is animated and relabelled by its
// owner (spinner ticks, working message, retry countdown) without touching the
// editor, so its own dirty flag counts too; otherwise the per-child render
// cache would keep the old border row until a keystroke dirtied the editor.
func (e *Editor) IsDirty() bool {
	if e.invalidatable.IsDirty() || e.topRightStatusChanged() {
		return true
	}
	indicator := e.workingStatusIndicator
	return e.EmbedWorkingStatus && indicator != nil && indicator.IsDirty()
}

// NeedsRedraw consumes the editor's and embedded indicator's dirty flags and checks the right border label.
func (e *Editor) NeedsRedraw() bool {
	dirty := e.topRightStatusChanged()
	dirty = e.invalidatable.NeedsRedraw() || dirty
	if indicator := e.workingStatusIndicator; e.EmbedWorkingStatus && indicator != nil {
		dirty = indicator.NeedsRedraw() || dirty
	}
	return dirty
}

// pig additive (D91): SurfaceLive reports that the embedded indicator, which changes without
// invalidating the editor, or a dynamic right border label draws in the editor.
func (e *Editor) SurfaceLive() bool {
	return e.TopRightStatus != nil || e.TopRightControl != nil || e.EmbedWorkingStatus && e.workingStatusIndicator != nil
}

// renderStatusBorder mirrors CustomEditor.renderTopBorder, retaining a centered
// overflow label when the complete status or spinner can fit to its left.
func (e *Editor) renderStatusBorder(width, hiddenLineCount int, fallback string) string {
	if !e.EmbedWorkingStatus || e.workingStatusIndicator == nil || width <= 0 {
		return fallback
	}
	indicator := e.workingStatusIndicator
	// Embedded working and compaction indicators take the editor's border color (interactive-mode.ts showWorkingStatusIndicator
	// and the compaction_start colorFn, Pi 1.2.0); branch summary and retry keep their own colors.
	if indicator.Kind == "working" || indicator.Kind == "compaction" {
		loader := &Loader{Message: indicator.Message, Frame: indicator.Frame, Frames: indicator.Frames, IndicatorVerbatim: indicator.IndicatorVerbatim, spinnerColorFn: e.colorEditorBorder, messageColorFn: e.colorEditorBorder}
		indicator = &StatusIndicator{Loader: loader, Kind: indicator.Kind, StartedAt: indicator.StartedAt, Hint: indicator.Hint}
	}
	status := indicator.RenderInBorder(max(1, width-5))
	statusWidth := widthx.VisibleWidth(status)
	if statusWidth == 0 {
		return fallback
	}
	overflowLabel := ""
	if hiddenLineCount > 0 {
		overflowLabel = fmt.Sprintf(" ↑ %d more ", hiddenLineCount)
	}
	overflowWidth := widthx.VisibleWidth(overflowLabel)
	overflowStart := (width - overflowWidth) / 2
	canFitOverflow := func() bool {
		return overflowLabel != "" && overflowWidth+2 <= width && overflowStart-(3+statusWidth+1) >= 1
	}
	if overflowLabel != "" && !canFitOverflow() {
		status = indicator.RenderSpinnerInBorder(width)
		statusWidth = widthx.VisibleWidth(status)
	}
	color := e.colorEditorBorder
	if canFitOverflow() {
		leftWidth := 3 + statusWidth + 1
		return color("── ") + status + color(" "+strings.Repeat("─", overflowStart-leftWidth)+overflowLabel+strings.Repeat("─", width-overflowStart-overflowWidth))
	}
	if width >= statusWidth+5 {
		return color("── ") + status + color(" "+strings.Repeat("─", width-statusWidth-4))
	}
	status = indicator.RenderSpinnerInBorder(width)
	statusWidth = widthx.VisibleWidth(status)
	prefixWidth := min(3, max(0, width-statusWidth))
	return color(strings.Repeat("─", prefixWidth)) + status + color(strings.Repeat("─", max(0, width-prefixWidth-statusWidth)))
}

func (e *Editor) topRightStatusChanged() bool {
	return e.topRightStatusLabel() != e.topRightRendered
}

// topRightStatusParts reserves the source control first, then offers remaining
// cells to quota. An unavailable quota must not hide the widget disclosure.
func (e *Editor) topRightStatusParts() (string, string) {
	budget := e.topRightBudget
	if budget <= 0 {
		return "", ""
	}
	control := ""
	if e.TopRightControl != nil {
		control = e.TopRightControl(budget)
		if widthx.VisibleWidth(control) > budget {
			control = ""
		}
	}
	statusBudget := budget
	if control != "" {
		statusBudget = max(0, budget-widthx.VisibleWidth(control)-3)
	}
	status := ""
	if e.TopRightStatus != nil && statusBudget > 0 {
		status = e.TopRightStatus(statusBudget)
		if widthx.VisibleWidth(status) > statusBudget {
			status = ""
		}
	}
	return status, control
}

// topRightStatusLabel is the complete live label used for cache invalidation.
func (e *Editor) topRightStatusLabel() string {
	status, control := e.topRightStatusParts()
	return joinTopRightLabels(status, control)
}

// joinTopRightLabels avoids dangling separators when quota or control is absent.
func joinTopRightLabels(status, control string) string {
	if status == "" {
		return control
	}
	if control == "" {
		return status
	}
	return status + " · " + control
}

// Only replace trailing border cells, preserving the working label and centered scroll indicator.
func (e *Editor) renderTopRightStatus(width int, border string) string {
	e.topRightRendered = ""
	e.topRightControlStart, e.topRightControlEnd = 0, 0
	if e.TopRightStatus == nil && e.TopRightControl == nil {
		e.topRightBudget = 0
		return border
	}
	plain := widthx.StripAnsi(border)
	trailing := len([]rune(plain)) - len([]rune(strings.TrimRight(plain, "─")))
	e.topRightBudget = max(0, min(width-4, trailing-4))
	status, control := e.topRightStatusParts()
	label := joinTopRightLabels(status, control)
	labelWidth := widthx.VisibleWidth(label)
	if labelWidth == 0 {
		return border
	}
	e.topRightRendered = label
	if control != "" {
		e.topRightControlEnd = width - 3
		e.topRightControlStart = e.topRightControlEnd - widthx.VisibleWidth(control)
	}
	left := width - labelWidth - 3
	return widthx.SliceByColumn(border, 0, left, false) + e.colorEditorBorder(" ") + label + e.colorEditorBorder(" ─")
}
