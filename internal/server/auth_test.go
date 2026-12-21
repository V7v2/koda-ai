package server

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

func generateTestRSAKeyForServer(t *testing.T) (*rsa.PrivateKey, string, auth.GoogleJWK) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	kid := "test-server-key-1"
	nB64 := base64.RawURLEncoding.EncodeToString(priv.N.Bytes())
	eBytes := big.NewInt(int64(priv.E)).Bytes()
	eB64 := base64.RawURLEncoding.EncodeToString(eBytes)

	jwk := auth.GoogleJWK{
		Kty: "RSA",
		Alg: "RS256",
		Use: "sig",
		Kid: kid,
		N:   nB64,
		E:   eB64,
	}
	return priv, kid, jwk
}

func signTestJWTForServer(t *testing.T, priv *rsa.PrivateKey, kid string, claims auth.IDTokenClaims) string {
	t.Helper()
	header := auth.IDTokenHeader{
		Alg: "RS256",
		Kid: kid,
		Typ: "JWT",
	}

	headerJSON, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}

	hB64 := base64.RawURLEncoding.EncodeToString(headerJSON)
	cB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := hB64 + "." + cB64

	hashed := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}

	sigB64 := base64.RawURLEncoding.EncodeToString(sig)
	return signingInput + "." + sigB64
}

func setupAuthTestServer(t *testing.T, cfg config.Config) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 8420
	}
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	if len(cfg.AllowedHosts) == 0 {
		cfg.AllowedHosts = []string{"example.com"}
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
	return srv, st
}

func TestServer_GoogleLogin_NotConfigured(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{})

	// 1. JSON client request
	req := httptest.NewRequest(http.MethodGet, "/auth/google/login", nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d", rec.Code)
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if res["code"] != "GOOGLE_AUTH_NOT_CONFIGURED" {
		t.Fatalf("expected code GOOGLE_AUTH_NOT_CONFIGURED, got %v", res["code"])
	}

	// 2. Browser request (redirect to home with auth_error param)
	reqBrowser := httptest.NewRequest(http.MethodGet, "/auth/google/login", nil)
	recBrowser := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBrowser, reqBrowser)

	if recBrowser.Code != http.StatusFound {
		t.Fatalf("expected status 302, got %d", recBrowser.Code)
	}
	loc := recBrowser.Header().Get("Location")
	if !strings.Contains(loc, "auth_error=google_oauth_not_configured") {
		t.Fatalf("expected redirect with error param, got %s", loc)
	}
}

func TestServer_GoogleLogin_ConfiguredRedirect(t *testing.T) {
	clientID := "123456789-mock.apps.googleusercontent.com"
	srv, _ := setupAuthTestServer(t, config.Config{
		GoogleClientID:    clientID,
		GoogleRedirectURL: "http://127.0.0.1:8420/auth/google/callback",
	})

	req := httptest.NewRequest(http.MethodGet, "/auth/google/login", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected status 302 Found, got %d", rec.Code)
	}

	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "accounts.google.com/o/oauth2/v2/auth") {
		t.Fatalf("expected Google auth endpoint in Location, got %s", loc)
	}
	if !strings.Contains(loc, "client_id="+clientID) {
		t.Fatalf("expected client_id in auth URL, got %s", loc)
	}
	if !strings.Contains(loc, "code_challenge_method=S256") {
		t.Fatalf("expected S256 code challenge method in auth URL, got %s", loc)
	}

	// Verify state cookie is set
	cookies := rec.Result().Cookies()
	var stateCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "koda_oauth_state" {
			stateCookie = c
			break
		}
	}
	if stateCookie == nil {
		t.Fatalf("expected koda_oauth_state cookie to be set")
	}
	if !stateCookie.HttpOnly {
		t.Fatalf("expected koda_oauth_state cookie to be HttpOnly")
	}
	if stateCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected koda_oauth_state cookie SameSite=Lax")
	}
}

func TestServer_GoogleCallback_UserDenied(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/auth/google/callback?error=access_denied&error_description=User+denied+consent", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected status 302, got %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "auth_error=User+denied+consent") {
		t.Fatalf("expected error param in redirect Location, got %s", loc)
	}
}

func TestServer_GoogleCallback_MissingState(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{
		GoogleClientID: "test-client-id",
	})

	req := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=some_auth_code", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 Bad Request, got %d", rec.Code)
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if res["code"] != "OAUTH_STATE_MISSING" {
		t.Fatalf("expected code OAUTH_STATE_MISSING, got %v", res["code"])
	}
}

func TestServer_GoogleCallback_Success_EndToEnd(t *testing.T) {
	priv, kid, jwk := generateTestRSAKeyForServer(t)

	var capturedNonce string
	var mockServer *httptest.Server
	mockServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{
				Keys: []auth.GoogleJWK{jwk},
			})
		case "/token":
			now := time.Now().Unix()
			claims := auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "test-client-id",
				Sub:           "109876543210987654321",
				Email:         "verified.tester@example.com",
				EmailVerified: true,
				Name:          "Verified Google Tester",
				GivenName:     "Verified",
				FamilyName:    "Tester",
				Picture:       "https://lh3.googleusercontent.com/a/mock_avatar",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			}
			idTok := signTestJWTForServer(t, priv, kid, claims)

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock_access_token_12345",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     idTok,
				"scope":        "openid email profile",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	cfg := config.Config{
		GoogleClientID:     "test-client-id",
		GoogleClientSecret: "test-client-secret",
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
	}
	srv, st := setupAuthTestServer(t, cfg)

	// Inject configured auth service pointing to mock endpoints
	authSvc := auth.NewGoogleOAuthService(cfg, mockServer.Client())
	authSvc.SetEndpoints(mockServer.URL+"/auth", mockServer.URL+"/token", mockServer.URL+"/certs")
	srv.SetGoogleAuth(authSvc)

	// Step 1: Initiate login
	loginReq := httptest.NewRequest(http.MethodGet, "/auth/google/login", nil)
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from login, got %d", loginRec.Code)
	}

	authURLStr := loginRec.Header().Get("Location")
	parsedURL, err := url.Parse(authURLStr)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	stateVal := parsedURL.Query().Get("state")
	capturedNonce = parsedURL.Query().Get("nonce")
	if stateVal == "" || capturedNonce == "" {
		t.Fatalf("expected state and nonce in auth url")
	}

	// Extract state cookie
	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "koda_oauth_state" {
			stateCookie = c
			break
		}
	}
	if stateCookie == nil {
		t.Fatalf("expected koda_oauth_state cookie")
	}

	// Step 2: Callback with valid state and code
	callbackReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=mock_valid_code&state="+stateVal, nil)
	callbackReq.AddCookie(stateCookie)
	callbackRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(callbackRec, callbackReq)

	if callbackRec.Code != http.StatusFound {
		t.Fatalf("expected 302 Found on successful callback, got %d (body: %s)", callbackRec.Code, callbackRec.Body.String())
	}
	if callbackRec.Header().Get("Location") != "/?auth=success" {
		t.Fatalf("expected redirect to /?auth=success, got %s", callbackRec.Header().Get("Location"))
	}

	// Verify session cookie is set
	var sessionCookie *http.Cookie
	for _, c := range callbackRec.Result().Cookies() {
		if c.Name == "koda_session" {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected koda_session cookie to be set")
	}
	if !sessionCookie.HttpOnly {
		t.Fatalf("expected koda_session cookie to be HttpOnly")
	}
	if sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected koda_session cookie to have SameSite=Lax")
	}
	if sessionCookie.Value == "" {
		t.Fatalf("expected non-empty session cookie value")
	}

	// Step 3: Verify store state
	storedSession, found := st.GetSession(sessionCookie.Value)
	if !found || storedSession == nil {
		t.Fatalf("expected session to be persisted in store")
	}
	if storedSession.GoogleSub != "109876543210987654321" {
		t.Fatalf("expected GoogleSub 109876543210987654321, got %s", storedSession.GoogleSub)
	}

	prof := st.GetProfile()
	if prof.AuthStatus != "google_authenticated" {
		t.Fatalf("expected profile status google_authenticated, got %s", prof.AuthStatus)
	}
	if prof.GoogleIdentity == nil {
		t.Fatalf("expected non-nil GoogleIdentity")
	}
	if prof.GoogleIdentity.Email != "verified.tester@example.com" {
		t.Fatalf("expected email verified.tester@example.com, got %s", prof.GoogleIdentity.Email)
	}

	// Step 4: Verify /api/v1/auth/status endpoint
	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	statusReq.AddCookie(sessionCookie)
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, statusReq)

	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/v1/auth/status, got %d", statusRec.Code)
	}
	var statusPayload map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("unmarshal auth status: %v", err)
	}
	if statusPayload["authenticated"] != true {
		t.Fatalf("expected authenticated=true in auth status")
	}
	userMap, ok := statusPayload["user"].(map[string]any)
	if !ok || userMap["email"] != "verified.tester@example.com" {
		t.Fatalf("expected user email in auth status, got %v", userMap)
	}

	// Step 5: Test Logout
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.AddCookie(sessionCookie)
	logoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(logoutRec, logoutReq)

	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from logout, got %d", logoutRec.Code)
	}

	// Check session cookie was cleared
	var clearedSessionCookie *http.Cookie
	for _, c := range logoutRec.Result().Cookies() {
		if c.Name == "koda_session" {
			clearedSessionCookie = c
			break
		}
	}
	if clearedSessionCookie == nil || clearedSessionCookie.MaxAge >= 0 {
		t.Fatalf("expected cleared session cookie with MaxAge < 0")
	}

	// Verify profile is back to local_configured
	profAfterLogout := st.GetProfile()
	if profAfterLogout.AuthStatus != "local_configured" {
		t.Fatalf("expected profile to reset to local_configured, got %s", profAfterLogout.AuthStatus)
	}
	if profAfterLogout.GoogleIdentity != nil {
		t.Fatalf("expected GoogleIdentity to be nil after logout")
	}
	if _, found := st.GetSession(sessionCookie.Value); found {
		t.Fatalf("expected session to be deleted from store after logout")
	}
}

func TestSecurityUnauthorizedEndpoints(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{})

	tests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/projects/proj_genesis01/context-preview", ""},
		{http.MethodPost, "/api/v1/projects/proj_genesis01/context", `{"title":"test","content":"secret"}`},
		{http.MethodPost, "/api/v1/projects/proj_genesis01/context/ctx_arch_adapters/toggle-pin", ""},
		{http.MethodDelete, "/api/v1/projects/proj_genesis01/context/ctx_arch_adapters", ""},
		{http.MethodGet, "/api/v1/projects/proj_genesis01/search?q=arch", ""},
		{http.MethodGet, "/api/v1/projects/proj_genesis01/export", ""},
		{http.MethodGet, "/api/v1/projects/proj_genesis01/tasks", ""},
		{http.MethodPost, "/api/v1/projects/proj_genesis01/tasks", `{"title":"unauth task"}`},
		{http.MethodPatch, "/api/v1/projects/proj_genesis01/tasks/task_seed01", `{"status":"completed"}`},
		{http.MethodDelete, "/api/v1/projects/proj_genesis01/tasks/task_seed01", ""},
		{http.MethodPost, "/api/v1/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{http.MethodGet, "/api/v1/workspace/snapshot", ""},
	}

	for _, tc := range tests {
		var req *http.Request
		if tc.body != "" {
			req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(tc.method, tc.path, nil)
		}
		// Do not set X-Koda-Session-Token or Authorization or session cookie
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("[%s %s] expected 401 Unauthorized, got %d with body: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestTasksSearchAndExportEndpoints(t *testing.T) {
	srv, st := setupAuthTestServer(t, config.Config{})
	token := srv.SessionToken()

	// 1. GET tasks (seeded)
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_genesis01/tasks", nil)
	getReq.Header.Set("X-Koda-Session-Token", token)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from GET /tasks, got %d", getRec.Code)
	}
	var tasks []domain.TaskItem
	if err := json.Unmarshal(getRec.Body.Bytes(), &tasks); err != nil {
		t.Fatalf("unmarshal tasks: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 seeded tasks, got %d", len(tasks))
	}

	// 2. POST create task
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/proj_genesis01/tasks",
		strings.NewReader(`{"title":"Implement Search and Export","description":"Add deterministic keyless search and export","priority":"high"}`))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("X-Koda-Session-Token", token)
	postRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 from POST /tasks, got %d: %s", postRec.Code, postRec.Body.String())
	}
	var createdTask domain.TaskItem
	if err := json.Unmarshal(postRec.Body.Bytes(), &createdTask); err != nil {
		t.Fatalf("unmarshal created task: %v", err)
	}
	if createdTask.Title != "Implement Search and Export" || createdTask.Priority != domain.TaskPriorityHigh {
		t.Fatalf("unexpected task fields: %+v", createdTask)
	}

	// 2b. POST create task with empty description (verifying optional field)
	emptyDescReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/proj_genesis01/tasks",
		strings.NewReader(`{"title":"Task With Empty Description","priority":"medium"}`))
	emptyDescReq.Header.Set("Content-Type", "application/json")
	emptyDescReq.Header.Set("X-Koda-Session-Token", token)
	emptyDescRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(emptyDescRec, emptyDescReq)
	if emptyDescRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 from POST /tasks with empty description, got %d: %s", emptyDescRec.Code, emptyDescRec.Body.String())
	}
	var emptyTask domain.TaskItem
	if err := json.Unmarshal(emptyDescRec.Body.Bytes(), &emptyTask); err != nil {
		t.Fatalf("unmarshal empty task: %v", err)
	}
	_ = st.DeleteTask("proj_genesis01", emptyTask.ID)

	// 3. PATCH update task
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/projects/proj_genesis01/tasks/"+createdTask.ID,
		strings.NewReader(`{"status":"completed"}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set("X-Koda-Session-Token", token)
	patchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(patchRec, patchReq)

	if patchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from PATCH /tasks, got %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var updatedTask domain.TaskItem
	if err := json.Unmarshal(patchRec.Body.Bytes(), &updatedTask); err != nil {
		t.Fatalf("unmarshal updated task: %v", err)
	}
	if updatedTask.Status != domain.TaskStatusCompleted {
		t.Fatalf("expected status 'completed', got %q", updatedTask.Status)
	}

	// 4. GET project search
	searchReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_genesis01/search?q=Search", nil)
	searchReq.Header.Set("X-Koda-Session-Token", token)
	searchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(searchRec, searchReq)

	if searchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from search, got %d", searchRec.Code)
	}
	var searchRes domain.ProjectSearchResults
	if err := json.Unmarshal(searchRec.Body.Bytes(), &searchRes); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if searchRes.Total < 1 {
		t.Fatalf("expected at least 1 search result, got %d", searchRes.Total)
	}

	// 5. GET export json
	expJsonReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_genesis01/export?format=json", nil)
	expJsonReq.Header.Set("X-Koda-Session-Token", token)
	expJsonRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(expJsonRec, expJsonReq)

	if expJsonRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from export JSON, got %d", expJsonRec.Code)
	}
	if !strings.Contains(expJsonRec.Header().Get("Content-Disposition"), "koda-project-proj_genesis01.json") {
		t.Fatalf("expected Content-Disposition attachment header, got %q", expJsonRec.Header().Get("Content-Disposition"))
	}
	var archive domain.ProjectArchive
	if err := json.Unmarshal(expJsonRec.Body.Bytes(), &archive); err != nil {
		t.Fatalf("unmarshal exported archive: %v", err)
	}
	if archive.TaskCount < 3 {
		t.Fatalf("expected at least 3 tasks in exported archive, got %d", archive.TaskCount)
	}

	// 6. GET export markdown
	expMdReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_genesis01/export?format=markdown", nil)
	expMdReq.Header.Set("X-Koda-Session-Token", token)
	expMdRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(expMdRec, expMdReq)

	if expMdRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from export markdown, got %d", expMdRec.Code)
	}
	if !strings.Contains(expMdRec.Body.String(), "# Koda Project Archive:") {
		t.Fatalf("expected markdown heading in export, got: %s", expMdRec.Body.String()[:100])
	}

	// 7. DELETE task
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/projects/proj_genesis01/tasks/"+createdTask.ID, nil)
	delReq.Header.Set("X-Koda-Session-Token", token)
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from DELETE task, got %d", delRec.Code)
	}

	// Verify store state
	remainingTasks, _ := st.ListTasks("proj_genesis01")
	if len(remainingTasks) != 2 {
		t.Fatalf("expected 2 tasks remaining after delete, got %d", len(remainingTasks))
	}
}

// TestContextPreviewSecurityAndAuthentication explicitly audits GET /api/v1/projects/{id}/context-preview
// verifying denied and allowed behaviors, cookie auth, expired sessions, and nonexistent IDs.
func TestContextPreviewSecurityAndAuthentication(t *testing.T) {
	srv, st := setupAuthTestServer(t, config.Config{
		Host: "127.0.0.1",
		Port: 8420,
	})
	token := srv.SessionToken()
	projID := "proj_genesis01"

	// 1. Unauthenticated (no token, no cookie) -> 401 Unauthorized
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing session token, got %d", rec1.Code)
	}
	if !strings.Contains(rec1.Body.String(), "UNAUTHORIZED_SESSION") {
		t.Fatalf("expected UNAUTHORIZED_SESSION error code, got: %s", rec1.Body.String())
	}
	if strings.Contains(rec1.Body.String(), "assembledPrompt") {
		t.Fatalf("unauthorized response leaked assembledPrompt")
	}

	// 2. Invalid session token -> 401 Unauthorized
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req2.Header.Set("X-Koda-Session-Token", "invalid-forged-token-xyz")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for forged session token, got %d", rec2.Code)
	}

	// 3. Valid X-Koda-Session-Token header -> 200 OK
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req3.Header.Set("X-Koda-Session-Token", token)
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid X-Koda-Session-Token, got %d: %s", rec3.Code, rec3.Body.String())
	}
	var previewData struct {
		ProjectID       string `json:"projectId"`
		AssembledPrompt string `json:"assembledPrompt"`
		TotalContext    int    `json:"totalContextItems"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &previewData); err != nil {
		t.Fatalf("unmarshal context preview: %v", err)
	}
	if previewData.ProjectID != projID || len(previewData.AssembledPrompt) == 0 {
		t.Fatalf("invalid preview payload: %+v", previewData)
	}

	// 4. Valid Authorization: Bearer token -> 200 OK
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req4.Header.Set("Authorization", "Bearer "+token)
	rec4 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 with Bearer authorization, got %d", rec4.Code)
	}

	// 5. Valid koda_session cookie -> 200 OK
	req5 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req5.AddCookie(&http.Cookie{Name: "koda_session", Value: token})
	rec5 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("expected 200 with koda_session cookie, got %d", rec5.Code)
	}

	// 6. Expired session in store -> 401 Unauthorized
	expiredSess := domain.UserSession{
		ID:        "sess_expired_test_001",
		GoogleSub: "google_sub_12345",
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
		ExpiresAt: time.Now().UTC().Add(-1 * time.Hour),
	}
	_ = st.SaveSession(expiredSess)
	req6 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/context-preview", nil)
	req6.Header.Set("X-Koda-Session-Token", expiredSess.ID)
	rec6 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with expired session record, got %d", rec6.Code)
	}

	// 7. Non-existent project ID with valid token -> 404 Not Found
	req7 := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_nonexistent_9999/context-preview", nil)
	req7.Header.Set("X-Koda-Session-Token", token)
	rec7 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec7, req7)
	if rec7.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent project, got %d", rec7.Code)
	}
}

func TestServer_GoogleLogin_ReturnToValidation(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{
		Host: "127.0.0.1",
		Port: 8420,
	})

	testCases := []struct {
		name       string
		returnTo   string
		expectDest string
	}{
		{
			name:       "valid relative path",
			returnTo:   "/app.html",
			expectDest: "/app.html?auth_error=google_oauth_not_configured",
		},
		{
			name:       "valid relative path with query",
			returnTo:   "/app.html?view=accounts",
			expectDest: "/app.html?view=accounts&auth_error=google_oauth_not_configured",
		},
		{
			name:       "scheme relative open redirect blocked",
			returnTo:   "//evil.com/phish",
			expectDest: "/?auth_error=google_oauth_not_configured",
		},
		{
			name:       "backslash scheme relative open redirect blocked",
			returnTo:   "/\\evil.com/phish",
			expectDest: "/?auth_error=google_oauth_not_configured",
		},
		{
			name:       "raw backslash open redirect blocked",
			returnTo:   "\\evil.com",
			expectDest: "/?auth_error=google_oauth_not_configured",
		},
		{
			name:       "cross-origin absolute open redirect blocked",
			returnTo:   "https://attacker.com/steal-session",
			expectDest: "/?auth_error=google_oauth_not_configured",
		},
		{
			name:       "crlf header injection blocked",
			returnTo:   "/app.html\r\nSet-Cookie: pwn=1",
			expectDest: "/?auth_error=google_oauth_not_configured",
		},
		{
			name:       "same host absolute URL sanitized to local path",
			returnTo:   "http://127.0.0.1:8420/app.html",
			expectDest: "/app.html?auth_error=google_oauth_not_configured",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/auth/google/login?return_to="+url.QueryEscape(tc.returnTo), nil)
			req.Host = "127.0.0.1:8420"
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusFound {
				t.Fatalf("expected 302 Found, got %d", rec.Code)
			}
			loc := rec.Header().Get("Location")
			if loc != tc.expectDest {
				t.Fatalf("expected redirect to %q, got %q", tc.expectDest, loc)
			}
		})
	}
}

func TestServer_GoogleCallback_WithReturnTo_EndToEnd(t *testing.T) {
	priv, kid, jwk := generateTestRSAKeyForServer(t)

	var capturedNonce string
	var mockServer *httptest.Server
	mockServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{
				Keys: []auth.GoogleJWK{jwk},
			})
		case "/token":
			now := time.Now().Unix()
			claims := auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "test-client-id",
				Sub:           "109876543210987654321",
				Email:         "verified.tester@example.com",
				EmailVerified: true,
				Name:          "Verified Google Tester",
				GivenName:     "Verified",
				FamilyName:    "Tester",
				Picture:       "https://lh3.googleusercontent.com/a/mock_avatar",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			}
			idTok := signTestJWTForServer(t, priv, kid, claims)

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock_access_token_12345",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     idTok,
				"scope":        "openid email profile",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	cfg := config.Config{
		GoogleClientID:     "test-client-id",
		GoogleClientSecret: "test-client-secret",
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
	}
	srv, _ := setupAuthTestServer(t, cfg)

	authSvc := auth.NewGoogleOAuthService(cfg, mockServer.Client())
	authSvc.SetEndpoints(mockServer.URL+"/auth", mockServer.URL+"/token", mockServer.URL+"/certs")
	srv.SetGoogleAuth(authSvc)

	// 1. Begin login with return_to=/app.html
	loginReq := httptest.NewRequest(http.MethodGet, "/auth/google/login?return_to=/app.html", nil)
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 Found, got %d", loginRec.Code)
	}

	authURLStr := loginRec.Header().Get("Location")
	parsedAuthURL, err := url.Parse(authURLStr)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	capturedNonce = parsedAuthURL.Query().Get("nonce")

	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "koda_oauth_state" {
			stateCookie = c
			break
		}
	}
	if stateCookie == nil {
		t.Fatalf("expected state cookie to be set")
	}

	// 2. Callback
	callbackReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=mock_valid_code_with_return&state="+stateCookie.Value, nil)
	callbackReq.AddCookie(stateCookie)
	callbackRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(callbackRec, callbackReq)

	if callbackRec.Code != http.StatusFound {
		t.Fatalf("expected 302 Found, got %d", callbackRec.Code)
	}
	loc := callbackRec.Header().Get("Location")
	if loc != "/app.html?auth=success" {
		t.Fatalf("expected redirect to /app.html?auth=success, got %s", loc)
	}
}

func TestServer_GoogleCallback_CSRFStateMismatch(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{
		GoogleClientID: "test-client-id",
	})

	callbackReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=some_code&state=attack_state_123", nil)
	callbackReq.AddCookie(&http.Cookie{
		Name:  "koda_oauth_state",
		Value: "legit_state_456",
	})
	callbackRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(callbackRec, callbackReq)

	if callbackRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for CSRF state mismatch, got %d", callbackRec.Code)
	}
	var res map[string]any
	if err := json.Unmarshal(callbackRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if res["code"] != "OAUTH_STATE_MISMATCH" {
		t.Fatalf("expected code OAUTH_STATE_MISMATCH, got %v", res["code"])
	}
}

func TestServer_GoogleCallback_CrossInstanceStatelessPKCE(t *testing.T) {
	// 1. Setup mock Google OIDC server
	priv, kid, jwk := generateTestRSAKeyForServer(t)
	var capturedNonce string

	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			now := time.Now().Unix()
			claims := auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "test-client-id",
				Sub:           "stateless_sub_999",
				Email:         "cross@example.com",
				EmailVerified: true,
				Name:          "Cross Instance User",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			}
			idTok := signTestJWTForServer(t, priv, kid, claims)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock_access_token",
				"id_token":     idTok,
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{Keys: []auth.GoogleJWK{jwk}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()

	cfg := config.Config{
		GoogleClientID:     "test-client-id",
		GoogleClientSecret: "test-client-secret",
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
	}

	// Instance 1: Initiates auth
	srv1, _ := setupAuthTestServer(t, cfg)
	gAuth1 := auth.NewGoogleOAuthService(cfg, mockGoogle.Client())
	gAuth1.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")
	srv1.SetGoogleAuth(gAuth1)

	loginReq := httptest.NewRequest(http.MethodGet, "/auth/google/login?return_to=/app.html", nil)
	loginRec := httptest.NewRecorder()
	srv1.Handler().ServeHTTP(loginRec, loginReq)

	authURLStr := loginRec.Header().Get("Location")
	parsedAuthURL, err := url.Parse(authURLStr)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	capturedNonce = parsedAuthURL.Query().Get("nonce")

	var stateCookie, pkceCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "koda_oauth_state" {
			stateCookie = c
		} else if c.Name == "koda_oauth_pkce" {
			pkceCookie = c
		}
	}
	if stateCookie == nil || pkceCookie == nil {
		t.Fatalf("expected both state and pkce cookies from instance 1")
	}

	// Instance 2: Brand new server instance simulating a different Cloud Run replica
	srv2, st2 := setupAuthTestServer(t, cfg)
	// Give instance 2 the same sessionToken so HMAC validation succeeds
	srv2.sessionToken = srv1.sessionToken
	gAuth2 := auth.NewGoogleOAuthService(cfg, mockGoogle.Client())
	gAuth2.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")
	srv2.SetGoogleAuth(gAuth2)

	// Callback hits Instance 2 directly. Instance 2 has NEVER seen this state in memory!
	callbackReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=mock_code&state="+stateCookie.Value, nil)
	callbackReq.AddCookie(stateCookie)
	callbackReq.AddCookie(pkceCookie)
	callbackRec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(callbackRec, callbackReq)

	if callbackRec.Code != http.StatusFound {
		t.Fatalf("expected 302 Found on cross-instance callback, got %d (body: %s)", callbackRec.Code, callbackRec.Body.String())
	}
	loc := callbackRec.Header().Get("Location")
	if loc != "/app.html?auth=success" {
		t.Fatalf("expected redirect to /app.html?auth=success, got %s", loc)
	}

	// Verify profile in Instance 2 store was updated with authenticated Google identity
	prof := st2.GetProfile()
	if prof.AuthStatus != "google_authenticated" || prof.GoogleIdentity == nil || prof.GoogleIdentity.Email != "cross@example.com" {
		t.Fatalf("expected authenticated profile in instance 2 store, got %+v", prof)
	}
}

func TestEvidenceLedgerAndSnapshotVerification(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{})

	// 1. Evidence ledger GET
	reqEv := httptest.NewRequest(http.MethodGet, "/api/v1/evidence", nil)
	recEv := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEv, reqEv)
	if recEv.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/v1/evidence, got %d", recEv.Code)
	}
	var evResp struct {
		Evidence []domain.EvidenceRecord `json:"evidence"`
		Count    int                     `json:"count"`
	}
	if err := json.Unmarshal(recEv.Body.Bytes(), &evResp); err != nil {
		t.Fatalf("unmarshal evidence: %v", err)
	}
	if evResp.Count < 5 {
		t.Fatalf("expected at least 5 evidence records, got %d", evResp.Count)
	}

	// 2. Bootstrap includes evidenceLedger
	reqBoot := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	recBoot := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBoot, reqBoot)
	if recBoot.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/v1/bootstrap, got %d", recBoot.Code)
	}
	var bootResp struct {
		EvidenceLedger []domain.EvidenceRecord `json:"evidenceLedger"`
	}
	if err := json.Unmarshal(recBoot.Body.Bytes(), &bootResp); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if len(bootResp.EvidenceLedger) == 0 {
		t.Fatalf("expected non-empty evidenceLedger in bootstrap")
	}

	// 3. Snapshot export includes SHA-256 header
	reqSnap := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/snapshot", nil)
	reqSnap.Header.Set("X-Koda-Session-Token", srv.sessionToken)
	recSnap := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recSnap, reqSnap)
	if recSnap.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from snapshot export, got %d", recSnap.Code)
	}
	shaHeader := recSnap.Header().Get("X-Koda-Snapshot-SHA256")
	if len(shaHeader) != 64 {
		t.Fatalf("expected 64-char sha256 header, got %q", shaHeader)
	}

	// 4. Snapshot verify requires session auth
	reqVerifyUnauth := httptest.NewRequest(http.MethodPost, "/api/v1/workspace/verify-snapshot", bytes.NewReader(recSnap.Body.Bytes()))
	recVerifyUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recVerifyUnauth, reqVerifyUnauth)
	if recVerifyUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without session token, got %d", recVerifyUnauth.Code)
	}

	// 5. Snapshot verify with session token returns calculated digest
	reqVerify := httptest.NewRequest(http.MethodPost, "/api/v1/workspace/verify-snapshot", bytes.NewReader(recSnap.Body.Bytes()))
	reqVerify.Header.Set("X-Koda-Session-Token", srv.sessionToken)
	recVerify := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recVerify, reqVerify)
	if recVerify.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for snapshot verification, got %d (body: %s)", recVerify.Code, recVerify.Body.String())
	}
	var verifyResp struct {
		Valid        bool   `json:"valid"`
		SHA256       string `json:"sha256"`
		Bytes        int    `json:"bytes"`
		ProjectCount int    `json:"projectCount"`
	}
	if err := json.Unmarshal(recVerify.Body.Bytes(), &verifyResp); err != nil {
		t.Fatalf("unmarshal verify response: %v", err)
	}
	if !verifyResp.Valid || verifyResp.SHA256 != shaHeader {
		t.Fatalf("expected verify sha256 %s, got %s", shaHeader, verifyResp.SHA256)
	}
}
