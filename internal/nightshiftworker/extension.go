package nightshiftworker

import (
	"context"
	"encoding/json"
	"ompig-slim/internal/workdesk"

	"github.com/MichaelKinsy/PiG/durable"
)

// Extension returns the pinned worker extension the host installs only for a
// workdesk that selected ExtensionID. Build carries the worker tools and their
// prompt policy; Project derives a receipt's question and progress from the
// committed store. A plain ompig-slim never installs it.
func Extension() workdesk.Extension {
	return workdesk.Extension{ID: ExtensionID, Build: buildDurableExtension, Project: project}
}

func buildDurableExtension(requestID string) *durable.Extension {
	return &durable.Extension{
		Name:     ExtensionID,
		Tools:    []*durable.ToolRegistration{progressTool(requestID), askLeadTool()},
		Sections: []*durable.PromptSection{progressSection(), workerSection()},
	}
}

// project is the receipt view of one committed turn. The question comes from
// the submission's own answer entry and the entries committed after it, never
// from a store-wide latest, so a receipt cannot show a later turn's question.
func project(ctx context.Context, turn workdesk.CommittedTurn) (workdesk.Projection, error) {
	progress, err := readProgress(ctx, turn.Store, turn.Submission.ConversationId, turn.RequestID)
	if err != nil {
		return workdesk.Projection{}, err
	}
	encoded, err := json.Marshal(progress)
	if err != nil {
		return workdesk.Projection{}, err
	}
	question, err := projectQuestion(ctx, turn.Store, turn.Submission)
	if err != nil {
		return workdesk.Projection{}, err
	}
	projection := workdesk.Projection{
		Question: question,
		Fields:   map[string]json.RawMessage{"progress": encoded},
	}
	if question != "" {
		projection.Status = questionStatus
	}
	return projection, nil
}

// workerSection carries the tool usage policy the plain host cannot know:
// when to commit progress and when a blocking question ends the turn. The
// sentences are the ones the hardcoded host instructions carried, so a worker
// reads the same policy before and after the move.
func workerSection() *durable.PromptSection {
	return &durable.PromptSection{
		Key: "nightshift_worker",
		Render: func(context.Context, durable.PromptInput) (*string, error) {
			text := "Use update_progress after meaningful milestones. When blocked on a decision only the lead can make, call ask_lead once with the question and stop; treat the next user message as the answer."
			return &text, nil
		},
	}
}
