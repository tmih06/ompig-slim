//go:build windows

package broker

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsTransientFileErrorClassification(t *testing.T) {
	for _, err := range []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION} {
		if !isTransientReadError(err) {
			t.Fatalf("isTransientReadError(%v) = false, want true", err)
		}
		if !isTransientRenameError(err) {
			t.Fatalf("isTransientRenameError(%v) = false, want true", err)
		}
	}
	if isTransientReadError(windows.ERROR_ACCESS_DENIED) {
		t.Fatal("isTransientReadError(ERROR_ACCESS_DENIED) = true, want false")
	}
	if !isTransientRenameError(windows.ERROR_ACCESS_DENIED) {
		t.Fatal("isTransientRenameError(ERROR_ACCESS_DENIED) = false, want true")
	}
}

func TestReadLocalConcurrentWithReplaceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := replaceFile(path, []byte(`{"n":0}`)); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 50 {
			if err := replaceFile(path, []byte(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			if _, err := readLocal(path); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
