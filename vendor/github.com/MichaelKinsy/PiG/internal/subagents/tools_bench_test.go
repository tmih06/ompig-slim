package subagents

import (
	"fmt"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func BenchmarkSubagentToolSchema(b *testing.B) {
	config := modelroles.Config{ModelTags: map[string]modelroles.Tag{}}
	for i := 0; i < 128; i++ {
		tag := modelroles.Tag{}
		tag.SetSubagent(true)
		config.ModelTags[fmt.Sprintf("research%03d", i)] = tag
	}
	m := New(Host{CWD: b.TempDir(), AgentDir: b.TempDir(), RoleConfig: func() modelroles.Config { return config.Clone() }})
	defer m.Close()
	tool := &Tool{Manager: m, ToolName: "new_subagent"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = tool.Schema()
	}
}
