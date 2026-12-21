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

func TestFreshWorkspace_DefaultsToCloudModelNotSandbox(t *testing.T) {
	h, st, tok := setupTestHandler(t)

	// 1. Verify seed conversation created in a fresh workspace defaults to registered cloud provider
	convs := st.ListConversations("")
	if len(convs) == 0 {
		t.Fatalf("expected seeded conversation in fresh workspace")
	}
	seedConv := convs[0]
	if seedConv.ProviderID != "gemini" {
		t.Fatalf("expected fresh workspace seed conversation to default to 'gemini', got %q", seedConv.ProviderID)
	}
	if seedConv.ModelID != "gemini-2.0-flash" {
		t.Fatalf("expected fresh workspace seed conversation model to be 'gemini-2.0-flash', got %q", seedConv.ModelID)
	}

	// 2. Verify bootstrap payload also exposes the cloud model default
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
	rawConvs, ok := bootData["conversations"].([]any)
	if !ok || len(rawConvs) == 0 {
		t.Fatalf("expected conversations in bootstrap")
	}
	firstConv := rawConvs[0].(map[string]any)
	if firstConv["providerId"] != "gemini" || firstConv["modelId"] != "gemini-2.0-flash" {
		t.Fatalf("expected bootstrap conversation providerId='gemini' modelId='gemini-2.0-flash', got %v / %v", firstConv["providerId"], firstConv["modelId"])
	}

	// 3. Creating a new conversation without explicit provider/model must also default to registered cloud model
	proj := st.ListProjects()[0]
	createBody := fmt.Sprintf(`{"projectId":%q,"title":"Unspecified Provider Thread"}`, proj.ID)
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations", strings.NewReader(createBody))
	createReq.Host = "127.0.0.1:8420"
	createReq.Header.Set("X-Koda-Session-Token", tok)
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", createRec.Code, createRec.Body.String())
	}
	var newConv domain.Conversation
	if err := json.NewDecoder(createRec.Body).Decode(&newConv); err != nil {
		t.Fatalf("decode new conversation: %v", err)
	}
	if newConv.ProviderID != "gemini" {
		t.Fatalf("expected new conversation default provider to be 'gemini', got %q", newConv.ProviderID)
	}
	if newConv.ModelID != "gemini-3.5-flash" {
		t.Fatalf("expected new conversation default model to be 'gemini-3.5-flash', got %q", newConv.ModelID)
	}
}

func TestExistingConversation_PreservesExplicitProvider(t *testing.T) {
	_, st, _ := setupTestHandler(t)
	proj := st.ListProjects()[0]

	// Explicitly create a diagnostic sandbox conversation
	sandboxConv, err := st.CreateConversation(proj.ID, "Offline Diagnostics", "koda-sandbox", "koda-diagnostic-v1")
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if sandboxConv.ProviderID != "koda-sandbox" || sandboxConv.ModelID != "koda-diagnostic-v1" {
		t.Fatalf("expected explicit sandbox conversation, got %s / %s", sandboxConv.ProviderID, sandboxConv.ModelID)
	}

	// Explicitly create a Claude conversation
	claudeConv, err := st.CreateConversation(proj.ID, "Claude Thread", "claude", "claude-3-5-sonnet-20241022")
	if err != nil {
		t.Fatalf("create claude conversation: %v", err)
	}

	// Update title and verify provider/model are strictly preserved
	updated, err := st.UpdateConversation(claudeConv.ID, "Renamed Claude Thread", "", "")
	if err != nil {
		t.Fatalf("update conversation: %v", err)
	}
	if updated.ProviderID != "claude" || updated.ModelID != "claude-3-5-sonnet-20241022" {
		t.Fatalf("provider/model mutated on title update: %s / %s", updated.ProviderID, updated.ModelID)
	}

	retrieved, err := st.GetConversation(sandboxConv.ID)
	if err != nil {
		t.Fatalf("get sandbox conversation: %v", err)
	}
	if retrieved.ProviderID != "koda-sandbox" || retrieved.ModelID != "koda-diagnostic-v1" {
		t.Fatalf("retrieved sandbox conversation mutated: %s / %s", retrieved.ProviderID, retrieved.ModelID)
	}
}

func TestNormalChat_MissingCredentials_ReturnsHonestErrorWithoutSimulation(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	convs := st.ListConversations("")
	convID := convs[0].ID

	// Send normal prompt for Gemini when no active account exists in Vault
	streamPayload := `{"content":"Explain quantum annealing","providerId":"gemini","modelId":"gemini-2.0-flash"}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(streamPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", tok)
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	// Must be rejected with HTTP 428 Precondition Required
	if streamRec.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required for missing credentials, got %d: %s", streamRec.Code, streamRec.Body.String())
	}

	respBody := streamRec.Body.String()
	if !strings.Contains(respBody, "ACCOUNT_REQUIRED") {
		t.Fatalf("expected ACCOUNT_REQUIRED error code in response: %s", respBody)
	}
	if !strings.Contains(respBody, "Strict Account Gateway") {
		t.Fatalf("expected Strict Account Gateway explanation in response: %s", respBody)
	}

	// Verify no simulated response was produced or appended to conversation
	curConv, err := st.GetConversation(convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	for _, m := range curConv.Messages {
		if m.Role == domain.RoleAssistant && strings.Contains(m.Content, "quantum annealing") {
			t.Fatalf("simulated response was unexpectedly stored: %+v", m)
		}
	}

	// Verify security audit record
	audits := st.ListAuditEvents(10)
	foundAudit := false
	for _, a := range audits {
		if a.Action == "security.account_required_blocked" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected security.account_required_blocked audit log entry")
	}
}

func TestExplicitDiagnosticSandbox_Execution(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	convs := st.ListConversations("")
	convID := convs[0].ID

	// Explicitly request the diagnostic sandbox
	streamPayload := `{"content":"Run diagnostic memory check","providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(streamPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", tok)
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	if streamRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for explicit diagnostic sandbox, got %d: %s", streamRec.Code, streamRec.Body.String())
	}

	sseOutput := streamRec.Body.String()
	if !strings.Contains(sseOutput, "event: meta") {
		t.Fatalf("expected meta event in SSE: %s", sseOutput)
	}
	if !strings.Contains(sseOutput, "event: delta") {
		t.Fatalf("expected delta event in SSE: %s", sseOutput)
	}
	if !strings.Contains(sseOutput, "event: done") {
		t.Fatalf("expected done event in SSE: %s", sseOutput)
	}

	// Verify assistant message is explicitly marked simulated: true
	curConv, _ := st.GetConversation(convID)
	var lastMsg domain.Message
	if len(curConv.Messages) > 0 {
		lastMsg = curConv.Messages[len(curConv.Messages)-1]
	}
	if lastMsg.Role != domain.RoleAssistant || !lastMsg.Simulated {
		t.Fatalf("expected diagnostic message to be explicitly flagged Simulated=true, got: %+v", lastMsg)
	}
}

func TestStreamingCloudFailure_DoesNotFallBackToSandbox(t *testing.T) {
	// 1. Mock upstream server that fails midway
	failMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintln(w, `{"error":{"message":"Internal quota exceeded on cloud upstream"}}`)
	}))
	defer failMock.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:          "127.0.0.1",
		Port:          8420,
		DataDir:       t.TempDir(),
		AllowedHosts:  []string{"example.com"},
		GeminiAPIKey:  "mock-key",
		GeminiBaseURL: failMock.URL,
	}

	prov := provider.NewRegistry(cfg, failMock.Client())
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}
	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Add an active account via authenticated API so the account gateway passes
	addPayload := `{"providerId":"gemini","label":"Active Gemini","secret":"mock-secret","priority":10}`
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Host = "127.0.0.1:8420"
	addReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	addRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(addRec, addReq)
	if addRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for adding account, got %d: %s", addRec.Code, addRec.Body.String())
	}

	convs := st.ListConversations("")
	convID := convs[0].ID

	// Send message to Gemini which will fail upstream
	streamPayload := `{"content":"Cloud query that will fail","providerId":"gemini","modelId":"gemini-2.0-flash","confirmedCodingSelection":true}`
	streamReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(streamPayload))
	streamReq.Host = "127.0.0.1:8420"
	streamReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	streamRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(streamRec, streamReq)

	sseOutput := streamRec.Body.String()
	// Must emit an error event, NOT a silent fallback to diagnostic simulation
	if !strings.Contains(sseOutput, "event: error") {
		t.Fatalf("expected SSE error event on stream failure, got: %s", sseOutput)
	}
	if strings.Contains(sseOutput, "Koda Diagnostic") || strings.Contains(sseOutput, "Offline Simulation") {
		t.Fatalf("stream silently fell back to diagnostic simulation: %s", sseOutput)
	}
}
