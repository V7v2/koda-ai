package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func TestKodaPay_HTTPQuoteToOrderToSettleAndLedger(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	aliceSession := "sess_kodapay_alice"
	bobSession := "sess_kodapay_bob"
	createTestUserSession(t, st, "user_alice_kp", aliceSession)
	createTestUserSession(t, st, "user_bob_kp", bobSession)

	// 1. Alice creates a quote for ₹250.00 (25000 paise) on simulated rail
	quoteBody, _ := json.Marshal(map[string]any{
		"requestedAmountPaise": 25000,
		"provider":             "simulated",
		"feeBearerMode":        "ADDED_ON_TOP",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/quotes", bytes.NewReader(quoteBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on quote creation, got %d: %s", rec.Code, rec.Body.String())
	}
	var qResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &qResp)
	quoteID, _ := qResp["quoteId"].(string)
	if quoteID == "" || qResp["available"] != true || qResp["isTestSchedule"] != true {
		t.Fatalf("unexpected quote response: %#v", qResp)
	}
	if qResp["aiAllocationInr"] != "250.00" || qResp["totalPayableInr"] != "250.00" || qResp["aiAllocationMicroPaise"] != float64(25000000) {
		t.Fatalf("expected 1:1 INR allocation (250.00 -> 25000000 micro-paise), got %#v", qResp)
	}

	// 2. Bob cannot read Alice's quote (403 Forbidden)
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/payments/quotes/"+quoteID, nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", bobSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob reads Alice quote, got %d", rec.Code)
	}

	// 3. Alice creates payment order bound to quoteId
	ordBody, _ := json.Marshal(map[string]any{"quoteId": quoteID})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(ordBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on quote-bound order, got %d: %s", rec.Code, rec.Body.String())
	}
	var oResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &oResp)
	orderID := oResp["order"].(map[string]any)["id"].(string)

	// 4. Reusing the same quoteId must fail with 409 QUOTE_ALREADY_CONSUMED
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(ordBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on quote reuse, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Simulate completion & verify wallet summary + ledger reconciliation
	simBody, _ := json.Marshal(map[string]any{"orderId": orderID, "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(simBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on simulate complete, got %d: %s", rec.Code, rec.Body.String())
	}

	// GET /api/v1/wallet/summary
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on wallet summary, got %d", rec.Code)
	}
	var sumResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &sumResp)
	walMap := sumResp["wallet"].(map[string]any)
	if walMap["balanceInr"] != "250.00" || walMap["unit"] != "MICRO_PAISE" || walMap["balance"] != float64(25000000) {
		t.Fatalf("unexpected wallet summary payload: %#v", walMap)
	}

	// GET /api/v1/wallet/ledger
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/ledger", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on wallet ledger, got %d", rec.Code)
	}
	var ledResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ledResp)
	entries, _ := ledResp["entries"].([]any)
	if len(entries) < 2 {
		t.Fatalf("expected TOPUP_RECEIVED and WALLET_CREDITED ledger entries, got %d", len(entries))
	}
}

func TestKodaPay_OperatorGoodwillAndReversalAuthAndConstraints(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	userSess := "sess_kp_op_target"
	createTestUserSession(t, st, "user_op_target", userSess)
	_, _ = srv.WalletService().TopUp(context.Background(), "user_op_target", 5_000_000, "top_seed_op", "Seed Rs 50", nil)

	// 1. Ordinary user session must NOT be able to grant goodwill credit (403)
	gwBody, _ := json.Marshal(map[string]any{
		"userId":         "user_op_target",
		"amountMicroPaise": 1_000_000,
		"referenceId":    "gw_http_1",
		"reason":         "Support courtesy",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/operator/wallet/goodwill", bytes.NewReader(gwBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", userSess)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-operator goodwill request, got %d", rec.Code)
	}

	// 2. Authorized operator grants goodwill credit (200) -> balance ₹60.00 (6,000,000)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/operator/wallet/goodwill", bytes.NewReader(gwBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Operator-Token", "test_operator_token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on operator goodwill grant, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Reversing more than available must return 409 and never go negative
	badRev, _ := json.Marshal(map[string]any{
		"userId":            "user_op_target",
		"amountMicroPaise":  50_000_000,
		"targetReferenceId": "gw_http_1",
		"referenceId":       "rev_too_big",
		"reason":            "Excessive test",
	})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/operator/wallet/reverse", bytes.NewReader(badRev))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Operator-Token", "test_operator_token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on excessive reversal, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Valid reversal of ₹10.00 (1,000,000) restores ₹50.00 (5,000,000)
	okRev, _ := json.Marshal(map[string]any{
		"userId":            "user_op_target",
		"amountMicroPaise":  1_000_000,
		"targetReferenceId": "gw_http_1",
		"referenceId":       "rev_ok_1",
		"reason":            "Reverse duplicate grant",
	})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/operator/wallet/reverse", bytes.NewReader(okRev))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Operator-Token", "test_operator_token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid reversal, got %d: %s", rec.Code, rec.Body.String())
	}
	var revResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &revResp)
	if revResp["wallet"].(map[string]any)["balanceInr"] != "50.00" {
		t.Fatalf("expected balanceInr 50.00 after reversal, got %#v", revResp["wallet"])
	}
}

func TestKodaPay_ProductionSimulationBlocked_And_MissingFXFailsClosed(t *testing.T) {
	// 1. Production blocks simulated checkout even if EnableSimulatedPayments=true
	srvProd, stProd, cleanupProd := setupPaymentIntegrationServer(t, true, true)
	defer cleanupProd()
	prodSess := "sess_prod_kp"
	createTestUserSession(t, stProd, "user_prod_kp", prodSess)

	qBody, _ := json.Marshal(map[string]any{"requestedAmountPaise": 9900, "provider": "simulated"})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/quotes", bytes.NewReader(qBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", prodSess)
	rec := httptest.NewRecorder()
	srvProd.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 quote object with available=false in prod, got %d", rec.Code)
	}
	var qResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &qResp)
	if qResp["available"] != false {
		t.Fatalf("expected simulated rail unavailable in production, got %#v", qResp)
	}

	// Direct order creation for simulated in production must fail closed with 403
	oBody, _ := json.Marshal(map[string]any{"quoteId": qResp["quoteId"]})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(oBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", prodSess)
	rec = httptest.NewRecorder()
	srvProd.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SIMULATION_DISABLED in production, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Paid AI turn WITHOUT FXRatePaisePerUSD configured must fail closed with 503 FX_SNAPSHOT_REQUIRED
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfgNoFX := config.Config{DataDir: tmpDir, Host: "127.0.0.1", Port: 8421} // Zero FXRatePaisePerUSD!
	provReg := provider.NewRegistry(cfgNoFX, nil)
	provReg.RegisterAdapter("gemini", &testMockAdapter{
		info:   domain.ProviderInfo{ID: "gemini", AuthConfigured: true},
		models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
	})
	srvNoFX, err := New(cfgNoFX, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("new server without fx: %v", err)
	}
	defer srvNoFX.Close()

	noFXSess := "sess_nofx"
	createTestUserSession(t, st, "user_nofx", noFXSess)
	_, _ = srvNoFX.WalletService().TopUp(context.Background(), "user_nofx", 50_000_000, "top_nofx", "Seed", nil)
	conv, _ := st.CreateConversationForUser("user_nofx", "proj_genesis01", "No FX Chat", "gemini", "gemini-2.0-flash")

	reqChat := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8421/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"hello"}`, conv.ID)))
	reqChat.Host = "127.0.0.1:8421"
	reqChat.Header.Set("Content-Type", "application/json")
	reqChat.Header.Set("X-Koda-Session-Token", noFXSess)
	recChat := httptest.NewRecorder()
	srvNoFX.Handler().ServeHTTP(recChat, reqChat)
	if recChat.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 FX_SNAPSHOT_REQUIRED when paid AI turn has no FX configured, got %d: %s", recChat.Code, recChat.Body.String())
	}
}
