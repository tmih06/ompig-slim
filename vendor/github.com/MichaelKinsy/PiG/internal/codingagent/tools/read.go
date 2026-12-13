package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/imageprocessing"
	"github.com/MichaelKinsy/PiG/internal/nodeerrno"
	"github.com/MichaelKinsy/PiG/internal/nodefs"
	"github.com/MichaelKinsy/PiG/internal/utf8stream"
)

// ─── Read Tool ────────────────────────────────────────────────────────────────

type readParams struct {
	Path        string   `json:"path"`
	Paths       []string `json:"-"`
	PathIsArray bool     `json:"-"`
	Offset      *float64 `json:"offset,omitempty"`
	Limit       *float64 `json:"limit,omitempty"`
}

// UnmarshalJSON accepts path as one string or as an array of strings. Runtime
// validation normally validates and normalizes arguments before Execute, but
// direct tool callers use this same boundary.
func (p *readParams) UnmarshalJSON(data []byte) error {
	var wire struct {
		Path   json.RawMessage `json:"path"`
		Offset *float64        `json:"offset,omitempty"`
		Limit  *float64        `json:"limit,omitempty"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	p.Offset = wire.Offset
	p.Limit = wire.Limit
	p.Path = ""
	p.Paths = nil
	p.PathIsArray = false
	if len(wire.Path) == 0 {
		return nil
	}
	var path string
	if err := json.Unmarshal(wire.Path, &path); err == nil {
		p.Path = path
		return nil
	}
	var paths []string
	if err := json.Unmarshal(wire.Path, &paths); err != nil {
		return errors.New("path must be a string or an array of strings")
	}
	if len(paths) == 0 {
		return errors.New("path array must not be empty")
	}
	p.Paths = paths
	p.PathIsArray = true
	return nil
}

// ReadTool reads file contents.
type ReadTool struct {
	CWD              string
	AutoResizeImages *bool
	ResizeOptions    *ai.ModelImageResizeOptions
	// Operations delegates the file reads; nil selects the local filesystem (upstream options.operations).
	Operations *ReadOperations
}

// ReadOperations is upstream's ReadOperations: pluggable file reads, for example over SSH.
// Ports packages/coding-agent/src/core/tools/read.ts.
type ReadOperations struct {
	// ReadFile reads the file contents.
	ReadFile func(absolutePath string) ([]byte, error)
	// CreateReadStream opens text content for bounded-memory reads. Images still use ReadFile.
	CreateReadStream func(absolutePath string) (io.ReadCloser, error)
	// Access fails when the file is not readable.
	Access func(absolutePath string) error
	// DetectImageMimeType returns the image MIME type, or "" for a non-image. A nil function treats every file as text.
	DetectImageMimeType func(absolutePath string) (string, error)
}

func (t *ReadTool) Name() string  { return "read" }
func (t *ReadTool) Label() string { return "" }

func (t *ReadTool) Schema() ai.ToolSchema {
	// The array variant comes first: pi-schema otherwise coerces an array into the leading string variant before Execute sees it.
	return toolSchemaWithParameters(ai.ToolSchema{
		Name:                "read",
		Description:         "Read the contents of a file, an http(s) URL, or a GitHub issue://n or pr://n reference. Pass an array of paths to read several independent targets concurrently in one call. A file may be text or an image (jpg, png, gif, webp, bmp); images are sent as attachments. URLs are rendered to readable text, Markdown or an image by a deterministic pipeline. GitHub issue/PR URLs include the description and comments. For issue://n and pr://n, owner/repo is auto-detected from the current checkout (including worktrees); no username or repository argument is needed. Explicit owner/repo references also work. Append :raw to a URL for the unmodified body and :50-80 for a line range. Output is truncated to 2000 lines (300 for a URL) or 50KB, whichever is hit first; use offset/limit for large files, or continue with offset until complete.",
		ConstrainedSampling: strictToolSampling(),
		PromptGuidelines: []string{
			"Use read to examine files instead of cat or sed.",
			"Pass an array to path when several independent files or URLs can be read together instead of issuing separate read calls.",
			"Use read with an http(s) URL to fetch a web page or document instead of curl or wget; append :raw for the unmodified body or :50-80 for a line range.",
		},
	}, `{"type":"object","required":["path"],"properties":{
		"path":{"description":"File path, http(s) URL, GitHub issue://n / pr://n reference (repository auto-detected), or an array of them to read concurrently; offset and limit apply to each text read","anyOf":[{"type":"array","items":{"type":"string"},"minItems":1},{"type":"string"}]},
		"offset":{"type":"number","description":"Line number to start reading from (1-indexed)"},
		"limit":{"type":"number","description":"Maximum number of lines to read"}
	}}`)
}

func (t *ReadTool) ExecutionMode() agent.ToolExecutionMode { return agent.ToolModeParallel }

// readImageOutputSchema mirrors upstream readOutputSchema's image branch.
const readImageOutputSchema = `{"type":"object","required":["type","data","mimeType","note"],"properties":{"type":{"type":"string","const":"image"},"data":{"type":"string"},"mimeType":{"type":"string"},"note":{"type":"string"}}}`

// readOutputSchema mirrors upstream readOutputSchema (read.ts): the result for programmatic callers such as codemode
// scripts, the text for text files and an image block for images that codemode's `image()` accepts. `note` is the text
// that goes with the image, such as resize hints. An array input returns one entry per input path in input order; each
// entry has either that path's single-read result or its error. The key order is TypeBox's serialization.
const readOutputSchema = `{"anyOf":[{"type":"string"},` + readImageOutputSchema + `,{"type":"array","items":{"type":"object","required":["path"],"properties":{"path":{"type":"string"},"result":{"anyOf":[{"type":"string"},` + readImageOutputSchema + `]},"error":{"type":"string"}}}}]}`

// OutputSchema is the schema of the result's structured content.
func (t *ReadTool) OutputSchema() json.RawMessage { return json.RawMessage(readOutputSchema) }

// readStructuredContent mirrors upstream toReadOutput: the image block and its note, or the text for text files and for
// images that could not be processed. It writes what a json.Encoder with SetEscapeHTML(false) writes, without the newline, into
// one buffer of the exact size.
func readStructuredContent(content []ai.ToolResultMessageContent) json.RawMessage {
	var text string
	var image ai.ImageContent
	haveText, haveImage := false, false
	for _, block := range content {
		switch block := block.(type) {
		case ai.TextContent:
			if !haveText {
				text, haveText = block.Text, true
			}
		case ai.ImageContent:
			if !haveImage {
				image, haveImage = block, true
			}
		}
	}
	if !haveImage {
		return appendEncodedString(make([]byte, 0, encodedStringLen(text)), text)
	}
	const imageMembers = `{"type":"image","data":,"mimeType":,"note":}`
	out := make([]byte, 0, len(imageMembers)+encodedStringLen(image.Data)+encodedStringLen(image.MimeType)+encodedStringLen(text))
	out = appendEncodedString(append(out, `{"type":"image","data":`...), image.Data)
	out = appendEncodedString(append(out, `,"mimeType":`...), image.MimeType)
	out = appendEncodedString(append(out, `,"note":`...), text)
	return append(out, '}')
}

// encodedASCIILen is the length encoding/json writes for each ASCII byte with HTML escaping off: 1 for the byte itself, 2 for a short
// escape and 6 for \u00XX.
var encodedASCIILen = func() (lengths [utf8.RuneSelf]uint8) {
	for c := range lengths {
		switch {
		case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
			lengths[c] = 2
		case c < 0x20:
			lengths[c] = 6
		default:
			lengths[c] = 1
		}
	}
	return lengths
}()

// encodedStringLen is len(appendEncodedString(nil, s)).
func encodedStringLen(s string) int {
	n := len(`""`)
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			n += int(encodedASCIILen[c])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			n += len(encodedInvalidUTF8)
		case r == '\u2028' || r == '\u2029':
			n += len(`\u2028`)
		default:
			n += size
		}
		i += size
	}
	return n
}

// appendEncodedString appends s as encoding/json writes a string with HTML escaping off: the short escapes, other controls as
// \u00XX, U+2028 and U+2029 escaped, and each byte of ill-formed UTF-8 as U+FFFD.
func appendEncodedString(dst []byte, s string) []byte {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if encodedASCIILen[c] == 1 {
				i++
				continue
			}
			dst = append(dst, s[start:i]...)
			switch c {
			case '"', '\\':
				dst = append(dst, '\\', c)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			dst = append(append(dst, s[start:i]...), encodedInvalidUTF8...)
			start = i + size
		case r == '\u2028' || r == '\u2029':
			dst = append(append(dst, s[start:i]...), '\\', 'u', '2', '0', '2', hex[r&0xF])
			start = i + size
		}
		i += size
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"')
}

// RebuildStructuredContent returns the structured content the built-in tool named toolName derives from a result's content alone, and
// false for a tool whose structured content holds more than its content (bash's exit code and wall time) or that has none: read's is
// toReadOutput(content) (read.ts).
func RebuildStructuredContent(toolName string, content []ai.ToolResultMessageContent) (json.RawMessage, bool) {
	if toolName != "read" {
		return nil, false
	}
	return readStructuredContent(content), true
}

// Execute mirrors upstream read.ts execute: resolve the path, check it is
// readable, return a supported image as an attachment, and otherwise decode
// the text (invalid UTF-8 becomes U+FFFD, as Buffer.toString does) and apply
// offset, limit and head truncation. An array path runs that same read once
// per entry concurrently and joins the results in input order.
func (t *ReadTool) Execute(ctx context.Context, _ string, rawParams json.RawMessage, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	var p readParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return agent.AgentToolResult{}, fmt.Errorf("read: invalid params: %w", err)
	}
	if ctx.Err() != nil {
		return abortedReadResult(), nil
	}
	if p.PathIsArray {
		return t.executeMultiRead(ctx, p), nil
	}
	return t.executeSingleRead(ctx, p, p.Path)
}

func abortedReadResult() agent.AgentToolResult {
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "Operation aborted"}}, Details: map[string]any{}, IsError: true, Thrown: true}
}

func (t *ReadTool) executeSingleRead(ctx context.Context, p readParams, readPath string) (agent.AgentToolResult, error) {
	if ctx.Err() != nil {
		return abortedReadResult(), nil
	}
	p.Path = readPath
	p.Paths = nil
	p.PathIsArray = false

	if result, isGitHub := t.readGitHub(ctx, readPath); isGitHub {
		return result, nil
	}

	// A URL is this tool's other source: OMP has no separate fetch tool, and
	// `read` renders a document exactly as it renders a file (read.ts
	// isReadableUrlPath -> tools/fetch.ts). The branch runs before path
	// resolution so a URL is never mistaken for a missing file.
	if result, isURL, err := t.readURL(ctx, p); isURL {
		return result, err
	}
	cwd, err := toolCWD(ctx, t.CWD)
	if err != nil {
		return agent.AgentToolResult{}, err
	}
	path, err := resolveReadPath(readPath, cwd)
	if err != nil {
		return agent.AgentToolResult{}, err
	}
	// read.ts #execute: a directory lists its entries instead of failing like a
	// file read would.
	if result, isDir := t.readDirectory(path, p); isDir {
		return result, nil
	}
	var result agent.AgentToolResult
	if t.Operations == nil {
		result, err = t.readLocalFileResult(ctx, p, path)
	} else {
		result, err = t.readOperationsResult(ctx, p, path, t.Operations)
	}
	if err != nil {
		return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: err.Error()}}, Details: map[string]any{}, IsError: true, Thrown: true}, nil
	}
	if ctx.Err() != nil {
		return abortedReadResult(), nil
	}
	result.StructuredContent = readStructuredContent(result.Content)
	return result, nil
}

type readMultiEntry struct {
	path   string
	result agent.AgentToolResult
	err    error
}

// executeMultiRead fans an array input out to independent single reads. One
// failing path does not discard the other paths; the joined result is marked
// as an error so retries and renderers keep tool-call error semantics.
func (t *ReadTool) executeMultiRead(ctx context.Context, p readParams) agent.AgentToolResult {
	entries := make([]readMultiEntry, len(p.Paths))
	var wg sync.WaitGroup
	for i, path := range p.Paths {
		wg.Go(func() {
			entries[i] = t.executeMultiReadEntry(ctx, p, path)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return abortedReadResult()
	}
	return joinReadMultiEntries(entries)
}

func (t *ReadTool) executeMultiReadEntry(ctx context.Context, p readParams, path string) (entry readMultiEntry) {
	entry.path = path
	defer func() {
		if recovered := recover(); recovered != nil {
			entry.result = agent.AgentToolResult{}
			entry.err = fmt.Errorf("%v", recovered)
		}
	}()
	entry.result, entry.err = t.executeSingleRead(ctx, p, path)
	return entry
}

func joinReadMultiEntries(entries []readMultiEntry) agent.AgentToolResult {
	content := make([]ai.ToolResultMessageContent, 0, len(entries)*2)
	var pending strings.Builder
	endsNewline, endsBlankLine := false, false
	writeText := func(text string) {
		if text == "" {
			return
		}
		pending.WriteString(text)
		endsNewline = strings.HasSuffix(text, "\n")
		endsBlankLine = strings.HasSuffix(text, "\n\n")
	}
	flushText := func() {
		if pending.Len() == 0 {
			return
		}
		content = append(content, ai.TextContent{Text: pending.String()})
		pending.Reset()
		endsNewline, endsBlankLine = false, false
	}
	writeSeparator := func() {
		if pending.Len() == 0 {
			if len(content) > 0 {
				writeText("\n")
			}
			return
		}
		if endsBlankLine {
			return
		}
		if endsNewline {
			writeText("\n")
		} else {
			writeText("\n\n")
		}
	}

	anyError := false
	for i, entry := range entries {
		failure := entry.err != nil || entry.result.IsError
		anyError = anyError || failure
		if i > 0 {
			writeSeparator()
		}
		header := "--- " + entry.path
		if failure {
			header += " (error)"
		}
		header += " ---\n"
		writeText(header)
		if failure {
			writeText(readMultiEntryError(entry))
			continue
		}
		firstText := true
		for _, block := range entry.result.Content {
			switch block := block.(type) {
			case ai.TextContent:
				if !firstText && !endsNewline {
					writeText("\n")
				}
				writeText(block.Text)
				firstText = false
			default:
				flushText()
				content = append(content, block)
				firstText = true
			}
		}
	}
	flushText()
	return agent.AgentToolResult{
		Content:           content,
		IsError:           anyError,
		StructuredContent: readMultiStructuredContent(entries),
	}
}

func readMultiEntryError(entry readMultiEntry) string {
	if entry.err != nil {
		return entry.err.Error()
	}
	if text := entry.result.Text(); text != "" {
		return text
	}
	return "read failed"
}

type readMultiStructuredEntry struct {
	Path   string          `json:"path"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func readMultiStructuredContent(entries []readMultiEntry) json.RawMessage {
	structured := make([]readMultiStructuredEntry, len(entries))
	for i, entry := range entries {
		structured[i].Path = entry.path
		if entry.err != nil || entry.result.IsError {
			structured[i].Error = readMultiEntryError(entry)
			continue
		}
		structured[i].Result = readStructuredContent(entry.result.Content)
	}
	encoded, err := json.Marshal(structured)
	if err != nil {
		return nil
	}
	return encoded
}

// readOperationsResult applies access and image detection before choosing a stream or whole-file read.
func (t *ReadTool) readOperationsResult(ctx context.Context, p readParams, path string, ops *ReadOperations) (agent.AgentToolResult, error) {
	if err := ops.Access(path); err != nil {
		return agent.AgentToolResult{}, errors.New(NodeFSError(err, "access", path))
	}
	mime := ""
	if ops.DetectImageMimeType != nil {
		var err error
		if mime, err = ops.DetectImageMimeType(path); err != nil {
			return agent.AgentToolResult{}, nodeerrno.FromPathError(err)
		}
	}
	if mime != "" {
		data, err := ops.ReadFile(path)
		if err != nil {
			return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
		}
		return t.readImage(ctx, data, mime), nil
	}
	if ops.CreateReadStream != nil && streamableReadRange(p) {
		reader, err := ops.CreateReadStream(path)
		if err != nil {
			return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
		}
		defer func() { _ = reader.Close() }()
		return readTextStream(ctx, p, reader)
	}
	data, err := ops.ReadFile(path)
	if err != nil {
		return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
	}
	return readTextResult(p, data)
}

// readLocalFileResult detects images from one open file and streams text from that same handle.
func (t *ReadTool) readLocalFileResult(ctx context.Context, p readParams, path string) (agent.AgentToolResult, error) {
	f, err := nodefs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return agent.AgentToolResult{}, errors.New(NodeFSError(err, "access", path))
	}
	defer func() { _ = f.Close() }()
	prefix := make([]byte, imageprocessing.ImageTypeSniffBytes)
	n, err := io.ReadFull(f, prefix)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return agent.AgentToolResult{}, nodeerrno.FromPathError(err)
	}
	prefix = prefix[:n]
	mime := imageprocessing.DetectSupportedImageMimeType(prefix)
	stream := struct {
		io.Reader
		io.Closer
	}{Reader: io.MultiReader(bytes.NewReader(prefix), f), Closer: f}
	if mime != "" {
		data, err := io.ReadAll(stream)
		if err != nil {
			return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
		}
		return t.readImage(ctx, data, mime), nil
	}
	if !streamableReadRange(p) {
		data, err := io.ReadAll(stream)
		if err != nil {
			return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
		}
		return readTextResult(p, data)
	}
	return readTextStream(ctx, p, stream)
}

// lineStart is the byte offset at which line `line` (0-based, split on "\n") of data starts, scanning forward from the start of line
// `from` at offset `at`.
func lineStart(data []byte, from, at, line int) int {
	for ; from < line; from++ {
		at += bytes.IndexByte(data[at:], '\n') + 1
	}
	return at
}

// decodeText is the file text Buffer.toString gives for data, a range of the file starting at a line start. Line boundaries survive
// decoding: 0x0A is never part of a multibyte sequence, and an invalid sequence before it becomes U+FFFD before the newline. The
// decoder keeps a BOM, so a range decodes as it reads in the whole file.
func decodeText(data []byte) string {
	var decoder utf8stream.Decoder
	return decoder.Decode(data, false)
}

// readTextResult mirrors the text branch of upstream read.ts execute over the file's bytes. Upstream decodes the file and splits it into
// lines; this counts the lines and decodes only the selected ones.
func readTextResult(p readParams, data []byte) (agent.AgentToolResult, error) {
	totalFileLines := bytes.Count(data, []byte{'\n'}) + 1
	lineCount := float64(totalFileLines)
	// Line numbers stay JavaScript numbers as in read.ts:160-199: a fractional offset or limit shows up in the
	// continuation notices, and slice truncates it only when selecting lines.
	startLine := 0.0
	if p.Offset != nil && *p.Offset != 0 {
		startLine = math.Max(0, *p.Offset-1)
	}
	if startLine >= lineCount {
		return agent.AgentToolResult{}, fmt.Errorf("Offset %s is beyond end of file (%d lines total)", jsNumber(*p.Offset), totalFileLines)
	}
	//portlint:allow numbers 0 <= startLine < totalFileLines (checked above), so the truncated index is in range
	sliceStart := int(startLine)
	selectedStart := lineStart(data, 0, 0, sliceStart)
	// selectedText decodes lines [sliceStart, end) joined by "\n".
	selectedText := func(end int) string {
		if end <= sliceStart {
			return ""
		}
		if end >= totalFileLines {
			return decodeText(data[selectedStart:])
		}
		return decodeText(data[selectedStart : lineStart(data, sliceStart, selectedStart, end)-1])
	}

	var selected string
	userLimitedLines, hasUserLimit := 0.0, p.Limit != nil
	if hasUserLimit {
		endLine := math.Min(startLine+*p.Limit, lineCount)
		// slice truncates the end and counts a negative end from the end of the array.
		relativeEnd := math.Trunc(endLine)
		if relativeEnd < 0 {
			relativeEnd = math.Max(lineCount+relativeEnd, 0)
		}
		//portlint:allow numbers relativeEnd is clamped to [0, totalFileLines] above
		selected = selectedText(max(sliceStart, int(relativeEnd)))
		userLimitedLines = endLine - startLine
	} else {
		selected = selectedText(totalFileLines)
	}
	tr := TruncateHead(selected, TruncationOptions{})
	firstLineBytes := 0
	if tr.FirstLineExceedsLimit {
		firstLineBytes = len(selectedText(sliceStart + 1))
	}
	return formatReadSelection(p, startLine, totalFileLines, hasUserLimit, userLimitedLines, firstLineBytes, tr)
}

func formatReadSelection(p readParams, startLine float64, totalFileLines int, hasUserLimit bool, userLimitedLines float64, firstLineBytes int, tr TruncationResult) (agent.AgentToolResult, error) {
	startLineDisplay := startLine + 1
	lineCount := float64(totalFileLines)
	var output string
	var truncation *TruncationResult
	switch {
	case tr.FirstLineExceedsLimit:
		if startLine != math.Trunc(startLine) {
			return agent.AgentToolResult{}, errors.New(`The "string" argument must be of type string or an instance of Buffer or ArrayBuffer. Received undefined`)
		}
		firstLineSize := FormatSize(firstLineBytes)
		line := itoa(int(startLine) + 1)
		output = "[Line " + line + " is " + firstLineSize + ", exceeds " + FormatSize(DefaultMaxBytes) + " limit. Use bash: sed -n '" + line + "p' " +
			p.Path + " | head -c " + itoa(DefaultMaxBytes) + "]"
		truncation = &tr
	case tr.Truncated:
		endLineDisplay := startLineDisplay + float64(tr.OutputLines) - 1
		nextOffset := endLineDisplay + 1
		output = tr.Content
		if tr.TruncatedBy == "lines" {
			output += "\n\n[Showing lines " + jsNumber(startLineDisplay) + "-" + jsNumber(endLineDisplay) + " of " + itoa(totalFileLines) +
				". Use offset=" + jsNumber(nextOffset) + " to continue.]"
		} else {
			output += "\n\n[Showing lines " + jsNumber(startLineDisplay) + "-" + jsNumber(endLineDisplay) + " of " + itoa(totalFileLines) +
				" (" + FormatSize(DefaultMaxBytes) + " limit). Use offset=" + jsNumber(nextOffset) + " to continue.]"
		}
		truncation = &tr
	case hasUserLimit && startLine+userLimitedLines < lineCount:
		remaining := lineCount - (startLine + userLimitedLines)
		nextOffset := startLine + userLimitedLines + 1
		output = tr.Content + "\n\n[" + jsNumber(remaining) + " more lines in file. Use offset=" + jsNumber(nextOffset) + " to continue.]"
	default:
		output = tr.Content
	}
	result := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: output}}}
	if truncation != nil {
		shareTruncatedContent(truncation, output)
		result.Details = &ReadDetails{Truncation: truncation}
	}
	return result, nil
}

func streamableReadRange(p readParams) bool {
	if p.Offset != nil && math.Trunc(*p.Offset) != *p.Offset {
		return false
	}
	return p.Limit == nil || (math.Trunc(*p.Limit) == *p.Limit && *p.Limit >= 0)
}

// readTextStream counts the whole file while retaining only the selected prefix that truncateHead may return.
func readTextStream(ctx context.Context, p readParams, source io.Reader) (agent.AgentToolResult, error) {
	if ctx.Err() != nil {
		return agent.AgentToolResult{}, errors.New("Operation aborted")
	}
	startLine := 0.0
	if p.Offset != nil && *p.Offset != 0 {
		startLine = math.Max(0, *p.Offset-1)
	}
	endLine := math.Inf(1)
	hasUserLimit := p.Limit != nil
	userLimitedLines := 0.0
	if hasUserLimit {
		endLine = startLine + *p.Limit
		userLimitedLines = *p.Limit
	}

	var decoder utf8stream.Decoder
	var retained []string
	var line strings.Builder
	lineNumber, selectedLineCount := 0, 0
	selectedBytes, storedBytes, firstLineBytes := 0, 0, 0
	lastSelectedLineEmpty := false
	storing, keepLine := true, false
	lineBytes, lineCapacity := 0, 0
	beginLine := func() {
		selected := float64(lineNumber) >= startLine && float64(lineNumber) < endLine
		if !selected || !storing || selectedLineCount >= DefaultMaxLines+1 {
			keepLine = false
			return
		}
		separator := 0
		if selectedLineCount > 0 {
			separator = 1
		}
		lineCapacity = DefaultMaxBytes - storedBytes - separator
		if lineCapacity < 0 {
			storing, keepLine = false, false
			return
		}
		keepLine = true
	}
	beginLine()
	appendLine := func(text string) {
		if text == "" {
			return
		}
		lineBytes += len(text)
		if keepLine {
			if line.Len()+len(text) <= lineCapacity {
				line.WriteString(text)
			} else {
				line.Reset()
				keepLine, storing = false, false
			}
		}
	}
	finishLine := func() {
		selected := float64(lineNumber) >= startLine && float64(lineNumber) < endLine
		if selected {
			if selectedLineCount == 0 {
				firstLineBytes = lineBytes
			}
			if selectedLineCount > 0 {
				selectedBytes++
			}
			selectedBytes += lineBytes
			selectedLineCount++
			lastSelectedLineEmpty = lineBytes == 0
			if keepLine {
				if len(retained) > 0 {
					storedBytes++
				}
				text := line.String()
				retained = append(retained, text)
				storedBytes += len(text)
			}
		}
		lineNumber++
		line.Reset()
		lineBytes = 0
		beginLine()
	}
	consume := func(text string) {
		for start := 0; start <= len(text); {
			newline := strings.IndexByte(text[start:], '\n')
			if newline < 0 {
				appendLine(text[start:])
				return
			}
			newline += start
			appendLine(text[start:newline])
			finishLine()
			start = newline + 1
			if start == len(text) {
				return
			}
		}
	}
	stopClose := context.AfterFunc(ctx, func() {
		if closer, ok := source.(io.Closer); ok {
			_ = closer.Close()
		}
	})
	defer stopClose()
	buffer := make([]byte, 32*1024)
	for {
		if ctx.Err() != nil {
			return agent.AgentToolResult{}, errors.New("Operation aborted")
		}
		n, err := source.Read(buffer)
		if n > 0 {
			if float64(lineNumber) >= endLine {
				// UTF-8 decoding cannot add or remove LF bytes. Past the selection, only the file line count matters.
				lineNumber += bytes.Count(buffer[:n], []byte{'\n'})
			} else {
				consume(decoder.Decode(buffer[:n], true))
			}
		}
		if ctx.Err() != nil {
			return agent.AgentToolResult{}, errors.New("Operation aborted")
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return agent.AgentToolResult{}, errors.New(NodeFSError(err, "read", ""))
		}
		if n == 0 {
			continue
		}
	}
	if float64(lineNumber) < endLine {
		consume(decoder.Decode(nil, false))
		finishLine()
	} else {
		lineNumber++
	}
	fileLineCount := lineNumber
	if startLine >= float64(fileLineCount) {
		return agent.AgentToolResult{}, fmt.Errorf("Offset %s is beyond end of file (%d lines total)", jsNumber(*p.Offset), fileLineCount)
	}

	selected := strings.Join(retained, "\n")
	tr := TruncateHead(selected, TruncationOptions{})
	totalLines := selectedLineCount
	if lastSelectedLineEmpty && totalLines > 0 {
		totalLines--
	}
	tr.TotalLines = totalLines
	tr.TotalBytes = selectedBytes
	if totalLines > 0 && firstLineBytes > DefaultMaxBytes {
		tr = TruncationResult{
			Truncated: true, TruncatedBy: "bytes", TotalLines: totalLines, TotalBytes: selectedBytes,
			FirstLineExceedsLimit: true, MaxLines: DefaultMaxLines, MaxBytes: DefaultMaxBytes,
		}
	} else if !tr.Truncated && (selectedLineCount > len(retained) || selectedBytes > storedBytes) {
		tr.Truncated = true
		if len(retained) >= DefaultMaxLines {
			tr.TruncatedBy = "lines"
		} else {
			tr.TruncatedBy = "bytes"
		}
	}
	return formatReadSelection(p, startLine, fileLineCount, hasUserLimit, userLimitedLines, firstLineBytes, tr)
}

var processReadImage = imageprocessing.ProcessImage

// readImage uses the execution model profile before the standalone fallback,
// matching createReadToolDefinition's ctx.model.inputLimits precedence.
func (t *ReadTool) readImage(ctx context.Context, data []byte, mime string) agent.AgentToolResult {
	env, _ := agent.ToolEnvironmentFrom(ctx)
	options := t.ResizeOptions
	if env.InputLimits != nil && env.InputLimits.Images != nil && env.InputLimits.Images.Resize != nil {
		options = env.InputLimits.Images.Resize
	}
	autoResize := t.AutoResizeImages == nil || *t.AutoResizeImages
	processed, processedMIME, hints, err := processReadImage(data, mime, autoResize, options)
	var text string
	if err != nil {
		text = fmt.Sprintf("Read image file [%s]\n%s", mime, err)
	} else {
		text = fmt.Sprintf("Read image file [%s]", processedMIME)
		if hints != "" {
			text += "\n" + hints
		}
	}
	result := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}
	if err == nil {
		result.Content = append(result.Content, ai.ImageContent{MimeType: processedMIME, Data: base64Encode(processed)})
		if env.SupportsImages != nil && !*env.SupportsImages {
			result.Details = &ReadDetails{ImageUnsupportedByModel: env.Model}
		}
	}
	return result
}
