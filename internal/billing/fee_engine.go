package billing

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	FeeEngineCalculationVersion = "fee-engine-2026.11-v1"
	DefaultQuoteTTL             = 15 * time.Minute
)

type FeeBearerMode string

const (
	FeeModeAddedOnTop        FeeBearerMode = "ADDED_ON_TOP"
	FeeModeDeductedFromGross FeeBearerMode = "DEDUCTED_FROM_GROSS"
	FeeModeAbsorbedByKoda    FeeBearerMode = "ABSORBED_BY_KODA"
)

// ParseFeeBearerMode normalizes caller input and defaults safely to DEDUCTED_FROM_GROSS or explicit error.
func ParseFeeBearerMode(raw string) (FeeBearerMode, error) {
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if norm == "" {
		return FeeModeDeductedFromGross, nil
	}
	switch FeeBearerMode(norm) {
	case FeeModeAddedOnTop, FeeModeDeductedFromGross, FeeModeAbsorbedByKoda:
		return FeeBearerMode(norm), nil
	default:
		return "", errors.New("invalid feeBearerMode: must be ADDED_ON_TOP, DEDUCTED_FROM_GROSS, or ABSORBED_BY_KODA")
	}
}

// FeeRuleSet defines a versioned, integer-basis-point fee configuration for one provider and payment method.
type FeeRuleSet struct {
	RuleVersion           string    `json:"ruleVersion"`
	Provider              string    `json:"provider"`
	PaymentMethod         string    `json:"paymentMethod"`
	PGFeeBps              int64     `json:"pgFeeBps"`              // Gateway processing fee in bps (100 = 1.00%)
	PGFlatPaise           int64     `json:"pgFlatPaise"`           // Fixed gateway surcharge in INR paise
	TaxBps                int64     `json:"taxBps"`                // Tax (e.g. 1800 = 18.00% GST) applied on PG fee
	FXSurchargeBps        int64     `json:"fxSurchargeBps"`        // Disclosed FX conversion surcharge in bps
	KodaServiceFeeBps     int64     `json:"kodaServiceFeeBps"`     // Separate explicit Koda service fee in bps
	KodaServiceFeeFlat    int64     `json:"kodaServiceFeeFlat"`    // Separate explicit Koda flat fee in INR paise
	MinAmountPaise        int64     `json:"minAmountPaise"`        // Inclusive provider minimum top-up in paise
	MaxAmountPaise        int64     `json:"maxAmountPaise"`        // Inclusive provider maximum top-up in paise (0 = unbounded)
	DisclosedLabel        string     `json:"disclosedLabel"`        // Customer-visible honest rule label
	IsTestSchedule        bool       `json:"isTestSchedule"`        // True only for non-live internal/simulated test schedules
	VerifiedSchedule      bool       `json:"verifiedSchedule"`      // True only when backed by verified provider schedule
	Active                bool       `json:"active"`
	EffectiveFrom         time.Time  `json:"effectiveFrom"`
	ExpiresAt             *time.Time `json:"expiresAt,omitempty"`
}

var ErrInvalidFeeRule = errors.New("invalid fee rule configuration")

// ValidateFeeRule enforces structural and monetary consistency bounds before activation or persistence.
func ValidateFeeRule(rule FeeRuleSet) error {
	if strings.TrimSpace(rule.Provider) == "" || strings.TrimSpace(rule.RuleVersion) == "" {
		return fmt.Errorf("%w: provider and ruleVersion are required", ErrInvalidFeeRule)
	}
	if rule.PGFeeBps < 0 || rule.PGFlatPaise < 0 || rule.TaxBps < 0 || rule.FXSurchargeBps < 0 || rule.KodaServiceFeeBps < 0 || rule.KodaServiceFeeFlat < 0 {
		return ErrNegativeAmount
	}
	if rule.PGFeeBps > BpsDenominator || rule.TaxBps > BpsDenominator || rule.FXSurchargeBps > BpsDenominator || rule.KodaServiceFeeBps > BpsDenominator {
		return fmt.Errorf("%w: fee/tax basis points cannot exceed 10000 (100%%)", ErrInvalidFeeRule)
	}
	if rule.MinAmountPaise < 0 || (rule.MaxAmountPaise > 0 && rule.MaxAmountPaise < rule.MinAmountPaise) {
		return fmt.Errorf("%w: invalid min/max paise limits", ErrInvalidFeeRule)
	}
	if rule.ExpiresAt != nil && !rule.EffectiveFrom.IsZero() && !rule.ExpiresAt.UTC().After(rule.EffectiveFrom.UTC()) {
		return fmt.Errorf("%w: expiresAt must be strictly after effectiveFrom", ErrInvalidFeeRule)
	}
	return nil
}

// QuoteRequest specifies parameters for computing an immutable Koda Pay top-up quote.
type QuoteRequest struct {
	UserID               string
	Provider             string
	PaymentMethod        string
	FeeBearerMode        FeeBearerMode
	RequestedAmountPaise int64
	PackageID            string
	FXSnapshot           *FXSnapshot
	QuoteTTL             time.Duration
}

// CheckoutQuote preserves an exact immutable monetary breakdown for checkout display and order creation.
type CheckoutQuote struct {
	ID                    string        `json:"quoteId"`
	UserID                string        `json:"userId"`
	Provider              string        `json:"provider"`
	PaymentMethod         string        `json:"paymentMethod"`
	FeeBearerMode         FeeBearerMode `json:"feeBearerMode"`
	PackageID             string        `json:"packageId,omitempty"`
	RequestedAmountPaise  int64         `json:"requestedAmountPaise"`
	AIAllocationPaise     int64         `json:"aiAllocationPaise"`
	AIAllocationMicroPaise int64        `json:"aiAllocationMicroPaise"`
	PGFeePaise            int64         `json:"pgFeePaise"`
	PGFeeTaxPaise         int64         `json:"pgFeeTaxPaise"`
	FXConversionCostPaise int64         `json:"fxConversionCostPaise"`
	KodaServiceFeePaise   int64         `json:"kodaServiceFeePaise"`
	AbsorbedFeePaise      int64         `json:"absorbedFeePaise"`
	TotalPayablePaise     int64         `json:"totalPayablePaise"`
	Currency              string        `json:"currency"`
	FeeRuleVersion        string        `json:"feeRuleVersion"`
	FXSnapshotID          string        `json:"fxSnapshotId,omitempty"`
	FXSnapshot            *FXSnapshot   `json:"fxSnapshot,omitempty"`
	CalculationVersion    string        `json:"calculationVersion"`
	DisclosedLabel        string        `json:"disclosedLabel"`
	IsTestSchedule        bool          `json:"isTestSchedule"`
	Available             bool          `json:"available"`
	UnavailableReason     string        `json:"unavailableReason,omitempty"`
	ConsumedOrderID       string        `json:"consumedOrderId,omitempty"`
	CreatedAt             time.Time     `json:"createdAt"`
	ExpiresAt             time.Time     `json:"expiresAt"`
}

// IsExpired reports whether the quote has passed its expiry deadline at the supplied UTC time.
func (q *CheckoutQuote) IsExpired(now time.Time) bool {
	if q == nil || q.ExpiresAt.IsZero() {
		return true
	}
	return !now.UTC().Before(q.ExpiresAt.UTC())
}

// FeeEngine performs versioned, integer-only checkout fee calculations and quote generation.
// Never invents unconfigured provider rates: unavailable rails fail closed cleanly.
type FeeEngine struct {
	mu       sync.RWMutex
	versions map[string]FeeRuleSet // key: RuleVersion (preserves historical & scheduled versions)
}

// NewFeeEngine constructs an empty FeeEngine (all live rails unavailable until explicitly configured).
func NewFeeEngine() *FeeEngine {
	return &FeeEngine{
		versions: make(map[string]FeeRuleSet),
	}
}

func feeRuleKey(provider, method string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" {
		m = "default"
	}
	return p + "|" + m
}

// RegisterRule validates and stores a versioned fee rule set without erasing historical versions.
func (fe *FeeEngine) RegisterRule(rule FeeRuleSet) error {
	if err := ValidateFeeRule(rule); err != nil {
		return err
	}
	if strings.TrimSpace(rule.PaymentMethod) == "" {
		rule.PaymentMethod = "default"
	}
	if rule.EffectiveFrom.IsZero() {
		rule.EffectiveFrom = time.Now().UTC()
	} else {
		rule.EffectiveFrom = rule.EffectiveFrom.UTC()
	}

	fe.mu.Lock()
	defer fe.mu.Unlock()
	if fe.versions == nil {
		fe.versions = make(map[string]FeeRuleSet)
	}
	fe.versions[rule.RuleVersion] = rule
	return nil
}

// RegisterSimulatedTestRule registers a clearly flagged internal test fee schedule (zero invented PG fees)
// strictly for non-production development and automated testing.
func (fe *FeeEngine) RegisterSimulatedTestRule() error {
	return fe.RegisterRule(FeeRuleSet{
		RuleVersion:       "sim-test-2026.11-v1",
		Provider:          "simulated",
		PaymentMethod:     "simulated_test",
		PGFeeBps:          0,
		PGFlatPaise:       0,
		TaxBps:            0,
		FXSurchargeBps:    0,
		KodaServiceFeeBps: 0,
		MinAmountPaise:    100,       // ₹1.00
		MaxAmountPaise:    10_000_00, // ₹10,000.00 test cap
		DisclosedLabel:    "Internal Test Fee Schedule (Simulated — Not Live Payment Provider Rates)",
		IsTestSchedule:    true,
		VerifiedSchedule:  false,
		Active:            true,
		EffectiveFrom:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
}

func isFeeRuleEligibleAt(r FeeRuleSet, now time.Time) bool {
	if !r.Active {
		return false
	}
	if !r.EffectiveFrom.IsZero() && r.EffectiveFrom.UTC().After(now.UTC()) {
		return false
	}
	if r.ExpiresAt != nil && !now.UTC().Before(r.ExpiresAt.UTC()) {
		return false
	}
	return true
}

func pickLatestFeeRule(candidates []FeeRuleSet) (FeeRuleSet, bool) {
	if len(candidates) == 0 {
		return FeeRuleSet{}, false
	}
	best := candidates[0]
	for i := 1; i < len(candidates); i++ {
		c := candidates[i]
		if c.EffectiveFrom.After(best.EffectiveFrom) ||
			(c.EffectiveFrom.Equal(best.EffectiveFrom) && c.RuleVersion > best.RuleVersion) {
			best = c
		}
	}
	return best, true
}

// GetRuleByVersion retrieves any stored fee rule version (active, expired, or historical) for auditing.
func (fe *FeeEngine) GetRuleByVersion(version string) (FeeRuleSet, bool) {
	fe.mu.RLock()
	defer fe.mu.RUnlock()
	r, ok := fe.versions[version]
	return r, ok
}

// GetRule looks up the currently active deterministic rule for (provider, paymentMethod).
func (fe *FeeEngine) GetRule(provider, paymentMethod string) (FeeRuleSet, bool) {
	return fe.GetRuleAt(provider, paymentMethod, time.Now().UTC())
}

// GetRuleAt deterministically resolves the active fee rule for (provider, paymentMethod) at the specified UTC time.
func (fe *FeeEngine) GetRuleAt(provider, paymentMethod string, now time.Time) (FeeRuleSet, bool) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	fe.mu.RLock()
	defer fe.mu.RUnlock()

	targetExact := feeRuleKey(provider, paymentMethod)
	targetDefault := feeRuleKey(provider, "default")
	lp := strings.ToLower(strings.TrimSpace(provider))

	var exactMatches, defaultMatches, providerMatches []FeeRuleSet
	for _, r := range fe.versions {
		if !isFeeRuleEligibleAt(r, now) {
			continue
		}
		rk := feeRuleKey(r.Provider, r.PaymentMethod)
		if rk == targetExact {
			exactMatches = append(exactMatches, r)
		} else if paymentMethod != "" && rk == targetDefault {
			defaultMatches = append(defaultMatches, r)
		} else if strings.TrimSpace(paymentMethod) == "" && strings.ToLower(strings.TrimSpace(r.Provider)) == lp {
			providerMatches = append(providerMatches, r)
		}
	}
	if r, ok := pickLatestFeeRule(exactMatches); ok {
		return r, true
	}
	if r, ok := pickLatestFeeRule(defaultMatches); ok {
		return r, true
	}
	if r, ok := pickLatestFeeRule(providerMatches); ok {
		return r, true
	}
	return FeeRuleSet{}, false
}

// CalculateQuote computes a deterministic, integer-only CheckoutQuote for the requested top-up.
func (fe *FeeEngine) CalculateQuote(req QuoteRequest, now time.Time) (*CheckoutQuote, error) {
	if strings.TrimSpace(req.UserID) == "" {
		return nil, errors.New("userID is required to generate a checkout quote")
	}
	if req.RequestedAmountPaise <= 0 {
		return nil, ErrInvalidAmount
	}
	mode, err := ParseFeeBearerMode(string(req.FeeBearerMode))
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ttl := req.QuoteTTL
	if ttl <= 0 {
		ttl = DefaultQuoteTTL
	}

	if req.FXSnapshot != nil {
		if err := req.FXSnapshot.ValidateForUseAt(now, DefaultMaxFXAge); err != nil {
			return nil, err
		}
	}

	providerName := strings.ToLower(strings.TrimSpace(req.Provider))
	if providerName == "" {
		providerName = "simulated"
	}
	methodName := strings.ToLower(strings.TrimSpace(req.PaymentMethod))

	rule, ok := fe.GetRuleAt(providerName, methodName, now)
	if !ok {
		return &CheckoutQuote{
			ID:                   generateID("quote"),
			UserID:               req.UserID,
			Provider:             providerName,
			PaymentMethod:        methodName,
			FeeBearerMode:        mode,
			PackageID:            req.PackageID,
			RequestedAmountPaise: req.RequestedAmountPaise,
			Currency:             CurrencyINR,
			CalculationVersion:   FeeEngineCalculationVersion,
			Available:            false,
			UnavailableReason:    "Verified payment provider fee schedule is not configured for this rail",
			CreatedAt:            now,
			ExpiresAt:            now.Add(ttl),
		}, nil
	}

	if rule.MinAmountPaise > 0 && req.RequestedAmountPaise < rule.MinAmountPaise {
		return nil, errors.New("requested INR amount is below the configured minimum limit for this payment rail")
	}
	if rule.MaxAmountPaise > 0 && req.RequestedAmountPaise > rule.MaxAmountPaise {
		return nil, errors.New("requested INR amount exceeds the configured maximum limit for this payment rail")
	}

	// Calculate fee components strictly in integer paise using ceiling division on basis points.
	basePaise := req.RequestedAmountPaise
	pgBpsFee, err := SafeMulDivCeilInt64(basePaise, rule.PGFeeBps, BpsDenominator)
	if err != nil {
		return nil, err
	}
	pgFee, err := SafeAddInt64(pgBpsFee, rule.PGFlatPaise)
	if err != nil {
		return nil, err
	}
	pgTax, err := SafeMulDivCeilInt64(pgFee, rule.TaxBps, BpsDenominator)
	if err != nil {
		return nil, err
	}
	fxCost, err := SafeMulDivCeilInt64(basePaise, rule.FXSurchargeBps, BpsDenominator)
	if err != nil {
		return nil, err
	}
	kodaBpsFee, err := SafeMulDivCeilInt64(basePaise, rule.KodaServiceFeeBps, BpsDenominator)
	if err != nil {
		return nil, err
	}
	kodaFee, err := SafeAddInt64(kodaBpsFee, rule.KodaServiceFeeFlat)
	if err != nil {
		return nil, err
	}

	totalPGAndTaxFX, err := SafeAddInt64(pgFee, pgTax)
	if err != nil {
		return nil, err
	}
	totalPGAndTaxFX, err = SafeAddInt64(totalPGAndTaxFX, fxCost)
	if err != nil {
		return nil, err
	}
	totalAllFees, err := SafeAddInt64(totalPGAndTaxFX, kodaFee)
	if err != nil {
		return nil, err
	}

	var aiAllocationPaise, totalPayablePaise, absorbedFeePaise int64
	var customerKodaFeePaise = kodaFee

	switch mode {
	case FeeModeAddedOnTop:
		aiAllocationPaise = basePaise
		totalPayablePaise, err = SafeAddInt64(aiAllocationPaise, totalAllFees)
		if err != nil {
			return nil, err
		}
	case FeeModeDeductedFromGross:
		totalPayablePaise = basePaise
		aiAllocationPaise, err = SafeSubInt64(totalPayablePaise, totalAllFees)
		if err != nil || aiAllocationPaise <= 0 {
			return nil, ErrFeesExceedTopUpAmount
		}
	case FeeModeAbsorbedByKoda:
		totalPayablePaise = basePaise
		aiAllocationPaise = basePaise
		absorbedFeePaise = totalPGAndTaxFX
		customerKodaFeePaise = 0
	default:
		return nil, errors.New("unsupported fee bearer mode")
	}

	aiAllocationMicroPaise, err := PaiseToMicroPaise(aiAllocationPaise)
	if err != nil {
		return nil, err
	}

	var fxSnapCopy *FXSnapshot
	var fxSnapID string
	if req.FXSnapshot != nil {
		cp := *req.FXSnapshot
		fxSnapCopy = &cp
		fxSnapID = cp.ID
	}

	return &CheckoutQuote{
		ID:                     generateID("quote"),
		UserID:                 req.UserID,
		Provider:               rule.Provider,
		PaymentMethod:          rule.PaymentMethod,
		FeeBearerMode:          mode,
		PackageID:              req.PackageID,
		RequestedAmountPaise:   req.RequestedAmountPaise,
		AIAllocationPaise:      aiAllocationPaise,
		AIAllocationMicroPaise: aiAllocationMicroPaise,
		PGFeePaise:             pgFee,
		PGFeeTaxPaise:          pgTax,
		FXConversionCostPaise:  fxCost,
		KodaServiceFeePaise:    customerKodaFeePaise,
		AbsorbedFeePaise:       absorbedFeePaise,
		TotalPayablePaise:      totalPayablePaise,
		Currency:               CurrencyINR,
		FeeRuleVersion:         rule.RuleVersion,
		FXSnapshotID:           fxSnapID,
		FXSnapshot:             fxSnapCopy,
		CalculationVersion:     FeeEngineCalculationVersion,
		DisclosedLabel:         rule.DisclosedLabel,
		IsTestSchedule:         rule.IsTestSchedule,
		Available:              true,
		CreatedAt:              now,
		ExpiresAt:              now.Add(ttl),
	}, nil
}
