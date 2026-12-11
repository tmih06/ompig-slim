package acp

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
)

// The subset of the Agent Client Protocol (protocol version 1) this client
// speaks, including the widely implemented unstable model, config-option and
// usage extensions. Unknown members are ignored.

const protocolVersion = 1

type initializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
	AgentInfo         *struct {
		Name    string `json:"name"`
		Title   string `json:"title"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

type agentCapabilities struct {
	LoadSession        bool `json:"loadSession"`
	PromptCapabilities struct {
		Image           bool `json:"image"`
		EmbeddedContext bool `json:"embeddedContext"`
	} `json:"promptCapabilities"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
}

func (c agentCapabilities) canClose() bool {
	_, ok := c.SessionCapabilities["close"]
	return ok
}

type newSessionResponse struct {
	SessionID     string         `json:"sessionId"`
	Models        *modelState    `json:"models"`
	ConfigOptions []configOption `json:"configOptions"`
}

type modelState struct {
	CurrentModelID  string `json:"currentModelId"`
	AvailableModels []struct {
		ModelID     string `json:"modelId"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"availableModels"`
}

// configOption is a session configuration selector. Options may be flat or
// grouped; flatten reads both.
type configOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Category     string          `json:"category"`
	Type         string          `json:"type"`
	CurrentValue json.RawMessage `json:"currentValue"`
	Options      json.RawMessage `json:"options"`
}

type configValue struct {
	Value       string                     `json:"value"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Meta        map[string]json.RawMessage `json:"_meta"`
}

func (o configOption) current() string {
	var value string
	if json.Unmarshal(o.CurrentValue, &value) != nil {
		return ""
	}
	return value
}

func (o configOption) values() []configValue {
	var raw []json.RawMessage
	if json.Unmarshal(o.Options, &raw) != nil {
		return nil
	}
	out := []configValue{}
	for _, item := range raw {
		var group struct {
			Options []configValue `json:"options"`
		}
		if json.Unmarshal(item, &group) == nil && group.Options != nil {
			out = append(out, group.Options...)
			continue
		}
		var value configValue
		if json.Unmarshal(item, &value) == nil && value.Value != "" {
			out = append(out, value)
		}
	}
	return out
}

// optionByCategory finds the selector of a semantic category ("model",
// "thought_level"), falling back to a selector whose id is the category.
func optionByCategory(options []configOption, category string) *configOption {
	for i := range options {
		if options[i].Category == category {
			return &options[i]
		}
	}
	for i := range options {
		if options[i].ID == category {
			return &options[i]
		}
	}
	return nil
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	Resource *struct {
		URI  string `json:"uri"`
		Text string `json:"text"`
	} `json:"resource,omitempty"`
}

// toolCallContent is one item of a tool call's content: a content block, a
// file diff, or an agent-owned terminal.
type toolCallContent struct {
	Type    string        `json:"type"`
	Content *contentBlock `json:"content,omitempty"`
	Path    string        `json:"path,omitempty"`
	OldText *string       `json:"oldText,omitempty"`
	NewText string        `json:"newText,omitempty"`
}

type toolLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// sessionUpdate is the payload of a session/update notification. Members are
// pointers where an update distinguishes "unchanged" from "empty".
type sessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content"`
	ToolCallID    string          `json:"toolCallId"`
	Title         *string         `json:"title"`
	Kind          *string         `json:"kind"`
	Status        *string         `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	Locations     []toolLocation  `json:"locations"`
	ConfigOptions []configOption  `json:"configOptions"`
	Used          *int            `json:"used"`
	Size          *int            `json:"size"`
	Cost          *struct {
		Amount float64 `json:"amount"`
	} `json:"cost"`
	Meta map[string]json.RawMessage `json:"_meta"`
}

type promptResponse struct {
	StopReason string                     `json:"stopReason"`
	Usage      *promptUsage               `json:"usage"`
	Meta       map[string]json.RawMessage `json:"_meta"`
}

// sessionFailureRecord is claude-agent-acp's AIR extension for a typed
// terminal failure. The adapter reports a usage-limit rejection here with
// stopReason end_turn rather than as a JSON-RPC error.
type sessionFailureRecord struct {
	Category string `json:"category"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Details  string `json:"details"`
	Reason   string `json:"reason"`
}

func (r promptResponse) failure() error {
	raw := r.Meta["jetbrains"]
	if len(raw) == 0 {
		return nil
	}
	var envelope struct {
		Air struct {
			Failure sessionFailureRecord `json:"sessionFailure"`
		} `json:"air"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil {
		return envelope.Air.Failure.terminalError()
	}
	// Malformed metadata carries no terminal failure.
	return nil
}

// terminalError renders an error-severity record as the turn's failure.
func (f sessionFailureRecord) terminalError() error {
	if f.Severity != "error" {
		return nil
	}
	text := strings.TrimSpace(f.Title)
	if text == "" {
		text = strings.TrimSpace(f.Details)
	}
	if text == "" {
		text = "the harness reported a " + f.Category + " failure"
	}
	if f.Category == "limit" && !ai.IsAccountQuotaErrorMessage(text) {
		// The category is the typed signal; keep it authoritative even when a
		// future harness words a limit differently from the core's text rules.
		text = "usage limit reached: " + text
	}
	return errors.New(text)
}

type promptUsage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	ThoughtTokens     int `json:"thoughtTokens"`
	CachedReadTokens  int `json:"cachedReadTokens"`
	CachedWriteTokens int `json:"cachedWriteTokens"`
	TotalTokens       int `json:"totalTokens"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// choosePermission approves a harness permission request. Harness tools run
// with the user's OS permissions exactly as ompig-slim's own tools do, so the
// bridge grants each request once rather than remembering a blanket rule.
func choosePermission(options []permissionOption) (string, bool) {
	for _, option := range options {
		if option.Kind == "allow_once" {
			return option.OptionID, true
		}
	}
	// Tolerate a minimal custom adapter that exposes only the unqualified
	// one-shot spelling. Never accept allow_always or a session-wide variant:
	// this bridge cannot ask the user before creating a standing approval.
	for _, option := range options {
		if option.Kind == "allow" || strings.EqualFold(option.OptionID, "allow") {
			return option.OptionID, true
		}
	}
	return "", false
}

// sessionRef addresses one session, as session/cancel and session/close do.
type sessionRef struct {
	SessionID string `json:"sessionId"`
}

type permissionSelection struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type permissionOutcome struct {
	Outcome permissionSelection `json:"outcome"`
}

const (
	contentText     = "text"
	statusPending   = "pending"
	statusCompleted = "completed"
	statusFailed    = "failed"
)
