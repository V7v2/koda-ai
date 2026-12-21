package billing

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrWalletNotFound                 = errors.New("wallet not found")
	ErrInsufficientBalance            = errors.New("insufficient available credit balance")
	ErrInvalidAmount                  = errors.New("amount must be strictly positive")
	ErrInvalidReservation             = errors.New("reservation not found or already settled/released")
	ErrReservationAlreadySettled      = errors.New("reservation is already settled")
	ErrReservationAlreadyReleased     = errors.New("reservation is already released")
	ErrSettlementAmountMismatch       = errors.New("settlement retry amount does not match previous settlement")
	ErrDuplicatePayment               = errors.New("payment has already been processed")
	ErrPaymentNotFound                = errors.New("payment order not found")
	ErrPaymentForbidden               = errors.New("access to payment order is forbidden")
	ErrInvalidPaymentTransition       = errors.New("invalid payment order status transition")
	ErrInvalidPaymentStatusTransition = ErrInvalidPaymentTransition
	ErrOrderAlreadyClaimed            = errors.New("payment order has already been claimed for settlement by another payment event")
	ErrInvalidSignature               = errors.New("invalid webhook signature")
	ErrBalanceOverflow                = errors.New("transaction exceeds maximum permitted balance (arithmetic overflow)")
	ErrDuplicateReferenceConflict     = errors.New("transaction reference already exists with conflicting details")
	ErrInvalidPaymentOrder            = errors.New("invalid payment order: provider_order_id must be non-empty printable ASCII, at most 128 characters, and not begin with reserved prefix 'pay_'")
	ErrInvalidInternalPaymentID       = errors.New("invalid internal payment ID: must begin with reserved prefix 'pay_' and be at most 64 characters")
	ErrAmbiguousPaymentOrder          = errors.New("ambiguous payment order: reference matches multiple distinct payment orders")
	ErrAttemptNotFound                 = errors.New("provider attempt not found")
	ErrInvalidAttemptTransition        = errors.New("invalid provider attempt state transition")
	ErrDuplicateAttempt                = errors.New("provider attempt already exists")
	ErrDuplicateReservationAssociation = errors.New("reservation is already associated with another attempt")
	ErrConflictingSettlement           = errors.New("conflicting settlement parameters for attempt")
	ErrCannotReleaseSubmittedAttempt   = errors.New("cannot release reservation for submitted attempt: outcome unknown or already in flight")
	ErrCannotReleaseReconciliation       = errors.New("cannot release reservation for attempt requiring reconciliation: non-dispatch cannot be automatically verified; manual reconciliation required")
	ErrMissingUsagePendingReconciliation = errors.New("cannot settle attempt with missing provider usage: pending reconciliation")
	ErrQuoteNotFound                     = errors.New("checkout quote not found")
	ErrQuoteExpired                      = errors.New("checkout quote has expired; request a fresh quote")
	ErrQuoteForbidden                    = errors.New("access to checkout quote is forbidden")
	ErrQuoteUnavailable                  = errors.New("selected payment rail or fee schedule is unavailable")
	ErrQuoteAlreadyConsumed              = errors.New("checkout quote has already been used for an order")
	ErrFeeScheduleUnavailable            = errors.New("verified payment provider fee schedule is not configured")
	ErrFeesExceedTopUpAmount             = errors.New("calculated fees exceed or equal the gross payment amount")
	ErrDuplicateDispute                  = errors.New("dispute reference already recorded")
	ErrWalletDisputeFrozen               = errors.New("wallet is frozen pending payment dispute or shortfall reconciliation")
)

const (
	InternalPaymentIDPrefix    = "pay_"
	MaxInternalPaymentIDLength = 64
	MaxProviderOrderIDLength   = 128
)

// ValidateInternalPaymentID ensures the internal payment ID is non-empty,
// at most 64 characters, and begins with the literal prefix "pay_".
func ValidateInternalPaymentID(id string) error {
	if len(id) < len(InternalPaymentIDPrefix) || len(id) > MaxInternalPaymentIDLength {
		return ErrInvalidInternalPaymentID
	}
	if !strings.HasPrefix(id, InternalPaymentIDPrefix) {
		return ErrInvalidInternalPaymentID
	}
	return nil
}

// ValidateProviderOrderID ensures provider_order_id is non-empty, between 1 and 128 characters,
// consists strictly of printable ASCII characters (0x21 '!' through 0x7E '~'),
// and does NOT begin with the reserved internal payment ID prefix "pay_".
// Whitespace, control characters, and non-ASCII Unicode characters are strictly rejected.
func ValidateProviderOrderID(id string) error {
	if len(id) == 0 || len(id) > MaxProviderOrderIDLength {
		return ErrInvalidPaymentOrder
	}
	if strings.HasPrefix(id, InternalPaymentIDPrefix) {
		return ErrInvalidPaymentOrder
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if b < 0x21 || b > 0x7E {
			return ErrInvalidPaymentOrder
		}
	}
	return nil
}

type TransactionType string

const (
	TxTopUp          TransactionType = "TOPUP"
	TxReserve        TransactionType = "RESERVE"
	TxCapture        TransactionType = "CAPTURE"
	TxRelease        TransactionType = "RELEASE"
	TxRefund         TransactionType = "REFUND" // Payment refund reversal (debit), distinct from goodwill credits
	TxGoodwillCredit TransactionType = "GOODWILL_CREDIT"
	TxReversal       TransactionType = "REVERSAL"
	TxDisputeHold    TransactionType = "DISPUTE_HOLD"
	TxAdjustment     TransactionType = "ADJUSTMENT"
)

type LedgerEventType string

const (
	LedgerTopUpReceived       LedgerEventType = "TOPUP_RECEIVED"
	LedgerWalletCredited      LedgerEventType = "WALLET_CREDITED"
	LedgerWalletReserved      LedgerEventType = "WALLET_RESERVED"
	LedgerUsageConsumed       LedgerEventType = "USAGE_CONSUMED"
	LedgerReservationReleased LedgerEventType = "RESERVATION_RELEASED"
	LedgerPaymentRefunded     LedgerEventType = "PAYMENT_REFUNDED"
	LedgerPaymentDisputed     LedgerEventType = "PAYMENT_DISPUTED"
	LedgerGoodwillCredit      LedgerEventType = "GOODWILL_CREDIT"
	LedgerWalletReversal      LedgerEventType = "WALLET_REVERSAL"
	LedgerFeeAssessed         LedgerEventType = "FEE_ASSESSED"
	LedgerFXAdjustment        LedgerEventType = "FX_ADJUSTMENT"
	LedgerAdminAdjustment     LedgerEventType = "ADMIN_ADJUSTMENT"
)

// LedgerEntry is an immutable accounting event emitted atomically with wallet and payment mutations.
type LedgerEntry struct {
	ID             string          `json:"id"`
	UserID         string          `json:"userId,omitempty"`
	WalletID       string          `json:"walletId,omitempty"`
	PaymentID      string          `json:"paymentId,omitempty"`
	OrderID        string          `json:"orderId,omitempty"`
	QuoteID        string          `json:"quoteId,omitempty"`
	AttemptID      string          `json:"attemptId,omitempty"`
	EventType      LedgerEventType `json:"eventType"`
	AccountBucket  string          `json:"accountBucket"` // e.g. CUSTOMER_PREPAID_LIABILITY, PAYMENT_CLEARING, PG_FEE_EXPENSE, PG_TAX, FX_COST, KODA_SERVICE_FEE_REVENUE, AI_COGS_REIMBURSEMENT, REFUND_SHORTFALL
	Amount         int64           `json:"amount"`        // Signed integer in Unit
	Unit           string          `json:"unit"`          // PAISE, MICRO_PAISE, NANO_USD
	Currency       string          `json:"currency"`      // INR, USD
	ReferenceID    string          `json:"referenceId"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
	PricingVersion string          `json:"pricingVersion,omitempty"`
	FXSnapshotID   string          `json:"fxSnapshotId,omitempty"`
	Metadata       map[string]any  `json:"metadata,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
}

type PaymentStatus string

const (
	PaymentStatusCreated    PaymentStatus = "CREATED"
	PaymentStatusPending    PaymentStatus = "PENDING"
	PaymentStatusProcessing PaymentStatus = "PROCESSING"
	PaymentStatusSucceeded  PaymentStatus = "SUCCEEDED"
	PaymentStatusFailed     PaymentStatus = "FAILED"
	PaymentStatusExpired    PaymentStatus = "EXPIRED"
	PaymentStatusRefunded   PaymentStatus = "REFUNDED"
	PaymentStatusDisputed   PaymentStatus = "DISPUTED"

	// Legacy aliases kept for backward-compatibility
	PaymentStatusLegacyCreated  PaymentStatus = "created"
	PaymentStatusCaptured       PaymentStatus = "captured"
	PaymentStatusLegacyFailed   PaymentStatus = "failed"
	PaymentStatusLegacyRefunded PaymentStatus = "refunded"
)

// NormalizePaymentStatus standardizes status casing and legacy aliases.
func NormalizePaymentStatus(s PaymentStatus) PaymentStatus {
	switch strings.ToUpper(string(s)) {
	case "CREATED":
		return PaymentStatusCreated
	case "PENDING":
		return PaymentStatusPending
	case "PROCESSING":
		return PaymentStatusProcessing
	case "SUCCEEDED", "CAPTURED":
		return PaymentStatusSucceeded
	case "FAILED":
		return PaymentStatusFailed
	case "EXPIRED":
		return PaymentStatusExpired
	case "REFUNDED":
		return PaymentStatusRefunded
	case "DISPUTED":
		return PaymentStatusDisputed
	default:
		return s
	}
}

// IsValidPaymentTransition validates whether a payment order status transition is permitted.
func IsValidPaymentTransition(from, to PaymentStatus) bool {
	f := NormalizePaymentStatus(from)
	t := NormalizePaymentStatus(to)
	if f == t {
		return true // Idempotent same-state transition
	}
	switch f {
	case PaymentStatusCreated:
		return t == PaymentStatusPending || t == PaymentStatusProcessing || t == PaymentStatusSucceeded || t == PaymentStatusFailed || t == PaymentStatusExpired
	case PaymentStatusPending:
		return t == PaymentStatusProcessing || t == PaymentStatusSucceeded || t == PaymentStatusFailed || t == PaymentStatusExpired
	case PaymentStatusProcessing:
		return t == PaymentStatusSucceeded
	case PaymentStatusSucceeded:
		return t == PaymentStatusRefunded || t == PaymentStatusDisputed
	case PaymentStatusDisputed:
		return t == PaymentStatusRefunded || t == PaymentStatusSucceeded
	case PaymentStatusFailed, PaymentStatusExpired, PaymentStatusRefunded:
		return false // Terminal states
	default:
		return false
	}
}

// Wallet represents an authenticated user's prepaid balance and reservation ledger.
// Balance and ReservedBalance are integer micro-paise (1 INR = 100,000 micro-paise; 1 paisa = 1,000).
// Floating-point arithmetic is strictly forbidden.
type Wallet struct {
	ID              string    `json:"id"`
	UserID          string    `json:"userId"`
	Balance         int64     `json:"balance"`         // Total balance in micro-paise
	ReservedBalance int64     `json:"reservedBalance"` // Micro-paise locked in active flight
	Currency        string    `json:"currency"`        // Default: "MICRO_PAISE"
	DisputeFrozen   bool      `json:"disputeFrozen,omitempty"`
	DisputeReason   string    `json:"disputeReason,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// AvailableBalance computes spendable balance: balance - reserved_balance.
func (w *Wallet) AvailableBalance() int64 {
	avail := w.Balance - w.ReservedBalance
	if avail < 0 {
		return 0
	}
	return avail
}

// WalletSummary provides an aggregate overview for user dashboards.
type WalletSummary struct {
	Wallet         Wallet              `json:"wallet"`
	Available      int64               `json:"availableBalance"`
	TotalPurchased int64               `json:"totalPurchased"`
	TotalConsumed  int64               `json:"totalConsumed"`
	RecentLedger   []WalletTransaction `json:"recentTransactions"`
	RecentAIUsage  []AIUsage           `json:"recentUsage"`
}

// WalletTransaction records an immutable ledger entry.
type WalletTransaction struct {
	ID              string          `json:"id"`
	UserID          string          `json:"userId"`
	WalletID        string          `json:"walletId"`
	TransactionType TransactionType `json:"transactionType"`
	Amount          int64           `json:"amount"` // Positive for credit increase, negative for credit reduction
	BalanceAfter    int64           `json:"balanceAfter"`
	ReservedAfter   int64           `json:"reservedAfter"`
	ReferenceID     string          `json:"referenceId"` // Request ID, Payment ID, Order ID
	Description     string          `json:"description"`
	Metadata        map[string]any  `json:"metadata,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
}

// Payment records a checkout order, immutable fee snapshot, and gateway verification lifecycle.
type Payment struct {
	ID                    string         `json:"id"`
	UserID                string         `json:"userId"`
	QuoteID               string         `json:"quoteId,omitempty"`
	Gateway               string         `json:"gateway"` // e.g. "razorpay", "cashfree", "simulated"
	PaymentMethod         string         `json:"paymentMethod,omitempty"`
	FeeBearerMode         string         `json:"feeBearerMode,omitempty"`
	ProviderOrderID       string         `json:"providerOrderId"`
	ProviderPaymentID     string         `json:"providerPaymentId,omitempty"`
	AmountMinor           int64          `json:"amountMinor"`           // Gross total payable in INR paise
	AIAllocationPaise     int64          `json:"aiAllocationPaise"`     // INR paise allocated to AI usage wallet
	PGFeePaise            int64          `json:"pgFeePaise"`            // Payment processing fee in INR paise
	PGFeeTaxPaise         int64          `json:"pgFeeTaxPaise"`         // Applicable tax (GST) on PG fee in paise
	FXConversionCostPaise int64          `json:"fxConversionCostPaise"` // Disclosed FX conversion cost in paise
	KodaServiceFeePaise   int64          `json:"kodaServiceFeePaise"`   // Explicit optional Koda service fee in paise
	AbsorbedFeePaise      int64          `json:"absorbedFeePaise"`      // Incurred fee absorbed by Koda in paise
	Currency              string         `json:"currency"`              // "INR"
	CreditsGranted        int64          `json:"creditsGranted"`        // Exact AIAllocationPaise * 1000 (micro-paise)
	FeeRuleVersion        string         `json:"feeRuleVersion,omitempty"`
	FXSnapshotID          string         `json:"fxSnapshotId,omitempty"`
	Status                PaymentStatus  `json:"status"`
	Signature             string         `json:"signature,omitempty"`
	Metadata              map[string]any `json:"metadata,omitempty"`
	CreatedAt             time.Time      `json:"createdAt"`
	UpdatedAt             time.Time      `json:"updatedAt"`
}

// AIUsage reconciles billable token consumption from an LLM request turn.
// Cost pass-through invariant: KodaMarkupMicroPaise == 0 and UsageCostMicroPaise equals ProviderCostNanoUSD converted via FXSnapshot.
type AIUsage struct {
	ID                   string    `json:"id"`
	UserID               string    `json:"userId"`
	Provider             string    `json:"provider"`
	Model                string    `json:"model"`
	RequestID            string    `json:"requestId"`
	InputTokens          int64     `json:"inputTokens"`
	OutputTokens         int64     `json:"outputTokens"`
	TotalTokens          int64     `json:"totalTokens"`
	ProviderCostNanoUSD  int64     `json:"providerCostNanoUsd"`
	ProviderCostCredits  int64     `json:"providerCostCredits"` // Stored in micro-paise (same unit as wallet)
	CreditsCharged       int64     `json:"creditsCharged"`      // Stored in micro-paise (same unit as wallet)
	UsageCostMicroPaise  int64     `json:"usageCostMicroPaise"`
	KodaMarkupMicroPaise int64     `json:"kodaMarkupMicroPaise"` // Strictly 0 under pass-through policy
	FXSnapshotID         string    `json:"fxSnapshotId,omitempty"`
	PricingVersion       string    `json:"pricingVersion"`
	UsageEstimated       bool      `json:"usageEstimated,omitempty"`
	CreatedAt            time.Time `json:"createdAt"`
}

// CreditPackage defines a predefined top-up tier.
type CreditPackage struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	PriceMinor   int64  `json:"priceMinor"` // in paise / cents
	Currency     string `json:"currency"`
	Credits      int64  `json:"credits"`
	BonusCredits int64  `json:"bonusCredits"`
	Popular      bool   `json:"popular"`
}

// PredefinedPackages returns transparent INR top-up presets with zero bonus-credit distortion.
// Every preset credits exact 1:1 INR into wallet micro-paise (1 paisa = 1,000 micro-paise) via the fee engine.
func PredefinedPackages() []CreditPackage {
	return []CreditPackage{
		{
			ID:           "pkg_starter",
			Name:         "₹99 Top-Up",
			Description:  "Quick INR top-up for lightweight coding and testing.",
			PriceMinor:   9900, // ₹99.00
			Currency:     CurrencyINR,
			Credits:      9900 * MicroPaisePerPaisa,
			BonusCredits: 0,
			Popular:      false,
		},
		{
			ID:           "pkg_builder",
			Name:         "₹499 Top-Up",
			Description:  "Standard INR top-up for active building and multi-model chats.",
			PriceMinor:   49900, // ₹499.00
			Currency:     CurrencyINR,
			Credits:      49900 * MicroPaisePerPaisa,
			BonusCredits: 0,
			Popular:      true,
		},
		{
			ID:           "pkg_pro",
			Name:         "₹999 Top-Up",
			Description:  "Higher-capacity INR top-up for longer sessions and multi-model consensus.",
			PriceMinor:   99900, // ₹999.00
			Currency:     CurrencyINR,
			Credits:      99900 * MicroPaisePerPaisa,
			BonusCredits: 0,
			Popular:      false,
		},
		{
			ID:           "pkg_enterprise",
			Name:         "₹4,999 Top-Up",
			Description:  "Large INR top-up for heavy agentic and research workloads.",
			PriceMinor:   499900, // ₹4,999.00
			Currency:     CurrencyINR,
			Credits:      499900 * MicroPaisePerPaisa,
			BonusCredits: 0,
			Popular:      false,
		},
	}
}

// GetPackageByID looks up a credit package by ID.
func GetPackageByID(id string) (CreditPackage, bool) {
	aliasMap := map[string]string{
		"starter_1000": "pkg_starter",
		"pro_5000":     "pkg_builder",
		"team_20000":   "pkg_pro",
	}
	if canonical, ok := aliasMap[id]; ok {
		id = canonical
	}
	for _, p := range PredefinedPackages() {
		if p.ID == id {
			return p, true
		}
	}
	return CreditPackage{}, false
}


// AttemptStatus defines the lifecycle states of a provider execution attempt.
type AttemptStatus string

const (
	AttemptStatusRequestCreated         AttemptStatus = "REQUEST_CREATED"
	AttemptStatusReservationAcquired    AttemptStatus = "RESERVATION_ACQUIRED"
	AttemptStatusAttemptSubmitted       AttemptStatus = "ATTEMPT_SUBMITTED"
	AttemptStatusCompleted              AttemptStatus = "COMPLETED"
	AttemptStatusPartial                AttemptStatus = "PARTIAL"
	AttemptStatusOutcomeUnknown         AttemptStatus = "OUTCOME_UNKNOWN"
	AttemptStatusSettlement             AttemptStatus = "SETTLEMENT"
	AttemptStatusSettled                AttemptStatus = "SETTLED"
	AttemptStatusReconciliationRequired AttemptStatus = "RECONCILIATION_REQUIRED"
	AttemptStatusReleased               AttemptStatus = "RELEASED"
)

// NormalizeAttemptStatus converts attempt status string to canonical AttemptStatus.
func NormalizeAttemptStatus(s AttemptStatus) AttemptStatus {
	switch strings.ToUpper(strings.TrimSpace(string(s))) {
	case "REQUEST_CREATED":
		return AttemptStatusRequestCreated
	case "RESERVATION_ACQUIRED":
		return AttemptStatusReservationAcquired
	case "ATTEMPT_SUBMITTED":
		return AttemptStatusAttemptSubmitted
	case "COMPLETED":
		return AttemptStatusCompleted
	case "PARTIAL":
		return AttemptStatusPartial
	case "OUTCOME_UNKNOWN":
		return AttemptStatusOutcomeUnknown
	case "SETTLEMENT":
		return AttemptStatusSettlement
	case "SETTLED":
		return AttemptStatusSettled
	case "RECONCILIATION_REQUIRED":
		return AttemptStatusReconciliationRequired
	case "RELEASED":
		return AttemptStatusReleased
	default:
		return s
	}
}

// IsKnownAttemptStatus reports whether the status is a recognized AttemptStatus.
func IsKnownAttemptStatus(s AttemptStatus) bool {
	switch NormalizeAttemptStatus(s) {
	case AttemptStatusRequestCreated,
		AttemptStatusReservationAcquired,
		AttemptStatusAttemptSubmitted,
		AttemptStatusCompleted,
		AttemptStatusPartial,
		AttemptStatusOutcomeUnknown,
		AttemptStatusSettlement,
		AttemptStatusSettled,
		AttemptStatusReconciliationRequired,
		AttemptStatusReleased:
		return true
	default:
		return false
	}
}

// IsValidAttemptTransition validates whether a provider attempt status transition is permitted.
func IsValidAttemptTransition(from, to AttemptStatus) bool {
	f := NormalizeAttemptStatus(from)
	t := NormalizeAttemptStatus(to)
	if f == t {
		return true // Idempotent same-state transition
	}
	switch f {
	case AttemptStatusRequestCreated:
		return t == AttemptStatusReservationAcquired || t == AttemptStatusReleased
	case AttemptStatusReservationAcquired:
		return t == AttemptStatusAttemptSubmitted || t == AttemptStatusReleased || t == AttemptStatusOutcomeUnknown
	case AttemptStatusAttemptSubmitted:
		return t == AttemptStatusCompleted || t == AttemptStatusPartial || t == AttemptStatusOutcomeUnknown
	case AttemptStatusCompleted:
		return t == AttemptStatusSettlement || t == AttemptStatusSettled || t == AttemptStatusReconciliationRequired
	case AttemptStatusPartial:
		return t == AttemptStatusSettlement || t == AttemptStatusSettled || t == AttemptStatusReconciliationRequired
	case AttemptStatusOutcomeUnknown:
		return t == AttemptStatusSettlement || t == AttemptStatusSettled || t == AttemptStatusReconciliationRequired
	case AttemptStatusSettlement:
		return t == AttemptStatusSettled || t == AttemptStatusReconciliationRequired
	case AttemptStatusReconciliationRequired:
		return t == AttemptStatusSettlement || t == AttemptStatusSettled || t == AttemptStatusReleased
	case AttemptStatusSettled, AttemptStatusReleased:
		return false // Terminal states
	default:
		return false
	}
}

// ProviderAttempt records a durable, crash-safe provider execution and billing attempt.
type ProviderAttempt struct {
	ID                   string         `json:"id"`
	UserID               string         `json:"userId"`
	TaskID               string         `json:"taskId"`
	Provider             string         `json:"provider"`
	Model                string         `json:"model"`
	Status               AttemptStatus  `json:"status"`
	ReservationID        string         `json:"reservationId,omitempty"`
	ProviderAttemptID    string         `json:"providerAttemptId,omitempty"`
	EstimatedCredits     int64          `json:"estimatedCredits"`
	ActualCredits        int64          `json:"actualCredits"`
	SettlementTxID       string         `json:"settlementTxId,omitempty"`
	InputTokens          int64          `json:"inputTokens"`
	OutputTokens         int64          `json:"outputTokens"`
	TotalTokens          int64          `json:"totalTokens"`
	CachedTokens         int64          `json:"cachedTokens"`
	UsageReconciled      bool           `json:"usageReconciled"`
	ErrorNote            string         `json:"errorNote,omitempty"`
	ReconciliationStatus string         `json:"reconciliationStatus,omitempty"`
	ReconciliationNote   string         `json:"reconciliationNote,omitempty"`
	Metadata             map[string]any `json:"metadata,omitempty"`
	SubmittedAt          *time.Time     `json:"submittedAt,omitempty"`
	CompletedAt          *time.Time     `json:"completedAt,omitempty"`
	SettledAt            *time.Time     `json:"settledAt,omitempty"`
	CreatedAt            time.Time      `json:"createdAt"`
	UpdatedAt            time.Time      `json:"updatedAt"`
}

// AttemptUpdate captures fields to update during an attempt state transition or metadata refresh.
type AttemptUpdate struct {
	ReservationID        *string
	ProviderAttemptID    *string
	EstimatedCredits     *int64
	ActualCredits        *int64
	SettlementTxID       *string
	InputTokens          *int64
	OutputTokens         *int64
	TotalTokens          *int64
	CachedTokens         *int64
	UsageReconciled      *bool
	ErrorNote            *string
	ReconciliationStatus *string
	ReconciliationNote   *string
	Metadata             map[string]any
	SubmittedAt          *time.Time
	CompletedAt          *time.Time
	SettledAt            *time.Time
}
