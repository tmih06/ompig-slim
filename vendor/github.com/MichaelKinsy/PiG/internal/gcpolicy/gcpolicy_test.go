package gcpolicy

import "testing"

func TestShouldRestoreDefault(t *testing.T) {
	t.Parallel()
	if shouldRestoreDefault(FallbackLiveBytes, FallbackAllocatedBytes) {
		t.Fatal("restored at the inclusive boundary")
	}
	if !shouldRestoreDefault(FallbackLiveBytes+1, 0) {
		t.Fatal("ignored an oversized live heap")
	}
	if !shouldRestoreDefault(0, FallbackAllocatedBytes+1) {
		t.Fatal("ignored cumulative allocation in a long low-live run")
	}
}
