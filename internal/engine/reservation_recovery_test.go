package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"kodadev.in/koda/internal/billing"
)

func TestReservationReconcilerLifecycleAndConcurrency(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 100*time.Millisecond)

	ctx := context.Background()
	userID := "user_reconcile_test"
	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	// Create a reservation that becomes stale
	resTx, err := ws.Reserve(ctx, userID, 200, "task_term_1", "Test reservation")
	if err != nil {
		t.Fatalf("failed to create reservation: %v", err)
	}

	// Create completed task matching this reference
	completedTask := &TaskRecord{
		ID:        "task_term_1",
		UserID:    userID,
		Status:    StatusCompleted,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
		UpdatedAt: time.Now().UTC().Add(-50 * time.Minute),
	}
	_ = taskRepo.SaveTask(ctx, completedTask)

	// Wait past stale threshold
	time.Sleep(120 * time.Millisecond)

	// Test concurrent execution safety: run multiple reconciliation passes simultaneously
	var wg sync.WaitGroup
	var counts []int
	var mu sync.Mutex

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, rErr := reconciler.ReconcileOrphanedReservations(context.Background())
			if rErr == nil {
				mu.Lock()
				counts = append(counts, c)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Exactly 1 reservation should have been reconciled across all concurrent executions
	totalReconciled := 0
	for _, c := range counts {
		totalReconciled += c
	}
	if totalReconciled != 1 {
		t.Fatalf("expected exactly 1 total reconciled reservation, got: %d across %v", totalReconciled, counts)
	}

	// Verify wallet reserved balance is 0 and available is 1000
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 0 || w.AvailableBalance() != 1000 {
		t.Errorf("expected 0 reserved and 1000 available after reconciliation, got: reserved=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}

	// Re-running reconciliation repeatedly is safe and produces 0
	c, err := reconciler.ReconcileOrphanedReservations(context.Background())
	if err != nil {
		t.Fatalf("unexpected error on repeated reconciliation: %v", err)
	}
	if c != 0 {
		t.Errorf("expected 0 reconciled on clean state, got: %d", c)
	}
	_ = resTx
}

func TestReservationReconcilerCancellation(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)

	cancelCtx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		reconciler.RunPeriodic(cancelCtx, 20*time.Millisecond)
		close(done)
	}()

	// Allow one tick
	time.Sleep(50 * time.Millisecond)
	// Cancel
	cancel()

	select {
	case <-done:
		// Clean exit verified
	case <-time.After(500 * time.Millisecond):
		t.Fatal("RunPeriodic did not stop within 500ms after context cancellation")
	}
}


func TestReservationReconciler_PreservesSubmittedAndUnknownAttempts(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)
	ctx := context.Background()
	userID := "user_safety_preserve"
	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Create reservation for attempt in ATTEMPT_SUBMITTED
	resTx1, err := ws.Reserve(ctx, userID, 500, "task_term_submitted", "Hold 500")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}
	att1 := billing.ProviderAttempt{
		ID:            "att_submitted_test",
		UserID:        userID,
		TaskID:        "task_term_submitted",
		Provider:      "openai",
		Model:         "gpt-4o",
		Status:        billing.AttemptStatusAttemptSubmitted,
		ReservationID: resTx1.ID,
		CreatedAt:     time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = memRepo.CreateAttempt(ctx, att1)

	// Mark task as completed (a terminal state that previously caused blind release!)
	completedTask := &TaskRecord{
		ID:        "task_term_submitted",
		UserID:    userID,
		Status:    StatusCompleted,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
		UpdatedAt: time.Now().UTC().Add(-50 * time.Minute),
	}
	_ = taskRepo.SaveTask(ctx, completedTask)

	// Wait past stale age
	time.Sleep(25 * time.Millisecond)

	// Run reconciliation
	reconciled, err := reconciler.ReconcileOrphanedReservations(ctx)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if reconciled != 0 {
		t.Fatalf("financial invariant violated: submitted attempt reservation was released! Reconciled count: %d", reconciled)
	}

	// Verify reservation remains held
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 500 || w.AvailableBalance() != 1500 {
		t.Fatalf("expected 500 reserved and 1500 available, got reserved=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}
}

func TestReservationReconciler_OrphanReferenceRecovery_PreDispatch(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)
	ctx := context.Background()
	userID := "user_orphan_predispatch"
	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Create attempt in REQUEST_CREATED (or RESERVATION_ACQUIRED) without ReservationID yet
	att := billing.ProviderAttempt{
		ID:        "att_orphan_pre_1",
		UserID:    userID,
		TaskID:    "task_op_1",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    billing.AttemptStatusReservationAcquired,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
	}
	_, err := memRepo.CreateAttempt(ctx, att)
	if err != nil {
		t.Fatalf("create attempt failed: %v", err)
	}

	// Create reservation with reference "res_" + attemptID (representing crash before attempt.ReservationID was saved)
	resTx, err := ws.Reserve(ctx, userID, 400, "res_"+att.ID, "Reservation for attempt")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}

	// Wait past stale age
	time.Sleep(25 * time.Millisecond)

	// Reconcile
	reconciled, err := reconciler.ReconcileOrphanedReservations(ctx)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("expected 1 reconciled reservation, got: %d", reconciled)
	}

	// Wallet must be released
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 0 || w.AvailableBalance() != 2000 {
		t.Fatalf("expected 0 reserved and 2000 avail, got res=%d avail=%d", w.ReservedBalance, w.AvailableBalance())
	}

	// Attempt must be updated with reservation ID and transitioned to RELEASED
	freshAtt, err := memRepo.GetAttempt(ctx, att.ID)
	if err != nil {
		t.Fatalf("get attempt failed: %v", err)
	}
	if freshAtt.ReservationID != resTx.ID {
		t.Fatalf("expected reconciled ReservationID %s, got: %s", resTx.ID, freshAtt.ReservationID)
	}
	if freshAtt.Status != billing.AttemptStatusReleased {
		t.Fatalf("expected attempt status RELEASED, got: %s", freshAtt.Status)
	}
}

func TestReservationReconciler_OrphanReferenceRecovery_PreservesSubmitted(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)
	ctx := context.Background()
	userID := "user_orphan_submitted"
	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Attempt that reached ATTEMPT_SUBMITTED
	att := billing.ProviderAttempt{
		ID:        "att_orphan_sub_1",
		UserID:    userID,
		TaskID:    "task_os_1",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    billing.AttemptStatusAttemptSubmitted,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = memRepo.CreateAttempt(ctx, att)

	_, err := ws.Reserve(ctx, userID, 400, "res_"+att.ID, "Reservation for submitted attempt")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}

	time.Sleep(25 * time.Millisecond)

	reconciled, err := reconciler.ReconcileOrphanedReservations(ctx)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if reconciled != 0 {
		t.Fatalf("safety violation: submitted attempt reservation was released! count: %d", reconciled)
	}

	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 400 {
		t.Fatalf("expected 400 reserved, got: %d", w.ReservedBalance)
	}
}

func TestReservationReconciler_OrphanReferenceRecovery_UserMismatch_FailClosed(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)
	ctx := context.Background()
	userA := "user_orphan_a"
	userB := "user_orphan_b"
	_, _ = ws.TopUp(ctx, userA, 2000, "top_1", "Seed", nil)

	// Attempt belongs to user B
	att := billing.ProviderAttempt{
		ID:        "att_orphan_userb",
		UserID:    userB,
		TaskID:    "task_ub_1",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    billing.AttemptStatusReservationAcquired,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = memRepo.CreateAttempt(ctx, att)

	// But reservation belongs to user A with reference pointing to user B's attempt!
	_, err := ws.Reserve(ctx, userA, 400, "res_"+att.ID, "Reservation mismatch")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}

	time.Sleep(25 * time.Millisecond)

	reconciled, err := reconciler.ReconcileOrphanedReservations(ctx)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if reconciled != 0 {
		t.Fatalf("security violation: user mismatch reservation was released! count: %d", reconciled)
	}

	w, _ := ws.GetWallet(ctx, userA)
	if w.ReservedBalance != 400 {
		t.Fatalf("expected user A 400 reserved, got: %d", w.ReservedBalance)
	}
}

func TestReservationReconciler_OrphanReferenceRecovery_MissingAttempt_FailClosed(t *testing.T) {
	memRepo := billing.NewMemoryRepository()
	ws := billing.NewWalletService(memRepo, nil)
	taskRepo := NewMemoryTaskRepository()

	reconciler := NewReservationReconciler(memRepo, ws, taskRepo, 10*time.Millisecond)
	ctx := context.Background()
	userID := "user_orphan_missing"
	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Reservation has "res_nonexistent_attempt" reference, but attempt does not exist in repo
	_, err := ws.Reserve(ctx, userID, 400, "res_nonexistent_attempt", "Reservation for missing attempt")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}

	time.Sleep(25 * time.Millisecond)

	reconciled, err := reconciler.ReconcileOrphanedReservations(ctx)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if reconciled != 0 {
		t.Fatalf("safety violation: missing attempt reservation was released! count: %d", reconciled)
	}

	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 400 {
		t.Fatalf("expected 400 reserved, got: %d", w.ReservedBalance)
	}
}
