//go:build windows

package broker

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isTransientReadError matches Windows sharing and lock violations that occur
// briefly when a reader opens a synchronized profile file concurrently with an
// atomic rename or real-time scanner.
func isTransientReadError(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// isTransientRenameError matches Windows sharing, lock, and access errors
// returned by MoveFileEx while another reader or scanner holds the target path
// open without delete sharing.
func isTransientRenameError(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
