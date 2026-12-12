package modelroles

import "encoding/json"

// SetSubagent records an authored visibility bit, including false. Programmatic
// writes need the presence bit that decoding from JSON would otherwise supply.
func (t *Tag) SetSubagent(enabled bool) {
	t.Subagent = enabled
	t.subagentSet = true
}

// SetSystemPrompt records an authored prompt binding, including an explicit
// empty value that clears a lower settings layer.
func (t *Tag) SetSystemPrompt(prompt string) {
	t.SystemPrompt = prompt
	t.systemPromptSet = true
}

// HasSubagentOverride reports whether this settings layer authored subagent,
// including an explicit false.
func (t Tag) HasSubagentOverride() bool { return t.subagentSet }

// HasSystemPromptOverride reports whether this settings layer authored
// systemPrompt, including an explicit empty value that clears a lower layer.
func (t Tag) HasSystemPromptOverride() bool { return t.systemPromptSet }

// UnmarshalJSON tracks presence so a project can explicitly unhide a global tag
// without replacing its name/color, matching OMP's recursive record layering.
func (t *Tag) UnmarshalJSON(data []byte) error {
	type plain Tag
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*t = Tag(value)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	_, t.nameSet = fields["name"]
	_, t.colorSet = fields["color"]
	_, t.hiddenSet = fields["hidden"]
	_, t.subagentSet = fields["subagent"]
	_, t.systemPromptSet = fields["systemPrompt"]
	return nil
}

// MarshalJSON retains authored false/empty overrides while omitting absent fields.
func (t Tag) MarshalJSON() ([]byte, error) {
	fields := map[string]any{}
	if t.nameSet || t.Name != "" {
		fields["name"] = t.Name
	}
	if t.colorSet || t.Color != "" {
		fields["color"] = t.Color
	}
	if t.hiddenSet || t.Hidden {
		fields["hidden"] = t.Hidden
	}
	if t.subagentSet || t.Subagent {
		fields["subagent"] = t.Subagent
	}
	if t.systemPromptSet || t.SystemPrompt != "" {
		fields["systemPrompt"] = t.SystemPrompt
	}
	return json.Marshal(fields)
}
