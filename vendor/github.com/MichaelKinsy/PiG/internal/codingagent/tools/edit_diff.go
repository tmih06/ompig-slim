// Package tools: edit-diff helpers.
//
// Ports packages/coding-agent/src/core/tools/edit-diff.ts: line-ending
// normalization and preservation, fuzzy matching, and edit application.
package tools

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

// normalizeToLF converts CRLF and lone CR line endings to LF for matching.
func normalizeToLF(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

// applyReplacementsToOriginal applies normalized offsets to original text so
// bytes outside edited ranges, including their line endings, remain intact.
func applyReplacementsToOriginal(originalContent string, replacements []matchedEdit) string {
	crlfBefore := 0
	nextCRLF := strings.Index(originalContent, "\r\n")
	toOriginal := func(offset int) int {
		for nextCRLF != -1 && nextCRLF-crlfBefore < offset {
			crlfBefore++
			next := strings.Index(originalContent[nextCRLF+2:], "\r\n")
			if next < 0 {
				nextCRLF = -1
			} else {
				nextCRLF += next + 2
			}
		}
		return offset + crlfBefore
	}

	var parts []string
	endsWithCR := false
	push := func(part string) {
		if part == "" {
			return
		}
		if endsWithCR && strings.HasPrefix(part, "\n") {
			parts = append(parts, "\n")
		}
		parts = append(parts, part)
		endsWithCR = strings.HasSuffix(part, "\r")
	}
	position := 0
	for _, replacement := range replacements {
		start := toOriginal(replacement.matchIndex)
		push(originalContent[position:start])
		ending := lineEndingAt(originalContent, start)
		newText := replacement.newText
		if ending != "\n" {
			newText = strings.ReplaceAll(newText, "\n", ending)
		}
		push(newText)
		position = toOriginal(replacement.matchIndex + replacement.matchLength)
	}
	push(originalContent[position:])
	return strings.Join(parts, "")
}

func lineEndingAt(content string, offset int) string {
	lineFeed := strings.Index(content[offset:], "\n")
	if lineFeed >= 0 {
		lineFeed += offset
	} else {
		lineFeed = strings.LastIndex(content[:offset], "\n")
	}
	if lineFeed < 0 {
		if strings.Contains(content, "\r") {
			return "\r"
		}
		return "\n"
	}
	if lineFeed > 0 && content[lineFeed-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// fuzzyMatchResult mirrors upstream FuzzyMatchResult.
type fuzzyMatchResult struct {
	found                 bool
	index                 int
	matchLength           int
	usedFuzzyMatch        bool
	contentForReplacement string
}

// fuzzyContent is the content an edit is matched against and its normalizeForFuzzyMatch form, which is computed once however many edits look at it (a 167 KB file with 50 edits normalized it 100 times). normalizeForFuzzyMatch is idempotent, so the normalized form of already-normalized content is itself.
type fuzzyContent struct {
	text       string
	normalized string
	ready      bool
}

func (c *fuzzyContent) fuzzy() string {
	if !c.ready {
		c.normalized, c.ready = normalizeForFuzzyMatch(c.text), true
	}
	return c.normalized
}

// fuzzyFindText tries exact match first, then fuzzy. When fuzzy is used,
// contentForReplacement is the normalized content.
func fuzzyFindText(content *fuzzyContent, oldText string) fuzzyMatchResult {
	if i := strings.Index(content.text, oldText); i != -1 {
		return fuzzyMatchResult{
			found:                 true,
			index:                 i,
			matchLength:           len(oldText),
			usedFuzzyMatch:        false,
			contentForReplacement: content.text,
		}
	}
	fc := content.fuzzy()
	fo := normalizeForFuzzyMatch(oldText)
	i := strings.Index(fc, fo)
	if i == -1 {
		return fuzzyMatchResult{contentForReplacement: content.text}
	}
	return fuzzyMatchResult{
		found:                 true,
		index:                 i,
		matchLength:           len(fo),
		usedFuzzyMatch:        true,
		contentForReplacement: fc,
	}
}

// countOccurrences counts occurrences via fuzzy-normalized strings, matching upstream.
func countOccurrences(content *fuzzyContent, oldText string) int {
	fc := content.fuzzy()
	fo := normalizeForFuzzyMatch(oldText)
	if fo == "" {
		// fuzzyContent.split("") yields one element per UTF-16 code unit (none for an empty string), so an oldText that normalizes to nothing "occurs" once less than the content has code units, which the caller reports as a duplicate.
		return len(utf16.Encode([]rune(fc))) - 1
	}
	return strings.Count(fc, fo)
}

// matchedEdit is the internal edit-with-position record.
type matchedEdit struct {
	editIndex   int
	matchIndex  int
	matchLength int
	newText     string
}

// appliedEditsResult mirrors upstream AppliedEditsResult.
type appliedEditsResult struct {
	baseContent  string
	newContent   string
	replacements []matchedEdit
}

// applyEditsToNormalizedContent ports upstream's algorithm:
//   - normalize each edit's old/new text to LF
//   - reject empty oldText
//   - probe matches against the original normalized content; if any edit
//     needs fuzzy matching, switch baseContent to the fuzzy-normalized form
//   - error: not found / duplicate / overlap / no-change
//   - apply edits in reverse-position order so indices stay valid
func applyEditsToNormalizedContent(normalizedContent string, edits []editEntry, path string) (appliedEditsResult, error) {
	normEdits := make([]editEntry, len(edits))
	for i, e := range edits {
		normEdits[i] = editEntry{
			OldText: normalizeToLF(e.OldText),
			NewText: normalizeToLF(e.NewText),
		}
	}

	for i, e := range normEdits {
		if e.OldText == "" {
			return appliedEditsResult{}, emptyOldTextErr(path, i, len(normEdits))
		}
	}

	// First probe: decide whether any edit needs fuzzy matching.
	usedFuzzyAny := false
	original := &fuzzyContent{text: normalizedContent}
	for _, e := range normEdits {
		m := fuzzyFindText(original, e.OldText)
		if m.usedFuzzyMatch {
			usedFuzzyAny = true
		}
	}
	base := original
	if usedFuzzyAny {
		// The base is the normalized form; normalizing it again gives it back.
		base = &fuzzyContent{text: original.fuzzy(), normalized: original.fuzzy(), ready: true}
	}
	baseContent := base.text

	// Second probe: locate each edit in baseContent.
	matched := make([]matchedEdit, 0, len(normEdits))
	for i, e := range normEdits {
		m := fuzzyFindText(base, e.OldText)
		if !m.found {
			if fallback, ok := findUniqueIndentShiftedEdit(baseContent, i, e.OldText, e.NewText); ok {
				matched = append(matched, fallback)
				continue
			}
			return appliedEditsResult{}, fmt.Errorf("%w%s", notFoundErr(path, i, len(normEdits)), editCandidates(original, e.OldText, path, false))
		}
		// Count in baseContent (or its fuzzy normalization, same as upstream).
		occ := countOccurrences(base, e.OldText)
		if occ > 1 {
			return appliedEditsResult{}, fmt.Errorf("%w%s", duplicateErr(path, i, len(normEdits), occ), editCandidates(original, e.OldText, path, true))
		}
		matched = append(matched, matchedEdit{
			editIndex:   i,
			matchIndex:  m.index,
			matchLength: m.matchLength,
			newText:     e.NewText,
		})
	}

	// Sort ascending by position, check overlaps.
	slices.SortStableFunc(matched, func(a, b matchedEdit) int { return cmp.Compare(a.matchIndex, b.matchIndex) })
	for i := 1; i < len(matched); i++ {
		prev := matched[i-1]
		cur := matched[i]
		if prev.matchIndex+prev.matchLength > cur.matchIndex {
			return appliedEditsResult{}, fmt.Errorf(
				"edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions.",
				prev.editIndex, cur.editIndex, path)
		}
	}

	replacements := matched
	if usedFuzzyAny {
		var err error
		replacements, err = widenReplacementsToLines(normalizedContent, baseContent, matched)
		if err != nil {
			return appliedEditsResult{}, err
		}
	}
	newContent := applyReplacements(normalizedContent, replacements, 0)
	if normalizedContent == newContent {
		return appliedEditsResult{}, noChangeErr(path, len(normEdits))
	}
	return appliedEditsResult{baseContent: normalizedContent, newContent: newContent, replacements: replacements}, nil
}

// splitLinesWithEndings mirrors upstream splitLinesWithEndings
// (content.match(/[^\n]*\n|[^\n]+/g)): each line keeps its "\n".
func splitLinesWithEndings(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.SplitAfter(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lineSpan mirrors upstream LineSpan.
type lineSpan struct{ start, end int }

// getLineSpans mirrors upstream getLineSpans.
func getLineSpans(content string) []lineSpan {
	lines := splitLinesWithEndings(content)
	spans := make([]lineSpan, len(lines))
	offset := 0
	for i, line := range lines {
		spans[i] = lineSpan{start: offset, end: offset + len(line)}
		offset += len(line)
	}
	return spans
}

var errReplacementOutsideBase = errors.New("Replacement range is outside the base content.")

// getReplacementLineRange mirrors upstream getReplacementLineRange: the
// half-open line range [startLine, endLine) a replacement touches.
func getReplacementLineRange(lines []lineSpan, r matchedEdit) (int, int, error) {
	replacementStart := r.matchIndex
	replacementEnd := r.matchIndex + r.matchLength
	// The spans are contiguous and every one is non-empty, so the line holding an offset is the first whose end is past it.
	startLine := sort.Search(len(lines), func(i int) bool { return lines[i].end > replacementStart })
	if startLine == len(lines) || replacementStart < lines[startLine].start {
		return 0, 0, errReplacementOutsideBase
	}
	endLine := startLine + sort.Search(len(lines)-startLine, func(i int) bool { return lines[startLine+i].end >= replacementEnd })
	if endLine >= len(lines) {
		return 0, 0, errReplacementOutsideBase
	}
	return startLine, endLine + 1, nil
}

// applyReplacements mirrors upstream applyReplacements: replacements sorted
// by position, applied from the end so offsets stay valid.
func applyReplacements(content string, replacements []matchedEdit, offset int) string {
	// The replacements are in ascending order and do not overlap (the caller checked), so one forward pass builds what applying them from the end builds, without copying the content once per replacement.
	var result strings.Builder
	result.Grow(len(content))
	position := 0
	for _, r := range replacements {
		i := r.matchIndex - offset
		//portlint:allow utf16units matchIndex and matchLength are byte offsets from strings.Index and len over this same content (or its line spans), so the slice cuts the same text as Pi's UTF-16 offsets would
		result.WriteString(content[position:i])
		result.WriteString(r.newText)
		position = i + r.matchLength
	}
	//portlint:allow utf16units position is a byte offset produced by the same byte-offset arithmetic as the loop above
	result.WriteString(content[position:])
	return result.String()
}

// widenReplacementsToLines turns fuzzy replacements into ranges in the
// normalized original, preserving untouched lines when they are applied.
func widenReplacementsToLines(originalContent, baseContent string, replacements []matchedEdit) ([]matchedEdit, error) {
	originalLines := getLineSpans(originalContent)
	baseLines := getLineSpans(baseContent)
	if len(originalLines) != len(baseLines) {
		return nil, errors.New("Cannot preserve unchanged lines because the base content has a different line count.")
	}
	type group struct {
		startLine, endLine int
		replacements       []matchedEdit
	}
	var groups []*group
	sorted := slices.Clone(replacements)
	slices.SortStableFunc(sorted, func(a, b matchedEdit) int { return a.matchIndex - b.matchIndex })
	for _, r := range sorted {
		startLine, endLine, err := getReplacementLineRange(baseLines, r)
		if err != nil {
			return nil, err
		}
		if n := len(groups); n > 0 && startLine < groups[n-1].endLine {
			current := groups[n-1]
			current.endLine = max(current.endLine, endLine)
			current.replacements = append(current.replacements, r)
			continue
		}
		groups = append(groups, &group{startLine: startLine, endLine: endLine, replacements: []matchedEdit{r}})
	}
	wide := make([]matchedEdit, 0, len(groups))
	for _, g := range groups {
		groupStart := baseLines[g.startLine].start
		groupEnd := baseLines[g.endLine-1].end
		originalStart := originalLines[g.startLine].start
		originalEnd := originalLines[g.endLine-1].end
		wide = append(wide, matchedEdit{
			matchIndex:  originalStart,
			matchLength: originalEnd - originalStart,
			newText:     applyReplacements(baseContent[groupStart:groupEnd], g.replacements, groupStart),
		})
	}
	return wide, nil
}

func editCandidates(content *fuzzyContent, oldText, path string, duplicate bool) string {
	needle := normalizeForFuzzyMatch(oldText)
	var lines []int
	if duplicate && strings.TrimSpace(needle) != "" {
		source := content.fuzzy()
		line, offset := 1, 0
		for len(lines) < 3 {
			index := strings.Index(source[offset:], needle)
			if index < 0 {
				break
			}
			index += offset
			line += strings.Count(source[offset:index], "\n")
			if len(lines) == 0 || lines[len(lines)-1] != line {
				lines = append(lines, line)
			}
			offset = index + len(needle)
			line += strings.Count(needle, "\n")
		}
	} else if !duplicate {
		anchors := map[string]bool{}
		for line := range strings.Lines(needle) {
			line = strings.TrimSpace(line)
			if len(line) >= 8 && strings.IndexFunc(line, unicode.IsLetter) >= 0 {
				anchors[line] = true
			}
		}
		if len(anchors) > 0 {
			number := 0
			for line := range strings.Lines(content.fuzzy()) {
				number++
				if anchors[strings.TrimSpace(line)] {
					lines = append(lines, number)
					if len(lines) == 3 {
						break
					}
				}
			}
		}
	}
	if len(lines) == 0 {
		return "\nNo credible candidate locations found. Read the file and use a unique anchor from its current contents."
	}
	var message strings.Builder
	message.WriteString("\ncandidate locations (up to 3; read before retrying with a unique anchor):")
	number, next := 0, 0
	for line := range strings.Lines(content.text) {
		number++
		if number == lines[next] {
			fmt.Fprintf(&message, "\n%s:%d: %s", path, number, TruncateLine(strings.TrimSpace(line), 160).Text)
			next++
			if next == len(lines) {
				break
			}
		}
	}
	if !duplicate {
		appendCandidateSnippet(&message, content.text, path, lines[0])
	}
	return message.String()
}

// ─── error messages (match upstream wording) ──────────────────────────────────

func notFoundErr(path string, i, total int) error {
	if total == 1 {
		return fmt.Errorf("Could not find the exact text in %s. The old text must match exactly including all whitespace and newlines.", path)
	}
	return fmt.Errorf("Could not find edits[%d] in %s. The oldText must match exactly including all whitespace and newlines.", i, path)
}

func duplicateErr(path string, i, total, occ int) error {
	if total == 1 {
		return fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occ, path)
	}
	return fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context to make it unique.", occ, i, path)
}

func emptyOldTextErr(path string, i, total int) error {
	if total == 1 {
		return fmt.Errorf("oldText must not be empty in %s.", path)
	}
	return fmt.Errorf("edits[%d].oldText must not be empty in %s.", i, path)
}

func noChangeErr(path string, total int) error {
	if total == 1 {
		return fmt.Errorf("No changes made to %s. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected.", path)
	}
	return fmt.Errorf("No changes made to %s. The replacements produced identical content.", path)
}
