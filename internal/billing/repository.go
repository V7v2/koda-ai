package billing

import (
	"context"
	"time"
)

// Repository specifies the exact storage contract required for the wallet, ledger, quote, and billing engine.
// Both in-memory thread-safe storage and PostgreSQL ACID storage implement this interface.
type Repository interface {
	// Wallet Operations (all amounts strictly in integer micro-paise: 1 paisa = 1,000 micro-paise)
	GetOrCreateWallet(ctx context.Context, userID string) (*Wallet, error)
	GetWallet(ctx context.Context, userID string) (*Wallet, error)
	ReserveCredits(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error)
	SettleReservation(ctx context.Context, userID string, reserveTxID string, actualAmount int64, refID, desc string) (*WalletTransaction, error)
	ReleaseReservation(ctx context.Context, userID string, reserveTxID string, refID, desc string) (*WalletTransaction, error)
	ListUnsettledReservations(ctx context.Context, olderThan time.Duration) ([]WalletTransaction, error)
	TopUpWallet(ctx context.Context, userID string, amount int64, refID, desc string, metadata map[string]any) (*WalletTransaction, error)
	GrantGoodwillCredit(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error)
	ReverseWalletCredit(ctx context.Context, userID string, amount int64, targetRefID, refID, desc string) (*WalletTransaction, error)
	AdjustWallet(ctx context.Context, userID string, amount int64, refID, desc string) (*WalletTransaction, error)

	// Immutable Double-Entry Financial Ledger, Quotes, Fee Rules & FX Snapshots
	SaveFeeRule(ctx context.Context, rule FeeRuleSet) error
	ListFeeRules(ctx context.Context) ([]FeeRuleSet, error)
	SaveFXSnapshot(ctx context.Context, snap *FXSnapshot) error
	GetFXSnapshot(ctx context.Context, id string) (*FXSnapshot, error)
	GetActiveFXSnapshot(ctx context.Context, now time.Time) (*FXSnapshot, error)
	ListFXSnapshots(ctx context.Context, limit int) ([]FXSnapshot, error)
	SaveCheckoutQuote(ctx context.Context, quote *CheckoutQuote) error
	GetCheckoutQuote(ctx context.Context, quoteID string) (*CheckoutQuote, error)
	ConsumeCheckoutQuote(ctx context.Context, quoteID, orderID string) error
	AppendLedgerEntries(ctx context.Context, entries []LedgerEntry) error
	ListLedgerEntries(ctx context.Context, userID string, limit int) ([]LedgerEntry, error)

	// Wallet Transaction & Summary History
	ListTransactions(ctx context.Context, userID string, limit int) ([]WalletTransaction, error)
	GetTransaction(ctx context.Context, txID string) (*WalletTransaction, error)
	GetWalletSummary(ctx context.Context, userID string) (*WalletSummary, error)

	// Payment Gateway Orders, Verification, Refunds (internal accounting) & Disputes
	CreatePayment(ctx context.Context, payment Payment) (*Payment, error)
	GetPaymentByProviderPaymentID(ctx context.Context, paymentID string) (*Payment, error)
	GetPaymentByOrderID(ctx context.Context, orderID string) (*Payment, error)
	ClaimPaymentOrderForSettlement(ctx context.Context, orderID, paymentID string) (*Payment, error)
	UpdatePaymentStatus(ctx context.Context, orderID, paymentID string, status PaymentStatus, signature string) (*Payment, error)
	RecordPaymentRefund(ctx context.Context, orderID, refundRefID string, refundPaise int64, reason string) (*Payment, *WalletTransaction, error)
	RecordPaymentDispute(ctx context.Context, orderID, disputeRefID, reason string) (*Payment, error)

	// AI Usage Tracking
	RecordAIUsage(ctx context.Context, usage AIUsage) error
	ListAIUsage(ctx context.Context, userID string, limit int) ([]AIUsage, error)

	// Durable Provider Attempts
	CreateAttempt(ctx context.Context, attempt ProviderAttempt) (*ProviderAttempt, error)
	GetAttempt(ctx context.Context, attemptID string) (*ProviderAttempt, error)
	GetAttemptByReservationID(ctx context.Context, reservationID string) (*ProviderAttempt, error)
	UpdateAttemptStatus(ctx context.Context, attemptID string, fromStatus, toStatus AttemptStatus, update AttemptUpdate) (*ProviderAttempt, error)
	ListUnsettledAttempts(ctx context.Context, olderThan time.Duration) ([]ProviderAttempt, error)
	ListAttempts(ctx context.Context, userID string, limit int) ([]ProviderAttempt, error)
}
