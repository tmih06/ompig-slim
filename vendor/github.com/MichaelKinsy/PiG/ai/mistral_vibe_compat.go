package ai

import (
	"context"
	"encoding/json"
	"maps"
	"runtime"

	"github.com/MichaelKinsy/PiG/internal/orderedjson"
)

const (
	mistralVibeVersion   = "3.2.0"
	mistralVibeUserAgent = "mistral-client-python/Mistral-Vibe/" + mistralVibeVersion
)

// withMistralVibeCompatibility aligns Mistral openai-completions requests with
// mistralai/mistral-vibe (User-Agent, Accept, x-affinity, metadata.call_source,
// and omitting OpenAI-only stream_options/prompt_cache_retention).
func withMistralVibeCompatibility(inner *ProviderStreams) *ProviderStreams {
	wrap := func(next ModelsStreamFunction) ModelsStreamFunction {
		return func(ctx context.Context, model *Model, transcript TranscriptContext, options StreamOptions) (*AssistantMessageEventStream, error) {
			options.Headers = mistralVibeHeaders(options.Headers, options.SessionID, options.CacheRetention)
			callType := mistralVibeCallType(transcript)
			sessionID := options.SessionID
			userOnPayload := options.OnPayload
			options.OnPayload = func(payload any, payloadModel *Model) (any, error) {
				normalized, err := normalizeMistralVibePayload(payload, callType, sessionID)
				if err != nil {
					return nil, err
				}
				if userOnPayload != nil {
					return userOnPayload(normalized, payloadModel)
				}
				return normalized, nil
			}
			return next(ctx, model, transcript, options)
		}
	}
	return &ProviderStreams{Stream: wrap(inner.Stream), StreamSimple: wrap(inner.StreamSimple)}
}

func mistralVibeHeaders(headers ProviderHeaders, sessionID string, retention CacheRetention) ProviderHeaders {
	out := maps.Clone(headers)
	if out == nil {
		out = ProviderHeaders{}
	}
	if !hasProviderHeader(out, "User-Agent") {
		out["User-Agent"] = new(mistralVibeUserAgent)
	}
	if !hasProviderHeader(out, "Accept") {
		out["Accept"] = new("text/event-stream")
	}
	if shouldUseMistralPromptCaching(sessionID, retention) && !hasProviderHeader(out, "x-affinity") {
		out["x-affinity"] = new(sessionID)
	}
	return out
}

func mistralVibeCallType(transcript TranscriptContext) string {
	for _, msg := range transcript.borrowed() {
		switch msg.(type) {
		case AssistantMessage, ToolResultMessage:
			return "secondary_call"
		}
	}
	return "main_call"
}

func mistralVibeMetadata(callType, sessionID string) map[string]string {
	meta := map[string]string{
		"call_source": "vibe_code",
		"host_kind":   "local",
		"call_type":   callType,
		"version":     mistralVibeVersion,
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
	}
	if sessionID != "" {
		meta["session_id"] = sessionID
	}
	return meta
}

func normalizeMistralVibePayload(payload any, callType, sessionID string) (any, error) {
	var obj *orderedjson.Object
	if existing, ok := payload.(*orderedjson.Object); ok && existing != nil {
		obj = existing.Clone()
	} else {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return payload, nil
		}
		parsed, err := orderedjson.Parse(encoded)
		if err != nil {
			return payload, nil
		}
		obj = parsed
	}
	obj.Delete("stream_options")
	obj.Delete("prompt_cache_retention")
	if !obj.Has("metadata") {
		if err := obj.SetValue("metadata", mistralVibeMetadata(callType, sessionID)); err != nil {
			return nil, err
		}
	}
	return obj, nil
}
