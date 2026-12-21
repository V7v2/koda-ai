package billing

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestMoneyIntegerPrecisionAndOverflow(t *testing.T) {
	if _, err := SafeAddInt64(math.MaxInt64, 1); !errors.Is(err, ErrMonetaryOverflow) {
		t.Fatalf("expected ErrMonetaryOverflow on add overflow, got %v", err)
	}
	if _, err := SafeSubInt64(math.MinInt64, 1); !errors.Is(err, ErrMonetaryOverflow) {
		t.Fatalf("expected ErrMonetaryOverflow on sub underflow, got %v", err)
	}
	if _, err := SafeMulInt64(math.MaxInt64/2+1, 3); !errors.Is(err, ErrMonetaryOverflow) {
		t.Fatalf("expected ErrMonetaryOverflow on mul overflow, got %v", err)
	}
	if _, err := SafeMulInt64(-5, 10); !errors.Is(err, ErrNegativeAmount) {
		t.Fatalf("expected ErrNegativeAmount on negative mul, got %v", err)
	}

	// 128-bit intermediate precision test: (10^15 * 8,500,000) / 10^9 would overflow signed 64-bit intermediate!
	res, err := SafeMulDivCeilInt64(1_000_000_000_000_000, 8_500_000, NanoUSDPerUSD)
	if err != nil {
		t.Fatalf("128-bit muldiv failed unexpectedly: %v", err)
	}
	if res != 8_500_000_000_000 {
		t.Fatalf("expected 8500000000000, got %d", res)
	}

	// Ceil vs Floor rounding verification
	ceilVal, err := SafeMulDivCeilInt64(101, 200, 10_000) // 2.02 -> 3
	if err != nil || ceilVal != 3 {
		t.Fatalf("expected ceil=3, got %d (err=%v)", ceilVal, err)
	}
	floorVal, err := SafeMulDivFloorInt64(101, 200, 10_000) // 2.02 -> 2
	if err != nil || floorVal != 2 {
		t.Fatalf("expected floor=2, got %d (err=%v)", floorVal, err)
	}

	if got := FormatPaiseINR(49900); got != "499.00" {
		t.Fatalf("expected 499.00, got %s", got)
	}
	if got := FormatMicroPaiseINR(49900500); got != "499.00" {
		t.Fatalf("expected floor paisa display 499.00, got %s", got)
	}
}

func TestPricingZeroMarkupInvariant(t *testing.T) {
	pe := NewPricingEngine()
	for _, r := range pe.rules {
		if r.MarkupPercent != 0 {
			t.Fatalf("found non-zero markup (%d) on rule %s/%s", r.MarkupPercent, r.Provider, r.Model)
		}
	}

	// Even if a rule enters the map with a legacy non-zero MarkupPercent, GetPricing forces 0% pass-through
	pe.rules["custom/test-model"] = ModelPricing{
		Provider:         "custom",
		Model:            "test-model",
		InputCostPerM:    1_000_000, // $1.00 / 1M
		OutputCostPerM:   2_000_000, // $2.00 / 1M
		MarkupPercent:    25,        // Must be stripped!
		DefaultMaxOutput: 1024,
		Active:           true,
	}
	got := pe.GetPricing("custom", "test-model")
	if got.MarkupPercent != 0 {
		t.Fatalf("expected GetPricing to strip hidden markup, got %d", got.MarkupPercent)
	}

	fx, err := NewReferenceFXSnapshot(8600, 150, "explicit_test_fx") // ₹86.00 base + 1.50% spread -> ₹87.29 = 8,729,000 micro-paise
	if err != nil {
		t.Fatalf("NewReferenceFXSnapshot: %v", err)
	}
	if fx.EffectiveRateMicroPaiseUSD != 8_729_000 {
		t.Fatalf("expected effective rate 8729000, got %d", fx.EffectiveRateMicroPaiseUSD)
	}

	// 1,000,000 input ($1.00) + 500,000 output ($1.00) = $2.00 -> 2 * 8,729,000 = 17,458,000 micro-paise
	charge, nanoUSD, _, err := pe.CalculateUsageChargeWithFX("custom", "test-model", 1_000_000, 500_000, 0, fx)
	if err != nil {
		t.Fatalf("CalculateUsageChargeWithFX: %v", err)
	}
	if nanoUSD != 2_000_000_000 || charge != 17_458_000 {
		t.Fatalf("expected nanoUSD=2000000000 and charge=17458000, got nanoUSD=%d charge=%d", nanoUSD, charge)
	}
}

func TestFeeEngineAllThreeBearerModesAndFailClosedRails(t *testing.T) {
	fe := NewFeeEngine()

	// Unconfigured live rail must return Available=false cleanly with zero invented fees
	unconfQuote, err := fe.CalculateQuote(QuoteRequest{
		UserID:               "user_1",
		Provider:             "razorpay",
		PaymentMethod:        "upi",
		FeeBearerMode:        FeeModeAddedOnTop,
		RequestedAmountPaise: 50000,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("CalculateQuote on unconfigured rail should not error, got %v", err)
	}
	if unconfQuote.Available || unconfQuote.TotalPayablePaise != 0 || unconfQuote.PGFeePaise != 0 {
		t.Fatalf("expected fail-closed unavailable quote with zero invented fees, got %+v", unconfQuote)
	}

	// Register explicit test fee schedule: 2% PG fee (200 bps), 18% GST on PG fee (1800 bps), 1% FX surcharge, ₹5 flat Koda service fee
	err = fe.RegisterRule(FeeRuleSet{
		RuleVersion:        "test-schedule-2026.11-v1",
		Provider:           "testpay",
		PaymentMethod:      "card",
		PGFeeBps:           200,  // 2%
		TaxBps:             1800, // 18% of PG fee
		FXSurchargeBps:     100,  // 1%
		KodaServiceFeeFlat: 500,  // ₹5.00
		MinAmountPaise:     1000, // ₹10.00
		DisclosedLabel:     "Test Card Fee Schedule",
		VerifiedSchedule:   true,
		Active:             true,
	})
	if err != nil {
		t.Fatalf("RegisterRule: %v", err)
	}

	base := int64(100_000) // ₹1,000.00 = 100,000 paise
	// PG fee = 2% of 100,000 = 2,000 paise
	// Tax on PG fee = 18% of 2,000 = 360 paise
	// FX surcharge = 1% of 100,000 = 1,000 paise
	// Koda service fee = 500 paise
	// Total fees = 3,860 paise
	now := time.Now().UTC()

	// Mode 1: ADDED_ON_TOP -> user gets ₹1,000 AI wallet, pays ₹1,038.60
	qTop, err := fe.CalculateQuote(QuoteRequest{
		UserID: "u1", Provider: "testpay", PaymentMethod: "card",
		FeeBearerMode: FeeModeAddedOnTop, RequestedAmountPaise: base,
	}, now)
	if err != nil {
		t.Fatalf("ADDED_ON_TOP quote failed: %v", err)
	}
	if qTop.AIAllocationPaise != 100_000 || qTop.TotalPayablePaise != 103_860 ||
		qTop.PGFeePaise != 2000 || qTop.PGFeeTaxPaise != 360 || qTop.FXConversionCostPaise != 1000 || qTop.KodaServiceFeePaise != 500 || qTop.AbsorbedFeePaise != 0 {
		t.Fatalf("ADDED_ON_TOP breakdown mismatch: %+v", qTop)
	}

	// Mode 2: DEDUCTED_FROM_GROSS -> user pays ₹1,000.00, receives ₹961.40 in AI wallet
	qDed, err := fe.CalculateQuote(QuoteRequest{
		UserID: "u1", Provider: "testpay", PaymentMethod: "card",
		FeeBearerMode: FeeModeDeductedFromGross, RequestedAmountPaise: base,
	}, now)
	if err != nil {
		t.Fatalf("DEDUCTED_FROM_GROSS quote failed: %v", err)
	}
	if qDed.TotalPayablePaise != 100_000 || qDed.AIAllocationPaise != 96_140 || qDed.AIAllocationMicroPaise != 96_140_000 {
		t.Fatalf("DEDUCTED_FROM_GROSS breakdown mismatch: %+v", qDed)
	}

	// Mode 3: ABSORBED_BY_KODA -> user pays ₹1,000, receives ₹1,000 in AI wallet, Koda absorbs disclosed PG+Tax+FX = 3,360 paise, Koda service fee = 0
	qAbs, err := fe.CalculateQuote(QuoteRequest{
		UserID: "u1", Provider: "testpay", PaymentMethod: "card",
		FeeBearerMode: FeeModeAbsorbedByKoda, RequestedAmountPaise: base,
	}, now)
	if err != nil {
		t.Fatalf("ABSORBED_BY_KODA quote failed: %v", err)
	}
	if qAbs.TotalPayablePaise != 100_000 || qAbs.AIAllocationPaise != 100_000 || qAbs.AbsorbedFeePaise != 3360 || qAbs.PGFeePaise != 2000 || qAbs.PGFeeTaxPaise != 360 || qAbs.FXConversionCostPaise != 1000 || qAbs.KodaServiceFeePaise != 0 {
		t.Fatalf("ABSORBED_BY_KODA breakdown mismatch: %+v", qAbs)
	}

	// Requested below fee sum in DEDUCTED_FROM_GROSS must fail cleanly
	_, err = fe.CalculateQuote(QuoteRequest{
		UserID: "u1", Provider: "testpay", PaymentMethod: "card",
		FeeBearerMode: FeeModeDeductedFromGross, RequestedAmountPaise: 500, // Below ₹10 min
	}, now)
	if err == nil {
		t.Fatalf("expected error below min amount")
	}
}

func TestGoodwillVsReversalVsRefundAndDisputeLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	userID := "user_refund_dispute"

	// Seed a real succeeded payment order for ₹499.00 (49,900 paise -> 49,900,000 micro-paise)
	if _, err := repo.CreatePayment(ctx, Payment{
		ID:                    "pay_ord_1",
		UserID:                userID,
		Gateway:               "simulated",
		ProviderOrderID:       "sim_ord_1",
		ProviderPaymentID:     "sim_pay_1",
		AmountMinor:           50_900, // Includes ₹10 total fee added on top
		AIAllocationPaise:     49_900,
		PGFeePaise:            800,
		PGFeeTaxPaise:         144,
		FXConversionCostPaise: 56,
		Currency:              "INR",
		CreditsGranted:        49_900_000,
		Status:                PaymentStatusSucceeded,
	}); err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if _, err := repo.TopUpWallet(ctx, userID, 49_900_000, "top_pay_ord_1", "Top-up Rs 499", nil); err != nil {
		t.Fatalf("TopUpWallet: %v", err)
	}

	// 1. Grant goodwill credit -> separate from payment refund
	gwTx, err := repo.GrantGoodwillCredit(ctx, userID, 1_000_000, "gw_promo_1", "Service outage goodwill")
	if err != nil {
		t.Fatalf("GrantGoodwillCredit: %v", err)
	}
	if gwTx.TransactionType != TxGoodwillCredit {
		t.Fatalf("expected GOODWILL_CREDIT tx, got %s", gwTx.TransactionType)
	}

	// 2. Partial spend of ₹400.00 (40,000,000 micro-paise), leaving 10,900,000 micro-paise (₹109.00)
	resTx, err := repo.ReserveCredits(ctx, userID, 40_000_000, "res_spend_1", "AI run")
	if err != nil {
		t.Fatalf("ReserveCredits: %v", err)
	}
	if _, err := repo.SettleReservation(ctx, userID, resTx.ID, 40_000_000, "cap_spend_1", "Settled AI run"); err != nil {
		t.Fatalf("SettleReservation: %v", err)
	}

	// 3. Reversal of more than available balance fails cleanly without going negative
	if _, err := repo.ReverseWalletCredit(ctx, userID, 20_000_000, "gw_promo_1", "rev_excess", "Too large"); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected ErrInsufficientBalance on excessive reversal, got %v", err)
	}

	// 4. Full payment refund after partial AI spend: claws back remaining ₹109.00 (10,900,000) without negative balance, and freezes wallet due to shortfall!
	pAfterRfd, rfdTx, err := repo.RecordPaymentRefund(ctx, "pay_ord_1", "rfd_ref_1", 50_900, "Customer refund after usage")
	if err != nil {
		t.Fatalf("RecordPaymentRefund: %v", err)
	}
	if pAfterRfd.Status != PaymentStatusRefunded {
		t.Fatalf("expected REFUNDED payment status, got %s", pAfterRfd.Status)
	}
	if rfdTx == nil || rfdTx.TransactionType != TxRefund || rfdTx.BalanceAfter != 0 {
		t.Fatalf("expected REFUND tx bringing balance to 0, got %+v", rfdTx)
	}

	// Idempotent refund retry must not alter wallet again or error
	pReplay, replayTx, err := repo.RecordPaymentRefund(ctx, "pay_ord_1", "rfd_ref_1", 50_900, "Retry")
	if err != nil || pReplay.Status != PaymentStatusRefunded || replayTx != nil {
		t.Fatalf("expected idempotent refund replay, got p=%+v tx=%+v err=%v", pReplay, replayTx, err)
	}

	w, _ := repo.GetWallet(ctx, userID)
	if w.Balance != 0 || !w.DisputeFrozen {
		t.Fatalf("expected 0 balance (never negative) and DisputeFrozen=true on refund shortfall, got balance=%d frozen=%v", w.Balance, w.DisputeFrozen)
	}

	// Frozen wallet must reject new reservations even if credited before manual unfreeze
	if _, err := repo.ReserveCredits(ctx, userID, 100, "res_frozen", "Should block"); !errors.Is(err, ErrWalletDisputeFrozen) {
		t.Fatalf("expected ErrWalletDisputeFrozen on frozen wallet reserve, got %v", err)
	}

	// 5. Verify dispute chargeback on a fresh order sets DISPUTED and freezes wallet
	_, _ = repo.CreatePayment(ctx, Payment{
		ID: "pay_disp_1", UserID: "user_disp", Gateway: "simulated", ProviderOrderID: "sim_disp_1",
		AmountMinor: 10000, AIAllocationPaise: 10000, Currency: "INR", CreditsGranted: 10_000_000, Status: PaymentStatusSucceeded,
	})
	_, _ = repo.TopUpWallet(ctx, "user_disp", 10_000_000, "top_disp_1", "Seed", nil)
	pDisp, err := repo.RecordPaymentDispute(ctx, "pay_disp_1", "disp_1", "Chargeback opened")
	if err != nil || pDisp.Status != PaymentStatusDisputed {
		t.Fatalf("expected DISPUTED status, got %+v err=%v", pDisp, err)
	}
	wDisp, _ := repo.GetWallet(ctx, "user_disp")
	if !wDisp.DisputeFrozen {
		t.Fatalf("expected user_disp wallet to be DisputeFrozen after dispute")
	}

	// 6. Ledger entries list cleanly
	entries, err := repo.ListLedgerEntries(ctx, userID, 50)
	if err != nil || len(entries) < 4 {
		t.Fatalf("expected >=4 immutable ledger entries, got %d (err=%v)", len(entries), err)
	}
}
