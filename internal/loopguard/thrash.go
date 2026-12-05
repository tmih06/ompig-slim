package loopguard

import (
	"crypto/sha256"
	"fmt"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	thrashCustomType          = "edit-thrash-redirect"
	editThrashThreshold       = 6
	editThrashMinFailedShells = 2
	maxTrackedEditPaths       = 64
)

type thrashDetection struct {
	Count         int    `json:"count"`
	FailedShells  int    `json:"failedShells"`
	TargetSummary string `json:"targetSummary"`
}

// editThrash counts edit/write turns per file since the last passing shell
// check so repeated symptom-patching on one file while tests keep failing
// earns a step-back steer, without interrupting healthy incremental building
// when shell checks pass or have not failed.
type editThrash struct {
	counts       map[[sha256.Size]byte]int
	failedShells int
}

func (e *editThrash) reset() {
	e.counts = nil
	e.failedShells = 0
}

type turnEditSummary struct {
	touched     map[[sha256.Size]byte]string
	order       [][sha256.Size]byte
	passedShell bool
	failedShell bool
}

func (e *editThrash) record(event extension.TurnEndEvent) *thrashDetection {
	summary, ok := collectTurnEdits(event)
	if !ok {
		return nil
	}
	if summary.passedShell && !summary.failedShell {
		clear(e.counts)
		e.failedShells = 0
	} else if summary.failedShell {
		e.failedShells++
	}
	if len(summary.order) == 0 {
		return nil
	}
	if e.counts == nil {
		e.counts = make(map[[sha256.Size]byte]int)
	}
	var fired *thrashDetection
	for _, key := range summary.order {
		if _, exists := e.counts[key]; !exists && len(e.counts) >= maxTrackedEditPaths {
			continue
		}
		e.counts[key]++
		if e.counts[key] >= editThrashThreshold && e.failedShells >= editThrashMinFailedShells {
			count := e.counts[key]
			failed := e.failedShells
			e.counts[key] = 0
			e.failedShells = 0
			if fired == nil {
				fired = &thrashDetection{
					Count:         count,
					FailedShells:  failed,
					TargetSummary: summarize(summary.touched[key], 200),
				}
			}
		}
	}
	return fired
}

func collectTurnEdits(event extension.TurnEndEvent) (turnEditSummary, bool) {
	calls := assistantToolCalls(event.Message.Assistant)
	if len(calls) == 0 {
		return turnEditSummary{}, false
	}
	byID := make(map[string]agent.ToolResultMessage, len(event.ToolResults))
	for _, result := range event.ToolResults {
		byID[result.ToolCallID] = result
	}
	out := turnEditSummary{touched: make(map[[sha256.Size]byte]string)}
	mark := func(tool string, args map[string]any, isError bool) {
		if isShellTool(tool) {
			if isError {
				out.failedShell = true
			} else {
				out.passedShell = true
			}
			return
		}
		if isError || (tool != toolEdit && tool != toolWrite) {
			return
		}
		path, ok := cleanPathArg(args)
		if !ok {
			return
		}
		key := sha256.Sum256([]byte(path))
		if _, exists := out.touched[key]; !exists {
			out.touched[key] = path
			out.order = append(out.order, key)
		}
	}
	for _, call := range calls {
		result, ok := byID[call.ID]
		if !ok {
			continue
		}
		if call.Name == toolCodemode {
			observeNestedEdits(result.NestedCalls, mark)
			continue
		}
		mark(call.Name, call.Arguments, result.IsError)
	}
	return out, true
}

func observeNestedEdits(nested *ai.NestedToolCalls, mark func(string, map[string]any, bool)) {
	if nested == nil {
		return
	}
	for _, call := range nested.Calls {
		switch call.Status {
		case ai.NestedToolCallOK:
			mark(call.Name, call.Arguments, false)
		case ai.NestedToolCallError:
			mark(call.Name, call.Arguments, true)
		case ai.NestedToolCallUnfinished:
		}
	}
}

func (d thrashDetection) render() string {
	return fmt.Sprintf(
		"<system-interrupt reason=\"edit_thrash_detected\">\nYou have edited %#q across %d turns since the last passing shell check (%d failing shell checks). Pause patching symptoms: re-read the specification and recent test failures, verify your core assumptions, and target the root cause before making another edit.\n</system-interrupt>",
		d.TargetSummary, d.Count, d.FailedShells,
	)
}
