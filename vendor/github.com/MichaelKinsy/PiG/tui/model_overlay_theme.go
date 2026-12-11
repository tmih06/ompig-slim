package tui

// ModelOverlayTheme returns the palette the model catalog and role chrome paint
// with. Model surfaces are part of the same TUI as the transcript, so they use
// the active theme rather than projecting a separate fixed palette over the
// stock themes.
func ModelOverlayTheme() *Theme { return modelOverlayTheme() }

func modelOverlayTheme() *Theme { return ActiveTheme() }
