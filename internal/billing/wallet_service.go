package billing

import (
	"context"
	"fmt"
	"time"
)

// WalletService coordinates wallet operations, pass-through pricing, quotes, and immutable ledger recording.
type WalletService struct {
	repo      Repository
	pricing   *PricingEngine
	feeEngine *FeeEngine
}

// NewWalletService constructs a WalletService with an underlying repository and pricing engine.
func NewWalletService(repo Repository, pricing *PricingEngine) *WalletService {
	if pricing == nil {
		pricing = NewPricingEngine()
	}
	return &WalletService{
		repo:      repo,
		pricing:   pricing,
		feeEngine: NewFeeEngine(),
	}
}

// Repo returns the underlying repository.
func (s *WalletService) Repo() Repository {
	return s.repo
}

// Pricing returns the active pricing engine.
func (s *WalletService) Pricing() *PricingEngine {
	return s.pricing
}

// FeeEngine returns the deterministic fee engine.
func (s *WalletService) FeeEngine() *FeeEngine {
	return s.feeEngine
}

// GetOrCreateWallet ensures every authenticated user has an active wallet.
func (s *WalletService) GetOrCreateWallet(ctx context.Context, userID string) (*Wallet, error) {
	return s.repo.GetOrCreateWallet(ctx, userID)
}

// GetWallet retrieves an existing wallet.
func (s *WalletService) GetWallet(ctx context.Context, userID string) (*Wallet, error) {
	return s.repo.GetWallet(ctx, userID)
}

// GetWalletSummary returns balance, spendable amount, ledger and usage.
func (s *WalletService) GetWalletSummary(ctx context.Context, userID string) (*WalletSummary, error) {
	return s.repo.GetWalletSummary(ctx, userID)
}

// Reserve locks the estimated worst-case micro-paise cost for an in-flight LLM completion.
func (s *WalletService) Reserve(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error) {
	return s.repo.ReserveCredits(ctx, userID, amount, refID, desc)
}

// Settle finalizes the reservation: deducts actual pass-through consumption and releases the unspent remainder.
func (s *WalletService) Settle(ctx context.Context, userID string, reserveTxID string, actualAmount int64, refID, desc string) (*WalletTransaction, error) {
	return s.repo.SettleReservation(ctx, userID, reserveTxID, actualAmount, refID, desc)
}

// Release completely cancels an active reservation (e.g. request rejected or failed before dispatch).
func (s *WalletService) Release(ctx context.Context, userID string, reserveTxID string, refID, desc string) (*WalletTransaction, error) {
	return s.repo.ReleaseReservation(ctx, userID, reserveTxID, refID, desc)
}

// ListUnsettledReservations queries active reservations created before olderThan.
func (s *WalletService) ListUnsettledReservations(ctx context.Context, olderThan time.Duration) ([]WalletTransaction, error) {
	return s.repo.ListUnsettledReservations(ctx, olderThan)
}

// TopUp credits AI usage funding (micro-paise) from a verified payment or operator grant.
func (s *WalletService) TopUp(ctx context.Context, userID string, amount int64, refID, desc string, metadata map[string]any) (*WalletTransaction, error) {
	return s.repo.TopUpWallet(ctx, userID, amount, refID, desc, metadata)
}

// GrantGoodwillCredit issues an operator-authorized internal goodwill credit (explicitly NOT a payment refund).
func (s *WalletService) GrantGoodwillCredit(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error) {
	return s.repo.GrantGoodwillCredit(ctx, userID, amount, refID, desc)
}

// ReverseWalletCredit performs an idempotent compensating debit reversal without driving balances negative.
func (s *WalletService) ReverseWalletCredit(ctx context.Context, userID string, amount int64, targetRefID, refID, desc string) (*WalletTransaction, error) {
	return s.repo.ReverseWalletCredit(ctx, userID, amount, targetRefID, refID, desc)
}

// Adjust applies an administrative audit-logged adjustment (positive or negative micro-paise).
func (s *WalletService) Adjust(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error) {
	return s.repo.AdjustWallet(ctx, userID, amount, refID, desc)
}

// RecordUsage stores an auditable record of actual AI tokens consumed.
func (s *WalletService) RecordUsage(ctx context.Context, usage AIUsage) error {
	return s.repo.RecordAIUsage(ctx, usage)
}

// ListTransactions returns the transaction ledger for a user.
func (s *WalletService) ListTransactions(ctx context.Context, userID string, limit int) ([]WalletTransaction, error) {
	return s.repo.ListTransactions(ctx, userID, limit)
}

// ListLedgerEntries returns immutable accounting entries for a user.
func (s *WalletService) ListLedgerEntries(ctx context.Context, userID string, limit int) ([]LedgerEntry, error) {
	return s.repo.ListLedgerEntries(ctx, userID, limit)
}

// ListAIUsage returns AI usage history for a user.
func (s *WalletService) ListAIUsage(ctx context.Context, userID string, limit int) ([]AIUsage, error) {
	return s.repo.ListAIUsage(ctx, userID, limit)
}

// EstimateAndReserve performs pre-flight pass-through calculation and micro-paise reservation.
// Fails closed with ErrFXSnapshotRequired if a paid cloud model has no FX snapshot configured.
func (s *WalletService) EstimateAndReserve(ctx context.Context, userID, provider, model, requestID string, estimatedPromptTokens int64) (string, int64, error) {
	maxReservation, err := s.pricing.CalculateMaxReservationStrict(provider, model, estimatedPromptTokens, nil)
	if err != nil {
		return "", 0, err
	}
	if maxReservation <= 0 {
		return "", 0, nil
	}

	desc := fmt.Sprintf("Usage reservation for %s/%s (%d estimated prompt tokens)", provider, model, estimatedPromptTokens)
	tx, err := s.Reserve(ctx, userID, maxReservation, requestID, desc)
	if err != nil {
		return "", 0, err
	}
	return tx.ID, maxReservation, nil
}

// SettleAndRecord finalizes zero-markup pass-through consumption and writes the AI usage ledger row.
func (s *WalletService) SettleAndRecord(ctx context.Context, userID, provider, model, requestID, reserveTxID string, inputTokens, outputTokens, cachedTokens int64) (int64, error) {
	fx := s.pricing.FXSnapshot()
	actualMicroPaise, nanoUSD, pricingVer, err := s.pricing.CalculateUsageChargeWithFX(provider, model, inputTokens, outputTokens, cachedTokens, fx)
	if err != nil {
		return 0, err
	}

	if reserveTxID != "" {
		desc := fmt.Sprintf("Pass-through charge for %s/%s (in:%d, out:%d, cached:%d)", provider, model, inputTokens, outputTokens, cachedTokens)
		if _, err := s.Settle(ctx, userID, reserveTxID, actualMicroPaise, requestID, desc); err != nil {
			return 0, err
		}
	}

	var fxID string
	if fx != nil {
		fxID = fx.ID
		_ = s.repo.SaveFXSnapshot(ctx, fx)
	}

	totalTokens := inputTokens + outputTokens
	_ = s.RecordUsage(ctx, AIUsage{
		UserID:               userID,
		Provider:             provider,
		Model:                model,
		RequestID:            requestID,
		InputTokens:          inputTokens,
		OutputTokens:         outputTokens,
		TotalTokens:          totalTokens,
		ProviderCostNanoUSD:  nanoUSD,
		ProviderCostCredits:  actualMicroPaise,
		CreditsCharged:       actualMicroPaise,
		UsageCostMicroPaise:  actualMicroPaise,
		KodaMarkupMicroPaise: 0,
		FXSnapshotID:         fxID,
		PricingVersion:       pricingVer,
	})

	return actualMicroPaise, nil
}
