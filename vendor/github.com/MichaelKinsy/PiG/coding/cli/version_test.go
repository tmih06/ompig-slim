package cli

import (
	"os"
	"testing"
)

func TestCliVersionStringIsPiByDefault(t *testing.T) {
	original, hadOriginal := os.LookupEnv("PIG_VERSION_FORMAT")
	t.Cleanup(func() {
		var err error
		if hadOriginal {
			err = os.Setenv("PIG_VERSION_FORMAT", original)
		} else {
			err = os.Unsetenv("PIG_VERSION_FORMAT")
		}
		if err != nil {
			t.Errorf("restore PIG_VERSION_FORMAT: %v", err)
		}
	})
	set := func(value string, present bool) {
		t.Helper()
		var err error
		if present {
			err = os.Setenv("PIG_VERSION_FORMAT", value)
		} else {
			err = os.Unsetenv("PIG_VERSION_FORMAT")
		}
		if err != nil {
			t.Fatalf("set PIG_VERSION_FORMAT: %v", err)
		}
	}

	set("", false)
	if got := cliVersionString(); got != UpstreamPackageVersion {
		t.Fatalf("unset PIG_VERSION_FORMAT: got %q, want upstream Pi %q", got, UpstreamPackageVersion)
	}
	set("pi", true)
	if got := cliVersionString(); got != UpstreamPackageVersion {
		t.Fatalf("PIG_VERSION_FORMAT=pi: got %q, want upstream Pi %q", got, UpstreamPackageVersion)
	}
	set("harness", true)
	if got := cliVersionString(); got != Version {
		t.Fatalf("PIG_VERSION_FORMAT=harness: got %q, want harness %q", got, Version)
	}
}
