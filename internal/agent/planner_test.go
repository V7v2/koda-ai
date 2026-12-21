package agent

import (
	"context"
	"strings"
	"testing"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/store"
)

func setupTestPlanner(t *testing.T) (*Planner, *store.Store, string) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	proj := st.ListProjects()[0]
	rt := NewRuntime(st)
	pl := NewPlanner(st, rt)
	return pl, st, proj.ID
}

func TestPlanner_SynthesizeAndExecuteExecutiveAssessment(t *testing.T) {
	planner, st, projID := setupTestPlanner(t)

	// Add an invariant context item to test context search step
	_, err := st.AddContextItem(projID, "Security Invariants", domain.ContextKindArchitecturePin, "arch://invariants", "Zero rebinding, loopback bound", true)
	if err != nil {
		t.Fatalf("failed to add context item: %v", err)
	}

	goal := "Prepare an executive launch assessment for Koda and kodadev.in"
	plan, err := planner.SynthesizePlan(projID, "", goal)
	if err != nil {
		t.Fatalf("SynthesizePlan failed: %v", err)
	}

	if plan.Complexity != "complex" {
		t.Errorf("plan complexity = %q, want 'complex'", plan.Complexity)
	}
	if len(plan.Milestones) != 3 {
		t.Errorf("plan milestones count = %d, want 3", len(plan.Milestones))
	}
	if len(plan.Steps) != 3 {
		t.Errorf("plan steps count = %d, want 3", len(plan.Steps))
	}

	// Verify math step
	mathStep := plan.Steps[1]
	if mathStep.ToolName != "workspace.calculate_math" {
		t.Errorf("step 2 tool = %q, want 'workspace.calculate_math'", mathStep.ToolName)
	}
	if mathStep.ToolArgs["expression"] != "(150000 - 12000) / 150000 * 100" {
		t.Errorf("step 2 expr = %q", mathStep.ToolArgs["expression"])
	}

	// Execute the plan and capture streamed events
	var events []domain.PlanExecutionEvent
	err = planner.ExecutePlan(context.Background(), plan, func(ev domain.PlanExecutionEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ExecutePlan failed: %v", err)
	}

	if plan.Status != domain.StepCompleted {
		t.Errorf("final plan status = %q, want 'completed'", plan.Status)
	}

	// Verify all steps completed
	for i, s := range plan.Steps {
		if s.Status != domain.StepCompleted {
			t.Errorf("step %d (%s) status = %q, want 'completed'", i, s.Title, s.Status)
		}
	}

	// Verify math step result contains 92
	if !strings.Contains(plan.Steps[1].Result, "92") {
		t.Errorf("math step result does not contain 92: %q", plan.Steps[1].Result)
	}

	// Verify deliverable contains 92.0% and kodadev.in
	if !strings.Contains(plan.Deliverable, "92.0%") {
		t.Errorf("deliverable missing '92.0%%': %s", plan.Deliverable)
	}
	if !strings.Contains(plan.Deliverable, "kodadev.in") {
		t.Errorf("deliverable missing 'kodadev.in': %s", plan.Deliverable)
	}

	// Verify events were emitted properly
	if len(events) < 7 { // plan_created, 3*(step_started, step_completed), plan_completed
		t.Errorf("expected at least 7 events, got %d", len(events))
	}
}

func TestPlanner_GeneralGoalAndEmptyValidation(t *testing.T) {
	planner, _, projID := setupTestPlanner(t)

	_, err := planner.SynthesizePlan(projID, "", "   ")
	if err == nil {
		t.Fatal("expected error for empty goal, got nil")
	}

	plan, err := planner.SynthesizePlan(projID, "", "Research SQLite vs Flat File performance")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("expected 2 steps for general goal, got %d", len(plan.Steps))
	}
}
