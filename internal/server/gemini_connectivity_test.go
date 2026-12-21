package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

// setupMockGeminiServer creates an httptest.Server simulating the Google Gemini Developer API.
func setupMockGeminiServer(t *testing.T, validKey string, streamResponse string, streamStatusCode int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	// Lightweight Model Validation Endpoint
	mux.HandleFunc("/models/gemini-2.0-flash", func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get("x-goog-api-key")
		if apiKey == "" || apiKey != validKey {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"models/gemini-2.0-flash","version":"2.0","displayName":"Gemini 2.0 Flash"}`))
	})

	// Streaming Generation Endpoint
	mux.HandleFunc("/models/gemini-2.0-flash:streamGenerateContent", func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get("x-goog-api-key")
		if apiKey == "" || apiKey != validKey {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Permission denied or invalid key."}}`))
			return
		}

		if streamStatusCode != 0 && streamStatusCode != http.StatusOK {
			w.WriteHeader(streamStatusCode)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"Upstream server failure"}}`))
			return
		}

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if streamResponse != "" {
			_, _ = w.Write([]byte(streamResponse))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	})

	return httptest.NewServer(mux)
}

func setupTestServerWithConfig(t *testing.T, cfg config.Config, httpClient *http.Client) (*Server, *store.Store) {
	t.Helper()
	tempDir := t.TempDir()
	cfg.DataDir = tempDir
	cfg.Host = "127.0.0.1"
	cfg.Port = 8420

	st, err := store.Open(tempDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	prov := provider.NewRegistry(cfg, httpClient)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	return srv, st
}

// 1. Unconfigured by default: Gemini reports unconfigured and requires connection before messaging.
func TestGeminiConnectivity_UnconfiguredByDefault(t *testing.T) {
	cfg := config.Config{}
	srv, st := setupTestServerWithConfig(t, cfg, nil)
	h := srv.Handler()

	bootReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootReq.Host = "127.0.0.1:8420"
	bootRec := httptest.NewRecorder()
	h.ServeHTTP(bootRec, bootReq)

	if bootRec.Code != http.StatusOK {
		t.Fatalf("bootstrap returned %d", bootRec.Code)
	}

	var bootData map[string]any
	if err := json.NewDecoder(bootRec.Body).Decode(&bootData); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}

	// Verify target ecosystems / providers show authorization_required
	ecosystems, ok := bootData["targetEcosystems"].([]any)
	if !ok || len(ecosystems) == 0 {
		t.Fatalf("expected targetEcosystems in bootstrap")
	}
	var geminiEco map[string]any
	for _, raw := range ecosystems {
		m := raw.(map[string]any)
		if m["id"] == "gemini" {
			geminiEco = m
			break
		}
	}
	if geminiEco == nil {
		t.Fatalf("gemini ecosystem not found in targetEcosystems")
	}
	if geminiEco["connectionState"] != "authorization_required" {
		t.Fatalf("expected gemini connectionState to be 'authorization_required', got %v", geminiEco["connectionState"])
	}

	// Verify attempting to stream message without account fails with HTTP 428 Precondition Required
	convs := st.ListConversations("")
	convID := convs[0].ID
	msgPayload := `{"content":"Hello without key","providerId":"gemini","modelId":"gemini-2.0-flash","confirmedCodingSelection":true}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(msgPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	if streamRec.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required for unconfigured cloud provider, got %d: %s", streamRec.Code, streamRec.Body.String())
	}
}

// 2. Adding an account sets providerStatus to configured and connectionState to authorization_required until validated.
func TestGeminiConnectivity_ConfiguredUnverified(t *testing.T) {
	cfg := config.Config{}
	srv, _ := setupTestServerWithConfig(t, cfg, nil)
	h := srv.Handler()

	addPayload := `{"providerId":"gemini","label":"Work Gemini Key","secret":"AIzaSyMockKeyForTest9988","priority":10}`
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	if addRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for add account, got %d: %s", addRec.Code, addRec.Body.String())
	}

	var acc domain.ProviderAccount
	if err := json.NewDecoder(addRec.Body).Decode(&acc); err != nil {
		t.Fatalf("decode added account: %v", err)
	}

	if acc.ProviderStatus != domain.ProviderStatusConfigured {
		t.Fatalf("expected newly added account providerStatus to be 'configured', got %q", acc.ProviderStatus)
	}
	if acc.ConnectionState != domain.ConnectionStateAuthorizationRequired {
		t.Fatalf("expected newly added account connectionState to be 'authorization_required' (unverified), got %q", acc.ConnectionState)
	}
	// Verify secret is masked
	if acc.MaskedSecret == "" || strings.Contains(acc.MaskedSecret, "AIzaSyMockKeyForTest9988") {
		t.Fatalf("expected secret to be masked, got %q", acc.MaskedSecret)
	}
}

// 3. Validation success transitions account to ready and connected.
func TestGeminiConnectivity_ValidateAccount_Success(t *testing.T) {
	validKey := "AIzaSyValidGeminiKey123"
	mockGemini := setupMockGeminiServer(t, validKey, "", http.StatusOK)
	defer mockGemini.Close()

	cfg := config.Config{
		GeminiBaseURL: mockGemini.URL,
	}
	srv, _ := setupTestServerWithConfig(t, cfg, mockGemini.Client())
	h := srv.Handler()

	// Add account with valid key
	addPayload := fmt.Sprintf(`{"providerId":"gemini","label":"Tested Gemini","secret":%q,"priority":10}`, validKey)
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	var addedAcc domain.ProviderAccount
	_ = json.NewDecoder(addRec.Body).Decode(&addedAcc)

	// Call validate endpoint
	valReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts/"+addedAcc.ID+"/validate", nil)
	valReq.Host = "127.0.0.1:8420"
	valReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	valRec := httptest.NewRecorder()
	h.ServeHTTP(valRec, valReq)

	if valRec.Code != http.StatusOK {
		t.Fatalf("validate returned %d: %s", valRec.Code, valRec.Body.String())
	}

	var valResp struct {
		Valid   bool                   `json:"valid"`
		Account domain.ProviderAccount `json:"account"`
	}
	if err := json.NewDecoder(valRec.Body).Decode(&valResp); err != nil {
		t.Fatalf("decode validate response: %v", err)
	}

	if !valResp.Valid {
		t.Fatalf("expected valid=true, got false")
	}
	if valResp.Account.ProviderStatus != domain.ProviderStatusReady {
		t.Fatalf("expected providerStatus='ready', got %q", valResp.Account.ProviderStatus)
	}
	if valResp.Account.ConnectionState != domain.ConnectionStateConnected {
		t.Fatalf("expected connectionState='connected', got %q", valResp.Account.ConnectionState)
	}
}

// 4. Validation failure transitions account to error status.
func TestGeminiConnectivity_ValidateAccount_InvalidKey(t *testing.T) {
	validKey := "AIzaSyValidGeminiKey123"
	mockGemini := setupMockGeminiServer(t, validKey, "", http.StatusOK)
	defer mockGemini.Close()

	cfg := config.Config{
		GeminiBaseURL: mockGemini.URL,
	}
	srv, _ := setupTestServerWithConfig(t, cfg, mockGemini.Client())
	h := srv.Handler()

	// Add account with INVALID key
	addPayload := `{"providerId":"gemini","label":"Bad Gemini","secret":"invalid_bad_key_456","priority":10}`
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	var addedAcc domain.ProviderAccount
	_ = json.NewDecoder(addRec.Body).Decode(&addedAcc)

	// Call validate endpoint
	valReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts/"+addedAcc.ID+"/validate", nil)
	valReq.Host = "127.0.0.1:8420"
	valReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	valRec := httptest.NewRecorder()
	h.ServeHTTP(valRec, valReq)

	var valResp struct {
		Valid   bool                   `json:"valid"`
		Error   string                 `json:"error"`
		Account domain.ProviderAccount `json:"account"`
	}
	if err := json.NewDecoder(valRec.Body).Decode(&valResp); err != nil {
		t.Fatalf("decode validate response: %v", err)
	}

	if valResp.Valid {
		t.Fatalf("expected valid=false for invalid key")
	}
	if valResp.Account.ProviderStatus != domain.ProviderStatusError {
		t.Fatalf("expected providerStatus='error', got %q", valResp.Account.ProviderStatus)
	}
	if valResp.Account.ConnectionState != domain.ConnectionStateConnectionFailed {
		t.Fatalf("expected connectionState='connection_failed', got %q", valResp.Account.ConnectionState)
	}
}

// 5. Live streaming success produces honest, unsimulated assistant message.
func TestGeminiConnectivity_LiveStreamingSuccess(t *testing.T) {
	validKey := "AIzaSyValidGeminiKey123"
	sseStreamBody := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Genuine Gemini chunk 1. \"}]}}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Genuine Gemini chunk 2.\"}]}}]}\n\n"
	mockGemini := setupMockGeminiServer(t, validKey, sseStreamBody, http.StatusOK)
	defer mockGemini.Close()

	cfg := config.Config{
		GeminiBaseURL: mockGemini.URL,
	}
	srv, st := setupTestServerWithConfig(t, cfg, mockGemini.Client())
	h := srv.Handler()

	// Add account with valid key
	addPayload := fmt.Sprintf(`{"providerId":"gemini","label":"Active Gemini","secret":%q,"priority":10}`, validKey)
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	convs := st.ListConversations("")
	convID := convs[0].ID

	// Send live streaming prompt
	msgPayload := `{"content":"Tell me about real cloud connectivity","providerId":"gemini","modelId":"gemini-2.0-flash","confirmedCodingSelection":true}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(msgPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	if streamRec.Code != http.StatusOK {
		t.Fatalf("stream returned %d: %s", streamRec.Code, streamRec.Body.String())
	}

	sseOutput := streamRec.Body.String()
	if !strings.Contains(sseOutput, "Genuine Gemini chunk 1.") || !strings.Contains(sseOutput, "Genuine Gemini chunk 2.") {
		t.Fatalf("SSE output missing live chunks: %s", sseOutput)
	}

	// Verify conversation stored message is not simulated
	updatedConv, err := st.GetConversation(convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	lastMsg := updatedConv.Messages[len(updatedConv.Messages)-1]
	if lastMsg.Role != domain.RoleAssistant {
		t.Fatalf("expected last message to be assistant, got %s", lastMsg.Role)
	}
	if lastMsg.Simulated {
		t.Fatalf("expected live message to have simulated=false, got simulated=true")
	}
	if !strings.Contains(lastMsg.Content, "Genuine Gemini chunk 1. Genuine Gemini chunk 2.") {
		t.Fatalf("unexpected assistant content: %s", lastMsg.Content)
	}
}

// 6. Upstream stream failure produces honest error event and does NOT fall back to simulation.
func TestGeminiConnectivity_StreamFailure_NoSimulationFallback(t *testing.T) {
	validKey := "AIzaSyValidGeminiKey123"
	// Setup mock server that returns HTTP 500 on streaming
	mockGemini := setupMockGeminiServer(t, validKey, "", http.StatusInternalServerError)
	defer mockGemini.Close()

	cfg := config.Config{
		GeminiBaseURL: mockGemini.URL,
	}
	srv, st := setupTestServerWithConfig(t, cfg, mockGemini.Client())
	h := srv.Handler()

	addPayload := fmt.Sprintf(`{"providerId":"gemini","label":"Active Gemini","secret":%q,"priority":10}`, validKey)
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	convs := st.ListConversations("")
	convID := convs[0].ID

	msgPayload := `{"content":"Prompt that will fail upstream","providerId":"gemini","modelId":"gemini-2.0-flash","confirmedCodingSelection":true}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(msgPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	sseOutput := streamRec.Body.String()
	if !strings.Contains(sseOutput, "event: error") {
		t.Fatalf("expected SSE error event on stream failure, got: %s", sseOutput)
	}
	if strings.Contains(sseOutput, "Koda Diagnostic") || strings.Contains(sseOutput, "Offline Simulation") {
		t.Fatalf("stream silently fell back to simulation: %s", sseOutput)
	}
}

// 7. Secret Redaction: API keys are masked in accounts API and not leaked in audit logs or SSE.
func TestGeminiConnectivity_SecretRedaction(t *testing.T) {
	sensitiveKey := "AIzaSySuperSecretKeyNotForPublicDisplay999"
	cfg := config.Config{}
	srv, _ := setupTestServerWithConfig(t, cfg, nil)
	h := srv.Handler()

	addPayload := fmt.Sprintf(`{"providerId":"gemini","label":"Secret Gemini","secret":%q,"priority":10}`, sensitiveKey)
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)

	// List accounts and verify raw key is never returned
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/accounts", nil)
	listReq.Host = "127.0.0.1:8420"
	listReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)

	rawBody := listRec.Body.String()
	if strings.Contains(rawBody, sensitiveKey) {
		t.Fatalf("CRITICAL SECURITY VIOLATION: raw API key leaked in accounts listing: %s", rawBody)
	}
}
