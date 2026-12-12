package codingagent

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func TestSettingsSelectorShowsSymbolPreset(t *testing.T) {
	selector := NewSettingsSelectorComponent(SettingsConfig{SymbolPreset: "unicode"}, SettingsCallbacks{})
	selector.GetSettingsList().HandleInput("symbol")
	plain := widthx.StripTerminalSequences(strings.Join(selector.Render(100), "\n"))
	for _, want := range []string{"Symbol preset", "unicode", "Nerd Font requires a patched terminal font"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("settings selector missing %q:\n%s", want, plain)
		}
	}
}

func TestSettingsSelectorDispatchesSymbolPreset(t *testing.T) {
	var got tui.SymbolPreset
	callbacks := SettingsCallbacks{
		OnSymbolPresetChange: func(preset tui.SymbolPreset) { got = preset },
	}
	selector := NewSettingsSelectorComponent(SettingsConfig{SymbolPreset: "unicode"}, callbacks)
	selector.dispatch(callbacks, "symbol-preset", "nerd-font")
	if got != tui.SymbolPresetNerdFont {
		t.Fatalf("symbol preset callback = %q", got)
	}
}
