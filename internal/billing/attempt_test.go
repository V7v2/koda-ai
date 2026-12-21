package billing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPhase1C2_ValidStateTransitions(t *testing.T) {
	validSequences := [][]AttemptStatus{
		// Sequence 1: Normal successful completion
		{
			AttemptStatusRequestCreated,
			AttemptStatusReservationAcquired,
			AttemptStatusAttemptSubmitted,
			AttemptStatusCompleted,
			AttemptStatusSettlement,
			AttemptStatusSettled,
		},
		// Sequence 2: Known non-dispatch release
		{
			AttemptStatusRequestCreated,
			AttemptStatusReservationAcquired,
			AttemptStatusReleased,
		},
		// Sequence 3: Abort before reservation acquired
		{
			AttemptStatusRequestCreated,
			AttemptStatusReleased,
		},
		// Sequence 4: Partial response leading to settlement
		{
			AttemptStatusRequestCreated,
			AttemptStatusReservationAcquired,
			AttemptStatusAttemptSubmitted,
			AttemptStatusPartial,
			AttemptStatusSettlement,
			AttemptStatusSettled,
		},
		// Sequence 5: Outcome unknown reconciled to settlement
		{
			AttemptStatusRequestCreated,
			AttemptStatusReservationAcquired,
			AttemptStatusAttemptSubmitted,
			AttemptStatusOutcomeUnknown,
			AttemptStatusSettlement,
			AttemptStatusSettled,
		},
		// Sequence 6: Settlement conflict requiring offline reconciliation
		{
			AttemptStatusRequestCreated,
			AttemptStatusReservationAcquired,
			AttemptStatusAttemptSubmitted,
			AttemptStatusCompleted,
			AttemptStatusSettlement,
			AttemptStatusReconciliationRequired,
			AttemptStatusSettlement,
			AttemptStatusSettled,
		},
	}

	for i, seq := range validSequences {
		t.Run(fmt.Sprintf("Sequence_%d", i+1), func(t *testing.T) {
			for step := 0; step < len(seq)-1; step++ {
				from := seq[step]
				to := seq[step+1]
				if !IsValidAttemptTransition(from, to) {
					t.Fatalf("expected valid transition from %s to %s", from, to)
				}
			}
		})
	}

	// Idempotent self-transitions must all be valid
	allStatuses := []AttemptStatus{
		AttemptStatusRequestCreated,
		AttemptStatusReservationAcquired,
		AttemptStatusAttemptSubmitted,
		AttemptStatusCompleted,
		AttemptStatusPartial,
		AttemptStatusOutcomeUnknown,
		AttemptStatusSettlement,
		AttemptStatusSettled,
		AttemptStatusReconciliationRequired,
		AttemptStatusReleased,
	}

	for _, s := range allStatuses {
		if !IsValidAttemptTransition(s, s) {
			t.Fatalf("self-transition for %s must be permitted as idempotent update", s)
		}
	}
}

func TestPhase1C2_InvalidStateTransitions(t *testing.T) {
	invalidPairs := [][2]AttemptStatus{
		// CRITICAL: Once submitted, never release directly!
		{AttemptStatusAttemptSubmitted, AttemptStatusReleased},
		{AttemptStatusOutcomeUnknown, AttemptStatusReleased},
		{AttemptStatusCompleted, AttemptStatusReleased},
		{AttemptStatusPartial, AttemptStatusReleased},
		// Terminal states cannot transition to anything
		{AttemptStatusSettled, AttemptStatusRequestCreated},
		{AttemptStatusSettled, AttemptStatusCompleted},
		{AttemptStatusSettled, AttemptStatusSettlement},
		{AttemptStatusSettled, AttemptStatusReleased},
		{AttemptStatusReleased, AttemptStatusRequestCreated},
		{AttemptStatusReleased, AttemptStatusAttemptSubmitted},
		{AttemptStatusReleased, AttemptStatusSettled},
		// Cannot skip lifecycle backwards
		{AttemptStatusCompleted, AttemptStatusAttemptSubmitted},
		{AttemptStatusCompleted, AttemptStatusRequestCreated},
		{AttemptStatusAttemptSubmitted, AttemptStatusReservationAcquired},
	}

	for _, pair := range invalidPairs {
		from, to := pair[0], pair[1]
		if IsValidAttemptTransition(from, to) {
			t.Fatalf("transition from %s to %s must be forbidden", from, to)
		}
	}
}

func TestPhase1C2_DuplicateAttemptCreation(t *testing.T) {
	repo := NewMemoryRepository()
	ctx := context.Background()

	att := ProviderAttempt{
		ID:        "att_dup_test_1",
		UserID:    "user_1",
		TaskID:    "task_1",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    AttemptStatusRequestCreated,
		CreatedAt: time.Now().UTC(),
	}

	_, err := repo.CreateAttempt(ctx, att)
	if err != nil {
		t.Fatalf("first creation failed: %v", err)
	}

	// Second attempt with exact same ID must fail
	_, err = repo.CreateAttempt(ctx, att)
	if !errors.Is(err, ErrDuplicateAttempt) {
		t.Fatalf("expected ErrDuplicateAttempt, got: %v", err)
	}
}

func TestPhase1C2_DuplicateReservationAssociation(t *testing.T) {
	repo := NewMemoryRepository()
	ctx := context.Background()

	att1 := ProviderAttempt{
		ID:            "att_res_test_1",
		UserID:        "user_1",
		TaskID:        "task_1",
		Provider:      "openai",
		Model:         "gpt-4o",
		Status:        AttemptStatusReservationAcquired,
		ReservationID: "tx_res_shared_123",
		CreatedAt:     time.Now().UTC(),
	}

	_, err := repo.CreateAttempt(ctx, att1)
	if err != nil {
		t.Fatalf("first creation failed: %v", err)
	}

	// Second attempt with a DIFFERENT attempt ID but the SAME reservation ID must fail
	att2 := ProviderAttempt{
		ID:            "att_res_test_2",
		UserID:        "user_1",
		TaskID:        "task_2",
		Provider:      "openai",
		Model:         "gpt-4o",
		Status:        AttemptStatusReservationAcquired,
		ReservationID: "tx_res_shared_123",
		CreatedAt:     time.Now().UTC(),
	}

	_, err = repo.CreateAttempt(ctx, att2)
	if !errors.Is(err, ErrDuplicateReservationAssociation) {
		t.Fatalf("expected ErrDuplicateReservationAssociation on create, got: %v", err)
	}

	// Attempting to update another attempt with an already-used reservation ID must also fail
	att3 := ProviderAttempt{
		ID:        "att_res_test_3",
		UserID:    "user_1",
		TaskID:    "task_3",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    AttemptStatusRequestCreated,
		CreatedAt: time.Now().UTC(),
	}
	_, err = repo.CreateAttempt(ctx, att3)
	if err != nil {
		t.Fatalf("att3 creation failed: %v", err)
	}

	resID := "tx_res_shared_123"
	_, err = repo.UpdateAttemptStatus(ctx, att3.ID, att3.Status, AttemptStatusReservationAcquired, AttemptUpdate{
		ReservationID: &resID,
	})
	if !errors.Is(err, ErrDuplicateReservationAssociation) {
		t.Fatalf("expected ErrDuplicateReservationAssociation on update, got: %v", err)
	}
}

func TestPhase1C2_KnownNonDispatch_Release(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_nondispatch"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	// Create and reserve
	att, err := tracker.CreateAndReserve(ctx, userID, "task_nd", "anthropic", "claude-3-5-sonnet", 1000, 300)
	if err != nil {
		t.Fatalf("create and reserve failed: %v", err)
	}

	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 300 || w.AvailableBalance() != 700 {
		t.Fatalf("expected 300 reserved and 700 avail, got res=%d avail=%d", w.ReservedBalance, w.AvailableBalance())
	}

	// Known non-dispatch: client cancelled before network dispatch was initiated
	err = tracker.RecordKnownNonDispatch(ctx, att.ID, "Client aborted before dispatch")
	if err != nil {
		t.Fatalf("expected non-dispatch release to succeed, got: %v", err)
	}

	// Verify attempt is RELEASED
	freshAtt, _ := tracker.GetAttempt(ctx, att.ID)
	if freshAtt.Status != AttemptStatusReleased {
		t.Fatalf("expected attempt status RELEASED, got: %s", freshAtt.Status)
	}

	// Verify wallet reservation was cleanly released
	w, _ = ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 0 || w.AvailableBalance() != 1000 {
		t.Fatalf("expected 0 reserved and 1000 avail, got res=%d avail=%d", w.ReservedBalance, w.AvailableBalance())
	}

	// Now test invariant: ONCE SUBMITTED, NON-DISPATCH RELEASE IS FORBIDDEN
	att2, err := tracker.CreateAndReserve(ctx, userID, "task_nd2", "anthropic", "claude-3-5-sonnet", 1000, 300)
	if err != nil {
		t.Fatalf("create and reserve 2 failed: %v", err)
	}
	_, err = tracker.MarkSubmitted(ctx, att2.ID, "prov_req_123")
	if err != nil {
		t.Fatalf("mark submitted failed: %v", err)
	}

	// RecordKnownNonDispatch must fail!
	err = tracker.RecordKnownNonDispatch(ctx, att2.ID, "Try to release submitted request")
	if !errors.Is(err, ErrCannotReleaseSubmittedAttempt) {
		t.Fatalf("expected ErrCannotReleaseSubmittedAttempt, got: %v", err)
	}

	// Wallet reservation must still be held!
	w, _ = ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 300 {
		t.Fatalf("reserved balance must remain 300, got: %d", w.ReservedBalance)
	}
}

func TestPhase1C2_UnknownOutcome_PreservesReservation(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_unknown"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, err := tracker.CreateAndReserve(ctx, userID, "task_unk", "openai", "gpt-4o", 1000, 400)
	if err != nil {
		t.Fatalf("create and reserve failed: %v", err)
	}

	_, err = tracker.MarkSubmitted(ctx, att.ID, "prov_req_unk")
	if err != nil {
		t.Fatalf("mark submitted failed: %v", err)
	}

	// Provider call timed out / network reset -> Outcome Unknown
	updated, err := tracker.RecordOutcomeUnknown(ctx, att.ID, "Network timeout after 30s")
	if err != nil {
		t.Fatalf("record outcome unknown failed: %v", err)
	}

	if updated.Status != AttemptStatusOutcomeUnknown {
		t.Fatalf("expected OUTCOME_UNKNOWN, got %s", updated.Status)
	}
	if updated.ReconciliationStatus != "PENDING_INVESTIGATION" {
		t.Fatalf("expected PENDING_INVESTIGATION, got %s", updated.ReconciliationStatus)
	}

	// Financial Invariant B: Reservation is strictly preserved
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 400 || w.AvailableBalance() != 600 {
		t.Fatalf("reservation must be preserved: res=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}
}

func TestPhase1C2_PartialProviderOutcome_And_MissingUsage(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_partial"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	// Case 1: Partial with explicit reported usage
	att1, _ := tracker.CreateAndReserve(ctx, userID, "task_p1", "openai", "gpt-4o", 1000, 300)
	_, _ = tracker.MarkSubmitted(ctx, att1.ID, "req_p1")

	part1, err := tracker.RecordPartial(ctx, att1.ID, 120, 45, 165, 0, "Client stream aborted")
	if err != nil {
		t.Fatalf("record partial 1 failed: %v", err)
	}
	if part1.Status != AttemptStatusPartial || part1.TotalTokens != 165 || part1.UsageReconciled {
		t.Fatalf("invalid part1: status=%s, tokens=%d, reconciled=%v", part1.Status, part1.TotalTokens, part1.UsageReconciled)
	}

	// Case 2: Partial with MISSING usage (0 tokens reported) -> Invariant: No fabrication, zero tokens, not reconciled, pending reconciliation
	att2, _ := tracker.CreateAndReserve(ctx, userID, "task_p2", "openai", "gpt-4o", 1000, 300)
	_, _ = tracker.MarkSubmitted(ctx, att2.ID, "req_p2")

	part2, err := tracker.RecordPartial(ctx, att2.ID, 0, 0, 0, 0, "Stream disconnected without usage block")
	if err != nil {
		t.Fatalf("record partial 2 failed: %v", err)
	}
	if part2.Status != AttemptStatusPartial {
		t.Fatalf("expected PARTIAL, got %s", part2.Status)
	}
	if part2.TotalTokens != 0 || part2.InputTokens != 0 || part2.OutputTokens != 0 {
		t.Fatalf("missing usage must not fabricate tokens: got in=%d out=%d total=%d", part2.InputTokens, part2.OutputTokens, part2.TotalTokens)
	}
	if part2.UsageReconciled {
		t.Fatalf("missing usage must not be marked reconciled: got %v", part2.UsageReconciled)
	}
	if part2.ReconciliationStatus != "USAGE_PENDING_RECONCILIATION" {
		t.Fatalf("expected ReconciliationStatus USAGE_PENDING_RECONCILIATION, got %s", part2.ReconciliationStatus)
	}
}

func TestPhase1C2_MissingUsage_SettleReconciliationRequired(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_missing_usage_settle"

	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Case 1: Positive-credit settlement attempt with missing usage must be REFUSED
	att1, err := tracker.CreateAndReserve(ctx, userID, "task_mu_pos", "openai", "gpt-4o", 1000, 300)
	if err != nil {
		t.Fatalf("create and reserve failed: %v", err)
	}
	_, _ = tracker.MarkSubmitted(ctx, att1.ID, "req_mu_pos")

	comp1, err := tracker.RecordCompletion(ctx, att1.ID, 0, 0, 0, 0, "")
	if err != nil {
		t.Fatalf("record completion failed: %v", err)
	}
	if comp1.TotalTokens != 0 || comp1.UsageReconciled || comp1.ReconciliationStatus != "USAGE_PENDING_RECONCILIATION" {
		t.Fatalf("expected 0 tokens, unreconciled, USAGE_PENDING_RECONCILIATION, got: tokens=%d, rec=%v, status=%s", comp1.TotalTokens, comp1.UsageReconciled, comp1.ReconciliationStatus)
	}

	_, err = tracker.SettleAttempt(ctx, att1.ID, 150, "settle_mu_pos", "Attempt positive settle with missing usage")
	if !errors.Is(err, ErrMissingUsagePendingReconciliation) {
		t.Fatalf("expected ErrMissingUsagePendingReconciliation for positive charge, got: %v", err)
	}

	freshAtt1, _ := tracker.GetAttempt(ctx, att1.ID)
	if freshAtt1.Status != AttemptStatusReconciliationRequired {
		t.Fatalf("expected attempt status RECONCILIATION_REQUIRED, got: %s", freshAtt1.Status)
	}

	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 300 || w.AvailableBalance() != 1700 {
		t.Fatalf("expected 300 reserved and 1700 available, got: res=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}

	// Case 2: Zero-credit settlement attempt with missing usage must ALSO be REFUSED (no zero-cost finalization)
	att2, err := tracker.CreateAndReserve(ctx, userID, "task_mu_zero", "openai", "gpt-4o", 1000, 400)
	if err != nil {
		t.Fatalf("create and reserve 2 failed: %v", err)
	}
	_, _ = tracker.MarkSubmitted(ctx, att2.ID, "req_mu_zero")

	comp2, err := tracker.RecordCompletion(ctx, att2.ID, 0, 0, 0, 0, "")
	if err != nil {
		t.Fatalf("record completion 2 failed: %v", err)
	}
	if comp2.TotalTokens != 0 || comp2.UsageReconciled || comp2.ReconciliationStatus != "USAGE_PENDING_RECONCILIATION" {
		t.Fatalf("expected 0 tokens, unreconciled, USAGE_PENDING_RECONCILIATION, got: tokens=%d, rec=%v, status=%s", comp2.TotalTokens, comp2.UsageReconciled, comp2.ReconciliationStatus)
	}

	_, err = tracker.SettleAttempt(ctx, att2.ID, 0, "settle_mu_zero", "Attempt zero-credit settle with missing usage")
	if !errors.Is(err, ErrMissingUsagePendingReconciliation) {
		t.Fatalf("expected ErrMissingUsagePendingReconciliation for zero charge, got: %v", err)
	}

	freshAtt2, _ := tracker.GetAttempt(ctx, att2.ID)
	if freshAtt2.Status != AttemptStatusReconciliationRequired {
		t.Fatalf("expected attempt 2 status RECONCILIATION_REQUIRED, got: %s", freshAtt2.Status)
	}

	w, _ = ws.GetWallet(ctx, userID)
	// Both reservations (300 + 400 = 700) must remain strictly locked!
	if w.ReservedBalance != 700 || w.AvailableBalance() != 1300 {
		t.Fatalf("expected 700 reserved (neither released) and 1300 available, got: res=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}
}

func TestPhase1C2_ReconciliationRequired_CannotReleaseViaNonDispatch(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_rec_release_guard"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, _ := tracker.CreateAndReserve(ctx, userID, "task_rg", "openai", "gpt-4o", 1000, 300)
	_, _ = tracker.MarkSubmitted(ctx, att.ID, "req_rg")
	_, _ = tracker.RecordPartial(ctx, att.ID, 0, 0, 0, 0, "missing usage")
	_, _ = tracker.SettleAttempt(ctx, att.ID, 100, "settle_rg", "try settle")

	// Attempt is now in RECONCILIATION_REQUIRED
	freshAtt, _ := tracker.GetAttempt(ctx, att.ID)
	if freshAtt.Status != AttemptStatusReconciliationRequired {
		t.Fatalf("expected RECONCILIATION_REQUIRED, got %s", freshAtt.Status)
	}

	// RecordKnownNonDispatch must be REJECTED with ErrCannotReleaseReconciliation
	err := tracker.RecordKnownNonDispatch(ctx, att.ID, "Try to release reconciliation required attempt")
	if !errors.Is(err, ErrCannotReleaseReconciliation) {
		t.Fatalf("expected ErrCannotReleaseReconciliation, got: %v", err)
	}

	// Reservation must remain preserved
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 300 {
		t.Fatalf("expected 300 reserved, got: %d", w.ReservedBalance)
	}
}

func TestPhase1C2_ResolveReconciliationNonDispatch_WithEvidence(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_rec_evidence"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, _ := tracker.CreateAndReserve(ctx, userID, "task_re", "openai", "gpt-4o", 1000, 300)
	_, _ = tracker.MarkSubmitted(ctx, att.ID, "req_re")
	_, _ = tracker.RecordPartial(ctx, att.ID, 0, 0, 0, 0, "missing usage")
	_, _ = tracker.SettleAttempt(ctx, att.ID, 100, "settle_re", "try settle")

	// Invariant: Arbitrary caller evidence CANNOT release a potentially dispatched attempt.
	// Must return ErrCannotReleaseReconciliation, attempt remains unreleased, reservation remains locked.
	evidence := "Provider audit claimed HTTP 502 Bad Gateway at edge proxy prior to dispatch"
	err := tracker.ResolveReconciliationNonDispatch(ctx, att.ID, evidence)
	if !errors.Is(err, ErrCannotReleaseReconciliation) {
		t.Fatalf("expected ErrCannotReleaseReconciliation, got: %v", err)
	}

	freshAtt, _ := tracker.GetAttempt(ctx, att.ID)
	if freshAtt.Status == AttemptStatusReleased {
		t.Fatalf("safety violation: potentially dispatched attempt was released by arbitrary caller evidence!")
	}
	if freshAtt.Status != AttemptStatusReconciliationRequired {
		t.Fatalf("expected attempt to remain in RECONCILIATION_REQUIRED, got: %s", freshAtt.Status)
	}

	// Wallet reservation must remain strictly locked
	w, _ := ws.GetWallet(ctx, userID)
	if w.ReservedBalance != 300 || w.AvailableBalance() != 700 {
		t.Fatalf("expected 300 reserved and 700 available, got: res=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}
}

func TestPhase1C2_UsageAuditRecovery_OnSettlementRetry(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_audit_recovery"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, err := tracker.CreateAndReserve(ctx, userID, "task_audit", "deepseek", "deepseek-chat", 2000, 500)
	if err != nil {
		t.Fatalf("create and reserve failed: %v", err)
	}
	_, _ = tracker.MarkSubmitted(ctx, att.ID, "req_ds_audit")
	_, _ = tracker.RecordCompletion(ctx, att.ID, 400, 100, 500, 0, "Audit completion")

	// First settlement succeeds
	settleTx, err := tracker.SettleAttempt(ctx, att.ID, 250, "settle_audit", "Execution charge")
	if err != nil {
		t.Fatalf("settlement failed: %v", err)
	}

	// Verify ai_usage was recorded
	usages, err := repo.ListAIUsage(ctx, userID, 10)
	if err != nil || len(usages) != 1 {
		t.Fatalf("expected 1 ai_usage record, got: %v, err=%v", len(usages), err)
	}

	// Simulate post-settlement usage loss (e.g. transient failure during initial usage write)
	repo.mu.Lock()
	delete(repo.aiUsage, userID)
	repo.mu.Unlock()

	usagesAfterClear, _ := repo.ListAIUsage(ctx, userID, 10)
	if len(usagesAfterClear) != 0 {
		t.Fatalf("expected 0 usages after simulated loss, got: %d", len(usagesAfterClear))
	}

	// Retry SettleAttempt on the already settled attempt:
	// It must succeed idempotently AND recover the missing ai_usage record
	retryTx, err := tracker.SettleAttempt(ctx, att.ID, 250, "settle_audit", "Execution charge retry")
	if err != nil {
		t.Fatalf("retry settlement failed: %v", err)
	}
	if retryTx.ID != settleTx.ID {
		t.Fatalf("expected same transaction ID %s, got %s", settleTx.ID, retryTx.ID)
	}

	recoveredUsages, err := repo.ListAIUsage(ctx, userID, 10)
	if err != nil || len(recoveredUsages) != 1 {
		t.Fatalf("expected ai_usage record to be recovered on settlement retry, got: %v, err=%v", len(recoveredUsages), err)
	}
	if recoveredUsages[0].ID != "usg_"+att.ID || recoveredUsages[0].CreditsCharged != 250 {
		t.Fatalf("recovered usage details incorrect: %+v", recoveredUsages[0])
	}

	// A third settlement retry must NOT duplicate the usage entry
	_, err = tracker.SettleAttempt(ctx, att.ID, 250, "settle_audit", "Third retry")
	if err != nil {
		t.Fatalf("third settlement failed: %v", err)
	}
	finalUsages, _ := repo.ListAIUsage(ctx, userID, 10)
	if len(finalUsages) != 1 {
		t.Fatalf("duplicate usage records created! expected exactly 1, got %d", len(finalUsages))
	}
}

func TestPhase1C2_SuccessfulSettlement_And_RepeatedSettlement_Idempotency(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_settle"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, err := tracker.CreateAndReserve(ctx, userID, "task_settle", "deepseek", "deepseek-chat", 2000, 500)
	if err != nil {
		t.Fatalf("create and reserve failed: %v", err)
	}

	_, err = tracker.MarkSubmitted(ctx, att.ID, "req_ds_1")
	if err != nil {
		t.Fatalf("mark submitted failed: %v", err)
	}

	_, err = tracker.RecordCompletion(ctx, att.ID, 800, 200, 1000, 0, "Final deliverable text")
	if err != nil {
		t.Fatalf("record completion failed: %v", err)
	}

	// First settlement: actual charge is 350
	settleTx, err := tracker.SettleAttempt(ctx, att.ID, 350, "settle_1", "Deepseek execution charge")
	if err != nil {
		t.Fatalf("settlement failed: %v", err)
	}
	if settleTx.Amount != -350 {
		t.Fatalf("expected settlement amount -350, got %d", settleTx.Amount)
	}

	w, _ := ws.GetWallet(ctx, userID)
	// Balance: 1000 - 350 = 650; Reserved balance: 0
	if w.Balance != 650 || w.ReservedBalance != 0 || w.AvailableBalance() != 650 {
		t.Fatalf("expected balance 650 and res 0, got bal=%d res=%d avail=%d", w.Balance, w.ReservedBalance, w.AvailableBalance())
	}

	freshAtt, _ := tracker.GetAttempt(ctx, att.ID)
	if freshAtt.Status != AttemptStatusSettled || freshAtt.ActualCredits != 350 {
		t.Fatalf("attempt must be SETTLED with 350 credits, got: status=%s, credits=%d", freshAtt.Status, freshAtt.ActualCredits)
	}

	// Repeated settlement with EXACT SAME parameters -> Idempotent success without double charging
	repeatTx, err := tracker.SettleAttempt(ctx, att.ID, 350, "settle_1", "Deepseek execution charge retry")
	if err != nil {
		t.Fatalf("repeated settlement must succeed idempotently: %v", err)
	}
	if repeatTx.ID != settleTx.ID {
		t.Fatalf("expected same settlement tx ID %s, got %s", settleTx.ID, repeatTx.ID)
	}

	w, _ = ws.GetWallet(ctx, userID)
	if w.Balance != 650 {
		t.Fatalf("double charging occurred! Balance is %d, expected 650", w.Balance)
	}

	// Verify ai_usage was idempotently recorded with ID usg_<attemptID>
	usages, err := repo.ListAIUsage(ctx, userID, 10)
	if err != nil || len(usages) != 1 || usages[0].ID != "usg_"+att.ID {
		t.Fatalf("expected 1 ai_usage record with ID usg_%s, got usages=%+v err=%v", att.ID, usages, err)
	}
	if usages[0].CreditsCharged != 350 || usages[0].TotalTokens != 1000 {
		t.Fatalf("unexpected ai_usage contents: %+v", usages[0])
	}
}

func TestPhase1C2_ConflictingSettlement_Rejection(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_conflict"

	_, _ = ws.TopUp(ctx, userID, 1000, "top_1", "Seed", nil)

	att, _ := tracker.CreateAndReserve(ctx, userID, "task_conf", "deepseek", "deepseek-chat", 2000, 500)
	_, _ = tracker.MarkSubmitted(ctx, att.ID, "req_conf")
	_, _ = tracker.RecordCompletion(ctx, att.ID, 800, 200, 1000, 0, "Deliverable")

	// Settle for 300
	_, err := tracker.SettleAttempt(ctx, att.ID, 300, "settle_conf", "Initial settlement")
	if err != nil {
		t.Fatalf("initial settlement failed: %v", err)
	}

	// Retry with CONFLICTING actual credits (e.g. 450) -> Must be rejected with ErrConflictingSettlement
	_, err = tracker.SettleAttempt(ctx, att.ID, 450, "settle_conf", "Conflicting settlement retry")
	if !errors.Is(err, ErrConflictingSettlement) {
		t.Fatalf("expected ErrConflictingSettlement, got: %v", err)
	}

	// Wallet must remain unchanged at 700 (1000 - 300)
	w, _ := ws.GetWallet(ctx, userID)
	if w.Balance != 700 {
		t.Fatalf("wallet balance mutated after rejected conflict: got %d, expected 700", w.Balance)
	}
}

func TestPhase1C2_CrashRestartRecovery(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_recovery"

	_, _ = ws.TopUp(ctx, userID, 5000, "top_1", "Seed", nil)

	// Scenario 1: Crash in REQUEST_CREATED (reservation never acquired)
	att1 := ProviderAttempt{
		ID:        "att_crash_1",
		UserID:    userID,
		TaskID:    "task_c1",
		Provider:  "openai",
		Model:     "gpt-4o",
		Status:    AttemptStatusRequestCreated,
		CreatedAt: time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = repo.CreateAttempt(ctx, att1)

	// Scenario 2: Crash in RESERVATION_ACQUIRED (reservation held, but never submitted to network)
	resTx2, _ := ws.Reserve(ctx, userID, 400, "res_c2", "Hold for c2")
	resID2 := resTx2.ID
	att2 := ProviderAttempt{
		ID:               "att_crash_2",
		UserID:           userID,
		TaskID:           "task_c2",
		Provider:         "openai",
		Model:            "gpt-4o",
		Status:           AttemptStatusReservationAcquired,
		ReservationID:    resID2,
		EstimatedCredits: 400,
		CreatedAt:        time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = repo.CreateAttempt(ctx, att2)

	// Scenario 3: Crash in ATTEMPT_SUBMITTED (network dispatch occurred, process died while waiting)
	resTx3, _ := ws.Reserve(ctx, userID, 600, "res_c3", "Hold for c3")
	resID3 := resTx3.ID
	att3 := ProviderAttempt{
		ID:                "att_crash_3",
		UserID:            userID,
		TaskID:            "task_c3",
		Provider:          "anthropic",
		Model:             "claude-3-5-sonnet",
		Status:            AttemptStatusAttemptSubmitted,
		ReservationID:     resID3,
		ProviderAttemptID: "prov_3",
		EstimatedCredits:  600,
		CreatedAt:         time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = repo.CreateAttempt(ctx, att3)

	// Scenario 4: Crash after completion before settlement
	resTx4, _ := ws.Reserve(ctx, userID, 500, "res_c4", "Hold for c4")
	resID4 := resTx4.ID
	att4 := ProviderAttempt{
		ID:               "att_crash_4",
		UserID:           userID,
		TaskID:           "task_c4",
		Provider:         "deepseek",
		Model:            "deepseek-chat",
		Status:           AttemptStatusCompleted,
		ReservationID:    resID4,
		EstimatedCredits: 500,
		ActualCredits:    350,
		TotalTokens:      1000,
		CreatedAt:        time.Now().UTC().Add(-1 * time.Hour),
	}
	_, _ = repo.CreateAttempt(ctx, att4)

	// Check pre-reconciliation wallet
	wBefore, _ := ws.GetWallet(ctx, userID)
	// Balance: 5000, Reserved: 400 + 600 + 500 = 1500, Available: 3500
	if wBefore.ReservedBalance != 1500 {
		t.Fatalf("expected 1500 reserved, got %d", wBefore.ReservedBalance)
	}

	// RUN RECOVERY
	reconciledCount, err := tracker.ReconcileStaleAttempts(ctx, 15*time.Minute)
	if err != nil {
		t.Fatalf("ReconcileStaleAttempts failed: %v", err)
	}
	if reconciledCount != 4 {
		t.Fatalf("expected 4 reconciled attempts, got %d", reconciledCount)
	}

	// Verify post-reconciliation states:
	// Att1: RELEASED
	a1, _ := tracker.GetAttempt(ctx, att1.ID)
	if a1.Status != AttemptStatusReleased {
		t.Errorf("att1: expected RELEASED, got %s", a1.Status)
	}

	// Att2: Safe non-dispatch release (reservation released)
	a2, _ := tracker.GetAttempt(ctx, att2.ID)
	if a2.Status != AttemptStatusReleased {
		t.Errorf("att2: expected RELEASED, got %s", a2.Status)
	}

	// Att3: SUBMITTED -> OUTCOME_UNKNOWN, reservation PRESERVED!
	a3, _ := tracker.GetAttempt(ctx, att3.ID)
	if a3.Status != AttemptStatusOutcomeUnknown {
		t.Errorf("att3: expected OUTCOME_UNKNOWN, got %s", a3.Status)
	}

	// Att4: COMPLETED -> SETTLED (settlement executed)
	a4, _ := tracker.GetAttempt(ctx, att4.ID)
	if a4.Status != AttemptStatusSettled || a4.ActualCredits != 350 {
		t.Errorf("att4: expected SETTLED with 350 credits, got status=%s, credits=%d", a4.Status, a4.ActualCredits)
	}

	// Check post-reconciliation wallet:
	// Att2 released (400 freed)
	// Att4 settled (350 deducted from balance, 500 reservation cleared)
	// Att3 PRESERVED (600 reservation still held!)
	// Final Balance: 5000 - 350 = 4650
	// Final Reserved: 600
	// Final Available: 4650 - 600 = 4050
	wAfter, _ := ws.GetWallet(ctx, userID)
	if wAfter.Balance != 4650 {
		t.Errorf("expected balance 4650, got %d", wAfter.Balance)
	}
	if wAfter.ReservedBalance != 600 {
		t.Errorf("expected reserved balance 600 (preserved for att3), got %d", wAfter.ReservedBalance)
	}
	if wAfter.AvailableBalance() != 4050 {
		t.Errorf("expected available balance 4050, got %d", wAfter.AvailableBalance())
	}
}

func TestPhase1C2_ConcurrentRecoveryWorkers(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_concurrency"

	_, _ = ws.TopUp(ctx, userID, 5000, "top_1", "Seed", nil)

	// Create an attempt that completed and needs settlement
	att, _ := tracker.CreateAndReserve(ctx, userID, "task_race", "openai", "gpt-4o", 1000, 400)
	_, _ = tracker.MarkSubmitted(ctx, att.ID, "prov_race")
	_, _ = tracker.RecordCompletion(ctx, att.ID, 500, 100, 600, 0, "Deliverable")

	// 10 concurrent workers try to settle or reconcile this same attempt simultaneously
	var wg sync.WaitGroup
	var successCount int32
	var conflictCount int32

	for i := 0; i < 10; i++ {
		wg.Add(1)
		workerID := i
		go func() {
			defer wg.Done()
			var err error
			if workerID%2 == 0 {
				_, err = tracker.SettleAttempt(ctx, att.ID, 300, fmt.Sprintf("race_%d", workerID), "Race settlement")
			} else {
				_, err = tracker.SettleAttempt(ctx, att.ID, 300, fmt.Sprintf("race_%d", workerID), "Race settlement")
			}
			if err == nil {
				atomic.AddInt32(&successCount, 1)
			} else {
				atomic.AddInt32(&conflictCount, 1)
			}
		}()
	}
	wg.Wait()

	// All idempotent settlements with the same parameters should succeed
	if successCount == 0 {
		t.Fatalf("expected at least 1 success, got %d (conflicts: %d)", successCount, conflictCount)
	}

	// Verify wallet was charged EXACTLY ONCE
	w, _ := ws.GetWallet(ctx, userID)
	if w.Balance != 4700 { // 5000 - 300
		t.Fatalf("expected balance 4700 after concurrent race, got %d", w.Balance)
	}
	if w.ReservedBalance != 0 {
		t.Fatalf("expected reserved balance 0, got %d", w.ReservedBalance)
	}
}

func TestPhase1C2_LateUsageArrival(t *testing.T) {
	repo := NewMemoryRepository()
	ws := NewWalletService(repo, nil)
	tracker := NewAttemptTracker(repo, ws)
	ctx := context.Background()
	userID := "user_late"

	_, _ = ws.TopUp(ctx, userID, 2000, "top_1", "Seed", nil)

	// Case 1: Late usage on SETTLED attempt
	att1, _ := tracker.CreateAndReserve(ctx, userID, "task_l1", "openai", "gpt-4o", 1000, 300)
	_, _ = tracker.MarkSubmitted(ctx, att1.ID, "req_l1")
	_, _ = tracker.RecordCompletion(ctx, att1.ID, 400, 100, 500, 0, "Deliverable")
	_, _ = tracker.SettleAttempt(ctx, att1.ID, 250, "settle_l1", "Settlement")

	// Late usage arrives with different token counts
	err := tracker.HandleLateUsage(ctx, att1.ID, 800, 200, 1000)
	if err != nil {
		t.Fatalf("handle late usage failed: %v", err)
	}

	freshAtt1, _ := tracker.GetAttempt(ctx, att1.ID)
	// Invariant E: Settlement cannot be silently rewritten!
	if freshAtt1.ActualCredits != 250 {
		t.Fatalf("settlement charge mutated! Got %d, expected 250", freshAtt1.ActualCredits)
	}
	if freshAtt1.ReconciliationStatus != "LATE_USAGE_ADJUSTMENT_REQUIRED" {
		t.Fatalf("expected LATE_USAGE_ADJUSTMENT_REQUIRED, got: %s", freshAtt1.ReconciliationStatus)
	}
	if freshAtt1.Metadata["lateTotalTokens"] != int64(1000) {
		t.Fatalf("expected lateTotalTokens = 1000 in metadata, got %v", freshAtt1.Metadata["lateTotalTokens"])
	}

	// Case 2: Late usage on OUTCOME_UNKNOWN attempt -> Resolves usage for subsequent settlement
	att2, _ := tracker.CreateAndReserve(ctx, userID, "task_l2", "openai", "gpt-4o", 1000, 400)
	_, _ = tracker.MarkSubmitted(ctx, att2.ID, "req_l2")
	_, _ = tracker.RecordOutcomeUnknown(ctx, att2.ID, "Connection lost")

	err = tracker.HandleLateUsage(ctx, att2.ID, 500, 150, 650)
	if err != nil {
		t.Fatalf("handle late usage on unknown failed: %v", err)
	}

	freshAtt2, _ := tracker.GetAttempt(ctx, att2.ID)
	if freshAtt2.TotalTokens != 650 || freshAtt2.UsageReconciled {
		t.Fatalf("expected tokens 650, verified usage: got tokens=%d, rec=%v", freshAtt2.TotalTokens, freshAtt2.UsageReconciled)
	}

	// Now can be settled safely
	_, err = tracker.SettleAttempt(ctx, att2.ID, 325, "settle_l2", "Settled after late usage")
	if err != nil {
		t.Fatalf("settle after late usage failed: %v", err)
	}

	freshAtt2Settled, _ := tracker.GetAttempt(ctx, att2.ID)
	if freshAtt2Settled.Status != AttemptStatusSettled || freshAtt2Settled.ActualCredits != 325 {
		t.Fatalf("expected SETTLED with 325 credits, got status=%s, credits=%d", freshAtt2Settled.Status, freshAtt2Settled.ActualCredits)
	}
}

func TestPhase1C2_PostgresClassifierAndStaticParity(t *testing.T) {
	// Verify error classifiers
	errRes := errors.New("ERROR: duplicate key value violates unique constraint \"uq_provider_attempts_reservation_id\" (SQLSTATE 23505)")
	if !isAttemptReservationUniqueViolation(errRes) {
		t.Fatalf("expected isAttemptReservationUniqueViolation to match exact constraint")
	}

	errPkey := errors.New("ERROR: duplicate key value violates unique constraint \"provider_attempts_pkey\" (SQLSTATE 23505)")
	if !isAttemptUniqueViolation(errPkey) {
		t.Fatalf("expected isAttemptUniqueViolation to match pkey constraint")
	}

	errOther := errors.New("ERROR: duplicate key value violates unique constraint \"other_table_key\" (SQLSTATE 23505)")
	if isAttemptReservationUniqueViolation(errOther) {
		t.Fatalf("isAttemptReservationUniqueViolation must reject unrelated constraint")
	}
	if isAttemptUniqueViolation(errOther) {
		t.Fatalf("isAttemptUniqueViolation must reject unrelated constraint")
	}
}
