package todo

import "testing"

func TestTodoInitAndAppendAcceptSingularTask(t *testing.T) {
	phases, errs := Apply(nil, Params{Op: OpInit, Phase: "finish", Task: "Run final tests"})
	if len(errs) != 0 {
		t.Fatalf("init with singular task failed: %v", errs)
	}
	if len(phases) != 1 || phases[0].Name != "finish" || len(phases[0].Tasks) != 1 || phases[0].Tasks[0].Content != "Run final tests" {
		t.Fatalf("unexpected phases after singular init: %+v", phases)
	}

	phases, errs = Apply(phases, Params{Op: OpAppend, Phase: "finish", Task: "Verify edge cases"})
	if len(errs) != 0 {
		t.Fatalf("append with singular task failed: %v", errs)
	}
	if len(phases[0].Tasks) != 2 || phases[0].Tasks[1].Content != "Verify edge cases" {
		t.Fatalf("unexpected phases after singular append: %+v", phases)
	}
}

func TestTodoFindTaskStripsRenderedStatusSuffix(t *testing.T) {
	phases, errs := Apply(nil, Params{Op: OpInit, Phase: "finish", Items: []string{"Re-run full test suite", "Check syntax"}})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	// Mark done using the rendered "[in_progress]" suffix copied from Summary output.
	phases, errs = Apply(phases, Params{Op: OpDone, Task: "Re-run full test suite [in_progress]"})
	if len(errs) != 0 {
		t.Fatalf("done with [in_progress] suffix failed: %v", errs)
	}
	if phases[0].Tasks[0].Status != StatusCompleted {
		t.Fatalf("expected task completed, got %s", phases[0].Tasks[0].Status)
	}

	// Also handle " [pending] (finish)" and " (in progress)".
	phases, errs = Apply(phases, Params{Op: OpDone, Task: "Check syntax [pending] (finish)"})
	if len(errs) != 0 {
		t.Fatalf("done with [pending] (phase) suffix failed: %v", errs)
	}
	if phases[0].Tasks[1].Status != StatusCompleted {
		t.Fatalf("expected second task completed, got %s", phases[0].Tasks[1].Status)
	}
}
