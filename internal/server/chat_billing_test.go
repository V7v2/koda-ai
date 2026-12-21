package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

type testMockAdapter struct {
	info     domain.ProviderInfo
	models   []domain.ModelSpec
	onStream func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error)
}

func (m *testMockAdapter) Info() domain.ProviderInfo {
	return m.info
}

func (m *testMockAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, spec := range m.models {
		if spec.ID == modelID {
			return spec, true
		}
	}
	return domain.ModelSpec{}, false
}

func (m *testMockAdapter) StreamCompletion(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if m.onStream != nil {
		return m.onStream(ctx, req, onDelta)
	}
	_ = onDelta("mock answer chunk")
	if req.OnUsage != nil {
		req.OnUsage(provider.TokenUsage{
			InputTokens:  100,
			OutputTokens: 50,
			TotalTokens:  150,
			Reconciled:   false,
		})
	}
	return false, nil
}

func setupBillingTestEnv(t *testing.T) (*Server, *store.Store, *provider.Registry, string, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	cfg := config.Config{
		Host:              "127.0.0.1",
		Port:              8420,
		DataDir:           dir,
		AllowedHosts:      []string{"127.0.0.1", "example.com"},
		FXRatePaisePerUSD: 8500,
		FXSource:          "test_reference_fx",
	}

	provReg := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, provReg, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	tokA := "tok_user_a"
	tokB := "tok_user_b"
	_ = st.SaveSession(domain.UserSession{
		ID:        tokA,
		GoogleSub: "user_a",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})
	_ = st.SaveSession(domain.UserSession{
		ID:        tokB,
		GoogleSub: "user_b",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})

	// Register mock provider on gemini (supported in default pricing and capability router)
	mockAd := &testMockAdapter{
		info: domain.ProviderInfo{
			ID:                 "gemini",
			Name:               "Google Gemini Mock",
			AuthConfigured:     true,
			ImplementationMode: domain.ModeLiveHTTP,
			Models: []domain.ModelSpec{
				{
					ID:          "gemini-2.0-flash",
					ProviderID:  "gemini",
					DisplayName: "Gemini 2.0 Flash",
					Capabilities: domain.Capabilities{
						Streaming:   true,
						ToolCalling: true,
					},
				},
			},
		},
		models: []domain.ModelSpec{
			{
				ID:          "gemini-2.0-flash",
				ProviderID:  "gemini",
				DisplayName: "Gemini 2.0 Flash",
				Capabilities: domain.Capabilities{
					Streaming:   true,
					ToolCalling: true,
				},
			},
		},
	}
	provReg.RegisterAdapter("gemini", mockAd)

	return srv, st, provReg, tokA, tokB
}

// 1. Authentication and Conversation Ownership Test Suite
func TestChatAuthAndOwnership(t *testing.T) {
	srv, st, _, tokA, tokB := setupBillingTestEnv(t)
	ctx := context.Background()

	// Fund user A
	_, err := srv.WalletService().TopUp(ctx, "user_a", 10000000, "top_a", "Seed A", nil)
	if err != nil {
		t.Fatalf("top up A: %v", err)
	}

	// Create conversation for user A
	convA, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Conv A", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create conv A: %v", err)
	}

	// 1a: Unauthenticated request (no token) -> 401
	{
		payload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "hi"}`, convA.ID))
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated chat, got %d: %s", rec.Code, rec.Body.String())
		}
		// Verify zero debit
		balA, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balA.AvailableBalance() != 10000000 {
			t.Errorf("unauthenticated request debited wallet: available=%d", balA.AvailableBalance())
		}
	}

	// 1b: Valid conversation owned by User A -> 200 OK
	{
		payload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "hello user a"}`, convA.ID))
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for user A chat, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 1c: Cross-user access: User B tries to chat on User A's conversation -> 403 Forbidden
	{
		// Fund user B as well
		_, _ = srv.WalletService().TopUp(ctx, "user_b", 10000000, "top_b", "Seed B", nil)

		payload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "intruder b"}`, convA.ID))
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokB)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-user conversation access, got %d: %s", rec.Code, rec.Body.String())
		}
		balB, _ := srv.BillingRepo().GetWallet(ctx, "user_b")
		if balB.AvailableBalance() != 10000000 {
			t.Errorf("cross-user attempt debited user B wallet: available=%d", balB.AvailableBalance())
		}
	}

	// 1d: Ownerless legacy conversation -> 403 Forbidden
	{
		convLegacy, err := st.CreateConversation("proj_genesis01", "Legacy Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create legacy conv: %v", err)
		}
		payload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "legacy"}`, convLegacy.ID))
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for ownerless conversation access, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 1e: Missing conversation ID -> 400 Bad Request
	{
		payload := bytes.NewBufferString(`{"prompt": "no conversation id"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for missing conversationId, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 1f: Non-existent conversation ID -> 404 Not Found
	{
		payload := bytes.NewBufferString(`{"conversationId": "conv_does_not_exist", "prompt": "ghost"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for non-existent conversationId, got %d: %s", rec.Code, rec.Body.String())
		}
	}
}

// 2. Wallet & Billing Lifecycle Test Suite
func TestChatWalletBillingAndIdempotency(t *testing.T) {
	srv, st, provReg, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()

	conv, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Billing Conv", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create conv: %v", err)
	}

	// 2a: Insufficient balance: user has 0 credits -> 402 Payment Required
	{
		payload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "i have no money"}`, conv.ID))
		req := httptest.NewRequest(http.MethodPost, "/api/chat", payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusPaymentRequired {
			t.Fatalf("expected 402 for unfunded user, got %d: %s", rec.Code, rec.Body.String())
		}
		var errResp struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Code != "INSUFFICIENT_BALANCE" && errResp.Code != "INSUFFICIENT_CREDITS" {
			t.Errorf("expected INSUFFICIENT_BALANCE error code, got %s", errResp.Code)
		}
	}

	// Top up User A with 100,000,000 micro-paise (Rs 1,000.00) to cover normal + 5M-token overage + replay turns
	_, err = srv.WalletService().TopUp(ctx, "user_a", 100000000, "top_fund", "Fund user", nil)
	if err != nil {
		t.Fatalf("topup: %v", err)
	}

	// 2b: Successful execution with provider-reported usage
	{
		reqBody := fmt.Sprintf(`{"conversationId": %q, "prompt": "normal funded turn"}`, conv.ID)
		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}

		bal, err := srv.BillingRepo().GetWallet(ctx, "user_a")
		if err != nil {
			t.Fatalf("get balance: %v", err)
		}
		if bal.AvailableBalance() >= 100000000 {
			t.Errorf("wallet was not charged: available balance=%d", bal.AvailableBalance())
		}
		if bal.ReservedBalance != 0 {
			t.Errorf("expected 0 reserved balance after settlement, got %d", bal.ReservedBalance)
		}
	}

	// 2c: Overage settlement: actual cost exceeds initial reservation
	{
		overageAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Gemini Overage",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("large output text")
				if req.OnUsage != nil {
					// 5,000,000 output tokens to trigger huge cost
					req.OnUsage(provider.TokenUsage{
						InputTokens:  100000,
						OutputTokens: 5000000,
						TotalTokens:  5100000,
						Reconciled:   false,
					})
				}
				return false, nil
			},
		}
		provReg.RegisterAdapter("gemini", overageAd)

		balBefore, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		reqBody := fmt.Sprintf(`{"conversationId": %q, "prompt": "generate huge tokens"}`, conv.ID)
		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for overage turn, got %d: %s", rec.Code, rec.Body.String())
		}

		balAfter, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balAfter.AvailableBalance() >= balBefore.AvailableBalance() {
			t.Errorf("overage was not debited: before=%d, after=%d", balBefore.AvailableBalance(), balAfter.AvailableBalance())
		}
		if balAfter.ReservedBalance != 0 {
			t.Errorf("dangling reservation after overage settlement: %d", balAfter.ReservedBalance)
		}

		// Reset adapter for subsequent tests
		provReg.RegisterAdapter("gemini", &testMockAdapter{
			info:   domain.ProviderInfo{ID: "gemini", AuthConfigured: true},
			models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
		})
	}

	// 2d: Idempotent request replay: same idempotency key gives identical response without double debit
	{
		balBefore, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		reqBody := fmt.Sprintf(`{"conversationId": %q, "prompt": "idempotent prompt 1"}`, conv.ID)
		req1 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(reqBody))
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("X-Koda-Session-Token", tokA)
		req1.Header.Set("Idempotency-Key", "idem_key_unique_001")
		rec1 := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec1, req1)

		if rec1.Code != http.StatusOK {
			t.Fatalf("req1 failed: %d: %s", rec1.Code, rec1.Body.String())
		}
		balAfter1, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		cost := balBefore.AvailableBalance() - balAfter1.AvailableBalance()
		if cost <= 0 {
			t.Fatalf("expected positive charge for req1, got %d", cost)
		}

		// Replay exact request with same idempotency key
		req2 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(reqBody))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("X-Koda-Session-Token", tokA)
		req2.Header.Set("Idempotency-Key", "idem_key_unique_001")
		rec2 := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec2, req2)

		if rec2.Code != http.StatusOK {
			t.Fatalf("req2 failed: %d: %s", rec2.Code, rec2.Body.String())
		}
		balAfter2, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balAfter2.AvailableBalance() != balAfter1.AvailableBalance() {
			t.Errorf("double debit occurred on idempotent replay! balAfter1=%d, balAfter2=%d", balAfter1.AvailableBalance(), balAfter2.AvailableBalance())
		}
	}

	// 2e: Conflicting idempotency key -> 409 Conflict
	{
		balBefore, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		// Replay same idempotency key but different prompt
		reqConflict := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "conflicting prompt different payload"}`, conv.ID)))
		reqConflict.Header.Set("Content-Type", "application/json")
		reqConflict.Header.Set("X-Koda-Session-Token", tokA)
		reqConflict.Header.Set("Idempotency-Key", "idem_key_unique_001")
		recConflict := httptest.NewRecorder()
		srv.Handler().ServeHTTP(recConflict, reqConflict)

		if recConflict.Code != http.StatusConflict {
			t.Fatalf("expected 409 for conflicting idempotency key, got %d: %s", recConflict.Code, recConflict.Body.String())
		}
		balAfter, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balAfter.AvailableBalance() != balBefore.AvailableBalance() {
			t.Errorf("conflicting request altered wallet balance! before=%d, after=%d", balBefore.AvailableBalance(), balAfter.AvailableBalance())
		}
	}
}

// 3. Provider Outcomes & Edge Cases Test Suite
func TestChatProviderOutcomesAndUsageIntegrity(t *testing.T) {
	srv, st, provReg, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()

	_, _ = srv.WalletService().TopUp(ctx, "user_a", 20000000, "top_fund", "Fund user", nil)

	// 3a: Pre-dispatch failure (unsupported manual model) -> 503, reservation cleanly released with zero debit
	{
		conv, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Bad Model Conv", "gemini", "non-existent-model")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		balBefore, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "test"}`, conv.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 for unsupported model, got %d: %s", rec.Code, rec.Body.String())
		}

		balAfter, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balAfter.AvailableBalance() != balBefore.AvailableBalance() {
			t.Errorf("pre-dispatch failure debited balance: before=%d, after=%d", balBefore.AvailableBalance(), balAfter.AvailableBalance())
		}
		if balAfter.ReservedBalance != 0 {
			t.Errorf("pre-dispatch failure leaked reservation: %d", balAfter.ReservedBalance)
		}
	}

	// 3b: Post-dispatch failure: provider returns error during streaming
	// Invariant: reservation preserved in non-terminal/reconciliation state, NOT blindly released or charged
	{
		failingAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Failing Provider",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("some partial text")
				return false, errors.New("upstream provider connection dropped")
			},
		}
		provReg.RegisterAdapter("gemini", failingAd)

		convFail, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Fail Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		balBefore, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "will fail"}`, convFail.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		balAfter, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		// Reservation MUST be retained (reserved balance > 0) or tracked under reconciliation
		if balAfter.ReservedBalance == 0 && balAfter.AvailableBalance() == balBefore.AvailableBalance() {
			t.Errorf("post-dispatch failure blindly released reservation!")
		}
	}

	// 3c: Missing provider usage: stream completes, but provider reports 0 tokens
	// Invariant: must transition to RECONCILIATION_REQUIRED, reservation PRESERVED, no free usage
	{
		zeroUsageAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Zero Usage Provider",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("stream succeeded but usage is zero")
				if req.OnUsage != nil {
					req.OnUsage(provider.TokenUsage{
						InputTokens:  0,
						OutputTokens: 0,
						TotalTokens:  0,
						Reconciled:   false,
					})
				}
				return false, nil
			},
		}
		srv.Engine().Capabilities().SetProviderHealth("gemini", true)
		provReg.RegisterAdapter("gemini", zeroUsageAd)

		convZero, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Zero Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "free usage attempt"}`, convZero.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		req.Header.Set("Idempotency-Key", "zero_usage_test_01")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		// Check attempt status
		att, err := srv.AttemptTracker().GetAttempt(ctx, "att_zero_usage_test_01")
		if err != nil {
			t.Fatalf("get attempt: %v", err)
		}
		if att.Status != billing.AttemptStatusReconciliationRequired {
			t.Errorf("expected attempt status RECONCILIATION_REQUIRED for missing usage, got %s", att.Status)
		}
		// Reservation MUST remain held
		bal, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if bal.ReservedBalance == 0 {
			t.Errorf("reservation was released on missing usage! Must be preserved for reconciliation.")
		}
	}

	// 3d: Estimated usage: Reconciled = true
	// Invariant: attempt marked for audit / reconciliation, customer is not settled as final charge
	{
		estUsageAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Estimated Usage Provider",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("stream with estimated tokens")
				if req.OnUsage != nil {
					req.OnUsage(provider.TokenUsage{
						InputTokens:  120,
						OutputTokens: 80,
						TotalTokens:  200,
						Reconciled:   true, // estimated fallback
					})
				}
				return false, nil
			},
		}
		srv.Engine().Capabilities().SetProviderHealth("gemini", true)
		provReg.RegisterAdapter("gemini", estUsageAd)

		convEst, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Est Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "estimated usage test"}`, convEst.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		req.Header.Set("Idempotency-Key", "est_usage_test_01")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		att, err := srv.AttemptTracker().GetAttempt(ctx, "att_est_usage_test_01")
		if err != nil {
			t.Fatalf("get attempt: %v", err)
		}
		if att.Status != billing.AttemptStatusReconciliationRequired {
			t.Errorf("expected attempt status RECONCILIATION_REQUIRED for estimated usage, got %s", att.Status)
		}
		if att.ReconciliationStatus != "ESTIMATED_USAGE_PENDING_AUDIT" {
			t.Errorf("expected ESTIMATED_USAGE_PENDING_AUDIT, got %s", att.ReconciliationStatus)
		}
	}

	// 3e: Sandbox fallback: real provider falls back to simulated
	// Invariant: attempt records outcome unknown for real provider, preserving reservation
	{
		simFallbackAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Real Provider With Fallback",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("fallback simulated response text")
				return true, nil // simulated = true
			},
		}
		srv.Engine().Capabilities().SetProviderHealth("gemini", true)
		provReg.RegisterAdapter("gemini", simFallbackAd)

		convSim, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Sim Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "fallback test"}`, convSim.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		req.Header.Set("Idempotency-Key", "sim_fallback_test_01")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		att, err := srv.AttemptTracker().GetAttempt(ctx, "att_sim_fallback_test_01")
		if err != nil {
			t.Fatalf("get attempt: %v", err)
		}
		if att.Status != billing.AttemptStatusOutcomeUnknown {
			t.Errorf("expected OUTCOME_UNKNOWN on real provider simulated fallback, got %s", att.Status)
		}
		bal, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if bal.ReservedBalance == 0 {
			t.Errorf("reservation was released on simulated fallback! Must be preserved against upstream uncertainty.")
		}
	}
}

// 4. Recovery & Disconnection Test Suite
func TestChatClientDisconnectAndRecovery(t *testing.T) {
	srv, st, provReg, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()

	_, _ = srv.WalletService().TopUp(ctx, "user_a", 20000000, "top_fund", "Fund user", nil)

	// 4a: Client disconnect during streaming:
	// Verify that context cancellation during onDelta retains reservation and doesn't crash or corrupt state
	{
		disconnectAd := &testMockAdapter{
			info: domain.ProviderInfo{
				ID:             "gemini",
				Name:           "Disconnect Provider",
				AuthConfigured: true,
				Models: []domain.ModelSpec{
					{ID: "gemini-2.0-flash", ProviderID: "gemini"},
				},
			},
			models: []domain.ModelSpec{
				{ID: "gemini-2.0-flash", ProviderID: "gemini"},
			},
			onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
				_ = onDelta("chunk 1")
				// Simulate client disconnect error returned by onDelta
				return false, context.Canceled
			},
		}
		srv.Engine().Capabilities().SetProviderHealth("gemini", true)
		provReg.RegisterAdapter("gemini", disconnectAd)

		convDisc, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Disc Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		reqCtx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "disconnect test"}`, convDisc.ID))).WithContext(reqCtx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		req.Header.Set("Idempotency-Key", "disconnect_test_01")
		cancel() // cancel request context immediately

		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		att, err := srv.AttemptTracker().GetAttempt(ctx, "att_disconnect_test_01")
		if err != nil {
			t.Fatalf("get attempt: %v", err)
		}
		// Reservation MUST be preserved
		if att.Status == billing.AttemptStatusSettled || att.Status == billing.AttemptStatusReleased {
			t.Errorf("client disconnect caused unsafe settlement or release: %s", att.Status)
		}
		bal, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if bal.ReservedBalance == 0 {
			t.Errorf("reservation was dropped upon client disconnect!")
		}
	}

	// 4b: Post-settlement retry: recovering / re-settling an already-settled attempt
	{
		normalAd := &testMockAdapter{
			info:   domain.ProviderInfo{ID: "gemini", AuthConfigured: true},
			models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
		}
		srv.Engine().Capabilities().SetProviderHealth("gemini", true)
		provReg.RegisterAdapter("gemini", normalAd)

		conv, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Retry Conv", "gemini", "gemini-2.0-flash")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		reqBody := fmt.Sprintf(`{"conversationId": %q, "prompt": "settle once"}`, conv.ID)
		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Koda-Session-Token", tokA)
		req.Header.Set("Idempotency-Key", "retry_settle_01")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("first chat failed: %d: %s", rec.Code, rec.Body.String())
		}

		balAfterChat, _ := srv.BillingRepo().GetWallet(ctx, "user_a")

		// Calling SettleAttempt again on the same settled attempt should be an idempotent no-op without double debit
		attSettled, getErr := srv.AttemptTracker().GetAttempt(ctx, "att_retry_settle_01")
		if getErr != nil {
			t.Fatalf("get settled attempt: %v", getErr)
		}
		_, err = srv.AttemptTracker().SettleAttempt(ctx, "att_retry_settle_01", attSettled.ActualCredits, "ref_retry", "retry settlement")
		if err != nil {
			t.Fatalf("settle attempt retry returned error: %v", err)
		}

		balAfterRetry, _ := srv.BillingRepo().GetWallet(ctx, "user_a")
		if balAfterRetry.AvailableBalance() != balAfterChat.AvailableBalance() {
			t.Errorf("settle retry double debited wallet! balAfterChat=%d, balAfterRetry=%d", balAfterChat.AvailableBalance(), balAfterRetry.AvailableBalance())
		}
	}
}
