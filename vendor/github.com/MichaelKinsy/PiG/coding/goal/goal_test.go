package goal

import "testing"

func TestTrackerForCWDSharesWorkspaceState(t *testing.T) {
	cwd := t.TempDir() + "/workspace"
	first := TrackerForCWD(cwd)
	second := TrackerForCWD(cwd)
	if first != second {
		t.Fatal("workspace trackers differ")
	}
	other := TrackerForCWD(cwd + "-other")
	if other == first {
		t.Fatal("different workspaces share a tracker")
	}
}
