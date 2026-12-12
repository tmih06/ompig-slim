package codingagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

func TestSettingsSymbolPresetRoundTrip(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	sm := NewSettingsManager(cwd, agentDir)
	if got := sm.GetSymbolPreset(); got != "" {
		t.Fatalf("initial symbol preset = %q", got)
	}
	if err := sm.SetSymbolPreset(tui.SymbolPresetNerdFont); err != nil {
		t.Fatal(err)
	}
	if got := sm.GetSymbolPreset(); got != tui.SymbolPresetNerdFont {
		t.Fatalf("symbol preset = %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if got := stored["symbolPreset"]; got != "nerd-font" {
		t.Fatalf("stored symbolPreset = %v in %s", got, raw)
	}
	reloaded := NewSettingsManager(cwd, agentDir)
	if got := reloaded.GetSymbolPreset(); got != tui.SymbolPresetNerdFont {
		t.Fatalf("reloaded symbol preset = %q", got)
	}
	if err := sm.SetSymbolPreset(""); err != nil {
		t.Fatal(err)
	}
	if got := sm.GetSymbolPreset(); got != "" {
		t.Fatalf("cleared symbol preset = %q", got)
	}
}

func TestSettingsSymbolPresetRejectsAndIgnoresInvalidValues(t *testing.T) {
	sm := NewInMemorySettingsManager(Settings{})
	if err := sm.SetSymbolPreset("wingdings"); err == nil {
		t.Fatal("invalid preset accepted")
	}
	if err := sm.UpdateGlobal(func(s *Settings) { s.SymbolPreset = "wingdings" }); err != nil {
		t.Fatal(err)
	}
	if got := sm.GetSymbolPreset(); got != "" {
		t.Fatalf("invalid stored preset = %q", got)
	}
}

func TestApplySymbolPresetSettingPersistsAndRepaintsLiveGlyphs(t *testing.T) {
	tui.SetSymbolPresetOverride("")
	t.Cleanup(func() { tui.SetSymbolPresetOverride("") })
	dir := t.TempDir()
	sm := NewSettingsManager(dir, filepath.Join(dir, "agent"))
	if err := applySymbolPresetSetting(sm, tui.SymbolPresetNerdFont); err != nil {
		t.Fatal(err)
	}
	if got := tui.NewThemeSymbols(nil).Preset(); got != tui.SymbolPresetNerdFont {
		t.Fatalf("live preset after settings write = %q", got)
	}
	if got := sm.GetSymbolPreset(); got != tui.SymbolPresetNerdFont {
		t.Fatalf("persisted preset = %q", got)
	}
}

func TestSyncSymbolPresetOverrideUsesReloadedMergedSettings(t *testing.T) {
	tui.SetSymbolPresetOverride("")
	t.Cleanup(func() { tui.SetSymbolPresetOverride("") })
	cwd := t.TempDir()
	agentDir := t.TempDir()
	sm := NewSettingsManager(cwd, agentDir)
	if err := applySymbolPresetSetting(sm, tui.SymbolPresetASCII); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"symbolPreset":"nerd-font"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sm.Reload()
	syncSymbolPresetOverride(sm)
	if got := tui.NewThemeSymbols(nil).Preset(); got != tui.SymbolPresetNerdFont {
		t.Fatalf("reloaded live preset = %q", got)
	}
}

func TestApplySymbolPresetSettingHonorsProjectPrecedence(t *testing.T) {
	tui.SetSymbolPresetOverride("")
	t.Cleanup(func() { tui.SetSymbolPresetOverride("") })
	cwd := t.TempDir()
	agentDir := t.TempDir()
	projectDir := filepath.Join(cwd, ".pi")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "settings.json"), []byte(`{"symbolPreset":"ascii"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sm := NewSettingsManager(cwd, agentDir)
	if err := applySymbolPresetSetting(sm, tui.SymbolPresetNerdFont); err != nil {
		t.Fatal(err)
	}
	if got := sm.GetSymbolPreset(); got != tui.SymbolPresetASCII {
		t.Fatalf("merged project preset = %q", got)
	}
	if got := tui.NewThemeSymbols(nil).Preset(); got != tui.SymbolPresetASCII {
		t.Fatalf("live preset bypassed project precedence: %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if got := stored["symbolPreset"]; got != "nerd-font" {
		t.Fatalf("global symbolPreset = %v in %s", got, raw)
	}
}
