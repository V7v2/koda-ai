package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"kodadev.in/koda/internal/billing"
)

func setupTestEngine(t *testing.T, allowSimulation bool) (*PaymentEngine, billing.Repository, *billing.WalletService) {
	repo := billing.NewMemoryRepository()
	walletService := billing.NewWalletService(repo, nil)
	engine := NewPaymentEngine(repo, walletService, allowSimulation)
	return engine, repo, walletService
}

func TestPaymentEngine_CreateOrderSuccess(t *testing.T) {
	ctx := context.Background()
	engine, _, _ := setupTestEngine(t, true)

	order, provResp, err := engine.CreatePaymentOrder(ctx, "user_1", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error creating payment order: %v", err)
	}

	if order.UserID != "user_1" {
		t.Errorf("expected userID user_1, got %s", order.UserID)
	}
	if order.AmountMinor != 49900 {
		t.Errorf("expected 49900, got %d", order.AmountMinor)
	}
	if order.CreditsGranted != 49900000 {
		t.Errorf("expected 49900000 micro-paise, got %d", order.CreditsGranted)
	}
	if order.Status != billing.PaymentStatusCreated {
		t.Errorf("expected status CREATED, got %s", order.Status)
	}
	if provResp.ProviderOrderID != order.ProviderOrderID {
		t.Errorf("mismatched provider order ID: %s vs %s", provResp.ProviderOrderID, order.ProviderOrderID)
	}
}

func TestPaymentEngine_CustomAmountOrder(t *testing.T) {
	ctx := context.Background()
	engine, _, _ := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_custom", "", 20000, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if order.CreditsGranted != 20000000 {
		t.Errorf("expected 20000000 micro-paise, got %d", order.CreditsGranted)
	}

	// Invalid amount
	_, _, err = engine.CreatePaymentOrder(ctx, "user_custom", "", 0, "INR", "simulated")
	if !errors.Is(err, ErrInvalidPaymentAmount) {
		t.Errorf("expected ErrInvalidPaymentAmount, got %v", err)
	}

	// Invalid currency
	_, _, err = engine.CreatePaymentOrder(ctx, "user_custom", "", 20000, "USD", "simulated")
	if !errors.Is(err, ErrInvalidCurrency) {
		t.Errorf("expected ErrInvalidCurrency, got %v", err)
	}
}

func TestPaymentEngine_SimulationDisabledWithoutOptIn(t *testing.T) {
	ctx := context.Background()
	engine, _, _ := setupTestEngine(t, false) // allowSimulation = false

	_, _, err := engine.CreatePaymentOrder(ctx, "user_disabled", "pkg_starter", 0, "INR", "simulated")
	if !errors.Is(err, ErrSimulatedProviderDisabled) {
		t.Errorf("expected ErrSimulatedProviderDisabled, got %v", err)
	}

	_, _, err = engine.SimulatePaymentCompletion(ctx, "user_disabled", "ord_dummy", true)
	if !errors.Is(err, ErrSimulatedProviderDisabled) {
		t.Errorf("expected ErrSimulatedProviderDisabled on completion, got %v", err)
	}
}

func TestPaymentEngine_OrderOwnershipEnforcement(t *testing.T) {
	ctx := context.Background()
	engine, _, _ := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_alice", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	retrieved, err := engine.GetPaymentOrder(ctx, "user_alice", order.ID)
	if err != nil {
		t.Fatalf("alice should retrieve her order: %v", err)
	}
	if retrieved.ID != order.ID {
		t.Errorf("expected order ID %s, got %s", order.ID, retrieved.ID)
	}

	_, err = engine.GetPaymentOrder(ctx, "user_bob", order.ID)
	if !errors.Is(err, billing.ErrPaymentForbidden) {
		t.Errorf("expected ErrPaymentForbidden for bob, got %v", err)
	}
}

func TestPaymentEngine_ProcessVerifiedPaymentLifecycle(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_verify", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	payID := "simulated:pay_builder_123"
	updatedOrder, tx, err := engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil {
		t.Fatalf("unexpected error verifying payment: %v", err)
	}

	if updatedOrder.Status != billing.PaymentStatusSucceeded {
		t.Errorf("expected SUCCEEDED status, got %s", updatedOrder.Status)
	}
	if tx.Amount != 49900000 {
		t.Errorf("expected 49900000 micro-paise, got %d", tx.Amount)
	}

	// Verify wallet balance and transaction count
	wallet, err := walletService.GetWallet(ctx, "user_verify")
	if err != nil {
		t.Fatalf("unexpected error fetching wallet: %v", err)
	}
	if wallet.Balance != 49900000 {
		t.Errorf("expected wallet balance 49900000, got %d", wallet.Balance)
	}

	txs, err := repo.ListTransactions(ctx, "user_verify", 10)
	if err != nil || len(txs) != 1 {
		t.Fatalf("expected exactly 1 ledger transaction, got %d (err: %v)", len(txs), err)
	}

	// Idempotent retry with identical payment ID
	replayedOrder, replayTx, err := engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil {
		t.Fatalf("idempotent replay should not error: %v", err)
	}
	if replayedOrder.Status != billing.PaymentStatusSucceeded {
		t.Errorf("expected SUCCEEDED status on replay, got %s", replayedOrder.Status)
	}
	if replayTx != nil {
		t.Errorf("expected nil replayTx to indicate no new credit transaction")
	}

	// Balance and transaction count must remain unchanged
	wallet, _ = walletService.GetWallet(ctx, "user_verify")
	if wallet.Balance != 49900000 {
		t.Errorf("balance after replay must be 49900000, got %d", wallet.Balance)
	}
	txs, _ = repo.ListTransactions(ctx, "user_verify", 10)
	if len(txs) != 1 {
		t.Errorf("transaction count after replay must remain 1, got %d", len(txs))
	}

	// Conflicting payment ID for same order must fail
	_, _, err = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, "simulated:pay_different", order.AmountMinor, order.Currency, nil)
	if !errors.Is(err, billing.ErrDuplicatePayment) {
		t.Errorf("expected ErrDuplicatePayment on conflicting payment ID, got %v", err)
	}
}

// Test 1: 20 concurrent events with the same payment ID -> exactly 1 credit grant
func TestPaymentEngine_20ConcurrentEvents_SamePaymentID(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_concurrent_same", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	const workers = 20
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	payID := "simulated:pay_identical_race"

	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-barrier
			_, _, _ = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
		}()
	}

	close(barrier)
	wg.Wait()

	wallet, err := walletService.GetWallet(ctx, "user_concurrent_same")
	if err != nil {
		t.Fatalf("unexpected error fetching wallet: %v", err)
	}
	if wallet.Balance != 49900000 {
		t.Fatalf("CRITICAL CONCURRENCY FAILURE: expected balance 49900000, got %d", wallet.Balance)
	}

	txs, err := repo.ListTransactions(ctx, "user_concurrent_same", 50)
	if err != nil || len(txs) != 1 {
		t.Fatalf("CRITICAL LEDGER FAILURE: expected exactly 1 transaction, got %d (err: %v)", len(txs), err)
	}
}

// Test 2: 20 concurrent events with different payment IDs for one order -> exactly 1 winner and 1 credit grant
func TestPaymentEngine_20ConcurrentEvents_DifferentPaymentIDs(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_concurrent_diff", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	const workers = 20
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	var successCount int64
	var rejectedCount int64

	for i := 0; i < workers; i++ {
		workerPayID := fmt.Sprintf("simulated:pay_worker_%d", i)
		go func(pID string) {
			defer wg.Done()
			<-barrier
			_, _, pErr := engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, pID, order.AmountMinor, order.Currency, nil)
			if pErr == nil {
				atomic.AddInt64(&successCount, 1)
			} else if errors.Is(pErr, billing.ErrDuplicatePayment) {
				atomic.AddInt64(&rejectedCount, 1)
			}
		}(workerPayID)
	}

	close(barrier)
	wg.Wait()

	if successCount != 1 {
		t.Fatalf("CRITICAL CONCURRENCY FAILURE: expected exactly 1 winner, got %d (rejected: %d)", successCount, rejectedCount)
	}
	if rejectedCount != int64(workers-1) {
		t.Fatalf("expected %d rejected calls, got %d", workers-1, rejectedCount)
	}

	wallet, err := walletService.GetWallet(ctx, "user_concurrent_diff")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if wallet.Balance != 49900000 {
		t.Fatalf("CRITICAL BALANCE FAILURE: expected exactly 49900000 micro-paise, got %d", wallet.Balance)
	}

	txs, err := repo.ListTransactions(ctx, "user_concurrent_diff", 50)
	if err != nil || len(txs) != 1 {
		t.Fatalf("CRITICAL LEDGER FAILURE: expected exactly 1 transaction in ledger, got %d", len(txs))
	}
}

// Test 3: Concurrent success and failure events: no invalid terminal-state transition
func TestPaymentEngine_ConcurrentSuccessAndFailure(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_race_sf", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	const count = 10
	wg.Add(count * 2)

	payID := "simulated:pay_sf_winner"

	for i := 0; i < count; i++ {
		go func() {
			defer wg.Done()
			<-barrier
			_, _, _ = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
		}()
		go func() {
			defer wg.Done()
			<-barrier
			_, _ = engine.ProcessFailedPayment(ctx, "simulated", order.ProviderOrderID, payID, "declined")
		}()
	}

	close(barrier)
	wg.Wait()

	// Final order must be either SUCCEEDED (with 1000 credits, 1 tx) or FAILED (with 0 credits, 0 tx)
	finalOrder, err := repo.GetPaymentByOrderID(ctx, order.ID)
	if err != nil {
		t.Fatalf("unexpected error fetching order: %v", err)
	}

	wallet, _ := walletService.GetWallet(ctx, "user_race_sf")
	txs, _ := repo.ListTransactions(ctx, "user_race_sf", 50)

	if finalOrder.Status == billing.PaymentStatusSucceeded {
		if wallet.Balance != 9900000 {
			t.Fatalf("expected balance 9900000 for succeeded order, got %d", wallet.Balance)
		}
		if len(txs) != 1 {
			t.Fatalf("expected 1 tx for succeeded order, got %d", len(txs))
		}
	} else if finalOrder.Status == billing.PaymentStatusFailed {
		bal := int64(0)
		if wallet != nil {
			bal = wallet.Balance
		}
		if bal != 0 {
			t.Fatalf("expected balance 0 for failed order, got %d", bal)
		}
		if len(txs) != 0 {
			t.Fatalf("expected 0 tx for failed order, got %d", len(txs))
		}
	} else {
		t.Fatalf("invalid final status: %s", finalOrder.Status)
	}
}

// Test 4: Wallet credit failure after successful claim: safe retry using winning payment ID
func TestPaymentEngine_WalletCreditFailure_RetryResume(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_retry_resume", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	payID := "simulated:pay_resume_1"

	// 1. Claim order into PROCESSING
	claimed, err := repo.ClaimPaymentOrderForSettlement(ctx, order.ProviderOrderID, payID)
	if err != nil {
		t.Fatalf("unexpected claim error: %v", err)
	}
	if claimed.Status != billing.PaymentStatusProcessing {
		t.Fatalf("expected status PROCESSING, got %s", claimed.Status)
	}

	// 2. Conflicting payment ID cannot take over claimed order
	_, _, err = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, "simulated:pay_intruder", order.AmountMinor, order.Currency, nil)
	if !errors.Is(err, billing.ErrDuplicatePayment) {
		t.Fatalf("expected ErrDuplicatePayment for intruder, got %v", err)
	}

	// 3. Winning payment ID resumes and finishes settlement
	finalOrder, tx, err := engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil {
		t.Fatalf("unexpected error on resume: %v", err)
	}
	if finalOrder.Status != billing.PaymentStatusSucceeded {
		t.Errorf("expected status SUCCEEDED, got %s", finalOrder.Status)
	}
	if tx.Amount != 49900000 {
		t.Errorf("expected 49900000 micro-paise, got %d", tx.Amount)
	}

	wallet, _ := walletService.GetWallet(ctx, "user_retry_resume")
	if wallet.Balance != 49900000 {
		t.Errorf("expected balance 49900000, got %d", wallet.Balance)
	}
}

// FailingUpdateRepo wraps billing.Repository and fails UpdatePaymentStatus once
type failingUpdateRepo struct {
	billing.Repository
	failUpdateOnce int32
}

func (f *failingUpdateRepo) UpdatePaymentStatus(ctx context.Context, orderID, paymentID string, status billing.PaymentStatus, signature string) (*billing.Payment, error) {
	if atomic.CompareAndSwapInt32(&f.failUpdateOnce, 1, 0) {
		return nil, errors.New("simulated database commit failure during order finalization")
	}
	return f.Repository.UpdatePaymentStatus(ctx, orderID, paymentID, status, signature)
}

// Test 5: Wallet credit succeeds but order status persistence fails: safe recovery without another credit
func TestPaymentEngine_DualWriteFailure_OrderPersistenceFails_SafeRecovery(t *testing.T) {
	ctx := context.Background()
	baseRepo := billing.NewMemoryRepository()
	failRepo := &failingUpdateRepo{
		Repository:     baseRepo,
		failUpdateOnce: 1, // Will fail the first UpdatePaymentStatus call
	}
	walletService := billing.NewWalletService(baseRepo, nil)
	engine := NewPaymentEngine(failRepo, walletService, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_dual_write", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	payID := "simulated:pay_dual_write_1"

	// First attempt: Wallet credit succeeds, but UpdatePaymentStatus fails
	_, _, err = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err == nil {
		t.Fatalf("expected error from simulated persistence failure")
	}

	// Verify wallet was credited, but order is still in PROCESSING
	wallet, err := walletService.GetWallet(ctx, "user_dual_write")
	if err != nil || wallet.Balance != 49900000 {
		t.Fatalf("wallet should have 49900000 micro-paise after first step, got %v (err: %v)", wallet, err)
	}
	txs, _ := baseRepo.ListTransactions(ctx, "user_dual_write", 10)
	if len(txs) != 1 {
		t.Fatalf("expected 1 transaction in ledger, got %d", len(txs))
	}

	currentOrder, _ := baseRepo.GetPaymentByOrderID(ctx, order.ID)
	if currentOrder.Status != billing.PaymentStatusProcessing {
		t.Fatalf("order should remain in PROCESSING, got %s", currentOrder.Status)
	}

	// Second attempt (retry): recovers without double-crediting
	recoveredOrder, tx, err := engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, payID, order.AmountMinor, order.Currency, nil)
	if err != nil {
		t.Fatalf("retry should recover cleanly, got error: %v", err)
	}
	if recoveredOrder.Status != billing.PaymentStatusSucceeded {
		t.Errorf("expected SUCCEEDED status on recovery, got %s", recoveredOrder.Status)
	}
	if tx.Amount != 49900000 {
		t.Errorf("expected recovered tx amount 49900000, got %d", tx.Amount)
	}

	// Balance must strictly remain 49900000 (no double credit) and ledger count must be 1
	wallet, _ = walletService.GetWallet(ctx, "user_dual_write")
	if wallet.Balance != 49900000 {
		t.Fatalf("CRITICAL BALANCE MULTIPLICATION: expected 49900000, got %d", wallet.Balance)
	}
	txs, _ = baseRepo.ListTransactions(ctx, "user_dual_write", 10)
	if len(txs) != 1 {
		t.Fatalf("CRITICAL TRANSACTION MULTIPLICATION: expected 1 transaction, got %d", len(txs))
	}
}

// Test 6: Different user or amount associated with existing wallet reference fails safely
func TestPaymentEngine_MismatchedWalletReference_FailsSafely(t *testing.T) {
	ctx := context.Background()
	engine, repo, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_legit", "pkg_builder", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	refID := fmt.Sprintf("simulated:order:%s", order.ID)

	// Pre-seed a fraudulent/tampered wallet transaction with mismatched amount using the same order reference
	_, err = repo.TopUpWallet(ctx, "user_legit", 999999, refID, "forged pre-topup", nil)
	if err != nil {
		t.Fatalf("unexpected error pre-seeding: %v", err)
	}

	// Settle order: amount is 7000, but existing reference has amount 999999
	_, _, err = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, "simulated:pay_mismatch_test", order.AmountMinor, order.Currency, nil)
	if !errors.Is(err, billing.ErrDuplicateReferenceConflict) {
		t.Fatalf("expected ErrDuplicateReferenceConflict on amount mismatch, got %v", err)
	}

	wallet, _ := walletService.GetWallet(ctx, "user_legit")
	if wallet.Balance != 999999 {
		t.Errorf("balance should not be modified on conflict")
	}
}

// Test 7: Terminal orders cannot be claimed or settled
func TestPaymentEngine_TerminalOrdersCannotBeClaimed(t *testing.T) {
	ctx := context.Background()
	engine, repo, _ := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_terminal", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Transition order to FAILED
	_, err = engine.ProcessFailedPayment(ctx, "simulated", order.ProviderOrderID, "pay_fail", "declined")
	if err != nil {
		t.Fatalf("unexpected error failing order: %v", err)
	}

	// Attempting to claim a FAILED order must fail
	_, err = repo.ClaimPaymentOrderForSettlement(ctx, order.ProviderOrderID, "pay_winner")
	if !errors.Is(err, billing.ErrInvalidPaymentTransition) {
		t.Fatalf("expected ErrInvalidPaymentTransition, got %v", err)
	}

	// ProcessVerifiedPayment must fail
	_, _, err = engine.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, "pay_winner", order.AmountMinor, order.Currency, nil)
	if !errors.Is(err, billing.ErrInvalidPaymentTransition) {
		t.Fatalf("expected ErrInvalidPaymentTransition from ProcessVerifiedPayment, got %v", err)
	}
}

// Test 8: SimulatePaymentCompletion in test environment
func TestPaymentEngine_SimulatePaymentCompletion(t *testing.T) {
	ctx := context.Background()
	engine, _, walletService := setupTestEngine(t, true)

	order, _, err := engine.CreatePaymentOrder(ctx, "user_sim", "pkg_starter", 0, "INR", "simulated")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	completedOrder, tx, err := engine.SimulatePaymentCompletion(ctx, "user_sim", order.ID, true)
	if err != nil {
		t.Fatalf("unexpected error simulating payment completion: %v", err)
	}
	if completedOrder.Status != billing.PaymentStatusSucceeded {
		t.Errorf("expected SUCCEEDED status, got %s", completedOrder.Status)
	}
	if tx.Amount != 9900000 {
		t.Errorf("expected 9900000 micro-paise, got %d", tx.Amount)
	}

	wallet, _ := walletService.GetWallet(ctx, "user_sim")
	if wallet.Balance != 9900000 {
		t.Errorf("expected wallet balance 9900000, got %d", wallet.Balance)
	}
}

type mockInvalidProvider struct {
	name            string
	returnedOrderID string
}

func (m *mockInvalidProvider) Name() string      { return m.name }
func (m *mockInvalidProvider) IsAvailable() bool { return true }
func (m *mockInvalidProvider) CreateOrder(ctx context.Context, req ProviderOrderRequest) (*ProviderOrderResponse, error) {
	return &ProviderOrderResponse{
		ProviderName:    m.name,
		ProviderOrderID: m.returnedOrderID,
		AmountMinor:     req.AmountMinor,
		Currency:        req.Currency,
	}, nil
}

func TestPaymentEngine_CreateOrderRejectsInvalidProviderOrderID(t *testing.T) {
	ctx := context.Background()
	engine, _, walletService := setupTestEngine(t, true)
	walletService.FeeEngine().RegisterRule(billing.FeeRuleSet{
		Provider:       "bad_prov",
		PaymentMethod:  "default",
		RuleVersion:    "test-bad-prov-v1",
		Active:         true,
		IsTestSchedule: true,
		DisclosedLabel: "Test bad_prov rule",
	})

	badIDs := []string{"", "   ", "  order_sp  ", strings.Repeat("z", 130), "pay_order_reserved"}

	for _, badID := range badIDs {
		p := &mockInvalidProvider{name: "bad_prov", returnedOrderID: badID}
		engine.RegisterProvider(p)

		_, _, err := engine.CreatePaymentOrder(ctx, "user_1", "pkg_starter", 0, "INR", "bad_prov")
		if !errors.Is(err, billing.ErrInvalidPaymentOrder) {
			t.Fatalf("expected ErrInvalidPaymentOrder for provider order ID %q, got %v", badID, err)
		}
	}
}

// ambiguousRepoWrapper wraps a billing.Repository to simulate ambiguous reference resolution
// during payment settlement tests without needing any production validation bypasses.
type ambiguousRepoWrapper struct {
	billing.Repository
	ambiguousRef string
}

func (w *ambiguousRepoWrapper) GetPaymentByOrderID(ctx context.Context, orderID string) (*billing.Payment, error) {
	if orderID == w.ambiguousRef {
		return nil, billing.ErrAmbiguousPaymentOrder
	}
	return w.Repository.GetPaymentByOrderID(ctx, orderID)
}

func (w *ambiguousRepoWrapper) ClaimPaymentOrderForSettlement(ctx context.Context, orderID, paymentID string) (*billing.Payment, error) {
	if orderID == w.ambiguousRef {
		return nil, billing.ErrAmbiguousPaymentOrder
	}
	return w.Repository.ClaimPaymentOrderForSettlement(ctx, orderID, paymentID)
}

func TestPaymentEngine_AmbiguousOrderReference_RejectionAndZeroCredits(t *testing.T) {
	ctx := context.Background()
	baseRepo := billing.NewMemoryRepository()
	walletService := billing.NewWalletService(baseRepo, nil)
	fakeRepo := &ambiguousRepoWrapper{
		Repository:   baseRepo,
		ambiguousRef: "shared_collision",
	}
	engine := NewPaymentEngine(fakeRepo, walletService, true)

	// ProcessVerifiedPayment with ambiguous reference "shared_collision" must fail with ErrAmbiguousPaymentOrder
	_, _, err := engine.ProcessVerifiedPayment(ctx, "simulated", "shared_collision", "token_ambig", 9900, "INR", nil)
	if !errors.Is(err, billing.ErrAmbiguousPaymentOrder) {
		t.Fatalf("expected ErrAmbiguousPaymentOrder, got %v", err)
	}

	// Verify ZERO credits were awarded to either user (wallets remain uncredited or uncreated)
	walletA, errA := walletService.GetWallet(ctx, "user_A")
	if errA == nil && walletA != nil && walletA.Balance != 0 {
		t.Fatalf("expected user_A wallet balance 0, got %d", walletA.Balance)
	}
	walletB, errB := walletService.GetWallet(ctx, "user_B")
	if errB == nil && walletB != nil && walletB.Balance != 0 {
		t.Fatalf("expected user_B wallet balance 0, got %d", walletB.Balance)
	}
}
