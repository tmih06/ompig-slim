package acp

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// defaultContextWindow is used when a harness does not report its context
// size. Harnesses manage their own context, so ompig-slim's compaction should
// rarely be the one to trigger.
const defaultContextWindow = 400000

// thinkingLevel maps an ACP thought-level option value to a pi thinking level.
func thinkingLevel(value string) (ai.ModelThinkingLevel, bool) {
	switch strings.ToLower(value) {
	case "none", "off", "disabled":
		return ai.ThinkingOff, true
	case "minimal":
		return ai.ThinkingMinimal, true
	case "low":
		return ai.ThinkingLow, true
	case "medium":
		return ai.ThinkingMedium, true
	case "high":
		return ai.ThinkingHigh, true
	case "xhigh", "extra":
		return ai.ThinkingXHigh, true
	case "max":
		return ai.ThinkingMax, true
	}
	return "", false
}

// roster is what a harness offers its signed-in account: its models, the
// thinking levels its thought-level selector accepts, and its context size.
// It is the persisted form of a discovery.
type roster struct {
	CheckedAt     int64             `json:"checkedAt"`
	ContextWindow int               `json:"contextWindow,omitempty"`
	Models        []rosterModel     `json:"models"`
	Levels        map[string]string `json:"levels,omitempty"` // pi thinking level -> harness value
}

type rosterModel struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Images      bool   `json:"images,omitempty"`
	// ContextWindow is the size a session on this model reported, learned
	// after discovery; zero falls back to the roster's.
	ContextWindow int `json:"contextWindow,omitempty"`
}

// withContextWindow records the context size a session reported for model,
// reporting whether the roster changed.
func (r roster) withContextWindow(modelID string, size int) (roster, bool) {
	for i, model := range r.Models {
		if model.ID == modelID && model.ContextWindow != size && size > 0 {
			models := append([]rosterModel(nil), r.Models...)
			models[i].ContextWindow = size
			r.Models = models
			return r, true
		}
	}
	return r, false
}

// discover starts the harness, opens one session to read the models it offers,
// and stops it again.
func discover(ctx context.Context, h harness, command launch) (roster, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cwd, err := os.Getwd()
	if err != nil {
		return roster{}, fmt.Errorf("acp: working directory: %w", err)
	}
	proc, err := startProcess(ctx, command, cwd)
	if err != nil {
		return roster{}, err
	}
	defer func() {
		// Discovery succeeded or failed already; a slow exit changes neither.
		_ = proc.Close()
	}()
	sess, err := proc.newSession(ctx, cwd)
	if err != nil {
		return roster{}, fmt.Errorf("acp: %s session: %w", h.name, err)
	}
	// Some harnesses report the context window in a usage update right after
	// creating the session.
	timer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	found := readRoster(sess.configOptions(), sess.modelState(), sess.usageSnapshot().size, proc.caps)
	if err := proc.forget(ctx, sess); err != nil {
		return roster{}, fmt.Errorf("acp: %s session close: %w", h.name, err)
	}
	if len(found.Models) == 0 {
		return roster{}, fmt.Errorf("acp: %s reported no selectable models", h.name)
	}
	found.CheckedAt = time.Now().UnixMilli()
	return found, nil
}

// readRoster reads a session's model and thought-level selectors. A model
// selector is preferred: harnesses that expose both list effort variants as
// models and the family under the selector, with effort as thought level.
func readRoster(options []configOption, state *modelState, contextWindow int, caps agentCapabilities) roster {
	found := roster{ContextWindow: contextWindow, Models: []rosterModel{}}
	seen := map[string]bool{}
	add := func(model rosterModel) {
		if model.ID == "" || seen[model.ID] {
			return
		}
		seen[model.ID] = true
		found.Models = append(found.Models, model)
	}
	if option := optionByCategory(options, "model"); option != nil {
		for _, value := range option.values() {
			images := caps.PromptCapabilities.Image
			if raw, ok := value.Meta["cognition.ai/supportsImages"]; ok && string(raw) == "false" {
				images = false
			}
			add(rosterModel{ID: value.Value, Name: value.Name, Description: value.Description, Images: images})
		}
	}
	if len(found.Models) == 0 && state != nil {
		for _, model := range state.AvailableModels {
			add(rosterModel{ID: model.ModelID, Name: model.Name, Description: model.Description, Images: caps.PromptCapabilities.Image})
		}
	}
	if option := optionByCategory(options, "thought_level"); option != nil {
		for _, value := range option.values() {
			if level, ok := thinkingLevel(value.Value); ok {
				if found.Levels == nil {
					found.Levels = map[string]string{}
				}
				found.Levels[string(level)] = value.Value
			}
		}
	}
	return found
}

// models are the roster's pi models under providerID.
func (r roster) models(providerID string) []*ai.Model {
	var levels ai.ThinkingLevelMap
	maxThinking := ai.ThinkingLevel("")
	if len(r.Levels) > 0 {
		// An absent low/medium/high entry would mean "supported as itself";
		// list exactly the harness's levels instead.
		levels = ai.ThinkingLevelMap{}
		for _, level := range []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingMinimal, ai.ThinkingLow, ai.ThinkingMedium, ai.ThinkingHigh, ai.ThinkingXHigh, ai.ThinkingMax} {
			if value, ok := r.Levels[string(level)]; ok {
				levels[level] = new(value)
				if level != ai.ThinkingOff {
					maxThinking = ai.ThinkingLevel(level)
				}
			} else {
				levels[level] = nil
			}
		}
	}
	window := r.ContextWindow
	if window <= 0 {
		window = defaultContextWindow
	}
	models := make([]*ai.Model, 0, len(r.Models))
	for _, entry := range r.Models {
		name := entry.Name
		if name == "" {
			name = entry.ID
		}
		window := window
		if entry.ContextWindow > 0 {
			window = entry.ContextWindow
		}
		input := []ai.ModelInputModality{ai.ModelInputText}
		if entry.Images {
			input = append(input, ai.ModelInputImage)
		}
		models = append(models, &ai.Model{
			ID: entry.ID, DisplayName: name, Description: entry.Description,
			ProviderMeta:     ai.ProviderMetadata{ProviderID: providerID, API: ai.APIACP, Reasoning: levels != nil},
			Capabilities:     ai.ModelCapabilities{MaxThinking: maxThinking, SupportsImages: entry.Images, SupportsToolUse: true, ContextWindow: window, MaxOutputTokens: 64000},
			Input:            input,
			ThinkingLevelMap: levels,
		})
	}
	return models
}
