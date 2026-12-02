package ai

// ompig-slim addition: provider-executed tool calls. A model that is itself a
// coding agent (an ACP harness) runs its own tools. Its provider reports each of
// those calls as an ordinary ToolCall block so the transcript, the TUI and session
// stats stay pi-native, and claims the call ID here so the agent loop asks the
// provider for the result instead of looking up a local tool.

import (
	"context"
	"strings"
	"sync"
)

// APIACP is the chat API of Agent Client Protocol harness providers.
const APIACP API = "acp"

// ACPProviderPrefix starts the ID of every ACP harness provider, such as
// "acp-claude". Model pickers group these providers in their own section.
const ACPProviderPrefix = "acp-"

// IsACPProvider reports whether a provider ID names an ACP harness provider.
func IsACPProvider(providerID string) bool {
	return strings.HasPrefix(providerID, ACPProviderPrefix) && len(providerID) > len(ACPProviderPrefix)
}

// ExternalToolResult is the outcome, or a progress snapshot, of a tool call a
// provider executed itself.
type ExternalToolResult struct {
	Content []ToolResultMessageContent
	Details any
	IsError bool
}

// ExternalToolExecutor settles one claimed tool call. It reports progress
// through onUpdate and returns once the provider-side tool finished. A non-nil
// error is a failed call (for example after cancellation).
type ExternalToolExecutor func(ctx context.Context, onUpdate func(ExternalToolResult)) (ExternalToolResult, error)

var externalToolCalls sync.Map // tool call ID -> ExternalToolExecutor

// ClaimExternalToolCall registers the executor of a tool call ID before the
// assistant message carrying it is published. IDs must be globally unique.
func ClaimExternalToolCall(id string, execute ExternalToolExecutor) {
	externalToolCalls.Store(id, execute)
}

// TakeExternalToolCall removes and returns the executor claimed for id, or nil
// when no provider owns the call.
func TakeExternalToolCall(id string) ExternalToolExecutor {
	value, ok := externalToolCalls.LoadAndDelete(id)
	if !ok {
		return nil
	}
	execute, _ := value.(ExternalToolExecutor) // only ClaimExternalToolCall stores values
	return execute
}

// ReleaseExternalToolCall drops a claim that will never be executed, such as
// one whose assistant message was discarded.
func ReleaseExternalToolCall(id string) { externalToolCalls.Delete(id) }
