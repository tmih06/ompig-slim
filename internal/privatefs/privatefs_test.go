package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestWriteFileAtomicFailuresPreserveDestinationAndCleanTemp(t *testing.T) {
	t.Run("missing parent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing", "state.json")
		if err := WriteFileAtomic(path, []byte("data"), 0o600, nil); err == nil {
			t.Fatal("write without a parent succeeded")
		}
	})

	t.Run("rejected rename", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "state.json")
		if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		rejected := errors.New("rename rejected")
		err := WriteFileAtomic(path, []byte("replacement"), 0o600, func(temp, dest string) error {
			return rejected
		})
		if !errors.Is(err, rejected) {
			t.Fatalf("err=%v, want the rename failure", err)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || string(data) != "original" {
			t.Fatalf("destination=%q err=%v, want the original", data, readErr)
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".atomic-") {
				t.Fatalf("temporary file survived: %s", entry.Name())
			}
		}
	})
}

func TestWriteFileAtomicHonorsNonPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := WriteFileAtomic(path, []byte("data"), 0o644, nil); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "data" {
		t.Fatalf("content=%q err=%v", data, err)
	}
}
