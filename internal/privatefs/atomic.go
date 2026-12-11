package privatefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// WriteFileAtomic replaces path with data as one durable step: the data is
// written to a temporary file in the same directory, synced, then renamed
// over the destination and the directory entry is synced where the platform
// supports it. A crash mid-write leaves the previous file intact.
//
// A perm of 0o600 restricts the file to the current user through
// [RestrictFile] (owner-only ACL on Windows); any other perm is applied with
// Chmod. rename, when non-nil, replaces os.Rename so callers can retry a
// transient rename failure (Windows sharing violations); it receives the
// temporary and destination paths.
func WriteFileAtomic(path string, data []byte, perm os.FileMode, rename func(temp, dest string) error) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".atomic-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %s: %w", dir, err)
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()

	if perm == 0o600 {
		err = RestrictFile(file)
	} else {
		err = file.Chmod(perm)
	}
	if err != nil {
		file.Close()
		return fmt.Errorf("restrict temporary file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if rename == nil {
		rename = os.Rename
	}
	if err := rename(name, path); err != nil {
		return fmt.Errorf("rename temporary file over %s: %w", path, err)
	}
	if err := SyncDir(dir); err != nil {
		return &DirectorySyncError{Dir: dir, Err: err}
	}
	return nil
}

// DirectorySyncError reports that the destination was already published but
// syncing its directory entry failed. The write or removal is therefore visible
// to readers even though the durability step failed, and callers that notify on
// publication must treat those facts separately.
type DirectorySyncError struct {
	Dir string
	Err error
}

func (e *DirectorySyncError) Error() string {
	return fmt.Sprintf("sync directory %s: %v", e.Dir, e.Err)
}

func (e *DirectorySyncError) Unwrap() error { return e.Err }

// IsDirectorySyncError reports whether err is a post-publication directory
// durability failure from WriteFileAtomic.
func IsDirectorySyncError(err error) bool {
	var target *DirectorySyncError
	return errors.As(err, &target)
}
