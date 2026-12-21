package billing

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// AttemptTracker coordinates the lifecycle of external AI provider requests,
// wallet reservations, token usage recording, idempotent settlement, and crash recovery.
type AttemptTracker struct {
	repo          Repository
	walletService *WalletService
}

// NewAttemptTracker constructs an AttemptTracker.
func NewAttemptTracker(repo Repository, ws *WalletService) *AttemptTracker {
	return &AttemptTracker{
		repo:          repo,
		walletService: ws,
	}
}

// Repository returns the underlying billing repository.
func (t *AttemptTracker) Repository() Repository {
	return t.repo
}

// WalletService returns the underlying wallet service.
func (t *AttemptTracker) WalletService() *WalletService {
	return t.walletService
}

// CreateAndReserve creates a durable attempt in REQUEST_CREATED, reserves credits from the user's wallet,
// and transitions the attempt to RESERVATION_ACQUIRED with an auto-generated attempt ID.
func (t *AttemptTracker) CreateAndReserve(ctx context.Context, userID, taskID, provider, model string, estimatedTokens, estimatedCredits int64) (*ProviderAttempt, error) {
	return t.CreateAndReserveWithID(ctx, generateID("att"), userID, taskID, provider, model, estimatedTokens, estimatedCredits)
}

// CreateAndReserveWithID creates or idempotently retrieves a durable attempt with a caller-supplied attemptID.
// It reserves credits from the user's wallet before provider dispatch, ensuring idempotency against duplicate request IDs.
func (t *AttemptTracker) CreateAndReserveWithID(ctx context.Context, attemptID, userID, taskID, provider, model string, estimatedTokens, estimatedCredits int64) (*ProviderAttempt, error) {
	if strings.TrimSpace(attemptID) == "" {
		attemptID = generateID("att")
	}
	if strings.TrimSpace(userID) == "" {
		return nil, errors.New("userID cannot be empty")
	}
	if strings.TrimSpace(taskID) == "" {
		return nil, errors.New("taskID cannot be empty")
	}
	if strings.TrimSpace(provider) == "" || strings.TrimSpace(model) == "" {
		return nil, errors.New("provider and model cannot be empty")
	}
	if estimatedCredits < 0 {
		return nil, ErrInvalidAmount
	}

	// Idempotency check: see if attempt already exists for this deterministic attemptID
	existing, err := t.repo.GetAttempt(ctx, attemptID)
	if err == nil && existing != nil {
		if existing.UserID != userID || existing.Provider != provider || existing.Model != model {
			return nil, fmt.Errorf("%w: attempt %s already exists with conflicting parameters", ErrDuplicateReferenceConflict, attemptID)
		}
		// If already in a valid active or terminal state, return existing attempt
		return existing, nil
	}

	now := time.Now().UTC()
	att := ProviderAttempt{
		ID:               attemptID,
		UserID:           userID,
		TaskID:           taskID,
		Provider:         provider,
		Model:            model,
		Status:           AttemptStatusRequestCreated,
		EstimatedCredits: estimatedCredits,
		InputTokens:      estimatedTokens,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	saved, err := t.repo.CreateAttempt(ctx, att)
	if err != nil {
		if errors.Is(err, ErrDuplicateAttempt) {
			existing, getErr := t.repo.GetAttempt(ctx, attemptID)
			if getErr == nil && existing != nil {
				if existing.UserID != userID || existing.Provider != provider || existing.Model != model {
					return nil, fmt.Errorf("%w: attempt %s already exists with conflicting parameters", ErrDuplicateReferenceConflict, attemptID)
				}
				return existing, nil
			}
		}
		return nil, fmt.Errorf("create attempt record: %w", err)
	}

	if estimatedCredits > 0 && t.walletService != nil {
		resRef := fmt.Sprintf("res_%s", attemptID)
		resDesc := fmt.Sprintf("Hold for %s/%s attempt %s", provider, model, attemptID)
		resTx, resErr := t.walletService.Reserve(ctx, userID, estimatedCredits, resRef, resDesc)
		if resErr != nil {
			errStr := resErr.Error()
			_, _ = t.repo.UpdateAttemptStatus(ctx, saved.ID, AttemptStatusRequestCreated, AttemptStatusReleased, AttemptUpdate{
				ErrorNote: &errStr,
			})
			return nil, resErr
		}

		resIDStr := resTx.ID
		updated, err := t.repo.UpdateAttemptStatus(ctx, saved.ID, AttemptStatusRequestCreated, AttemptStatusReservationAcquired, AttemptUpdate{
			ReservationID:    &resIDStr,
			EstimatedCredits: &resTx.Amount,
		})
		if err != nil {
			return nil, fmt.Errorf("update attempt with reservation: %w", err)
		}
		return updated, nil
	}

	// Zero-credit reservation (e.g. free models or sandbox)
	updated, err := t.repo.UpdateAttemptStatus(ctx, saved.ID, AttemptStatusRequestCreated, AttemptStatusReservationAcquired, AttemptUpdate{})
	if err != nil {
		return nil, fmt.Errorf("advance attempt to reservation acquired: %w", err)
	}
	return updated, nil
}

// MarkSubmitted transitions an attempt to ATTEMPT_SUBMITTED before dispatching the request to the AI provider.
func (t *AttemptTracker) MarkSubmitted(ctx context.Context, attemptID, providerAttemptID string) (*ProviderAttempt, error) {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	update := AttemptUpdate{
		SubmittedAt: &now,
	}
	if strings.TrimSpace(providerAttemptID) != "" {
		trimmed := strings.TrimSpace(providerAttemptID)
		update.ProviderAttemptID = &trimmed
	}
	return t.repo.UpdateAttemptStatus(ctx, att.ID, AttemptStatusReservationAcquired, AttemptStatusAttemptSubmitted, update)
}

// RecordKnownNonDispatch safely releases reserved funds ONLY when non-dispatch is verified for pre-dispatch attempts.
// Attempts that have been submitted or are in reconciliation (RECONCILIATION_REQUIRED, ATTEMPT_SUBMITTED, etc.)
// CANNOT be released through this method because their dispatch outcome may be unknown or in-flight.
func (t *AttemptTracker) RecordKnownNonDispatch(ctx context.Context, attemptID, reason string) error {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return err
	}

	if att.Status == AttemptStatusReleased {
		return nil // Idempotent
	}

	// Strictly allow only pre-dispatch states
	if att.Status != AttemptStatusRequestCreated && att.Status != AttemptStatusReservationAcquired {
		if att.Status == AttemptStatusReconciliationRequired {
			return ErrCannotReleaseReconciliation
		}
		return ErrCannotReleaseSubmittedAttempt
	}

	if att.ReservationID != "" && t.walletService != nil {
		relRef := fmt.Sprintf("rel_%s", att.ID)
		_, err := t.walletService.Release(ctx, att.UserID, att.ReservationID, relRef, reason)
		if err != nil && !errors.Is(err, ErrReservationAlreadyReleased) {
			return fmt.Errorf("release reservation: %w", err)
		}
	}

	note := reason
	_, err = t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusReleased, AttemptUpdate{
		ErrorNote: &note,
	})
	return err
}

// ResolveReconciliationNonDispatch hardens non-dispatch reconciliation.
// Because no trusted external verification oracle exists in Koda's architecture to prove an upstream
// provider never processed a dispatched/submitted request, arbitrary caller-supplied text cannot release
// reserved funds. Potentially dispatched attempts remain locked in RECONCILIATION_REQUIRED for manual
// administrative review. Safe pre-dispatch attempts may still be released via RecordKnownNonDispatch.
func (t *AttemptTracker) ResolveReconciliationNonDispatch(ctx context.Context, attemptID, positiveEvidence string) error {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return err
	}
	if att.Status == AttemptStatusReleased {
		return nil
	}

	// Any attempt that was submitted or is in reconciliation cannot be released by arbitrary caller text.
	// Preserves wallet reservation for manual reconciliation.
	if att.SubmittedAt != nil ||
		att.Status == AttemptStatusAttemptSubmitted ||
		att.Status == AttemptStatusCompleted ||
		att.Status == AttemptStatusPartial ||
		att.Status == AttemptStatusOutcomeUnknown ||
		att.Status == AttemptStatusReconciliationRequired ||
		att.Status == AttemptStatusSettlement {
		return ErrCannotReleaseReconciliation
	}

	// Pre-dispatch attempt: delegate to safe RecordKnownNonDispatch
	return t.RecordKnownNonDispatch(ctx, attemptID, positiveEvidence)
}

// RecordCompletion records successful provider output and verified token usage.
// When content length estimation is used, UsageReconciled is true and ReconciliationStatus is ESTIMATED_FROM_CONTENT.
// When usage is missing, tokens are set to 0, UsageReconciled is false, and ReconciliationStatus is USAGE_PENDING_RECONCILIATION.
func (t *AttemptTracker) RecordCompletion(ctx context.Context, attemptID string, inputTokens, outputTokens, totalTokens, cachedTokens int64, content string) (*ProviderAttempt, error) {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	if totalTokens <= 0 {
		totalTokens = inputTokens + outputTokens
	}
	reconciled := false
	var recStatus, recNote *string
	if totalTokens <= 0 && len(content) > 0 {
		// Estimated from content
		totalTokens = int64(len(content) / 4)
		reconciled = true
		s := "ESTIMATED_FROM_CONTENT"
		n := "Token usage estimated from response content length"
		recStatus = &s
		recNote = &n
	} else if totalTokens <= 0 && len(content) == 0 {
		// Both usage and content are zero/missing
		inputTokens = 0
		outputTokens = 0
		totalTokens = 0
		reconciled = false
		s := "USAGE_PENDING_RECONCILIATION"
		n := "No provider token usage or content received; pending reconciliation"
		recStatus = &s
		recNote = &n
	} else {
		// Provider reported usage
		reconciled = false
		s := "PROVIDER_REPORTED"
		recStatus = &s
	}
	now := time.Now().UTC()
	update := AttemptUpdate{
		InputTokens:          &inputTokens,
		OutputTokens:         &outputTokens,
		TotalTokens:          &totalTokens,
		CachedTokens:         &cachedTokens,
		UsageReconciled:      &reconciled,
		ReconciliationStatus: recStatus,
		ReconciliationNote:   recNote,
		CompletedAt:          &now,
	}
	return t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusCompleted, update)
}

// RecordPartial records partial provider completion under an explicit conservative token policy.
// If provider token usage is missing, tokens are set to 0, UsageReconciled is false, and ReconciliationStatus
// is set to USAGE_PENDING_RECONCILIATION. Missing usage is NOT billed or fabricated.
func (t *AttemptTracker) RecordPartial(ctx context.Context, attemptID string, inputTokens, outputTokens, totalTokens, cachedTokens int64, reason string) (*ProviderAttempt, error) {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	reconciled := false
	var recStatus, recNote *string
	if inputTokens <= 0 && outputTokens <= 0 && totalTokens <= 0 {
		inputTokens = 0
		outputTokens = 0
		totalTokens = 0
		reconciled = false
		s := "USAGE_PENDING_RECONCILIATION"
		n := "Partial response received without provider token usage: pending reconciliation"
		recStatus = &s
		recNote = &n
	} else if totalTokens <= 0 {
		totalTokens = inputTokens + outputTokens
	}
	now := time.Now().UTC()
	update := AttemptUpdate{
		InputTokens:          &inputTokens,
		OutputTokens:         &outputTokens,
		TotalTokens:          &totalTokens,
		CachedTokens:         &cachedTokens,
		UsageReconciled:      &reconciled,
		ReconciliationStatus: recStatus,
		ReconciliationNote:   recNote,
		ErrorNote:            &reason,
		CompletedAt:          &now,
	}
	return t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusPartial, update)
}

// RecordOutcomeUnknown flags an attempt when provider outcome is uncertain (e.g. timeout, network drop).
// Preserves the reservation and never issues speculative releases.
func (t *AttemptTracker) RecordOutcomeUnknown(ctx context.Context, attemptID, reason string) (*ProviderAttempt, error) {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	recStatus := "PENDING_INVESTIGATION"
	recNote := reason
	update := AttemptUpdate{
		ReconciliationStatus: &recStatus,
		ReconciliationNote:   &recNote,
		ErrorNote:            &reason,
	}
	// Reservation remains preserved on the wallet
	return t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusOutcomeUnknown, update)
}

func (t *AttemptTracker) buildUsageRecord(att *ProviderAttempt, actualCredits int64, createdAt time.Time) AIUsage {
	var providerCost int64
	var nanoUSD int64
	var fxID string
	if t.walletService != nil && t.walletService.Pricing() != nil {
		pe := t.walletService.Pricing()
		nanoUSD, _, _ = pe.CalculateWholesaleCostNanoUSD(att.Provider, att.Model, att.InputTokens, att.OutputTokens, att.CachedTokens)
		if fx := pe.FXSnapshot(); fx != nil {
			fxID = fx.ID
		}
		providerCost = pe.CalculateWholesaleCost(att.Provider, att.Model, att.InputTokens, att.OutputTokens, att.CachedTokens)
	}
	return AIUsage{
		ID:                   fmt.Sprintf("usg_%s", att.ID),
		UserID:               att.UserID,
		Provider:             att.Provider,
		Model:                att.Model,
		RequestID:            att.TaskID,
		InputTokens:          att.InputTokens,
		OutputTokens:         att.OutputTokens,
		TotalTokens:          att.TotalTokens,
		ProviderCostNanoUSD:  nanoUSD,
		ProviderCostCredits:  providerCost,
		CreditsCharged:       actualCredits,
		UsageCostMicroPaise:  actualCredits,
		KodaMarkupMicroPaise: 0,
		FXSnapshotID:         fxID,
		PricingVersion:       CurrentPricingVersion,
		CreatedAt:            createdAt,
	}
}

// SettleAttempt settles reserved funds idempotently against the actual charge.
func (t *AttemptTracker) SettleAttempt(ctx context.Context, attemptID string, actualCredits int64, refID, desc string) (*WalletTransaction, error) {
	if actualCredits < 0 {
		return nil, ErrInvalidAmount
	}

	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}

	// Idempotency check: if already settled
	if att.Status == AttemptStatusSettled {
		if att.ActualCredits == actualCredits {
			// Idempotent usage audit recovery: ensure AI usage record is persisted on retry if previous call failed
			_ = t.repo.RecordAIUsage(ctx, t.buildUsageRecord(att, actualCredits, time.Now().UTC()))

			if att.SettlementTxID != "" {
				tx, err := t.repo.GetTransaction(ctx, att.SettlementTxID)
				if err == nil {
					return tx, nil
				}
			}
			return &WalletTransaction{
				ID:              att.SettlementTxID,
				UserID:          att.UserID,
				TransactionType: TxCapture,
				Amount:          -actualCredits,
				ReferenceID:     refID,
			}, nil
		}
		// Conflicting settlement parameters!
		return nil, fmt.Errorf("%w: attempt %s was settled for %d credits, rejected new charge of %d", ErrConflictingSettlement, attemptID, att.ActualCredits, actualCredits)
	}

	// Must be in a valid pre-settlement status
	if att.Status != AttemptStatusCompleted &&
		att.Status != AttemptStatusPartial &&
		att.Status != AttemptStatusOutcomeUnknown &&
		att.Status != AttemptStatusSettlement {
		return nil, fmt.Errorf("%w: cannot settle attempt in status %s", ErrInvalidAttemptTransition, att.Status)
	}

	// Invariant: pending or unknown provider usage must NOT be settled (neither zero nor positive charge).
	// Reject settlement regardless of whether actualCredits is zero or positive.
	// Move/retain the attempt in RECONCILIATION_REQUIRED and preserve the wallet reservation.
	if att.ReconciliationStatus == "USAGE_PENDING_RECONCILIATION" ||
		(att.Status == AttemptStatusOutcomeUnknown && att.ReconciliationStatus != "USAGE_RESOLVED") ||
		(att.TotalTokens <= 0 && !att.UsageReconciled && att.ReconciliationStatus != "USAGE_RESOLVED") {
		recStatus := "RECONCILIATION_REQUIRED"
		recNote := fmt.Sprintf("Settlement refused: attempt has missing or unknown provider usage pending reconciliation (requested credits: %d)", actualCredits)
		_, _ = t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusReconciliationRequired, AttemptUpdate{
			ReconciliationStatus: &recStatus,
			ReconciliationNote:   &recNote,
		})
		return nil, ErrMissingUsagePendingReconciliation
	}

	// Transition to SETTLEMENT state
	_, err = t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusSettlement, AttemptUpdate{})
	if err != nil {
		return nil, fmt.Errorf("transition to settlement: %w", err)
	}

	if t.walletService == nil || att.ReservationID == "" {
		// Zero-reservation / simulated settlement
		now := time.Now().UTC()
		_, updateErr := t.repo.UpdateAttemptStatus(ctx, att.ID, AttemptStatusSettlement, AttemptStatusSettled, AttemptUpdate{
			ActualCredits: &actualCredits,
			SettledAt:     &now,
		})
		if updateErr != nil {
			return nil, updateErr
		}
		_ = t.repo.RecordAIUsage(ctx, t.buildUsageRecord(att, actualCredits, now))
		return &WalletTransaction{
			ID:              "tx_sim_settle",
			UserID:          att.UserID,
			TransactionType: TxCapture,
			Amount:          -actualCredits,
		}, nil
	}

	settleTx, settleErr := t.walletService.Settle(ctx, att.UserID, att.ReservationID, actualCredits, refID, desc)
	if settleErr != nil {
		errMsg := settleErr.Error()
		recStatus := "SETTLEMENT_FAILED"
		_, _ = t.repo.UpdateAttemptStatus(ctx, att.ID, AttemptStatusSettlement, AttemptStatusReconciliationRequired, AttemptUpdate{
			ErrorNote:            &errMsg,
			ReconciliationStatus: &recStatus,
			ReconciliationNote:   &errMsg,
		})
		return nil, settleErr
	}

	// Record AI Usage with deterministic ID "usg_<attemptID>" for idempotent deduplication.
	// NOTE: Wallet settlement and AI usage logging execute sequentially across repository boundaries.
	// Single-transaction atomic unification is DEFERRED to Phase 1C.3.
	usageRec := t.buildUsageRecord(att, actualCredits, time.Now().UTC())
	if recErr := t.repo.RecordAIUsage(ctx, usageRec); recErr != nil {
		log.Printf("[AttemptTracker] Warning: failed to record ai_usage for attempt %s: %v", att.ID, recErr)
	}

	now := time.Now().UTC()
	settleTxID := settleTx.ID
	_, updateErr := t.repo.UpdateAttemptStatus(ctx, att.ID, AttemptStatusSettlement, AttemptStatusSettled, AttemptUpdate{
		ActualCredits:  &actualCredits,
		SettlementTxID: &settleTxID,
		SettledAt:      &now,
	})
	if updateErr != nil {
		return nil, fmt.Errorf("record settled attempt state: %w", updateErr)
	}

	return settleTx, nil
}

// HandleLateUsage records late-arriving usage without silently mutating already finalized settlements.
func (t *AttemptTracker) HandleLateUsage(ctx context.Context, attemptID string, inputTokens, outputTokens, totalTokens int64) error {
	att, err := t.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return err
	}
	if totalTokens <= 0 {
		totalTokens = inputTokens + outputTokens
	}

	if att.Status == AttemptStatusSettled {
		// Settlement is finalized and immutable. Record late usage in durable reconciliation metadata.
		recStatus := "LATE_USAGE_ADJUSTMENT_REQUIRED"
		recNote := fmt.Sprintf("Late usage reported after settlement: in=%d out=%d total=%d", inputTokens, outputTokens, totalTokens)
		_, err := t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, att.Status, AttemptUpdate{
			ReconciliationStatus: &recStatus,
			ReconciliationNote:   &recNote,
			Metadata: map[string]any{
				"lateInputTokens":  inputTokens,
				"lateOutputTokens": outputTokens,
				"lateTotalTokens":  totalTokens,
				"lateReportedAt":   time.Now().UTC().Format(time.RFC3339),
			},
		})
		return err
	}

	if att.Status == AttemptStatusOutcomeUnknown || att.Status == AttemptStatusReconciliationRequired {
		reconciled := false
		recStatus := "USAGE_RESOLVED"
		recNote := fmt.Sprintf("Late usage received: in=%d out=%d total=%d", inputTokens, outputTokens, totalTokens)
		_, err := t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, att.Status, AttemptUpdate{
			InputTokens:          &inputTokens,
			OutputTokens:         &outputTokens,
			TotalTokens:          &totalTokens,
			UsageReconciled:      &reconciled,
			ReconciliationStatus: &recStatus,
			ReconciliationNote:   &recNote,
		})
		return err
	}

	reconciled := false
	_, err = t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, att.Status, AttemptUpdate{
		InputTokens:     &inputTokens,
		OutputTokens:    &outputTokens,
		TotalTokens:     &totalTokens,
		UsageReconciled: &reconciled,
	})
	return err
}

// ReconcileStaleAttempts audits unsettled attempts and executes crash recovery actions.
func (t *AttemptTracker) ReconcileStaleAttempts(ctx context.Context, olderThan time.Duration) (int, error) {
	if t.repo == nil {
		return 0, nil
	}
	unsettled, err := t.repo.ListUnsettledAttempts(ctx, olderThan)
	if err != nil {
		return 0, fmt.Errorf("list unsettled attempts: %w", err)
	}

	reconciledCount := 0
	for _, att := range unsettled {
		if ctx.Err() != nil {
			return reconciledCount, ctx.Err()
		}

		switch att.Status {
		case AttemptStatusRequestCreated:
			note := "Stale attempt without reservation acquisition"
			_, _ = t.repo.UpdateAttemptStatus(ctx, att.ID, att.Status, AttemptStatusReleased, AttemptUpdate{
				ErrorNote: &note,
			})
			reconciledCount++

		case AttemptStatusReservationAcquired:
			// Reservation acquired, but never submitted to network: safe to release
			err := t.RecordKnownNonDispatch(ctx, att.ID, "Auto-reconciled: stale reservation without dispatch")
			if err == nil {
				reconciledCount++
			}

		case AttemptStatusAttemptSubmitted:
			// Submitted to network: outcome unknown!
			// NEVER release! Preserve reservation and flag OUTCOME_UNKNOWN.
			_, err := t.RecordOutcomeUnknown(ctx, att.ID, "Crash recovery: provider outcome unknown after submission")
			if err == nil {
				reconciledCount++
			}

		case AttemptStatusCompleted, AttemptStatusPartial:
			// Provider completed: retry settlement
			charge := att.ActualCredits
			if charge <= 0 {
				charge = att.EstimatedCredits
			}
			_, sErr := t.SettleAttempt(ctx, att.ID, charge, fmt.Sprintf("rec_settle_%s", att.ID), "Auto-reconciled settlement recovery")
			if sErr == nil {
				reconciledCount++
			}

		case AttemptStatusSettlement:
			// In-flight settlement: retry settlement
			charge := att.ActualCredits
			if charge <= 0 {
				charge = att.EstimatedCredits
			}
			_, sErr := t.SettleAttempt(ctx, att.ID, charge, fmt.Sprintf("rec_settle_%s", att.ID), "Retry crash-interrupted settlement")
			if sErr == nil {
				reconciledCount++
			}

		case AttemptStatusOutcomeUnknown, AttemptStatusReconciliationRequired:
			// Intentionally preserved for investigation; do not auto-release.
			continue
		}
	}

	return reconciledCount, nil
}

// GetAttempt retrieves an attempt by ID.
func (t *AttemptTracker) GetAttempt(ctx context.Context, attemptID string) (*ProviderAttempt, error) {
	return t.repo.GetAttempt(ctx, attemptID)
}

// GetAttemptByReservationID retrieves an attempt associated with a reservation transaction ID.
func (t *AttemptTracker) GetAttemptByReservationID(ctx context.Context, reservationID string) (*ProviderAttempt, error) {
	return t.repo.GetAttemptByReservationID(ctx, reservationID)
}

// ListAttempts returns recent attempts for a user.
func (t *AttemptTracker) ListAttempts(ctx context.Context, userID string, limit int) ([]ProviderAttempt, error) {
	return t.repo.ListAttempts(ctx, userID, limit)
}
