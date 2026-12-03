package codingagent

// Auto-read of `@path` and `@url` mentions in a submitted prompt: a mention is
// read here and delivered beside the prompt, so the model does not spend a turn
// calling read. ReadFileMentions owns the reading, FileMentionsMessage the
// delivery, and file_mentions_card.go the transcript rows.
//
// pig additive (D253).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/tools"
	"github.com/MichaelKinsy/PiG/internal/imageprocessing"
	"github.com/MichaelKinsy/PiG/internal/jsstring"
	"github.com/MichaelKinsy/PiG/internal/lazyregexp"
	"github.com/MichaelKinsy/PiG/internal/webtools"
)

// fileMentionMaxAutoReadBytes bounds a mentioned file's auto-read. A larger file
// is reported by size instead of being read into the prompt, as upstream does.
const fileMentionMaxAutoReadBytes = 5 * 1024 * 1024

// fileMentionDirEntryLimit caps a mentioned directory's listing. Upstream's
// DEFAULT_DIR_LIMIT is 500 entries.
const fileMentionDirEntryLimit = 500

// fileMentionRegex matches `@path`, `@"quoted path"` and `@'quoted path'`.
// Group 1 and 2 are the quoted forms, group 3 the bare token.
var fileMentionRegex = lazyregexp.New(`@(?:"([^"]+)"|'([^']+)'|([^\s@]+))`)

// fileMentionLeadingPunct and fileMentionTrailingPunct are stripped from a bare
// mention, so `(@src/a.ts),` resolves to `src/a.ts`.
//
// A URL keeps its own `:` and `/`, which are not stripped, and a trailing `.`
// is stripped like any sentence period. The cost is a URL that genuinely ends in
// one, such as `@https://host/doc.`; that path is prose in the same way, so the
// fix is to quote the mention, which the selector supports.
const (
	fileMentionLeadingPunct  = "`\"'([{<"
	fileMentionTrailingPunct = ")]}>.,;:!?\"'`"
)

// FileMention is one mentioned path and the text auto-read produced for it.
// The transcript card renders these rows; the provider receives the same
// content as a developer message. The JSON tags are the session entry's
// `details` shape, which is how a resumed transcript rebuilds the card.
type FileMention struct {
	// Path is the mention as the user wrote it, without the `@`.
	Path string `json:"path"`
	// Content is the auto-read text: the truncated file, the directory
	// listing, or the reason the read was skipped.
	Content string `json:"content"`
	// LineCount is the number of lines Content holds for a file, or the
	// directory entries for a directory listing. Zero for a skipped read.
	LineCount int `json:"lineCount,omitempty"`
	// ByteSize is the mentioned file's size when it was skipped as too large
	// or binary, so the card can name it.
	ByteSize int64 `json:"byteSize,omitempty"`
	// IsDirectory marks a directory listing rather than file content.
	IsDirectory bool `json:"isDirectory,omitempty"`
	// IsURL marks a fetched http(s) document rather than local content.
	IsURL bool `json:"isURL,omitempty"`
	// Skipped is the reason the content was not read, or "" when it was.
	Skipped       string `json:"skippedReason,omitempty"`
	ImageAttached bool   `json:"imageAttached,omitempty"`
}

type localImageMention struct {
	row  int
	data []byte
	mime string
}

type fileMentionRead struct {
	rows   []FileMention
	images []localImageMention
}

// fileMentionIsBoundary reports whether a mention may start at index: upstream
// requires a start-of-text or whitespace/opening-punctuation boundary so
// `user@host` is prose.
func fileMentionIsBoundary(text string, index int) bool {
	if index == 0 {
		return true
	}
	switch text[index-1] {
	case ' ', '\t', '\n', '\r', '(', '[', '{', '<', '"', '\'', '`':
		return true
	}
	return false
}

// fileMentionPath cleans a bare mention token: leading and trailing punctuation
// around a path is prose, not part of the name.
func fileMentionPath(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimLeft(raw, fileMentionLeadingPunct)
	raw = strings.TrimRight(raw, fileMentionTrailingPunct)
	return strings.TrimSpace(raw)
}

// ExtractFileMentions returns the distinct paths a prompt mentions, in first
// appearance order, including quoted mentions with spaces. It never fails: a
// mention that is not an existing path is prose and is dropped later by
// ReadFileMentions.
func ExtractFileMentions(text string) []string {
	mentions := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, match := range fileMentionRegex.FindAllStringSubmatchIndex(text, -1) {
		if !fileMentionIsBoundary(text, match[0]) {
			continue
		}
		var path string
		switch {
		case match[2] >= 0:
			path = strings.TrimSpace(text[match[2]:match[3]])
		case match[4] >= 0:
			path = strings.TrimSpace(text[match[4]:match[5]])
		case match[6] >= 0:
			path = fileMentionPath(text[match[6]:match[7]])
		}
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		mentions = append(mentions, path)
	}
	return mentions
}

// isFileMentionURL reports whether a mention is an http(s) document rather than
// a filesystem path. It is the read tool's own test, so `@https://…` and a
// `read` of the same URL take the same branch.
//
// pig additive (D253): Pi's mention port reads the filesystem only.
func isFileMentionURL(mention string) bool {
	return tools.IsReadableURLPath(mention)
}

// fileMentionURLTimeout bounds one mention fetch. It matches the read tool's
// whole-call deadline, so a mentioned URL cannot hang the worker longer than a
// manual read would.
const fileMentionURLTimeout = webtools.DefaultFetchTimeout

// pig additive (D253): a mentioned URL is fetched, which Pi never does.
//
// readFileMentionURL fetches a mentioned URL through the read tool's own fetch
// and rendering, so the auto-read and a later `read` of the same URL report the
// same text and continuation notes. A fetch failure is reported in the content
// rather than dropped: a URL the user asked for is worth naming, unlike a path
// that turned out to be prose.
func readFileMentionURL(ctx context.Context, mention string) (FileMention, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fileMentionURLTimeout)
	defer cancel()
	result, err := webtools.Fetch(fetchCtx, mention, webtools.FetchOptions{Reader: "native", Timeout: fileMentionURLTimeout})
	if err != nil {
		if ctx.Err() != nil {
			return FileMention{}, false
		}
		return FileMention{
			Path:    mention,
			Content: "(skipped auto-read: " + err.Error() + ")",
			IsURL:   true,
			Skipped: "fetchFailed",
		}, true
	}
	// The read tool renders this fetch for the model; the mention carries the same
	// text so a later `read` of the URL is answered already.
	rendered := tools.RenderURLText(result)
	return FileMention{Path: mention, Content: rendered.Text, LineCount: rendered.Lines, IsURL: true}, true
}

// fileMentionText truncates a mentioned file exactly as the read tool would,
// so the auto-read and a later read call report the same text.
func fileMentionText(content string) (string, int) {
	result := tools.TruncateHead(content, tools.TruncationOptions{})
	lines := strings.Count(content, "\n") + 1
	output := result.Content
	if result.Truncated {
		if warning := tools.FormatTruncationWarning(result); warning != "" {
			output += "\n\n" + warning
		}
	}
	return output, lines
}

// fileMentionDirectory lists a mentioned directory the way the read tool lists
// one (directories first, `name/`), one entry per line and capped at
// fileMentionDirEntryLimit.
func fileMentionDirectory(path string) (string, int, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", 0, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.SliceStable(names, func(i, j int) bool {
		dirI, dirJ := strings.HasSuffix(names[i], "/"), strings.HasSuffix(names[j], "/")
		if dirI != dirJ {
			return dirI
		}
		return names[i] < names[j]
	})
	if len(names) == 0 {
		// Zero entries, so the card can say "empty" instead of "0 entries".
		return "(empty directory)", 0, nil
	}
	count := len(names)
	if count > fileMentionDirEntryLimit {
		names = names[:fileMentionDirEntryLimit]
	}
	output, _ := fileMentionText(strings.Join(names, "\n"))
	if count > fileMentionDirEntryLimit {
		output += fmt.Sprintf("\n\n[%d entries limit reached. Use read with limit=%d for more]", fileMentionDirEntryLimit, fileMentionDirEntryLimit*2)
	}
	return output, count, nil
}

// ReadFileMentions resolves each mention against cwd and auto-reads it. A URL
// mention is fetched instead. A mention that is neither an http(s) URL nor an
// existing path is skipped silently, as upstream does: the `@` selector inserts
// a real path, so anything else is prose.
func ReadFileMentions(ctx context.Context, mentions []string, cwd string) fileMentionRead {
	result := fileMentionRead{rows: make([]FileMention, 0, len(mentions))}
	for _, mention := range mentions {
		if isFileMentionURL(mention) {
			if fetched, ok := readFileMentionURL(ctx, mention); ok {
				result.rows = append(result.rows, fetched)
			}
			continue
		}
		if cwd == "" {
			// A session without a working directory can still read a URL, but a
			// relative path must not resolve against the process directory.
			continue
		}
		absolute, err := tools.ResolveReadPath(mention, cwd)
		if err != nil {
			continue
		}
		info, err := os.Stat(absolute)
		if err != nil {
			continue
		}
		if info.IsDir() {
			content, count, err := fileMentionDirectory(absolute)
			if err != nil {
				continue
			}
			result.rows = append(result.rows, FileMention{Path: mention, Content: content, LineCount: count, IsDirectory: true})
			continue
		}
		// A named pipe, socket or device would block or stream forever, so only a
		// regular file is read. A directory took the listing branch above.
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > fileMentionMaxAutoReadBytes {
			result.rows = append(result.rows, FileMention{
				Path:     mention,
				Content:  "(skipped auto-read: too large, " + tools.FormatSize(int(info.Size())) + ")",
				ByteSize: info.Size(),
				Skipped:  "tooLarge",
			})
			continue
		}
		data, err := readFileMentionBounded(absolute)
		if errors.Is(err, errFileMentionTooLarge) {
			result.rows = append(result.rows, FileMention{
				Path:     mention,
				Content:  "(skipped auto-read: too large, " + tools.FormatSize(int(fileMentionMaxAutoReadBytes)) + ")",
				ByteSize: fileMentionMaxAutoReadBytes,
				Skipped:  "tooLarge",
			})
			continue
		}
		if err != nil {
			continue
		}
		if detected := imageprocessing.DetectSupportedImageMimeType(data); detected != "" {
			result.images = append(result.images, localImageMention{row: len(result.rows), data: data, mime: detected})
			result.rows = append(result.rows, FileMention{Path: mention})
			continue
		}
		if isUnsupportedImageMention(data) {
			row := FileMention{Path: mention}
			row.skipImage("unsupported or invalid image")
			result.rows = append(result.rows, row)
			continue
		}
		if isProbablyBinary(data) {
			result.rows = append(result.rows, FileMention{
				Path:     mention,
				Content:  "(skipped auto-read: binary file, " + tools.FormatSize(len(data)) + ")",
				ByteSize: info.Size(),
				Skipped:  "binary",
			})
			continue
		}
		content, lines := fileMentionText(string(data))
		result.rows = append(result.rows, FileMention{Path: mention, Content: content, LineCount: lines})
	}
	return result
}

func isUnsupportedImageMention(data []byte) bool {
	if strings.HasPrefix(http.DetectContentType(data), "image/") {
		return true
	}
	header := bytes.TrimSpace(data[:min(len(data), 512)])
	if bytes.HasPrefix(header, []byte("<?xml")) {
		_, tail, found := bytes.Cut(header, []byte("?>"))
		if found {
			header = bytes.TrimSpace(tail)
		}
	}
	return bytes.HasPrefix(header, []byte("<svg")) && len(header) > 4 && bytes.ContainsRune([]byte(" \t\r\n/>"), rune(header[4]))
}

func (mention *FileMention) skipImage(reason string) {
	mention.Skipped = "imageFailed"
	mention.Content = "(skipped auto-read: " + reason + ")"
}

// readFileMentionBounded reads at most fileMentionMaxAutoReadBytes+1 bytes, so a
// file that grew between stat and read cannot pull an unbounded buffer into
// memory. More than the limit reports itself as too large.
func readFileMentionBounded(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, fileMentionMaxAutoReadBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > fileMentionMaxAutoReadBytes {
		return nil, errFileMentionTooLarge
	}
	return data, nil
}

// errFileMentionTooLarge reports a file that grew past the auto-read limit
// between the stat and the read.
var errFileMentionTooLarge = errors.New("file mention exceeds auto-read limit")

// isProbablyBinary reports whether data holds a NUL byte in its first 8KB,
// which is how git and OMP separate text from binary without a MIME table.
func isProbablyBinary(data []byte) bool {
	window := data
	if len(window) > 8192 {
		window = window[:8192]
	}
	for _, b := range window {
		if b == 0 {
			return true
		}
	}
	return false
}

// FileMentionsText is the developer message the model receives for the
// mentions: one `<file path="...">` block per mention, in prompt order.
// It returns "" when nothing was read.
func FileMentionsText(mentions []FileMention) string {
	if len(mentions) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, mention := range mentions {
		if builder.Len() > 0 {
			builder.WriteString("\n")
		}
		builder.WriteString(`<file path="`)
		builder.WriteString(mention.Path)
		builder.WriteString(`">`)
		builder.WriteString("\n")
		builder.WriteString(mention.Content)
		builder.WriteString("\n</file>")
	}
	return builder.String()
}

// FileMentionsCustomType is the custom message type that carries an auto-read.
// Its content is the model-visible text; its details are the rows the
// transcript card draws, so a resumed session rebuilds the same tree.
const FileMentionsCustomType = "file-mentions"

// FileMentionsMessage builds the custom message that delivers mentions beside
// the prompt that mentioned them. displays is always true: the card is the
// point of the message. The returned message is ready for Agent.QueueNextTurn,
// Steer or FollowUp.
func FileMentionsMessage(mentions []FileMention) agent.AgentMessage {
	return agent.AgentMessage{Custom: map[string]any{
		"role":       agent.RoleCustom,
		"customType": FileMentionsCustomType,
		"content":    FileMentionsText(mentions),
		"display":    true,
		"details":    map[string]any{"mentions": mentions},
		"timestamp":  time.Now().UnixMilli(),
	}}
}

// FileMentionsOf decodes the mentions an auto-read message or session entry
// carries. Details arrive as []FileMention for a message this process built and
// as decoded JSON for one loaded from a session file, so both are normalized.
func FileMentionsOf(details any) []FileMention {
	switch details := details.(type) {
	case map[string]any:
		return fileMentionsFromJSON(details["mentions"])
	case []FileMention:
		return details
	}
	return fileMentionsFromJSON(details)
}

// fileMentionsFromJSON decodes a mentions value that reached this process as
// JSON: a []any of objects, or their encoded form.
func fileMentionsFromJSON(value any) []FileMention {
	if value == nil {
		return nil
	}
	if mentions, ok := value.([]FileMention); ok {
		return mentions
	}
	encoded, err := jsstring.MarshalJSON(value)
	if err != nil {
		return nil
	}
	var wrapper struct {
		Mentions []FileMention `json:"mentions"`
	}
	if json.Unmarshal(encoded, &wrapper) == nil && len(wrapper.Mentions) > 0 {
		return wrapper.Mentions
	}
	var mentions []FileMention
	if json.Unmarshal(encoded, &mentions) != nil {
		return nil
	}
	return mentions
}
