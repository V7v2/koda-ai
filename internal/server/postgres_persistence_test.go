package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/payment"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func createIsolatedServerPostgresDB(t *testing.T) string {
	t.Helper()
	baseURL := strings.TrimSpace(os.Getenv("KODA_TEST_POSTGRES_URL"))
	if baseURL == "" {
		t.Skip("KODA_TEST_POSTGRES_URL not set; skipping PostgreSQL server persistence test")
	}

	adminDB, err := sql.Open("postgres", baseURL)
	if err != nil {
		t.Fatalf("open base postgres: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping base postgres: %v", err)
	}

	rb := make([]byte, 4)
	_, _ = rand.Read(rb)
	dbName := fmt.Sprintf("koda_srv_test_%s", hex.EncodeToString(rb))
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create isolated test DB %s: %v", dbName, err)
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
		t.Fatalf("parse KODA_TEST_POSTGRES_URL: %v", err)
	}
	u.Path = "/" + dbName
	isoURL := u.String()

	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		_, _ = adminDB.ExecContext(dropCtx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
	})
	return isoURL
}

func TestPG_FullServerRestartPersistenceAndCrossAccountIsolation(t *testing.T) {
	dbURL := createIsolatedServerPostgresDB(t)
	tmpDir := t.TempDir()

	// Helper to boot an independent Server instance backed by the same PostgreSQL DB & local store dir
	bootServer := func() (*Server, *store.Store, *provider.Registry) {
		st, err := store.Open(tmpDir)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		cfg := config.Config{
			Host:                    "127.0.0.1",
			Port:                    18430,
			DataDir:                 tmpDir,
			DatabaseURL:             dbURL,
			AllowedHosts:            []string{"127.0.0.1", "example.com"},
			Environment:             "staging",
			EnableSimulatedPayments: true,
			OperatorToken:           "pg_op_token_restart",
			FXRatePaisePerUSD:       8500,
			FXSource:                "pg_restart_test_fx",
		}
		provReg := provider.NewRegistry(cfg, nil)
		provReg.RegisterAdapter("gemini", &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Gemini PG Test",
				AuthConfigured: true,
				Models:         []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
			},
			models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("persisted response chunk")
				if req.OnUsage != nil {
					req.OnUsage(provider.TokenUsage{
						InputTokens:  1000,
						OutputTokens: 500,
						TotalTokens:  1500,
						Reconciled:   false,
					})
				}
				return false, nil
			},
		})
		srv, err := New(cfg, st, provReg, nil, nil)
		if err != nil {
			_ = st.Close()
			t.Fatalf("server.New with PostgreSQL: %v", err)
		}
		return srv, st, provReg
	}

	// ==================== INSTANCE 1 (PRE-RESTART) ====================
	srv1, st1, _ := bootServer()
	aliceSess := "sess_pg_alice_1"
	bobSess := "sess_pg_bob_1"
	createTestUserSession(t, st1, "user_pg_alice", aliceSess)
	createTestUserSession(t, st1, "user_pg_bob", bobSess)

	// Persist a custom fee_rule in PostgreSQL so we prove fee_rules survive restart
	if err := srv1.BillingRepo().SaveFeeRule(context.Background(), billing.FeeRuleSet{
		RuleVersion:    "pg-restart-rule-v1",
		Provider:       "mockgw",
		PaymentMethod:  "card",
		PGFeeBps:       150,
		TaxBps:         1800,
		MinAmountPaise: 100,
		DisclosedLabel: "MockGW Persisted Rule",
		IsTestSchedule: true,
		Active:         true,
	}); err != nil {
		t.Fatalf("SaveFeeRule: %v", err)
	}

	// 1. Create wallet & create/consume simulated quote -> order -> complete payment (₹250.00)
	qBody, _ := json.Marshal(map[string]any{"requestedAmountPaise": 25000, "provider": "simulated", "feeBearerMode": "ADDED_ON_TOP"})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18430/api/v1/payments/quotes", bytes.NewReader(qBody))
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create quote failed (%d): %s", rec.Code, rec.Body.String())
	}
	var qResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &qResp)
	quoteID := qResp["quoteId"].(string)

	ordBody, _ := json.Marshal(map[string]any{"quoteId": quoteID})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18430/api/v1/payments/orders", bytes.NewReader(ordBody))
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec = httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create order failed (%d): %s", rec.Code, rec.Body.String())
	}
	var oResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &oResp)
	orderID := oResp["order"].(map[string]any)["id"].(string)

	simBody, _ := json.Marshal(map[string]any{"orderId": orderID, "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18430/api/v1/payments/simulate/complete", bytes.NewReader(simBody))
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec = httptest.NewRecorder()
	srv1.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("simulate complete failed (%d): %s", rec.Code, rec.Body.String())
	}

	// 2. Run a paid AI chat turn (reserves + settles + records AI usage & ledger entry in PostgreSQL)
	conv, err := st1.CreateConversationForUser("user_pg_alice", "proj_genesis01", "PG Persist Chat", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("CreateConversationForUser: %v", err)
	}
	chatReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18430/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"hello pg restart"}`, conv.ID)))
	chatReq.Host = "127.0.0.1:18430"
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("X-Koda-Session-Token", aliceSess)
	chatRec := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("chat turn pre-restart failed (%d): %s", chatRec.Code, chatRec.Body.String())
	}

	walPre, err := srv1.WalletService().GetWallet(context.Background(), "user_pg_alice")
	if err != nil {
		t.Fatalf("GetWallet pre-restart: %v", err)
	}
	// Expected usage charge for 1000 input + 500 output Gemini Flash at ₹85/USD:
	// 1000*$0.10/M + 500*$0.40/M = 100,000 + 200,000 = 300,000 nanoUSD * 8,500,000 / 1e9 = 2,550 micro-paise!
	expectedPostBal := int64(25_000_000 - 2550)
	if walPre.Balance != expectedPostBal || walPre.ReservedBalance != 0 {
		t.Fatalf("unexpected pre-restart balance: got bal=%d res=%d, want bal=%d res=0", walPre.Balance, walPre.ReservedBalance, expectedPostBal)
	}

	// Shut down Server #1 completely (closes DB pool & store lock!)
	_ = srv1.Close()
	_ = st1.Close()

	// ==================== INSTANCE 2 (POST-RESTART GENUINE DB RECOVERY) ====================
	srv2, st2, _ := bootServer()
	defer func() {
		_ = srv2.Close()
		_ = st2.Close()
	}()

	// 1. Verify persisted fee rule hydrated into srv2's FeeEngine automatically!
	hydratedRule, ok := srv2.WalletService().FeeEngine().GetRule("mockgw", "card")
	if !ok || hydratedRule.RuleVersion != "pg-restart-rule-v1" || hydratedRule.PGFeeBps != 150 {
		t.Fatalf("fee_rule did not hydrate across restart: ok=%v rule=%+v", ok, hydratedRule)
	}

	// 2. Verify wallet survived restart
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/wallet/summary", nil)
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wallet summary post-restart failed (%d): %s", rec.Code, rec.Body.String())
	}
	var sumResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &sumResp)
	walMap := sumResp["wallet"].(map[string]any)
	if int64(walMap["balance"].(float64)) != expectedPostBal {
		t.Fatalf("wallet balance did not survive restart: got %v, want %d", walMap["balance"], expectedPostBal)
	}

	// 3. Verify ledger entries & transactions & AI usage survived restart
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/wallet/ledger", nil)
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	var ledResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ledResp)
	entries, _ := ledResp["entries"].([]any)
	if len(entries) < 4 {
		t.Fatalf("expected >=4 persisted ledger entries (TOPUP_RECEIVED, WALLET_CREDITED, WALLET_RESERVED, USAGE_CONSUMED), got %d", len(entries))
	}

	usages, err := srv2.BillingRepo().ListAIUsage(context.Background(), "user_pg_alice", 10)
	if err != nil || len(usages) != 1 || usages[0].ProviderCostNanoUSD != 300_000 || usages[0].UsageCostMicroPaise != 2550 || usages[0].KodaMarkupMicroPaise != 0 {
		t.Fatalf("AI usage pass-through record did not survive restart intact: %+v err=%v", usages, err)
	}

	// 4. Verify consumed quote CANNOT be reused after restart
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18430/api/v1/payments/orders", bytes.NewReader(ordBody))
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", aliceSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 QUOTE_ALREADY_CONSUMED after restart, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Verify Bob (cross-account) cannot inspect Alice's quote, order, ledger, or wallet!
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/payments/quotes/"+quoteID, nil)
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", bobSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Bob reading Alice quote post-restart, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/payments/orders/"+orderID, nil)
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", bobSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Bob reading Alice order post-restart, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/wallet/ledger", nil)
	req.Host = "127.0.0.1:18430"
	req.Header.Set("X-Koda-Session-Token", bobSess)
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	var bobLed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &bobLed)
	bobEntries, _ := bobLed["entries"].([]any)
	if len(bobEntries) != 0 {
		t.Fatalf("cross-account ledger leak! Bob saw %d entries", len(bobEntries))
	}
}

func TestPG_FailureRecovery_MidCrashSettlementAndFailClosedBoot(t *testing.T) {
	dbURL := createIsolatedServerPostgresDB(t)
	tmpDir := t.TempDir()

	// 1. Production config WITHOUT DatabaseURL must fail closed with ErrPostgresUnconfigured
	{
		st, _ := store.Open(tmpDir)
		cfgProdNoDB := config.Config{DataDir: tmpDir, Environment: "production"}
		if _, err := New(cfgProdNoDB, st, provider.NewRegistry(cfgProdNoDB, nil), nil, nil); !errors.Is(err, billing.ErrPostgresUnconfigured) {
			_ = st.Close()
			t.Fatalf("expected ErrPostgresUnconfigured for production without DB, got %v", err)
		}
		_ = st.Close()
	}

	// 2. Unreachable PostgreSQL URL must fail fast (never fall back to memory)
	{
		st, _ := store.Open(tmpDir)
		cfgBadDB := config.Config{DataDir: tmpDir, DatabaseURL: "postgres://bad:bad@127.0.0.1:59999/nonexistent?sslmode=disable&connect_timeout=1"}
		if _, err := New(cfgBadDB, st, provider.NewRegistry(cfgBadDB, nil), nil, nil); err == nil {
			_ = st.Close()
			t.Fatalf("expected server.New to fail fast on unreachable PostgreSQL")
		}
		_ = st.Close()
	}

	// 3. Recovery across restart when payment was claimed into PROCESSING before crash
	st1, _ := store.Open(tmpDir)
	cfg := config.Config{
		Host: "127.0.0.1", Port: 18431, DataDir: tmpDir, DatabaseURL: dbURL,
		AllowedHosts: []string{"127.0.0.1"}, Environment: "staging", EnableSimulatedPayments: true,
	}
	srv1, err := New(cfg, st1, provider.NewRegistry(cfg, nil), nil, nil)
	if err != nil {
		_ = st1.Close()
		t.Fatalf("srv1 New: %v", err)
	}
	ctx := context.Background()
	order, _, err := srv1.paymentEngine.CreatePaymentOrder(ctx, "user_pg_recover", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("CreatePaymentOrder: %v", err)
	}
	payID := "simulated:pay_crash_midflight"
	if _, err := srv1.BillingRepo().ClaimPaymentOrderForSettlement(ctx, order.ProviderOrderID, payID); err != nil {
		t.Fatalf("ClaimPaymentOrderForSettlement: %v", err)
	}
	_ = srv1.Close()
	_ = st1.Close()

	// Restart Server #2 and complete settlement with winning payID (plus retry once)
	st2, _ := store.Open(tmpDir)
	srv2, err := New(cfg, st2, provider.NewRegistry(cfg, nil), nil, nil)
	if err != nil {
		_ = st2.Close()
		t.Fatalf("srv2 New: %v", err)
	}
	defer func() {
		_ = srv2.Close()
		_ = st2.Close()
	}()

	// Failed simulated payment on a second order must yield ZERO wallet credit across DB restart
	ordFail, _, err := srv2.paymentEngine.CreatePaymentOrder(ctx, "user_pg_fail", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("CreatePaymentOrder fail order: %v", err)
	}
	failedOrd, _, err := srv2.paymentEngine.SimulatePaymentCompletion(ctx, "user_pg_fail", ordFail.ID, false)
	if err != nil || failedOrd.Status != billing.PaymentStatusFailed {
		t.Fatalf("expected FAILED simulated order, got ord=%+v err=%v", failedOrd, err)
	}
	if wFail, err := srv2.WalletService().GetWallet(ctx, "user_pg_fail"); err == nil && wFail != nil && wFail.Balance != 0 {
		t.Fatalf("failed payment credited wallet: %+v", wFail)
	}

	// Intruder payID cannot hijack PROCESSING order
	if _, _, err := srv2.paymentEngine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, "simulated:intruder", order.AmountMinor, order.Currency, nil); !errors.Is(err, billing.ErrDuplicatePayment) {
		t.Fatalf("expected ErrDuplicatePayment for intruder post-restart, got %v", err)
	}
	// Winning payID resumes and settles once
	settled, tx, err := srv2.paymentEngine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil || settled.Status != billing.PaymentStatusSucceeded || tx == nil || tx.Amount != 9_900_000 {
		t.Fatalf("expected clean resume of PROCESSING order post-restart, got order=%+v tx=%+v err=%v", settled, tx, err)
	}
	// Idempotent replay produces 0 additional credit
	_, replayTx, err := srv2.paymentEngine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil || replayTx != nil {
		t.Fatalf("expected nil replayTx on post-recovery retry, got tx=%+v err=%v", replayTx, err)
	}
	w, _ := srv2.WalletService().GetWallet(ctx, "user_pg_recover")
	if w.Balance != 9_900_000 {
		t.Fatalf("expected exact 9900000 balance after recovery+replay, got %d", w.Balance)
	}
}

func TestPG_ConfigHydrationPrecedenceHistoricalQuoteStabilityAndMigrationPolicy(t *testing.T) {
	dbURL := createIsolatedServerPostgresDB(t)
	tmpDir := t.TempDir()

	// Helper to boot server directly against dbURL cleanly
	bootWithConfig := func(mutateCfg func(*config.Config)) (*Server, *store.Store, error) {
		st, err := store.Open(tmpDir)
		if err != nil {
			return nil, nil, err
		}
		cfg := config.Config{
			Host:                    "127.0.0.1",
			Port:                    18432,
			DataDir:                 tmpDir,
			DatabaseURL:             dbURL,
			AllowedHosts:            []string{"127.0.0.1"},
			Environment:             "staging",
			EnableSimulatedPayments: true,
		}
		if mutateCfg != nil {
			mutateCfg(&cfg)
		}
		provReg := provider.NewRegistry(cfg, nil)
		provReg.RegisterAdapter("gemini", &testMockAdapter{
			info: domain.ProviderInfo{
				ID: "gemini", Name: "Gemini Config Test", AuthConfigured: true,
				Models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
			},
			models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("ok")
				if req.OnUsage != nil {
					req.OnUsage(provider.TokenUsage{InputTokens: 1000, OutputTokens: 500, TotalTokens: 1500})
				}
				return false, nil
			},
		})
		srv, err := New(cfg, st, provReg, nil, nil)
		if err != nil {
			_ = st.Close()
			return nil, nil, err
		}
		return srv, st, nil
	}

	// 1. Verify production mode (AutoMigrate=false by default) FAILS CLOSED against unmigrated empty DB
	if srvFail, _, err := bootWithConfig(func(c *config.Config) { c.Environment = "production" }); !errors.Is(err, billing.ErrPendingMigrations) {
		if srvFail != nil {
			_ = srvFail.Close()
		}
		t.Fatalf("expected production default AutoMigrate=false to fail closed with ErrPendingMigrations on empty DB, got: %v", err)
	}

	// 2. Apply migrations (staging default AutoMigrate=true), then seed FX_v1 (₹86) & FeeRule_v1 (2% PG fee)
	srvInit, stInit, err := bootWithConfig(nil)
	if err != nil {
		t.Fatalf("boot init: %v", err)
	}
	now := time.Now().UTC()
	fxV1, _ := billing.NewFXSnapshot("fx_cfg_v1", "rbi_ref", 8600_000, 0, true, now.Add(-1*time.Hour))
	if err := srvInit.BillingRepo().SaveFXSnapshot(context.Background(), fxV1); err != nil {
		t.Fatalf("SaveFXSnapshot fxV1: %v", err)
	}
	ruleV1 := billing.FeeRuleSet{
		RuleVersion: "rule_cfg_v1", Provider: "mockcfg", PaymentMethod: "upi",
		PGFeeBps: 200, MinAmountPaise: 100, DisclosedLabel: "MockCfg V1 (2%)", IsTestSchedule: true, Active: true,
		EffectiveFrom: now.Add(-1 * time.Hour),
	}
	if err := srvInit.BillingRepo().SaveFeeRule(context.Background(), ruleV1); err != nil {
		t.Fatalf("SaveFeeRule ruleV1: %v", err)
	}
	_ = srvInit.Close()
	_ = stInit.Close()

	// 3. Boot Server #1 in PRODUCTION mode (AutoMigrate=false -> DB is current!) WITH NO KODA_FX_USD_INR_PAISE env override!
	//    Verify it boots, hydrates fx_cfg_v1 and rule_cfg_v1, and creates Quote Q1 pinned to both.
	srv1, st1, err := bootWithConfig(func(c *config.Config) { c.Environment = "production" })
	if err != nil {
		t.Fatalf("production boot with migrated DB failed: %v", err)
	}
	if gotFX := srv1.WalletService().Pricing().FXSnapshot(); gotFX == nil || gotFX.ID != "fx_cfg_v1" || gotFX.IsEnvOverride {
		t.Fatalf("expected Server #1 to hydrate persisted fx_cfg_v1, got %+v", gotFX)
	}
	srv1.paymentEngine.RegisterProvider(&mockPGProvider{name: "mockcfg"})
	q1, err := srv1.paymentEngine.CreateQuote(context.Background(), billing.QuoteRequest{
		UserID: "user_cfg_hist", Provider: "mockcfg", PaymentMethod: "upi",
		FeeBearerMode: billing.FeeModeAddedOnTop, RequestedAmountPaise: 10_000,
	})
	if err != nil || q1.FeeRuleVersion != "rule_cfg_v1" || q1.FXSnapshotID != "fx_cfg_v1" || q1.PGFeePaise != 200 || q1.TotalPayablePaise != 10_200 {
		t.Fatalf("unexpected Q1 quote breakdown: q1=%+v err=%v", q1, err)
	}

	// 4. Advance DB config to FX_v2 (₹88) & FeeRule_v2 (3% PG fee), plus a FUTURE rule_cfg_v3 that must NOT activate yet!
	fxV2, _ := billing.NewFXSnapshot("fx_cfg_v2", "rbi_ref", 8800_000, 0, true, now.Add(-5*time.Minute))
	_ = srv1.BillingRepo().SaveFXSnapshot(context.Background(), fxV2)
	_ = srv1.BillingRepo().SaveFeeRule(context.Background(), billing.FeeRuleSet{
		RuleVersion: "rule_cfg_v2", Provider: "mockcfg", PaymentMethod: "upi",
		PGFeeBps: 300, MinAmountPaise: 100, DisclosedLabel: "MockCfg V2 (3%)", IsTestSchedule: true, Active: true,
		EffectiveFrom: now.Add(-5 * time.Minute),
	})
	_ = srv1.BillingRepo().SaveFeeRule(context.Background(), billing.FeeRuleSet{
		RuleVersion: "rule_cfg_v3_future", Provider: "mockcfg", PaymentMethod: "upi",
		PGFeeBps: 500, MinAmountPaise: 100, DisclosedLabel: "MockCfg V3 Future", IsTestSchedule: true, Active: true,
		EffectiveFrom: now.Add(1 * time.Hour),
	})
	_ = srv1.Close()
	_ = st1.Close()

	// 5. Boot Server #2 WITHOUT env override -> hydrates FX_v2 & Rule_v2; Q1 remains pinned to Rule_v1 & FX_v1; Q2 uses Rule_v2 & FX_v2!
	srv2, st2, err := bootWithConfig(nil)
	if err != nil {
		t.Fatalf("boot Server #2: %v", err)
	}
	if gotFX := srv2.WalletService().Pricing().FXSnapshot(); gotFX == nil || gotFX.ID != "fx_cfg_v2" {
		t.Fatalf("expected Server #2 to hydrate fx_cfg_v2, got %+v", gotFX)
	}
	srv2.paymentEngine.RegisterProvider(&mockPGProvider{name: "mockcfg"})
	q2, err := srv2.paymentEngine.CreateQuote(context.Background(), billing.QuoteRequest{
		UserID: "user_cfg_hist", Provider: "mockcfg", PaymentMethod: "upi",
		FeeBearerMode: billing.FeeModeAddedOnTop, RequestedAmountPaise: 10_000,
	})
	if err != nil || q2.FeeRuleVersion != "rule_cfg_v2" || q2.FXSnapshotID != "fx_cfg_v2" || q2.PGFeePaise != 300 || q2.TotalPayablePaise != 10_300 {
		t.Fatalf("expected Q2 to use rule_cfg_v2 & fx_cfg_v2, got q2=%+v err=%v", q2, err)
	}
	q1Reloaded, err := srv2.BillingRepo().GetCheckoutQuote(context.Background(), q1.ID)
	if err != nil || q1Reloaded.FeeRuleVersion != "rule_cfg_v1" || q1Reloaded.FXSnapshotID != "fx_cfg_v1" || q1Reloaded.PGFeePaise != 200 || q1Reloaded.TotalPayablePaise != 10_200 {
		t.Fatalf("historical quote Q1 was mutated after config change/restart! got=%+v err=%v", q1Reloaded, err)
	}
	_ = srv2.Close()
	_ = st2.Close()

	// 6. Boot Server #3 WITH explicit KODA_FX_USD_INR_PAISE env override (₹92.00) -> takes precedence, marked IsEnvOverride=true;
	//    save a quote under it, then restart Server #4 WITHOUT env override -> Server #4 returns to persisted fx_cfg_v2 (₹88), NOT deleted env rate!
	srv3, st3, err := bootWithConfig(func(c *config.Config) {
		c.FXRatePaisePerUSD = 9200
		c.FXSource = "ops_emergency_override"
	})
	if err != nil {
		t.Fatalf("boot Server #3: %v", err)
	}
	gotEnv := srv3.WalletService().Pricing().FXSnapshot()
	if gotEnv == nil || !gotEnv.IsEnvOverride || gotEnv.EffectiveRateMicroPaiseUSD != 9_200_000 {
		t.Fatalf("expected env override FX ₹92 with IsEnvOverride=true, got %+v", gotEnv)
	}
	srv3.paymentEngine.RegisterProvider(&mockPGProvider{name: "mockcfg"})
	if qEnv, err := srv3.paymentEngine.CreateQuote(context.Background(), billing.QuoteRequest{
		UserID: "user_cfg_hist", Provider: "mockcfg", PaymentMethod: "upi",
		FeeBearerMode: billing.FeeModeAddedOnTop, RequestedAmountPaise: 10_000,
	}); err != nil || !qEnv.FXSnapshot.IsEnvOverride {
		t.Fatalf("expected qEnv to record env-override snapshot, got qEnv=%+v err=%v", qEnv, err)
	}
	_ = srv3.Close()
	_ = st3.Close()

	srv4, st4, err := bootWithConfig(nil)
	if err != nil {
		t.Fatalf("boot Server #4: %v", err)
	}
	if gotAfterEnv := srv4.WalletService().Pricing().FXSnapshot(); gotAfterEnv == nil || gotAfterEnv.ID != "fx_cfg_v2" || gotAfterEnv.IsEnvOverride {
		t.Fatalf("expected Server #4 without env override to fall back to persisted fx_cfg_v2 (NOT env override), got %+v", gotAfterEnv)
	}

	// 7. Expire all persisted FX snapshots in DB and verify Server #5 fails closed for paid AI chat (503 FX_SNAPSHOT_REQUIRED)
	dbConn, _ := sql.Open("postgres", dbURL)
	_, _ = dbConn.Exec(`UPDATE fx_snapshots SET active = FALSE WHERE is_env_override = FALSE`)
	_ = dbConn.Close()
	_ = srv4.Close()
	_ = st4.Close()

	srv5, st5, err := bootWithConfig(nil)
	if err != nil {
		t.Fatalf("boot Server #5 with expired/inactive FX: %v", err)
	}
	defer func() {
		_ = srv5.Close()
		_ = st5.Close()
	}()
	if srv5.WalletService().Pricing().FXSnapshot() != nil {
		t.Fatalf("expected nil FX snapshot when no valid active non-override snapshot exists")
	}
	sess5 := "sess_pg_no_active_fx"
	createTestUserSession(t, st5, "user_pg_no_fx", sess5)
	_, _ = srv5.WalletService().TopUp(context.Background(), "user_pg_no_fx", 10_000_000, "top_no_fx", "Seed", nil)
	conv5, _ := st5.CreateConversationForUser("user_pg_no_fx", "proj_genesis01", "Expired FX Chat", "gemini", "gemini-2.0-flash")
	reqChat := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18432/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"hi"}`, conv5.ID)))
	reqChat.Host = "127.0.0.1:18432"
	reqChat.Header.Set("Content-Type", "application/json")
	reqChat.Header.Set("X-Koda-Session-Token", sess5)
	recChat := httptest.NewRecorder()
	srv5.Handler().ServeHTTP(recChat, reqChat)
	if recChat.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 FX_SNAPSHOT_REQUIRED when active FX is absent/expired, got %d: %s", recChat.Code, recChat.Body.String())
	}

	// 8. Verify configuration DB errors (fee rules or FX snapshot loading) are NEVER swallowed on startup
	closedDB, _ := sql.Open("postgres", dbURL)
	_ = closedDB.Close()
	brokenRepo := billing.NewPostgresRepository(closedDB)
	brokenWS := billing.NewWalletService(brokenRepo, nil)
	brokenPE := payment.NewPaymentEngine(brokenRepo, brokenWS, false)
	if hErr := hydrateFinancialConfig(context.Background(), config.Config{}, brokenRepo, brokenWS, brokenPE); hErr == nil {
		t.Fatalf("expected hydrateFinancialConfig to fail closed on closed DB, got nil")
	}
}

type mockPGProvider struct{ name string }

func (m *mockPGProvider) Name() string      { return m.name }
func (m *mockPGProvider) IsAvailable() bool { return true }
func (m *mockPGProvider) CreateOrder(ctx context.Context, req payment.ProviderOrderRequest) (*payment.ProviderOrderResponse, error) {
	return &payment.ProviderOrderResponse{
		ProviderName:    m.name,
		ProviderOrderID: m.name + "_ord_" + req.InternalOrderID,
		AmountMinor:     req.AmountMinor,
		Currency:        req.Currency,
	}, nil
}

func TestServer_HealthAndReadinessDuringDBOutageAndShutdown(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, AllowedHosts: []string{"127.0.0.1"}}
	srv, err := New(cfg, st, provider.NewRegistry(cfg, nil), nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	// 1. Live & ready initially
	reqH := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/healthz", nil)
	reqH.Host = "127.0.0.1"
	recH := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recH, reqH)
	if recH.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", recH.Code)
	}

	reqR := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/readyz", nil)
	reqR.Host = "127.0.0.1"
	recR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recR, reqR)
	if recR.Code != http.StatusOK {
		t.Fatalf("expected 200 on /readyz, got %d", recR.Code)
	}

	// 2. Marking server as shutting down must return 503 SHUTTING_DOWN on /readyz while keeping /healthz 200
	srv.SetShuttingDown()
	recR2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recR2, reqR)
	if recR2.Code != http.StatusServiceUnavailable || !strings.Contains(recR2.Body.String(), "SHUTTING_DOWN") {
		t.Fatalf("expected 503 SHUTTING_DOWN on /readyz during drain, got %d: %s", recR2.Code, recR2.Body.String())
	}
	recH2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recH2, reqH)
	if recH2.Code != http.StatusOK {
		t.Fatalf("expected /healthz to remain 200 during drain, got %d", recH2.Code)
	}
}
