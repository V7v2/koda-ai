package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/lib/pq"
	"kodadev.in/koda/migrations"
)

func openIsolatedTestPostgresDB(t *testing.T, autoMigrate bool) (*sql.DB, string) {
	t.Helper()
	baseURL := strings.TrimSpace(os.Getenv("KODA_TEST_POSTGRES_URL"))
	if baseURL == "" {
		t.Skip("KODA_TEST_POSTGRES_URL not set; skipping PostgreSQL integration test")
	}

	adminDB, err := sql.Open("postgres", baseURL)
	if err != nil {
		t.Fatalf("open base postgres connection: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping base postgres: %v", err)
	}

	rb := make([]byte, 4)
	_, _ = rand.Read(rb)
	dbName := fmt.Sprintf("koda_test_%s", hex.EncodeToString(rb))

	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create isolated test database %s: %v", dbName, err)
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
		t.Fatalf("parse KODA_TEST_POSTGRES_URL: %v", err)
	}
	u.Path = "/" + dbName
	isoURL := u.String()

	db, err := sql.Open("postgres", isoURL)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
		t.Fatalf("open isolated test DB %s: %v", dbName, err)
	}
	db.SetMaxOpenConns(30)
	db.SetMaxIdleConns(10)

	t.Cleanup(func() {
		_ = db.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		_, _ = adminDB.ExecContext(dropCtx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
	})

	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping isolated test DB %s: %v", dbName, err)
	}

	if autoMigrate {
		if _, err := ApplyMigrations(ctx, db); err != nil {
			t.Fatalf("ApplyMigrations on %s: %v", dbName, err)
		}
	}

	return db, isoURL
}

func TestPG_FreshMigrationsTrackingAndConstraintEnforcement(t *testing.T) {
	db, _ := openIsolatedTestPostgresDB(t, false)
	ctx := context.Background()

	// Unmigrated database must fail VerifyEmbeddedSchemaApplied cleanly with ErrPendingMigrations
	if err := VerifyEmbeddedSchemaApplied(ctx, db); !errors.Is(err, ErrPendingMigrations) {
		t.Fatalf("expected ErrPendingMigrations on empty DB, got: %v", err)
	}

	// 1. Fresh apply of 001-010
	applied, err := ApplyMigrations(ctx, db)
	if err != nil {
		t.Fatalf("fresh ApplyMigrations failed: %v", err)
	}
	if len(applied) != 10 {
		t.Fatalf("expected 10 migrations applied, got %d", len(applied))
	}

	// Verified read-only schema check must succeed
	if err := VerifyEmbeddedSchemaApplied(ctx, db); err != nil {
		t.Fatalf("VerifyEmbeddedSchemaApplied after fresh migrations failed: %v", err)
	}

	// 2. Idempotent re-run must apply 0 new migrations and preserve tracking rows
	second, err := ApplyMigrations(ctx, db)
	if err != nil {
		t.Fatalf("idempotent ApplyMigrations failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("expected 0 migrations on second run, got %d", len(second))
	}

	tracked, err := ListAppliedMigrations(ctx, db)
	if err != nil || len(tracked) != 10 {
		t.Fatalf("expected 10 tracked rows in schema_migrations, got %d (err=%v)", len(tracked), err)
	}

	// 3. Verify PostgreSQL CHECK constraint blocks non-zero Koda AI markup
	_, err = db.ExecContext(ctx, `
		INSERT INTO ai_usage (id, user_id, provider, model, request_id, provider_cost_nano_usd, usage_cost_micro_paise, koda_markup_micro_paise, pricing_version)
		VALUES ('use_bad_markup', 'u1', 'openai', 'gpt-4o', 'req_1', 1000, 1000, 1, 'v1')
	`)
	if err == nil {
		t.Fatalf("expected CHECK constraint failure on koda_markup_micro_paise = 1, but insert succeeded")
	}

	// 4. Verify PostgreSQL CHECK constraint blocks negative wallet balance and reserved > balance
	_, err = db.ExecContext(ctx, `
		INSERT INTO wallets (id, user_id, balance, reserved_balance, currency)
		VALUES ('wal_bad_1', 'u_bad_1', -1, 0, 'MICRO_PAISE')
	`)
	if err == nil {
		t.Fatalf("expected CHECK constraint failure on negative balance")
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO wallets (id, user_id, balance, reserved_balance, currency)
		VALUES ('wal_bad_2', 'u_bad_2', 100, 200, 'MICRO_PAISE')
	`)
	if err == nil {
		t.Fatalf("expected CHECK constraint failure on reserved_balance > balance")
	}

	// 5. Verify failing migration rolls back completely (zero partial tables left behind)
	badFS := fstest.MapFS{
		"001_good_table.sql": {Data: []byte("BEGIN;\nCREATE TABLE rollback_probe_keep (id INT PRIMARY KEY);\nCOMMIT;")},
		"002_bad_partial.sql": {Data: []byte("BEGIN;\nCREATE TABLE rollback_probe_should_not_exist (id INT PRIMARY KEY);\nTHIS IS INVALID SQL SYNTAX;\nCOMMIT;")},
	}
	_, badErr := ApplyMigrationsFromFS(ctx, db, badFS)
	if badErr == nil {
		t.Fatalf("expected ApplyMigrationsFromFS to fail on syntax error")
	}
	// Note: 001_good_table collides with schema_migrations version 001_wallet_and_billing? No, filename differs, test 002 rollback specifically!
	var exists bool
	_ = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name='rollback_probe_should_not_exist')`).Scan(&exists)
	if exists {
		t.Fatalf("failed migration left behind partial table rollback_probe_should_not_exist!")
	}

	// 6. Verify checksum tamper detection on an already-applied migration fails closed in both ApplyMigrations and VerifySchemaApplied
	tamperedFS := fstest.MapFS{
		"001_wallet_and_billing.sql": {Data: []byte("-- modified after application")},
	}
	if _, tamperErr := ApplyMigrationsFromFS(ctx, db, tamperedFS); tamperErr == nil || !strings.Contains(tamperErr.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error on tampered migration, got: %v", tamperErr)
	}
	if verifyErr := VerifySchemaApplied(ctx, db, tamperedFS); !errors.Is(verifyErr, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch from VerifySchemaApplied, got: %v", verifyErr)
	}
}

func TestPG_UpgradeFromLegacySchemaPreservesExistingData(t *testing.T) {
	db, _ := openIsolatedTestPostgresDB(t, false)
	ctx := context.Background()

	// Apply ONLY migrations 001 through 006 (simulating pre-Mission-010 production DB)
	legacyFS := fstest.MapFS{}
	for _, name := range []string{
		"001_wallet_and_billing.sql",
		"002_wallet_topup_idempotency.sql",
		"003_payments_provider_order_id_unique.sql",
		"004_payment_identifier_namespace_isolation.sql",
		"005_wallet_reservation_reference_unique.sql",
		"006_provider_attempts.sql",
	} {
		b, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		legacyFS[name] = &fstest.MapFile{Data: b}
	}
	if _, err := ApplyMigrationsFromFS(ctx, db, legacyFS); err != nil {
		t.Fatalf("apply legacy 001-006: %v", err)
	}

	// Seed representative legacy customer rows (pre-007/008)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO wallets (id, user_id, balance, reserved_balance, currency)
		VALUES ('wal_legacy_1', 'user_legacy_1', 500000, 0, 'MICRO_PAISE');
		INSERT INTO wallet_transactions (id, user_id, wallet_id, transaction_type, amount, balance_after, reserved_after, reference_id, description)
		VALUES ('tx_leg_1', 'user_legacy_1', 'wal_legacy_1', 'TOPUP', 500000, 500000, 0, 'legacy:ref:1', 'Legacy topup');
		INSERT INTO payments (id, user_id, gateway, provider_order_id, provider_payment_id, amount_minor, currency, credits_granted, status)
		VALUES ('pay_leg_1', 'user_legacy_1', 'simulated', 'sim_leg_ord_1', 'sim_leg_pay_1', 49900, 'INR', 500000, 'SUCCEEDED');
		INSERT INTO ai_usage (id, user_id, provider, model, request_id, input_tokens, output_tokens, total_tokens, credits_charged, pricing_version)
		VALUES ('use_leg_1', 'user_legacy_1', 'gemini', 'gemini-2.0-flash', 'req_leg_1', 100, 50, 150, 250, '2026.11-v1');
		INSERT INTO model_pricing (id, provider, model, input_cost_per_m, output_cost_per_m, markup_percent, pricing_version)
		VALUES ('mp_leg_1', 'gemini', 'gemini-2.0-flash', 100, 400, 20, '2026.11-v1');
	`); err != nil {
		t.Fatalf("seed legacy data: %v", err)
	}

	// Upgrade by applying full embedded 001-010
	upgraded, err := ApplyMigrations(ctx, db)
	if err != nil {
		t.Fatalf("upgrade ApplyMigrations failed: %v", err)
	}
	if len(upgraded) != 4 {
		t.Fatalf("expected 4 upgrade migrations (007, 008, 009, and 010), got %d", len(upgraded))
	}

	repo := NewPostgresRepository(db)
	w, err := repo.GetWallet(ctx, "user_legacy_1")
	if err != nil || w.Balance != 500000 || w.DisputeFrozen {
		t.Fatalf("legacy wallet altered or unreadable after upgrade: w=%+v err=%v", w, err)
	}
	pay, err := repo.GetPaymentByOrderID(ctx, "pay_leg_1")
	if err != nil || pay.AmountMinor != 49900 || pay.CreditsGranted != 500000 {
		t.Fatalf("legacy payment altered or unreadable after upgrade: pay=%+v err=%v", pay, err)
	}
	usages, err := repo.ListAIUsage(ctx, "user_legacy_1", 10)
	if err != nil || len(usages) != 1 || usages[0].CreditsCharged != 250 {
		t.Fatalf("legacy ai_usage altered or unreadable: %+v err=%v", usages, err)
	}
	// Verify historical model_pricing row untouched (20), while column default for new rows is 0
	var oldMarkup int
	var colDefault string
	_ = db.QueryRowContext(ctx, `SELECT markup_percent FROM model_pricing WHERE id = 'mp_leg_1'`).Scan(&oldMarkup)
	_ = db.QueryRowContext(ctx, `SELECT column_default FROM information_schema.columns WHERE table_name='model_pricing' AND column_name='markup_percent'`).Scan(&colDefault)
	if oldMarkup != 20 || colDefault != "0" {
		t.Fatalf("unexpected model_pricing upgrade state: oldMarkup=%d colDefault=%q", oldMarkup, colDefault)
	}
	// Verify financial_ledger_entries was NOT backfilled with fabricated historical records
	ledger, _ := repo.ListLedgerEntries(ctx, "user_legacy_1", 10)
	if len(ledger) != 0 {
		t.Fatalf("expected 0 fabricated historical ledger entries for legacy data, got %d", len(ledger))
	}
}

func TestPG_FullRepositoryLifecycleRefundsDisputesAndFeeRules(t *testing.T) {
	db, _ := openIsolatedTestPostgresDB(t, true)
	repo := NewPostgresRepository(db)
	ctx := context.Background()

	// 1. Multiple unpaid payments with empty ProviderPaymentID must succeed (tests NULLIF fix!)
	p1, err := repo.CreatePayment(ctx, Payment{
		ID: "pay_pg_1", UserID: "user_pg_a", Gateway: "simulated", ProviderOrderID: "sim_pg_ord_1",
		AmountMinor: 49900, AIAllocationPaise: 49900, Currency: "INR", CreditsGranted: 49_900_000, Status: PaymentStatusCreated,
	})
	if err != nil {
		t.Fatalf("CreatePayment 1 failed: %v", err)
	}
	p2, err := repo.CreatePayment(ctx, Payment{
		ID: "pay_pg_2", UserID: "user_pg_b", Gateway: "simulated", ProviderOrderID: "sim_pg_ord_2",
		AmountMinor: 9900, AIAllocationPaise: 9900, Currency: "INR", CreditsGranted: 9_900_000, Status: PaymentStatusCreated,
	})
	if err != nil {
		t.Fatalf("CreatePayment 2 (empty provider_payment_id) failed: %v", err)
	}
	if p1.ID == p2.ID {
		t.Fatalf("distinct orders collided")
	}

	// 2. Fee rules persistence
	rule := FeeRuleSet{
		RuleVersion: "pg-rule-v1", Provider: "mockpay", PaymentMethod: "upi", PGFeeBps: 200, TaxBps: 1800,
		MinAmountPaise: 100, DisclosedLabel: "MockPay UPI PG Rule", IsTestSchedule: true, Active: true,
	}
	if err := repo.SaveFeeRule(ctx, rule); err != nil {
		t.Fatalf("SaveFeeRule: %v", err)
	}
	rules, err := repo.ListFeeRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].RuleVersion != "pg-rule-v1" || rules[0].PGFeeBps != 200 {
		t.Fatalf("ListFeeRules mismatch: %+v err=%v", rules, err)
	}

	// 3. FX snapshot & AI usage pass-through round-trip
	fx, _ := NewReferenceFXSnapshot(8500, 100, "pg_test_fx")
	if err := repo.SaveFXSnapshot(ctx, fx); err != nil {
		t.Fatalf("SaveFXSnapshot: %v", err)
	}
	gotFX, err := repo.GetFXSnapshot(ctx, fx.ID)
	if err != nil || gotFX.EffectiveRateMicroPaiseUSD != fx.EffectiveRateMicroPaiseUSD {
		t.Fatalf("GetFXSnapshot mismatch: %+v err=%v", gotFX, err)
	}
	if err := repo.RecordAIUsage(ctx, AIUsage{
		UserID: "user_pg_a", Provider: "gemini", Model: "gemini-2.0-flash", RequestID: "req_pg_1",
		InputTokens: 1000, OutputTokens: 500, TotalTokens: 1500,
		ProviderCostNanoUSD: 300_000, UsageCostMicroPaise: 2576, KodaMarkupMicroPaise: 0,
		FXSnapshotID: fx.ID, CreditsCharged: 2576, PricingVersion: CurrentPricingVersion,
	}); err != nil {
		t.Fatalf("RecordAIUsage: %v", err)
	}
	usages, err := repo.ListAIUsage(ctx, "user_pg_a", 10)
	if err != nil || len(usages) != 1 || usages[0].ProviderCostNanoUSD != 300_000 || usages[0].KodaMarkupMicroPaise != 0 || usages[0].FXSnapshotID != fx.ID {
		t.Fatalf("ListAIUsage lost pass-through fields: %+v err=%v", usages, err)
	}

	// 4. Goodwill -> Partial Spend -> Full Refund Shortfall -> Persistent Dispute Freeze!
	if _, err := repo.TopUpWallet(ctx, "user_pg_a", 49_900_000, "top_pg_1", "Seed Rs 499", map[string]any{"source": "pg_test"}); err != nil {
		t.Fatalf("TopUpWallet: %v", err)
	}
	if _, err := repo.ClaimPaymentOrderForSettlement(ctx, p1.ID, "sim_pay_pg_1"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if _, err := repo.UpdatePaymentStatus(ctx, p1.ID, "sim_pay_pg_1", PaymentStatusSucceeded, ""); err != nil {
		t.Fatalf("UpdatePaymentStatus: %v", err)
	}
	if _, err := repo.GrantGoodwillCredit(ctx, "user_pg_a", 100_000, "gw_pg_1", "Courtesy Rs 1"); err != nil {
		t.Fatalf("GrantGoodwillCredit: %v", err)
	}
	resTx, err := repo.ReserveCredits(ctx, "user_pg_a", 45_000_000, "res_pg_spend", "Big run")
	if err != nil {
		t.Fatalf("ReserveCredits: %v", err)
	}
	if _, err := repo.SettleReservation(ctx, "user_pg_a", resTx.ID, 45_000_000, "cap_pg_spend", "Settled"); err != nil {
		t.Fatalf("SettleReservation: %v", err)
	}

	// Refund p1 after ₹450 spent (only ₹50 left) -> clawback 5,000,000, freeze wallet on shortfall!
	rfdPay, rfdTx, err := repo.RecordPaymentRefund(ctx, p1.ID, "rfd_pg_1", 49900, "Partial spend refund")
	if err != nil || rfdPay.Status != PaymentStatusRefunded || rfdTx == nil || rfdTx.BalanceAfter != 0 {
		t.Fatalf("RecordPaymentRefund unexpected result: pay=%+v tx=%+v err=%v", rfdPay, rfdTx, err)
	}
	// Verify GetWallet reflects persistent dispute_frozen = true and ReserveCredits rejects with ErrWalletDisputeFrozen
	wFrozen, err := repo.GetWallet(ctx, "user_pg_a")
	if err != nil || !wFrozen.DisputeFrozen || wFrozen.Balance != 0 {
		t.Fatalf("expected GetWallet DisputeFrozen=true and Balance=0, got %+v err=%v", wFrozen, err)
	}
	if _, err := repo.ReserveCredits(ctx, "user_pg_a", 10, "res_after_freeze", "Blocked"); !errors.Is(err, ErrWalletDisputeFrozen) {
		t.Fatalf("expected ErrWalletDisputeFrozen after shortfall refund, got %v", err)
	}
	// Verify 0-clawback idempotent retry returns SUCCEEDED/REFUNDED safely (no ErrInvalidPaymentTransition!)
	if _, _, err := repo.RecordPaymentRefund(ctx, p1.ID, "rfd_pg_1", 49900, "Retry"); err != nil {
		t.Fatalf("expected idempotent refund retry to succeed, got %v", err)
	}

	// 5. Dispute on user_pg_b
	_, _ = repo.TopUpWallet(ctx, "user_pg_b", 9_900_000, "top_pg_b", "Seed", nil)
	_, _ = repo.ClaimPaymentOrderForSettlement(ctx, p2.ID, "sim_pay_pg_2")
	_, _ = repo.UpdatePaymentStatus(ctx, p2.ID, "sim_pay_pg_2", PaymentStatusSucceeded, "")
	dispPay, err := repo.RecordPaymentDispute(ctx, p2.ID, "disp_pg_1", "Chargeback")
	if err != nil || dispPay.Status != PaymentStatusDisputed {
		t.Fatalf("RecordPaymentDispute: pay=%+v err=%v", dispPay, err)
	}
	wB, _ := repo.GetWallet(ctx, "user_pg_b")
	if !wB.DisputeFrozen {
		t.Fatalf("expected user_pg_b wallet DisputeFrozen=true after dispute")
	}

	// 6. Closed DB fails explicitly (zero silent fallback)
	_ = db.Close()
	if _, err := repo.GetWallet(ctx, "user_pg_b"); err == nil {
		t.Fatalf("expected explicit error from closed PostgreSQL DB, got nil")
	}
}

func TestPG_ConcurrencyTopUpsReservationsQuotesAndSettlements(t *testing.T) {
	db, _ := openIsolatedTestPostgresDB(t, true)
	repo := NewPostgresRepository(db)
	ctx := context.Background()

	// A. 20 concurrent top-ups with same ref on a BRAND-NEW user (tests wallet ON CONFLICT + topup ref race)
	{
		const workers = 20
		barrier := make(chan struct{})
		var wg sync.WaitGroup
		var okCount, errCount int64
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				<-barrier
				_, err := repo.TopUpWallet(ctx, "user_pg_race_topup", 10_000_000, "pg_same_ref_1", "Concurrent Rs 100", nil)
				if err == nil {
					atomic.AddInt64(&okCount, 1)
				} else {
					atomic.AddInt64(&errCount, 1)
				}
			}()
		}
		close(barrier)
		wg.Wait()

		w, err := repo.GetWallet(ctx, "user_pg_race_topup")
		if err != nil || w.Balance != 10_000_000 {
			t.Fatalf("20 concurrent identical top-ups broke invariant: bal=%v err=%v ok=%d errs=%d", w, err, okCount, errCount)
		}
		txs, _ := repo.ListTransactions(ctx, "user_pg_race_topup", 50)
		if len(txs) != 1 {
			t.Fatalf("expected 1 TOPUP tx row under 20 concurrent identical topups, got %d", len(txs))
		}
		ledger, _ := repo.ListLedgerEntries(ctx, "user_pg_race_topup", 50)
		if len(ledger) != 1 {
			t.Fatalf("expected 1 WALLET_CREDITED ledger entry under 20 concurrent topups, got %d", len(ledger))
		}
	}

	// B. 20 concurrent reservations of 6,000,000 against 25,000,000 wallet -> strictly <=4 winners, 0 overspend
	{
		_, err := repo.TopUpWallet(ctx, "user_pg_race_res", 25_000_000, "seed_race_res", "Seed 250 INR", nil)
		if err != nil {
			t.Fatalf("seed res wallet: %v", err)
		}
		const workers = 20
		barrier := make(chan struct{})
		var wg sync.WaitGroup
		var winners, rejected int64
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			idx := i
			go func() {
				defer wg.Done()
				<-barrier
				_, err := repo.ReserveCredits(ctx, "user_pg_race_res", 6_000_000, fmt.Sprintf("conc_res_%d", idx), "Race")
				if err == nil {
					atomic.AddInt64(&winners, 1)
				} else if errors.Is(err, ErrInsufficientBalance) {
					atomic.AddInt64(&rejected, 1)
				}
			}()
		}
		close(barrier)
		wg.Wait()

		w, _ := repo.GetWallet(ctx, "user_pg_race_res")
		if winners != 4 || rejected != 16 || w.ReservedBalance != 24_000_000 || w.AvailableBalance() != 1_000_000 {
			t.Fatalf("reservation race failure: winners=%d rejected=%d bal=%d res=%d", winners, rejected, w.Balance, w.ReservedBalance)
		}
	}

	// C. 20 concurrent quote consumptions -> strictly 1 winner
	{
		q := &CheckoutQuote{
			ID: "quote_pg_race_1", UserID: "user_pg_q_race", Provider: "simulated", PaymentMethod: "simulated_test",
			FeeBearerMode: FeeModeAddedOnTop, RequestedAmountPaise: 9900, AIAllocationPaise: 9900,
			AIAllocationMicroPaise: 9_900_000, TotalPayablePaise: 9900, Currency: "INR",
			FeeRuleVersion: "sim-test-2026.11-v1", CalculationVersion: FeeEngineCalculationVersion,
			IsTestSchedule: true, Available: true, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour),
		}
		if err := repo.SaveCheckoutQuote(ctx, q); err != nil {
			t.Fatalf("SaveCheckoutQuote: %v", err)
		}
		const workers = 20
		barrier := make(chan struct{})
		var wg sync.WaitGroup
		var okCount, consumedCount int64
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			idx := i
			go func() {
				defer wg.Done()
				<-barrier
				err := repo.ConsumeCheckoutQuote(ctx, q.ID, fmt.Sprintf("pay_race_%d", idx))
				if err == nil {
					atomic.AddInt64(&okCount, 1)
				} else if errors.Is(err, ErrQuoteAlreadyConsumed) {
					atomic.AddInt64(&consumedCount, 1)
				}
			}()
		}
		close(barrier)
		wg.Wait()
		if okCount != 1 || consumedCount != 19 {
			t.Fatalf("concurrent quote consume violated single-use: ok=%d alreadyConsumed=%d", okCount, consumedCount)
		}
	}

	// D. Concurrent settle & release race on one reservation -> 1 resolved, 0 double debit, reserved == 0
	{
		_, _ = repo.TopUpWallet(ctx, "user_pg_race_settle", 10_000_000, "seed_settle_race", "Seed", nil)
		resTx, err := repo.ReserveCredits(ctx, "user_pg_race_settle", 5_000_000, "res_settle_target", "Target")
		if err != nil {
			t.Fatalf("ReserveCredits: %v", err)
		}
		const workers = 10
		barrier := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(workers * 2)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				<-barrier
				_, _ = repo.SettleReservation(ctx, "user_pg_race_settle", resTx.ID, 3_000_000, "cap_race_1", "Settle")
			}()
			go func() {
				defer wg.Done()
				<-barrier
				_, _ = repo.ReleaseReservation(ctx, "user_pg_race_settle", resTx.ID, "rel_race_1", "Release")
			}()
		}
		close(barrier)
		wg.Wait()

		w, _ := repo.GetWallet(ctx, "user_pg_race_settle")
		if w.ReservedBalance != 0 || (w.Balance != 7_000_000 && w.Balance != 10_000_000) {
			t.Fatalf("settle/release race corrupted wallet: %+v", w)
		}
	}
}

func TestPG_FXLifecycleSelectionExpiryAndHistoricalPreservation(t *testing.T) {
	db, _ := openIsolatedTestPostgresDB(t, true)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Seed expired, future-dated, inactive, env-override, older-valid, and newer-valid FX snapshots
	expPast := now.Add(-1 * time.Hour)
	expFuture := now.Add(3 * time.Hour)

	snapExp, _ := NewFXSnapshot("fx_pg_exp", "hist_feed", 8300_000, 0, true, now.Add(-48*time.Hour))
	snapExp.ExpiresAt = &expPast

	snapFut, _ := NewFXSnapshot("fx_pg_fut", "scheduled_feed", 9100_000, 0, true, now)
	snapFut.EffectiveAt = now.Add(30 * time.Minute)
	snapFut.ExpiresAt = &expFuture

	snapInact, _ := NewFXSnapshot("fx_pg_inact", "disabled_feed", 8450_000, 0, true, now.Add(-5*time.Minute))
	snapInact.Active = false

	snapEnv, _ := NewEnvOverrideFXSnapshot(9500, 0, "temp_env", false)
	snapOld, _ := NewFXSnapshot("fx_pg_old", "rbi_ref", 8500_000, 0, true, now.Add(-2*time.Hour))
	snapNew, _ := NewFXSnapshot("fx_pg_new", "rbi_ref", 8700_000, 50, true, now.Add(-5*time.Minute))

	for _, s := range []*FXSnapshot{snapExp, snapFut, snapInact, snapEnv, snapOld, snapNew} {
		if err := repo.SaveFXSnapshot(ctx, s); err != nil {
			t.Fatalf("SaveFXSnapshot %s: %v", s.ID, err)
		}
	}

	// Active selection must pick fx_pg_new (ignoring expired, future, inactive, and env_override)
	active, err := repo.GetActiveFXSnapshot(ctx, now)
	if err != nil {
		t.Fatalf("GetActiveFXSnapshot: %v", err)
	}
	if active.ID != "fx_pg_new" || active.EffectiveRateMicroPaiseUSD != snapNew.EffectiveRateMicroPaiseUSD || active.IsEnvOverride {
		t.Fatalf("expected fx_pg_new active snapshot, got %+v", active)
	}

	// Verify historical lookup of older or expired snapshots remains intact for historical quotes/records
	hist, err := repo.GetFXSnapshot(ctx, "fx_pg_old")
	if err != nil || hist.EffectiveRateMicroPaiseUSD != 8500_000 {
		t.Fatalf("historical snapshot fx_pg_old lost or altered: %+v err=%v", hist, err)
	}

	// 2. Verify DB CHECK constraint rejects malformed bps > 10000 even bypassing Go validation
	_, dbErr := db.ExecContext(ctx, `
		INSERT INTO fee_rules (rule_version, provider, payment_method, pg_fee_bps, active)
		VALUES ('bad_pg_bps_v1', 'mockgw', 'upi', 15000, TRUE)
	`)
	if dbErr == nil {
		t.Fatalf("expected DB CHECK constraint chk_fee_rules_bps_upper_bound to reject 15000 bps")
	}
}
