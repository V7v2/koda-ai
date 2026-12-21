package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/payment"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/security"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

const testStagingRailwayHost = "koda-staging-api.up.railway.app"

func newStagingRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Host = testStagingRailwayHost
	return req
}

func setupStagingSecurityServer(t *testing.T, env string) (*Server, *store.Store) {
	t.Helper()
	t.Setenv("ENV", env)
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://koda-staging.vercel.app")
	t.Setenv("RAILWAY_PUBLIC_DOMAIN", testStagingRailwayHost)
	t.Setenv("KODA_ALLOWED_HOSTS", "")
	t.Setenv("ALLOWED_HOSTS", "")
	t.Setenv("DATABASE_URL", "")

	cfg := config.Load(t.TempDir())
	cfg.Host = "127.0.0.1"
	cfg.Port = 0
	cfg.GoogleClientID = "test-client-id"
	cfg.GoogleClientSecret = "test-client-secret"
	cfg.GoogleRedirectURL = "https://" + testStagingRailwayHost + "/auth/google/callback"

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("web.DistFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("server.New(%s): %v", env, err)
	}
	return srv, st
}

func TestMission0081_StagingBootstrapAuthStatusCORSAndIsolation(t *testing.T) {
	srv, st := setupStagingSecurityServer(t, "staging")

	// Seed a workspace global Google profile to prove unauthenticated hosted requests do NOT leak it.
	if err := st.SetGoogleIdentity(domain.GoogleUserIdentity{
		Subject: "sub_seeded_owner",
		Email:   "seeded-owner@example.com",
		Name:    "Seeded Owner",
	}); err != nil {
		t.Fatalf("SetGoogleIdentity: %v", err)
	}

	// 1. Unauthenticated /api/v1/bootstrap in staging must redact sessionToken, profile, conversations, accounts, wallet.
	bootReq := newStagingRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootReq.Header.Set("Origin", "https://koda-staging.vercel.app")
	bootRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on bootstrap, got %d (%s)", bootRec.Code, bootRec.Body.String())
	}
	var boot map[string]any
	if err := json.Unmarshal(bootRec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if tok, _ := boot["sessionToken"].(string); tok != "" {
		t.Fatalf("expected empty sessionToken in staging unauth bootstrap, got %q", tok)
	}
	if boot["profile"] != nil {
		t.Fatalf("expected nil profile in staging unauth bootstrap, got %v", boot["profile"])
	}
	if convs, _ := boot["conversations"].([]any); len(convs) != 0 {
		t.Fatalf("expected empty conversations in staging unauth bootstrap, got %v", convs)
	}
	if accts, _ := boot["accounts"].([]any); len(accts) != 0 {
		t.Fatalf("expected empty accounts in staging unauth bootstrap, got %v", accts)
	}

	// 2. Unauthenticated /api/v1/auth/status in staging must not leak seeded workspace profile.
	statusReq := newStagingRequest(http.MethodGet, "/api/v1/auth/status", nil)
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/auth/status, got %d", statusRec.Code)
	}
	var authStatus map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &authStatus); err != nil {
		t.Fatalf("unmarshal auth status: %v", err)
	}
	if authStatus["authenticated"] != false || authStatus["user"] != nil || authStatus["profile"] != nil {
		t.Fatalf("expected unauthenticated redacted auth status in staging, got %v", authStatus)
	}

	// 3. Protected API endpoints must require authentication in staging.
	for _, path := range []string{"/api/v1/conversations", "/api/v1/providers"} {
		req := newStagingRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s in staging, got %d", path, rec.Code)
		}
	}

	// 4. CORS normalized staging origin allowed with credentials; untrusted origin rejected.
	preflightAllowed := newStagingRequest(http.MethodOptions, "/api/v1/bootstrap", nil)
	preflightAllowed.Header.Set("Origin", "https://koda-staging.vercel.app")
	preflightAllowedRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(preflightAllowedRec, preflightAllowed)
	if preflightAllowedRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on allowed staging CORS preflight, got %d", preflightAllowedRec.Code)
	}
	if gotOrigin := preflightAllowedRec.Header().Get("Access-Control-Allow-Origin"); gotOrigin != "https://koda-staging.vercel.app" {
		t.Fatalf("unexpected Access-Control-Allow-Origin: %q", gotOrigin)
	}
	if gotCreds := preflightAllowedRec.Header().Get("Access-Control-Allow-Credentials"); gotCreds != "true" {
		t.Fatalf("expected Access-Control-Allow-Credentials=true, got %q", gotCreds)
	}

	untrustedReq := newStagingRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	untrustedReq.Header.Set("Origin", "https://untrusted-preview.vercel.app")
	untrustedRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(untrustedRec, untrustedReq)
	if untrustedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin in staging, got %d", untrustedRec.Code)
	}

	// 5. Cross-user IDOR, ownerless conversation block, legacy stream block, and operator reset guard.
	aliceSess := domain.UserSession{
		ID:        "sess_staging_alice",
		GoogleSub: "user_staging_alice",
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
		GoogleUser: &domain.GoogleUserIdentity{
			Subject: "user_staging_alice",
			Email:   "alice@example.com",
			Name:    "Alice",
		},
	}
	bobSess := domain.UserSession{
		ID:        "sess_staging_bob",
		GoogleSub: "user_staging_bob",
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
		GoogleUser: &domain.GoogleUserIdentity{
			Subject: "user_staging_bob",
			Email:   "bob@example.com",
			Name:    "Bob",
		},
	}
	if err := st.SaveSession(aliceSess); err != nil {
		t.Fatalf("SaveSession(alice): %v", err)
	}
	if err := st.SaveSession(bobSess); err != nil {
		t.Fatalf("SaveSession(bob): %v", err)
	}

	projs := st.ListProjects()
	if len(projs) == 0 {
		t.Fatalf("expected seeded default project")
	}
	projID := projs[0].ID

	aliceConv, err := st.CreateConversationForUser("user_staging_alice", projID, "Alice Staging Thread", "auto", "mock")
	if err != nil {
		t.Fatalf("CreateConversationForUser: %v", err)
	}
	ownerlessConv, err := st.CreateConversation(projID, "Ownerless Thread", "auto", "mock")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	idorReq := newStagingRequest(http.MethodGet, "/api/v1/conversations/"+aliceConv.ID, nil)
	idorReq.AddCookie(&http.Cookie{Name: "koda_session", Value: bobSess.ID})
	idorRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(idorRec, idorReq)
	if idorRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 IDOR block in staging, got %d", idorRec.Code)
	}

	ownerlessReq := newStagingRequest(http.MethodGet, "/api/v1/conversations/"+ownerlessConv.ID, nil)
	ownerlessReq.AddCookie(&http.Cookie{Name: "koda_session", Value: bobSess.ID})
	ownerlessRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(ownerlessRec, ownerlessReq)
	if ownerlessRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 ownerless conversation block in staging, got %d", ownerlessRec.Code)
	}

	streamReq := newStagingRequest(http.MethodPost, "/api/v1/conversations/"+aliceConv.ID+"/messages/stream", strings.NewReader(`{"content":"hi"}`))
	streamReq.AddCookie(&http.Cookie{Name: "koda_session", Value: bobSess.ID})
	streamRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(streamRec, streamReq)
	if streamRec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone on legacy stream in staging, got %d", streamRec.Code)
	}

	resetReq := newStagingRequest(http.MethodPost, "/api/v1/workspace/reset", nil)
	resetReq.Header.Set("X-Koda-Session-Token", srv.sessionToken)
	resetRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on workspace/reset with non-operator primary session token in staging, got %d", resetRec.Code)
	}

	// Authenticated /api/v1/bootstrap with Alice cookie returns ONLY Alice's session data & conversations.
	authBootReq := newStagingRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	authBootReq.AddCookie(&http.Cookie{Name: "koda_session", Value: aliceSess.ID})
	authBootRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(authBootRec, authBootReq)
	if authBootRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authenticated bootstrap, got %d", authBootRec.Code)
	}
	var authBoot map[string]any
	if err := json.Unmarshal(authBootRec.Body.Bytes(), &authBoot); err != nil {
		t.Fatalf("unmarshal authBoot: %v", err)
	}
	if authBoot["sessionToken"] == srv.sessionToken {
		t.Fatalf("staging bootstrap must never expose master server sessionToken to end user")
	}
	if authBoot["sessionToken"] != aliceSess.ID {
		t.Fatalf("expected user session ID %q, got %v", aliceSess.ID, authBoot["sessionToken"])
	}
}

func TestMission0081_StagingCrossOriginOAuthCookiesAndLogout(t *testing.T) {
	priv, kid, jwk := generateTestRSAKeyForServer(t)
	var capturedNonce string
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{Keys: []auth.GoogleJWK{jwk}})
		case "/token":
			now := time.Now().Unix()
			idTok := signTestJWTForServer(t, priv, kid, auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "test-client-id",
				Sub:           "staging_google_sub_1",
				Email:         "staging.user@example.com",
				EmailVerified: true,
				Name:          "Staging User",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock_tok",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     idTok,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()

	srv, _ := setupStagingSecurityServer(t, "staging")
	authSvc := auth.NewGoogleOAuthService(srv.cfg, mockGoogle.Client())
	authSvc.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")
	srv.SetGoogleAuth(authSvc)

	// 1. Login with cross-origin frontend return_to over TLS proxy headers
	loginReq := newStagingRequest(http.MethodGet, "/auth/google/login?return_to="+url.QueryEscape("https://koda-staging.vercel.app/app.html"), nil)
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 login redirect, got %d", loginRec.Code)
	}
	parsedAuthURL, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login redirect: %v", err)
	}
	stateVal := parsedAuthURL.Query().Get("state")
	capturedNonce = parsedAuthURL.Query().Get("nonce")

	var stateCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "koda_oauth_state" {
			stateCookie = c
		}
	}
	if stateCookie == nil || !stateCookie.Secure {
		t.Fatalf("expected Secure koda_oauth_state cookie over HTTPS, got %+v", stateCookie)
	}

	// 2. Callback over HTTPS proxy must set SameSite=None; Secure; HttpOnly cookie and redirect to normalized Vercel staging origin.
	cbReq := newStagingRequest(http.MethodGet, "/auth/google/callback?code=code_123&state="+stateVal, nil)
	cbReq.Header.Set("X-Forwarded-Proto", "https")
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 callback redirect, got %d (%s)", cbRec.Code, cbRec.Body.String())
	}
	if loc := cbRec.Header().Get("Location"); loc != "https://koda-staging.vercel.app/app.html?auth=success" {
		t.Fatalf("expected callback redirect to normalized Vercel staging URL, got %q", loc)
	}

	var sessionCookie *http.Cookie
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == "koda_session" {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected koda_session cookie on HTTPS staging callback")
	}
	if !sessionCookie.HttpOnly || !sessionCookie.Secure || sessionCookie.SameSite != http.SameSiteNoneMode {
		t.Fatalf("expected HttpOnly+Secure+SameSite=None on staging HTTPS koda_session, got %+v", sessionCookie)
	}

	// 3. Authenticated /api/v1/auth/status reflects caller's Google identity.
	statusReq := newStagingRequest(http.MethodGet, "/api/v1/auth/status", nil)
	statusReq.AddCookie(sessionCookie)
	statusRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on auth status, got %d", statusRec.Code)
	}
	var statusPayload map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if statusPayload["authenticated"] != true {
		t.Fatalf("expected authenticated=true for valid staging session, got %v", statusPayload)
	}

	// 4. Logout over HTTPS clears koda_session with matching Secure + SameSite=None attributes.
	logoutReq := newStagingRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("X-Forwarded-Proto", "https")
	logoutReq.AddCookie(sessionCookie)
	logoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 logout, got %d", logoutRec.Code)
	}
	var clearedCookie *http.Cookie
	for _, c := range logoutRec.Result().Cookies() {
		if c.Name == "koda_session" {
			clearedCookie = c
			break
		}
	}
	if clearedCookie == nil || clearedCookie.MaxAge >= 0 || !clearedCookie.Secure || clearedCookie.SameSite != http.SameSiteNoneMode {
		t.Fatalf("expected logout cookie with MaxAge<0, Secure=true, SameSite=None, got %+v", clearedCookie)
	}
}

func TestMission0081_ProductionAuthStatusRedactionAndSimDisabled(t *testing.T) {
	srv, st := setupStagingSecurityServer(t, "staging")
	srv.cfg.Environment = "production"
	srv.cfg.EnableSimulatedPayments = true

	if srv.cfg.AllowSimulatedPayments() {
		t.Fatalf("production must never allow simulated payments")
	}

	if err := st.SetGoogleIdentity(domain.GoogleUserIdentity{
		Subject: "sub_prod_owner",
		Email:   "prod-owner@example.com",
		Name:    "Prod Owner",
	}); err != nil {
		t.Fatalf("SetGoogleIdentity: %v", err)
	}

	req := newStagingRequest(http.MethodGet, "/api/v1/auth/status", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["authenticated"] != false || body["user"] != nil || body["profile"] != nil {
		t.Fatalf("expected unauthenticated production /api/v1/auth/status to redact identity/profile, got %v", body)
	}
}

func TestMission014_RailwayHealthProbeHostScopingAndSecretRedaction(t *testing.T) {
	srv, _ := setupStagingSecurityServer(t, "staging")

	// 1. Railway internal healthchecker uses Host: healthcheck.railway.app on GET /healthz & /readyz
	for _, probePath := range []string{"/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, probePath, nil)
		req.Host = "healthcheck.railway.app"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on Railway probe %s with Host=healthcheck.railway.app, got %d (%s)", probePath, rec.Code, rec.Body.String())
		}
	}

	// 2. Host: healthcheck.railway.app must NEVER bypass host validation on non-probe API routes or CORS Origin checks
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	apiReq.Host = "healthcheck.railway.app"
	apiRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 INVALID_HOST on API endpoint with healthcheck.railway.app host, got %d", apiRec.Code)
	}

	corsProbeReq := newStagingRequest(http.MethodGet, "/healthz", nil)
	corsProbeReq.Header.Set("Origin", "https://healthcheck.railway.app")
	corsProbeRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(corsProbeRec, corsProbeReq)
	if corsProbeRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CROSS_ORIGIN_FORBIDDEN for browser Origin=healthcheck.railway.app, got %d", corsProbeRec.Code)
	}

	// 3. Staging with RequirePostgres=true fails closed when DATABASE_URL is absent
	reqPGCfg := srv.cfg
	reqPGCfg.RequirePostgres = true
	reqPGCfg.AllowInMemoryStoreInTest = false
	reqPGCfg.DatabaseURL = ""
	if failSrv, err := New(reqPGCfg, srv.store, srv.providers, srv.agentRuntime, nil); err == nil {
		_ = failSrv.Close()
		t.Fatalf("expected staging with RequirePostgres=true and empty DATABASE_URL to fail closed")
	}

	// 4. DSN password & Razorpay/webhook credentials are scrubbed before logs/errors
	rawErr := "dial tcp: connect to postgres://koda:Sup3rS3cretPass1@postgres.railway.internal:5432/koda failed (rzp_live_AbCdEfGhIj12345 whsec_AbCdEfGhIjKlMnOpQrSt)"
	scrubbed, redCount := security.RedactSecrets(rawErr)
	if redCount < 3 || strings.Contains(scrubbed, "Sup3rS3cret") || strings.Contains(scrubbed, "rzp_live_AbCd") || strings.Contains(scrubbed, "whsec_AbCd") {
		t.Fatalf("expected DSN password & payment secrets redacted, got count=%d scrubbed=%q", redCount, scrubbed)
	}
}

type serverTestWebhookAdapter struct {
	name   string
	secret string
}

func (a *serverTestWebhookAdapter) Name() string       { return a.name }
func (a *serverTestWebhookAdapter) IsAvailable() bool  { return true }
func (a *serverTestWebhookAdapter) IsConfigured() bool { return a.secret != "" }
func (a *serverTestWebhookAdapter) CreateOrder(ctx context.Context, req payment.ProviderOrderRequest) (*payment.ProviderOrderResponse, error) {
	return &payment.ProviderOrderResponse{
		ProviderName:    a.name,
		ProviderOrderID: "adp_ord_" + req.InternalOrderID,
		AmountMinor:     req.AmountMinor,
		Currency:        req.Currency,
		ExpiresAt:       time.Now().UTC().Add(15 * time.Minute),
	}, nil
}
func (a *serverTestWebhookAdapter) VerifyWebhook(payload []byte, signature string) (*payment.WebhookEvent, error) {
	mac := hmac.New(sha256.New, []byte(a.secret))
	mac.Write(payload)
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature)) {
		return nil, payment.ErrInvalidSignature
	}
	var ev payment.WebhookEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return nil, err
	}
	ev.Status = billing.PaymentStatusCaptured
	return &ev, nil
}

func TestMission015_CrossMissionSessionIsolationWebhookAndBillingAlignment(t *testing.T) {
	srv, st := setupStagingSecurityServer(t, "staging")

	// 1. LivePaymentsEnabled without an active live payment provider fails server boot safely
	liveFailCfg := srv.cfg
	liveFailCfg.LivePaymentsEnabled = true
	liveFailCfg.PaymentProvider = "adapter_missing"
	if badSrv, err := New(liveFailCfg, st, srv.providers, srv.agentRuntime, nil); !errors.Is(err, payment.ErrLivePaymentsUnconfigured) {
		if badSrv != nil {
			_ = badSrv.Close()
		}
		t.Fatalf("expected ErrLivePaymentsUnconfigured when live payments enabled without adapter, got: %v", err)
	}

	// 2. Native UserSession.UserID isolation & Bearer header bootstrap leak prevention
	aliceSess := domain.UserSession{
		ID:         "sess_native_alice",
		UserID:     "koda_usr_alice",
		AuthMethod: "koda_native",
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(time.Hour),
	}
	bobSess := domain.UserSession{
		ID:         "sess_native_bob",
		UserID:     "koda_usr_bob",
		AuthMethod: "koda_native",
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(time.Hour),
	}
	_ = st.SaveSession(aliceSess)
	_ = st.SaveSession(bobSess)

	projs := st.ListProjects()
	aliceConv, err := st.CreateConversationForUser("koda_usr_alice", projs[0].ID, "Alice Private", "auto", "mock")
	if err != nil {
		t.Fatalf("CreateConversationForUser alice: %v", err)
	}
	bobConv, err := st.CreateConversationForUser("koda_usr_bob", projs[0].ID, "Bob Private", "auto", "mock")
	if err != nil {
		t.Fatalf("CreateConversationForUser bob: %v", err)
	}

	// Call bootstrap with Authorization Bearer header (no cookie): must NOT leak master server token or Bob's conversation
	bootReq := newStagingRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootReq.Header.Set("Authorization", "Bearer "+aliceSess.ID)
	bootRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("bootstrap Bearer failed: %d (%s)", bootRec.Code, bootRec.Body.String())
	}
	var boot map[string]any
	_ = json.Unmarshal(bootRec.Body.Bytes(), &boot)
	if boot["sessionToken"] != aliceSess.ID || boot["sessionToken"] == srv.sessionToken {
		t.Fatalf("bootstrap Bearer leaked wrong sessionToken: got %v", boot["sessionToken"])
	}
	convs, _ := boot["conversations"].([]any)
	for _, raw := range convs {
		cMap := raw.(map[string]any)
		if cMap["id"] == bobConv.ID {
			t.Fatalf("bootstrap Bearer leaked Bob's conversation %s to Alice", bobConv.ID)
		}
	}
	if len(convs) != 1 || convs[0].(map[string]any)["id"] != aliceConv.ID {
		t.Fatalf("expected only Alice's conversation in Bearer bootstrap, got %v", convs)
	}

	// Hosted logout with Bearer must revoke caller's session without leaking global profile
	_ = st.SetGoogleIdentity(domain.GoogleUserIdentity{Subject: "sub_global", Email: "global@example.com", Name: "Global"})
	logoutReq := newStagingRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer "+bobSess.ID)
	logoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("Bearer logout failed: %d", logoutRec.Code)
	}
	if _, found := st.GetSession(bobSess.ID); found {
		t.Fatalf("expected Bearer logout to delete bobSess")
	}
	if st.GetProfile().AuthStatus != "google_authenticated" {
		t.Fatalf("hosted logout mutated global workspace profile unexpectedly")
	}

	// 3. Server-side webhook endpoint verifies cryptographic signature without session cookie & credits wallet once
	adp := &serverTestWebhookAdapter{name: "custompay", secret: "whsec_server_test_secret_123"}
	_ = srv.WalletService().FeeEngine().RegisterRule(billing.FeeRuleSet{
		RuleVersion:    "custompay-v1",
		Provider:       "custompay",
		PaymentMethod:  "card",
		PGFeeBps:       200,
		MinAmountPaise: 100,
		DisclosedLabel: "CustomPay 2%",
		Active:         true,
	})
	srv.PaymentEngine().RegisterProvider(adp)
	srv.PaymentEngine().RegisterWebhookVerifier(adp)

	q, err := srv.PaymentEngine().CreateQuote(context.Background(), billing.QuoteRequest{
		UserID:               "koda_usr_alice",
		Provider:             "custompay",
		PaymentMethod:        "card",
		FeeBearerMode:        billing.FeeModeAddedOnTop,
		RequestedAmountPaise: 10_000,
	})
	if err != nil {
		t.Fatalf("CreateQuote: %v", err)
	}
	ord, _, _, err := srv.PaymentEngine().CreatePaymentOrderFromQuote(context.Background(), "koda_usr_alice", q.ID)
	if err != nil {
		t.Fatalf("CreatePaymentOrderFromQuote: %v", err)
	}

	whPayload, _ := json.Marshal(map[string]any{
		"event":       "payment.captured",
		"orderId":     ord.ProviderOrderID,
		"paymentId":   "cp_pay_01",
		"amountMinor": ord.AmountMinor,
		"currency":    ord.Currency,
	})
	badWH := newStagingRequest(http.MethodPost, "/api/v1/payments/webhooks/custompay", strings.NewReader(string(whPayload)))
	badWH.Header.Set("X-Koda-Webhook-Signature", "tampered")
	badWHRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badWHRec, badWH)
	if badWHRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 INVALID_WEBHOOK_SIGNATURE, got %d: %s", badWHRec.Code, badWHRec.Body.String())
	}

	mac := hmac.New(sha256.New, []byte(adp.secret))
	mac.Write(whPayload)
	sig := hex.EncodeToString(mac.Sum(nil))
	for i := 0; i < 2; i++ {
		goodWH := newStagingRequest(http.MethodPost, "/api/v1/payments/webhooks/custompay", strings.NewReader(string(whPayload)))
		goodWH.Header.Set("X-Koda-Webhook-Signature", sig)
		goodWHRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(goodWHRec, goodWH)
		if goodWHRec.Code != http.StatusOK {
			t.Fatalf("webhook delivery #%d failed (%d): %s", i+1, goodWHRec.Code, goodWHRec.Body.String())
		}
	}
	aliceWal, err := srv.WalletService().GetWallet(context.Background(), "koda_usr_alice")
	if err != nil || aliceWal.Balance != 10_000_000 {
		t.Fatalf("expected single webhook wallet credit 10000000 micro-paise, got bal=%d err=%v", aliceWal.Balance, err)
	}

	// 4. Engine WalletBillingAdapter records wholesale pass-through cost (0% markup) + cancels release reservation cleanly
	now := time.Now().UTC()
	fx, _ := billing.NewFXSnapshot("fx_m15", "ref", 8500_000, 0, false, now.Add(-time.Minute))
	srv.WalletService().Pricing().SetFXSnapshot(fx)
	adapter := engine.NewWalletBillingAdapter(srv.WalletService())
	if err := adapter.RecordUsage(context.Background(), "koda_usr_alice", "gemini", "gemini-2.0-flash", "task_m15", 1000, 500, 2550); err != nil {
		t.Fatalf("adapter.RecordUsage: %v", err)
	}
	usages, _ := srv.BillingRepo().ListAIUsage(context.Background(), "koda_usr_alice", 10)
	if len(usages) != 1 || usages[0].ProviderCostNanoUSD != 300_000 || usages[0].KodaMarkupMicroPaise != 0 || usages[0].FXSnapshotID != "fx_m15" {
		t.Fatalf("expected wholesale pass-through fields recorded from Engine adapter, got %+v", usages)
	}
}
