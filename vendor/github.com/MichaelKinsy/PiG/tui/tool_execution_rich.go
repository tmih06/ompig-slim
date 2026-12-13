package tui

// Ports OMP's tool card rendering:
//
//	packages/tui/src/render/status-line.ts   renderStatusLine
//	packages/tui/src/render/output-block.ts  renderOutputBlock
//	packages/tui/src/render/render-utils.ts  formatStatusIcon, formatExpandHint, formatMoreItems
//	packages/tui/src/tools/bash.ts           createShellRenderer
//
// A card is an output block: a rounded frame whose top bar carries the tool's
// status line, optional labelled sections, and a bottom bar carrying facts.
//
//	╭── ✔ Bash: go test ./... · 0.4s ────────────╮
//	│ $ go test ./...                            │
//	├── Output ─────────────────────────────────┤
//	│ ok                                         │
//	╰────────────────────────────────────────────╯
//
// Tools whose body is content rather than a result stream (read, write, edit,
// grep, find, ls, search) have no labelled section: their body follows the
// status line directly, matching OMP's inline renderers.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/internal/text"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

const (
	richCapWidth = 3  // output-block.ts `cap`: the horizontal run after a corner
	richMinWidth = 10 // narrower panes fall back to the plain card
)

// richToolName is OMP's status-line title for a tool.
func richToolName(name string) string {
	switch name {
	case "bash", "powershell":
		return "Bash"
	case "read":
		return "Read"
	case "write":
		return "Write"
	case "edit":
		return "Edit"
	case "grep":
		return "Grep"
	case "find":
		return "Find"
	case "ls":
		return "List"
	case "web_search":
		return "Web Search"
	case "codemode":
		return "Codemode"
	case "todo":
		return "Todo"
	case "new_subagent", "subagent":
		return "Subagent"
	default:
		return name
	}
}

// richInline reports whether a tool is OMP's `inline: true`: its card is the
// status line plus the disclosed body, with no frame. These are the renderers
// whose collapsed form is the one-row head — read.ts, grep.ts, find.ts and
// glob.ts. write.ts and edit.ts return framed boxes, so they keep the block.
func richInline(name string) bool {
	switch name {
	case "read", "grep", "find", "ls", "todo":
		return true
	}
	return false
}

// richOutputSection reports whether a tool draws a labelled Output section.
// Only the shell keeps its command in one section and its result stream in
// another; every other tool's body follows its status line directly, as OMP's
// inline renderers draw them.
func richOutputSection(name string) bool {
	return name == "bash" || name == "powershell"
}

// richSpinnerInterval is how long one spinner frame shows, matching
// DefaultLoaderIntervalMs so a card's spinner runs at the loader's cadence.
const richSpinnerInterval = DefaultLoaderIntervalMs * time.Millisecond

// richStatusIcon is formatStatusIcon: a spinner while the tool is unfinished,
// then the settled glyph for its outcome.
//
// A card exists from the moment its call starts streaming and is only marked
// started when its arguments finish, so the wait before execution is just as
// real as the wait during it: the model is still writing the arguments. Both
// animate the same the active activity spinner, so the icon is never a still picture of
// progress. Frames in each preset have one consistent cell width, so the title
// keeps its column across the switch from pending to running.
func (c *ToolExecutionComponent) richStatusIcon(now time.Time, symbols *ThemeSymbols) (string, string) {
	if c.State == ToolStateRunning {
		// Before execution the card's own creation is the clock: it goes away
		// with the card, so nothing has to be reset when the card is reused.
		since, role := c.StartedAt, "accent"
		if since.IsZero() {
			since, role = c.createdAt, "muted" // status.pending
		}
		frames := symbols.SpinnerFrames()
		if len(frames) == 0 {
			return "", role
		}
		return frames[int(max(0, now.Sub(since))/richSpinnerInterval)%len(frames)], role
	}
	switch {
	case c.aborted:
		return symbols.Symbol("status.error"), "error"
	case c.State == ToolStateError:
		return symbols.Symbol("status.error"), "error"
	default:
		return symbols.Symbol("status.success"), "success"
	}
}

// richElapsed is the settled or live duration the status line shows. A running
// card reads its own clock; a settled one prefers the recorded duration, which
// survives a session reload.
func (c *ToolExecutionComponent) richElapsed(now time.Time) time.Duration {
	if c.State == ToolStateRunning {
		if c.StartedAt.IsZero() {
			return 0
		}
		return max(0, now.Sub(c.StartedAt))
	}
	if c.DurationMs != nil {
		return time.Duration(*c.DurationMs) * time.Millisecond
	}
	return c.Elapsed
}

// richMeta is the status line's trailing facts, joined with the separator: the
// search result counts oh-my-pi's grep head carries, an exit code for a shell
// command, then the duration.
func (c *ToolExecutionComponent) richMeta(now time.Time) []string {
	var meta []string
	// Counts describe a finished search, so they appear with its result.
	if c.State != ToolStateRunning {
		if searchMeta := c.searchResultMeta(); searchMeta != nil {
			meta = append(meta, searchMeta...)
		} else {
			meta = append(meta, c.resultMeta...)
		}
	}
	if c.ExitCode != nil {
		meta = append(meta, "exit "+fmt.Sprint(*c.ExitCode))
	}
	if elapsed := c.richElapsed(now); elapsed >= time.Second {
		meta = append(meta, FormatToolDuration(elapsed))
	}
	return meta
}

// richStatusLine is renderStatusLine: icon, title, a muted `: description`,
// then dim meta. Fragments are flattened so a stray newline cannot grow the
// border row into several rows.
func (c *ToolExecutionComponent) richStatusLine(width int, now time.Time) string {
	theme := ActiveTheme()
	symbols := SymbolsForWidth(width)
	icon, iconRole := c.richStatusIcon(now, symbols)
	line := theme.Fg(iconRole, icon) + " "
	if toolIcon := symbols.OptInToolIcon(c.Name); toolIcon != "" {
		line += theme.Fg("toolTitle", toolIcon) + " "
	}
	line += theme.Fg("toolTitle", richFlatten(richToolName(c.Name)))
	if detail := strings.TrimSpace(richFlatten(c.Detail)); detail != "" {
		// OMP's read card reads `Read <path>:<range>`; the search tools read
		// `<Tool>: <subject>`, so only they use a colon.
		sep := ": "
		if c.Name == "read" || c.Name == "write" || c.Name == "edit" {
			sep = " "
		}
		line += sep + theme.Fg("muted", widthx.TruncateToWidth(detail, max(0, width/2), symbols.Ellipsis(), false))
	}
	if meta := c.richMeta(now); len(meta) > 0 {
		// Without a description the facts follow the title directly, so the
		// bar reads `Bash · exit 0 · 1.2s` rather than losing the separator.
		sep := " "
		if strings.TrimSpace(c.Detail) == "" {
			sep = " · "
		}
		line += sep + theme.Fg("dim", strings.Join(meta, symbols.Symbol("sep.dot")))
	}
	return line
}

// richFlatten collapses CR/LF runs so a caller-supplied fragment stays one row.
func richFlatten(value string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(value)
}

// RichMoreLines is render-utils.ts formatMoreItems with formatExpandHint: the
// dim marker a collapsed body appends after the rows it hid. It is exported
// for the tool renderers that live outside this package.
func RichMoreLines(hidden int) string {
	return richMoreLines(hidden)
}

// ToolOutputRows styles one output line in the tool-output color and wraps it
// to width, as OMP's output pane does.
func ToolOutputRows(line string, width int) []string {
	theme := ActiveTheme()
	color := theme.ToolOutput
	if color == "" {
		color = "\x1b[38;2;128;128;128m"
	}
	wrapped := WrapText(line, max(1, width))
	out := make([]string, len(wrapped))
	for i, row := range wrapped {
		out[i] = color + row + SGRFgReset
	}
	return out
}

// ToolDiffRows styles one diff row — a `+` or `-` marker and its text — in the
// theme's added/removed color and wraps it to width. Edit and write previews
// that have no computed diff still show a change, so they use this.
func ToolDiffRows(marker, line string, width int) []string {
	theme := ActiveTheme()
	token := "toolDiffAdded"
	if marker == "-" {
		token = "toolDiffRemoved"
	}
	wrapped := WrapText(line, max(1, width-2))
	out := make([]string, len(wrapped))
	for i, row := range wrapped {
		prefix := "  "
		if i == 0 {
			prefix = marker + " "
		}
		out[i] = theme.Fg(token, prefix+row)
	}
	return out
}

// richFooterMeta is the bottom bar's facts: OMP keeps the expansion hint and
// the tool's own notices there rather than inside the body.
func (c *ToolExecutionComponent) richFooterMeta(symbols *ThemeSymbols) string {
	meta := c.richFooterFacts()
	// The bottom bar always names the disclosure, so a collapsed card says what
	// opens it and an expanded one says how to close it.
	if c.richExpandable() {
		action := "Expand"
		if !c.Collapsed {
			action = "Collapse"
		}
		meta = append(meta, AppKeyText("app.tools.expand", "Ctrl+O")+": "+action)
	}
	if len(meta) == 0 {
		return ""
	}
	return strings.Join(meta, symbols.Symbol("sep.dot"))
}

// richFooterFacts is the tool-owned part of the bottom bar: write.ts labels a
// call whose file body is still arriving `streaming`, and clears the label once
// argsComplete makes the content final.
func (c *ToolExecutionComponent) richFooterFacts() []string {
	if c.Name == "write" && !c.argsComplete {
		return []string{"streaming"}
	}
	return nil
}

// ArgsComplete reports whether the call's arguments finished streaming.
func (c *ToolExecutionComponent) ArgsComplete() bool { return c.argsComplete }

// richExpandable reports whether Ctrl+O opens or closes anything.
func (c *ToolExecutionComponent) richExpandable() bool {
	return c.definitionHasResult() || c.Output != "" || len(c.ImageBlocks) > 0
}

// richMoreLines is render-utils.ts formatMoreItems plus formatExpandHint: the
// dim marker a collapsed body appends after the rows it hid.
func richMoreLines(hidden int) string {
	label := fmt.Sprintf("… %d more line%s", hidden, plural(hidden))
	label += " ⟨" + AppKeyText("app.tools.expand", "Ctrl+O") + ": Expand⟩"
	return ActiveTheme().Fg("dim", label)
}

// renderRichFrame is render-output-block.ts renderOutputBlock. Every bar and
// every body row is padded out to the card's full width, so the right border
// sits in the same column on every line and the block's background tint covers
// the borders too. `outputStart` is the first body row after the labelled
// Output section, or -1 for a card with no such section.
func (c *ToolExecutionComponent) renderRichFrame(width int, rows []string, outputStart int) []string {
	theme := ActiveTheme()
	now := time.Now()
	content := richContentWidth(width)
	tone := c.richTone()
	border := func(s string) string { return theme.Fg(tone, s) }
	// The block's background tint covers the borders and the body padding, and
	// survives the SGR resets a renderer's own rows carry, so a colored body
	// line cannot punch a hole in the card.
	bgOpen := c.richBgOpen()
	paint := func(s string) string {
		if bgOpen == "" {
			return s
		}
		return bgOpen + strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+bgOpen) + SGRBgReset
	}
	// A bar is `left + cap + label + fill + right`, always exactly width cells.
	symbols := SymbolsForWidth(width)
	box := symbols.Box()
	bar := func(left, right, label string) string {
		lead := left + strings.Repeat(box.Horizontal, richCapWidth)
		tail := right
		maxLabel := max(0, width-widthx.VisibleWidth(lead)-widthx.VisibleWidth(tail))
		label = widthx.TruncateToWidth(label, maxLabel, symbols.Ellipsis(), false)
		fill := strings.Repeat(box.Horizontal, max(0, width-widthx.VisibleWidth(lead)-widthx.VisibleWidth(label)-widthx.VisibleWidth(tail)))
		return paint(border(lead) + label + border(fill+tail))
	}

	out := make([]string, 0, len(rows)+4)
	// Missing-args cards draw no header at all, as OMP's renderBar does.
	header := ""
	if label := c.richStatusLine(content, now); label != "" {
		header = " " + label + " "
	}
	out = append(out, bar(box.TopLeft, box.TopRight, header))

	appendRow := func(line string) {
		text := widthx.TruncateToWidth(line, content, symbols.Ellipsis(), true)
		text += strings.Repeat(" ", max(0, content-widthx.VisibleWidth(text)))
		out = append(out, paint(border(box.Vertical)+" "+text+" "+border(box.Vertical)))
	}
	for i, line := range rows {
		if i == outputStart {
			out = append(out, bar(box.TeeRight, box.TeeLeft, " "+theme.Fg("toolTitle", "Output")+" "))
		}
		appendRow(line)
	}

	footer := ""
	if meta := c.richFooterMeta(symbols); meta != "" {
		footer = " " + theme.Fg("dim", richFlatten(meta)) + " "
	}
	out = append(out, bar(box.BottomLeft, box.BottomRight, footer))
	return out
}

// isSearchTree reports whether the card draws a grouped search tree, which caps
// its own rows so the branch summary stays meaningful.
func (c *ToolExecutionComponent) isSearchTree() bool { return searchTreeTool(c.Name) }

// searchTreeTool reports whether a tool's result is drawn as a grouped tree.
func searchTreeTool(name string) bool { return name == "grep" || name == "find" }

// RichBodyMaxRows caps the body rows a collapsed card shows, the summary row
// included. It bounds the card's height rather than its width: a search with
// hundreds of matches, a long bash tail, or a wide file preview shows this
// many rows and the rest behind Ctrl+O. A terminal is a fixed number of rows,
// so an uncapped body would push the conversation off screen.
const RichBodyMaxRows = 50

// capBodyRows trims a collapsed body to RichBodyMaxRows and appends the
// disclosure marker naming what it hid. An expanded body is returned whole.
func capBodyRows(rows []string, expanded bool) []string {
	if expanded || len(rows) <= RichBodyMaxRows {
		return rows
	}
	// Keep one row for the marker itself.
	shown := RichBodyMaxRows - 1
	hidden := len(rows) - shown
	out := make([]string, 0, RichBodyMaxRows)
	out = append(out, rows[:shown]...)
	return append(out, richMoreLines(hidden))
}

// SetSearchOutput records a search result for the card to draw as a tree. The
// card owns the transform so the tree appears however the tool's renderers
// resolved. It is optional: the card falls back to its own output, so a path
// that does not call this still draws the tree rather than nothing.
func (c *ToolExecutionComponent) SetSearchOutput(output string) {
	c.searchOutput = output
	c.Invalidate()
}

// richSearchRows draws the search result as oh-my-pi's grouped tree. The
// output comes from SetSearchOutput when a caller recorded it, else from the
// card's own result text, so the tree never depends on which plumbing ran.
func (c *ToolExecutionComponent) richSearchRows(width int) []string {
	output := c.searchOutput
	if output == "" {
		output = c.Output
	}
	if strings.TrimSpace(output) == "" {
		return nil
	}
	itemType := "match"
	if c.Name == "find" {
		itemType = "file"
	}
	// Rows wrap at the card width so a long match stays readable and aligned
	// under its rail, rather than being cut at the border.
	// The row budget, not a file count, bounds the card: a search shows up to
	// RichBodyMaxRows rows however many files that covers.
	rows := SearchTreeRows(c.Name, output, TreeListOptions{
		Expanded: !c.Collapsed,
		ItemType: itemType,
		MaxRows:  RichBodyMaxRows,
		Width:    width,
	})
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if c.Collapsed {
			// A collapsed card is one row per entry, cut at the border.
			out = append(out, TruncateRow(row, width))
			continue
		}
		// Expanded rows were wrapped to the width by the tree itself; cutting
		// them again would hide the text the reader asked to see.
		out = append(out, row)
	}
	return out
}

// searchResultMeta is the status line's counts for a search, from the output the
// tree was built from.
func (c *ToolExecutionComponent) searchResultMeta() []string {
	if !searchTreeTool(c.Name) {
		return nil
	}
	output := c.searchOutput
	if output == "" {
		output = c.Output
	}
	return SearchCounts(c.Name, output)
}

// richTone is the card's border color: the lifecycle state's color role, as
// output-block.ts picks the border from the block state.
func (c *ToolExecutionComponent) richTone() string {
	switch {
	case c.State == ToolStateError, c.aborted:
		return "error"
	case c.State == ToolStateRunning:
		return "accent"
	default:
		return "dim"
	}
}

// richBgOpen is the block's background tint: render/tool-card.ts
// getStateBgColor over the card phase. A shell card opts out with applyBg:false
// and keeps a neutral segmented look in every phase, so only the other tools
// are washed. The tint covers the borders and the padding, as renderOutputBlock
// pads the whole line before applying it.
func (c *ToolExecutionComponent) richBgOpen() string {
	theme := ActiveTheme()
	switch {
	case c.State == ToolStateRunning:
		return theme.GetBgAnsi("toolPendingBg")
	case c.State == ToolStateError, c.aborted:
		return theme.GetBgAnsi("toolErrorBg")
	default:
		return theme.GetBgAnsi("toolSuccessBg")
	}
}

// trimBlankEdges drops blank rows a renderer adds as its own separators. The
// frame already separates the status line from the body.
func trimBlankEdges(rows []string) []string {
	start, end := 0, len(rows)
	for start < end && strings.TrimSpace(widthx.StripAnsi(rows[start])) == "" {
		start++
	}
	for end > start && strings.TrimSpace(widthx.StripAnsi(rows[end-1])) == "" {
		end--
	}
	return rows[start:end]
}

// richContentWidth is output-block.ts outputBlockContentWidth: the width two
// round borders and the block's default one-cell padding leave for a child.
func richContentWidth(width int) int {
	return max(1, width-2-2)
}

// richResultPlaceholder is the body of a tool that produced no text: OMP shows
// `(no output)` rather than leaving the block empty.
func (c *ToolExecutionComponent) richResultPlaceholder(width int) []string {
	label := "(no output)"
	if c.State == ToolStateRunning {
		label = "Waiting for result…"
	}
	return NewPaddedText(ActiveTheme().Fg("muted", label), 0, 0, nil).Render(max(1, width))
}

// IsReadableURLPath is read.ts isReadableUrlPath: an http(s) or `www.` target.
// A path that is not one stays a filesystem path.
func IsReadableURLPath(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.")
}

// FormatReadURLHeader is fetch.ts formatReadUrlDescription for a plain card:
// `read <domain><path>`, with the target linked when the terminal supports it.
func FormatReadURLHeader(raw json.RawMessage, _ string) string {
	path, _ := decodeToolArgs(raw)["path"].(string)
	if path == "" {
		path, _ = decodeToolArgs(raw)["url"].(string)
	}
	target := path
	display := target
	if !strings.Contains(display, "://") {
		display = "https://" + display
	}
	if parsed, err := url.Parse(display); err == nil && parsed.Host != "" {
		display = parsed.Host + parsed.Path
	}
	return toolTitleText("read") + " " + fg(ActiveTheme().Accent, display)
}

// ToolDetail is the status line's subject for a tool, decoded from the same
// arguments its call header reads. Each follows OMP:
//
//	read/write/edit  <path>[:<start>-<end>]      read.ts formatReadPathLink
//	grep             <pattern> in <scope>        grep.ts formatScopedSubject
//	globs            "<query>"                   find.ts quoteQuery
//	web_search       "<query>"                   web-search.ts renderSearchCall
//	ls               <path>
//
// Unknown tools return "" and keep the bare title.
func ToolDetail(name string, args json.RawMessage, cwd string) string {
	var fields map[string]any
	if len(args) == 0 || json.Unmarshal(args, &fields) != nil {
		return ""
	}
	return ToolDetailFields(name, fields)
}

// ToolDetailFields is ToolDetail over arguments a streaming parser already
// decoded, so a card whose arguments are still arriving still names its
// subject in the status line.
func ToolDetailFields(name string, fields map[string]any) string {
	if fields == nil {
		return ""
	}
	stringOf := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := fields[key].(string); ok && value != "" {
				return value
			}
		}
		return ""
	}
	pathOf := func(keys ...string) string {
		for _, key := range keys {
			switch value := fields[key].(type) {
			case string:
				if value != "" {
					return value
				}
			case []any:
				paths := make([]string, 0, len(value))
				for _, item := range value {
					if path, ok := item.(string); ok && path != "" {
						paths = append(paths, path)
					}
				}
				if len(paths) > 0 {
					return strings.Join(paths, ", ")
				}
			case []string:
				if len(value) > 0 {
					return strings.Join(value, ", ")
				}
			}
		}
		return ""
	}
	numberOf := func(key string) (int, bool) {
		value, ok := fields[key].(float64)
		return int(value), ok
	}
	detail := ""
	switch name {
	case "Read", "Edit", "Delete", "Move":
		// ompig-slim addition: ACP harness tool calls name their file in "path".
		detail = stringOf("path")
	case "Search", "Fetch", "Tool", "Think":
		detail = stringOf("title")
	case "read", "write", "edit":
		detail = pathOf("file_path", "path")
		if name == "read" && detail != "" {
			// read.ts formatReadPathLink appends the 1-based inclusive range.
			offset, hasOffset := numberOf("offset")
			limit, hasLimit := numberOf("limit")
			if hasOffset || hasLimit {
				start := 1
				if hasOffset {
					start = max(offset, 1)
				}
				end := ""
				if hasLimit {
					end = fmt.Sprint(start + max(limit, 0) - 1)
				}
				detail += ":" + fmt.Sprint(start) + "-" + end
				detail = strings.TrimSuffix(detail, "-")
			}
		}
	case "grep", "find":
		// grep.ts grepSubject: `<pattern> in <scope>`, or the scope alone. find
		// takes the same members: its `pattern` is the glob it searches for.
		pattern, scope := stringOf("pattern"), stringOf("path")
		switch {
		case pattern != "" && scope != "":
			detail = pattern + " in " + scope
		case pattern != "":
			detail = pattern
		default:
			detail = scope
		}
	case "web_search":
		// web-search.ts renderSearchCall puts the query in the description, so
		// it reads `Web Search: BTC price` on the top bar.
		detail = stringOf("query")
	case "ls":
		detail = stringOf("path")
	case "todo":
		// The list belongs to the widget; the transcript names only this op.
		detail = strings.TrimSpace(stringOf("op") + " " + stringOf("task", "phase"))
	}
	return text.SanitizeBinaryOutput(text.StripANSIString(detail))
}
