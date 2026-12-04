package loopguard

import (
	"crypto/sha256"
	"fmt"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	thrashCustomType    = "edit-thrash-redirect"
	editThrashThreshold = 6
	maxTrackedEditPaths = 64
)

type thrashDetection struct {
	Count         int    `json:"count"`
	TargetSummary string `json:"targetSummary"`
}

// editThrash counts edit/write turns per file across the current run so
// repeated symptom-patching on one file earns a step-back steer even when
// tool calls succeed and interleave with shell test runs.
type editThrash struct {
	counts map[[sha256.Size]byte]int
}

func (e *editThrash) reset() {
	e.counts = nil
}

func (e *editThrash) record(event extension.TurnEndEvent) *thrashDetection {
	calls := assistantToolCalls(event.Message.Assistant)
	if len(calls) == 0 {
		return nil
	}
	byID := make(map[string]agent.ToolResultMessage, len(event.ToolResults))
	for _, result := range event.ToolResults {
		byID[result.ToolCallID] = result
	}
	touched := make(map[[sha256.Size]byte]string)
	var order [][sha256.Size]byte
	mark := func(tool string, args map[string]any) {
		if tool != toolEdit && tool != toolWrite {
			return
		}
		path, ok := cleanPathArg(args)
		if !ok {
			return
		}
		key := sha256.Sum256([]byte(path))
		if _, exists := touched[key]; !exists {
			touched[key] = path
			order = append(order, key)
		}
	}
	for _, call := range calls {
		result, ok := byID[call.ID]
		if !ok {
			continue
		}
		if call.Name == toolCodemode {
			if result.NestedCalls == nil {
				continue
			}
			for _, nested := range result.NestedCalls.Calls {
				if nested.Status == ai.NestedToolCallOK {
					mark(nested.Name, nested.Arguments)
				}
			}
			continue
		}
		if !result.IsError {
			mark(call.Name, call.Arguments)
		}
	}
	if len(order) == 0 {
		return nil
	}
	if e.counts == nil {
		e.counts = make(map[[sha256.Size]byte]int)
	}
	var fired *thrashDetection
	for _, key := range order {
		if _, exists := e.counts[key]; !exists && len(e.counts) >= maxTrackedEditPaths {
			continue
		}
		e.counts[key]++
		if e.counts[key] >= editThrashThreshold {
			count := e.counts[key]
			e.counts[key] = 0
			if fired == nil {
				fired = &thrashDetection{
					Count:         count,
					TargetSummary: summarize(touched[key], 200),
				}
			}
		}
	}
	return fired
}

func (d thrashDetection) render() string {
	return fmt.Sprintf(
		"<system-interrupt reason=\"edit_thrash_detected\">\nYou have edited %#q across %d turns in this run. Pause patching symptoms: re-read the specification and recent test failures, verify your core assumptions, and check whether the underlying design needs a clean fix instead of more incremental tweaks.\n</system-interrupt>",
		d.TargetSummary, d.Count,
	)
}
