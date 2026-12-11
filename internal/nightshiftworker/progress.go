package nightshiftworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"ompig-slim/internal/workdesk"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

const (
	nextActionField     = "nextAction"
	currentStepField    = "currentStep"
	schemaType          = "type"
	schemaString        = "string"
	schemaMaxLength     = "maxLength"
	progressKind        = "ompig.progress"
	progressMaxItems    = 16
	progressMaxText     = 500
	progressMaxRevision = 1_000_000
)

// progressCheckpoint is the latest committed report for one immutable assignment.
// CompletedWork is an agent claim; it does not imply acceptance or verified tests.
type progressCheckpoint struct {
	AssignmentRequestID string   `json:"assignmentRequestId"`
	Revision            int      `json:"revision"`
	Criteria            []string `json:"criteria"`
	CompletedWork       []string `json:"completedWork"`
	CurrentStep         string   `json:"currentStep"`
	Constraints         []string `json:"constraints"`
	Decisions           []string `json:"decisions"`
	Blockers            []string `json:"blockers"`
	NextAction          string   `json:"nextAction"`
}

type ProgressView struct {
	Present    bool                `json:"present"`
	Checkpoint *progressCheckpoint `json:"checkpoint,omitempty"`
}

type progressUpdate struct {
	Criteria      []string `json:"criteria"`
	CompletedWork []string `json:"completedWork"`
	CurrentStep   string   `json:"currentStep"`
	Constraints   []string `json:"constraints"`
	Decisions     []string `json:"decisions"`
	Blockers      []string `json:"blockers"`
	NextAction    string   `json:"nextAction"`
}

// progressDocToken defines the document fresh at each use: the definition is a
// pure value, and a package-level token would be a global variable the
// gochecknoglobals debt ratchet counts against the gate.
func progressDocToken() durable.DocToken[progressCheckpoint] {
	return durable.DefineDoc(durable.DocDefinition[progressCheckpoint]{
		Kind:    progressKind,
		Version: 1,
		Initial: func() progressCheckpoint {
			return progressCheckpoint{Criteria: []string{}, CompletedWork: []string{}, Constraints: []string{}, Decisions: []string{}, Blockers: []string{}}
		},
		CheckpointWhenRaw: func(durable.JsonObject, []durable.Op, durable.CheckpointInfo) bool { return true },
		DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeConversation, History: durable.HistoryLatest, Fork: durable.ForkCurrent},
	})
}

func progressSchema() map[string]any {
	lists := []string{"criteria", "completedWork", "constraints", "decisions", "blockers"}
	texts := []string{currentStepField, nextActionField}
	text := map[string]any{schemaType: schemaString, schemaMaxLength: progressMaxText}
	list := map[string]any{schemaType: "array", "maxItems": progressMaxItems, "items": text}
	properties := make(map[string]any, len(lists)+len(texts))
	required := make([]any, 0, len(lists)+len(texts))
	for _, key := range lists {
		properties[key] = list
		required = append(required, key)
	}
	for _, key := range texts {
		properties[key] = text
		required = append(required, key)
	}
	return map[string]any{schemaType: "object", "additionalProperties": false, "properties": properties, "required": required}
}

func progressTool(requestID string) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		ToolSchema: ai.ToolSchema{
			Name:        "update_progress",
			Description: "Commit the bounded progress checkpoint for this assignment after a meaningful milestone. Completed work is an agent claim, not proof that criteria passed.",
			Parameters:  progressSchema(),
		},
		Callers: []durable.ToolCaller{durable.CallerModel},
		Replay:  durable.ReplaySafe,
		Execute: func(ctx context.Context, args any, api durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			update, err := durable.FromJsonValue[progressUpdate](args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if err = validateProgressUpdate(update); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			_, err = api.Commit(ctx, func(tx durable.Tx) (any, error) {
				draft, err := durable.TxDoc(tx, progressDocToken(), api.ConversationId())
				if err != nil {
					return nil, err
				}
				checkpoint, err := durable.DecodeDoc[progressCheckpoint](draft.Snapshot())
				if err != nil {
					return nil, err
				}
				if checkpoint.AssignmentRequestID != "" && checkpoint.AssignmentRequestID != requestID {
					return nil, errors.New("progress belongs to another assignment")
				}
				if checkpoint.Revision >= progressMaxRevision {
					return nil, errors.New("progress revision limit reached")
				}
				values := map[string]any{
					"assignmentRequestId": requestID, "revision": checkpoint.Revision + 1,
					"criteria": update.Criteria, "completedWork": update.CompletedWork, currentStepField: update.CurrentStep,
					"constraints": update.Constraints, "decisions": update.Decisions, "blockers": update.Blockers,
					nextActionField: update.NextAction,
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
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "Progress checkpoint committed."}}}, nil
		},
	}
}

// progressSection restates the precedence of the committed checkpoint over
// compaction summaries and older updates, beside the checkpoint itself. Its
// rendering is byte-identical to the hardcoded host version, so a worker reads
// the same rules before and after the move into the extension.
func progressSection() *durable.PromptSection {
	return &durable.PromptSection{
		Key: "ompig_progress",
		Render: func(ctx context.Context, input durable.PromptInput) (*string, error) {
			checkpoint, err := durable.Snapshot[progressCheckpoint](ctx, input.Read, progressDocToken(), input.ConversationId)
			if err != nil || checkpoint == nil {
				if err != nil {
					return nil, err
				}
				message := "No progress checkpoint has been committed."
				return &message, nil
			}
			raw, err := json.Marshal(checkpoint)
			if err != nil {
				return nil, err
			}
			message := fmt.Sprintf("Committed progress checkpoint revision %d. The immutable assignment remains binding. The JSON below is the assignment's current reported state. A generated compaction summary and older updates are history. They cannot drop a criterion, constraint, blocker, or next action committed here, reopen work this revision supersedes, or promote completed work to verified acceptance. Only a later update_progress commit replaces this revision.\n\n", checkpoint.Revision) + string(raw)
			return &message, nil
		},
	}
}

func validateProgressUpdate(update progressUpdate) error {
	for _, values := range [][]string{update.Criteria, update.CompletedWork, update.Constraints, update.Decisions, update.Blockers} {
		if len(values) > progressMaxItems {
			return fmt.Errorf("progress lists may contain at most %d items", progressMaxItems)
		}
		for _, value := range values {
			if len([]rune(value)) > progressMaxText {
				return fmt.Errorf("progress text exceeds %d characters", progressMaxText)
			}
		}
	}
	for name, value := range map[string]string{currentStepField: update.CurrentStep, nextActionField: update.NextAction} {
		if len([]rune(value)) > progressMaxText {
			return fmt.Errorf("progress %s exceeds %d characters", name, progressMaxText)
		}
	}
	return nil
}

func readProgress(ctx context.Context, storage workdesk.CommittedReader, conversationID durable.ConversationId, requestID string) (ProgressView, error) {
	address := durable.DocumentAddress{Kind: progressKind, Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationId: conversationID}}
	record, err := storage.FindDocument(ctx, address, durable.CurrentPoint)
	if err != nil || record == nil {
		return ProgressView{}, err
	}
	stored, err := storage.Document(ctx, record.Id, durable.CurrentPoint)
	if err != nil || stored == nil {
		return ProgressView{}, err
	}
	value, err := durable.MaterializeDocument(progressDocToken().AnyDefinition(), *stored)
	if err != nil {
		return ProgressView{}, err
	}
	checkpoint, err := durable.DecodeDoc[progressCheckpoint](value)
	if err != nil {
		return ProgressView{}, err
	}
	if checkpoint.AssignmentRequestID != requestID {
		return ProgressView{}, errors.New("progress belongs to another assignment")
	}
	return ProgressView{Present: true, Checkpoint: checkpoint}, nil
}
