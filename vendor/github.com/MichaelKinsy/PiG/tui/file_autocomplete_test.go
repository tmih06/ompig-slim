package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAttachmentSearchLiteralNames checks real fd searches rather than a mock
// that would hide flag parsing and smart-case filtering before ranking.
func TestAttachmentSearchLiteralNames(t *testing.T) {
	fd, err := exec.LookPath("fd")
	if err != nil {
		fd, err = exec.LookPath("fdfind")
	}
	if err != nil {
		t.Skip("fd is not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"README.md", "-notes.txt", "my notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := NewCombinedProvider(nil, dir, fd)
	p.SetAsyncFileSearch(true)
	for _, tc := range []struct{ query, want string }{
		{"@Readme", "@README.md"}, {"@-notes", "@-notes.txt"}, {`@"my no`, `@"my notes.txt"`},
	} {
		t.Run(tc.query, func(t *testing.T) {
			prefix, task, ok := p.SuggestionTask([]string{tc.query}, 0, len(tc.query), false)
			if !ok {
				t.Fatal("missing attachment search")
			}
			items, err := task(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.Value == tc.want {
					lines, _, _ := p.ApplyCompletion([]string{"see " + tc.query}, 0, len("see "+tc.query), item, prefix)
					if lines[0] != "see "+tc.want+" " {
						t.Fatalf("completion = %q", lines[0])
					}
					return
				}
			}
			t.Fatalf("attachment %q missing from %+v", tc.want, items)
		})
	}
}

func TestDirectPathSuggestionsCarryFileTypeMetadata(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := NewCombinedProvider(nil, dir, "")
	suggestions := p.GetSuggestions(context.Background(), []string{"./d"}, 0, 3, AutocompleteSuggestionOptions{Force: true})
	if suggestions == nil || len(suggestions.Items) == 0 {
		t.Fatal("missing direct path suggestions")
	}
	var found bool
	for _, item := range suggestions.Items {
		if item.Label == "demo.go" {
			found = true
			if item.filePath != "demo.go" || item.fileDir {
				t.Fatalf("file metadata = %q, %t", item.filePath, item.fileDir)
			}
		}
	}
	if !found {
		t.Fatalf("demo.go missing from %#v", suggestions.Items)
	}
}
