package billing

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFXSnapshotValidationAndDeterministicSelection(t *testing.T) {
	now := time.Now().UTC()
	expFuture := now.Add(2 * time.Hour)
	expPast := now.Add(-1 * time.Hour)

	expiredSnap, _ := NewFXSnapshot("fx_exp", "hist_feed", 8400_000, 0, true, now.Add(-48*time.Hour))
	expiredSnap.ExpiresAt = &expPast

	futureSnap, _ := NewFXSnapshot("fx_fut", "scheduled_feed", 8900_000, 0, true, now)
	futureSnap.EffectiveAt = now.Add(30 * time.Minute)
	futureExp := now.Add(4 * time.Hour)
	futureSnap.ExpiresAt = &futureExp

	inactiveSnap, _ := NewFXSnapshot("fx_inact", "disabled_feed", 8450_000, 0, true, now.Add(-10*time.Minute))
	inactiveSnap.Active = false

	envSnap, _ := NewEnvOverrideFXSnapshot(9100, 50, "ops_env", false)

	validOlder, _ := NewFXSnapshot("fx_ok_1", "rbi_ref", 8500_000, 0, true, now.Add(-2*time.Hour))
	validOlder.EffectiveAt = now.Add(-2 * time.Hour)
	validOlder.ExpiresAt = &expFuture

	validNewer, _ := NewFXSnapshot("fx_ok_2", "rbi_ref", 8650_000, 100, true, now.Add(-5*time.Minute))
	validNewer.EffectiveAt = now.Add(-5 * time.Minute)
	validNewer.ExpiresAt = &expFuture

	// Selection must ignore expired, future-dated, inactive, and env-override snapshots, selecting fx_ok_2
	selected, err := SelectLatestValidFXSnapshot([]FXSnapshot{
		*expiredSnap, *futureSnap, *inactiveSnap, *envSnap, *validOlder, *validNewer,
	}, now, DefaultMaxFXAge)
	if err != nil {
		t.Fatalf("SelectLatestValidFXSnapshot failed: %v", err)
	}
	if selected.ID != "fx_ok_2" || selected.EffectiveRateMicroPaiseUSD != validNewer.EffectiveRateMicroPaiseUSD {
		t.Fatalf("expected fx_ok_2 selected, got %+v", selected)
	}

	// Only expired -> fails closed with ErrFXSnapshotExpired
	if _, err := SelectLatestValidFXSnapshot([]FXSnapshot{*expiredSnap}, now, DefaultMaxFXAge); !errors.Is(err, ErrFXSnapshotExpired) {
		t.Fatalf("expected ErrFXSnapshotExpired, got %v", err)
	}
	// Only future-dated -> fails closed with ErrFXSnapshotFutureDated
	if _, err := SelectLatestValidFXSnapshot([]FXSnapshot{*futureSnap}, now, DefaultMaxFXAge); !errors.Is(err, ErrFXSnapshotFutureDated) {
		t.Fatalf("expected ErrFXSnapshotFutureDated, got %v", err)
	}
	// Only env-override / empty -> fails closed with ErrFXSnapshotRequired
	if _, err := SelectLatestValidFXSnapshot([]FXSnapshot{*envSnap}, now, DefaultMaxFXAge); !errors.Is(err, ErrFXSnapshotRequired) {
		t.Fatalf("expected ErrFXSnapshotRequired when only env override is present, got %v", err)
	}

	// Tampered effective rate mismatch fails validation
	badRate := *validNewer
	badRate.EffectiveRateMicroPaiseUSD = 999
	if err := badRate.ValidateForUseAt(now, DefaultMaxFXAge); !errors.Is(err, ErrInvalidFXSnapshot) {
		t.Fatalf("expected ErrInvalidFXSnapshot for corrupted effective rate, got %v", err)
	}

	// PricingEngine rejects expired snapshot dynamically after it expires
	pe := NewPricingEngineWithFX(expiredSnap)
	if _, err := pe.ActiveFXSnapshotAt(now); !errors.Is(err, ErrFXSnapshotExpired) {
		t.Fatalf("expected ActiveFXSnapshotAt to reject expired snapshot, got %v", err)
	}
	if _, err := pe.CalculateMaxReservationStrict("gemini", "gemini-2.0-flash", 500, nil); !errors.Is(err, ErrFXSnapshotExpired) {
		t.Fatalf("expected CalculateMaxReservationStrict to fail closed on expired FX, got %v", err)
	}
}

func TestFeeEngineVersioningValidationAndQuotePinning(t *testing.T) {
	fe := NewFeeEngine()
	now := time.Now().UTC()

	// Invalid fee rules must be rejected
	invalidCases := []FeeRuleSet{
		{RuleVersion: "bad_bps", Provider: "mockgw", PGFeeBps: 10001, Active: true},
		{RuleVersion: "bad_neg", Provider: "mockgw", PGFeeBps: -1, Active: true},
		{RuleVersion: "bad_bounds", Provider: "mockgw", MinAmountPaise: 5000, MaxAmountPaise: 1000, Active: true},
		{RuleVersion: "bad_exp", Provider: "mockgw", Active: true, EffectiveFrom: now, ExpiresAt: func() *time.Time { t := now.Add(-time.Minute); return &t }()},
	}
	for _, tc := range invalidCases {
		if err := fe.RegisterRule(tc); err == nil {
			t.Fatalf("expected RegisterRule to reject invalid rule %s", tc.RuleVersion)
		}
	}

	// Register v1 (past), v2 (newer past), v3 (future), and v0 (expired) for same rail
	pastExp := now.Add(-1 * time.Hour)
	_ = fe.RegisterRule(FeeRuleSet{
		RuleVersion: "v0_expired", Provider: "mockgw", PaymentMethod: "upi",
		PGFeeBps: 50, Active: true, EffectiveFrom: now.Add(-24 * time.Hour), ExpiresAt: &pastExp,
	})
	_ = fe.RegisterRule(FeeRuleSet{
		RuleVersion: "v1_old", Provider: "mockgw", PaymentMethod: "upi",
		PGFeeBps: 100, Active: true, EffectiveFrom: now.Add(-2 * time.Hour),
	})
	_ = fe.RegisterRule(FeeRuleSet{
		RuleVersion: "v2_current", Provider: "mockgw", PaymentMethod: "upi",
		PGFeeBps: 200, Active: true, EffectiveFrom: now.Add(-10 * time.Minute),
	})
	_ = fe.RegisterRule(FeeRuleSet{
		RuleVersion: "v3_future", Provider: "mockgw", PaymentMethod: "upi",
		PGFeeBps: 300, Active: true, EffectiveFrom: now.Add(1 * time.Hour),
	})

	// Must deterministically pick v2_current (not v1_old and not v3_future)
	active, ok := fe.GetRuleAt("mockgw", "upi", now)
	if !ok || active.RuleVersion != "v2_current" {
		t.Fatalf("expected v2_current active rule, got ok=%v rule=%+v", ok, active)
	}
	// Historical lookup remains intact
	if hist, ok := fe.GetRuleByVersion("v1_old"); !ok || hist.PGFeeBps != 100 {
		t.Fatalf("expected historical rule v1_old preserved, got ok=%v rule=%+v", ok, hist)
	}

	// Quote calculation rejects expired FXSnapshot when supplied
	expiredFX, _ := NewFXSnapshot("fx_q_exp", "feed", 8500_000, 0, true, now.Add(-48*time.Hour))
	expPast := now.Add(-1 * time.Minute)
	expiredFX.ExpiresAt = &expPast
	if _, err := fe.CalculateQuote(QuoteRequest{
		UserID: "u1", Provider: "mockgw", PaymentMethod: "upi",
		FeeBearerMode: FeeModeAddedOnTop, RequestedAmountPaise: 10000,
		FXSnapshot: expiredFX,
	}, now); !errors.Is(err, ErrFXSnapshotExpired) {
		t.Fatalf("expected CalculateQuote to reject expired FX snapshot, got %v", err)
	}

	// MemoryRepository SaveFeeRule validation check
	mem := NewMemoryRepository()
	if err := mem.SaveFeeRule(context.Background(), FeeRuleSet{RuleVersion: "bad", Provider: "x", KodaServiceFeeBps: 15000, Active: true}); err == nil {
		t.Fatalf("expected MemoryRepository SaveFeeRule to reject invalid bps")
	}
}
