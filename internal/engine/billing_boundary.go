package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"kodadev.in/koda/internal/billing"
)

var (
	ErrInsufficientBudget = errors.New("insufficient credit balance for autonomous engine execution")
	ErrInvalidReservation = errors.New("invalid or expired credit reservation")
)

// BillingAuthorizer enforces pre-flight budget checks, reservation locking, and post-flight settlement.
type BillingAuthorizer interface {
	AuthorizeAndReserve(ctx context.Context, userID, provider, model, taskID string, estimatedTokens int64) (reservationID string, reservedCredits int64, err error)
	SettleReservation(ctx context.Context, userID, reservationID string, actualCredits int64, refID, desc string) error
	ReleaseReservation(ctx context.Context, userID, reservationID string, refID, desc string) error
	RecordUsage(ctx context.Context, userID, provider, model, taskID string, promptTokens, completionTokens, creditsCharged int64) error
	CalculateActualCharge(provider, model string, inputTokens, outputTokens, cachedTokens int64) (int64, string)
}

// WalletBillingAdapter bridges the engine to the production billing.WalletService.
type WalletBillingAdapter struct {
	walletService *billing.WalletService
}

// NewWalletBillingAdapter creates a billing adapter backed by WalletService.
func NewWalletBillingAdapter(ws *billing.WalletService) *WalletBillingAdapter {
	return &WalletBillingAdapter{walletService: ws}
}

func (w *WalletBillingAdapter) AuthorizeAndReserve(ctx context.Context, userID, provider, model, taskID string, estimatedTokens int64) (string, int64, error) {
	if w.walletService == nil {
		return "", 0, nil
	}
	resTxID, amount, err := w.walletService.EstimateAndReserve(ctx, userID, provider, model, taskID, estimatedTokens)
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrInsufficientBudget, err)
	}
	return resTxID, amount, nil
}

func (w *WalletBillingAdapter) SettleReservation(ctx context.Context, userID, reservationID string, actualCredits int64, refID, desc string) error {
	if w.walletService == nil || reservationID == "" {
		return nil
	}
	_, err := w.walletService.Settle(ctx, userID, reservationID, actualCredits, refID, desc)
	return err
}

func (w *WalletBillingAdapter) ReleaseReservation(ctx context.Context, userID, reservationID string, refID, desc string) error {
	if w.walletService == nil || reservationID == "" {
		return nil
	}
	_, err := w.walletService.Release(ctx, userID, reservationID, refID, desc)
	return err
}

func (w *WalletBillingAdapter) RecordUsage(ctx context.Context, userID, provider, model, taskID string, promptTokens, completionTokens, creditsCharged int64) error {
	if w.walletService == nil {
		return nil
	}
	pricingVer := "v1"
	var wholesaleNanoUSD int64
	var fxSnapshotID string
	if pricing := w.walletService.Pricing(); pricing != nil {
		fx := pricing.FXSnapshot()
		if fx != nil {
			fxSnapshotID = fx.ID
		}
		chargeMicroPaise, nanoUSD, ver, err := pricing.CalculateUsageChargeWithFX(provider, model, promptTokens, completionTokens, 0, fx)
		if ver != "" {
			pricingVer = ver
		}
		wholesaleNanoUSD = nanoUSD
		if err == nil && creditsCharged == 0 && chargeMicroPaise > 0 {
			creditsCharged = chargeMicroPaise
		}
	}
	usage := billing.AIUsage{
		ID:                   generateToken("usg"),
		UserID:               userID,
		Provider:             provider,
		Model:                model,
		RequestID:            taskID,
		InputTokens:          promptTokens,
		OutputTokens:         completionTokens,
		TotalTokens:          promptTokens + completionTokens,
		ProviderCostNanoUSD:  wholesaleNanoUSD,
		ProviderCostCredits:  creditsCharged,
		CreditsCharged:       creditsCharged,
		UsageCostMicroPaise:  creditsCharged,
		KodaMarkupMicroPaise: 0,
		FXSnapshotID:         fxSnapshotID,
		PricingVersion:       pricingVer,
		CreatedAt:            time.Now().UTC(),
	}
	return w.walletService.RecordUsage(ctx, usage)
}

func (w *WalletBillingAdapter) CalculateActualCharge(provider, model string, inputTokens, outputTokens, cachedTokens int64) (int64, string) {
	if w.walletService == nil || w.walletService.Pricing() == nil {
		return 0, "free"
	}
	return w.walletService.Pricing().CalculateActualCharge(provider, model, inputTokens, outputTokens, cachedTokens)
}

// MockBillingAuthorizer provides deterministic budget and reservation controls for unit/integration testing.
type MockBillingAuthorizer struct {
	mu           sync.Mutex
	Balance      int64
	Reservations map[string]int64
	Settlements  map[string]int64
	Releases     map[string]bool
	UsageRecords []map[string]any
	FailReserve  bool
}

// NewMockBillingAuthorizer constructs a mock authorizer with an initial credit balance.
func NewMockBillingAuthorizer(initialBalance int64) *MockBillingAuthorizer {
	return &MockBillingAuthorizer{
		Balance:      initialBalance,
		Reservations: make(map[string]int64),
		Settlements:  make(map[string]int64),
		Releases:     make(map[string]bool),
	}
}

func (m *MockBillingAuthorizer) AuthorizeAndReserve(ctx context.Context, userID, provider, model, taskID string, estimatedTokens int64) (string, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailReserve {
		return "", 0, ErrInsufficientBudget
	}

	requiredCredits := estimatedTokens / 10
	if requiredCredits <= 0 {
		requiredCredits = 10
	}

	if m.Balance < requiredCredits {
		return "", 0, fmt.Errorf("%w: required %d, available %d", ErrInsufficientBudget, requiredCredits, m.Balance)
	}

	m.Balance -= requiredCredits
	resID := fmt.Sprintf("res_%s_%d", taskID, time.Now().UnixNano())
	m.Reservations[resID] = requiredCredits
	return resID, requiredCredits, nil
}

func (m *MockBillingAuthorizer) SettleReservation(ctx context.Context, userID, reservationID string, actualCredits int64, refID, desc string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	reserved, ok := m.Reservations[reservationID]
	if !ok {
		return ErrInvalidReservation
	}
	delete(m.Reservations, reservationID)

	// Refund unspent portion back to balance
	if reserved > actualCredits {
		m.Balance += (reserved - actualCredits)
	}
	m.Settlements[reservationID] = actualCredits
	return nil
}

func (m *MockBillingAuthorizer) ReleaseReservation(ctx context.Context, userID, reservationID string, refID, desc string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	reserved, ok := m.Reservations[reservationID]
	if !ok {
		return ErrInvalidReservation
	}
	delete(m.Reservations, reservationID)
	m.Balance += reserved
	m.Releases[reservationID] = true
	return nil
}

func (m *MockBillingAuthorizer) RecordUsage(ctx context.Context, userID, provider, model, taskID string, promptTokens, completionTokens, creditsCharged int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.UsageRecords = append(m.UsageRecords, map[string]any{
		"userId":           userID,
		"provider":         provider,
		"model":            model,
		"taskId":           taskID,
		"promptTokens":     promptTokens,
		"completionTokens": completionTokens,
		"creditsCharged":   creditsCharged,
	})
	return nil
}

func (m *MockBillingAuthorizer) CalculateActualCharge(provider, model string, inputTokens, outputTokens, cachedTokens int64) (int64, string) {
	if provider == "sandbox" || provider == "koda-sandbox" {
		return 0, "free"
	}
	total := inputTokens + outputTokens
	charge := total / 100
	if charge <= 0 && total > 0 {
		charge = 1
	}
	return charge, "mock_v1"
}
