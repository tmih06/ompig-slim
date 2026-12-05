// Package contextprune implements a cache-safe, model-free stale tool-result
// pruner that trims oversized historical tool outputs before full LLM
// compaction triggers.
//
// To preserve provider prompt caches, pruning is watermark-gated and sticky:
// below the context watermark no messages are altered; once crossed, the oldest
// large text-only tool results outside the protected recent tail are replaced
// with stable placeholders until estimated context drops to the target ratio,
// and those exact placeholders are reused across subsequent turns until the
// next watermark is reached. The persisted session transcript is never mutated.
package contextprune

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	defaultContextWindow  = 128_000
	triggerRatioPercent   = 55
	targetRatioPercent    = 40
	minTriggerTokens      = 40_000
	keepRecentTokens      = 20_000
	keepRecentToolResults = 6
	minPruneBytes         = 2_000
	bytesPerToken         = 4
)

// policy holds the pruning thresholds for one extension instance.
type policy struct {
	triggerPercent        int
	targetPercent         int
	minTriggerTokens      int
	keepRecentTokens      int
	keepRecentToolResults int
	minPruneBytes         int
}

func defaultPolicy() policy {
	return policy{
		triggerPercent:        triggerRatioPercent,
		targetPercent:         targetRatioPercent,
		minTriggerTokens:      minTriggerTokens,
		keepRecentTokens:      keepRecentTokens,
		keepRecentToolResults: keepRecentToolResults,
		minPruneBytes:         minPruneBytes,
	}
}

// pruner owns sticky pruned-result placeholders for one session.
type pruner struct {
	cfg    policy
	pruned map[string]string
}

// Extension registers the hidden request-time stale tool-result pruner.
func Extension(api extension.API) error {
	return register(api, defaultPolicy())
}

func register(api extension.API, cfg policy) error {
	var mu sync.Mutex
	state := pruner{cfg: cfg}
	api.OnContext(func(ctx context.Context, event extension.ContextEvent) (extension.ContextEventResult, error) {
		window := defaultContextWindow
		if extCtx := extension.FromContext(ctx); extCtx != nil {
			if model, err := extCtx.Model(); err == nil && model != nil && model.Capabilities.ContextWindow > 0 {
				window = model.Capabilities.ContextWindow
			}
		}
		mu.Lock()
		defer mu.Unlock()
		updated, changed := state.apply(event.Messages, window)
		if !changed {
			return extension.ContextEventResult{}, nil
		}
		return extension.ContextEventResult{Messages: updated}, nil
	})
	return nil
}

// apply returns a shallow-copied message slice with stale large tool results
// replaced by stable placeholders when needed, or (nil, false) when nothing
// changed so the caller keeps the original slice and prompt cache prefix.
func (p *pruner) apply(messages []extension.AgentMessage, contextWindow int) ([]extension.AgentMessage, bool) {
	if len(messages) == 0 {
		p.pruned = nil
		return nil, false
	}
	if contextWindow <= 0 {
		contextWindow = defaultContextWindow
	}
	p.dropStale(messages)
	msgTokens, totalTokens := p.estimateAll(messages)

	triggerTokens := max(contextWindow*p.cfg.triggerPercent/100, p.cfg.minTriggerTokens)
	targetTokens := contextWindow * p.cfg.targetPercent / 100
	if targetTokens >= triggerTokens {
		targetTokens = triggerTokens * 3 / 4
	}
	if totalTokens >= triggerTokens {
		p.markOldResults(messages, msgTokens, totalTokens, targetTokens)
	}
	if len(p.pruned) == 0 {
		return nil, false
	}
	return p.materialize(messages)
}

func (p *pruner) dropStale(messages []extension.AgentMessage) {
	if len(p.pruned) == 0 {
		return
	}
	present := make(map[string]struct{}, len(messages))
	for _, msg := range messages {
		if msg.ToolResult != nil && msg.ToolResult.ToolCallID != "" {
			present[msg.ToolResult.ToolCallID] = struct{}{}
		}
	}
	for id := range p.pruned {
		if _, ok := present[id]; !ok {
			delete(p.pruned, id)
		}
	}
}

func (p *pruner) estimateAll(messages []extension.AgentMessage) ([]int, int) {
	msgTokens := make([]int, len(messages))
	totalTokens := 0
	for i, msg := range messages {
		if tr := msg.ToolResult; tr != nil {
			if placeholder, ok := p.pruned[tr.ToolCallID]; ok {
				msgTokens[i] = estimateBytesTokens(len(placeholder))
				totalTokens += msgTokens[i]
				continue
			}
		}
		msgTokens[i] = estimateMessageTokens(msg)
		totalTokens += msgTokens[i]
	}
	return msgTokens, totalTokens
}

func (p *pruner) markOldResults(messages []extension.AgentMessage, msgTokens []int, totalTokens, targetTokens int) {
	protectedStart := p.protectedTailStart(messages, msgTokens)
	superseded := findSupersededReads(messages)
	// First reclaim superseded file reads (files later edited, written, or
	// re-read) so outdated snapshots leave context before unique results.
	totalTokens = p.markPass(messages, msgTokens, protectedStart, totalTokens, targetTokens, superseded, true)
	if totalTokens > targetTokens {
		p.markPass(messages, msgTokens, protectedStart, totalTokens, targetTokens, superseded, false)
	}
}

func (p *pruner) markPass(
	messages []extension.AgentMessage,
	msgTokens []int,
	protectedStart, totalTokens, targetTokens int,
	superseded map[string]string,
	supersededOnly bool,
) int {
	for i := 0; i < protectedStart && totalTokens > targetTokens; i++ {
		tr := messages[i].ToolResult
		if tr == nil || tr.ToolCallID == "" {
			continue
		}
		if _, already := p.pruned[tr.ToolCallID]; already {
			continue
		}
		supersededPath, isSuperseded := superseded[tr.ToolCallID]
		if supersededOnly && !isSuperseded {
			continue
		}
		textBytes, lineCount, ok := prunableTextStats(tr, p.cfg.minPruneBytes)
		if !ok {
			continue
		}
		var placeholder string
		if isSuperseded {
			placeholder = formatSupersededPlaceholder(supersededPath, textBytes, lineCount)
		} else {
			placeholder = formatPlaceholder(tr.ToolName, textBytes, lineCount)
		}
		savedTokens := msgTokens[i] - estimateBytesTokens(len(placeholder))
		if savedTokens <= 0 {
			continue
		}
		if p.pruned == nil {
			p.pruned = make(map[string]string)
		}
		p.pruned[tr.ToolCallID] = placeholder
		totalTokens -= savedTokens
	}
	return totalTokens
}

type readSliceKey struct {
	path      string
	offset    int
	limit     int
	hasOffset bool
	hasLimit  bool
}

// findSupersededReads maps tool-call IDs of earlier `read` calls to their
// cleaned file path whenever a later message edited or wrote the same path,
// re-read the whole file, or re-read the exact same offset/limit slice.
// Paged reads of disjoint slices of an unmodified file are not treated as
// superseding one another.
func findSupersededReads(messages []extension.AgentMessage) map[string]string {
	reads := make(map[string]readSliceKey)
	latestMutation := make(map[string]int)
	latestFullRead := make(map[string]int)
	latestSliceRead := make(map[readSliceKey]int)
	for i, msg := range messages {
		recordFileTouches(i, msg, reads, latestMutation, latestFullRead, latestSliceRead)
	}
	if len(reads) == 0 {
		return nil
	}
	superseded := make(map[string]string)
	for i, msg := range messages {
		if msg.Assistant == nil {
			continue
		}
		for _, block := range msg.Assistant.Content {
			call, ok := block.(ai.ToolCall)
			if !ok || call.Name != "read" {
				continue
			}
			key, exists := reads[call.ID]
			if !exists {
				continue
			}
			if laterIndex(latestMutation, key.path, i) ||
				laterIndex(latestFullRead, key.path, i) ||
				laterSliceIndex(latestSliceRead, key, i) {
				superseded[call.ID] = key.path
			}
		}
	}
	return superseded
}

func recordFileTouches(
	idx int,
	msg extension.AgentMessage,
	reads map[string]readSliceKey,
	latestMutation map[string]int,
	latestFullRead map[string]int,
	latestSliceRead map[readSliceKey]int,
) {
	if msg.Assistant == nil {
		return
	}
	for _, block := range msg.Assistant.Content {
		call, ok := block.(ai.ToolCall)
		if !ok || call.ID == "" {
			continue
		}
		rawPath, ok := call.Arguments["path"].(string)
		if !ok || strings.TrimSpace(rawPath) == "" {
			continue
		}
		clean := filepath.Clean(rawPath)
		switch call.Name {
		case "edit", "write":
			latestMutation[clean] = idx
		case "read":
			offset, hasOffset := argInt(call.Arguments, "offset")
			limit, hasLimit := argInt(call.Arguments, "limit")
			key := readSliceKey{
				path:      clean,
				offset:    offset,
				limit:     limit,
				hasOffset: hasOffset,
				hasLimit:  hasLimit,
			}
			reads[call.ID] = key
			if !hasOffset && !hasLimit {
				latestFullRead[clean] = idx
			}
			latestSliceRead[key] = idx
		}
	}
}

func argInt(args map[string]any, key string) (int, bool) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

func laterIndex(m map[string]int, key string, idx int) bool {
	last, ok := m[key]
	return ok && last > idx
}

func laterSliceIndex(m map[readSliceKey]int, key readSliceKey, idx int) bool {
	last, ok := m[key]
	return ok && last > idx
}

func (p *pruner) materialize(messages []extension.AgentMessage) ([]extension.AgentMessage, bool) {
	out := make([]extension.AgentMessage, len(messages))
	changed := false
	for i, msg := range messages {
		if tr := msg.ToolResult; tr != nil {
			if placeholder, ok := p.pruned[tr.ToolCallID]; ok {
				cloned := *tr
				cloned.Content = []ai.ToolResultMessageContent{ai.TextContent{Text: placeholder}}
				msg.ToolResult = &cloned
				changed = true
			}
		}
		out[i] = msg
	}
	if !changed {
		return nil, false
	}
	return out, true
}

// protectedTailStart returns the first index of the protected recent tail that
// retains at least keepRecentTokens tokens and keepRecentToolResults results.
func (p *pruner) protectedTailStart(messages []extension.AgentMessage, msgTokens []int) int {
	tokens := 0
	toolResults := 0
	for i := len(messages) - 1; i >= 0; i-- {
		tokens += msgTokens[i]
		if messages[i].ToolResult != nil {
			toolResults++
		}
		if tokens >= p.cfg.keepRecentTokens && toolResults >= p.cfg.keepRecentToolResults {
			return i
		}
	}
	return 0
}

func prunableTextStats(tr *agent.ToolResultMessage, minBytes int) (textBytes, lines int, ok bool) {
	if len(tr.Content) == 0 {
		return 0, 0, false
	}
	for _, block := range tr.Content {
		part, isText := block.(ai.TextContent)
		if !isText {
			return 0, 0, false
		}
		textBytes += len(part.Text)
		if part.Text != "" {
			lines += strings.Count(part.Text, "\n") + 1
		}
	}
	if textBytes < minBytes {
		return 0, 0, false
	}
	return textBytes, lines, true
}

func formatPlaceholder(toolName string, textBytes, lines int) string {
	name := toolName
	if name == "" {
		name = "tool"
	}
	return fmt.Sprintf(
		"[Output pruned to save context: %s result (~%s, %d lines). Re-run the tool if you need the full content again.]",
		name, formatApproxSize(textBytes), lines,
	)
}

func formatSupersededPlaceholder(path string, textBytes, lines int) string {
	return fmt.Sprintf(
		"[Superseded read pruned to save context: %s (~%s, %d lines) was later edited or re-read. Re-read if needed.]",
		path, formatApproxSize(textBytes), lines,
	)
}

func formatApproxSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fKB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024.0*1024.0))
	}
}

func estimateMessageTokens(msg extension.AgentMessage) int {
	total := 0
	switch {
	case msg.User != nil:
		switch content := msg.User.Content.(type) {
		case ai.UserText:
			total += len(content)
		case ai.UserContentBlocks:
			for _, block := range content {
				if part, ok := block.(ai.TextContent); ok {
					total += len(part.Text)
				}
			}
		}
	case msg.Assistant != nil:
		for _, block := range msg.Assistant.Content {
			switch part := block.(type) {
			case ai.TextContent:
				total += len(part.Text)
			case ai.ThinkingContent:
				total += len(part.Thinking)
			case ai.ToolCall:
				total += len(part.Name) + 32 + estimateArgBytes(part.Arguments, 0)
			}
		}
	case msg.ToolResult != nil:
		for _, block := range msg.ToolResult.Content {
			if part, ok := block.(ai.TextContent); ok {
				total += len(part.Text)
			}
		}
	case msg.Custom != nil:
		if content, ok := msg.Custom["content"].(string); ok {
			total += len(content)
		}
	}
	return estimateBytesTokens(total)
}

func estimateArgBytes(v any, depth int) int {
	if v == nil || depth > 4 {
		return 0
	}
	switch x := v.(type) {
	case string:
		return len(x) + 2
	case ai.JsonObject:
		return estimateArgMapBytes(x, depth)
	case map[string]any:
		return estimateArgMapBytes(x, depth)
	case []any:
		n := 2
		for _, elem := range x {
			n += 2 + estimateArgBytes(elem, depth+1)
		}
		return n
	default:
		return 8
	}
}

func estimateArgMapBytes(m map[string]any, depth int) int {
	n := 2
	for k, val := range m {
		n += len(k) + 4 + estimateArgBytes(val, depth+1)
	}
	return n
}

func estimateBytesTokens(n int) int {
	if n <= 0 {
		return 0
	}
	return (n + bytesPerToken - 1) / bytesPerToken
}
