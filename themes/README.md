# Optional themes

These 101 palettes are repository assets, not embedded in the binary or installed
by default. The built-in themes are `system`, `dark`, and `light`; the default
follows the terminal's light/dark appearance.

From a checkout, try one for a single run:

```sh
ompig-slim --theme ./themes/titanium.json --use-theme titanium
```

Install only the palettes you want into your agent profile:

```sh
mkdir -p ~/.pi/agent/themes
cp themes/titanium.json ~/.pi/agent/themes/
```

Then select `titanium` in `/settings`, or run
`ompig-slim --use-theme titanium`. Use your configured agent directory instead
of `~/.pi/agent` when you have overridden it. To install the whole collection:

```sh
cp themes/*.json ~/.pi/agent/themes/
```


## Nerd Font icons

The optional `dark-terminal-nerd` palette exercises the theme `symbols` table and
selects the `nerd-font` glyph preset. Nerd Font icons are never inferred from the
terminal and are never the default: choose **Symbol preset** in `/settings`, set
`"symbolPreset": "nerd-font"` in `settings.json`, use a theme whose `symbols`
section selects it, or set `OMPIG_SYMBOL_PRESET=nerd-font` for one process. The
other presets are `unicode` (the default) and `ascii`.

Install a patched font from [Nerd Fonts](https://www.nerdfonts.com/font-downloads)
(for example JetBrainsMono Nerd Font or MesloLGS NF), then select that font in the
terminal emulator itself and restart the terminal. ompig-slim cannot detect which
font the terminal uses. If icons appear as empty boxes or `?` replacement glyphs,
the active terminal font is not a Nerd Font or the multiplexer is stripping the
glyphs; switch the font, update tmux/terminal support for UTF-8, or choose the
`unicode` or `ascii` preset. `TERM=dumb` and very narrow rendering fall back to
compatibility glyphs automatically, and the `unicode` default does not emit
private-use Nerd Font codepoints. In the `nerd-font` preset the footer is drawn
as a rounded powerline status bar on the theme's optional `statusLineBg`;
themes without that token use their `userMessageBg` surface, while the other
presets leave the footer unfilled.

A custom theme can opt in without a settings override:

```json
{
  "symbols": {
    "preset": "nerd-font",
    "overrides": {
      "tree.branch": "├─"
    },
    "spinnerFrames": {
      "status": ["◐", "◓", "◑", "◒"]
    }
  }
}
```

`overrides` names one glyph-table key, and `spinnerFrames` accepts either that
object or one flat array applied to both spinner families.

An existing saved selection such as `titanium` now requires installing its file.
An unavailable selection uses the existing system-theme fallback; choose `dark`
or `light` in `/settings` if you do not want to install a palette.

The files are the individual documents from oh-my-pi's
`packages/tui/src/theme/defaults.json`, distributed under MIT. See the root
[LICENSE](../LICENSE) and [NOTICE](../NOTICE). No installer or executable extension
is needed; these files use the normal custom-theme loader.
