package codingagent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

func BenchmarkRenderFooterNerdFont(b *testing.B) {
	previous := tui.ActiveTheme()
	defer tui.SetThemeInstance(previous)
	tui.SetThemeInstance(footerTheme(b))
	tui.SetSymbolPresetOverride("nerd-font")
	defer tui.SetSymbolPresetOverride("")
	data := footerData{
		model:              footerTestModel("claude-sonnet-4", 128000),
		sessionName:        "testing",
		cwd:                "/tmp/project",
		gitBranch:          "main",
		contextTokens:      64000,
		autoCompactEnabled: true,
		usage: footerUsageTotals{
			input: 12500, output: 3400, cacheRead: 900000, cacheWrite: 1000,
			cost: 0.42, latestCacheHitRate: new(0.87),
		},
		agents: 2, agentsWorking: 1, jobs: 1, jobsRunning: 1,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderFooter(data, 100)
	}
}
