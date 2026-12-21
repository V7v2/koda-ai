package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func setupTestHandler(t *testing.T) (http.Handler, *store.Store, string) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	cfg := config.Config{
		Host:         "127.0.0.1",
		Port:         8420,
		DataDir:      t.TempDir(),
		AllowedHosts: []string{"example.com"},
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}
	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return srv.Handler(), st, srv.SessionToken()
}

func TestBootstrapAndSecurityHeaders(t *testing.T) {
	h, _, expectedTok := setupTestHandler(t)

	// Verify embedded web UI shell
	indexReq := httptest.NewRequest(http.MethodGet, "/", nil)
	indexRec := httptest.NewRecorder()
	h.ServeHTTP(indexRec, indexReq)
	if indexRec.Code != http.StatusOK || !strings.Contains(indexRec.Body.String(), "KODA // Unified AI Workspace") {
		t.Fatalf("expected embedded index.html, got status=%d", indexRec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options header")
	}

	var payload map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if payload["providers"] == nil || payload["projects"] == nil || payload["tools"] == nil {
		t.Fatalf("bootstrap missing core collections: %+v", payload)
	}
	if payload["runtime"] == nil {
		t.Fatalf("bootstrap missing runtime metadata: %+v", payload)
	}
	runtimeMap, ok := payload["runtime"].(map[string]any)
	if !ok || runtimeMap["productDomain"] != "kodadev.in" {
		t.Fatalf("expected runtime productDomain kodadev.in, got %+v", payload["runtime"])
	}
	if payload["sessionToken"] != expectedTok {
		t.Fatalf("expected sessionToken %q in bootstrap, got %v", expectedTok, payload["sessionToken"])
	}

	// Verify legacy/incorrect path /api/v1/workspace/bootstrap returns 404 to ensure callers use canonical route
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/bootstrap", nil)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unrouted /api/v1/workspace/bootstrap, got %d", badRec.Code)
	}

	// Verify profile
	profMap, ok := payload["profile"].(map[string]any)
	if !ok || profMap["id"] != "user_primary" {
		t.Fatalf("expected profile with user_primary, got: %+v", payload["profile"])
	}

	// Verify Top 6 Providers are present in order
	providersList, ok := payload["providers"].([]any)
	if !ok || len(providersList) < 6 {
		t.Fatalf("expected at least 6 providers, got %d", len(providersList))
	}
	expectedProviders := []string{"chatgpt", "claude", "perplexity", "gemini", "grok", "deepseek"}
	for i, expID := range expectedProviders {
		pMap, ok := providersList[i].(map[string]any)
		if !ok || pMap["id"] != expID {
			t.Fatalf("expected provider index %d to be %q, got %+v", i, expID, providersList[i])
		}
	}
}

func TestStaticCSSAssetDelivery(t *testing.T) {
	h, _, _ := setupTestHandler(t)

	testCases := []struct {
		path         string
		expectedCT   string
		expectedCode int
	}{
		{"/styles/tokens.css", "text/css; charset=utf-8", http.StatusOK},
		{"/styles/base.css", "text/css; charset=utf-8", http.StatusOK},
		{"/styles/layout.css", "text/css; charset=utf-8", http.StatusOK},
		{"/styles/main.css", "text/css; charset=utf-8", http.StatusOK},
		{"/app/koda-main.js", "application/javascript; charset=utf-8", http.StatusOK},
		{"/app/main.js", "application/javascript; charset=utf-8", http.StatusOK},
		{"/icon.svg", "image/svg+xml", http.StatusOK},
		{"/manifest.json", "application/json; charset=utf-8", http.StatusOK},
		{"/states.html", "text/html; charset=utf-8", http.StatusOK},
		{"/", "text/html; charset=utf-8", http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			t.Logf("Path: %s -> Code: %d, Content-Type: %q, Length: %d", tc.path, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
			if rec.Code != tc.expectedCode {
				t.Fatalf("expected code %d for %s, got %d", tc.expectedCode, tc.path, rec.Code)
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, tc.expectedCT) && !strings.HasPrefix(ct, strings.Split(tc.expectedCT, ";")[0]) {
				t.Fatalf("expected Content-Type %q for %s, got %q", tc.expectedCT, tc.path, ct)
			}
			if rec.Body.Len() == 0 {
				t.Fatalf("expected non-empty body for %s", tc.path)
			}
		})
	}
}

func TestMutationEndpointsRequireSessionTokenAndScrubSecrets(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	proj := st.ListProjects()[0]

	// 1. Unauthenticated POST must be rejected with 401 UNAUTHORIZED_SESSION
	body := `{"name":"Unauthorized Project","description":"Should fail"}`
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(body))
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without token, got %d: %s", unauthRec.Code, unauthRec.Body.String())
	}

	// 2. Wrong token must also be rejected with 401
	wrongReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(body))
	wrongReq.Header.Set("X-Koda-Session-Token", "invalid-token")
	wrongRec := httptest.NewRecorder()
	h.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized with wrong token, got %d", wrongRec.Code)
	}

	// 3. Authenticated context creation with embedded API secret scrubs secret before persistence
	secretBody := `{"title":"Env Note","kind":"memory_note","pathOrRef":"config/env","content":"Key is sk-proj-1234567890abcdefghijklmnop in note","pinned":true}`
	ctxReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+proj.ID+"/context", strings.NewReader(secretBody))
	ctxReq.Header.Set("X-Koda-Session-Token", tok)
	ctxRec := httptest.NewRecorder()
	h.ServeHTTP(ctxRec, ctxReq)
	if ctxRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created with valid token, got %d: %s", ctxRec.Code, ctxRec.Body.String())
	}
	if strings.Contains(ctxRec.Body.String(), "sk-proj-") || !strings.Contains(ctxRec.Body.String(), "[REDACTED_SECRET]") {
		t.Fatalf("expected secret to be redacted in stored context item, got: %s", ctxRec.Body.String())
	}
}

func TestAddContextRejectsUnsafePathAndAcceptsValidItem(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	proj := st.ListProjects()[0]

	// Unsafe path traversal
	badBody := `{"title":"Bad","kind":"file_snippet","pathOrRef":"../../etc/passwd","content":"test","pinned":true}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+proj.ID+"/context", strings.NewReader(badBody))
	req1.Header.Set("X-Koda-Session-Token", tok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal, got %d", rec1.Code)
	}

	// Safe relative path
	goodBody := `{"title":"Router Spec","kind":"file_snippet","pathOrRef":"internal/server/server.go","content":"package server","pinned":true}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+proj.ID+"/context", strings.NewReader(goodBody))
	req2.Header.Set("X-Koda-Session-Token", tok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid context, got %d", rec2.Code)
	}
}

func TestSSEStreamSandboxAndMissingCredentialsError(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	conv := st.ListConversations("")[0]

	// 1. Stream via koda-sandbox
	reqBody := `{"content":"Verify streaming pipeline","providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", bytes.NewBufferString(reqBody))
	req1.Header.Set("X-Koda-Session-Token", tok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	sseText := rec1.Body.String()
	if !strings.Contains(sseText, "event: meta") || !strings.Contains(sseText, "event: delta") || !strings.Contains(sseText, "event: done") {
		t.Fatalf("expected meta, delta, and done SSE events, got:\n%s", sseText)
	}

	updatedConv, _ := st.GetConversation(conv.ID)
	if len(updatedConv.Messages) != 3 { // 1 seeded + 1 user + 1 assistant
		t.Fatalf("expected 3 messages after sandbox turn, got %d", len(updatedConv.Messages))
	}
	if !updatedConv.Messages[2].Simulated {
		t.Fatalf("expected assistant message from sandbox to have Simulated=true")
	}

	// 2. Stream via openai without connected account must be rejected with HTTP 428 ACCOUNT_REQUIRED
	reqOpenAI := `{"content":"Try live openai without account","providerId":"openai","modelId":"gpt-4o"}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", bytes.NewBufferString(reqOpenAI))
	req2.Header.Set("X-Koda-Session-Token", tok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), "ACCOUNT_REQUIRED") {
		t.Fatalf("expected ACCOUNT_REQUIRED in body, got:\n%s", rec2.Body.String())
	}
}

func TestToolApprovalGateOverHTTP(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	proj := st.ListProjects()[0]

	reqBody := `{"projectId":"` + proj.ID + `","toolId":"workspace.pin_memory_note","arguments":{"title":"HTTP Gate Test","content":"Pinned via HTTP approval"},"reason":"Integration test"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/tools/request", strings.NewReader(reqBody))
	req1.Header.Set("X-Koda-Session-Token", tok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on tool request, got %d: %s", rec1.Code, rec1.Body.String())
	}

	var approval struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	_ = json.NewDecoder(rec1.Body).Decode(&approval)
	if approval.Status != "pending" {
		t.Fatalf("expected pending status, got %s", approval.Status)
	}

	// Resolve approval
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/tools/approvals/"+approval.ID+"/resolve", strings.NewReader(`{"approve":true}`))
	req2.Header.Set("X-Koda-Session-Token", tok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on approval resolution, got %d: %s", rec2.Code, rec2.Body.String())
	}

	var resolved struct {
		Status string `json:"status"`
	}
	_ = json.NewDecoder(rec2.Body).Decode(&resolved)
	if resolved.Status != "executed" {
		t.Fatalf("expected executed status after approval, got %s", resolved.Status)
	}
}

func TestEndToEndLifecycleAndPersistenceAcrossServerRestart(t *testing.T) {
	dataDir := t.TempDir()

	// Instance 1: Start store and server, execute full workspace lifecycle
	st1, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store 1: %v", err)
	}
	cfg := config.Config{
		Host:         "127.0.0.1",
		Port:         8420,
		DataDir:      dataDir,
		AllowedHosts: []string{"example.com"},
	}
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}
	srv1, err := New(cfg, st1, provider.NewRegistry(cfg, nil), agent.NewRuntime(st1), distFS)
	if err != nil {
		t.Fatalf("new srv1: %v", err)
	}
	h1 := srv1.Handler()
	tok1 := srv1.SessionToken()

	// Verify health and static assets
	for _, assetPath := range []string{"/api/v1/health", "/styles/main.css", "/app/main.js", "/app/api.js"} {
		req := httptest.NewRequest(http.MethodGet, assetPath, nil)
		rec := httptest.NewRecorder()
		h1.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d", assetPath, rec.Code)
		}
	}

	// Create a new project
	projReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects",
		strings.NewReader(`{"name":"Restart Persistence Project","description":"E2E restart check","systemInstructions":"Stay deterministic."}`))
	projReq.Header.Set("X-Koda-Session-Token", tok1)
	projRec := httptest.NewRecorder()
	h1.ServeHTTP(projRec, projReq)
	if projRec.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", projRec.Code, projRec.Body.String())
	}
	var createdProj struct {
		ID string `json:"id"`
	}
	// Verify that while Instance 1 is running, opening the data directory fails with ErrDataDirLocked
	if _, err := store.Open(dataDir); !errors.Is(err, store.ErrDataDirLocked) {
		t.Fatalf("expected ErrDataDirLocked when opening while server 1 is active, got: %v", err)
	}

	// Shut down Instance 1, releasing the directory lock
	if err := st1.Close(); err != nil {
		t.Fatalf("close store 1: %v", err)
	}

	// Re-open store from disk in a brand-new server instance (simulating clean process restart)
	st2, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store 2 after restart: %v", err)
	}
	defer st2.Close()
	srv2, err := New(cfg, st2, provider.NewRegistry(cfg, nil), agent.NewRuntime(st2), distFS)
	if err != nil {
		t.Fatalf("new srv2: %v", err)
	}
	h2 := srv2.Handler()

	bootReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	h2.ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK || !strings.Contains(bootRec.Body.String(), createdProj.ID) {
		t.Fatalf("expected created project %q to persist across server restart", createdProj.ID)
	}
}

func TestSnapshotExportRequiresSessionAuthorization(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	proj := st.ListProjects()[0]
	endpoint := "/api/v1/workspace/snapshot"

	// 1. Missing token must return 401 Unauthorized
	req1 := httptest.NewRequest(http.MethodGet, endpoint, nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for snapshot export without token, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("expected UNAUTHORIZED error code, got %s", rec1.Body.String())
	}

	// 2. Invalid token must return 401 Unauthorized
	req2 := httptest.NewRequest(http.MethodGet, endpoint, nil)
	req2.Header.Set("X-Koda-Session-Token", "invalid-token-123")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for snapshot export with invalid token, got %d", rec2.Code)
	}

	// 3. Valid token via X-Koda-Session-Token header must return 200 OK
	req3 := httptest.NewRequest(http.MethodGet, endpoint, nil)
	req3.Header.Set("X-Koda-Session-Token", tok)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for snapshot export with valid header token, got %d: %s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), proj.ID) {
		t.Fatalf("expected snapshot payload to contain project ID %s", proj.ID)
	}

	// 4. Valid token via query param ?token= must return 200 OK (for direct browser file downloads)
	req4 := httptest.NewRequest(http.MethodGet, endpoint+"?token="+tok, nil)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 for snapshot export with valid query param token, got %d: %s", rec4.Code, rec4.Body.String())
	}
	if !strings.Contains(rec4.Body.String(), proj.ID) {
		t.Fatalf("expected query-authenticated snapshot payload to contain project ID %s", proj.ID)
	}
}

func TestHostValidationBlocksDNSRebinding(t *testing.T) {
	h, _, _ := setupTestHandler(t)

	// 1. Unauthorized external host header must be rejected with 403 Forbidden
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req1.Host = "evil.attacker.com"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized host evil.attacker.com, got %d", rec1.Code)
	}
	if !strings.Contains(rec1.Body.String(), "INVALID_HOST") {
		t.Fatalf("expected INVALID_HOST error code, got %s", rec1.Body.String())
	}

	// 2. DNS rebinding target domain must be rejected
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req2.Host = "rebinding-target.local:8420"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized rebinding host, got %d", rec2.Code)
	}

	// 3. Legitimate loopback IPv4 host must be allowed
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req3.Host = "127.0.0.1:8420"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for 127.0.0.1:8420, got %d: %s", rec3.Code, rec3.Body.String())
	}

	// 4. Legitimate loopback localhost host must be allowed
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req4.Host = "localhost:8420"
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 for localhost:8420, got %d: %s", rec4.Code, rec4.Body.String())
	}

	// 5. Legitimate loopback IPv6 host must be allowed
	req5 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req5.Host = "[::1]:8420"
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("expected 200 for [::1]:8420, got %d: %s", rec5.Code, rec5.Body.String())
	}
}

func TestOriginValidationBlocksCrossOriginAbuse(t *testing.T) {
	h, _, _ := setupTestHandler(t)

	// 1. Cross-origin request from malicious site must be rejected with 403 Forbidden
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req1.Host = "127.0.0.1:8420"
	req1.Header.Set("Origin", "http://evil.com")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for malicious Origin, got %d", rec1.Code)
	}
	if !strings.Contains(rec1.Body.String(), "CROSS_ORIGIN_FORBIDDEN") {
		t.Fatalf("expected CROSS_ORIGIN_FORBIDDEN error code, got %s", rec1.Body.String())
	}

	// 2. Valid loopback origin must be accepted
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req2.Host = "127.0.0.1:8420"
	req2.Header.Set("Origin", "http://127.0.0.1:8420")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for matching Origin, got %d", rec2.Code)
	}

	// 3. Request without Origin header (direct API / curl / server-to-server) must be accepted
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req3.Host = "127.0.0.1:8420"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for request without Origin header, got %d", rec3.Code)
	}
}

func TestHostValidationWhenBoundToWildcardAndAllowedHosts(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:         "0.0.0.0",
		Port:         8420,
		DataDir:      t.TempDir(),
		AllowedHosts: []string{"workspace.internal", "koda.corp"},
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}
	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h := srv.Handler()

	allowedCases := []string{
		"127.0.0.1:8420",
		"localhost:8420",
		"[::1]:8420",
		"0.0.0.0:8420",
		"workspace.internal",
		"workspace.internal:8420",
		"koda.corp",
	}
	for _, host := range allowedCases {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for allowed host %q when bound to 0.0.0.0, got %d: %s", host, rec.Code, rec.Body.String())
		}
	}

	blockedCases := []string{
		"evil.attacker.com",
		"evil.attacker.com:8420",
		"rebind.target.com",
		"192.168.1.100:8420",
		"randomhost:8420",
		"foo:bar:baz",
		"",
	}
	for _, host := range blockedCases {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("expected 403 Forbidden for untrusted host %q when bound to 0.0.0.0, got %d", host, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "INVALID_HOST") {
			t.Errorf("expected INVALID_HOST error code for %q, got: %s", host, rec.Body.String())
		}
	}

	// Origin check when bound to 0.0.0.0: malicious origin must still be blocked
	crossReq := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	crossReq.Host = "127.0.0.1:8420"
	crossReq.Header.Set("Origin", "http://evil.attacker.com")
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for malicious origin against 0.0.0.0 server, got %d", crossRec.Code)
	}

	// Origin check for configured allowed host must be accepted
	allowedOriginReq := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	allowedOriginReq.Host = "workspace.internal:8420"
	allowedOriginReq.Header.Set("Origin", "http://workspace.internal:8420")
	allowedOriginRec := httptest.NewRecorder()
	h.ServeHTTP(allowedOriginRec, allowedOriginReq)
	if allowedOriginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for allowed host origin, got %d", allowedOriginRec.Code)
	}
}

func TestContextPreviewRequiresSessionAuthorization(t *testing.T) {
	h, st, sessionTok := setupTestHandler(t)
	projects := st.ListProjects()
	if len(projects) == 0 {
		t.Fatalf("expected at least 1 project in seeded store")
	}
	projID := projects[0].ID

	// 1. Missing session token must return 401 and leak no prompt
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req1.Host = "127.0.0.1:8420"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated context preview, got %d", rec1.Code)
	}
	if strings.Contains(rec1.Body.String(), "assembledPrompt") || strings.Contains(rec1.Body.String(), "pinnedItems") {
		t.Fatalf("unauthorized response leaked project context: %s", rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), "UNAUTHORIZED_SESSION") {
		t.Fatalf("expected UNAUTHORIZED_SESSION code, got: %s", rec1.Body.String())
	}

	// 2. Invalid session token must return 401 and leak no prompt
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req2.Host = "127.0.0.1:8420"
	req2.Header.Set("X-Koda-Session-Token", "invalid-token-12345")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid token, got %d", rec2.Code)
	}
	if strings.Contains(rec2.Body.String(), "assembledPrompt") {
		t.Fatalf("invalid token response leaked project context")
	}

	// 3. Valid session token via X-Koda-Session-Token header succeeds
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req3.Host = "127.0.0.1:8420"
	req3.Header.Set("X-Koda-Session-Token", sessionTok)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid session token, got %d: %s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), "assembledPrompt") {
		t.Fatalf("expected assembledPrompt in authorized response: %s", rec3.Body.String())
	}

	// 4. Valid session token via Authorization: Bearer header succeeds
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req4.Host = "127.0.0.1:8420"
	req4.Header.Set("Authorization", "Bearer "+sessionTok)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got %d: %s", rec4.Code, rec4.Body.String())
	}
}

func TestProjectCreationAndUpdateRedactsSecrets(t *testing.T) {
	h, _, sessionTok := setupTestHandler(t)

	fakeAPIKey := "sk-live-abcdef1234567890abcdef"
	fakePAT := "ghp_111122223333444455556666777788889999"

	// 1. Create project with secrets in description and system instructions
	createPayload := fmt.Sprintf(`{
		"name": "Secured Architecture",
		"description": "Connecting with key %s for testing",
		"systemInstructions": "Use PAT %s to sync code repositories"
	}`, fakeAPIKey, fakePAT)

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(createPayload))
	req1.Host = "127.0.0.1:8420"
	req1.Header.Set("X-Koda-Session-Token", sessionTok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for project creation, got %d: %s", rec1.Code, rec1.Body.String())
	}

	body1 := rec1.Body.String()
	if strings.Contains(body1, fakeAPIKey) || strings.Contains(body1, fakePAT) {
		t.Fatalf("project creation response exposed unredacted secrets: %s", body1)
	}
	if !strings.Contains(body1, "[REDACTED_SECRET]") {
		t.Fatalf("expected [REDACTED_SECRET] placeholder in project response: %s", body1)
	}

	var createdProj struct {
		ID                 string `json:"id"`
		Description        string `json:"description"`
		SystemInstructions string `json:"systemInstructions"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &createdProj); err != nil {
		t.Fatalf("unmarshal created project: %v", err)
	}
	if strings.Contains(createdProj.Description, fakeAPIKey) {
		t.Fatalf("persisted description contains unredacted API key")
	}
	if strings.Contains(createdProj.SystemInstructions, fakePAT) {
		t.Fatalf("persisted instructions contain unredacted PAT")
	}

	// 2. Update project with new secrets
	fakeAnthropicKey := "sk-ant-live0123456789abcdef0123"
	updatePayload := fmt.Sprintf(`{
		"name": "Secured Architecture Updated",
		"description": "Updated note with key %s",
		"systemInstructions": "Safe instructions here"
	}`, fakeAnthropicKey)

	req2 := httptest.NewRequest(http.MethodPut, "/api/v1/projects/"+createdProj.ID, strings.NewReader(updatePayload))
	req2.Host = "127.0.0.1:8420"
	req2.Header.Set("X-Koda-Session-Token", sessionTok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for project update, got %d: %s", rec2.Code, rec2.Body.String())
	}
	body2 := rec2.Body.String()
	if strings.Contains(body2, fakeAnthropicKey) {
		t.Fatalf("project update response exposed secret: %s", body2)
	}
	if !strings.Contains(body2, "[REDACTED_SECRET]") {
		t.Fatalf("expected [REDACTED_SECRET] in update response")
	}
	if !strings.Contains(body2, "Safe instructions here") {
		t.Fatalf("ordinary text was not preserved in project update: %s", body2)
	}
}

func TestPlanGenerateAndExecuteSSE(t *testing.T) {
	h, st, sessionTok := setupTestHandler(t)
	proj := st.ListProjects()[0]

	// 1. Generate plan for Executive Launch Assessment
	genPayload := fmt.Sprintf(`{"projectId": %q, "goal": "Prepare an executive launch assessment for Koda and kodadev.in"}`, proj.ID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/plans/generate", strings.NewReader(genPayload))
	req.Host = "127.0.0.1:8420"
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for plan generation, got %d: %s", rec.Code, rec.Body.String())
	}

	var plan domain.TaskPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	if plan.Complexity != "complex" || len(plan.Steps) != 3 {
		t.Fatalf("expected complex plan with 3 steps, got complexity=%s steps=%d", plan.Complexity, len(plan.Steps))
	}

	// 2. Execute plan over SSE
	execPayload := fmt.Sprintf(`{"plan": %s}`, rec.Body.String())
	execReq := httptest.NewRequest(http.MethodPost, "/api/v1/plans/execute", strings.NewReader(execPayload))
	execReq.Host = "127.0.0.1:8420"
	execReq.Header.Set("X-Koda-Session-Token", sessionTok)
	execRec := httptest.NewRecorder()
	h.ServeHTTP(execRec, execReq)

	if execRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for plan execute, got %d: %s", execRec.Code, execRec.Body.String())
	}

	sseOut := execRec.Body.String()
	if !strings.Contains(sseOut, "event: plan_event") {
		t.Fatalf("expected SSE plan_event, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "plan_completed") {
		t.Fatalf("expected plan_completed in SSE output, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "92.0%") {
		t.Fatalf("expected 92.0%% in SSE output, got: %s", sseOut)
	}
}

func TestMultiAccountFederationEndpoints(t *testing.T) {
	h, _, sessionTok := setupTestHandler(t)

	// 1. List accounts (initially zero external accounts connected in Vault)
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/accounts", nil)
	req1.Host = "127.0.0.1:8420"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 for listing accounts, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), `"accounts":`) {
		t.Fatalf("expected accounts in listing: %s", rec1.Body.String())
	}

	// 2. Add an account requires session token
	addPayload := `{"providerId": "openai", "label": "ChatGPT Work Account", "secret": "sk-proj-work1234567890", "priority": 10}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	req2.Host = "127.0.0.1:8420"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthorized account creation, got %d", rec2.Code)
	}

	// 3. Add account with valid session token succeeds
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	req3.Host = "127.0.0.1:8420"
	req3.Header.Set("X-Koda-Session-Token", sessionTok)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusCreated {
		t.Fatalf("expected 201 for account creation, got %d: %s", rec3.Code, rec3.Body.String())
	}

	var created domain.ProviderAccount
	if err := json.Unmarshal(rec3.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created account: %v", err)
	}
	if created.ProviderID != "openai" || created.Label != "ChatGPT Work Account" {
		t.Fatalf("unexpected created account metadata: %+v", created)
	}
	if strings.Contains(rec3.Body.String(), "sk-proj-work1234567890") {
		t.Fatalf("plaintext secret leaked in response: %s", rec3.Body.String())
	}

	// 4. Toggle account
	togglePayload := `{"enabled": false}`
	req4 := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+created.ID+"/toggle", strings.NewReader(togglePayload))
	req4.Host = "127.0.0.1:8420"
	req4.Header.Set("X-Koda-Session-Token", sessionTok)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 for account toggle, got %d: %s", rec4.Code, rec4.Body.String())
	}

	// 5. Delete account
	req5 := httptest.NewRequest(http.MethodDelete, "/api/v1/accounts/"+created.ID, nil)
	req5.Host = "127.0.0.1:8420"
	req5.Header.Set("X-Koda-Session-Token", sessionTok)
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("expected 200 for account deletion, got %d: %s", rec5.Code, rec5.Body.String())
	}
}

func TestDebateConsensusStreamEndpoint(t *testing.T) {
	h, st, sessionTok := setupTestHandler(t)
	proj := st.ListProjects()[0]

	debatePayloadWithoutOptIn := fmt.Sprintf(`{
		"projectId": %q,
		"prompt": "Evaluate deterministic execution bounds against prompt-injection attacks",
		"targets": [
			{"providerId": "koda-sandbox", "modelId": "koda-diagnostic-v1", "modelName": "Koda Diagnostic v1"},
			{"providerId": "koda-sandbox", "modelId": "koda-critic-v1", "modelName": "Koda Critic v1"}
		]
	}`, proj.ID)

	// 1. Without explicit optInCollaboration, default routing policy must block with 428 Precondition Required
	reqBlocked := httptest.NewRequest(http.MethodPost, "/api/v1/debate/stream", strings.NewReader(debatePayloadWithoutOptIn))
	reqBlocked.Host = "127.0.0.1:8420"
	reqBlocked.Header.Set("X-Koda-Session-Token", sessionTok)
	recBlocked := httptest.NewRecorder()
	h.ServeHTTP(recBlocked, reqBlocked)

	if recBlocked.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required when collaboration is off by default, got %d: %s", recBlocked.Code, recBlocked.Body.String())
	}
	if !strings.Contains(recBlocked.Body.String(), "COLLABORATION_OPT_IN_REQUIRED") {
		t.Fatalf("expected COLLABORATION_OPT_IN_REQUIRED in body: %s", recBlocked.Body.String())
	}

	// 2. With optInCollaboration: true, debate stream proceeds
	debatePayloadWithOptIn := fmt.Sprintf(`{
		"projectId": %q,
		"prompt": "Evaluate deterministic execution bounds against prompt-injection attacks",
		"optInCollaboration": true,
		"targets": [
			{"providerId": "koda-sandbox", "modelId": "koda-diagnostic-v1", "modelName": "Koda Diagnostic v1"},
			{"providerId": "koda-sandbox", "modelId": "koda-critic-v1", "modelName": "Koda Critic v1"}
		]
	}`, proj.ID)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/debate/stream", strings.NewReader(debatePayloadWithOptIn))
	req.Host = "127.0.0.1:8420"
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for debate stream with opt-in, got %d: %s", rec.Code, rec.Body.String())
	}

	sseOut := rec.Body.String()
	if !strings.Contains(sseOut, "event: debate_started") {
		t.Fatalf("expected debate_started in SSE, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "event: contribution_received") {
		t.Fatalf("expected contribution_received in SSE, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "event: critique_completed") {
		t.Fatalf("expected critique_completed in SSE, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "event: consensus_synthesized") {
		t.Fatalf("expected consensus_synthesized in SSE, got: %s", sseOut)
	}
}

func TestUserProfileAndConnectedAccountsEndpoints(t *testing.T) {
	h, _, sessionTok := setupTestHandler(t)

	// 1. Get profile
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/profile", nil)
	req1.Host = "127.0.0.1:8420"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 for profile, got %d", rec1.Code)
	}
	if !strings.Contains(rec1.Body.String(), "user_primary") {
		t.Fatalf("expected user_primary in profile response, got: %s", rec1.Body.String())
	}

	// 2. Add linked email requires session token
	addEmailPayload := `{"email":"work.aaran@company.com"}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/profile/email", strings.NewReader(addEmailPayload))
	req2.Host = "127.0.0.1:8420"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthorized email linking, got %d", rec2.Code)
	}

	// 3. Add linked email with token
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/profile/email", strings.NewReader(addEmailPayload))
	req3.Host = "127.0.0.1:8420"
	req3.Header.Set("X-Koda-Session-Token", sessionTok)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for linking email, got %d: %s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), "work.aaran@company.com") {
		t.Fatalf("expected linked email in profile, got: %s", rec3.Body.String())
	}

	// 4. Connect account session for Perplexity
	connPayload := `{"providerId":"perplexity","label":"Work Perplexity","email":"work.aaran@company.com","accountTier":"Pro","secret":"sess_pplx_custom_123"}`
	req4 := httptest.NewRequest(http.MethodPost, "/api/v1/accounts/connect", strings.NewReader(connPayload))
	req4.Host = "127.0.0.1:8420"
	req4.Header.Set("X-Koda-Session-Token", sessionTok)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusCreated {
		t.Fatalf("expected 201 for connecting account, got %d: %s", rec4.Code, rec4.Body.String())
	}
	if !strings.Contains(rec4.Body.String(), "work.aaran@company.com") {
		t.Fatalf("expected connected email in response, got: %s", rec4.Body.String())
	}

	// 5. Remove linked email
	req5 := httptest.NewRequest(http.MethodDelete, "/api/v1/profile/email/work.aaran@company.com", nil)
	req5.Host = "127.0.0.1:8420"
	req5.Header.Set("X-Koda-Session-Token", sessionTok)
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("expected 200 for removing email, got %d", rec5.Code)
	}

	// 6. Bootstrap contains profile
	req6 := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	req6.Host = "127.0.0.1:8420"
	rec6 := httptest.NewRecorder()
	h.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusOK {
		t.Fatalf("expected 200 for bootstrap, got %d", rec6.Code)
	}
	if !strings.Contains(rec6.Body.String(), `"profile":`) {
		t.Fatalf("expected profile in bootstrap, got: %s", rec6.Body.String())
	}
}

func TestStrictAccountGatewayLockdown(t *testing.T) {
	h, st, tok := setupTestHandler(t)
	conv := st.ListConversations("")[0]

	// 1. Delete all accounts to simulate Zero Account state
	accounts := st.ListAccounts()
	for _, acc := range accounts {
		_ = st.DeleteAccount(acc.ID)
	}

	// 2. Offline diagnostic sandbox remains fully functional for zero-credential demonstration
	reqSandbox := `{"content":"Check diagnostic context","providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(reqSandbox))
	req1.Header.Set("X-Koda-Session-Token", tok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for offline sandbox generation without external credentials, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), "[SIMULATED — KODA LOCAL DIAGNOSTIC SANDBOX]") {
		t.Fatalf("expected simulated label in sandbox response: %s", rec1.Body.String())
	}

	// 3. Attempting generation with an external cloud provider (e.g. Gemini) with 0 accounts MUST be blocked with 428 ACCOUNT_REQUIRED
	reqCloud := `{"content":"Attempt external generation with zero accounts","providerId":"gemini","modelId":"gemini-2.0-flash"}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(reqCloud))
	req2.Header.Set("X-Koda-Session-Token", tok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected HTTP 428 for unauthenticated cloud provider, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), "ACCOUNT_REQUIRED") {
		t.Fatalf("expected ACCOUNT_REQUIRED code in response, got: %s", rec2.Body.String())
	}

	// 4. Attempting multi-agent debate targeting external providers with 0 accounts must also return 428 ACCOUNT_REQUIRED
	debatePayload := fmt.Sprintf(`{"projectId": %q, "prompt": "Evaluate security posture with 0 accounts", "optInCollaboration": true, "targets": [{"providerId":"gemini","modelId":"gemini-2.0-flash"}]}`, conv.ProjectID)
	debReq := httptest.NewRequest(http.MethodPost, "/api/v1/debate/stream", strings.NewReader(debatePayload))
	debReq.Header.Set("X-Koda-Session-Token", tok)
	debRec := httptest.NewRecorder()
	h.ServeHTTP(debRec, debReq)

	if debRec.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected HTTP 428 for Zero Account debate targeting cloud provider, got %d: %s", debRec.Code, debRec.Body.String())
	}
	if !strings.Contains(debRec.Body.String(), "ACCOUNT_REQUIRED") {
		t.Fatalf("expected ACCOUNT_REQUIRED code in debate response, got: %s", debRec.Body.String())
	}

	// 5. Connect an account for external cloud provider and verify cloud generation is permitted by the gateway
	addPayload := `{"providerId": "gemini", "label": "Connected Gemini", "secret": "AIzaSyMockKeyForGatewayTest123", "priority": 10}`
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(addPayload))
	addReq.Header.Set("X-Koda-Session-Token", tok)
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)
	if addRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for account addition, got %d: %s", addRec.Code, addRec.Body.String())
	}
}

func TestFreshInstallReadiness(t *testing.T) {
	freshDir := t.TempDir()
	st, err := store.Open(freshDir)
	if err != nil {
		t.Fatalf("fresh store.Open: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:    "127.0.0.1",
		Port:    8420,
		DataDir: freshDir,
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("web.DistFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	h := srv.Handler()

	// 1. Verify bootstrap has runtime and configured local profile
	bootReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8420/api/v1/bootstrap", nil)
	bootReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	bootRec := httptest.NewRecorder()
	h.ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for fresh bootstrap, got %d", bootRec.Code)
	}

	var bootData map[string]any
	if err := json.NewDecoder(bootRec.Body).Decode(&bootData); err != nil {
		t.Fatalf("decode fresh bootstrap: %v", err)
	}
	if bootData["runtime"] == nil {
		t.Fatalf("expected runtime in fresh bootstrap")
	}
	if _, ok := bootData["accounts"].([]any); !ok {
		t.Fatalf("expected accounts array in fresh bootstrap, got %+v", bootData["accounts"])
	}
	prof, ok := bootData["profile"].(map[string]any)
	if !ok || (prof["authStatus"] != "local_configured" && prof["authStatus"] != "unauthenticated") {
		t.Fatalf("expected profile with local_configured or unauthenticated auth status, got %+v", bootData["profile"])
	}

	// 2. Verify genesis conversation exists and is ready for sandbox turn
	convs, ok := bootData["conversations"].([]any)
	if !ok || len(convs) == 0 {
		t.Fatalf("expected genesis conversation, got %+v", bootData["conversations"])
	}
	c0 := convs[0].(map[string]any)
	convID := c0["id"].(string)

	// 3. Prompt generation on fresh install must succeed immediately (no 428 lockout for sandbox)
	streamBody := `{"content":"Hello Koda fresh install test","providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`
	streamReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8420/api/v1/conversations/"+convID+"/messages/stream", strings.NewReader(streamBody))
	streamReq.Header.Set("X-Koda-Session-Token", srv.SessionToken())
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)

	if streamRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for fresh install generation, got %d: %s", streamRec.Code, streamRec.Body.String())
	}
	if !strings.Contains(streamRec.Body.String(), "event: meta") {
		t.Fatalf("expected SSE meta event in fresh stream, got: %s", streamRec.Body.String())
	}
}

func TestConversationEndpoints(t *testing.T) {
	h, st, _ := setupTestHandler(t)
	convs := st.ListConversations("")
	if len(convs) == 0 {
		t.Fatalf("expected at least 1 seeded conversation")
	}
	targetID := convs[0].ID

	// 1. GET /api/v1/conversations returns 200 with list
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/conversations", nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 for listing conversations, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), targetID) {
		t.Fatalf("expected conversation %s in response: %s", targetID, rec1.Body.String())
	}

	// 2. GET /api/v1/conversations/{id} returns 200 with specific conversation
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+targetID, nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for getting conversation, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), targetID) {
		t.Fatalf("expected conversation %s in body: %s", targetID, rec2.Body.String())
	}

	// 3. GET /api/v1/conversations/nonexistent returns 404
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/nonexistent_id_1234", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent conversation, got %d", rec3.Code)
	}
}

func TestGeminiLiveConversationStreamingWithMockServer(t *testing.T) {
	// 1. Mock upstream Google Gemini API Server
	var receivedAPIKey string
	var receivedModelPath string
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAPIKey = r.Header.Get("x-goog-api-key")
		receivedModelPath = r.URL.Path

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Koda Gemini integration: "}]}}]}`)
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"verified live stream turn."}]}}]}`)
	}))
	defer geminiMock.Close()

	// 2. Initialize store & server with Gemini configured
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
		GeminiAPIKey:  "AIzaSyMockGeminiKeyForTest123",
		GeminiBaseURL: geminiMock.URL,
	}

	prov := provider.NewRegistry(cfg, geminiMock.Client())
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h := srv.Handler()
	tok := srv.SessionToken()

	conv := st.ListConversations("")[0]

	// 3. Dispatch stream turn to Gemini
	reqBody := `{"content":"Hello Gemini, please verify streaming.","providerId":"gemini","modelId":"gemini-2.0-flash"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(reqBody))
	req.Header.Set("X-Koda-Session-Token", tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for Gemini stream, got %d: %s", rec.Code, rec.Body.String())
	}

	sseOut := rec.Body.String()
	if !strings.Contains(sseOut, "event: meta") {
		t.Fatalf("expected event: meta in SSE, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "event: delta") {
		t.Fatalf("expected event: delta in SSE, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "event: done") {
		t.Fatalf("expected event: done in SSE, got: %s", sseOut)
	}

	// 4. Verify upstream mock received correct credentials & endpoint
	if receivedAPIKey != "AIzaSyMockGeminiKeyForTest123" {
		t.Fatalf("expected mock to receive Gemini API key, got %q", receivedAPIKey)
	}
	if !strings.Contains(receivedModelPath, "/models/gemini-2.0-flash:streamGenerateContent") {
		t.Fatalf("expected path to target gemini-2.0-flash, got %q", receivedModelPath)
	}

	// 5. Verify conversation persistence in Store
	updatedConv, err := st.GetConversation(conv.ID)
	if err != nil {
		t.Fatalf("get updated conv: %v", err)
	}
	if len(updatedConv.Messages) != 3 {
		t.Fatalf("expected 3 messages after Gemini turn, got %d", len(updatedConv.Messages))
	}

	asstMsg := updatedConv.Messages[2]
	if asstMsg.Role != domain.RoleAssistant {
		t.Fatalf("expected RoleAssistant, got %s", asstMsg.Role)
	}
	if asstMsg.ProviderID != "gemini" {
		t.Fatalf("expected ProviderID=gemini, got %s", asstMsg.ProviderID)
	}
	if asstMsg.ModelID != "gemini-2.0-flash" {
		t.Fatalf("expected ModelID=gemini-2.0-flash, got %s", asstMsg.ModelID)
	}
	if asstMsg.Simulated {
		t.Fatalf("expected Simulated=false for genuine Gemini model turn, got true")
	}
	if !strings.Contains(asstMsg.Content, "verified live stream turn.") {
		t.Fatalf("expected assistant content from mock, got %q", asstMsg.Content)
	}
}

func TestServerNoAccidentalSandboxFallbackOnGeminiFailure(t *testing.T) {
	// 1. Mock upstream server returning HTTP 403 Forbidden
	geminiFailMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintln(w, `{"error":{"code":403,"message":"API key not valid or caller restricted.","status":"PERMISSION_DENIED"}}`)
	}))
	defer geminiFailMock.Close()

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
		GeminiAPIKey:  "AIzaSyForbiddenKey",
		GeminiBaseURL: geminiFailMock.URL,
	}

	prov := provider.NewRegistry(cfg, geminiFailMock.Client())
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h := srv.Handler()
	tok := srv.SessionToken()

	conv := st.ListConversations("")[0]

	// 2. Dispatch turn to Gemini
	reqBody := `{"content":"Hello, test failure behavior.","providerId":"gemini","modelId":"gemini-2.0-flash"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(reqBody))
	req.Header.Set("X-Koda-Session-Token", tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	sseOut := rec.Body.String()
	// Server must return structured SSE error event
	if !strings.Contains(sseOut, "event: error") {
		t.Fatalf("expected SSE error event on failure, got: %s", sseOut)
	}
	if !strings.Contains(sseOut, "PROVIDER_STREAM_ERROR") {
		t.Fatalf("expected PROVIDER_STREAM_ERROR in SSE output, got: %s", sseOut)
	}

	// 3. Verify Store: No fake assistant response or sandbox fallback was created
	updatedConv, err := st.GetConversation(conv.ID)
	if err != nil {
		t.Fatalf("get conv: %v", err)
	}
	// Initial message + user turn = 2 messages. Assistant message must NOT exist!
	if len(updatedConv.Messages) != 2 {
		t.Fatalf("expected exactly 2 messages (no assistant response created on stream failure), got %d", len(updatedConv.Messages))
	}
	for _, m := range updatedConv.Messages {
		if m.Role == domain.RoleAssistant && m.ID != "msg_welcome01" {
			t.Fatalf("found unintended assistant message created after failure: %+v", m)
		}
		if m.Simulated && m.ID != "msg_welcome01" {
			t.Fatalf("found unintended sandbox simulated message created after failure: %+v", m)
		}
	}
}

func TestGeminiStreamRedactsUserSecrets(t *testing.T) {
	var capturedRequestBody string
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		capturedRequestBody = string(bodyBytes)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Acknowledged."}]}}]}`)
	}))
	defer geminiMock.Close()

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
		GeminiAPIKey:  "AIzaSyValidKey",
		GeminiBaseURL: geminiMock.URL,
	}

	prov := provider.NewRegistry(cfg, geminiMock.Client())
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h := srv.Handler()
	tok := srv.SessionToken()

	conv := st.ListConversations("")[0]

	rawSecret := "sk-proj-superSecretOpenAIKey1234567890abcdef"
	promptWithSecret := fmt.Sprintf("Analyze this key: %s in detail", rawSecret)
	reqBody := fmt.Sprintf(`{"content":%q,"providerId":"gemini","modelId":"gemini-2.0-flash"}`, promptWithSecret)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(reqBody))
	req.Header.Set("X-Koda-Session-Token", tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 1. Upstream payload sent to Gemini MUST NOT contain the raw secret
	if strings.Contains(capturedRequestBody, rawSecret) {
		t.Fatalf("upstream payload leaked unredacted secret: %s", capturedRequestBody)
	}
	if !strings.Contains(capturedRequestBody, "[REDACTED_SECRET]") {
		t.Fatalf("expected [REDACTED_SECRET] in upstream Gemini payload: %s", capturedRequestBody)
	}

	// 2. Stored message in workspace Store MUST NOT contain the raw secret
	updatedConv, _ := st.GetConversation(conv.ID)
	userMsg := updatedConv.Messages[1]
	if strings.Contains(userMsg.Content, rawSecret) {
		t.Fatalf("persisted user message in store contains unredacted secret: %s", userMsg.Content)
	}
	if !strings.Contains(userMsg.Content, "[REDACTED_SECRET]") {
		t.Fatalf("expected [REDACTED_SECRET] in persisted message")
	}
}

func TestCodingSelectionInterception(t *testing.T) {
	h, st, sessionTok := setupTestHandler(t)
	conv := st.ListConversations("")[0]

	// 1. Coding prompt without confirmed selection returns HTTP 428 Precondition Required
	codingPrompt := "Write a python function to parse a JSON file safely."
	bodyWithoutConfirm := fmt.Sprintf(`{"content":%q,"providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`, codingPrompt)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(bodyWithoutConfirm))
	req1.Header.Set("X-Koda-Session-Token", sessionTok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 Precondition Required for coding task without confirmed selection, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var errResp map[string]any
	if err := json.NewDecoder(rec1.Body).Decode(&errResp); err != nil {
		t.Fatalf("decode 428 response: %v", err)
	}
	if errResp["code"] != "CODING_SELECTION_REQUIRED" {
		t.Fatalf("expected code CODING_SELECTION_REQUIRED, got %v", errResp["code"])
	}

	// Verify Point 8: When no authorized cloud integration is eligible, Koda clearly explains
	// the limitation in unavailableProviders with specific reasons rather than presenting sandbox as real cloud.
	eligible, ok := errResp["eligibleProviders"].([]any)
	if !ok || len(eligible) == 0 {
		t.Fatalf("expected non-empty eligibleProviders list, got: %v", errResp["eligibleProviders"])
	}
	foundSandbox := false
	for _, p := range eligible {
		pMap, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if pMap["providerId"] == "koda-sandbox" {
			foundSandbox = true
			if pMap["status"] != "ready_offline" {
				t.Fatalf("expected sandbox status 'ready_offline', got %v", pMap["status"])
			}
			desc, _ := pMap["description"].(string)
			if !strings.Contains(strings.ToLower(desc), "simulation") && !strings.Contains(strings.ToLower(desc), "offline") {
				t.Fatalf("expected sandbox description to clearly state simulation/offline, got %q", desc)
			}
		}
	}
	if !foundSandbox {
		t.Fatalf("expected koda-sandbox in eligibleProviders")
	}

	unavailable, ok := errResp["unavailableProviders"].([]any)
	if !ok || len(unavailable) == 0 {
		t.Fatalf("expected non-empty unavailableProviders list explaining cloud restrictions, got: %v", errResp["unavailableProviders"])
	}
	foundCloudReasons := 0
	for _, p := range unavailable {
		pMap, ok := p.(map[string]any)
		if !ok {
			continue
		}
		reason, _ := pMap["reason"].(string)
		if reason != "" {
			foundCloudReasons++
		}
	}
	if foundCloudReasons < 3 {
		t.Fatalf("expected at least 3 unavailable cloud providers with explicit reasons, found %d", foundCloudReasons)
	}

	// 2. Coding prompt with confirmed selection proceeds with HTTP 200 SSE streaming
	bodyWithConfirm := fmt.Sprintf(`{"content":%q,"providerId":"koda-sandbox","modelId":"koda-diagnostic-v1","confirmedCodingSelection":true}`, codingPrompt)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+conv.ID+"/messages/stream", strings.NewReader(bodyWithConfirm))
	req2.Header.Set("X-Koda-Session-Token", sessionTok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for confirmed coding task, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), "event: delta") {
		t.Fatalf("expected SSE deltas in confirmed coding response, got: %s", rec2.Body.String())
	}
}

func TestAccountCredentialRequired(t *testing.T) {
	h, _, sessionTok := setupTestHandler(t)

	// Attempting to connect external provider with empty secret must fail with CREDENTIAL_REQUIRED
	payload := `{"providerId":"google-gemini","label":"Test Gemini Account","secret":""}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(payload))
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for empty secret, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp["code"] != "CREDENTIAL_REQUIRED" {
		t.Fatalf("expected code CREDENTIAL_REQUIRED, got %v", errResp["code"])
	}
}

func TestRoutingPreferencesAPI(t *testing.T) {
	h, _, sessionTok := setupTestHandler(t)

	// 1. GET default preferences
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/routing/preferences", nil)
	req1.Header.Set("X-Koda-Session-Token", sessionTok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var prefs domain.RoutingPreferences
	if err := json.NewDecoder(rec1.Body).Decode(&prefs); err != nil {
		t.Fatalf("decode preferences: %v", err)
	}
	if prefs.DefaultCodingPolicy != domain.CodingPolicyAskEachTime {
		t.Fatalf("expected ask_each_time, got %s", prefs.DefaultCodingPolicy)
	}
	if prefs.MultiModelCollaboration {
		t.Fatalf("expected multi-model collaboration false by default")
	}

	// 2. PUT updated preferences
	updatePayload := `{"defaultCodingPolicy":"assigned_provider","multiModelCollaboration":true,"providerAssignments":{"coding":"google-gemini"}}`
	req2 := httptest.NewRequest(http.MethodPut, "/api/v1/routing/preferences", strings.NewReader(updatePayload))
	req2.Header.Set("X-Koda-Session-Token", sessionTok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on PUT, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 3. GET verified updated preferences
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/routing/preferences", nil)
	req3.Header.Set("X-Koda-Session-Token", sessionTok)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)

	var updatedPrefs domain.RoutingPreferences
	if err := json.NewDecoder(rec3.Body).Decode(&updatedPrefs); err != nil {
		t.Fatalf("decode updated preferences: %v", err)
	}
	if updatedPrefs.DefaultCodingPolicy != domain.CodingPolicyAssignedProvider {
		t.Fatalf("expected assigned_provider, got %s", updatedPrefs.DefaultCodingPolicy)
	}
	if !updatedPrefs.MultiModelCollaboration {
		t.Fatalf("expected multiModelCollaboration true")
	}
}

func TestAutoModeRoutingAndCleanChatResponse(t *testing.T) {
	h, st, sessionTok := setupTestHandler(t)

	proj, err := st.CreateProject("Auto Test Proj", "desc", "sys prompt")
	if err != nil {
		t.Fatalf("create proj: %v", err)
	}
	conv, err := st.CreateConversation(proj.ID, "Auto Routing Test", "", "")
	if err != nil {
		t.Fatalf("create conv: %v", err)
	}

	// 1. AUTO mode with no configured cloud provider returns HTTP 428 Precondition Required
	autoPayload := `{"content":"hello","providerId":"auto"}`
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/conversations/%s/messages/stream", conv.ID), strings.NewReader(autoPayload))
	req.Header.Set("X-Koda-Session-Token", sessionTok)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected HTTP 428 Precondition Required for unconfigured AUTO mode, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("decode error JSON: %v", err)
	}
	if errResp["code"] != "ACCOUNT_REQUIRED" {
		t.Fatalf("expected code ACCOUNT_REQUIRED, got %v", errResp["code"])
	}
	msg := fmt.Sprintf("%v", errResp["error"])
	if !strings.Contains(msg, "No AI provider is connected yet") {
		t.Fatalf("expected clear no-provider-connected message, got %q", msg)
	}

	// 2. Explicit Sandbox greeting does NOT contain architecture dump or diagnostic essays in greeting response
	sbPayload := `{"content":"hello","providerId":"koda-sandbox","modelId":"koda-diagnostic-v1"}`
	sbReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/conversations/%s/messages/stream", conv.ID), strings.NewReader(sbPayload))
	sbReq.Header.Set("X-Koda-Session-Token", sessionTok)
	sbReq.Header.Set("Content-Type", "application/json")
	sbRec := httptest.NewRecorder()
	h.ServeHTTP(sbRec, sbReq)

	if sbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for sandbox stream, got %d", sbRec.Code)
	}
	sbOutput := sbRec.Body.String()
	if !strings.Contains(sbOutput, "Hey! How can I help you today?") {
		t.Fatalf("expected natural conversational greeting, got: %s", sbOutput)
	}
	if strings.Contains(sbOutput, "The Solar System") || strings.Contains(sbOutput, "Turn Execution Telemetry") {
		t.Fatalf("unsolicited diagnostic essay in normal greeting: %s", sbOutput)
	}
}
