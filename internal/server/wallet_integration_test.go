package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/store"
)

func TestWalletHTTPAndEngineIntegration(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "test_op_token_integration", FXRatePaisePerUSD: 8500, FXSource: "test_reference_fx"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. Initial wallet summary check
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var summaryRes map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &summaryRes); err != nil {
		t.Fatalf("failed to parse wallet summary: %v", err)
	}
	wal := summaryRes["wallet"].(map[string]any)
	if wal["balance"].(float64) != 0 {
		t.Errorf("expected initial balance 0, got %v", wal["balance"])
	}

	// 2. Top-up wallet with 10,000 INR
	topupPayload := map[string]any{
		"amount":           10000,
		"currency":         "INR",
		"paymentReference": "pay_test_order_10k",
		"description":      "10,000 INR Credit Pack Top-Up",
	}
	topupBody, _ := json.Marshal(topupPayload)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Koda-Operator-Token", srv.OperatorToken())
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected topup status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Verify updated balance
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/balance", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	var balRes map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &balRes)
	wal = balRes["wallet"].(map[string]any)
	if wal["availableBalance"].(float64) != 10000 {
		t.Errorf("expected available balance 10000, got %v", wal["availableBalance"])
	}

	// 4. Verify Engine is connected to the real WalletService
	userID := "user_primary"
	ctx := context.Background()

	// Diagnostic sandbox turn: must be 0 credits charged and full release
	task, err := srv.engine.CreateTask(ctx, userID, "Offline diagnostic health audit", engine.ModeManual, engine.ProviderSandbox, engine.ModelDiagnosticSandbox)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	err = srv.engine.LaunchTask(ctx, task.ID, nil)
	if err != nil {
		t.Fatalf("task execution failed: %v", err)
	}

	res, err := srv.engine.GetTask(task.ID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if res.Status != engine.StatusCompleted {
		t.Errorf("expected task status completed, got %s", res.Status)
	}

	// Check wallet again: sandbox/diagnostic runs cost 0 credits
	w, err := srv.walletService.GetWallet(ctx, userID)
	if err != nil {
		t.Fatalf("failed to get wallet: %v", err)
	}
	if w.Balance != 10000 || w.ReservedBalance != 0 {
		t.Errorf("expected wallet balance 10000 and 0 reserved after sandbox run, got balance=%d, reserved=%d", w.Balance, w.ReservedBalance)
	}
}

func TestZeroBalancePreflightHalt(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "test_op_token_integration", FXRatePaisePerUSD: 8500, FXSource: "test_reference_fx"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	userID := "user_empty_wallet"

	// Create task requiring a paid model (ChatGPT / Claude / Perplexity)
	task, err := srv.engine.CreateTask(ctx, userID, "Build a comprehensive web app with database", engine.ModeManual, "chatgpt", "gpt-4o")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Launch must fail immediately with ErrInsufficientBudget because wallet has 0 credits
	err = srv.engine.LaunchTask(ctx, task.ID, nil)
	if err == nil {
		t.Fatal("expected execution to halt on zero credit balance, but it succeeded")
	}

	// Verify wallet still has 0 balance and 0 reserved
	w, _ := srv.walletService.GetWallet(ctx, userID)
	if w != nil && (w.Balance != 0 || w.ReservedBalance != 0) {
		t.Errorf("expected zero balance and zero reserved, got balance=%d, reserved=%d", w.Balance, w.ReservedBalance)
	}
}

func TestUnauthenticatedWalletEndpointsFailWith401(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "test_op_token_integration", FXRatePaisePerUSD: 8500, FXSource: "test_reference_fx"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. GET /api/v1/wallet/summary without auth must return 401
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated summary, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. GET /api/v1/wallet/transactions without auth must return 401
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/transactions", nil)
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated transactions, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. POST /api/v1/wallet/topup without auth must return 401
	topupPayload := map[string]any{"amount": 500}
	topupBody, _ := json.Marshal(topupPayload)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated topup, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestWalletTopUpAuthorizationEnforcement(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	// Seed a regular non-operator user session
	userSessionID := "sess_regular_user_test"
	_ = st.SaveSession(domain.UserSession{
		ID:        userSessionID,
		GoogleSub: "google_user_999",
		ExpiresAt: time.Now().UTC().Add(time.Hour),
		CreatedAt: time.Now().UTC(),
	})

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "test_op_token_integration", FXRatePaisePerUSD: 8500, FXSource: "test_reference_fx"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. Regular user can view their wallet summary (200 OK)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Authorization", "Bearer "+userSessionID)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for regular user summary, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Regular user CANNOT perform direct topup (must return 403 Forbidden)
	topupPayload := map[string]any{"amount": 50000}
	topupBody, _ := json.Marshal(topupPayload)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+userSessionID)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when regular user attempts direct topup, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Ordinary session token CANNOT perform direct topup (must return 403 Forbidden)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when ordinary session token attempts direct topup, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Authorized operator with dedicated operator token CAN perform administrative topup (200 OK)
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBody))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Koda-Operator-Token", srv.OperatorToken())
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for operator administrative topup, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestBootstrapDoesNotExposeOperatorCredentials verifies that unauthenticated bootstrap
// responses NEVER expose operator tokens, master credentials, or internal secrets.
func TestBootstrapDoesNotExposeOperatorCredentials(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		DataDir:       tmpDir,
		OperatorToken: "operator_private_super_secret_token_12345",
		AllowedHosts:  []string{"example.com"},
	}
	srv, err := New(cfg, st, provider.NewRegistry(cfg, http.DefaultClient), agent.NewRuntime(st), nil)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from unauthenticated bootstrap, got %d", rec.Code)
	}

	bodyStr := rec.Body.String()
	if bytes.Contains([]byte(bodyStr), []byte("operator_private_super_secret_token_12345")) {
		t.Fatal("CRITICAL SECURITY DEFECT: operator token leaked in unauthenticated bootstrap response!")
	}

	var data map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatalf("parse bootstrap json: %v", err)
	}

	if _, exists := data["operatorToken"]; exists {
		t.Fatal("bootstrap response must not contain operatorToken key")
	}

	sessionTok, ok := data["sessionToken"].(string)
	if !ok || sessionTok == "" {
		t.Fatal("expected unprivileged sessionToken for desktop initialization")
	}

	if sessionTok == srv.OperatorToken() {
		t.Fatal("unprivileged sessionToken must NEVER equal the operator authorization token")
	}
}

// TestBootstrapSessionTokenCannotPerformOperatorTopUp is a regression test reproducing
// the original credential exposure vulnerability: verifying that a token harvested from
// an unauthenticated GET /api/v1/bootstrap CANNOT be used to top up wallet credits.
func TestBootstrapSessionTokenCannotPerformOperatorTopUp(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, AllowedHosts: []string{"example.com"}, OperatorToken: "op_secret_bootstrap_test"}
	srv, err := New(cfg, st, provider.NewRegistry(cfg, http.DefaultClient), agent.NewRuntime(st), nil)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. Unauthenticated client calls GET /api/v1/bootstrap
	bootReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	handler.ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from bootstrap, got %d", bootRec.Code)
	}

	var bootData map[string]any
	if err := json.Unmarshal(bootRec.Body.Bytes(), &bootData); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	harvestedToken := bootData["sessionToken"].(string)
	if harvestedToken == "" {
		t.Fatal("expected session token in bootstrap")
	}

	// 2. Attacker attempts to use harvested token in X-Koda-Session-Token to grant credits
	topupPayload := map[string]any{
		"amount":           999999,
		"currency":         "INR",
		"paymentReference": "exploit_attempt_01",
		"description":      "Unauthorized credit injection",
	}
	topupBytes, _ := json.Marshal(topupPayload)

	attackReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/wallet/topup", bytes.NewReader(topupBytes))
	attackReq1.Header.Set("Content-Type", "application/json")
	attackReq1.Header.Set("X-Koda-Session-Token", harvestedToken)
	attackRec1 := httptest.NewRecorder()
	handler.ServeHTTP(attackRec1, attackReq1)

	if attackRec1.Code != http.StatusForbidden {
		t.Fatalf("REGRESSION FAILURE: harvested bootstrap token permitted operator top-up! Code=%d Body=%s",
			attackRec1.Code, attackRec1.Body.String())
	}

	// 3. Attacker attempts to pass harvested token in X-Koda-Operator-Token
	attackReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/wallet/topup", bytes.NewReader(topupBytes))
	attackReq2.Header.Set("Content-Type", "application/json")
	attackReq2.Header.Set("X-Koda-Operator-Token", harvestedToken)
	attackRec2 := httptest.NewRecorder()
	handler.ServeHTTP(attackRec2, attackReq2)

	if attackRec2.Code != http.StatusForbidden && attackRec2.Code != http.StatusUnauthorized {
		t.Fatalf("REGRESSION FAILURE: harvested bootstrap token in X-Koda-Operator-Token succeeded! Code=%d Body=%s",
			attackRec2.Code, attackRec2.Body.String())
	}

	// 4. Verify wallet balance remains strictly zero
	summaryReq := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/summary", nil)
	summaryReq.Header.Set("X-Koda-Session-Token", harvestedToken)
	summaryRec := httptest.NewRecorder()
	handler.ServeHTTP(summaryRec, summaryReq)

	if summaryRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for summary read, got %d", summaryRec.Code)
	}
	var sumData map[string]any
	_ = json.Unmarshal(summaryRec.Body.Bytes(), &sumData)
	wal := sumData["wallet"].(map[string]any)
	if bal := wal["balance"].(float64); bal != 0 {
		t.Fatalf("expected balance to remain 0, got %v", bal)
	}
}

// TestLegitimateFrontendInitialization verifies that normal desktop app features
// work seamlessly using the unprivileged bootstrap session token.
func TestLegitimateFrontendInitialization(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, AllowedHosts: []string{"example.com"}, OperatorToken: "op_secret_bootstrap_test"}
	srv, err := New(cfg, st, provider.NewRegistry(cfg, http.DefaultClient), agent.NewRuntime(st), nil)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. Initial desktop bootstrap
	bootReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	handler.ServeHTTP(bootRec, bootReq)

	if bootRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", bootRec.Code)
	}
	var bootData map[string]any
	_ = json.Unmarshal(bootRec.Body.Bytes(), &bootData)
	tok := bootData["sessionToken"].(string)

	// 2. Legitimate user creates a project using desktop session token
	projBody := `{"name":"Genesis Research","description":"AI safety test"}`
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(projBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("X-Koda-Session-Token", tok)
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for legitimate desktop user, got %d: %s", createRec.Code, createRec.Body.String())
	}
}

func TestPostgresConfiguredWithoutDriverFailsFast(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	// Configure DATABASE_URL explicitly
	cfg := config.Config{
		DataDir:     tmpDir,
		DatabaseURL: "postgres://user:password@localhost:5432/koda_prod?sslmode=disable",
	}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)

	// Since no SQL driver is registered in binary, server.New MUST fail fast with explicit error
	_, err = New(cfg, st, provReg, nil, nil)
	if err == nil {
		t.Fatal("expected server.New to fail fast when DATABASE_URL is configured but driver is missing, but it succeeded")
	}

	expectedSubstrings := []string{"no SQL driver", "failed to connect to postgresql database"}
	matched := false
	for _, sub := range expectedSubstrings {
		if bytes.Contains([]byte(err.Error()), []byte(sub)) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("expected error containing one of %v, got: %v", expectedSubstrings, err)
	}
}

func TestWalletTopUpIdempotencyHTTP(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	opToken := "sec_op_test_idemp_token"
	cfg := config.Config{DataDir: tmpDir, OperatorToken: opToken}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	topupPayload := map[string]any{
		"userId":           "user_http_idemp",
		"amount":           5000,
		"currency":         "CREDITS",
		"paymentReference": "pay_ref_unique_123",
		"description":      "First idempotent topup attempt",
	}
	topupBytes, _ := json.Marshal(topupPayload)

	// 1. First topup request
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBytes))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Koda-Operator-Token", opToken)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected status 200 on first topup, got %d: %s", rec1.Code, rec1.Body.String())
	}

	var res1 map[string]any
	_ = json.Unmarshal(rec1.Body.Bytes(), &res1)
	tx1 := res1["transaction"].(map[string]any)
	txID1 := tx1["id"].(string)
	wal1 := res1["wallet"].(map[string]any)
	if wal1["balance"].(float64) != 5000 {
		t.Fatalf("expected balance 5000 after first topup, got %v", wal1["balance"])
	}

	// 2. Identical replay of the same request
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBytes))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Koda-Operator-Token", opToken)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected status 200 on identical replay, got %d: %s", rec2.Code, rec2.Body.String())
	}

	var res2 map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)
	tx2 := res2["transaction"].(map[string]any)
	txID2 := tx2["id"].(string)
	if txID1 != txID2 {
		t.Fatalf("expected replayed transaction ID %s, got %s", txID1, txID2)
	}

	// Verify balance did NOT increment twice
	ctx := context.Background()
	wal, err := srv.walletService.GetWallet(ctx, "user_http_idemp")
	if err != nil {
		t.Fatalf("failed to retrieve wallet: %v", err)
	}
	if wal.Balance != 5000 {
		t.Fatalf("expected balance to remain 5000, got %d", wal.Balance)
	}
}

func TestWalletTopUpConflictHTTP(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	opToken := "sec_op_test_conflict_token"
	cfg := config.Config{DataDir: tmpDir, OperatorToken: opToken}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	// 1. Initial successful topup
	payload1 := map[string]any{
		"userId":           "user_conflict_1",
		"amount":           3000,
		"paymentReference": "pay_conflict_ref_001",
	}
	bytes1, _ := json.Marshal(payload1)
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(bytes1))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Koda-Operator-Token", opToken)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on initial topup, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// 2. Conflicting topup with same reference but different amount -> 409 Conflict
	payload2 := map[string]any{
		"userId":           "user_conflict_1",
		"amount":           6000,
		"paymentReference": "pay_conflict_ref_001",
	}
	bytes2, _ := json.Marshal(payload2)
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(bytes2))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Koda-Operator-Token", opToken)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on conflicting amount, got %d: %s", rec2.Code, rec2.Body.String())
	}

	var errRes map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &errRes)
	if errRes["code"] != "DUPLICATE_REFERENCE_CONFLICT" {
		t.Fatalf("expected error code DUPLICATE_REFERENCE_CONFLICT, got %v", errRes["code"])
	}
}

func TestWalletTopUpOperatorUnconfiguredHTTP(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	// Explicitly leave OperatorToken empty
	cfg := config.Config{DataDir: tmpDir, OperatorToken: ""}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	topupPayload := map[string]any{
		"userId":           "user_target",
		"amount":           1000,
		"paymentReference": "pay_unconf_ref",
	}
	topupBytes, _ := json.Marshal(topupPayload)

	// Attempt operator top-up with an arbitrary token
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Koda-Operator-Token", "some_arbitrary_token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 Service Unavailable when operator token is unconfigured, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res["code"] != "OPERATOR_AUTH_UNCONFIGURED" {
		t.Fatalf("expected code OPERATOR_AUTH_UNCONFIGURED, got %v", res["code"])
	}
}

func TestHeaderConflictAndNormalization(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "op_norm_token"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	sessionTok := srv.SessionToken()

	// 1. Conflicting headers: X-Koda-Session-Token != Authorization: Bearer
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	req.Header.Set("Authorization", "Bearer conflicting_other_token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on conflicting auth headers, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Matching headers: X-Koda-Session-Token == Authorization: Bearer
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	req.Header.Set("Authorization", "Bearer "+sessionTok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when both headers match, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Invalid Authorization header does NOT fall back to ambient cookie
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/summary", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	req.AddCookie(&http.Cookie{Name: "koda_session", Value: sessionTok})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized when explicit auth header is invalid, got %d", rec.Code)
	}
}

func TestWalletTopUpConcurrentHTTP_CaseA_20Workers(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	opToken := "sec_op_test_http_20_identical"
	cfg := config.Config{DataDir: tmpDir, OperatorToken: opToken}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	const workers = 20
	const sharedRef = "pay_http_barrier_20_identical"
	const amount = 2500
	const targetUser = "user_http_20_workers"

	topupPayload := map[string]any{
		"userId":           targetUser,
		"amount":           amount,
		"currency":         "CREDITS",
		"paymentReference": sharedRef,
		"description":      "20 concurrent identical topup requests",
	}
	topupBytes, _ := json.Marshal(topupPayload)

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	recorders := make([]*httptest.ResponseRecorder, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		rec := httptest.NewRecorder()
		recorders[i] = rec
		go func(r *httptest.ResponseRecorder) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(topupBytes))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Koda-Operator-Token", opToken)
			<-startGate
			handler.ServeHTTP(r, req)
		}(rec)
	}

	close(startGate)
	wg.Wait()

	var firstTxID string
	for i := 0; i < workers; i++ {
		rec := recorders[i]
		if rec.Code != http.StatusOK {
			t.Fatalf("worker %d returned non-200 code %d: %s", i, rec.Code, rec.Body.String())
		}
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		tx := res["transaction"].(map[string]any)
		txID := tx["id"].(string)
		if firstTxID == "" {
			firstTxID = txID
		} else if txID != firstTxID {
			t.Fatalf("worker %d got divergent tx ID: expected %s, got %s", i, firstTxID, txID)
		}
	}

	ctx := context.Background()
	wal, err := srv.walletService.GetWallet(ctx, targetUser)
	if err != nil {
		t.Fatalf("failed to retrieve wallet: %v", err)
	}
	if wal.Balance != amount {
		t.Fatalf("expected final balance to be credited exactly once (%d), got %d", amount, wal.Balance)
	}
}

func TestWalletTopUpConcurrentHTTP_CaseB_20Workers(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	opToken := "sec_op_test_http_20_conflicting"
	cfg := config.Config{DataDir: tmpDir, OperatorToken: opToken}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()

	const workers = 20
	const sharedRef = "pay_http_barrier_20_conflicting"

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	recorders := make([]*httptest.ResponseRecorder, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		rec := httptest.NewRecorder()
		recorders[i] = rec
		user := fmt.Sprintf("user_http_conf_%d", i%2)
		amt := int64(100 * (i + 1))
		payload := map[string]any{
			"userId":           user,
			"amount":           amt,
			"currency":         "CREDITS",
			"paymentReference": sharedRef,
			"description":      fmt.Sprintf("Conflicting attempt %d", i),
		}
		pBytes, _ := json.Marshal(payload)

		go func(r *httptest.ResponseRecorder, body []byte) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/wallet/topup", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Koda-Operator-Token", opToken)
			<-startGate
			handler.ServeHTTP(r, req)
		}(rec, pBytes)
	}

	close(startGate)
	wg.Wait()

	var successCount = 0
	var conflictCount = 0
	for i := 0; i < workers; i++ {
		rec := recorders[i]
		if rec.Code == http.StatusOK {
			successCount++
		} else if rec.Code == http.StatusConflict {
			conflictCount++
			var res map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &res)
			if res["code"] != "DUPLICATE_REFERENCE_CONFLICT" {
				t.Fatalf("worker %d got conflict code %v, expected DUPLICATE_REFERENCE_CONFLICT", i, res["code"])
			}
		} else {
			t.Fatalf("worker %d returned unexpected HTTP status %d: %s", i, rec.Code, rec.Body.String())
		}
	}

	if successCount != 1 {
		t.Fatalf("expected exactly 1 success among conflicting requests, got %d", successCount)
	}
	if conflictCount != workers-1 {
		t.Fatalf("expected %d conflicts among conflicting requests, got %d", workers-1, conflictCount)
	}
}


func TestWalletUsageAnalytics(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{DataDir: tmpDir, OperatorToken: "test_op_token_usage"}
	provReg := provider.NewRegistry(cfg, http.DefaultClient)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	defer srv.Close()

	handler := srv.Handler()
	ctx := context.Background()
	userID := "user_primary"

	// 1. Record AI usage
	_ = srv.WalletService().RecordUsage(ctx, billing.AIUsage{
		ID:             "use_1",
		UserID:         userID,
		Provider:       "openai",
		Model:          "gpt-4o",
		InputTokens:    50,
		OutputTokens:   100,
		TotalTokens:    150,
		CreditsCharged: 350,
		CreatedAt:      time.Now().UTC(),
	})
	_ = srv.WalletService().RecordUsage(ctx, billing.AIUsage{
		ID:             "use_2",
		UserID:         userID,
		Provider:       "claude",
		Model:          "claude-3-5-sonnet",
		InputTokens:    80,
		OutputTokens:   120,
		TotalTokens:    200,
		CreditsCharged: 500,
		CreatedAt:      time.Now().UTC(),
	})

	// 2. Query usage endpoint
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/wallet/usage", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to unmarshal usage response: %v", err)
	}

	tot := res["totalCreditsConsumed"].(float64)
	if tot != 850 {
		t.Errorf("expected totalCreditsConsumed 850, got %v", tot)
	}

	byProv := res["byProvider"].([]any)
	if len(byProv) < 5 {
		t.Errorf("expected standard providers in byProvider, got %d", len(byProv))
	}

	var foundOpenAI, foundAnthropic bool
	for _, pItem := range byProv {
		pMap := pItem.(map[string]any)
		pName := pMap["displayName"].(string)
		if pName == "OpenAI" {
			foundOpenAI = true
			if pMap["creditsUsed"].(float64) != 350 {
				t.Errorf("expected 350 credits for OpenAI, got %v", pMap["creditsUsed"])
			}
		}
		if pName == "Anthropic" {
			foundAnthropic = true
			if pMap["creditsUsed"].(float64) != 500 {
				t.Errorf("expected 500 credits for Anthropic, got %v", pMap["creditsUsed"])
			}
		}
	}
	if !foundOpenAI || !foundAnthropic {
		t.Errorf("missing OpenAI or Anthropic in breakdown: openai=%v, anthropic=%v", foundOpenAI, foundAnthropic)
	}
}
