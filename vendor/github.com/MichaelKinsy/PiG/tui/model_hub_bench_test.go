package tui

import (
	"fmt"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

func BenchmarkModelHubRoleBody(b *testing.B) {
	config := modelroles.Config{ModelRoles: map[string]string{}, ModelTags: map[string]modelroles.Tag{}, CycleOrder: []string{}}
	for i := 0; i < 128; i++ {
		role := fmt.Sprintf("research%03d", i)
		config.ModelRoles[role] = "p/a"
		config.CycleOrder = append(config.CycleOrder, role)
		tag := modelroles.Tag{}
		tag.SetSubagent(i%2 == 0)
		config.ModelTags[role] = tag
	}
	items := []ModelSelectorItem{{Provider: "p", ID: "a"}}
	h := NewModelHub(ModelHubConfig{Models: items, AllModels: items, Height: func() int { return 40 }, Snapshot: func() (modelroles.Config, map[string][]string) { return config.Clone(), nil }, Resolve: func(string) (string, error) { return "p/a", nil }})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = h.roleBody(120, 40)
	}
}
