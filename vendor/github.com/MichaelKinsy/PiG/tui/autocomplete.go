package tui

// Slash-command autocomplete suggestions.
//
// Mirrors the slash-command slice of upstream
// `.upstream/current/packages/tui/src/autocomplete.ts` (783 LOC).
// The full combined provider (slash + `@<file>` + force-on-Tab naked
// path completion) lives in `file_autocomplete.go`.
//
// Single-source-of-truth notes:
//   - The slash registry comes from `internal/codingagent/slash_commands.go::BuiltinSlashCommands()`.
//     Editor wiring imports it via the host (interactive.go) and converts
//     to `[]tui.SlashCommand` so the tui package stays free of agent deps.
//   - Argument completion for `/model` is attached at the host level
//     (interactive.go) using `ReachableProviders()` ∩ `AuthenticatedProviders()`,
//
// mirroring the picker's default `scoped` view.

import (
	"context"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// AutocompleteItem is one popup row.
type AutocompleteItem struct {
	Value       string // text inserted at cursor on accept
	Label       string // displayed primary text
	Description string // optional secondary text (dim)
	filePath    string
	fileDir     bool
}

// AutocompleteSuggestions is the provider return shape. Prefix is the
// buffer slice the popup is matching against: applyCompletion uses
// its length to know how many chars to replace.
type AutocompleteSuggestions struct {
	Items  []AutocompleteItem
	Prefix string
}

// SlashCommand is the autocomplete-side view of a registered slash
// command. Matches upstream's `SlashCommand` interface in
// autocomplete.ts. GetArgumentCompletions is optional; nil means
// the command takes no completable arguments.
//
// A SlashCommand also stands for the other member of upstream's `SlashCommand | AutocompleteItem` list: an entry with no Name and a Value is an AutocompleteItem
// (autocomplete.ts:304,308, `"name" in cmd ? cmd.name : cmd.value`); its Label is not read, and it takes no arguments.
type SlashCommand struct {
	Name string
	// Value and Label are the AutocompleteItem form of an entry: Value names the command when Name is empty.
	Value       string
	Label       string
	Description string
	// Keywords are purpose words a query may name instead of the command: /new
	// carries "clear", so typing "clear" still finds it. They extend matching
	// and the row's label only; no keyword dispatches like a name or alias.
	// pig divergence (D235): upstream matches and lists command names only.
	Keywords               []string
	ArgumentHint           string
	GetArgumentCompletions func(argPrefix string) []AutocompleteItem
	// AwaitArgumentCompletions is the Promise-returning form. The editor invokes it on its owned query worker, not while reading/rendering input.
	AwaitArgumentCompletions func(argPrefix string) ([]AutocompleteItem, error)
}

// commandName is the name the command list matches: Name, or an AutocompleteItem entry's Value (autocomplete.ts:344-345,382).
func (c SlashCommand) commandName() string {
	if c.Name != "" {
		return c.Name
	}
	return c.Value
}

// SearchText is the text a command-name query matches: the bare command name
// plus its keywords, so a purpose word ("clear" for /new) finds the command.
func (c SlashCommand) SearchText() string {
	name := strings.TrimPrefix(c.commandName(), "skill:")
	if len(c.Keywords) == 0 {
		return name
	}
	return name + " " + strings.Join(c.Keywords, " ")
}

// displayLabel is the popup row's primary text: the command name with its keywords in parentheses.
func (c SlashCommand) displayLabel() string {
	name := c.commandName()
	if len(c.Keywords) == 0 {
		return name
	}
	return name + " (" + strings.Join(c.Keywords, ", ") + ")"
}

// AutocompleteSuggestionOptions is the `{ signal, force }` options bag of upstream getSuggestions (autocomplete.ts:281); the signal is the context.
type AutocompleteSuggestionOptions struct {
	// Force is Tab completion with the popup closed: naked path completion is offered even when the prefix does not look path-like yet.
	Force bool
}

// AutocompleteProvider supplies the local synchronous portion of a query. Deferred callbacks and filesystem searches are captured by AsyncSuggestionPlanner and AsyncFileSearcher; extension chains use AsyncAutocompleteProvider.
type AutocompleteProvider interface {
	// GetSuggestions returns suggestions for the given buffer state.
	// Return nil when no popup should be shown (no match, wrong context).
	GetSuggestions(ctx context.Context, lines []string, cursorLine, cursorCol int, options AutocompleteSuggestionOptions) *AutocompleteSuggestions

	// ApplyCompletion edits the buffer to insert `item.Value` in place
	// of the trailing `prefix`. Returns the new buffer + cursor.
	ApplyCompletion(lines []string, cursorLine, cursorCol int, item AutocompleteItem, prefix string) (newLines []string, newLine, newCol int)
}

// SlashOnlyProvider serves command names and their immediate or awaited argument completions. It does not perform path or attachment completion.
type SlashOnlyProvider struct {
	Commands []SlashCommand
}

// NewSlashOnlyProvider constructs a provider over the given command list.
func NewSlashOnlyProvider(cmds []SlashCommand) *SlashOnlyProvider {
	return &SlashOnlyProvider{Commands: cmds}
}

// GetSuggestions implements AutocompleteProvider. Three cases:
//
//  1. A trailing slash token inside prose → fuzzy-filter skill names only.
//  2. A leading `/<partial>` (no space) → fuzzy-filter all command names.
//  3. `/<cmd> <argPrefix>` → delegate to the matched argument completer.
//  4. Other text → return nil (popup off).
//
// Mirrors `CombinedAutocompleteProvider.getSuggestions` slash branch
// (autocomplete.ts:262-342): minus the `@`/path branches.
func (p *SlashOnlyProvider) GetSuggestions(ctx context.Context, lines []string, cursorLine, cursorCol int, options AutocompleteSuggestionOptions) *AutocompleteSuggestions {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return nil
	}
	line := lines[cursorLine]
	if cursorCol > len(line) {
		cursorCol = len(line)
	}
	// The slash-command path applies when the current line up to the cursor starts with `/` after leading whitespace (autocomplete.ts:338-339, #10218).
	before := widthx.JSTrimStart(line[:cursorCol])
	// Only skills may complete within prose; built-in commands retain their leading position.
	midPrompt := false
	if token, ok := trailingSkillSlash(line[:cursorCol]); ok && (token != before || strings.TrimSpace(strings.Join(lines[:cursorLine], "\n")) != "") {
		if !AllowsSkillTokens(strings.Join(lines, "\n")) {
			// A context that forbids skill tokens (shell input, another command's
			// arguments) still gets that command's own argument completion: leave
			// `before` as the whole trimmed line and fall through to the argument
			// branch below, which only matches a registered command name.
			return p.argumentCompletions(before)
		}
		before, midPrompt = token, true
	}
	if !strings.HasPrefix(before, "/") {
		return nil
	}

	if !strings.Contains(before, " ") {
		// `/partial`: name completion.
		prefix := before[1:] // strip leading "/"
		type item struct {
			cmd SlashCommand
			idx int
		}
		all := make([]item, 0, len(p.Commands))
		for i, c := range p.Commands {
			if midPrompt && !strings.HasPrefix(c.commandName(), "skill:") {
				continue
			}
			all = append(all, item{cmd: c, idx: i})
		}
		// Upstream autocomplete.ts matches skill commands by their bare name
		// first, then by their full skill: name, so `/skill` lists skills whose
		// names lack its letters and `/skbra` still finds skill:brainstorm.
		// A builtin also matches its keywords, so `/clea` finds /new (clear).
		bareNameMatches := FuzzyFilter(all, prefix, func(it item) string {
			return it.cmd.SearchText()
		})
		bareNameMatched := make(map[int]bool, len(bareNameMatches))
		for _, match := range bareNameMatches {
			bareNameMatched[match.idx] = true
		}
		var fullNameCandidates []item
		for _, it := range all {
			if strings.HasPrefix(it.cmd.commandName(), "skill:") && !bareNameMatched[it.idx] {
				fullNameCandidates = append(fullNameCandidates, it)
			}
		}
		fullNameOnlyMatches := FuzzyFilter(fullNameCandidates, prefix, func(it item) string { return it.cmd.commandName() })
		filtered := slices.Concat(bareNameMatches, fullNameOnlyMatches)
		if len(filtered) == 0 {
			return nil
		}
		out := make([]AutocompleteItem, 0, len(filtered))
		for _, f := range filtered {
			desc := f.cmd.Description
			if f.cmd.ArgumentHint != "" {
				if desc == "" {
					desc = f.cmd.ArgumentHint
				} else {
					desc = f.cmd.ArgumentHint + " — " + desc
				}
			}
			out = append(out, AutocompleteItem{
				Value:       f.cmd.commandName(),
				Label:       f.cmd.displayLabel(),
				Description: desc,
			})
		}
		return &AutocompleteSuggestions{Items: out, Prefix: before}
	}

	return p.argumentCompletions(before)
}

// argumentCompletions is the `/<cmd> <args>` branch: it delegates to the
// matched command's synchronous completer. It returns nil for text that is not
// a registered command with an argument prefix, so a caller can use it as the
// fallback for a slash token whose command names are not offered.
func (p *SlashOnlyProvider) argumentCompletions(before string) *AutocompleteSuggestions {
	name, argText, ok := slashArgumentPrefix(before)
	if !ok {
		return nil
	}
	for _, c := range p.Commands {
		if c.commandName() != name {
			continue
		}
		if c.GetArgumentCompletions == nil {
			return nil
		}
		items := c.GetArgumentCompletions(argText)
		if len(items) == 0 {
			return nil
		}
		return &AutocompleteSuggestions{Items: items, Prefix: argText}
	}
	return nil
}

// slashArgumentPrefix splits `/<cmd> <args>` after leading whitespace into the command name and argument text.
func slashArgumentPrefix(before string) (string, string, bool) {
	before = widthx.JSTrimStart(before)
	if !strings.HasPrefix(before, "/") {
		return "", "", false
	}
	space := strings.IndexByte(before, ' ')
	if space < 0 {
		return "", "", false
	}
	return before[1:space], before[space+1:], true
}

// SuggestionTask captures a Promise-returning command callback without invoking it on the input loop.
func (p *SlashOnlyProvider) SuggestionTask(lines []string, line, col int, _ bool) (string, func(context.Context) ([]AutocompleteItem, error), bool) {
	if line < 0 || line >= len(lines) || col < 0 {
		return "", nil, false
	}
	name, prefix, ok := slashArgumentPrefix(lines[line][:min(col, len(lines[line]))])
	if !ok {
		return "", nil, false
	}
	for _, command := range p.Commands {
		if command.commandName() == name && command.AwaitArgumentCompletions != nil {
			return prefix, func(ctx context.Context) ([]AutocompleteItem, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return command.AwaitArgumentCompletions(prefix)
			}, true
		}
	}
	return "", nil, false
}

// ApplyCompletion replaces the trailing `prefix` chars of the current
// line with the completion text. Three behaviors:
//
//   - Slash-name completion (prefix starts with `/`, no space, at line
//     start): inserts `/<value> ` (note trailing space). Cursor lands
//     after the space. Mirrors autocomplete.ts:368-385.
//   - Argument completion (prefix is the arg text, line contains
//     `/cmd `): inserts `value` at cursor. No trailing space.
//   - Other (defensive fallthrough): same as argument completion.
func (p *SlashOnlyProvider) ApplyCompletion(lines []string, cursorLine, cursorCol int, item AutocompleteItem, prefix string) ([]string, int, int) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return lines, cursorLine, cursorCol
	}
	line := lines[cursorLine]
	if cursorCol > len(line) {
		cursorCol = len(line)
	}
	if len(prefix) > cursorCol {
		// Defensive: prefix longer than what's before cursor. Treat as no-op.
		return lines, cursorLine, cursorCol
	}
	beforePrefix := line[:cursorCol-len(prefix)]
	afterCursor := line[cursorCol:]

	out := make([]string, len(lines))
	copy(out, lines)

	// Slash-name completion: `prefix` starts with `/` and contains no
	// further `/` (i.e. it's `/foo` not `/foo/bar`), and the text
	// before the prefix is empty/whitespace (line start).
	isSlashName := strings.HasPrefix(prefix, "/") &&
		(!strings.Contains(prefix[1:], "/") || strings.HasPrefix(item.Value, "skill:")) &&
		(widthx.JSTrim(beforePrefix) == "" || strings.HasPrefix(item.Value, "skill:"))
	if isSlashName {
		newLine := beforePrefix + "/" + item.Value + " " + afterCursor
		out[cursorLine] = newLine
		return out, cursorLine, len(beforePrefix) + len(item.Value) + 2 // "/" + value + " "
	}

	// Argument completion: replace prefix with value verbatim.
	newLine := beforePrefix + item.Value + afterCursor
	out[cursorLine] = newLine
	return out, cursorLine, len(beforePrefix) + len(item.Value)
}
