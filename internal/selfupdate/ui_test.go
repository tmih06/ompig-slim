package selfupdate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{
		0:                  "0 B",
		999:                "999 B",
		1024:               "1.0 KB",
		1536:               "1.5 KB",
		1024 * 1024:        "1.0 MB",
		34_000_000:         "32.4 MB",
		1024 * 1024 * 1024: "1.0 GB",
	}
	for input, want := range cases {
		if got := humanBytes(input); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", input, got, want)
		}
	}
}

// TestMarkColorModeSkipsTheTmuxProbe pins the reason markColorMode does not call
// tui.GetTerminalColorMode directly: that path shells out to `tmux` to ask about
// OSC 8 hyperlinks, which cannot change the answer inside tmux because COLORTERM
// decides it either way. The probe is a fork and a round trip before the user
// sees the mark, so an update inside tmux must not pay for it.
func TestMarkColorModeSkipsTheTmuxProbe(t *testing.T) {
	// A tmux script on PATH that answers the probe and records that it ran.
	// Testing the error case would not distinguish anything: that function
	// reports false when the probe fails, so the mode would still come out
	// 256-color and only the marker would differ.
	t.Setenv("TMUX", "/tmp/tmux-0/default,1,0")
	t.Setenv("TERM", "screen-256color")
	// No truecolor hint from the environment, so 256-color is the expected answer.
	t.Setenv("COLORTERM", "")
	t.Setenv("PI_TRUE_COLOR", "")

	marker := filepath.Join(t.TempDir(), "probe-ran")
	dir := t.TempDir()
	script := "#!/bin/sh\ntouch '" + marker + "'\nprintf 'hyperlinks\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if got := markColorMode(); got != tui.TerminalColorMode256 {
		t.Fatalf("markColorMode = %q, want %q on a terminal with no truecolor hint", got, tui.TerminalColorMode256)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("markColorMode ran the tmux hyperlink probe")
	}
}

func TestBannerMatchesStartupMarkWithoutColor(t *testing.T) {
	var out bytes.Buffer
	// A bytes.Buffer is never a terminal, so this exercises the plain path.
	printBanner(&out)
	text := out.String()
	if strings.Contains(text, "\x1b") {
		t.Fatalf("plain banner contains an escape sequence: %q", text)
	}
	// The rows are the startup header's, with its escapes stripped: the covered
	// half of the M and the G stay visible as half blocks, not solid cells.
	if !strings.Contains(text, "█▀█ █▄ ▄█ ▀▀█     █▀▀ █▀█ -slim") {
		t.Fatalf("banner is missing the startup top row: %q", text)
	}
	if !strings.Contains(text, "█▄█ █ ▀ █ █▀ █ in █▄█ █▄█") {
		t.Fatalf("banner is missing the startup bottom row: %q", text)
	}
}

func TestProgressStaysSilentWhenNotATerminal(t *testing.T) {
	// A redirected stderr should log decisions, not carriage returns.
	var out bytes.Buffer
	meter := newProgress(&out, "download")
	meter.set(500, 1000)
	meter.finish("archive downloaded")
	if out.Len() != 0 {
		t.Fatalf("non-terminal progress wrote %q", out.String())
	}
}

func TestProgressRendersBarAndPercentOnATerminal(t *testing.T) {
	var out bytes.Buffer
	meter := newProgress(&out, "download")
	// Force the terminal path: a bytes.Buffer cannot be a character device.
	meter.enabled = true

	meter.set(0, 1000)
	half := out.String()
	if !strings.Contains(half, "0%") {
		t.Fatalf("first draw is missing the percentage: %q", half)
	}

	meter.set(500, 1000)
	meter.set(999, 1000)
	meter.finish("archive downloaded")

	final := out.String()
	if !strings.Contains(final, "archive downloaded") {
		t.Fatalf("finish did not write the summary: %q", final)
	}
	// The settled line is terminated, so later output cannot overwrite it.
	if !strings.HasSuffix(final, "archive downloaded\n") {
		t.Fatalf("summary is not newline-terminated: %q", final)
	}
}

func TestProgressDrawsOnlyWhenThePercentageChanges(t *testing.T) {
	var out bytes.Buffer
	meter := newProgress(&out, "download")
	meter.enabled = true
	meter.set(0, 1000)
	first := out.Len()
	// A poll that sees no new bytes must not redraw the same line.
	meter.set(0, 1000)
	meter.set(1, 1000) // still 0%
	if out.Len() != first {
		t.Fatalf("progress redrew for an unchanged percentage")
	}
	meter.set(10, 1000) // now 1%
	if out.Len() == first {
		t.Fatalf("progress did not redraw when the percentage changed")
	}
}

func TestProgressWithoutAKnownTotalShowsTheCount(t *testing.T) {
	var out bytes.Buffer
	meter := newProgress(&out, "download")
	meter.enabled = true
	// A chunked response or a redirect to a signed URL can omit Content-Length.
	meter.set(2048, 0)
	if !strings.Contains(out.String(), "2.0 KB") {
		t.Fatalf("count-only meter is missing the size: %q", out.String())
	}
}
