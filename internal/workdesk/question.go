package workdesk

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

const (
	questionKind        = "ompig.question"
	questionMaxText     = 2000
	questionStatus      = "question"
	questionMaxRevision = 1_000_000
	schemaMaxLength     = "maxLength"
	schemaType          = "type"
	schemaString        = "string"
)

// QuestionCheckpoint is the durable record of a question the worker ended its
// turn with. AfterEntry anchors it in transcript order: the first input placed
// after it is the lead's answer, so the checkpoint alone decides whether a
// question is still pending, with no clearing write that a crash could lose.
type QuestionCheckpoint struct {
	Revision   int             `json:"revision"`
	Question   string          `json:"question"`
	AfterEntry durable.EntryId `json:"afterEntry"`
}

// questionDocToken defines the document fresh at each use: the definition is a
// pure value, and a package-level token would be a global variable the
// gochecknoglobals debt ratchet counts against the gate.
func questionDocToken() durable.DocToken[QuestionCheckpoint] {
	return durable.DefineDoc(durable.DocDefinition[QuestionCheckpoint]{
		Kind:    questionKind,
		Version: 1,
		Initial: func() QuestionCheckpoint {
			return QuestionCheckpoint{}
		},
		CheckpointWhenRaw: func(durable.JsonObject, []durable.Op, durable.CheckpointInfo) bool { return true },
		DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeConversation, History: durable.HistoryLatest, Fork: durable.ForkCurrent},
	})
}

func newAskLeadExtension() *durable.Extension {
	return &durable.Extension{
		Name:  "ompig-ask-lead",
		Tools: []*durable.ToolRegistration{askLeadTool()},
	}
}

// askLeadTool ends the turn as a terminate round: the tool result is the last
// entry of the turn, and the input already queued behind it, or admitted next,
// is the answer. The question commit is replay-safe because rewriting the same
// question only advances the anchor, never the question itself.
func askLeadTool() *durable.ToolRegistration {
	return &durable.ToolRegistration{
		ToolSchema: ai.ToolSchema{
			Name:        "ask_lead",
			Description: "End the current turn with a blocking question for the lead orchestrator. Call it alone in its turn, never beside other tools, and only for a decision or input the lead must supply: a blocking ambiguity, a missing requirement, or a choice that changes what you build. Never use it for routine confirmations, progress reports, or anything the repository or your tools can answer. After this call the worker waits for the lead, and the lead's next message is the answer.",
			Parameters: map[string]any{schemaType: "object", "additionalProperties": false, "required": []any{questionStatus}, "properties": map[string]any{
				questionStatus: map[string]any{schemaType: schemaString, "minLength": 1, schemaMaxLength: questionMaxText},
			}},
		},
		Callers: []durable.ToolCaller{durable.CallerModel},
		Replay:  durable.ReplaySafe,
		Execute: func(ctx context.Context, args any, api durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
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
			_, err = api.Commit(ctx, func(tx durable.Tx) (any, error) {
				draft, err := durable.TxDoc(tx, questionDocToken(), api.ConversationId())
				if err != nil {
					return nil, err
				}
				checkpoint, err := durable.DecodeDoc[QuestionCheckpoint](draft.Snapshot())
				if err != nil {
					return nil, err
				}
				if checkpoint.Revision >= questionMaxRevision {
					return nil, errors.New("question revision limit reached")
				}
				latest, err := tx.LatestEntryId(api.ConversationId())
				if err != nil {
					return nil, err
				}
				afterEntry := durable.EntryId(0)
				if latest != nil {
					afterEntry = *latest
				}
				values := map[string]any{
					"revision":     checkpoint.Revision + 1,
					questionStatus: question,
					"afterEntry":   afterEntry,
				}
				for key, value := range values {
					if err := draft.Set(key, value); err != nil {
						return nil, err
					}
				}
				return nil, nil
			})
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{
				Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: "Question committed for the lead: " + question + "\nThe turn is over; the worker waits for the lead. The lead's next message is the answer. Do not continue working on what the question blocks."}},
				Control: &durable.ToolControl{Terminate: true},
			}, nil
		},
	}
}

// questionOf reads the committed question. The first input placed after
// its checkpoint is the answer, so no separate clearing write is needed.
func questionOf(ctx context.Context, storage durable.Storage, conversationID durable.ConversationId, lastInputEntry durable.EntryId) (string, error) {
	address := durable.DocumentAddress{Kind: questionKind, Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationId: conversationID}}
	record, err := storage.FindDocument(ctx, address, durable.CurrentPoint)
	if err != nil || record == nil {
		return "", err
	}
	stored, err := storage.Document(ctx, record.Id, durable.CurrentPoint)
	if err != nil || stored == nil {
		return "", err
	}
	value, err := durable.MaterializeDocument(questionDocToken().AnyDefinition(), *stored)
	if err != nil {
		return "", err
	}
	checkpoint, err := durable.DecodeDoc[QuestionCheckpoint](value)
	if err != nil || checkpoint == nil || lastInputEntry > checkpoint.AfterEntry {
		return "", err
	}
	return checkpoint.Question, nil
}
