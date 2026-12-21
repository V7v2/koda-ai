package server

import (
	"bytes"
	"context"
	"fmt"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func setupTestServerWithEngine(t *testing.T) (*Server, *store.Store, func()) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	cfg := config.Config{DataDir: dir, FXRatePaisePerUSD: 8500, FXSource: "test_reference_fx"}
	provReg := provider.NewRegistry(cfg, nil)
	srv, err := New(cfg, st, provReg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	return srv, st, func() {
		_ = srv.Close()
		_ = st.Close()
	}
}

func newTestReq(method, target string, body *bytes.Buffer) *http.Request {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, target, body)
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.Host = "127.0.0.1"
	return r
}

func TestEngineAPI_EndToEndWorkflow(t *testing.T) {
	srv, st, cleanup := setupTestServerWithEngine(t)
	defer cleanup()

	tok := srv.SessionToken()

	// 1. GET /api/engine/models
	reqModels := newTestReq(http.MethodGet, "/api/engine/models", nil)
	reqModels.Header.Set("X-Koda-Session-Token", tok)
	wModels := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wModels, reqModels)

	if wModels.Code != http.StatusOK {
		t.Fatalf("GET /api/engine/models expected 200, got %d: %s", wModels.Code, wModels.Body.String())
	}
	var modelsResp struct {
		Models []engine.ModelCapability `json:"models"`
		Count  int                      `json:"count"`
	}
	if err := json.Unmarshal(wModels.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("failed parsing models response: %v", err)
	}
	if len(modelsResp.Models) == 0 {
		t.Fatalf("expected registered models, got 0")
	}

	// 2. GET & PUT /api/engine/settings
	reqGetSettings := newTestReq(http.MethodGet, "/api/engine/settings", nil)
	reqGetSettings.Header.Set("X-Koda-Session-Token", tok)
	wGetSettings := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wGetSettings, reqGetSettings)
	if wGetSettings.Code != http.StatusOK {
		t.Fatalf("GET /api/engine/settings expected 200, got %d", wGetSettings.Code)
	}

	updateBody := bytes.NewBufferString(`{"defaultMode":"autonomous","maxHandoffs":7,"maxExecutionSteps":25,"maxRetries":4,"maxTaskBudget":10000,"maxRequestBudget":3000,"cloudBrowserActive":true,"requireTier2Prompt":true}`)
	reqPutSettings := newTestReq(http.MethodPut, "/api/engine/settings", updateBody)
	reqPutSettings.Header.Set("Content-Type", "application/json")
	reqPutSettings.Header.Set("X-Koda-Session-Token", tok)
	wPutSettings := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wPutSettings, reqPutSettings)
	if wPutSettings.Code != http.StatusOK {
		t.Fatalf("PUT /api/engine/settings expected 200, got %d: %s", wPutSettings.Code, wPutSettings.Body.String())
	}

	// 3. POST /api/engine/tasks (Autonomous Task Planning & Execution)
	taskPayload := bytes.NewBufferString(`{"goal": "Build an algorithmic caching system with unit tests", "mode": "autonomous"}`)
	reqCreateTask := newTestReq(http.MethodPost, "/api/engine/tasks", taskPayload)
	reqCreateTask.Header.Set("Content-Type", "application/json")
	reqCreateTask.Header.Set("X-Koda-Session-Token", tok)
	wCreateTask := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wCreateTask, reqCreateTask)

	if wCreateTask.Code != http.StatusCreated {
		t.Fatalf("POST /api/engine/tasks expected 201, got %d: %s", wCreateTask.Code, wCreateTask.Body.String())
	}
	var createResp struct {
		Task    engine.TaskRecord `json:"task"`
		Message string            `json:"message"`
	}
	if err := json.Unmarshal(wCreateTask.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("failed unmarshaling task create response: %v", err)
	}
	taskID := createResp.Task.ID
	if taskID == "" {
		t.Fatalf("expected non-empty task ID")
	}

	// 4. GET /api/engine/tasks/{id}
	reqGetTask := newTestReq(http.MethodGet, "/api/engine/tasks/"+taskID, nil)
	reqGetTask.Header.Set("X-Koda-Session-Token", tok)
	wGetTask := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wGetTask, reqGetTask)
	if wGetTask.Code != http.StatusOK {
		t.Fatalf("GET /api/engine/tasks/{id} expected 200, got %d", wGetTask.Code)
	}

	// 5. GET /api/engine/tasks
	reqListTasks := newTestReq(http.MethodGet, "/api/engine/tasks", nil)
	reqListTasks.Header.Set("X-Koda-Session-Token", tok)
	wListTasks := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wListTasks, reqListTasks)
	if wListTasks.Code != http.StatusOK {
		t.Fatalf("GET /api/engine/tasks expected 200, got %d", wListTasks.Code)
	}

	// 6. POST /api/chat (Unified Autonomous Chat)
	_, _ = srv.WalletService().TopUp(context.Background(), "user_primary", 10000000, "top_seed", "Seed balance", nil)
	conv, err := st.CreateConversationForUser("user_primary", "proj_genesis01", "Chat Test", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("failed to create test conversation: %v", err)
	}
	chatPayload := bytes.NewBufferString(fmt.Sprintf(`{"conversationId": %q, "prompt": "Hello Koda, explain your autonomous engine architecture", "mode": "autonomous"}`, conv.ID))
	reqChat := newTestReq(http.MethodPost, "/api/chat", chatPayload)
	reqChat.Header.Set("Content-Type", "application/json")
	reqChat.Header.Set("X-Koda-Session-Token", tok)
	wChat := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wChat, reqChat)

	if wChat.Code != http.StatusOK {
		t.Fatalf("POST /api/chat expected 200, got %d: %s", wChat.Code, wChat.Body.String())
	}

	// 7. Desktop Companion Pairing Handshake
	pairPayload := bytes.NewBufferString(`{"deviceName": "Test Dev Workstation", "authorizedPorts": [3000, 8080]}`)
	reqPair := newTestReq(http.MethodPost, "/api/engine/companion/pair", pairPayload)
	reqPair.Header.Set("Content-Type", "application/json")
	reqPair.Header.Set("X-Koda-Session-Token", tok)
	wPair := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wPair, reqPair)

	if wPair.Code != http.StatusCreated {
		t.Fatalf("POST /api/engine/companion/pair expected 201, got %d: %s", wPair.Code, wPair.Body.String())
	}
	var pairResp struct {
		PairingToken string `json:"pairingToken"`
	}
	_ = json.Unmarshal(wPair.Body.Bytes(), &pairResp)
	if pairResp.PairingToken == "" {
		t.Fatalf("expected valid pairing token")
	}

	connPayload := bytes.NewBufferString(`{"pairingToken": "` + pairResp.PairingToken + `"}`)
	reqConnect := newTestReq(http.MethodPost, "/api/engine/companion/connect", connPayload)
	reqConnect.Header.Set("Content-Type", "application/json")
	reqConnect.Header.Set("X-Koda-Session-Token", tok)
	wConnect := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wConnect, reqConnect)

	if wConnect.Code != http.StatusOK {
		t.Fatalf("POST /api/engine/companion/connect expected 200, got %d: %s", wConnect.Code, wConnect.Body.String())
	}
}

func TestEngineAPI_UnauthenticatedRequestsBlocked(t *testing.T) {
	srv, _, cleanup := setupTestServerWithEngine(t)
	defer cleanup()

	// 1. GET /api/engine/tasks -> 401
	r1 := newTestReq(http.MethodGet, "/api/engine/tasks", nil)
	w1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w1, r1)
	if w1.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthenticated tasks list, got %d", w1.Code)
	}

	// 2. POST /api/engine/tasks -> 401
	r2 := newTestReq(http.MethodPost, "/api/engine/tasks", bytes.NewBufferString(`{"goal":"hack"}`))
	r2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w2, r2)
	if w2.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthenticated task creation, got %d", w2.Code)
	}

	// 3. POST /api/chat -> 401
	r3 := newTestReq(http.MethodPost, "/api/chat", bytes.NewBufferString(`{"prompt":"hello"}`))
	r3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w3, r3)
	if w3.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthenticated chat, got %d", w3.Code)
	}
}

func TestEngineAPI_IDORProtectionBetweenUsers(t *testing.T) {
	srv, st, cleanup := setupTestServerWithEngine(t)
	defer cleanup()

	// Create Session for User A (Alice)
	sessionAlice := domain.UserSession{
		ID:         "sess_alice_token_123",
		GoogleSub:  "user_alice_google_sub",
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(24 * time.Hour),
		LastSeenAt: time.Now().UTC(),
	}
	_ = st.SaveSession(sessionAlice)

	// Create Session for User B (Bob)
	sessionBob := domain.UserSession{
		ID:         "sess_bob_token_456",
		GoogleSub:  "user_bob_google_sub",
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(24 * time.Hour),
		LastSeenAt: time.Now().UTC(),
	}
	_ = st.SaveSession(sessionBob)

	// Step 1: Alice creates an engine task
	alicePayload := bytes.NewBufferString(`{"goal": "Alice secret proprietary model training", "mode": "autonomous"}`)
	reqAlice := newTestReq(http.MethodPost, "/api/engine/tasks", alicePayload)
	reqAlice.Header.Set("Content-Type", "application/json")
	reqAlice.Header.Set("X-Koda-Session-Token", sessionAlice.ID)
	wAlice := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wAlice, reqAlice)

	if wAlice.Code != http.StatusCreated {
		t.Fatalf("Alice task creation failed: %d: %s", wAlice.Code, wAlice.Body.String())
	}
	var created struct {
		Task engine.TaskRecord `json:"task"`
	}
	_ = json.Unmarshal(wAlice.Body.Bytes(), &created)
	taskID := created.Task.ID

	// Step 2: Bob tries to inspect Alice's task -> MUST return 404 (IDOR blocked without info leak)
	reqBobGet := newTestReq(http.MethodGet, "/api/engine/tasks/"+taskID, nil)
	reqBobGet.Header.Set("X-Koda-Session-Token", sessionBob.ID)
	wBobGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBobGet, reqBobGet)

	if wBobGet.Code != http.StatusNotFound {
		t.Errorf("expected 404 Not Found when Bob tries to access Alice's task, got %d: %s", wBobGet.Code, wBobGet.Body.String())
	}

	// Step 3: Bob tries to cancel Alice's task -> MUST return 404
	reqBobCancel := newTestReq(http.MethodPost, "/api/engine/tasks/"+taskID+"/cancel", nil)
	reqBobCancel.Header.Set("X-Koda-Session-Token", sessionBob.ID)
	wBobCancel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBobCancel, reqBobCancel)

	if wBobCancel.Code != http.StatusNotFound {
		t.Errorf("expected 404 when Bob tries to cancel Alice's task, got %d", wBobCancel.Code)
	}

	// Step 4: Bob tries to approve Alice's task -> MUST return 404
	reqBobApprove := newTestReq(http.MethodPost, "/api/engine/tasks/"+taskID+"/approve", bytes.NewBufferString(`{"approvalId":"fake","approved":true}`))
	reqBobApprove.Header.Set("Content-Type", "application/json")
	reqBobApprove.Header.Set("X-Koda-Session-Token", sessionBob.ID)
	wBobApprove := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBobApprove, reqBobApprove)

	if wBobApprove.Code != http.StatusNotFound {
		t.Errorf("expected 404 when Bob tries to approve Alice's task, got %d", wBobApprove.Code)
	}

	// Step 5: Bob lists tasks -> MUST NOT include Alice's task
	reqBobList := newTestReq(http.MethodGet, "/api/engine/tasks", nil)
	reqBobList.Header.Set("X-Koda-Session-Token", sessionBob.ID)
	wBobList := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wBobList, reqBobList)

	var bobTasks struct {
		Tasks []engine.TaskRecord `json:"tasks"`
		Count int                 `json:"count"`
	}
	_ = json.Unmarshal(wBobList.Body.Bytes(), &bobTasks)
	for _, bt := range bobTasks.Tasks {
		if bt.ID == taskID {
			t.Errorf("Bob's task list leaked Alice's task: %s", taskID)
		}
	}

	// Step 6: Alice CAN inspect her own task
	reqAliceGet := newTestReq(http.MethodGet, "/api/engine/tasks/"+taskID, nil)
	reqAliceGet.Header.Set("X-Koda-Session-Token", sessionAlice.ID)
	wAliceGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(wAliceGet, reqAliceGet)
	if wAliceGet.Code != http.StatusOK {
		t.Errorf("Alice should be able to get her own task, got %d", wAliceGet.Code)
	}
}

func TestEngineAPI_ManualModeExplicitUnavailableError(t *testing.T) {
	srv, _, cleanup := setupTestServerWithEngine(t)
	defer cleanup()

	tok := srv.SessionToken()

	// Request manual mode with unknown model
	payload := bytes.NewBufferString(`{"goal": "Build an app", "mode": "manual", "provider": "chatgpt", "model": "gpt-unknown-future"}`)
	req := newTestReq(http.MethodPost, "/api/engine/tasks", payload)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Koda-Session-Token", tok)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 Service Unavailable for missing manual provider/model, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "MANUAL_PROVIDER_UNAVAILABLE") {
		t.Errorf("expected MANUAL_PROVIDER_UNAVAILABLE error code, got: %s", w.Body.String())
	}
}
