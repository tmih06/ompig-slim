package codingagent

import (
	"fmt"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func BenchmarkRoleSystemPrompt(b *testing.B) {
	tags := map[string]modelroles.Tag{}
	for i := 0; i < 128; i++ {
		tag := modelroles.Tag{}
		tag.SetSystemPrompt("prompt")
		tags[fmt.Sprintf("research%03d", i)] = tag
	}
	settings := NewInMemorySettingsManager(Settings{Config: modelroles.Config{ModelTags: tags}})
	cwd := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = RoleSystemPrompt(settings, "research001", cwd)
	}
}
