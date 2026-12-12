package tui

import "testing"

func BenchmarkSymbolResolution(b *testing.B) {
	SetSymbolPresetOverride("nerd-font")
	defer SetSymbolPresetOverride("")
	symbols := NewThemeSymbols(nil)
	keys := []string{"status.success", "tool.read", "footer.input", "tree.nodeMiddle", "sep.powerlineCapLeft"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = symbols.Symbol(keys[i%len(keys)])
	}
}

func BenchmarkWidthAwareActiveSymbol(b *testing.B) {
	SetSymbolPresetOverride("nerd-font")
	defer SetSymbolPresetOverride("")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SymbolsForWidth(100).Symbol("status.success")
	}
}
