package ai

import "testing"

// TestCursorUnifiedPoolUsesLargestSignal preserves optional-field precedence,
// over-limit fractions, and the nonnegative floor of the unified weekly pool.
func TestCursorUnifiedPoolUsesLargestSignal(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields map[string]any
		want   float64
	}{
		{"missing signals", map[string]any{}, 0},
		{"percent only", map[string]any{"totalPercentUsed": 25.0}, 0.25},
		{"used only", map[string]any{"used": 500.0}, 0.5},
		{"percent wins", map[string]any{"totalPercentUsed": 75.0, "used": 250.0}, 0.75},
		{"used wins", map[string]any{"totalPercentUsed": 25.0, "used": 750.0}, 0.75},
		{"negative signals", map[string]any{"totalPercentUsed": -25.0, "used": -500.0}, 0},
		{"over limit", map[string]any{"totalPercentUsed": 150.0}, 1.5},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.fields["limit"] = 1000.0
			got := parseCursorUnifiedPool(test.fields)
			if got == nil || got.UsedFraction == nil || *got.UsedFraction != test.want {
				t.Fatalf("pool = %+v, want used fraction %v", got, test.want)
			}
			if *got.Used > *got.Limit || *got.Remaining < 0 {
				t.Fatalf("absolute pool amount is out of bounds: %+v", got)
			}
		})
	}
}
