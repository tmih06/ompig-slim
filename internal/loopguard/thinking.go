package loopguard

import (
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	// thinkingLoopCode is the provider failure code a transport reports when it
	// stops a response whose reasoning only repeats itself.
	thinkingLoopCode   = "thinking_loop"
	thinkingCustomType = "thinking-loop-redirect"
	thinkingLoopSteer  = `<system-interrupt reason="thinking_loop_detected">
Your last response was stopped because its reasoning kept repeating itself without adding anything new. That response was discarded.

Do not restart the same analysis. Pick the most plausible option now and take one small concrete step with a tool call, then decide what comes next from its result instead of settling everything in advance. Keep your reasoning short.
</system-interrupt>`
)

// thinkingSteer tells the model why its response was stopped. Without it the
// automatic retry repeats the request that just looped, because the failed
// attempt is left out of context. The draft is committed at the failed turn's
// boundary, before that omission, so it stays and reaches the retry.
func thinkingSteer(event extension.TurnEndEvent) (extension.SessionBoundaryDraft, bool) {
	message := event.Message.Assistant
	if message == nil || event.Outcome != extension.AgentActivityError ||
		ai.ProviderFailureForMessage(message.LLMMessage()).Code != thinkingLoopCode {
		return extension.SessionBoundaryDraft{}, false
	}
	return extension.SessionBoundaryDraft{
		Type:       extension.SessionBoundaryDraftCustomMessage,
		CustomType: thinkingCustomType, Content: thinkingLoopSteer,
	}, true
}
