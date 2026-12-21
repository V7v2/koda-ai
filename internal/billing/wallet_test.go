package billing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
)

func TestWalletCreationAndDefaults(t *testing.T) {
	repo := NewMemoryRepository()
	ctx := context.Background()

	w, err := repo.GetOrCreateWallet(ctx, "user_101")
	if err != nil {
		t.Fatalf("unexpected error creating wallet: %v", err)
	}

	if w.UserID != "user_101" {
		t.Errorf("expected userId user_101, got %s", w.UserID)
	}
	if w.Balance != 0 {
		t.Errorf("expected initial balance 0, got %d", w.Balance)
	}
	if w.ReservedBalance != 0 {
		t.Errorf("expected initial reserved balance 0, got %d", w.ReservedBalance)
	}
	if w.AvailableBalance() != 0 {
		t.Errorf("expected available balance 0, got %d", w.AvailableBalance())
	}
}

func TestWalletTopUpAndDeduction(t *testing.T) {
	repo := NewMemoryRepository()
	svc := NewWalletService(repo, nil)
	ctx := context.Background()

	// 1. Top Up
	tx, err := svc.TopUp(ctx, "user_101", 5000, "ord_1", "Purchased 5000 credits", nil)
	if err != nil {
		t.Fatalf("top up failed: %v", err)
	}
	if tx.Amount != 5000 {
		t.Errorf("expected amount 5000, got %d", tx.Amount)
	}
	if tx.BalanceAfter != 5000 {
		t.Errorf("expected balance after 5000, got %d", tx.BalanceAfter)
	}

	w, _ := svc.GetWallet(ctx, "user_101")
	if w.Balance != 5000 || w.AvailableBalance() != 5000 {
		t.Fatalf("expected balance 5000, got %d", w.Balance)
	}

	// 2. Reject negative top-up
	if _, err := svc.TopUp(ctx, "user_101", -500, "ord_bad", "Invalid", nil); err != ErrInvalidAmount {
		t.Errorf("expected ErrInvalidAmount on negative top-up, got %v", err)
	}
}

func TestReservationLifecycle(t *testing.T) {
	repo := NewMemoryRepository()
	svc := NewWalletService(repo, nil)
	ctx := context.Background()

	_, _ = svc.TopUp(ctx, "user_101", 100, "ord_1", "Seed 100 credits", nil)

	// 1. Reserve 60 credits
	resTx, err := svc.Reserve(ctx, "user_101", 60, "req_1", "Reserve for GPT-4o")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}
	if resTx.ReservedAfter != 60 {
		t.Errorf("expected reserved 60, got %d", resTx.ReservedAfter)
	}

	w, _ := svc.GetWallet(ctx, "user_101")
	if w.Balance != 100 {
		t.Errorf("expected total balance 100, got %d", w.Balance)
	}
	if w.AvailableBalance() != 40 {
		t.Errorf("expected available balance 40, got %d", w.AvailableBalance())
	}

	// 2. Second reservation attempting 50 credits must fail (only 40 available)
	_, err = svc.Reserve(ctx, "user_101", 50, "req_2", "Second reservation")
	if err != ErrInsufficientBalance {
		t.Fatalf("expected ErrInsufficientBalance, got %v", err)
	}

	// 3. Settle reservation: actual consumption was only 25 credits
	capTx, err := svc.Settle(ctx, "user_101", resTx.ID, 25, "req_1", "Settled 25 credits")
	if err != nil {
		t.Fatalf("settle failed: %v", err)
	}
	if capTx.Amount != -25 {
		t.Errorf("expected capture amount -25, got %d", capTx.Amount)
	}
	if capTx.BalanceAfter != 75 {
		t.Errorf("expected balance after 75, got %d", capTx.BalanceAfter)
	}
	if capTx.ReservedAfter != 0 {
		t.Errorf("expected reserved after 0, got %d", capTx.ReservedAfter)
	}

	w, _ = svc.GetWallet(ctx, "user_101")
	if w.Balance != 75 || w.AvailableBalance() != 75 {
		t.Errorf("expected final available 75, got %d", w.AvailableBalance())
	}

	// 4. Double settlement with different amount must fail
	_, err = svc.Settle(ctx, "user_101", resTx.ID, 10, "req_1", "Duplicate settle")
	if !errors.Is(err, ErrSettlementAmountMismatch) && !errors.Is(err, ErrInvalidReservation) {
		t.Errorf("expected ErrSettlementAmountMismatch or ErrInvalidReservation on double settle with different amount, got %v", err)
	}
}

func TestReservationRelease(t *testing.T) {
	repo := NewMemoryRepository()
	svc := NewWalletService(repo, nil)
	ctx := context.Background()

	_, _ = svc.TopUp(ctx, "user_101", 200, "ord_1", "Seed", nil)

	// Reserve 80
	resTx, err := svc.Reserve(ctx, "user_101", 80, "req_stream", "Reserve for stream")
	if err != nil {
		t.Fatalf("reserve failed: %v", err)
	}

	w, _ := svc.GetWallet(ctx, "user_101")
	if w.AvailableBalance() != 120 {
		t.Errorf("expected available 120, got %d", w.AvailableBalance())
	}

	// Request cancelled / provider error -> Release reservation
	relTx, err := svc.Release(ctx, "user_101", resTx.ID, "req_stream", "Stream interrupted: released")
	if err != nil {
		t.Fatalf("release failed: %v", err)
	}
	if relTx.TransactionType != TxRelease {
		t.Errorf("expected TxRelease, got %v", relTx.TransactionType)
	}

	w, _ = svc.GetWallet(ctx, "user_101")
	if w.Balance != 200 || w.AvailableBalance() != 200 {
		t.Errorf("expected available 200 after release, got %d", w.AvailableBalance())
	}
}

func TestRefundAndAdjustment(t *testing.T) {
	repo := NewMemoryRepository()
	svc := NewWalletService(repo, nil)
	ctx := context.Background()

	_, _ = svc.TopUp(ctx, "user_101", 100, "ord_1", "Seed", nil)

	// Promotional / goodwill credit (distinct from payment refund)
	gwTx, err := svc.GrantGoodwillCredit(ctx, "user_101", 50, "gw_1", "Promotional goodwill credit")
	if err != nil {
		t.Fatalf("goodwill credit failed: %v", err)
	}
	if gwTx.TransactionType != TxGoodwillCredit {
		t.Errorf("expected transaction type %s, got %s", TxGoodwillCredit, gwTx.TransactionType)
	}
	if gwTx.BalanceAfter != 150 {
		t.Errorf("expected balance 150, got %d", gwTx.BalanceAfter)
	}

	// Negative Adjustment
	adjTx, err := svc.Adjust(ctx, "user_101", -30, "adj_1", "Correction")
	if err != nil {
		t.Fatalf("adjust failed: %v", err)
	}
	if adjTx.BalanceAfter != 120 {
		t.Errorf("expected balance 120, got %d", adjTx.BalanceAfter)
	}

	// Excessive Negative Adjustment must fail
	_, err = svc.Adjust(ctx, "user_101", -200, "adj_bad", "Excessive")
	if err != ErrInsufficientBalance {
		t.Errorf("expected ErrInsufficientBalance, got %v", err)
	}
}

func TestConcurrentReservationsSafety(t *testing.T) {
	repo := NewMemoryRepository()
	svc := NewWalletService(repo, nil)
	ctx := context.Background()

	// User has 100 credits
	_, _ = svc.TopUp(ctx, "user_concurrent", 100, "ord_seed", "Seed", nil)

	var wg sync.WaitGroup
	successCount := 0
	failCount := 0
	var mu sync.Mutex

	// Launch two concurrent requests, each attempting to reserve 60 credits
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := svc.Reserve(ctx, "user_concurrent", 60, fmt.Sprintf("req_conc_%d", idx), "Concurrent request")
			mu.Lock()
			if err == nil {
				successCount++
			} else if err == ErrInsufficientBalance {
				failCount++
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	if successCount != 1 || failCount != 1 {
		t.Fatalf("expected exactly 1 success and 1 insufficient balance error, got %d successes and %d failures", successCount, failCount)
	}

	w, _ := svc.GetWallet(ctx, "user_concurrent")
	if w.ReservedBalance != 60 || w.AvailableBalance() != 40 {
		t.Errorf("expected reserved 60, available 40; got reserved=%d, avail=%d", w.ReservedBalance, w.AvailableBalance())
	}
}

func TestPricingEngineCalculations(t *testing.T) {
	pe := NewPricingEngine()
	fx, err := NewReferenceFXSnapshot(8500, 0, "test_fx") // 1 USD = Rs 85.00
	if err != nil {
		t.Fatalf("create fx: %v", err)
	}

	// 1. Diagnostic Sandbox: Always 0 (even without FX)
	sbMax, err := pe.CalculateMaxReservationStrict("koda-sandbox", "koda-diagnostic-v1", 1000, nil)
	if err != nil || sbMax != 0 {
		t.Errorf("expected sandbox max reservation 0 and nil err, got %d, %v", sbMax, err)
	}
	sbActual, _, _, err := pe.CalculateUsageChargeWithFX("koda-sandbox", "koda-diagnostic-v1", 1000, 500, 0, nil)
	if err != nil || sbActual != 0 {
		t.Errorf("expected sandbox actual charge 0 and nil err, got %d, %v", sbActual, err)
	}

	// 2. Paid model without FX fails closed with ErrFXSnapshotRequired
	if _, _, _, err := pe.CalculateUsageChargeWithFX("gemini", "gemini-2.0-flash", 500, 200, 0, nil); !errors.Is(err, ErrFXSnapshotRequired) {
		t.Errorf("expected ErrFXSnapshotRequired when fx is nil, got %v", err)
	}

	// 3. Gemini 2.0 Flash: input=$0.10/M (100_000 microUSD), output=$0.40/M (400_000 microUSD), markup=0%
	// 500 input tokens = 50,000 nanoUSD; 200 output tokens = 80,000 nanoUSD -> 130,000 nanoUSD
	// At ₹85/USD (8,500,000 micro-paise/USD): ceil(130,000 * 8,500,000 / 1e9) = ceil(1105) = 1105 micro-paise
	gCharge, gNano, ver, err := pe.CalculateUsageChargeWithFX("gemini", "gemini-2.0-flash", 500, 200, 0, fx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gNano != 130000 {
		t.Errorf("expected 130000 nanoUSD wholesale cost, got %d", gNano)
	}
	if gCharge != 1105 {
		t.Errorf("expected 1105 micro-paise exact pass-through charge, got %d", gCharge)
	}
	if ver != CurrentPricingVersion {
		t.Errorf("expected pricing version %s, got %s", CurrentPricingVersion, ver)
	}

	// 4. High volume turn: GPT-4o input=$2.50/M, output=$10.00/M, markup=0%
	// 10,000 input tokens = $0.025 (25,000,000 nanoUSD); 2,000 output tokens = $0.020 (20,000,000 nanoUSD)
	// Total = $0.045 (45,000,000 nanoUSD) -> at ₹85/USD = 0.045 * 8,500,000 = 382,500 micro-paise (₹3.825)
	gptCharge, gptNano, _, err := pe.CalculateUsageChargeWithFX("openai", "gpt-4o", 10000, 2000, 0, fx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gptNano != 45000000 {
		t.Errorf("expected 45000000 nanoUSD, got %d", gptNano)
	}
	if gptCharge != 382500 {
		t.Errorf("expected 382500 micro-paise exact pass-through charge for 10k/2k GPT-4o turn, got %d", gptCharge)
	}
}

func TestRefundSemanticsAndConsistency(t *testing.T) {
	ctx := context.Background()

	// 1. In-memory repository goodwill credit vs reversal semantics
	memRepo := NewMemoryRepository()
	_, err := memRepo.GrantGoodwillCredit(ctx, "user_nonexistent", 100, "gw_1", "Goodwill non-existent")
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound for non-existent wallet goodwill credit, got: %v", err)
	}

	_, _ = memRepo.GetOrCreateWallet(ctx, "user_refund_test")
	_, err = memRepo.GrantGoodwillCredit(ctx, "user_refund_test", 0, "gw_0", "Zero amount")
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount for 0 goodwill credit, got: %v", err)
	}
	_, err = memRepo.GrantGoodwillCredit(ctx, "user_refund_test", -50, "gw_neg", "Negative amount")
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount for negative goodwill credit, got: %v", err)
	}

	tx, err := memRepo.GrantGoodwillCredit(ctx, "user_refund_test", 500, "gw_valid", "Valid goodwill credit")
	if err != nil {
		t.Fatalf("unexpected error on valid goodwill credit: %v", err)
	}
	if tx.TransactionType != TxGoodwillCredit {
		t.Fatalf("expected TransactionType %s, got: %s", TxGoodwillCredit, tx.TransactionType)
	}
	if tx.Amount != 500 {
		t.Fatalf("expected goodwill amount 500, got: %d", tx.Amount)
	}

	// Reversal deducts without pretending to be an AI credit refund
	revTx, err := memRepo.ReverseWalletCredit(ctx, "user_refund_test", 200, "gw_valid", "rev_valid", "Valid reversal")
	if err != nil {
		t.Fatalf("unexpected error on valid reversal: %v", err)
	}
	if revTx.TransactionType != TxReversal || revTx.Amount != -200 || revTx.BalanceAfter != 300 {
		t.Fatalf("unexpected reversal result: %+v", revTx)
	}

	// 2. PostgreSQL unconfigured safety check
	pgRepo := NewPostgresRepository(nil)
	_, err = pgRepo.GrantGoodwillCredit(ctx, "user_refund_test", 500, "gw_pg", "PG goodwill without db")
	if !errors.Is(err, ErrPostgresUnconfigured) {
		t.Fatalf("expected ErrPostgresUnconfigured on nil db, got: %v", err)
	}
}

func TestTopUpIdempotencyAndConflict(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	// 1. Initial TopUp
	tx1, err := repo.TopUpWallet(ctx, "user_idemp", 1000, "ref_pay_abc", "First grant", nil)
	if err != nil {
		t.Fatalf("unexpected error on first topup: %v", err)
	}
	if tx1.Amount != 1000 {
		t.Fatalf("expected amount 1000, got %d", tx1.Amount)
	}

	w, _ := repo.GetOrCreateWallet(ctx, "user_idemp")
	if w.Balance != 1000 {
		t.Fatalf("expected balance 1000, got %d", w.Balance)
	}

	// 2. Exact match retry (idempotent replay)
	tx2, err := repo.TopUpWallet(ctx, "user_idemp", 1000, "ref_pay_abc", "First grant retry", nil)
	if err != nil {
		t.Fatalf("unexpected error on idempotent topup replay: %v", err)
	}
	if tx2.ID != tx1.ID {
		t.Fatalf("expected replayed transaction ID %s, got %s", tx1.ID, tx2.ID)
	}

	w, _ = repo.GetOrCreateWallet(ctx, "user_idemp")
	if w.Balance != 1000 {
		t.Fatalf("expected balance to remain 1000 after idempotent retry, got %d", w.Balance)
	}

	// 3. Conflict: same reference with different amount
	_, err = repo.TopUpWallet(ctx, "user_idemp", 2000, "ref_pay_abc", "Conflicting amount", nil)
	if !errors.Is(err, ErrDuplicateReferenceConflict) {
		t.Fatalf("expected ErrDuplicateReferenceConflict on amount mismatch, got: %v", err)
	}

	// 4. Conflict: same reference with different user
	_, err = repo.TopUpWallet(ctx, "user_other", 1000, "ref_pay_abc", "Conflicting user", nil)
	if !errors.Is(err, ErrDuplicateReferenceConflict) {
		t.Fatalf("expected ErrDuplicateReferenceConflict on user mismatch, got: %v", err)
	}

	// 5. Unreferenced top-ups (empty or whitespace ref) do not conflict and are discrete
	tx3, err := repo.TopUpWallet(ctx, "user_idemp", 500, "", "No ref 1", nil)
	if err != nil {
		t.Fatalf("unexpected error on unreferenced topup: %v", err)
	}
	tx4, err := repo.TopUpWallet(ctx, "user_idemp", 500, "   ", "No ref 2", nil)
	if err != nil {
		t.Fatalf("unexpected error on whitespace ref topup: %v", err)
	}
	if tx3.ID == tx4.ID {
		t.Fatalf("unreferenced topups should generate distinct transactions")
	}

	w, _ = repo.GetOrCreateWallet(ctx, "user_idemp")
	if w.Balance != 2000 {
		t.Fatalf("expected balance 2000, got %d", w.Balance)
	}
}

func TestSafeArithmeticAndBoundaries(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	// 1. TopUp overflow
	_, err := repo.TopUpWallet(ctx, "user_overflow", math.MaxInt64-100, "ref_big", "Big seed", nil)
	if err != nil {
		t.Fatalf("unexpected error on big seed: %v", err)
	}

	_, err = repo.TopUpWallet(ctx, "user_overflow", 200, "ref_over", "Overflowing topup", nil)
	if !errors.Is(err, ErrBalanceOverflow) {
		t.Fatalf("expected ErrBalanceOverflow on TopUp, got: %v", err)
	}

	// 2. Reserve with excessive balance
	_, err = repo.ReserveCredits(ctx, "user_overflow", math.MaxInt64, "res_over", "Excessive reserve")
	if !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected ErrInsufficientBalance on excessive Reserve, got: %v", err)
	}

	// 3. Goodwill credit overflow
	_, err = repo.GrantGoodwillCredit(ctx, "user_overflow", 200, "gw_over", "Overflowing goodwill credit")
	if !errors.Is(err, ErrBalanceOverflow) {
		t.Fatalf("expected ErrBalanceOverflow on GrantGoodwillCredit, got: %v", err)
	}

	// 4. Adjust positive overflow
	_, err = repo.AdjustWallet(ctx, "user_overflow", 200, "adj_over", "Overflowing adjust")
	if !errors.Is(err, ErrBalanceOverflow) {
		t.Fatalf("expected ErrBalanceOverflow on positive Adjust, got: %v", err)
	}

	// 5. Adjust MinInt64 underflow boundary
	_, err = repo.AdjustWallet(ctx, "user_overflow", math.MinInt64, "adj_min", "MinInt64 adjust")
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on MinInt64 Adjust, got: %v", err)
	}

	// 6. Non-positive amount validations across methods
	if _, err := repo.TopUpWallet(ctx, "user_overflow", 0, "ref_0", "Zero", nil); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on 0 TopUp, got: %v", err)
	}
	if _, err := repo.TopUpWallet(ctx, "user_overflow", -10, "ref_neg", "Neg", nil); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on negative TopUp, got: %v", err)
	}
	if _, err := repo.ReserveCredits(ctx, "user_overflow", 0, "res_0", "Zero"); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on 0 Reserve, got: %v", err)
	}
	if _, err := repo.ReserveCredits(ctx, "user_overflow", -10, "res_neg", "Neg"); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on negative Reserve, got: %v", err)
	}
	if _, err := repo.AdjustWallet(ctx, "user_overflow", 0, "adj_0", "Zero"); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount on 0 Adjust, got: %v", err)
	}
}

// Case A — identical concurrent requests (at least 20 goroutines with synchronization barrier)
func TestConcurrentTopUpIdempotency_CaseA_20IdenticalWorkers(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	const workers = 20
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]*WalletTransaction, workers)
	errs := make([]error, workers)

	const targetUser = "user_20_identical"
	const targetAmount = int64(750)
	const sharedRef = "ref_shared_20_identical"

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate // Synchronized release barrier
			results[idx], errs[idx] = repo.TopUpWallet(ctx, targetUser, targetAmount, sharedRef, "Identical topup", nil)
		}(i)
	}

	// Release all 20 goroutines simultaneously
	close(startGate)
	wg.Wait()

	var winnerTxID string
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed unexpectedly: %v", i, errs[i])
		}
		if results[i] == nil {
			t.Fatalf("worker %d returned nil transaction", i)
		}
		if winnerTxID == "" {
			winnerTxID = results[i].ID
		} else if results[i].ID != winnerTxID {
			t.Fatalf("worker %d got divergent transaction ID: expected %s, got %s", i, winnerTxID, results[i].ID)
		}
		if results[i].Amount != targetAmount {
			t.Fatalf("worker %d got divergent amount: expected %d, got %d", i, targetAmount, results[i].Amount)
		}
	}

	w, err := repo.GetOrCreateWallet(ctx, targetUser)
	if err != nil {
		t.Fatalf("failed to get wallet: %v", err)
	}
	if w.Balance != targetAmount {
		t.Fatalf("expected balance to be credited exactly once (%d), but got %d", targetAmount, w.Balance)
	}

	txs, err := repo.ListTransactions(ctx, targetUser, 100)
	if err != nil {
		t.Fatalf("failed to list transactions: %v", err)
	}
	if len(txs) != 1 {
		t.Fatalf("expected exactly 1 transaction in ledger, got %d", len(txs))
	}
	if txs[0].ID != winnerTxID {
		t.Fatalf("ledger transaction ID %s does not match winner %s", txs[0].ID, winnerTxID)
	}
}

// Case B — conflicting concurrent requests (at least 20 goroutines with synchronization barrier)
func TestConcurrentTopUpIdempotency_CaseB_20ConflictingWorkers(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	const workers = 20
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]*WalletTransaction, workers)
	errs := make([]error, workers)

	const sharedRef = "ref_shared_20_conflicting"

	// Workers attempt different amounts (100, 200, 300, ...) or different users
	for i := 0; i < workers; i++ {
		wg.Add(1)
		user := fmt.Sprintf("user_conflict_%d", i%2)
		amt := int64(100 * (i + 1))
		go func(idx int, u string, a int64) {
			defer wg.Done()
			<-startGate // Synchronized release barrier
			results[idx], errs[idx] = repo.TopUpWallet(ctx, u, a, sharedRef, fmt.Sprintf("Conflict %d", idx), nil)
		}(i, user, amt)
	}

	close(startGate)
	wg.Wait()

	var winnerIdx = -1
	var conflictCount = 0
	for i := 0; i < workers; i++ {
		if errs[i] == nil {
			if winnerIdx == -1 {
				winnerIdx = i
			} else {
				t.Fatalf("multiple conflicting workers succeeded: worker %d and worker %d", winnerIdx, i)
			}
		} else {
			if !errors.Is(errs[i], ErrDuplicateReferenceConflict) {
				t.Fatalf("worker %d failed with unexpected error (expected ErrDuplicateReferenceConflict): %v", i, errs[i])
			}
			conflictCount++
		}
	}

	if winnerIdx == -1 {
		t.Fatal("expected exactly 1 winning transaction among conflicting workers, got 0")
	}
	if conflictCount != workers-1 {
		t.Fatalf("expected %d conflict rejections, got %d", workers-1, conflictCount)
	}

	winnerTx := results[winnerIdx]
	w, err := repo.GetOrCreateWallet(ctx, winnerTx.UserID)
	if err != nil {
		t.Fatalf("failed to get winning wallet: %v", err)
	}
	if w.Balance != winnerTx.Amount {
		t.Fatalf("winning wallet balance (%d) does not match winning transaction amount (%d)", w.Balance, winnerTx.Amount)
	}
}

// Case C — retry after completion
func TestTopUpRetryAfterCompletion(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()

	const user = "user_retry_test"
	const amount = int64(1500)
	const ref = "ref_completed_retry"

	// 1. Initial successful top-up
	initialTx, err := repo.TopUpWallet(ctx, user, amount, ref, "Initial topup", nil)
	if err != nil {
		t.Fatalf("initial topup failed: %v", err)
	}

	w, _ := repo.GetOrCreateWallet(ctx, user)
	if w.Balance != amount {
		t.Fatalf("expected balance %d, got %d", amount, w.Balance)
	}

	// 2. Retry with exact same parameters
	retryTx, err := repo.TopUpWallet(ctx, user, amount, ref, "Retry identical", nil)
	if err != nil {
		t.Fatalf("retry identical failed: %v", err)
	}
	if retryTx.ID != initialTx.ID {
		t.Fatalf("expected identical transaction ID %s, got %s", initialTx.ID, retryTx.ID)
	}

	// Verify no additional credit occurred
	w, _ = repo.GetOrCreateWallet(ctx, user)
	if w.Balance != amount {
		t.Fatalf("expected balance to remain %d, but got %d", amount, w.Balance)
	}

	// 3. Retry with conflicting amount
	_, err = repo.TopUpWallet(ctx, user, amount+500, ref, "Retry conflicting amount", nil)
	if !errors.Is(err, ErrDuplicateReferenceConflict) {
		t.Fatalf("expected ErrDuplicateReferenceConflict on amount mismatch, got: %v", err)
	}

	// 4. Retry with conflicting user
	_, err = repo.TopUpWallet(ctx, "user_other", amount, ref, "Retry conflicting user", nil)
	if !errors.Is(err, ErrDuplicateReferenceConflict) {
		t.Fatalf("expected ErrDuplicateReferenceConflict on user mismatch, got: %v", err)
	}

	// Verify balance still unchanged
	w, _ = repo.GetOrCreateWallet(ctx, user)
	if w.Balance != amount {
		t.Fatalf("expected balance to remain %d, but got %d", amount, w.Balance)
	}
}


// --- Phase 1C.1 Tests: Wallet Accounting and Reservation Invariants ---

func assertWalletInvariants(t *testing.T, w *Wallet, expectedBal, expectedRes int64) {
	t.Helper()
	if w.Balance < 0 {
		t.Fatalf("invariant broken: balance is negative: %d", w.Balance)
	}
	if w.ReservedBalance < 0 {
		t.Fatalf("invariant broken: reserved_balance is negative: %d", w.ReservedBalance)
	}
	if w.ReservedBalance > w.Balance {
		t.Fatalf("invariant broken: reserved_balance (%d) exceeds balance (%d)", w.ReservedBalance, w.Balance)
	}
	if expectedBal >= 0 && w.Balance != expectedBal {
		t.Fatalf("expected balance %d, got %d", expectedBal, w.Balance)
	}
	if expectedRes >= 0 && w.ReservedBalance != expectedRes {
		t.Fatalf("expected reserved balance %d, got %d", expectedRes, w.ReservedBalance)
	}
}

func TestPhase1C_SettlementCalculations(t *testing.T) {
	ctx := context.Background()

	// 1. Actual charge below reservation
	t.Run("ChargeBelowReservation", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u1", 2000, "top_1", "Seed", nil)

		res, err := svc.Reserve(ctx, "u1", 1000, "res_1", "Reserve 1000")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}
		// A = 600, R = 1000 -> collected = 600, released = 400, deficit = 0
		capTx, err := svc.Settle(ctx, "u1", res.ID, 600, "set_1", "Settled 600")
		if err != nil {
			t.Fatalf("settle failed: %v", err)
		}
		if capTx.Amount != -600 {
			t.Errorf("expected capTx.Amount -600, got %d", capTx.Amount)
		}
		if capTx.BalanceAfter != 1400 {
			t.Errorf("expected BalanceAfter 1400, got %d", capTx.BalanceAfter)
		}
		if capTx.ReservedAfter != 0 {
			t.Errorf("expected ReservedAfter 0, got %d", capTx.ReservedAfter)
		}
		if capTx.Metadata["actualChargeCredits"] != int64(600) {
			t.Errorf("expected actualChargeCredits 600, got %v", capTx.Metadata["actualChargeCredits"])
		}
		if capTx.Metadata["collectedCredits"] != int64(600) {
			t.Errorf("expected collectedCredits 600, got %v", capTx.Metadata["collectedCredits"])
		}
		if capTx.Metadata["deficitCredits"] != int64(0) {
			t.Errorf("expected deficitCredits 0, got %v", capTx.Metadata["deficitCredits"])
		}
		if capTx.Metadata["releasedCredits"] != int64(400) {
			t.Errorf("expected releasedCredits 400, got %v", capTx.Metadata["releasedCredits"])
		}
		w, _ := svc.GetWallet(ctx, "u1")
		assertWalletInvariants(t, w, 1400, 0)
	})

	// 2. Actual charge exactly equal to reservation
	t.Run("ChargeExactEqualToReservation", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u2", 2000, "top_2", "Seed", nil)

		res, err := svc.Reserve(ctx, "u2", 1000, "res_2", "Reserve 1000")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}
		// A = 1000, R = 1000 -> collected = 1000, released = 0, deficit = 0
		capTx, err := svc.Settle(ctx, "u2", res.ID, 1000, "set_2", "Settled 1000")
		if err != nil {
			t.Fatalf("settle failed: %v", err)
		}
		if capTx.Amount != -1000 {
			t.Errorf("expected capTx.Amount -1000, got %d", capTx.Amount)
		}
		if capTx.BalanceAfter != 1000 || capTx.ReservedAfter != 0 {
			t.Errorf("unexpected balances: %d, %d", capTx.BalanceAfter, capTx.ReservedAfter)
		}
		if capTx.Metadata["deficitCredits"] != int64(0) || capTx.Metadata["releasedCredits"] != int64(0) {
			t.Errorf("unexpected metadata: %v", capTx.Metadata)
		}
		w, _ := svc.GetWallet(ctx, "u2")
		assertWalletInvariants(t, w, 1000, 0)
	})

	// 3. Overage with sufficient unreserved balance
	t.Run("OverageWithSufficientUnreservedBalance", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u3", 2500, "top_3", "Seed", nil)

		res, err := svc.Reserve(ctx, "u3", 1000, "res_3", "Reserve 1000")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}
		// B = 2500, S = 1000, U = 1500. A = 1800 (> 1000).
		// overage = 800 <= U (1500) -> collected = 1800, deficit = 0, released = 0.
		capTx, err := svc.Settle(ctx, "u3", res.ID, 1800, "set_3", "Settled 1800")
		if err != nil {
			t.Fatalf("settle failed: %v", err)
		}
		if capTx.Amount != -1800 {
			t.Errorf("expected Amount -1800, got %d", capTx.Amount)
		}
		if capTx.BalanceAfter != 700 || capTx.ReservedAfter != 0 {
			t.Errorf("expected balance 700, reserved 0, got bal=%d, res=%d", capTx.BalanceAfter, capTx.ReservedAfter)
		}
		if capTx.Metadata["deficitCredits"] != int64(0) {
			t.Errorf("expected deficit 0, got %v", capTx.Metadata["deficitCredits"])
		}
		if capTx.Metadata["collectedCredits"] != int64(1800) {
			t.Errorf("expected collected 1800, got %v", capTx.Metadata["collectedCredits"])
		}
		w, _ := svc.GetWallet(ctx, "u3")
		assertWalletInvariants(t, w, 700, 0)
	})

	// 4. Overage with insufficient unreserved balance
	t.Run("OverageWithInsufficientUnreservedBalance", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u4", 1200, "top_4", "Seed", nil)

		res, err := svc.Reserve(ctx, "u4", 1000, "res_4", "Reserve 1000")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}
		// B = 1200, S = 1000, U = 200. A = 2000 (> 1000).
		// overage = 1000 > U (200) -> additional = 200.
		// collected = 1000 + 200 = 1200. deficit = 2000 - 1200 = 800. released = 0.
		capTx, err := svc.Settle(ctx, "u4", res.ID, 2000, "set_4", "Settled 2000")
		if err != nil {
			t.Fatalf("settle failed: %v", err)
		}
		if capTx.Amount != -1200 {
			t.Errorf("expected Amount -1200, got %d", capTx.Amount)
		}
		if capTx.BalanceAfter != 0 || capTx.ReservedAfter != 0 {
			t.Errorf("expected balance 0, reserved 0, got bal=%d, res=%d", capTx.BalanceAfter, capTx.ReservedAfter)
		}
		if capTx.Metadata["deficitCredits"] != int64(800) {
			t.Errorf("expected deficit 800, got %v", capTx.Metadata["deficitCredits"])
		}
		if capTx.Metadata["collectedCredits"] != int64(1200) {
			t.Errorf("expected collected 1200, got %v", capTx.Metadata["collectedCredits"])
		}
		if capTx.Metadata["actualChargeCredits"] != int64(2000) {
			t.Errorf("expected actualChargeCredits 2000, got %v", capTx.Metadata["actualChargeCredits"])
		}
		w, _ := svc.GetWallet(ctx, "u4")
		assertWalletInvariants(t, w, 0, 0)
	})

	// 5. Overage while other reservations remain active (protection of backing funds)
	t.Run("OverageWhileOtherReservationsActive", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		// Total 2500 credits
		_, _ = svc.TopUp(ctx, "u5", 2500, "top_5", "Seed", nil)

		// Res1: 1000, Res2: 1000. Total reserved = 2000. Unreserved U = 500.
		res1, err := svc.Reserve(ctx, "u5", 1000, "res_5_1", "Res 1")
		if err != nil {
			t.Fatalf("res1 failed: %v", err)
		}
		_, err = svc.Reserve(ctx, "u5", 1000, "res_5_2", "Res 2")
		if err != nil {
			t.Fatalf("res2 failed: %v", err)
		}

		w, _ := svc.GetWallet(ctx, "u5")
		assertWalletInvariants(t, w, 2500, 2000)

		// Now Res1 settles with A = 2000 (overage = 1000).
		// U is ONLY 500, because 1000 is backing Res2!
		// Res1 MUST NOT consume Res2 backing funds!
		// additional = min(1000, 500) = 500.
		// collected = 1000 + 500 = 1500.
		// deficit = 2000 - 1500 = 500.
		capTx, err := svc.Settle(ctx, "u5", res1.ID, 2000, "set_5_1", "Settled Res 1 with large overage")
		if err != nil {
			t.Fatalf("settle res1 failed: %v", err)
		}

		if capTx.Amount != -1500 {
			t.Errorf("expected Amount -1500, got %d", capTx.Amount)
		}
		if capTx.BalanceAfter != 1000 {
			t.Errorf("expected BalanceAfter 1000, got %d", capTx.BalanceAfter)
		}
		if capTx.ReservedAfter != 1000 {
			t.Errorf("expected ReservedAfter 1000 (protecting Res2), got %d", capTx.ReservedAfter)
		}
		if capTx.Metadata["deficitCredits"] != int64(500) {
			t.Errorf("expected deficit 500, got %v", capTx.Metadata["deficitCredits"])
		}

		w, _ = svc.GetWallet(ctx, "u5")
		// Verify Res2 backing funds are 100% intact!
		assertWalletInvariants(t, w, 1000, 1000)
		if w.AvailableBalance() != 0 {
			t.Errorf("expected available 0, got %d", w.AvailableBalance())
		}
	})
}

func TestPhase1C_SettlementIdempotencyAndConflicts(t *testing.T) {
	ctx := context.Background()

	// 6. Identical settlement retry
	t.Run("IdenticalSettlementRetry", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_idem", 1000, "top_idem", "Seed", nil)

		res, _ := svc.Reserve(ctx, "u_idem", 500, "res_idem", "Reserve")
		cap1, err := svc.Settle(ctx, "u_idem", res.ID, 800, "set_idem_1", "Settle")
		if err != nil {
			t.Fatalf("settle 1 failed: %v", err)
		}

		wBefore, _ := svc.GetWallet(ctx, "u_idem")

		// Identical retry with actualAmount = 800
		cap2, err := svc.Settle(ctx, "u_idem", res.ID, 800, "set_idem_2", "Settle retry")
		if err != nil {
			t.Fatalf("settle 2 (retry) failed: %v", err)
		}

		if cap1.ID != cap2.ID {
			t.Errorf("expected identical capture tx ID %s, got %s", cap1.ID, cap2.ID)
		}

		wAfter, _ := svc.GetWallet(ctx, "u_idem")
		if wBefore.Balance != wAfter.Balance || wBefore.ReservedBalance != wAfter.ReservedBalance {
			t.Errorf("wallet was mutated during idempotent retry! before: %+v, after: %+v", wBefore, wAfter)
		}
	})

	// 7. Conflicting settlement retry
	t.Run("ConflictingSettlementRetry", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_conf", 1000, "top_conf", "Seed", nil)

		res, _ := svc.Reserve(ctx, "u_conf", 500, "res_conf", "Reserve")
		_, err := svc.Settle(ctx, "u_conf", res.ID, 400, "set_conf_1", "Settle 400")
		if err != nil {
			t.Fatalf("settle 1 failed: %v", err)
		}

		// Retry with different amount (450 != 400)
		_, err = svc.Settle(ctx, "u_conf", res.ID, 450, "set_conf_2", "Settle retry 450")
		if !errors.Is(err, ErrSettlementAmountMismatch) {
			t.Fatalf("expected ErrSettlementAmountMismatch, got: %v", err)
		}
	})

	// 8. Settlement after release
	t.Run("SettlementAfterReleaseRejected", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_rel", 1000, "top_rel", "Seed", nil)

		res, _ := svc.Reserve(ctx, "u_rel", 500, "res_rel", "Reserve")
		_, err := svc.Release(ctx, "u_rel", res.ID, "rel_1", "Release")
		if err != nil {
			t.Fatalf("release failed: %v", err)
		}

		// Attempt settle after release
		_, err = svc.Settle(ctx, "u_rel", res.ID, 300, "set_after_rel", "Settle")
		if !errors.Is(err, ErrReservationAlreadyReleased) {
			t.Fatalf("expected ErrReservationAlreadyReleased, got: %v", err)
		}
	})
}

func TestPhase1C_ReservationIdempotencyAndConcurrency(t *testing.T) {
	ctx := context.Background()

	// 9. Duplicate reservation request
	t.Run("DuplicateReservationRequest", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_dup", 1000, "top_dup", "Seed", nil)

		res1, err := svc.Reserve(ctx, "u_dup", 300, "ref_shared", "First reserve")
		if err != nil {
			t.Fatalf("reserve 1 failed: %v", err)
		}

		// Duplicate with same ref and same amount
		res2, err := svc.Reserve(ctx, "u_dup", 300, "ref_shared", "Duplicate reserve")
		if err != nil {
			t.Fatalf("reserve 2 failed: %v", err)
		}
		if res1.ID != res2.ID {
			t.Errorf("expected same reservation ID %s, got %s", res1.ID, res2.ID)
		}

		w, _ := svc.GetWallet(ctx, "u_dup")
		// Balance 1000, Reserved must be 300, NOT 600!
		assertWalletInvariants(t, w, 1000, 300)

		// Duplicate with conflicting amount
		_, err = svc.Reserve(ctx, "u_dup", 400, "ref_shared", "Conflicting reserve")
		if !errors.Is(err, ErrDuplicateReferenceConflict) {
			t.Errorf("expected ErrDuplicateReferenceConflict on amount mismatch, got: %v", err)
		}

		// Duplicate by another user
		_, err = svc.Reserve(ctx, "u_other", 300, "ref_shared", "Other user reserve")
		if !errors.Is(err, ErrDuplicateReferenceConflict) {
			t.Errorf("expected ErrDuplicateReferenceConflict on user mismatch, got: %v", err)
		}
	})

	// 10. Concurrent duplicate reservation requests
	t.Run("ConcurrentDuplicateReservationRequests", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_conc_dup", 1000, "top_conc_dup", "Seed", nil)

		const workers = 20
		var wg sync.WaitGroup
		results := make([]*WalletTransaction, workers)
		errs := make([]error, workers)

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				tx, err := svc.Reserve(ctx, "u_conc_dup", 250, "ref_concurrent_dup", "Concurrent reserve")
				results[idx] = tx
				errs[idx] = err
			}(i)
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("worker %d got unexpected error: %v", i, err)
			}
			if results[i].ID != results[0].ID {
				t.Fatalf("worker %d got different tx ID %s vs %s", i, results[i].ID, results[0].ID)
			}
		}

		w, _ := svc.GetWallet(ctx, "u_conc_dup")
		// Reserved balance MUST be exactly 250, NOT 250 * 20 = 5000!
		assertWalletInvariants(t, w, 1000, 250)
		if w.AvailableBalance() != 750 {
			t.Errorf("expected available 750, got %d", w.AvailableBalance())
		}
	})

	// 11. Concurrent settlements on different reservations
	t.Run("ConcurrentSettlementsDifferentReservations", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		_, _ = svc.TopUp(ctx, "u_conc_set", 10000, "top_conc_set", "Seed", nil)

		const numRes = 10
		resIDs := make([]string, numRes)
		for i := 0; i < numRes; i++ {
			res, err := svc.Reserve(ctx, "u_conc_set", 500, fmt.Sprintf("ref_multi_%d", i), "Multi reserve")
			if err != nil {
				t.Fatalf("res %d failed: %v", i, err)
			}
			resIDs[i] = res.ID
		}

		w, _ := svc.GetWallet(ctx, "u_conc_set")
		assertWalletInvariants(t, w, 10000, 5000)

		var wg sync.WaitGroup
		errs := make([]error, numRes)

		// Concurrently settle all 10 reservations
		for i := 0; i < numRes; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				actual := int64(400)
				if idx%2 == 1 {
					actual = 600
				}
				_, err := svc.Settle(ctx, "u_conc_set", resIDs[idx], actual, fmt.Sprintf("set_multi_%d", idx), "Multi settle")
				errs[idx] = err
			}(i)
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("settlement %d failed: %v", i, err)
			}
		}

		wAfter, _ := svc.GetWallet(ctx, "u_conc_set")
		// All 10 reservations resolved: reserved balance MUST be 0!
		// Total deducted: 5 * 400 + 5 * 600 = 5000.
		// Balance after: 10000 - 5000 = 5000.
		assertWalletInvariants(t, wAfter, 5000, 0)
	})
}


func TestPhase1C_ConcurrentSettleVsRelease_Memory(t *testing.T) {
	ctx := context.Background()

	// Case A: Settlement wins
	t.Run("CaseA_SettlementWins", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		const userA = "user_case_a"

		_, err := svc.TopUp(ctx, userA, 1000, "top_case_a", "Seed 1000", nil)
		if err != nil {
			t.Fatalf("topup failed: %v", err)
		}

		resTx, err := svc.Reserve(ctx, userA, 400, "ref_case_a", "Hold 400")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}

		// Settle first
		capTx, settleErr := svc.Settle(ctx, userA, resTx.ID, 300, "set_case_a", "Settle 300")
		if settleErr != nil {
			t.Fatalf("settle failed: %v", settleErr)
		}
		if capTx.Amount != -300 {
			t.Errorf("expected capTx.Amount -300, got %d", capTx.Amount)
		}

		// Concurrent/subsequent release attempt must fail with ErrReservationAlreadySettled
		_, releaseErr := svc.Release(ctx, userA, resTx.ID, "rel_case_a", "Release after settle")
		if !errors.Is(releaseErr, ErrReservationAlreadySettled) {
			t.Fatalf("expected ErrReservationAlreadySettled, got: %v", releaseErr)
		}

		w, err := svc.GetWallet(ctx, userA)
		if err != nil {
			t.Fatalf("get wallet failed: %v", err)
		}
		// Final state: one settlement (700 balance), no release, no residual hold (0)
		assertWalletInvariants(t, w, 700, 0)

		// Verify ledger contains exactly one terminal transaction (CAPTURE) for this reservation
		ledger, err := svc.ListTransactions(ctx, userA, 10)
		if err != nil {
			t.Fatalf("list transactions failed: %v", err)
		}
		termCount := 0
		for _, tx := range ledger {
			if (tx.TransactionType == TxCapture || tx.TransactionType == TxRelease) && tx.Metadata != nil && tx.Metadata["reserveTxId"] == resTx.ID {
				termCount++
				if tx.TransactionType != TxCapture {
					t.Errorf("expected TxCapture, got %v", tx.TransactionType)
				}
			}
		}
		if termCount != 1 {
			t.Errorf("expected exactly 1 terminal transaction, got %d", termCount)
		}
	})

	// Case B: Release wins
	t.Run("CaseB_ReleaseWins", func(t *testing.T) {
		repo := NewMemoryRepository()
		svc := NewWalletService(repo, nil)
		const userB = "user_case_b"

		_, err := svc.TopUp(ctx, userB, 1000, "top_case_b", "Seed 1000", nil)
		if err != nil {
			t.Fatalf("topup failed: %v", err)
		}

		resTx, err := svc.Reserve(ctx, userB, 400, "ref_case_b", "Hold 400")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}

		// Release first
		relTx, releaseErr := svc.Release(ctx, userB, resTx.ID, "rel_case_b", "Release")
		if releaseErr != nil {
			t.Fatalf("release failed: %v", releaseErr)
		}
		if relTx.TransactionType != TxRelease {
			t.Errorf("expected TxRelease, got %v", relTx.TransactionType)
		}

		// Concurrent/subsequent settle attempt must fail with ErrReservationAlreadyReleased
		_, settleErr := svc.Settle(ctx, userB, resTx.ID, 300, "set_case_b", "Settle after release")
		if !errors.Is(settleErr, ErrReservationAlreadyReleased) {
			t.Fatalf("expected ErrReservationAlreadyReleased, got: %v", settleErr)
		}

		w, err := svc.GetWallet(ctx, userB)
		if err != nil {
			t.Fatalf("get wallet failed: %v", err)
		}
		// Final state: one release, no settlement, balance intact (1000), no residual hold (0)
		assertWalletInvariants(t, w, 1000, 0)

		// Verify ledger contains exactly one terminal transaction (RELEASE) for this reservation
		ledger, err := svc.ListTransactions(ctx, userB, 10)
		if err != nil {
			t.Fatalf("list transactions failed: %v", err)
		}
		termCount := 0
		for _, tx := range ledger {
			if (tx.TransactionType == TxCapture || tx.TransactionType == TxRelease) && tx.Metadata != nil && tx.Metadata["reserveTxId"] == resTx.ID {
				termCount++
				if tx.TransactionType != TxRelease {
					t.Errorf("expected TxRelease, got %v", tx.TransactionType)
				}
			}
		}
		if termCount != 1 {
			t.Errorf("expected exactly 1 terminal transaction, got %d", termCount)
		}
	})

	// Uncoordinated concurrent races with start barrier
	t.Run("UncoordinatedRaceTrials", func(t *testing.T) {
		const trials = 50
		settleWins := 0
		releaseWins := 0

		for trial := 0; trial < trials; trial++ {
			repo := NewMemoryRepository()
			svc := NewWalletService(repo, nil)
			userID := fmt.Sprintf("user_race_%d", trial)

			_, err := svc.TopUp(ctx, userID, 1000, fmt.Sprintf("top_%d", trial), "Seed", nil)
			if err != nil {
				t.Fatalf("trial %d: topup failed: %v", trial, err)
			}

			resTx, err := svc.Reserve(ctx, userID, 400, fmt.Sprintf("ref_race_%d", trial), "Hold 400")
			if err != nil {
				t.Fatalf("trial %d: reserve failed: %v", trial, err)
			}

			var startBarrier sync.WaitGroup
			startBarrier.Add(1)

			var doneBarrier sync.WaitGroup
			doneBarrier.Add(2)

			var settleTx *WalletTransaction
			var settleErr error
			var releaseTx *WalletTransaction
			var releaseErr error

			// Goroutine 1: Settle
			go func() {
				defer doneBarrier.Done()
				startBarrier.Wait()
				settleTx, settleErr = svc.Settle(ctx, userID, resTx.ID, 300, fmt.Sprintf("set_%d", trial), "Settle 300")
			}()

			// Goroutine 2: Release
			go func() {
				defer doneBarrier.Done()
				startBarrier.Wait()
				releaseTx, releaseErr = svc.Release(ctx, userID, resTx.ID, fmt.Sprintf("rel_%d", trial), "Release")
			}()

			// Release both goroutines at the exact same moment
			startBarrier.Done()
			doneBarrier.Wait()

			w, err := svc.GetWallet(ctx, userID)
			if err != nil {
				t.Fatalf("trial %d: get wallet failed: %v", trial, err)
			}

			assertWalletInvariants(t, w, -1, 0)
			if w.ReservedBalance != 0 {
				t.Fatalf("trial %d: reserved balance must be 0, got %d", trial, w.ReservedBalance)
			}

			if settleErr == nil && releaseErr != nil {
				settleWins++
				if !errors.Is(releaseErr, ErrReservationAlreadySettled) {
					t.Fatalf("trial %d: settle won, expected ErrReservationAlreadySettled on release, got: %v", trial, releaseErr)
				}
				if settleTx == nil || settleTx.TransactionType != TxCapture {
					t.Fatalf("trial %d: invalid settleTx: %v", trial, settleTx)
				}
				if w.Balance != 700 {
					t.Fatalf("trial %d: settle won, expected balance 700, got %d", trial, w.Balance)
				}
			} else if releaseErr == nil && settleErr != nil {
				releaseWins++
				if !errors.Is(settleErr, ErrReservationAlreadyReleased) {
					t.Fatalf("trial %d: release won, expected ErrReservationAlreadyReleased on settle, got: %v", trial, settleErr)
				}
				if releaseTx == nil || releaseTx.TransactionType != TxRelease {
					t.Fatalf("trial %d: invalid releaseTx: %v", trial, releaseTx)
				}
				if w.Balance != 1000 {
					t.Fatalf("trial %d: release won, expected balance 1000, got %d", trial, w.Balance)
				}
			} else {
				t.Fatalf("trial %d: invalid race outcome: settleErr=%v, releaseErr=%v", trial, settleErr, releaseErr)
			}

			ledger, err := svc.ListTransactions(ctx, userID, 100)
			if err != nil {
				t.Fatalf("trial %d: list transactions failed: %v", trial, err)
			}
			terminalCount := 0
			for _, tx := range ledger {
				if tx.TransactionType == TxCapture || tx.TransactionType == TxRelease {
					if tx.Metadata != nil && tx.Metadata["reserveTxId"] == resTx.ID {
						terminalCount++
					}
				}
			}
			if terminalCount != 1 {
				t.Fatalf("trial %d: expected exactly 1 terminal transaction, found %d", trial, terminalCount)
			}
		}

		t.Logf("Completed 50 uncoordinated race trials: Settle won %d, Release won %d", settleWins, releaseWins)
	})
}

func TestPhase1C_ReservationUniqueViolation_ErrorMapping(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "Target unique constraint name uq_wallet_transactions_reserve_ref",
			err:      errors.New("ERROR: duplicate key value violates unique constraint \"uq_wallet_transactions_reserve_ref\" (SQLSTATE 23505)"),
			expected: true,
		},
		{
			name:     "Unrelated unique constraint mentioning reference_id",
			err:      errors.New("pq: duplicate key value violates unique constraint on reference_id (SQLSTATE 23505)"),
			expected: false,
		},
		{
			name:     "Unrelated topup reference unique constraint",
			err:      errors.New("ERROR: duplicate key value violates unique constraint \"uq_wallet_transactions_topup_ref\" (SQLSTATE 23505)"),
			expected: false,
		},
		{
			name:     "Unrelated unique constraint provider_payment_id",
			err:      errors.New("ERROR: duplicate key value violates unique constraint \"payments_provider_payment_id_key\" (SQLSTATE 23505)"),
			expected: false,
		},
		{
			name:     "Unrelated unique constraint wallets_user_id",
			err:      errors.New("pq: duplicate key value violates unique constraint \"wallets_user_id_key\""),
			expected: false,
		},
		{
			name:     "Generic connection error",
			err:      errors.New("connection reset by peer"),
			expected: false,
		},
		{
			name:     "Nil error",
			err:      nil,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isReservationUniqueViolation(tt.err)
			if got != tt.expected {
				t.Fatalf("isReservationUniqueViolation(%v) = %v, want %v", tt.err, got, tt.expected)
			}
		})
	}
}
