package tui

import (
	"runtime"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/modelroles"
)

// BenchmarkModelHubSearchScopes measures the per-keystroke provider-sidebar
// ordering path over the complete catalog. Catalog decoding is outside timing.
func BenchmarkModelHubSearchScopes(b *testing.B) {
	rows := ai.ListModels("")
	items := make([]ModelSelectorItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, ModelSelectorItem{Provider: row.Provider, ID: row.ID, Model: row.ToModel()})
	}
	config := modelroles.Config{ModelRoles: map[string]string{"default": items[0].Provider + "/" + items[0].ID}}
	pool := make([]modelroles.Candidate, 0, len(items))
	for _, item := range items {
		pool = append(pool, modelroles.Candidate{Provider: item.Provider, ID: item.ID, Kind: ModelItemKind(item)})
	}
	h := NewModelHub(ModelHubConfig{
		Models: items, AllModels: items, Providers: nil,
		Height:   func() int { return 40 },
		Snapshot: func() (modelroles.Config, map[string][]string) { return config, nil },
		Resolve:  func(selector string) (string, error) { return config.ResolveAvailable(selector, "", pool) },
	})
	queries := []string{"gpt", "claude"}
	h.browser.SetQuery(queries[0])
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		// Replace the text without paying browser filtering here; this benchmark
		// attributes the sidebar ordering/count pass itself.
		h.browser.search.SetText(queries[i%len(queries)])
		h.orderSearchScopes()
	}
	runtime.KeepAlive(h.entries)
}
