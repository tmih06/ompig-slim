package ai

// opencodeFreeCatalog is the bundled offline snapshot of the free chat tier as
// https://opencode.ai/inference/openai/v1/models publishes it. Online endpoint
// discovery replaces it when the roster changes.
var opencodeFreeCatalog = []opencodeFreeModel{
	{ID: "big-pickle", DisplayName: "Big Pickle", ContextWindow: 200000, MaxTokens: 32000, Temperature: opencodeFreeBool(true), RequiresReasoningContent: true,
		Description: "Reasoning model for deliberate analysis, multi-step problem solving, and tool use"},
	{ID: "mimo-v2.6-flash-free", DisplayName: "MiMo-V2.6-Flash Free", ContextWindow: 200000, MaxTokens: 32000, Image: true, Temperature: opencodeFreeBool(true), StrictMode: true, RequiresReasoningContent: true,
		Description: "MiMo Flash model for multimodal coding agents and long-context automation"},
	{ID: "deepseek-v4.1-flash-free", DisplayName: "DeepSeek V4.1 Flash Free", ContextWindow: 200000, MaxTokens: 32000, Image: true, Temperature: opencodeFreeBool(true),
		Efforts: []string{"low", "high", "max"}, RequiresReasoningContent: true,
		Description: "October 17 update of DeepSeek V4.1 Flash with improved reasoning, coding, agentic tasks, and visual understanding"},
	{ID: "iceman-free", DisplayName: "Iceman Free", ContextWindow: 262144, MaxTokens: 131072,
		Description: "Stealth model, free for a limited time"},
	{ID: "nemotron-3.5-super-vl-free", DisplayName: "Nemotron 3.5 Super VL Free", ContextWindow: 1048576, MaxTokens: 131072, Image: true, Temperature: opencodeFreeBool(true), RequiresReasoningContent: true,
		Efforts:     []string{"none", "minimal", "low", "medium", "high", "xhigh"},
		Description: "NVIDIA vision-language reasoning model for text, image, and video understanding and agentic tool use"},
	{ID: "nemotron-3.5-lightning-free", DisplayName: "Nemotron 3.5 Lightning Free", ContextWindow: 262144, MaxTokens: 262144, Temperature: opencodeFreeBool(true), RequiresReasoningContent: true,
		Description: "Fast NVIDIA Nemotron MoE for reliable agentic tasks across enterprise workloads"},
	{ID: "hy4-flash-free", DisplayName: "Hy4 flash Free", ContextWindow: 1048576, MaxTokens: 65536, Image: true, Temperature: opencodeFreeBool(true),
		Efforts:     []string{"none", "high"},
		Description: "Tencent's lower-cost Hy4 tier for everyday agent and productivity tasks, with image understanding and a 1M-token context window."},
	{ID: "seaglass-alpha-free", DisplayName: "Seaglass Alpha Free", ContextWindow: 1048576, MaxTokens: 131072, Temperature: opencodeFreeBool(true), RequiresReasoningContent: true,
		Efforts:     []string{"minimal", "low", "medium", "high", "xhigh", "max"},
		Description: "Stealth reasoning model, free for a limited time"},
	{ID: "subq-savant-1.4-free", DisplayName: "SubQ Savant 1.4 Free", API: APIOpenAIResponses, ContextWindow: 4194304, MaxTokens: 4194304, Image: true, Temperature: opencodeFreeBool(false),
		Efforts:     []string{"low", "high", "max"},
		Description: "Subquadratic's long-context reasoning model that reads up to 4M tokens in one request, with tool calling, structured outputs, and image and PDF input"},
	{ID: "muse-ember-1.1-free", DisplayName: "Muse Ember 1.1 Free", API: APIOpenAIResponses, ContextWindow: 1048576, MaxTokens: 270000, Image: true, Temperature: opencodeFreeBool(true),
		Efforts:     []string{"minimal", "low", "medium", "high", "xhigh", "max"},
		Description: "Muse Ember 1.1 is Meta's efficient reasoning model for agent work, free for a limited time"},
	{ID: "flint-v1.1-free", DisplayName: "Flint 1.1 Free", ContextWindow: 262144, MaxTokens: 262144, Temperature: opencodeFreeBool(true), RequiresReasoningContent: true,
		Description: "Recursive's mixture-of-experts coding model, tuned for harness support and tool calling, free for a limited time"},
}

// opencodeFreeModel is one free chat model as OpenCode publishes it. Efforts is
// capabilities.reasoning.effort: the effort values the upstream route accepts. An empty Efforts
// means the model always reasons and exposes no effort control.
type opencodeFreeModel struct {
	ID            string
	DisplayName   string
	API           API
	ContextWindow int
	MaxTokens     int
	Image         bool
	Temperature   *bool
	StrictMode    bool
	Efforts       []string
	// RequiresReasoningContent mirrors compat.requiresReasoningContentOnAssistantMessages
	// when the endpoint declares reasoning_field: reasoning_content.
	RequiresReasoningContent bool
	Description              string
}

func opencodeFreeBool(value bool) *bool { return new(value) }

func opencodeFreeChatModels() []GeneratedModel {
	models := make([]GeneratedModel, 0, len(opencodeFreeCatalog))
	for _, model := range opencodeFreeCatalog {
		models = append(models, model.generated())
	}
	return models
}

func (m opencodeFreeModel) generated() GeneratedModel {
	input := []string{"text"}
	if m.Image {
		input = append(input, "image")
	}
	transport := m.API
	if transport == "" {
		transport = APIOpenAICompletions
	}
	compat := &ModelCompat{SupportsReasoningEffort: new(len(m.Efforts) > 0)}
	if m.Temperature != nil {
		compat.SupportsTemperature = new(*m.Temperature)
	}
	if m.StrictMode {
		compat.SupportsStrictMode = new(true)
	}
	if m.RequiresReasoningContent {
		compat.RequiresReasoningContentOnAssistantMessages = new(true)
	}
	generated := GeneratedModel{
		ID: m.ID, DisplayName: m.DisplayName, Provider: OpenCodeFreeProviderID,
		API: transport, BaseURL: opencodeFreeBaseURL,
		ContextWindow: m.ContextWindow, MaxOutputTokens: m.MaxTokens,
		Reasoning: true, Capabilities: input, Compat: compat,
		ThinkingLevelMap: m.thinkingLevelMap(), Description: m.Description,
	}
	if m.Image {
		generated.InputLimits = openCodeDefaultImageInputLimits()
	}
	return generated
}

// thinkingLevelMap pins the advertised efforts and marks every other level unsupported. A level
// absent from the map reads as supported and sends its own name as the effort, which a route that
// publishes a narrower list rejects.
func (m opencodeFreeModel) thinkingLevelMap() ThinkingLevelMap {
	if len(m.Efforts) == 0 {
		return nil
	}
	levels := make(ThinkingLevelMap, len(extendedThinkingLevels))
	for _, level := range extendedThinkingLevels {
		levels[level] = nil
	}
	for _, effort := range m.Efforts {
		levels[effortLevel(effort)] = new(effort)
	}
	return levels
}

// effortLevel is the runtime level an advertised effort value names. "none" is the wire value of
// the off level, not a level of its own.
func effortLevel(effort string) ModelThinkingLevel {
	if effort == "none" {
		return ThinkingOff
	}
	return ModelThinkingLevel(effort)
}
