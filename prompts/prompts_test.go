package prompts

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var promptDocPathPattern = regexp.MustCompile(`docs/[a-z0-9-]+\.md`)

// TestSystemEmbedsTheFile pins the contract cmd/ompig-slim/main.go relies on: the binary carries
// the prompt from system.md, so an installed ompig-slim never reads the file at
// runtime.
func TestSystemEmbedsTheFile(t *testing.T) {
	got := System()
	if strings.TrimSpace(got) == "" {
		t.Fatal("the embedded prompt is empty; system.md did not reach the binary")
	}
	// The trimmed copy must match the raw embed, with no surrounding blanks.
	if got != strings.TrimSpace(systemMD) {
		t.Error("System() should return the embedded text with surrounding space trimmed")
	}
}

// TestSystemKeepsSectionStructure guards against the prompt silently collapsing
// into one paragraph: the tagged sections are what let a reader, and the model,
// tell policy from tool guidance.
func TestSystemKeepsSectionStructure(t *testing.T) {
	got := System()
	for _, section := range []string{"autonomy", "approach", "tools", "verification", "long_tasks", "harness", "communication"} {
		if !strings.Contains(got, "<"+section+">") {
			t.Errorf("prompt is missing the <%s> section", section)
		}
		if !strings.Contains(got, "</"+section+">") {
			t.Errorf("prompt is missing the </%s> close tag", section)
		}
	}
}

// TestSystemHarnessGuideMatchesDocs verifies the embedded harness guide names
// the Pi-compatible config roots, points at the repository's raw docs root, and
// only references documentation files that actually exist in docs/.
func TestSystemHarnessGuideMatchesDocs(t *testing.T) {
	got := System()
	for _, want := range []string{
		"~/.pi/agent/",
		".pi/",
		"https://raw.githubusercontent.com/tmih06/ompig-slim/main/",
		"https://github.com/tmih06/ompig-slim",
		"docs/harness-setup.md",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt is missing expected harness reference %q", want)
		}
	}
	matches := promptDocPathPattern.FindAllString(got, -1)
	if len(matches) == 0 {
		t.Fatal("expected at least one docs/*.md reference in system.md")
	}
	for _, rel := range matches {
		path := filepath.Join("..", rel)
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("system.md references %s, which does not exist: %v", rel, err)
			continue
		}
		if info.IsDir() {
			t.Errorf("system.md references %s, which is a directory", rel)
		}
	}
}

// TestSystemIsStable confirms repeated calls return identical text, so a prompt
// diff between two runs reflects a real change.
func TestSystemIsStable(t *testing.T) {
	if System() != System() {
		t.Error("System() is not stable between calls")
	}
}
