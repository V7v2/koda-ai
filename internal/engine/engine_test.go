package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

// setupTestEngine instantiates an isolated Engine with deterministic in-memory dependencies.
func setupTestEngine(t *testing.T) (*Engine, func()) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("failed to open test store: %v", err)
	}

	cfg := config.Config{DataDir: dir}
	provReg := provider.NewRegistry(cfg, nil)

	eng := NewEngine(st, provReg)

	return eng, func() {
		_ = st.Close()
	}
}

// ── 1. Model Registry & Autonomous Router Tests ─────────────────────────────

func TestRouter_IntentClassificationAndScoring(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	router := eng.Router()
	ctx := context.Background()

	// 1. Coding selection -> Should pick Claude 3.7 or high-score coding model
	decCoding, err := router.SelectModel(ctx, IntentCoding, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("unexpected routing error: %v", err)
	}
	if decCoding.SelectedProvider == "" || decCoding.SelectedModel == "" {
		t.Fatalf("expected non-empty model selection for coding")
	}
	if !strings.Contains(strings.ToLower(decCoding.Reason), "coding") {
		t.Errorf("expected reason to highlight coding capability, got: %s", decCoding.Reason)
	}

	// 2. Research selection -> Should select research specialist (e.g. Perplexity Sonar)
	decResearch, err := router.SelectModel(ctx, IntentResearch, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("unexpected routing error: %v", err)
	}
	if decResearch.SelectedProvider != "perplexity" && decResearch.SelectedProvider != "gemini" {
		t.Errorf("expected perplexity or gemini for research, got %s", decResearch.SelectedProvider)
	}

	// 3. Fallback on provider down in Autonomous Mode
	eng.Capabilities().SetProviderHealth("claude", false)
	decFallback, err := router.SelectModel(ctx, IntentCoding, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("unexpected routing error: %v", err)
	}
	if decFallback.SelectedProvider == "claude" {
		t.Errorf("expected unhealthy claude to be bypassed, got %s", decFallback.SelectedProvider)
	}
	eng.Capabilities().SetProviderHealth("claude", true)
}

func TestRouter_ManualModeCompliance(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	router := eng.Router()
	ctx := context.Background()

	// A. Successful manual choice
	decManual, err := router.SelectModel(ctx, IntentCoding, ComplexityLow, ModeManual, "chatgpt", "gpt-4.1")
	if err != nil {
		t.Fatalf("expected manual choice to succeed, got %v", err)
	}
	if decManual.SelectedProvider != "chatgpt" || decManual.SelectedModel != "gpt-4.1" {
		t.Errorf("expected manual choice chatgpt/gpt-4.1 to be respected, got %s/%s",
			decManual.SelectedProvider, decManual.SelectedModel)
	}

	// B. Missing provider / model in manual mode
	_, errMissing := router.SelectModel(ctx, IntentCoding, ComplexityLow, ModeManual, "", "")
	if !errors.Is(errMissing, ErrManualSelectionRequired) {
		t.Errorf("expected ErrManualSelectionRequired, got %v", errMissing)
	}

	// C. Unknown model requested in manual mode -> MUST fail with explicit error and suggestions
	_, errNotFound := router.SelectModel(ctx, IntentCoding, ComplexityLow, ModeManual, "chatgpt", "gpt-nonexistent-model")
	if !errors.Is(errNotFound, ErrManualModelNotFound) {
		t.Errorf("expected ErrManualModelNotFound, got %v", errNotFound)
	}
	if !strings.Contains(errNotFound.Error(), "suggested alternatives") {
		t.Errorf("expected error to include alternatives as suggestions only, got: %s", errNotFound.Error())
	}

	// D. Unavailable / degraded provider in manual mode -> MUST NOT silently reroute
	eng.Capabilities().SetProviderHealth("chatgpt", false)
	_, errDegraded := router.SelectModel(ctx, IntentCoding, ComplexityLow, ModeManual, "chatgpt", "gpt-4.1")
	if !errors.Is(errDegraded, ErrManualProviderUnavailable) {
		t.Errorf("expected ErrManualProviderUnavailable, got %v", errDegraded)
	}
	if !strings.Contains(errDegraded.Error(), "suggested alternatives") {
		t.Errorf("expected suggestions in error, got: %s", errDegraded.Error())
	}
	eng.Capabilities().SetProviderHealth("chatgpt", true)
}

// ── 2. Task Planner Tests ───────────────────────────────────────────────────

func TestPlanner_MultiStageDecomposition(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	ctx := context.Background()

	// Complex project goal
	task, err := eng.CreateTask(ctx, "user_alice", "Research this website and build me a similar website with backend", ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("unexpected error creating task: %v", err)
	}

	if task.UserID != "user_alice" {
		t.Errorf("expected task to be bound to user_alice, got %s", task.UserID)
	}
	if task.Intent != IntentComplexProject {
		t.Errorf("expected IntentComplexProject, got %v", task.Intent)
	}
	if len(task.Stages) < 3 {
		t.Fatalf("expected at least 3 stages for complex project, got %d", len(task.Stages))
	}

	// Verify stage ordering and tool assignments
	if !strings.Contains(task.Stages[0].Title, "Research") {
		t.Errorf("stage 1 title expected to mention research, got: %s", task.Stages[0].Title)
	}
	if !strings.Contains(task.Stages[1].Title, "Analysis") && !strings.Contains(task.Stages[1].Title, "Architecture") {
		t.Errorf("stage 2 expected to mention analysis/architecture, got: %s", task.Stages[1].Title)
	}
	if !strings.Contains(task.Stages[2].Title, "Design") && !strings.Contains(task.Stages[2].Title, "Interface") {
		t.Errorf("stage 3 expected to mention design/interface, got: %s", task.Stages[2].Title)
	}
	if !strings.Contains(task.Stages[3].Title, "Implementation") && !strings.Contains(task.Stages[3].Title, "Engineering") {
		t.Errorf("stage 4 expected to mention implementation/engineering, got: %s", task.Stages[3].Title)
	}

	// Test empty goal fails
	_, errEmpty := eng.CreateTask(ctx, "user_alice", "", ModeAutonomous, "", "")
	if !errors.Is(errEmpty, ErrEmptyTaskGoal) {
		t.Errorf("expected ErrEmptyTaskGoal, got %v", errEmpty)
	}
}

// ── 3. Tool Execution & Approval Security Tests ──────────────────────────────

func TestTools_ApprovalSecurity(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	tools := eng.Tools()
	ctx := context.Background()

	// 1. Tier 0 Read-Only: Should execute immediately without approval
	out, pending, err := tools.ExecuteTool(ctx, "task_1", "stg_1", "user_alice", "workspace.search_context", map[string]any{"query": "architecture"})
	if err != nil {
		t.Fatalf("tier 0 tool failed: %v", err)
	}
	if pending != nil {
		t.Errorf("tier 0 tool should not require pending approval")
	}
	if !strings.Contains(out, "architecture") {
		t.Errorf("expected output to reflect query, got: %s", out)
	}

	// 2. Tier 2 Sensitive: Production publish MUST require explicit approval
	_, pending2, err2 := tools.ExecuteTool(ctx, "task_1", "stg_2", "user_alice", "system.publish_deployment", map[string]any{"target": "production"})
	if !errors.Is(err2, ErrApprovalRequired) {
		t.Errorf("expected ErrApprovalRequired, got %v", err2)
	}
	if pending2 == nil || pending2.ApprovalID == "" {
		t.Fatalf("expected valid pending approval token")
	}
	if pending2.UserID != "user_alice" {
		t.Errorf("expected approval bound to user_alice, got %s", pending2.UserID)
	}

	// 3. User B cannot approve User A's action
	_, errUnauthorized := tools.ResolveApproval(ctx, pending2.ApprovalID, "user_bob", true)
	if !errors.Is(errUnauthorized, ErrApprovalUnauthorized) {
		t.Errorf("expected ErrApprovalUnauthorized when Bob approves Alice's token, got %v", errUnauthorized)
	}

	// 4. User A approves -> succeeds
	res, errApprove := tools.ResolveApproval(ctx, pending2.ApprovalID, "user_alice", true)
	if errApprove != nil {
		t.Fatalf("approval resolution failed: %v", errApprove)
	}
	if !strings.Contains(res, "deployment triggered") {
		t.Errorf("expected resolution to complete action, got %s", res)
	}

	// 5. Replay protection: Double resolution MUST fail immediately
	_, errDouble := tools.ResolveApproval(ctx, pending2.ApprovalID, "user_alice", true)
	if !errors.Is(errDouble, ErrApprovalNotFound) {
		t.Errorf("expected ErrApprovalNotFound on reuse/replay, got %v", errDouble)
	}

	// 6. Rejected actions must not execute
	_, pendingReject, _ := tools.ExecuteTool(ctx, "task_2", "stg_2", "user_alice", "system.publish_deployment", map[string]any{"target": "production"})
	resReject, errReject := tools.ResolveApproval(ctx, pendingReject.ApprovalID, "user_alice", false)
	if errReject != nil {
		t.Fatalf("rejection resolution failed: %v", errReject)
	}
	if !strings.Contains(resReject, "rejected") {
		t.Errorf("expected rejection note, got %s", resReject)
	}
}

// ── 4. Execution Foundation & Context Chaining Tests ────────────────────────

func TestOrchestrator_RealExecutionAndContextChaining(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	task, err := eng.CreateTask(ctx, "user_alice", "Write a caching layer and benchmark it", ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("failed creating task: %v", err)
	}

	// Launch execution
	errLaunch := eng.LaunchTask(ctx, task.ID, nil)
	if errLaunch != nil {
		t.Fatalf("task execution failed: %v", errLaunch)
	}

	updated, errGet := eng.GetTask(task.ID)
	if errGet != nil {
		t.Fatalf("get task failed: %v", errGet)
	}
	if updated.Status != StatusCompleted {
		t.Errorf("expected task status COMPLETED, got %v", updated.Status)
	}

	// Check that final output contains deliverables
	if len(updated.FinalOutput) < 20 {
		t.Errorf("expected substantial final deliverable, got: %s", updated.FinalOutput)
	}

	// Check stage deliverables
	for _, st := range updated.Stages {
		if st.Status != StatusCompleted {
			t.Errorf("stage %d expected COMPLETED, got %s", st.StageNumber, st.Status)
		}
		if st.OutputSummary == "" {
			t.Errorf("stage %d produced empty output", st.StageNumber)
		}
	}
}

// ── 5. Billing Authorization & Reservation Tests ───────────────────────────

func TestOrchestrator_BudgetReservationFailureBlocksExecution(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	// Inject mock billing with 0 balance
	brokeAuthorizer := NewMockBillingAuthorizer(0)
	eng.SetBillingAuthorizer(brokeAuthorizer)

	ctx := context.Background()
	task, err := eng.CreateTask(ctx, "user_broke", "Perform complex distributed consensus audit", ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("create task failed: %v", err)
	}

	// Launch should fail immediately due to budget authorization
	errLaunch := eng.LaunchTask(ctx, task.ID, nil)
	if !errors.Is(errLaunch, ErrInsufficientBudget) {
		t.Fatalf("expected ErrInsufficientBudget, got: %v", errLaunch)
	}

	updated, _ := eng.GetTask(task.ID)
	if updated.Status != StatusFailed {
		t.Errorf("expected task to be marked FAILED, got %s", updated.Status)
	}
}

// ── 6. Cancellation & Concurrency Safety Tests ──────────────────────────────

func TestOrchestrator_CancellationAndConcurrencySafety(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	ctx := context.Background()
	task, err := eng.CreateTask(ctx, "user_alice", "Long running multi-agent workflow", ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("create task failed: %v", err)
	}

	// Test concurrent reads and cancel
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = eng.GetTask(task.ID)
			_ = eng.ListTasks("user_alice")
		}()
	}

	// Cancel task
	errCancel := eng.CancelTask(task.ID)
	if errCancel != nil {
		t.Fatalf("cancel failed: %v", errCancel)
	}

	wg.Wait()

	cancelled, _ := eng.GetTask(task.ID)
	if cancelled.Status != StatusCancelled {
		t.Errorf("expected CANCELLED, got %s", cancelled.Status)
	}
}

// ── 7. Completion Evaluator Tests ───────────────────────────────────────────

func TestOrchestrator_CompletionEvaluatorRejection(t *testing.T) {
	eng, cleanup := setupTestEngine(t)
	defer cleanup()

	// Inject a strict mock evaluator that rejects deliverables
	rejectingEval := &MockEvaluator{ShouldPass: false, Critique: "Deliverable did not meet mathematical rigor"}
	eng.SetCompletionEvaluator(rejectingEval)

	ctx := context.Background()
	task, err := eng.CreateTask(ctx, "user_alice", "Proof of Byzantine consensus", ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("create task failed: %v", err)
	}

	errLaunch := eng.LaunchTask(ctx, task.ID, nil)
	if !errors.Is(errLaunch, ErrEvaluationFailed) {
		t.Fatalf("expected ErrEvaluationFailed, got: %v", errLaunch)
	}

	updated, _ := eng.GetTask(task.ID)
	if updated.Status != StatusFailed {
		t.Errorf("expected task status FAILED after evaluator rejection, got %s", updated.Status)
	}
	if updated.Metadata["evaluation_critique"] != "Deliverable did not meet mathematical rigor" {
		t.Errorf("expected evaluation critique recorded, got %v", updated.Metadata["evaluation_critique"])
	}
}
