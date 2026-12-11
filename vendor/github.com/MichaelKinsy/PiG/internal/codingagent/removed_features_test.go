package codingagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

// TestSlimKeepsMermaid exercises diagram rendering, not merely the setting or
// command registry, so trimming presentation features cannot turn diagrams off.
func TestSlimKeepsMermaid(t *testing.T) {
	markdown := "```mermaid\ngraph TD\nA[Start] --> B[Done]\n```"
	render := createMermaidMarkdownTransformer(func() string { return "final" }, nil)
	out := render(markdown, extension.MarkdownTransformContext{AvailableWidth: 120})
	if out == markdown || !strings.Contains(out, "Start") || !strings.Contains(out, "Done") {
		t.Fatalf("Mermaid was not rendered: %s", out)
	}
}

// TestExportWritesPortableJSONL preserves portable exports through both the
// default path and an explicit JSONL path.
func TestExportWritesPortableJSONL(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	session := NewSession("export-test", dir)
	var output string
	sc := &SlashContext{CurrentSession: func() *Session { return session }, Append: func(s string) { output = s }}
	for _, arg := range []string{"", filepath.Join(dir, "session.jsonl")} {
		output = ""
		sc.Args = arg
		if err := exportHandler(sc); err != nil {
			t.Fatal(err)
		}
		path := strings.TrimPrefix(output, "Session exported to: ")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var header SessionHeader
		if err := json.Unmarshal(data, &header); err != nil || header.Type != "session" || header.ID != "export-test" {
			t.Fatalf("invalid JSONL export: %s, %v", data, err)
		}
	}
}
