package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"kodadev.in/koda/internal/billing"
)

func TestPaymentEngine_QuoteBoundFlow_FeeBearerModesAndLedgerReconciliation(t *testing.T) {
	ctx := context.Background()
	repo := billing.NewMemoryRepository()
	walletSvc := billing.NewWalletService(repo, nil)
	engine := NewPaymentEngine(repo, walletSvc, true)

	// Register an explicit test fee schedule with PG fee + GST + Koda service fee on a separate test provider
	err := walletSvc.FeeEngine().RegisterRule(billing.FeeRuleSet{
		RuleVersion:       "test-pg-gst-v1",
		Provider:          "mockpay",
		PaymentMethod:     "upi",
		PGFeeBps:          200,  // 2%
		TaxBps:            1800, // 18% GST on PG fee
		KodaServiceFeeBps: 100,  // 1%
		MinAmountPaise:    100,
		DisclosedLabel:    "MockPay UPI Test Schedule",
		IsTestSchedule:    true,
		Active:            true,
	})
	if err != nil {
		t.Fatalf("RegisterRule: %v", err)
	}
	engine.RegisterProvider(&mockAvailableProvider{name: "mockpay"})

	// 1. Create Quote with ADDED_ON_TOP for ₹500.00 (50,000 paise)
	// PG fee = 1000 paise, GST = 180 paise, Koda service fee = 500 paise -> Total payable = 51,680 paise
	quote, err := engine.CreateQuote(ctx, billing.QuoteRequest{
		UserID:               "user_quote_1",
		Provider:             "mockpay",
		PaymentMethod:        "upi",
		FeeBearerMode:        billing.FeeModeAddedOnTop,
		RequestedAmountPaise: 50_000,
	})
	if err != nil {
		t.Fatalf("CreateQuote: %v", err)
	}
	if !quote.Available || quote.AIAllocationPaise != 50_000 || quote.TotalPayablePaise != 51_680 {
		t.Fatalf("unexpected ADDED_ON_TOP quote: %+v", quote)
	}

	// 2. Cross-user quote consumption must be forbidden
	if _, _, _, err := engine.CreatePaymentOrderFromQuote(ctx, "user_attacker", quote.ID); !errors.Is(err, billing.ErrQuoteForbidden) {
		t.Fatalf("expected ErrQuoteForbidden for cross-user quote consume, got %v", err)
	}

	// 3. Legitimate user creates order strictly bound to quote
	order, _, boundQuote, err := engine.CreatePaymentOrderFromQuote(ctx, "user_quote_1", quote.ID)
	if err != nil {
		t.Fatalf("CreatePaymentOrderFromQuote: %v", err)
	}
	if boundQuote.ID != quote.ID || order.AmountMinor != 51_680 || order.AIAllocationPaise != 50_000 || order.CreditsGranted != 50_000_000 {
		t.Fatalf("order did not inherit exact immutable quote breakdown: order=%+v", order)
	}

	// 4. Reusing consumed quote must fail
	if _, _, _, err := engine.CreatePaymentOrderFromQuote(ctx, "user_quote_1", quote.ID); !errors.Is(err, billing.ErrQuoteAlreadyConsumed) {
		t.Fatalf("expected ErrQuoteAlreadyConsumed, got %v", err)
	}

	// 5. Settle verified payment and inspect multi-bucket accounting ledger entries
	settledOrder, topTx, err := engine.ProcessVerifiedPayment(ctx, "mockpay", order.ProviderOrderID, "mock_pay_123", order.AmountMinor, order.Currency, nil)
	if err != nil {
		t.Fatalf("ProcessVerifiedPayment: %v", err)
	}
	if settledOrder.Status != billing.PaymentStatusSucceeded || topTx.Amount != 50_000_000 {
		t.Fatalf("expected AI allocation credit 50000000 micro-paise, got tx=%+v", topTx)
	}

	wallet, _ := walletSvc.GetWallet(ctx, "user_quote_1")
	if wallet.Balance != 50_000_000 {
		t.Fatalf("expected wallet balance 50000000 micro-paise, got %d", wallet.Balance)
	}

	entries, err := repo.ListLedgerEntries(ctx, "user_quote_1", 50)
	if err != nil {
		t.Fatalf("ListLedgerEntries: %v", err)
	}
	seenEvents := make(map[billing.LedgerEventType]int64)
	seenBuckets := make(map[string]int64)
	for _, e := range entries {
		seenEvents[e.EventType] += e.Amount
		seenBuckets[e.AccountBucket] += e.Amount
	}
	if seenEvents[billing.LedgerTopUpReceived] != 51_680 {
		t.Errorf("expected TOPUP_RECEIVED 51680 paise, got %d", seenEvents[billing.LedgerTopUpReceived])
	}
	if seenBuckets["PG_FEE_EXPENSE"] != 1_000 {
		t.Errorf("expected PG_FEE_EXPENSE 1000 paise, got %d", seenBuckets["PG_FEE_EXPENSE"])
	}
	if seenBuckets["PG_FEE_TAX"] != 180 {
		t.Errorf("expected PG_FEE_TAX 180 paise, got %d", seenBuckets["PG_FEE_TAX"])
	}
	if seenBuckets["KODA_SERVICE_FEE_REVENUE"] != 500 {
		t.Errorf("expected KODA_SERVICE_FEE_REVENUE 500 paise, got %d", seenBuckets["KODA_SERVICE_FEE_REVENUE"])
	}
	if seenEvents[billing.LedgerWalletCredited] != 50_000_000 {
		t.Errorf("expected WALLET_CREDITED 50000000 micro-paise, got %d", seenEvents[billing.LedgerWalletCredited])
	}
}

func TestPaymentEngine_QuoteExpiryAndUnavailableRail(t *testing.T) {
	ctx := context.Background()
	repo := billing.NewMemoryRepository()
	walletSvc := billing.NewWalletService(repo, nil)
	engine := NewPaymentEngine(repo, walletSvc, true)

	// Unconfigured provider creates an unavailable quote and rejects order creation
	unavailQuote, err := engine.CreateQuote(ctx, billing.QuoteRequest{
		UserID:               "user_exp",
		Provider:             "razorpay",
		RequestedAmountPaise: 49900,
	})
	if err != nil {
		t.Fatalf("CreateQuote unavail: %v", err)
	}
	if unavailQuote.Available {
		t.Fatalf("expected unconfigured razorpay quote to have Available=false")
	}
	if _, _, _, err := engine.CreatePaymentOrderFromQuote(ctx, "user_exp", unavailQuote.ID); !errors.Is(err, billing.ErrQuoteUnavailable) {
		t.Fatalf("expected ErrQuoteUnavailable, got %v", err)
	}

	// Expired quote must be rejected
	expiredQuote := &billing.CheckoutQuote{
		ID:                    "quote_expired_test",
		UserID:                "user_exp",
		Provider:              "simulated",
		PaymentMethod:         "simulated_test",
		FeeBearerMode:         billing.FeeModeDeductedFromGross,
		RequestedAmountPaise:  9900,
		AIAllocationPaise:     9900,
		AIAllocationMicroPaise: 9_900_000,
		TotalPayablePaise:     9900,
		Currency:              "INR",
		FeeRuleVersion:        "sim-test-2026.11-v1",
		CalculationVersion:    billing.FeeEngineCalculationVersion,
		IsTestSchedule:        true,
		Available:             true,
		CreatedAt:             time.Now().UTC().Add(-2 * time.Hour),
		ExpiresAt:             time.Now().UTC().Add(-1 * time.Hour),
	}
	if err := repo.SaveCheckoutQuote(ctx, expiredQuote); err != nil {
		t.Fatalf("SaveCheckoutQuote: %v", err)
	}
	if _, _, _, err := engine.CreatePaymentOrderFromQuote(ctx, "user_exp", expiredQuote.ID); !errors.Is(err, billing.ErrQuoteExpired) {
		t.Fatalf("expected ErrQuoteExpired for expired quote, got %v", err)
	}
}

type mockAvailableProvider struct {
	name string
}

func (m *mockAvailableProvider) Name() string      { return m.name }
func (m *mockAvailableProvider) IsAvailable() bool { return true }
func (m *mockAvailableProvider) CreateOrder(ctx context.Context, req ProviderOrderRequest) (*ProviderOrderResponse, error) {
	return &ProviderOrderResponse{
		ProviderName:    m.name,
		ProviderOrderID: m.name + "_ord_" + req.InternalOrderID,
		AmountMinor:     req.AmountMinor,
		Currency:        req.Currency,
	}, nil
}

type mockWebhookVerifier struct {
	name   string
	secret string
}

func (m *mockWebhookVerifier) Name() string       { return m.name }
func (m *mockWebhookVerifier) IsConfigured() bool { return m.secret != "" }
func (m *mockWebhookVerifier) VerifyWebhook(payload []byte, signature string) (*WebhookEvent, error) {
	if m.secret == "" {
		return nil, ErrGatewayUnconfigured
	}
	mac := hmac.New(sha256.New, []byte(m.secret))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return nil, ErrInvalidSignature
	}
	var ev WebhookEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return nil, err
	}
	ev.Status = billing.PaymentStatusCaptured
	return &ev, nil
}

func TestPaymentEngine_GenericWebhookAdapterVerificationAndSingleCredit(t *testing.T) {
	ctx := context.Background()
	repo := billing.NewMemoryRepository()
	walletSvc := billing.NewWalletService(repo, nil)
	engine := NewPaymentEngine(repo, walletSvc, false) // production: simulation off

	if engine.HasAvailableLiveProvider("adapterx") {
		t.Fatalf("expected unconfigured live provider to report false")
	}

	_ = walletSvc.FeeEngine().RegisterRule(billing.FeeRuleSet{
		RuleVersion:    "adapterx-v1",
		Provider:       "adapterx",
		PaymentMethod:  "upi",
		PGFeeBps:       100,
		MinAmountPaise: 100,
		DisclosedLabel: "AdapterX UPI 1%",
		Active:         true,
	})
	engine.RegisterProvider(&mockAvailableProvider{name: "adapterx"})
	engine.RegisterWebhookVerifier(&mockWebhookVerifier{name: "adapterx", secret: "adapterx_wh_secret"})
	if !engine.HasAvailableLiveProvider("adapterx") {
		t.Fatalf("expected registered adapterx live provider to be available")
	}

	quote, err := engine.CreateQuote(ctx, billing.QuoteRequest{
		UserID:               "user_native_1",
		Provider:             "adapterx",
		PaymentMethod:        "upi",
		FeeBearerMode:        billing.FeeModeAddedOnTop,
		RequestedAmountPaise: 20_000,
	})
	if err != nil {
		t.Fatalf("CreateQuote: %v", err)
	}
	order, _, _, err := engine.CreatePaymentOrderFromQuote(ctx, "user_native_1", quote.ID)
	if err != nil {
		t.Fatalf("CreatePaymentOrderFromQuote: %v", err)
	}

	rawBody, _ := json.Marshal(map[string]any{
		"event":     "payment.captured",
		"orderId":   order.ProviderOrderID,
		"paymentId": "adx_pay_001",
		"amountMinor": order.AmountMinor,
		"currency":  order.Currency,
	})
	mac := hmac.New(sha256.New, []byte("adapterx_wh_secret"))
	mac.Write(rawBody)
	sig := hex.EncodeToString(mac.Sum(nil))

	// Invalid signature must fail closed
	if _, _, err := engine.VerifyAndProcessWebhook(ctx, "adapterx", rawBody, "bad_sig"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Valid webhook credits wallet exactly once even across duplicate delivery
	pay1, tx1, err := engine.VerifyAndProcessWebhook(ctx, "adapterx", rawBody, sig)
	if err != nil || tx1 == nil || pay1.Status != billing.PaymentStatusSucceeded {
		t.Fatalf("first webhook failed: pay=%+v tx=%+v err=%v", pay1, tx1, err)
	}
	pay2, tx2, err := engine.VerifyAndProcessWebhook(ctx, "adapterx", rawBody, sig)
	if err != nil || tx2 != nil || pay2.Status != billing.PaymentStatusSucceeded {
		t.Fatalf("expected idempotent replay without second credit: pay=%+v tx=%+v err=%v", pay2, tx2, err)
	}
	w, _ := walletSvc.GetWallet(ctx, "user_native_1")
	if w.Balance != 20_000_000 {
		t.Fatalf("expected single credit of 20000000 micro-paise, got %d", w.Balance)
	}
}
