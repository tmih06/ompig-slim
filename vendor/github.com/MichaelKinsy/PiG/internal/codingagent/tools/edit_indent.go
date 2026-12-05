package tools

import (
	"fmt"
	"strings"
)

const (
	minSingleLineIndentFallback = 12
	editSnippetContextBefore    = 2
	editSnippetContextAfter     = 4
	editSnippetMaxLineChars     = 120
	editSnippetMaxMessageBytes  = 800
)

// indentShift records a constant leading-whitespace offset between the file's
// matched lines and the caller's oldText lines. At most one of add or remove
// is non-empty.
type indentShift struct {
	add    string
	remove string
	set    bool
}

func (s *indentShift) observe(fileIndent, oldIndent string) bool {
	var add, remove string
	switch {
	case strings.HasPrefix(fileIndent, oldIndent):
		add = fileIndent[len(oldIndent):]
	case strings.HasPrefix(oldIndent, fileIndent):
		remove = oldIndent[len(fileIndent):]
	default:
		return false
	}
	if !s.set {
		s.add, s.remove, s.set = add, remove, true
		return true
	}
	return s.add == add && s.remove == remove
}

func (s indentShift) applyToNewText(newText string) (string, bool) {
	if !s.set || (s.add == "" && s.remove == "") {
		return newText, true
	}
	endsWithNL := strings.HasSuffix(newText, "\n")
	body := strings.TrimSuffix(newText, "\n")
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if s.add != "" {
			lines[i] = s.add + line
			continue
		}
		if !strings.HasPrefix(line, s.remove) {
			return "", false
		}
		lines[i] = line[len(s.remove):]
	}
	out := strings.Join(lines, "\n")
	if endsWithNL {
		out += "\n"
	}
	return out, true
}

// findUniqueIndentShiftedEdit tries a strictly safe fallback when exact and
// upstream fuzzy matching miss: it finds a contiguous line block whose trimmed
// lines match oldText with a single uniform indentation shift across every
// non-empty line, and applies that exact shift to newText. Ambiguous (>1) or
// non-uniform indentation shifts are rejected.
func findUniqueIndentShiftedEdit(baseContent string, editIndex int, oldText, newText string) (matchedEdit, bool) {
	oldEndsWithNL := strings.HasSuffix(oldText, "\n")
	oldBody := strings.TrimSuffix(oldText, "\n")
	oldLines := strings.Split(oldBody, "\n")
	nonEmpty := 0
	for _, line := range oldLines {
		if strings.TrimSpace(line) != "" {
			nonEmpty++
		}
	}
	if nonEmpty == 0 {
		return matchedEdit{}, false
	}
	if len(oldLines) == 1 && len(strings.TrimSpace(oldLines[0])) < minSingleLineIndentFallback {
		return matchedEdit{}, false
	}

	spans := getLineSpans(baseContent)
	if len(spans) < len(oldLines) {
		return matchedEdit{}, false
	}

	var matchStart, matchEnd int
	var matchedShift indentShift
	matches := 0

	for start := 0; start <= len(spans)-len(oldLines); start++ {
		shift, ok := matchWindowWithUniformIndent(baseContent, spans[start:start+len(oldLines)], oldLines)
		if !ok {
			continue
		}
		matches++
		if matches > 1 {
			return matchedEdit{}, false
		}
		matchStart = spans[start].start
		lastSpan := spans[start+len(oldLines)-1]
		matchEnd = lastSpan.end
		if !oldEndsWithNL && matchEnd > matchStart && baseContent[matchEnd-1] == '\n' {
			matchEnd--
		}
		matchedShift = shift
	}
	if matches != 1 {
		return matchedEdit{}, false
	}
	adjustedNew, ok := matchedShift.applyToNewText(newText)
	if !ok {
		return matchedEdit{}, false
	}
	return matchedEdit{
		editIndex:   editIndex,
		matchIndex:  matchStart,
		matchLength: matchEnd - matchStart,
		newText:     adjustedNew,
	}, true
}

func matchWindowWithUniformIndent(baseContent string, window []lineSpan, oldLines []string) (indentShift, bool) {
	var shift indentShift
	for i, span := range window {
		fileLine := strings.TrimSuffix(baseContent[span.start:span.end], "\n")
		oldLine := oldLines[i]
		fileTrim := strings.TrimSpace(fileLine)
		oldTrim := strings.TrimSpace(oldLine)
		if fileTrim != oldTrim {
			return indentShift{}, false
		}
		if fileTrim == "" {
			continue
		}
		if !shift.observe(leadingWhitespace(fileLine), leadingWhitespace(oldLine)) {
			return indentShift{}, false
		}
	}
	return shift, shift.set
}

func leadingWhitespace(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

// appendCandidateSnippet adds a bounded excerpt around the top candidate line
// so the model can fix an unmatched edit directly without an extra read turn.
func appendCandidateSnippet(message *strings.Builder, content, path string, centerLine int) {
	if centerLine <= 0 || message.Len() >= editSnippetMaxMessageBytes {
		return
	}
	startLine := max(1, centerLine-editSnippetContextBefore)
	endLine := centerLine + editSnippetContextAfter
	var snippet strings.Builder
	fmt.Fprintf(&snippet, "\ncurrent lines around %s:%d:", path, centerLine)
	lineNum := 0
	added := 0
	for raw := range strings.Lines(content) {
		lineNum++
		if lineNum < startLine {
			continue
		}
		if lineNum > endLine {
			break
		}
		line := strings.TrimRight(raw, "\r\n")
		formatted := fmt.Sprintf("\n%4d| %s", lineNum, TruncateLine(line, editSnippetMaxLineChars).Text)
		if message.Len()+snippet.Len()+len(formatted) > editSnippetMaxMessageBytes {
			break
		}
		snippet.WriteString(formatted)
		added++
	}
	if added > 0 {
		message.WriteString(snippet.String())
	}
}
