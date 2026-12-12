package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func resetSymbolPresetState(t *testing.T) {
	t.Helper()
	SetSymbolPresetOverride("")
	t.Cleanup(func() {
		SetSymbolPresetOverride("")
	})
}

func TestNormalizeSymbolPreset(t *testing.T) {
	for input, want := range map[string]SymbolPreset{
		"unicode":   SymbolPresetUnicode,
		"off":       SymbolPresetUnicode,
		"nerd":      SymbolPresetNerdFont,
		"nerd-font": SymbolPresetNerdFont,
		"NERD_FONT": SymbolPresetNerdFont,
		"ascii":     SymbolPresetASCII,
	} {
		got, ok := NormalizeSymbolPreset(input)
		if !ok || got != want {
			t.Fatalf("NormalizeSymbolPreset(%q) = %q, %t; want %q, true", input, got, ok, want)
		}
	}
	if got, ok := NormalizeSymbolPreset("embrace"); ok || got != "" {
		t.Fatalf("NormalizeSymbolPreset invalid = %q, %t", got, ok)
	}
}

func TestThemeSymbolsDefaultPreservesUnicodeAndHidesPrivateUse(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(nil)
	if got := symbols.Preset(); got != SymbolPresetUnicode {
		t.Fatalf("default preset = %q", got)
	}
	joined := strings.Join([]string{
		symbols.Symbol("status.success"), symbols.Symbol("status.error"), symbols.Symbol("tree.branch"),
		symbols.Icon("model"), strings.Join(symbols.SpinnerFrames(), ""), strings.Join(symbols.ActivityFrames(), ""),
		symbols.FileIcon("main.go"), symbols.Ellipsis(),
	}, "")
	if UsesPrivateUse(joined) {
		t.Fatalf("unicode preset emitted a private-use glyph in %q", joined)
	}
	if got := symbols.Symbol("tree.branch"); got != "├─" {
		t.Fatalf("unicode tree branch = %q", got)
	}
	if got := symbols.Symbol("status.check"); got != "✓" {
		t.Fatalf("unicode check = %q", got)
	}
}

func TestUnicodeModeNeverEmitsPrivateUseOverrides(t *testing.T) {
	resetSymbolPresetState(t)
	config := &ThemeSymbolsJSON{
		Overrides: map[string]string{"tool.bash": "\uebca"},
		SpinnerFrames: &SpinnerFramesOverride{
			Status:   []string{"\uf110", "x"},
			Activity: []string{"\uf110"},
		},
	}
	symbols := NewThemeSymbols(config)
	if got := symbols.Symbol("tool.bash"); got != "❯" {
		t.Fatalf("unicode private-use override fallback = %q", got)
	}
	if frames := symbols.SpinnerFrames(); len(frames) != 1 || frames[0] != "x" {
		t.Fatalf("unicode spinner frames = %#v", frames)
	}
	if frames := symbols.ActivityFrames(); len(frames) == 0 || UsesPrivateUse(strings.Join(frames, "")) {
		t.Fatalf("unicode activity frames = %#v", frames)
	}
}

func TestThemeSymbolsPresetOverridesAndFallbacks(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{
		Preset: "nerd-font",
		Overrides: map[string]string{
			"tree.branch": "+>",
			"unknown.key": "ignored",
		},
		SpinnerFrames: &SpinnerFramesOverride{Status: []string{"a", "b"}},
	})
	if got := symbols.Preset(); got != SymbolPresetNerdFont {
		t.Fatalf("theme preset = %q", got)
	}
	if got := symbols.Symbol("tree.branch"); got != "+>" {
		t.Fatalf("override tree branch = %q", got)
	}
	if got := symbols.Symbol("unknown.key"); got != "" {
		t.Fatalf("unknown override leaked = %q", got)
	}
	if got := strings.Join(symbols.SpinnerFrames(), ""); got != "ab" {
		t.Fatalf("status frames = %q", got)
	}
	if len(symbols.ActivityFrames()) == 0 {
		t.Fatal("activity frames fell back to empty")
	}
	if !UsesPrivateUse(symbols.Icon("model")) {
		t.Fatalf("nerd-font model icon %q is not private-use", symbols.Icon("model"))
	}
	if got := symbols.ForWidth(20).Preset(); got != SymbolPresetUnicode {
		t.Fatalf("narrow fallback = %q", got)
	}
	if got := symbols.ForWidth(80).Preset(); got != SymbolPresetNerdFont {
		t.Fatalf("ordinary width preset = %q", got)
	}
}

func TestThemeSymbolsEnvironmentAndSettingsPrecedence(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{Preset: "nerd-font"})
	SetSymbolPresetOverride("ascii")
	if got := symbols.Preset(); got != SymbolPresetASCII {
		t.Fatalf("settings override preset = %q", got)
	}
	t.Setenv("OMPIG_SYMBOL_PRESET", "unicode")
	if got := symbols.Preset(); got != SymbolPresetUnicode {
		t.Fatalf("environment preset = %q", got)
	}
	t.Setenv("OMPIG_SYMBOL_PRESET", "nerd")
	t.Setenv("TERM", "dumb")
	if got := symbols.Preset(); got != SymbolPresetASCII {
		t.Fatalf("TERM=dumb fallback = %q", got)
	}
}

func TestThemeSymbolsSettingsOverrideIsLive(t *testing.T) {
	resetSymbolPresetState(t)
	SetSymbolPresetOverride("ascii")
	symbols := NewThemeSymbols(nil)
	if got := symbols.Preset(); got != SymbolPresetASCII {
		t.Fatalf("initial settings preset = %q", got)
	}
	SetSymbolPresetOverride("nerd-font")
	if got := symbols.Preset(); got != SymbolPresetNerdFont {
		t.Fatalf("live settings preset = %q", got)
	}
	SetSymbolPresetOverride("")
	if got := symbols.Preset(); got != SymbolPresetUnicode {
		t.Fatalf("cleared settings preset = %q", got)
	}
}

func TestThemeSymbolsASCIICompatibleGlyphs(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{Preset: "ascii"})
	if UsesPrivateUse(strings.Join([]string{
		symbols.Icon("model"), symbols.FileIcon("main.go"), symbols.Symbol("tree.branch"), strings.Join(symbols.SpinnerFrames(), ""),
	}, "")) {
		t.Fatal("ascii preset emitted private-use glyph")
	}
	if strings.ContainsAny(symbols.Symbol("tree.branch")+symbols.Box().TopLeft, "├╭") {
		t.Fatalf("ascii structural glyphs are not ASCII: %q %q", symbols.Symbol("tree.branch"), symbols.Box().TopLeft)
	}
	if got := symbols.Ellipsis(); got != "..." {
		t.Fatalf("ascii ellipsis = %q", got)
	}
}

func TestThemeFileSymbolsValidationAndResolution(t *testing.T) {
	raw, err := builtinThemes.ReadFile("theme_dark.json")
	if err != nil {
		t.Fatal(err)
	}
	var theme map[string]any
	if err := json.Unmarshal(raw, &theme); err != nil {
		t.Fatal(err)
	}
	theme["symbols"] = map[string]any{
		"preset":        "nerd-font",
		"overrides":     map[string]any{"tree.branch": "+>"},
		"spinnerFrames": []any{"1", "2"},
	}
	data, err := json.Marshal(theme)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "symbols.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadThemeFromPath(path, TerminalColorModeTrueColor)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Symbols == nil {
		t.Fatal("theme symbols were not resolved")
	}
	if got := loaded.Symbols.Preset(); got != SymbolPresetNerdFont {
		t.Fatalf("loaded preset = %q", got)
	}
	if got := loaded.Symbols.Symbol("tree.branch"); got != "+>" {
		t.Fatalf("loaded override = %q", got)
	}
	if got := strings.Join(loaded.Symbols.SpinnerFrames(), ""); got != "12" {
		t.Fatalf("loaded frames = %q", got)
	}
}

func TestThemeFileRejectsInvalidSymbols(t *testing.T) {
	raw, err := builtinThemes.ReadFile("theme_dark.json")
	if err != nil {
		t.Fatal(err)
	}
	var theme map[string]any
	if err := json.Unmarshal(raw, &theme); err != nil {
		t.Fatal(err)
	}
	theme["symbols"] = map[string]any{"preset": "wingdings"}
	data, err := json.Marshal(theme)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bad-symbols.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadThemeFromPath(path, TerminalColorModeTrueColor); err == nil || !strings.Contains(err.Error(), "/symbols/preset") {
		t.Fatalf("invalid preset error = %v", err)
	}
}

func TestToolAndFileIcons(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{Preset: "nerd-font"})
	for _, name := range []string{"bash", "read", "write", "edit", "grep", "find", "ls", "todo", "web_search", "webSearch"} {
		if got := symbols.ToolIcon(name); got == "" {
			t.Fatalf("ToolIcon(%q) empty", name)
		}
	}
	if got := symbols.FileIcon("main.go"); !UsesPrivateUse(got) || got == "" {
		t.Fatalf("Go file icon = %q", got)
	}
	if got := symbols.FileIcon("Dockerfile"); !UsesPrivateUse(got) || got == "" {
		t.Fatalf("Dockerfile icon = %q", got)
	}
	if got := symbols.FileIcon("README"); got != "" {
		t.Fatalf("extensionless unknown file icon = %q", got)
	}
}

func TestSymbolGlyphCellWidths(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{Preset: "nerd-font"})
	glyphs := []string{
		symbols.Icon("model"), symbols.Icon("branch"), symbols.Icon("folder"),
		symbols.Symbol("sep.powerlineThin"), symbols.ToolIcon("bash"), symbols.FileIcon("main.go"),
	}
	glyphs = append(glyphs, symbols.SpinnerFrames()...)
	glyphs = append(glyphs, symbols.ActivityFrames()...)
	for _, glyph := range glyphs {
		if glyph == "" {
			continue
		}
		if width := widthx.VisibleWidth(glyph); width != 1 {
			t.Fatalf("glyph %q width = %d, want 1", glyph, width)
		}
	}
}

func TestFileSuggestionLabelIsNerdFontOnlyAndNarrowSafe(t *testing.T) {
	resetSymbolPresetState(t)
	if got := fileSuggestionLabel("main.go", "main.go", false, 80); got != "main.go" {
		t.Fatalf("unicode picker label = %q", got)
	}
	SetSymbolPresetOverride("nerd-font")
	decorated := fileSuggestionLabel("main.go", "main.go", false, 80)
	if decorated == "main.go" || !UsesPrivateUse(decorated) {
		t.Fatalf("nerd-font picker label = %q", decorated)
	}
	if got := fileSuggestionLabel("main.go", "main.go", false, 20); got != "main.go" {
		t.Fatalf("narrow picker label = %q", got)
	}
	if got := fileSuggestionLabel("cmd/", "cmd", true, 80); !UsesPrivateUse(got) {
		t.Fatalf("directory picker label = %q", got)
	}
}

func TestUnicodeAndASCIITablesContainNoPrivateUseGlyphs(t *testing.T) {
	for _, preset := range []SymbolPreset{SymbolPresetUnicode, SymbolPresetASCII} {
		for key, glyph := range builtinSymbols.Presets[preset] {
			if UsesPrivateUse(glyph) {
				t.Fatalf("%s %s is private-use %q", preset, key, glyph)
			}
		}
		for _, frames := range [][]string{builtinSymbols.Spinners[preset].Status, builtinSymbols.Spinners[preset].Activity} {
			for _, frame := range frames {
				if UsesPrivateUse(frame) {
					t.Fatalf("%s spinner frame is private-use %q", preset, frame)
				}
			}
		}
	}
}

func TestSearchTreeUsesNerdFontFileIconsOnlyWhenOptedIn(t *testing.T) {
	resetSymbolPresetState(t)
	output := "main.go:3:match\n"
	plain := widthx.StripTerminalSequences(strings.Join(SearchTreeRows("grep", output, TreeListOptions{Width: 80}), "\n"))
	if UsesPrivateUse(plain) || !strings.Contains(plain, "main.go") {
		t.Fatalf("unicode search tree = %q", plain)
	}
	SetSymbolPresetOverride("nerd-font")
	decorated := widthx.StripTerminalSequences(strings.Join(SearchTreeRows("grep", output, TreeListOptions{Width: 80}), "\n"))
	icon := ActiveSymbols().FileIcon("main.go")
	if icon == "" || !strings.Contains(decorated, icon+" main.go") {
		t.Fatalf("nerd-font search tree missing file icon %q: %q", icon, decorated)
	}
	narrow := widthx.StripTerminalSequences(strings.Join(SearchTreeRows("grep", output, TreeListOptions{Width: 20}), "\n"))
	if UsesPrivateUse(narrow) {
		t.Fatalf("narrow search tree emitted private-use glyph: %q", narrow)
	}
}

func TestSelectListCursorWidthIsStableAcrossPresets(t *testing.T) {
	resetSymbolPresetState(t)
	for _, preset := range []string{"unicode", "ascii", "nerd-font"} {
		SetSymbolPresetOverride(preset)
		list := NewSelectList([]SelectItem{{Value: "one", Label: "one"}, {Value: "two", Label: "two"}}, 2, GetSelectListTheme(), SelectListLayoutOptions{})
		for _, row := range list.Render(30) {
			if got := widthx.VisibleWidth(row); got > 30 {
				t.Fatalf("%s row width = %d: %q", preset, got, row)
			}
		}
		selected := widthx.StripTerminalSequences(list.Render(30)[0])
		list.SetSelectedIndex(1)
		unselected := widthx.StripTerminalSequences(list.Render(30)[0])
		selectedAt := widthx.VisibleWidth(selected[:strings.Index(selected, "one")])
		unselectedAt := widthx.VisibleWidth(unselected[:strings.Index(unselected, "one")])
		if selectedAt != unselectedAt {
			t.Fatalf("%s cursor shifts label: selected %q unselected %q", preset, selected, unselected)
		}
	}
}

func TestStructuralSymbolOverridesFallBackUnlessSingleCell(t *testing.T) {
	resetSymbolPresetState(t)
	symbols := NewThemeSymbols(&ThemeSymbolsJSON{Overrides: map[string]string{
		"tree.folded":         "",
		"tree.unfolded":       "wide",
		"tree.horizontal":     "══",
		"boxRound.horizontal": "══",
	}})
	if got := symbols.Symbol("tree.folded"); got != "⊞" {
		t.Fatalf("empty tree folded fallback = %q", got)
	}
	if got := symbols.Symbol("tree.unfolded"); got != "⊟" {
		t.Fatalf("wide tree unfolded fallback = %q", got)
	}
	if got := symbols.Symbol("tree.horizontal"); got != "─" {
		t.Fatalf("wide tree horizontal fallback = %q", got)
	}
	if got := symbols.Box().Horizontal; got != "─" {
		t.Fatalf("wide box horizontal fallback = %q", got)
	}
}

func TestThemeFileRejectsNonSingleCellStructuralOverrides(t *testing.T) {
	raw, err := builtinThemes.ReadFile("theme_dark.json")
	if err != nil {
		t.Fatal(err)
	}
	var theme map[string]any
	if err := json.Unmarshal(raw, &theme); err != nil {
		t.Fatal(err)
	}
	theme["symbols"] = map[string]any{"overrides": map[string]any{"tree.folded": ""}}
	data, err := json.Marshal(theme)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bad-structural-symbols.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadThemeFromPath(path, TerminalColorModeTrueColor); err == nil || !strings.Contains(err.Error(), "exactly one terminal cell") {
		t.Fatalf("structural override error = %v", err)
	}
}

type symbolProbeComponent struct{ BaseComponent }

func (c *symbolProbeComponent) Render(width int) []string {
	return []string{SymbolsForWidth(width).Symbol("status.success")}
}

func TestContainerRendersUpdatedSymbolPresetWithoutManualChildInvalidation(t *testing.T) {
	resetSymbolPresetState(t)
	container := NewContainer(&symbolProbeComponent{})
	if got := container.Render(80)[0]; got != "✔" {
		t.Fatalf("unicode probe = %q", got)
	}
	SetSymbolPresetOverride("nerd-font")
	if got := container.Render(80)[0]; got != "\uf00c" {
		t.Fatalf("cached probe after live preset change = %q", got)
	}
}
