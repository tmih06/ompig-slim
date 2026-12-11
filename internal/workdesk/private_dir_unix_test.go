//go:build !windows

package workdesk_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"ompig-slim/internal/workdesk"
)

func assertStatePrivatePath(tb testing.TB, path string) {
	tb.Helper()
	info, err := os.Stat(path)
	if err != nil {
		tb.Fatal(err)
	}
	perm := info.Mode().Perm()
	if info.IsDir() && perm != 0700 || !info.IsDir() && perm&0077 != 0 {
		tb.Fatalf("path is not private: %s (%o)", path, perm)
	}
}

func TestStatusDoesNotChangeDatabasePermissions(t *testing.T) {
	state, cwd := fixture(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, "done") })
	args := []string{"run", "--state", state, "--cwd", cwd, "--model", "desk-fixture/fixture", "--request-id", "inspect", "finish"}
	if err := workdesk.Run(t.Context(), args, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "session.sqlite")
	const mode = 0o644
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := workdesk.Run(t.Context(), []string{"status", "--state", state}, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Fatalf("status changed database mode to %o, want %o", got, mode)
	}
}

func makeWidePath(t testing.TB, path string) {
	t.Helper()
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
}

func assertWidePath(t testing.TB, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 == 0 {
		t.Fatalf("path unexpectedly private: %s (%o)", path, info.Mode().Perm())
	}
}
