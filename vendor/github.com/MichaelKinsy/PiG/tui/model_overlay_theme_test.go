package tui

import (
	"maps"
	"testing"
)

// TestModelOverlayThemeUsesActiveTheme pins one palette across transcript,
// model browser, role tracks, and footer. Model chrome is ordinary TUI chrome,
// not a separate Titanium surface over the stock dark or system themes.
func TestModelOverlayThemeUsesActiveTheme(t *testing.T) {
	original := ActiveTheme()
	defer SetThemeInstance(original)
	for _, mode := range []TerminalColorMode{TerminalColorModeTrueColor, TerminalColorMode256} {
		stock := &Theme{Name: "dark", mode: mode, ownAppearance: "dark", fgAnsi: maps.Clone(original.fgAnsi), bgAnsi: maps.Clone(original.bgAnsi), dimTokens: maps.Clone(original.dimTokens)}
		stock.populateFields()
		SetThemeInstance(stock)
		if modelOverlayTheme() != ActiveTheme() {
			t.Fatal("stock theme was replaced by a separate model palette")
		}
		if got, want := modelOverlayTheme().Accent, ActiveTheme().Accent; got != want {
			t.Fatalf("model accent %q != active accent %q", got, want)
		}

		custom := &Theme{Name: "user-theme", SourcePath: "/fixture/theme.json", mode: mode, ownAppearance: "dark", fgAnsi: maps.Clone(original.fgAnsi), bgAnsi: maps.Clone(original.bgAnsi), dimTokens: maps.Clone(original.dimTokens)}
		custom.populateFields()
		SetThemeInstance(custom)
		if modelOverlayTheme() != ActiveTheme() {
			t.Fatal("custom theme was overridden")
		}
		modelSegmentTrack([]string{"all", "chat", "image"}, 0)
	}
}
