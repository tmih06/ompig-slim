package privatefs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsurePrivateDirCreatesAndRepeats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "private")
	for range 2 {
		if err := EnsurePrivateDir(path); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("path is not a directory: %s", path)
	}
}

func TestEnsurePrivateDirRejectsEmptyPath(t *testing.T) {
	if err := EnsurePrivateDir(""); err == nil {
		t.Fatal("accepted empty path")
	}
}

func TestSyncDir(t *testing.T) {
	path := t.TempDir()
	if err := SyncDir(path); err != nil {
		t.Fatal(err)
	}
}

func TestWriteFileAtomicReplacesAndLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	for _, want := range []string{"first", "second"} {
		if err := WriteFileAtomic(path, []byte(want), 0o600, nil); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != want {
			t.Fatalf("content = %q, want %q", data, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("directory holds %d entries, want only the destination", len(entries))
	}
}
