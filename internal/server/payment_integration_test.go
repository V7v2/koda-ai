package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func setupPaymentIntegrationServer(t *testing.T, isProduction bool, enableSim bool) (*Server, *store.Store, func()) {
	t.Helper()
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}

	envStr := "development"
	if isProduction {
		envStr = "production"
	}

	cfg := config.Config{
		DataDir:                  tmpDir,
		Environment:              envStr,
		EnableSimulatedPayments:  enableSim,
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "test_operator_token",
	}

	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		st.Close()
		t.Fatalf("failed to create server: %v", err)
	}

	cleanup := func() {
		srv.Close()
		st.Close()
	}

	return srv, st, cleanup
}

func createTestUserSession(t *testing.T, st *store.Store, userID, sessionToken string) {
	t.Helper()
	err := st.SaveSession(domain.UserSession{
		ID:        sessionToken,
		GoogleSub: userID,
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("failed to save test user session for %s: %v", userID, err)
	}
}

func TestPaymentOrder_AuthenticationRequired(t *testing.T) {
	srv, _, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	// 1. Create order unauthenticated
	body, _ := json.Marshal(map[string]any{"packageId": "pkg_starter"})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(body))
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Get order unauthenticated
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/payments/orders/pay_dummy", nil)
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for GET order, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Simulate complete unauthenticated
	simBody, _ := json.Marshal(map[string]any{"orderId": "pay_dummy", "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(simBody))
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for simulate complete, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPaymentOrder_CreateAndRetrieve_OwnerEnforcement(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	aliceSession := "session_alice_123"
	bobSession := "session_bob_456"
	createTestUserSession(t, st, "user_alice", aliceSession)
	createTestUserSession(t, st, "user_bob", bobSession)

	// Alice creates an order for pkg_builder
	createBody, _ := json.Marshal(map[string]any{
		"packageId": "pkg_builder",
		"provider":  "simulated",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(createBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var createResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	orderData := createResp["order"].(map[string]any)
	orderID := orderData["id"].(string)
	if orderData["userId"] != "user_alice" {
		t.Errorf("expected userId user_alice, got %v", orderData["userId"])
	}
	if orderData["creditsGranted"].(float64) != 49900000 {
		t.Errorf("expected 49900000 micro-paise, got %v", orderData["creditsGranted"])
	}

	// Alice retrieves her order
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/payments/orders/"+orderID, nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for Alice, got %d: %s", rec.Code, rec.Body.String())
	}

	// Bob attempts to retrieve Alice's order -> 403 Forbidden
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/payments/orders/"+orderID, nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", bobSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for Bob, got %d: %s", rec.Code, rec.Body.String())
	}

	// Non-existent order
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/payments/orders/pay_nonexistent_xyz", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found for nonexistent order, got %d", rec.Code)
	}
}

func TestPaymentSimulate_SuccessAndIdempotency(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	aliceSession := "session_alice_sim"
	bobSession := "session_bob_sim"
	createTestUserSession(t, st, "user_alice", aliceSession)
	createTestUserSession(t, st, "user_bob", bobSession)

	// Alice creates an order for pkg_starter (1000 credits)
	createBody, _ := json.Marshal(map[string]any{
		"packageId": "pkg_starter",
		"provider":  "simulated",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(createBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	var createResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &createResp)
	orderID := createResp["order"].(map[string]any)["id"].(string)

	// Bob attempts to complete Alice's order -> 403 Forbidden
	bobSimBody, _ := json.Marshal(map[string]any{"orderId": orderID, "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(bobSimBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", bobSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when Bob simulates Alice's order, got %d: %s", rec.Code, rec.Body.String())
	}

	// Alice completes her order
	aliceSimBody, _ := json.Marshal(map[string]any{"orderId": orderID, "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(aliceSimBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for Alice simulate complete, got %d: %s", rec.Code, rec.Body.String())
	}

	var simResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &simResp)
	if simResp["availableBalance"].(float64) != 9900000 {
		t.Errorf("expected available balance 9900000, got %v", simResp["availableBalance"])
	}
	orderResp := simResp["order"].(map[string]any)
	if orderResp["status"] != "SUCCEEDED" {
		t.Errorf("expected SUCCEEDED status, got %v", orderResp["status"])
	}

	// Idempotent retry: Alice calls simulate complete again on the same order
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(aliceSimBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", aliceSession)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on idempotent retry, got %d: %s", rec.Code, rec.Body.String())
	}

	var retryResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &retryResp)
	if retryResp["availableBalance"].(float64) != 9900000 {
		t.Errorf("expected available balance after replay to remain 9900000, got %v", retryResp["availableBalance"])
	}
}

func TestPaymentSimulate_FailedPayment_NoCredits(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, true)
	defer cleanup()
	handler := srv.Handler()

	session := "session_fail_user"
	createTestUserSession(t, st, "user_fail", session)

	// Create order
	createBody, _ := json.Marshal(map[string]any{
		"packageId": "pkg_starter",
		"provider":  "simulated",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(createBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	var createResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &createResp)
	orderID := createResp["order"].(map[string]any)["id"].(string)

	// Simulate failure
	failBody, _ := json.Marshal(map[string]any{"orderId": orderID, "status": "failed"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(failBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for failure simulation, got %d: %s", rec.Code, rec.Body.String())
	}

	var failResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &failResp)
	if failResp["availableBalance"].(float64) != 0 {
		t.Errorf("expected 0 balance on failed payment, got %v", failResp["availableBalance"])
	}
	orderResp := failResp["order"].(map[string]any)
	if orderResp["status"] != "FAILED" {
		t.Errorf("expected FAILED status, got %v", orderResp["status"])
	}
}

// Test: Missing opt-in flag disables simulation even in development
func TestPaymentSimulate_DisabledWithoutExplicitOptIn(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, false, false) // enableSim = false
	defer cleanup()
	handler := srv.Handler()

	session := "session_no_optin"
	createTestUserSession(t, st, "user_no_optin", session)

	// 1. Order creation with simulated provider must be rejected
	createBody, _ := json.Marshal(map[string]any{
		"packageId": "pkg_starter",
		"provider":  "simulated",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(createBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when simulation is not opted in, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Simulate complete must be rejected
	simBody, _ := json.Marshal(map[string]any{"orderId": "pay_dummy", "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(simBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for simulate complete without opt-in, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Test: Production environment strictly overrides explicit opt-in
func TestPaymentSimulate_ProductionOverridesExplicitOptIn(t *testing.T) {
	srv, st, cleanup := setupPaymentIntegrationServer(t, true, true) // isProduction = true, enableSim = true
	defer cleanup()
	handler := srv.Handler()

	session := "session_prod_user"
	createTestUserSession(t, st, "user_prod", session)

	// 1. Creating order with simulated provider in production must be forbidden
	createBody, _ := json.Marshal(map[string]any{
		"packageId": "pkg_starter",
		"provider":  "simulated",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/orders", bytes.NewReader(createBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for simulated order in production, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Calling simulate complete endpoint in production must be forbidden
	simBody, _ := json.Marshal(map[string]any{"orderId": "pay_dummy", "status": "success"})
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/payments/simulate/complete", bytes.NewReader(simBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", session)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for simulate complete in production, got %d: %s", rec.Code, rec.Body.String())
	}
}
