package billing

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strings"
	"time"
)

const (
	// Canonical internal monetary units (strictly integer arithmetic, zero floats).
	PaisePerINR        int64 = 100
	MicroPaisePerPaisa int64 = 1_000
	MicroPaisePerINR   int64 = 100_000 // 1 INR = 100 paise = 100,000 micro-paise

	NanoUSDPerMicroUSD int64 = 1_000
	MicroUSDPerUSD     int64 = 1_000_000
	NanoUSDPerUSD      int64 = 1_000_000_000 // 1 USD = 10^9 nano-USD

	BpsDenominator int64 = 10_000 // 1 bps = 0.01% = 1/10000

	WalletUnitMicroPaise = "MICRO_PAISE"
	CurrencyINR          = "INR"
	CurrencyUSD          = "USD"

	RoundingMethodCeilMicroPaise  = "CEIL_MICRO_PAISE"
	RoundingMethodCeilPaise       = "CEIL_PAISE"
	RoundingMethodFloorMicroPaise = "FLOOR_MICRO_PAISE"
)

var (
	ErrMonetaryOverflow      = errors.New("monetary integer arithmetic overflow")
	ErrNegativeAmount        = errors.New("monetary amount cannot be negative")
	ErrInvalidFXSnapshot     = errors.New("invalid FX snapshot: currencies, rate, source, or timestamp invalid")
	ErrFXSnapshotRequired    = errors.New("explicit FX snapshot is required for USD to INR conversion")
	ErrFXSnapshotExpired     = errors.New("FX snapshot is expired and cannot be used for new transactions")
	ErrFXSnapshotFutureDated = errors.New("FX snapshot effective/observed timestamp is in the future")
	ErrFXSnapshotInactive    = errors.New("FX snapshot is inactive")
)

const (
	DefaultMaxFXAge       = 24 * time.Hour
	DefaultFXMaxClockSkew = 1 * time.Minute
)

// SafeAddInt64 adds two int64 values and fails on signed overflow/underflow.
func SafeAddInt64(a, b int64) (int64, error) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, ErrMonetaryOverflow
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, ErrMonetaryOverflow
	}
	return a + b, nil
}

// SafeSubInt64 subtracts b from a and fails on signed overflow/underflow.
func SafeSubInt64(a, b int64) (int64, error) {
	if b < 0 && a > math.MaxInt64+b {
		return 0, ErrMonetaryOverflow
	}
	if b > 0 && a < math.MinInt64+b {
		return 0, ErrMonetaryOverflow
	}
	return a - b, nil
}

// SafeMulInt64 multiplies two non-negative int64 values and fails on overflow.
func SafeMulInt64(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrNegativeAmount
	}
	if a == 0 || b == 0 {
		return 0, nil
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi != 0 || lo > math.MaxInt64 {
		return 0, ErrMonetaryOverflow
	}
	return int64(lo), nil
}

// SafeMulDivFloorInt64 computes floor((a * b) / den) for non-negative int64 using 128-bit intermediate product.
func SafeMulDivFloorInt64(a, b, den int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrNegativeAmount
	}
	if den <= 0 {
		return 0, errors.New("denominator must be positive")
	}
	if a == 0 || b == 0 {
		return 0, nil
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	d := uint64(den)
	if hi >= d {
		return 0, ErrMonetaryOverflow
	}
	q, _ := bits.Div64(hi, lo, d)
	if q > math.MaxInt64 {
		return 0, ErrMonetaryOverflow
	}
	return int64(q), nil
}

// SafeMulDivCeilInt64 computes ceil((a * b) / den) for non-negative int64 using 128-bit intermediate product.
func SafeMulDivCeilInt64(a, b, den int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrNegativeAmount
	}
	if den <= 0 {
		return 0, errors.New("denominator must be positive")
	}
	if a == 0 || b == 0 {
		return 0, nil
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	d := uint64(den)
	if hi >= d {
		return 0, ErrMonetaryOverflow
	}
	q, rem := bits.Div64(hi, lo, d)
	if rem > 0 {
		if q >= math.MaxInt64 {
			return 0, ErrMonetaryOverflow
		}
		q++
	}
	if q > math.MaxInt64 {
		return 0, ErrMonetaryOverflow
	}
	return int64(q), nil
}

// PaiseToMicroPaise converts integer INR paise into exact wallet micro-paise (1 paisa = 1,000 micro-paise).
func PaiseToMicroPaise(paise int64) (int64, error) {
	if paise < 0 {
		return 0, ErrNegativeAmount
	}
	return SafeMulInt64(paise, MicroPaisePerPaisa)
}

// MicroPaiseToPaiseFloor converts wallet micro-paise to whole INR paise (floor toward zero for positive balances).
func MicroPaiseToPaiseFloor(microPaise int64) int64 {
	return microPaise / MicroPaisePerPaisa
}

// FormatPaiseINR formats integer paise cleanly as two-decimal INR string (e.g. 49900 -> "499.00").
func FormatPaiseINR(paise int64) string {
	sign := ""
	if paise < 0 {
		sign = "-"
		if paise == math.MinInt64 {
			return "-92233720368547758.08"
		}
		paise = -paise
	}
	rupees := paise / PaisePerINR
	remPaise := paise % PaisePerINR
	return fmt.Sprintf("%s%d.%02d", sign, rupees, remPaise)
}

// FormatMicroPaiseINR formats wallet micro-paise as two-decimal INR (floor paisa display) cleanly without floats.
func FormatMicroPaiseINR(microPaise int64) string {
	return FormatPaiseINR(MicroPaiseToPaiseFloor(microPaise))
}

// FXSnapshot records an immutable exchange-rate observation and spread rule used for USD->INR conversion.
type FXSnapshot struct {
	ID                         string     `json:"id"`
	Version                    string     `json:"version,omitempty"`
	SourceCurrency             string     `json:"sourceCurrency"`             // "USD"
	DestinationCurrency        string     `json:"destinationCurrency"`        // "INR"
	BaseRateMicroPaisePerUSD   int64      `json:"baseRateMicroPaisePerUsd"`   // e.g. ₹85.00 = 8,500,000 micro-paise
	SpreadBps                  int64      `json:"spreadBps"`                  // Explicit FX spread/conversion cost in basis points
	EffectiveRateMicroPaiseUSD int64      `json:"effectiveRateMicroPaiseUsd"` // Base rate * (10000 + SpreadBps) / 10000 (ceil)
	RateSource                 string     `json:"rateSource"`                 // e.g. "operator_configured_snapshot", "test_reference_non_live"
	IsLiveQuote                bool       `json:"isLiveQuote"`                // True only if backed by an authoritative live FX feed
	IsEnvOverride              bool       `json:"isEnvOverride"`              // True only when constructed from runtime env override
	Active                     bool       `json:"active"`                     // Eligible for new selection while unexpired
	RoundingMethod             string     `json:"roundingMethod"`             // e.g. "CEIL_MICRO_PAISE"
	ObservedAt                 time.Time  `json:"observedAt"`
	EffectiveAt                time.Time  `json:"effectiveAt"`
	ExpiresAt                  *time.Time `json:"expiresAt,omitempty"`
}

// NewFXSnapshot builds and validates a deterministic USD->INR exchange rate snapshot.
func NewFXSnapshot(id, rateSource string, baseRateMicroPaisePerUSD, spreadBps int64, isLiveQuote bool, observedAt time.Time) (*FXSnapshot, error) {
	cleanSource := strings.TrimSpace(rateSource)
	if baseRateMicroPaisePerUSD <= 0 || spreadBps < 0 || cleanSource == "" {
		return nil, ErrInvalidFXSnapshot
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	} else {
		observedAt = observedAt.UTC()
	}
	effRate, err := SafeMulDivCeilInt64(baseRateMicroPaisePerUSD, BpsDenominator+spreadBps, BpsDenominator)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(id) == "" {
		id = generateID("fx")
	}
	exp := observedAt.Add(DefaultMaxFXAge)
	return &FXSnapshot{
		ID:                         id,
		Version:                    "fx-" + observedAt.Format("20060102T150405Z"),
		SourceCurrency:             CurrencyUSD,
		DestinationCurrency:        CurrencyINR,
		BaseRateMicroPaisePerUSD:   baseRateMicroPaisePerUSD,
		SpreadBps:                  spreadBps,
		EffectiveRateMicroPaiseUSD: effRate,
		RateSource:                 cleanSource,
		IsLiveQuote:                isLiveQuote,
		IsEnvOverride:              false,
		Active:                     true,
		RoundingMethod:             RoundingMethodCeilMicroPaise,
		ObservedAt:                 observedAt,
		EffectiveAt:                observedAt,
		ExpiresAt:                  &exp,
	}, nil
}

// NewEnvOverrideFXSnapshot constructs an observable runtime-override FX snapshot without claiming verified market status.
func NewEnvOverrideFXSnapshot(paisePerUSD, spreadBps int64, rateSource string, isLive bool) (*FXSnapshot, error) {
	microRate, err := PaiseToMicroPaise(paisePerUSD)
	if err != nil {
		return nil, ErrInvalidFXSnapshot
	}
	cleanSource := strings.TrimSpace(rateSource)
	if cleanSource == "" {
		cleanSource = "env_configured_reference_fx"
	}
	if !strings.HasPrefix(cleanSource, "env_override:") {
		cleanSource = "env_override:" + cleanSource
	}
	now := time.Now().UTC()
	snap, err := NewFXSnapshot("", cleanSource, microRate, spreadBps, isLive, now)
	if err != nil {
		return nil, err
	}
	snap.IsEnvOverride = true
	snap.Version = "env-override-" + now.Format("20060102T150405Z")
	return snap, nil
}

// ValidateForUseAt verifies that an FX snapshot is well-formed, active, not future-dated, and unexpired at now.
func (s *FXSnapshot) ValidateForUseAt(now time.Time, maxAge time.Duration) error {
	if s == nil {
		return ErrFXSnapshotRequired
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	if !strings.EqualFold(strings.TrimSpace(s.SourceCurrency), CurrencyUSD) ||
		!strings.EqualFold(strings.TrimSpace(s.DestinationCurrency), CurrencyINR) ||
		s.BaseRateMicroPaisePerUSD <= 0 || s.SpreadBps < 0 || s.EffectiveRateMicroPaiseUSD <= 0 ||
		strings.TrimSpace(s.RateSource) == "" || s.ObservedAt.IsZero() {
		return ErrInvalidFXSnapshot
	}
	expectedEff, err := SafeMulDivCeilInt64(s.BaseRateMicroPaisePerUSD, BpsDenominator+s.SpreadBps, BpsDenominator)
	if err != nil || expectedEff != s.EffectiveRateMicroPaiseUSD {
		return ErrInvalidFXSnapshot
	}
	if !s.Active {
		return ErrFXSnapshotInactive
	}
	if s.ObservedAt.UTC().After(now.Add(DefaultFXMaxClockSkew)) {
		return ErrFXSnapshotFutureDated
	}
	eff := s.EffectiveAt
	if eff.IsZero() {
		eff = s.ObservedAt
	}
	if eff.UTC().After(now) {
		return ErrFXSnapshotFutureDated
	}
	if s.ExpiresAt != nil {
		if !s.ExpiresAt.UTC().After(eff.UTC()) {
			return ErrInvalidFXSnapshot
		}
		if !now.Before(s.ExpiresAt.UTC()) {
			return ErrFXSnapshotExpired
		}
	} else if maxAge > 0 && now.Sub(s.ObservedAt.UTC()) > maxAge {
		return ErrFXSnapshotExpired
	}
	return nil
}

// SelectLatestValidFXSnapshot deterministically picks the newest valid non-env-override active snapshot at now.
func SelectLatestValidFXSnapshot(snaps []FXSnapshot, now time.Time, maxAge time.Duration) (*FXSnapshot, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if maxAge <= 0 {
		maxAge = DefaultMaxFXAge
	}
	var best *FXSnapshot
	var lastRejection error
	for i := range snaps {
		cand := snaps[i]
		if cand.IsEnvOverride {
			continue
		}
		if err := cand.ValidateForUseAt(now, maxAge); err != nil {
			lastRejection = err
			continue
		}
		effCand := cand.EffectiveAt
		if effCand.IsZero() {
			effCand = cand.ObservedAt
		}
		if best == nil {
			cp := cand
			best = &cp
			continue
		}
		effBest := best.EffectiveAt
		if effBest.IsZero() {
			effBest = best.ObservedAt
		}
		if effCand.After(effBest) ||
			(effCand.Equal(effBest) && cand.ObservedAt.After(best.ObservedAt)) ||
			(effCand.Equal(effBest) && cand.ObservedAt.Equal(best.ObservedAt) && cand.ID > best.ID) {
			cp := cand
			best = &cp
		}
	}
	if best == nil {
		if lastRejection != nil {
			return nil, lastRejection
		}
		return nil, ErrFXSnapshotRequired
	}
	return best, nil
}

// NewReferenceFXSnapshot constructs an explicitly labelled non-live FX snapshot from INR paise per USD.
func NewReferenceFXSnapshot(paisePerUSD int64, spreadBps int64, rateSource string) (*FXSnapshot, error) {
	microRate, err := PaiseToMicroPaise(paisePerUSD)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rateSource) == "" {
		rateSource = "explicit_reference_not_live_fx"
	}
	return NewFXSnapshot("", rateSource, microRate, spreadBps, false, time.Now().UTC())
}

// ConvertNanoUSDToMicroPaise converts exact provider nano-USD into wallet micro-paise using CEIL rounding.
func (s *FXSnapshot) ConvertNanoUSDToMicroPaise(nanoUSD int64) (int64, error) {
	if s == nil || s.EffectiveRateMicroPaiseUSD <= 0 {
		return 0, ErrFXSnapshotRequired
	}
	if nanoUSD < 0 {
		return 0, ErrNegativeAmount
	}
	if nanoUSD == 0 {
		return 0, nil
	}
	return SafeMulDivCeilInt64(nanoUSD, s.EffectiveRateMicroPaiseUSD, NanoUSDPerUSD)
}
