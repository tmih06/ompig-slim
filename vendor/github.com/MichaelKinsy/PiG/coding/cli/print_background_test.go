package cli

import (
	"context"
	"testing"
	"time"
)

func TestPrintBackgroundWaitContextHonoursCeilingOverride(t *testing.T) {
	t.Setenv("OMPIG_PRINT_BG_WAIT_CEILING_MS", "25")
	ctx, cancel := printBackgroundWaitContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("expected deadline")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > time.Second {
		t.Fatalf("unexpected deadline delta: %s", remaining)
	}
}

func TestPrintBackgroundWaitContextZeroMeansNoDeadline(t *testing.T) {
	t.Setenv("OMPIG_PRINT_BG_WAIT_CEILING_MS", "0")
	ctx, cancel := printBackgroundWaitContext(context.Background())
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("zero ceiling produced a deadline")
	}
}
