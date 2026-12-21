package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
	"strings"

	"kodadev.in/koda/internal/billing"
)

// ReservationReconciler inspects unsettled credit reservations and safely cleans up orphaned locks.
type ReservationReconciler struct {
	billingRepo    billing.Repository
	walletService  *billing.WalletService
	attemptTracker *billing.AttemptTracker
	taskRepo       TaskRepository
	staleAge       time.Duration
	mu             sync.Mutex
}

// NewReservationReconciler constructs a new reconciler.
func NewReservationReconciler(repo billing.Repository, ws *billing.WalletService, tasks TaskRepository, staleAge time.Duration) *ReservationReconciler {
	if staleAge <= 0 {
		staleAge = 15 * time.Minute
	}
	var tracker *billing.AttemptTracker
	if repo != nil && ws != nil {
		tracker = billing.NewAttemptTracker(repo, ws)
	}
	return &ReservationReconciler{
		billingRepo:    repo,
		walletService:  ws,
		attemptTracker: tracker,
		taskRepo:       tasks,
		staleAge:       staleAge,
	}
}

// ReconcileOrphanedReservations audits and releases stuck reservations for demonstrably terminal or missing tasks.
func (r *ReservationReconciler) ReconcileOrphanedReservations(ctx context.Context) (int, error) {
	if r.billingRepo == nil || r.walletService == nil {
		return 0, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	unsettled, err := r.billingRepo.ListUnsettledReservations(ctx, r.staleAge)
	if err != nil {
		return 0, fmt.Errorf("list unsettled reservations: %w", err)
	}

	reconciled := 0
	for _, tx := range unsettled {
		if ctx.Err() != nil {
			return reconciled, ctx.Err()
		}

		taskID := tx.ReferenceID
		shouldRelease := false
		reason := ""

		// Financial Safety Invariant: Check if an attempt is associated with this reservation
		var att *billing.ProviderAttempt
		var attErr error
		att, attErr = r.billingRepo.GetAttemptByReservationID(ctx, tx.ID)
		if (attErr != nil || att == nil) && strings.HasPrefix(tx.ReferenceID, "res_") {
			// Orphan reservation fallback: correlated via reference "res_" + attemptID
			attemptID := strings.TrimPrefix(tx.ReferenceID, "res_")
			att, attErr = r.billingRepo.GetAttempt(ctx, attemptID)
			if attErr != nil || att == nil {
				// Safety invariant: reference indicates an attempt, but attempt not found in persistence.
				// Fail-closed: NEVER release speculative or unverified reservations.
				log.Printf("[BillingReconciler] Reservation %s has attempt reference %s but attempt not found; preserving lock", tx.ID, tx.ReferenceID)
				continue
			}
			// Security validation: verify user ownership matches
			if att.UserID != tx.UserID {
				log.Printf("[BillingReconciler] Security violation: User mismatch for reservation %s (user %s) vs attempt %s (user %s)", tx.ID, tx.UserID, att.ID, att.UserID)
				continue
			}
			// Reconcile missing reservation ID on the attempt
			if att.ReservationID == "" {
				resID := tx.ID
				_, _ = r.billingRepo.UpdateAttemptStatus(ctx, att.ID, att.Status, att.Status, billing.AttemptUpdate{
					ReservationID: &resID,
				})
				att.ReservationID = resID
			}
		}

		if att != nil {
			// If the attempt was submitted, completed, partial, or has unknown outcome: NEVER release automatically!
			if att.Status == billing.AttemptStatusAttemptSubmitted ||
				att.Status == billing.AttemptStatusOutcomeUnknown ||
				att.Status == billing.AttemptStatusReconciliationRequired ||
				att.Status == billing.AttemptStatusCompleted ||
				att.Status == billing.AttemptStatusPartial ||
				att.Status == billing.AttemptStatusSettlement {
				// Invariant: Funds remain locked against uncertain provider dispatch / pending settlement
				continue
			}
			if att.Status == billing.AttemptStatusReleased {
				shouldRelease = true
				reason = fmt.Sprintf("Auto-reconciled: attempt %s was released (%s)", att.ID, att.ErrorNote)
			} else if att.Status == billing.AttemptStatusReservationAcquired || att.Status == billing.AttemptStatusRequestCreated {
				shouldRelease = true
				reason = fmt.Sprintf("Auto-reconciled: attempt %s was pre-dispatch but never executed", att.ID)
				_, _ = r.billingRepo.UpdateAttemptStatus(ctx, att.ID, att.Status, billing.AttemptStatusReleased, billing.AttemptUpdate{
					ErrorNote: &reason,
				})
			}
		} else if strings.HasPrefix(tx.ReferenceID, "res_") {
			// res_ reference but no valid attempt found: fail-closed, preserve lock
			continue
		} else if r.taskRepo != nil && taskID != "" {
			task, err := r.taskRepo.GetTask(ctx, taskID)
			if err == nil && task != nil {
				// Safety invariant: NEVER release reservations for actively running or approval-blocked tasks
				if task.Status == StatusExecuting || task.Status == StatusWaitingForApproval || task.Status == StatusPaused {
					continue
				}
				// Terminal tasks: task is finished, so any remaining unsettled reservation is an orphan
				if task.Status == StatusCompleted || task.Status == StatusFailed || task.Status == StatusCancelled {
					shouldRelease = true
					reason = fmt.Sprintf("Auto-reconciled: task %s is terminal (%s)", taskID, task.Status)
				}
			} else {
				// Task not found in persistence and reservation is older than stale threshold
				shouldRelease = true
				reason = fmt.Sprintf("Auto-reconciled: task %s not found and reservation exceeded %v stale age", taskID, r.staleAge)
			}
		} else {
			// No task repository or empty taskID
			shouldRelease = true
			reason = fmt.Sprintf("Auto-reconciled: reservation exceeded %v stale age", r.staleAge)
		}

		if shouldRelease {
			_, relErr := r.walletService.Release(ctx, tx.UserID, tx.ID, taskID, reason)
			if relErr != nil {
				log.Printf("[BillingReconciler] Failed to release orphaned reservation %s: %v", tx.ID, relErr)
			} else {
				reconciled++
			}
		}
	}

	return reconciled, nil
}

// RunPeriodic runs an audit loop on the given interval until ctx is cancelled.
// It stops the ticker cleanly and guarantees zero leaked goroutines.
func (r *ReservationReconciler) RunPeriodic(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.ReconcileOrphanedReservations(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[BillingReconciler] Periodic reservation audit error: %v", err)
			}
		}
	}
}
