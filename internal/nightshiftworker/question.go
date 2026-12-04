package nightshiftworker

import (
	"context"
	"errors"
	"fmt"
	"ompig-slim/internal/workdesk"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

const (
	questionMaxText      = 2000
	questionStatus       = "question"
	questionScanPageSize = 64
	// inputEntryKind is the host's input entry kind, part of the committed wire
	// contract the workdesk and its readers share. PiG writes pi.user when a
	// submission supplies no override; both kinds are a lead's input.
	inputEntryKind = "ompig.input"
)

// askLeadTool ends the turn as a terminate round: the tool result is the last
// entry of the turn, and the input already queued behind it, or admitted next,
// is the answer. It commits no document: the question state is the transcript
// itself, so no checkpoint can go stale or leak across turns.
func askLeadTool() *durable.ToolRegistration {
	return &durable.ToolRegistration{
		ToolSchema: ai.ToolSchema{
			Name:        "ask_lead",
			Description: "End the current turn with a blocking question for the lead orchestrator. Call it alone in its turn, never beside other tools, and only for a decision or input the lead must supply: a blocking ambiguity, a missing requirement, or a choice that changes what you build. Never use it for routine confirmations, progress reports, or anything the repository or your tools can answer. After this call the worker waits for the lead, and the lead's next message is the answer.",
			Parameters: map[string]any{schemaType: "object", "additionalProperties": false, "required": []any{"question"}, "properties": map[string]any{
				"question": map[string]any{schemaType: schemaString, "minLength": 1, schemaMaxLength: questionMaxText},
			}},
		},
		Callers: []durable.ToolCaller{durable.CallerModel},
		Replay:  durable.ReplaySafe,
		Execute: func(_ context.Context, args any, _ durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			ask, err := durable.FromJsonValue[struct {
				Question string `json:"question"`
			}](args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			question := strings.TrimSpace(ask.Question)
			if question == "" {
				return durable.ToolExecutionResult{}, errors.New("ask_lead requires a non-empty question")
			}
			if len([]rune(question)) > questionMaxText {
				return durable.ToolExecutionResult{}, fmt.Errorf("question exceeds %d characters", questionMaxText)
			}
			return durable.ToolExecutionResult{
				Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: "Question committed for the lead: " + question + "\nThe turn is over; the worker waits for the lead. The lead's next message is the answer. Do not continue working on what the question blocks."}},
				Control: &durable.ToolControl{Terminate: true},
			}, nil
		},
	}
}

// projectQuestion is the pending question of one settled turn, or "".
// A turn carries a question only when its answer entry is a lone ask_lead
// round: PiG terminates a round only when every call in it asks to terminate,
// so a call beside other tools, or one whose result is an error, is not a
// question even when it ends up as the answer. The question is pending until
// the first input placed after the successful result consumes it. Everything
// derives from the submission's own answer entry, so a receipt cannot show a
// later turn's question, and a state committed by a host that stored questions
// in a document reads the same: its transcript entries are identical.
func projectQuestion(ctx context.Context, store workdesk.CommittedReader, submission durable.SubmissionRecord) (string, error) {
	if submission.Status != durable.SubmissionDone || submission.Answer == nil {
		return "", nil
	}
	at, err := store.Entry(ctx, *submission.Answer)
	if err != nil || at == nil {
		return "", err
	}
	call, ok := loneAskLeadCall(at.Entry)
	if !ok {
		return "", nil
	}
	question := callQuestion(call)
	if question == "" {
		return "", nil
	}
	pending, err := questionPending(ctx, store, submission.ConversationId, at.Entry.Id, call.ID)
	if err != nil || !pending {
		return "", err
	}
	return question, nil
}

// loneAskLeadCall is the round's ask_lead call when it is the round's only
// tool call. Report text beside the call is part of the answer and does not
// count against it.
func loneAskLeadCall(entry durable.EntryRecord) (ai.ToolCall, bool) {
	if entry.Kind != durable.AssistantEntry.Kind {
		return ai.ToolCall{}, false
	}
	var call ai.ToolCall
	found := false
	for _, message := range entry.Model {
		assistant, ok := message.(ai.AssistantMessage)
		if !ok {
			continue
		}
		for _, block := range assistant.Content {
			toolCall, ok := block.(ai.ToolCall)
			if !ok {
				continue
			}
			if toolCall.Name == "ask_lead" && !found {
				call = toolCall
				found = true
				continue
			}
			return ai.ToolCall{}, false
		}
	}
	return call, found
}

func callQuestion(call ai.ToolCall) string {
	text, ok := call.Arguments["question"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

// questionPending scans forward from the answer entry for the call's own
// result and the input that consumes the question. The scan ends at the first
// input entry: placing the answer input ends the turn's wait, and nothing
// beyond it belongs to this turn. That bound is also what keeps the match
// exact when a model recycles the same tool call ID in a later turn.
func questionPending(ctx context.Context, store workdesk.CommittedReader, conversationID durable.ConversationId, answerEntry durable.EntryId, callID string) (bool, error) {
	confirmed := false
	ascending := durable.ScanAscending
	var cursor durable.Cursor
	for {
		from := answerEntry + 1
		query := durable.EntryQuery{ConversationId: conversationID, MinEntryId: &from, Order: &ascending}
		page, err := store.ScanEntries(ctx, query, questionScanPageSize, cursor)
		if err != nil {
			return false, err
		}
		for _, entry := range page.Items {
			if entry.Kind == inputEntryKind || entry.Kind == durable.UserEntry.Kind {
				// The lead's answer is placed: a confirmed question is consumed,
				// and an unconfirmed call can no longer be confirmed.
				return false, nil
			}
			if confirmed || entry.Kind != durable.ToolResultEntry.Kind {
				continue
			}
			for _, message := range entry.Model {
				result, ok := message.(ai.ToolResultMessage)
				if !ok || result.ToolCallID != callID {
					continue
				}
				// The first result of the call is its only one: a committed
				// result ends the call's tool task, so no retry can rewrite it.
				if result.IsError {
					return false, nil
				}
				confirmed = true
			}
		}
		if page.Next == nil {
			return confirmed, nil
		}
		cursor = *page.Next
	}
}
