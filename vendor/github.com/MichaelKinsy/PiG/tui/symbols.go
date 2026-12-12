package tui

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/term"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// The glyph vocabulary and Nerd Font assignments translate can1357/oh-my-pi's
// packages/tui/src/theme/data/symbols.json (MIT). ompig-slim names the opt-in
// preset "nerd-font"; oh-my-pi's legacy spelling "nerd" remains an input alias.
//
//go:embed symbols.json
var symbolsJSON []byte

// SymbolPreset is one glyph vocabulary. Unicode is the default and is the only
// preset whose ordinary output contains no private-use terminal-font glyphs.
type SymbolPreset string

const (
	SymbolPresetUnicode  SymbolPreset = "unicode"
	SymbolPresetNerdFont SymbolPreset = "nerd-font"
	SymbolPresetASCII    SymbolPreset = "ascii"
)

// AvailableSymbolPresets is the canonical settings order.
func AvailableSymbolPresets() []SymbolPreset {
	return []SymbolPreset{SymbolPresetUnicode, SymbolPresetNerdFont, SymbolPresetASCII}
}

// NormalizeSymbolPreset accepts the canonical names, the oh-my-pi legacy
// "nerd" alias, and explicit off spellings (which mean the Unicode default).
func NormalizeSymbolPreset(value string) (SymbolPreset, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(SymbolPresetUnicode), "off", "none", "default":
		return SymbolPresetUnicode, true
	case string(SymbolPresetNerdFont), "nerd", "nerdfont", "nerd_font":
		return SymbolPresetNerdFont, true
	case string(SymbolPresetASCII):
		return SymbolPresetASCII, true
	default:
		return "", false
	}
}

type symbolDataFile struct {
	Presets  map[SymbolPreset]map[string]string `json:"presets"`
	Spinners map[SymbolPreset]struct {
		Status   []string `json:"status"`
		Activity []string `json:"activity"`
	} `json:"spinners"`
	Languages           map[string]string `json:"languages"`
	CommandIcons        map[string]string `json:"commandIcons"`
	LanguageBrandColors map[string]string `json:"languageBrandColors"`
}

var builtinSymbols = func() symbolDataFile {
	var data symbolDataFile
	if err := json.Unmarshal(symbolsJSON, &data); err != nil {
		panic(err)
	}
	return data
}()

var knownSymbolKeys = func() map[string]struct{} {
	keys := map[string]struct{}{}
	for _, preset := range builtinSymbols.Presets {
		for key := range preset {
			keys[key] = struct{}{}
		}
	}
	return keys
}()

// SpinnerFramesOverride is a theme's symbols.spinnerFrames value. A flat JSON
// array fills both Status and Activity; an object may fill either one.
type SpinnerFramesOverride struct {
	Status   []string
	Activity []string
}

// UnmarshalJSON accepts either a non-empty string array or an object with
// non-empty status/activity string arrays.
func (o *SpinnerFramesOverride) UnmarshalJSON(data []byte) error {
	var frames []string
	if err := json.Unmarshal(data, &frames); err == nil {
		o.Status = append([]string(nil), frames...)
		o.Activity = append([]string(nil), frames...)
		return nil
	}
	var object struct {
		Status   []string `json:"status"`
		Activity []string `json:"activity"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	o.Status = append([]string(nil), object.Status...)
	o.Activity = append([]string(nil), object.Activity...)
	return nil
}

// ThemeSymbolsJSON is the symbols section of a theme file.
type ThemeSymbolsJSON struct {
	Preset        string                 `json:"preset,omitempty"`
	Overrides     map[string]string      `json:"overrides,omitempty"`
	SpinnerFrames *SpinnerFramesOverride `json:"spinnerFrames,omitempty"`
}

func cloneThemeSymbolsJSON(in *ThemeSymbolsJSON) *ThemeSymbolsJSON {
	if in == nil {
		return nil
	}
	out := *in
	out.Overrides = make(map[string]string, len(in.Overrides))
	for key, value := range in.Overrides {
		out.Overrides[key] = value
	}
	if in.SpinnerFrames != nil {
		frames := *in.SpinnerFrames
		frames.Status = append([]string(nil), in.SpinnerFrames.Status...)
		frames.Activity = append([]string(nil), in.SpinnerFrames.Activity...)
		out.SpinnerFrames = &frames
	}
	return &out
}

// BoxGlyphs is one box-drawing vocabulary.
type BoxGlyphs struct {
	TopLeft, TopRight, BottomLeft, BottomRight string
	Horizontal, Vertical                       string
	TeeDown, TeeUp, TeeLeft, TeeRight, Cross   string
}

// ThemeSymbols resolves the active preset, a theme's per-key overrides, and
// its spinner frames through one table. The effective preset is read when a
// glyph is requested, so changing the settings override applies to a live TUI
// without rebuilding cached components.
type ThemeSymbols struct {
	themePreset                  SymbolPreset
	overrides                    map[string]string
	statusFrames, activityFrames []string
	forcedPreset                 SymbolPreset
}

// NewThemeSymbols resolves a theme file's symbols section.
func NewThemeSymbols(config *ThemeSymbolsJSON) *ThemeSymbols {
	preset := SymbolPresetUnicode
	if config != nil && config.Preset != "" {
		if parsed, ok := NormalizeSymbolPreset(config.Preset); ok {
			preset = parsed
		}
	}
	symbols := &ThemeSymbols{
		themePreset: preset,
		overrides:   make(map[string]string),
	}
	if config == nil {
		return symbols
	}
	for key, value := range config.Overrides {
		if _, known := knownSymbolKeys[key]; known {
			symbols.overrides[key] = value
		}
	}
	if config.SpinnerFrames != nil {
		symbols.statusFrames = append([]string(nil), config.SpinnerFrames.Status...)
		symbols.activityFrames = append([]string(nil), config.SpinnerFrames.Activity...)
	}
	return symbols
}

type settingsSymbolPresetState struct {
	preset     SymbolPreset
	present    bool
	generation uint64
}

var (
	// settingsSymbolPreset publishes the mutable preset and its generation in
	// one immutable state, so a renderer never pairs a new preset with an old
	// cache generation.
	settingsSymbolPreset   atomic.Pointer[settingsSymbolPresetState]
	settingsSymbolPresetMu sync.Mutex
)

func settingsSymbolPresetSnapshot() (preset SymbolPreset, present bool, generation uint64) {
	state := settingsSymbolPreset.Load()
	if state == nil {
		return "", false, 0
	}
	return state.preset, state.present, state.generation
}

func currentSymbolPresetGeneration() uint64 {
	_, _, generation := settingsSymbolPresetSnapshot()
	return generation
}

// SetSymbolPresetOverride installs the process-wide settings override. An
// empty or invalid value clears it. Environment variables still outrank this
// settings value for one process invocation.
func SetSymbolPresetOverride(value string) {
	preset, ok := NormalizeSymbolPreset(value)
	settingsSymbolPresetMu.Lock()
	defer settingsSymbolPresetMu.Unlock()
	previous, hadPrevious, generation := settingsSymbolPresetSnapshot()
	present := value != "" && ok
	if hadPrevious == present && (!present || previous == preset) {
		return
	}
	settingsSymbolPreset.Store(&settingsSymbolPresetState{preset: preset, present: present, generation: generation + 1})
}

// SymbolPresetOverride reports the explicit non-theme selection: first the
// process environment, then the live settings value.
func SymbolPresetOverride() (SymbolPreset, bool) {
	for _, name := range []string{"OMPIG_SYMBOL_PRESET", "PIG_SYMBOL_PRESET"} {
		if value, present := os.LookupEnv(name); present {
			if preset, ok := NormalizeSymbolPreset(value); ok {
				return preset, true
			}
		}
	}
	if override, present, _ := settingsSymbolPresetSnapshot(); present {
		return override, true
	}
	return "", false
}

// dumbTerminalCannotUseNerdFont reports the explicit low-capability terminal
// case. Nerd Font mode is an opt-in visual enhancement, so a dumb terminal gets
// the ASCII compatibility vocabulary even when configuration asks for it.
func dumbTerminalCannotUseNerdFont() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb")
}

// narrowSymbolWidth is the point at which icon prefixes stop being an
// enhancement and start consuming the columns their labels need. Only the
// opt-in Nerd Font preset is demoted; the default Unicode rendering is left
// byte-identical at every width.
const narrowSymbolWidth = 32

func (s *ThemeSymbols) configuredPreset() SymbolPreset {
	if s == nil {
		return SymbolPresetUnicode
	}
	if s.forcedPreset != "" {
		return s.forcedPreset
	}
	if preset, ok := SymbolPresetOverride(); ok {
		return preset
	}
	return s.themePreset
}

// ThemePreset is the preset selected by the theme before a settings or
// environment override and terminal fallback. A theme without symbols selects Unicode.
func (s *ThemeSymbols) ThemePreset() SymbolPreset {
	if s == nil {
		return SymbolPresetUnicode
	}
	return s.themePreset
}

// Preset is the effective preset before width-specific demotion.
func (s *ThemeSymbols) Preset() SymbolPreset {
	preset := s.configuredPreset()
	if preset == SymbolPresetNerdFont && dumbTerminalCannotUseNerdFont() {
		return SymbolPresetASCII
	}
	return preset
}

// ForWidth applies terminal-width fallback. Unicode and ASCII are already
// width-safe, so only an opted-in Nerd Font table is demoted in a very narrow
// terminal.
func (s *ThemeSymbols) ForWidth(width int) *ThemeSymbols {
	if s == nil || width <= 0 || width >= narrowSymbolWidth || s.Preset() != SymbolPresetNerdFont {
		return s
	}
	narrow := *s
	narrow.forcedPreset = SymbolPresetUnicode
	return &narrow
}

var terminalSymbolWidthAt atomic.Int64
var terminalSymbolWidthValue atomic.Int32

// terminalSymbolWidth reads the real terminal width for legacy glyph helpers
// that predate width-aware components. It is cached briefly so a frame does
// not pay one ioctl per glyph.
func terminalSymbolWidth() int {
	now := time.Now().UnixNano()
	if width := terminalSymbolWidthValue.Load(); width != 0 && now-terminalSymbolWidthAt.Load() < int64(50*time.Millisecond) {
		return int(width)
	}
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || width <= 0 {
		width = envTerminalSize("COLUMNS", 80)
	}
	terminalSymbolWidthValue.Store(int32(width))
	terminalSymbolWidthAt.Store(now)
	return width
}

var defaultThemeSymbols = NewThemeSymbols(nil)

func activeThemeSymbols() *ThemeSymbols {
	theme := ActiveTheme()
	if theme == nil || theme.Symbols == nil {
		return defaultThemeSymbols
	}
	return theme.Symbols
}

// ActiveSymbols is the glyph table of the active theme. Widthless legacy
// surfaces still get narrow-terminal fallback from the real terminal size;
// width-aware renderers should use SymbolsForWidth instead.
func ActiveSymbols() *ThemeSymbols {
	return activeThemeSymbols().ForWidth(terminalSymbolWidth())
}

// SymbolsForWidth is the active theme's table with fallback for the width the
// caller is actually rendering at. Unlike ActiveSymbols it does not query the
// process terminal size when that width is known; widthless callers keep the
// legacy terminal-size fallback.
func SymbolsForWidth(width int) *ThemeSymbols {
	if width <= 0 {
		return ActiveSymbols()
	}
	return activeThemeSymbols().ForWidth(width)
}

func presetSymbolTable(preset SymbolPreset) map[string]string {
	if table, ok := builtinSymbols.Presets[preset]; ok {
		return table
	}
	return builtinSymbols.Presets[SymbolPresetUnicode]
}

func structuralSymbolKey(key string) bool {
	switch key {
	case "tree.horizontal", "tree.folded", "tree.unfolded", "sep.powerlineCapLeft", "sep.powerlineCapRight":
		return true
	default:
		return strings.HasPrefix(key, "boxRound.") || strings.HasPrefix(key, "boxSharp.")
	}
}

func validStructuralSymbol(value string) bool {
	return widthx.VisibleWidth(value) == 1
}

// Symbol returns one glyph by dotted key. Unknown keys render empty rather
// than leaking a fallback glyph into a layout that did not ask for one.
func (s *ThemeSymbols) Symbol(key string) string {
	if s == nil {
		return ""
	}
	preset := s.Preset()
	table := presetSymbolTable(preset)
	value, overridden := s.overrides[key]
	if !overridden {
		value = table[key]
	}
	if structuralSymbolKey(key) && !validStructuralSymbol(value) {
		value = builtinSymbols.Presets[SymbolPresetUnicode][key]
		if !validStructuralSymbol(value) {
			return ""
		}
	}
	if preset != SymbolPresetNerdFont && UsesPrivateUse(value) {
		value = table[key]
		if UsesPrivateUse(value) {
			return ""
		}
	}
	return value
}

// Decorated reports whether the user explicitly selected a non-default glyph
// vocabulary. Unicode is deliberately undecorated in legacy chrome so the
// default rendering remains byte-identical; ASCII and Nerd Font are opt-in
// alternatives and may decorate it.
func (s *ThemeSymbols) Decorated() bool { return s.Preset() != SymbolPresetUnicode }

// OptInSymbol resolves key only for an explicitly decorated vocabulary. It
// lets a surface offer richer icons in ASCII/Nerd Font mode without changing
// the Unicode default.
func (s *ThemeSymbols) OptInSymbol(key string) string {
	if !s.Decorated() {
		return ""
	}
	return s.Symbol(key)
}

// OptInIcon is OptInSymbol for an icon name.
func (s *ThemeSymbols) OptInIcon(name string) string {
	if !s.Decorated() {
		return ""
	}
	return s.Icon(name)
}

// Icon resolves a short icon name through icon.*, cmd.*, and the shared
// command-icon aliases, matching oh-my-pi's vocabulary.
func (s *ThemeSymbols) Icon(name string) string {
	if s == nil {
		return ""
	}
	if value := s.Symbol(name); value != "" {
		return value
	}
	if value := s.Symbol("icon." + name); value != "" {
		return value
	}
	if value := s.Symbol("cmd." + name); value != "" {
		return value
	}
	if key, ok := builtinSymbols.CommandIcons[name]; ok {
		return s.Symbol(key)
	}
	return ""
}

var toolNameFolder = strings.NewReplacer("-", "", "_", "", " ", "")

var toolIconKeys = func() map[string]string {
	keys := map[string]string{}
	for key := range builtinSymbols.Presets[SymbolPresetNerdFont] {
		if !strings.HasPrefix(key, "tool.") {
			continue
		}
		name := strings.TrimPrefix(key, "tool.")
		keys[toolNameFolder.Replace(strings.ToLower(name))] = name
	}
	return keys
}()

// OptInToolIcon is ToolIcon only for an explicitly decorated vocabulary. It
// keeps the default Unicode tool chrome free of icons OMP never drew there.
func (s *ThemeSymbols) OptInToolIcon(name string) string {
	if !s.Decorated() {
		return ""
	}
	return s.ToolIcon(name)
}

// ToolIcon resolves the per-tool identity glyph. Unknown tools have no icon.
func (s *ThemeSymbols) ToolIcon(name string) string {
	if s == nil {
		return ""
	}
	trimmed := strings.TrimSpace(name)
	if value := s.Symbol("tool." + trimmed); value != "" {
		return value
	}
	folded := toolNameFolder.Replace(strings.ToLower(trimmed))
	if canonical, ok := toolIconKeys[folded]; ok {
		return s.Symbol("tool." + canonical)
	}
	return ""
}

// LanguageKey maps a language, extension, or file-type name to its lang.* suffix.
func LanguageKey(language string) string {
	return builtinSymbols.Languages[strings.ToLower(strings.TrimSpace(language))]
}

// LangIcon returns the file-type icon for a language or extension name.
func (s *ThemeSymbols) LangIcon(language string) string {
	if s == nil {
		return ""
	}
	key := LanguageKey(language)
	if key == "" {
		return s.Symbol("lang.default")
	}
	return s.Symbol("lang." + key)
}

// FileIcon returns the file-type icon for path. Directory callers should pass
// an empty base name or use Icon("folder") explicitly.
func (s *ThemeSymbols) FileIcon(path string) string {
	base := strings.ToLower(filepath.Base(path))
	if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") {
		return s.LangIcon("dockerfile")
	}
	ext := strings.TrimPrefix(filepath.Ext(base), ".")
	if ext == "" {
		return s.LangIcon("")
	}
	return s.LangIcon(ext)
}

// NerdFileLabel prefixes a file or directory label with its icon in the
// explicit Nerd Font vocabulary. Unicode and ASCII keep their plain labels.
func (s *ThemeSymbols) NerdFileLabel(label, path string, isDirectory bool) string {
	if s == nil || s.Preset() != SymbolPresetNerdFont {
		return label
	}
	icon := s.FileIcon(path)
	if isDirectory {
		icon = s.Icon("folder")
	}
	if icon == "" {
		return label
	}
	return icon + " " + label
}

// LanguageBrandColor is the brand color associated with a lang.* suffix, when
// the symbol data names one.
func LanguageBrandColor(language string) string {
	return builtinSymbols.LanguageBrandColors[LanguageKey(language)]
}

// SpinnerFrames returns the status spinner frames.
func (s *ThemeSymbols) SpinnerFrames() []string {
	if s == nil {
		return builtinSymbols.Spinners[SymbolPresetUnicode].Status
	}
	if len(s.statusFrames) > 0 {
		return s.safeFrames(s.statusFrames, builtinSymbols.Spinners[SymbolPresetUnicode].Status)
	}
	return builtinSymbols.Spinners[s.Preset()].Status
}

// ActivityFrames returns the lower-impact activity spinner frames.
func (s *ThemeSymbols) ActivityFrames() []string {
	if s == nil {
		return builtinSymbols.Spinners[SymbolPresetUnicode].Activity
	}
	if len(s.activityFrames) > 0 {
		return s.safeFrames(s.activityFrames, builtinSymbols.Spinners[SymbolPresetUnicode].Activity)
	}
	return builtinSymbols.Spinners[s.Preset()].Activity
}

func (s *ThemeSymbols) safeFrames(frames, fallback []string) []string {
	if s.Preset() == SymbolPresetNerdFont {
		return frames
	}
	safe := make([]string, 0, len(frames))
	for _, frame := range frames {
		if !UsesPrivateUse(frame) {
			safe = append(safe, frame)
		}
	}
	if len(safe) == 0 {
		return fallback
	}
	return safe
}

// Ellipsis is the truncation marker for the active vocabulary. Unicode and
// Nerd Font use the single-cell ellipsis; ASCII falls back to three dots.
func (s *ThemeSymbols) Ellipsis() string {
	if value := s.Symbol("text.ellipsis"); value != "" {
		return value
	}
	return "…"
}

func (s *ThemeSymbols) box(corners string) BoxGlyphs {
	return BoxGlyphs{
		TopLeft: s.Symbol(corners + ".topLeft"), TopRight: s.Symbol(corners + ".topRight"),
		BottomLeft: s.Symbol(corners + ".bottomLeft"), BottomRight: s.Symbol(corners + ".bottomRight"),
		Horizontal: s.Symbol(corners + ".horizontal"), Vertical: s.Symbol(corners + ".vertical"),
		TeeDown: s.Symbol("boxSharp.teeDown"), TeeUp: s.Symbol("boxSharp.teeUp"),
		TeeLeft: s.Symbol("boxSharp.teeLeft"), TeeRight: s.Symbol("boxSharp.teeRight"),
		Cross: s.Symbol("boxSharp.cross"),
	}
}

// Box returns rounded box glyphs.
func (s *ThemeSymbols) Box() BoxGlyphs { return s.box("boxRound") }

// SharpBox returns square box glyphs.
func (s *ThemeSymbols) SharpBox() BoxGlyphs { return s.box("boxSharp") }

// UsesPrivateUse reports whether text contains a Unicode private-use glyph.
func UsesPrivateUse(text string) bool {
	for _, r := range text {
		if IsPrivateUseRune(r) {
			return true
		}
	}
	return false
}

// IsPrivateUseRune reports the basic and supplementary private-use areas used
// by patched terminal fonts.
func IsPrivateUseRune(r rune) bool {
	return r >= 0xE000 && r <= 0xF8FF || r >= 0xF0000 && r <= 0xFFFFD || r >= 0x100000 && r <= 0x10FFFD
}
