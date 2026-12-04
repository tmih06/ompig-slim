package codingagent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestMixedImageMentions(t *testing.T) {
	cwd := mentionFixture(t)
	picture := mentionPNGFixture(t, cwd, "sample image.png")
	if err := os.WriteFile(filepath.Join(cwd, "notes.svg"), []byte("readable sketch notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte("loopback document")); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	prompt := `Read @README.md @"sample image.png" @src @` + server.URL + " @blob.bin @notes.svg"
	mentions := prepareFileMentions(ReadFileMentions(t.Context(), ExtractFileMentions(prompt), cwd), true, nil)
	batch := promptMessages(promptContent(prompt, nil), mentions)
	if len(batch) != 2 || batch[0].User == nil || batch[1].Custom == nil {
		t.Fatal("expected the prompt and mention card in one batch")
	}
	payload := base64.StdEncoding.EncodeToString(picture)
	content := batch[0].ContentBlocks()
	if len(content) != 2 || content[0] != (ai.TextContent{Text: prompt}) || content[1] != (ai.ImageContent{Data: payload, MimeType: "image/png"}) {
		t.Fatal("expected the original prompt and a typed image attachment")
	}
	wire, err := json.Marshal(batch[1].Custom)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wire, []byte(payload)) {
		t.Fatal("image payload leaked into the mention message")
	}
	for _, text := range []string{"README.md", "src", "loopback document", "skipped auto-read: binary file", "readable sketch notes"} {
		if !strings.Contains(batch[1].Custom["content"].(string), text) {
			t.Errorf("model-visible mentions missing %q", text)
		}
	}
	rows := FileMentionsOf(batch[1].Custom["details"])
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.Path)
	}
	if !slices.Equal(paths, []string{"README.md", "sample image.png", "src", server.URL, "blob.bin", "notes.svg"}) {
		t.Fatalf("row order = %v", paths)
	}
	if got := fileMentionDetail(rows[1]); got != "image attached" {
		t.Errorf("image row = %q", got)
	}
}

func TestImageMentionConversionAndLimits(t *testing.T) {
	cwd := t.TempDir()
	const bmpFixture = "Qk1OAAAAAAAAADYAAAAoAAAABAAAAAIAAAABABgAAAAAABgAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	bmp, err := base64.StdEncoding.DecodeString(bmpFixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "picture.bmp"), bmp, 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := "Describe @picture.bmp"
	limits := &ai.ModelImageResizeOptions{MaxWidth: 2, MaxHeight: 2}
	mentions := prepareFileMentions(ReadFileMentions(t.Context(), ExtractFileMentions(prompt), cwd), true, limits)
	if len(mentions.images) != 1 || mentions.images[0].MimeType != "image/png" {
		t.Fatal("expected a converted BMP attachment")
	}
	data, err := base64.StdEncoding.DecodeString(mentions.images[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 2 || config.Height != 1 {
		t.Errorf("normalized PNG = %+v, %v", config, err)
	}
	mentions = prepareFileMentions(ReadFileMentions(t.Context(), ExtractFileMentions(prompt), cwd), false, limits)
	if len(mentions.images) != 0 || !strings.Contains(mentions.message.Custom["content"].(string), "image exceeds model input limits") {
		t.Fatal("expected an explicit omission when resize was disabled")
	}
}

func TestInvalidImageMentionsAreSkipped(t *testing.T) {
	cwd := t.TempDir()
	for name, data := range map[string][]byte{
		"truncated.jpg":   {0xff, 0xd8, 0xff},
		"unsupported.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
	} {
		if err := os.WriteFile(filepath.Join(cwd, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Create(filepath.Join(cwd, "oversized.png"))
	if err != nil {
		t.Fatal(err)
	}
	resizeErr := f.Truncate(fileMentionMaxAutoReadBytes + 1)
	closeErr := f.Close()
	if resizeErr != nil || closeErr != nil {
		t.Fatalf("fixture: %v, %v", resizeErr, closeErr)
	}
	paths := []string{"truncated.jpg", "unsupported.svg", "oversized.png"}
	for _, autoResize := range []bool{true, false} {
		mentions := prepareFileMentions(ReadFileMentions(t.Context(), paths, cwd), autoResize, nil)
		if len(mentions.images) != 0 {
			t.Fatal("a skipped image entered the user message")
		}
		rows := FileMentionsOf(mentions.message.Custom["details"])
		if len(rows) != len(paths) {
			t.Fatalf("expected %d skip rows, got %d", len(paths), len(rows))
		}
		for i, row := range rows {
			if row.Path != paths[i] || !strings.HasPrefix(fileMentionDetail(row), "skipped:") {
				t.Errorf("missing skip status for %q: %+v", paths[i], row)
			}
		}
	}
}

func mentionPNGFixture(t *testing.T, cwd, name string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 8, 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, name), buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
