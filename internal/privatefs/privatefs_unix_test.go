//go:build !windows

package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRestrictFileTightensPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Chmod(0644); err != nil {
		t.Fatal(err)
	}
	if err := RestrictFile(file); err != nil {
		t.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0600 {
		t.Fatalf("file mode %o, want 600", mode)
	}
}

func TestWriteFileAtomicPermissions(t *testing.T) {
	for _, test := range []struct {
		perm os.FileMode
		want os.FileMode
	}{
		{0o600, 0o600},
		{0o644, 0o644},
	} {
		path := filepath.Join(t.TempDir(), "state.json")
		if err := WriteFileAtomic(path, []byte("data"), test.perm, nil); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != test.want {
			t.Fatalf("mode for %o = %o, want %o", test.perm, mode, test.want)
		}
	}
}

func TestWriteFileAtomicDirectorySyncErrorMeansPublished(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	moved := filepath.Join(parent, "moved")
	err := WriteFileAtomic(path, []byte("published"), 0o600, func(temp, dest string) error {
		if err := os.Rename(temp, dest); err != nil {
			return err
		}
		if err := os.Rename(dir, moved); err != nil {
			t.Errorf("move directory after publication: %v", err)
		}
		return nil
	})
	var syncErr *DirectorySyncError
	if !errors.As(err, &syncErr) || !IsDirectorySyncError(err) {
		t.Fatalf("err=%v, want a post-publication directory sync error", err)
	}
	data, readErr := os.ReadFile(filepath.Join(moved, "state.json"))
	if readErr != nil || string(data) != "published" {
		t.Fatalf("published content=%q err=%v", data, readErr)
	}
}

func TestEnsurePrivateDirTightensPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDir(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0700 {
		t.Fatalf("directory mode %o, want 700", mode)
	}
}
