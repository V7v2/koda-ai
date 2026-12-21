package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

type spyHTTPMailer struct {
	mu           sync.Mutex
	verifyTokens map[string]string
	resetTokens  map[string]string
}

func newSpyHTTPMailer() *spyHTTPMailer {
	return &spyHTTPMailer{
		verifyTokens: make(map[string]string),
		resetTokens:  make(map[string]string),
	}
}

func (m *spyHTTPMailer) ProviderName() string { return "spy_http_mailer" }
func (m *spyHTTPMailer) IsConfigured() bool   { return true }
func (m *spyHTTPMailer) SendVerificationEmail(_ context.Context, toEmail, rawToken string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.verifyTokens[strings.ToLower(toEmail)] = rawToken
	return nil
}
func (m *spyHTTPMailer) SendPasswordResetEmail(_ context.Context, toEmail, rawToken string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetTokens[strings.ToLower(toEmail)] = rawToken
	return nil
}
func (m *spyHTTPMailer) getVerify(email string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.verifyTokens[strings.ToLower(email)]
}
func (m *spyHTTPMailer) getReset(email string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resetTokens[strings.ToLower(email)]
}

func doJSONReq(t *testing.T, h http.Handler, method, path string, body any, cookies []*http.Cookie, bearerTok string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode json %s %s: %v", method, path, err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:8420"
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if bearerTok != "" {
		req.Header.Set("X-Koda-Session-Token", bearerTok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func extractCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func setupNativeHostedServer(t *testing.T, dbURL string) (*Server, *store.Store) {
	t.Helper()
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Config{
		Host:                    "127.0.0.1",
		Port:                    8420,
		DataDir:                 tmpDir,
		DatabaseURL:             dbURL,
		AllowedHosts:            []string{"127.0.0.1", "example.com"},
		Environment:             "staging",
		EnableSimulatedPayments: true,
		OperatorToken:           "op_test_secret_16",
		FXRatePaisePerUSD:       8500,
		FXSource:                "test_fx_native",
	}
	reg := provider.NewRegistry(cfg, nil)
	reg.RegisterAdapter("gemini", &testMockAdapter{
		info: domain.ProviderInfo{
			ID:             "gemini",
			Name:           "Gemini Mock",
			AuthConfigured: true,
			Models:         []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
		},
		models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
	})
	srv, err := New(cfg, st, reg, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	return srv, st
}

func TestNativeAuth_RegistrationLoginSessionLogoutAndIsolationHTTP(t *testing.T) {
	srv, _ := setupNativeHostedServer(t, "")
	h := srv.Handler()

	// Unauthenticated bootstrap in hosted mode must redact conversations/wallet/tokens
	unauthBoot := doJSONReq(t, h, http.MethodGet, "/api/v1/bootstrap", nil, nil, "")
	if unauthBoot.Code != http.StatusOK {
		t.Fatalf("unauth bootstrap expected 200, got %d", unauthBoot.Code)
	}
	var bootPayload map[string]any
	_ = json.Unmarshal(unauthBoot.Body.Bytes(), &bootPayload)
	if bootPayload["profile"] != nil || bootPayload["sessionToken"] != "" {
		t.Fatalf("unauth bootstrap must redact profile & sessionToken: %v", bootPayload)
	}

	// Protected routes fail closed without session
	if rec := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth wallet/summary expected 401, got %d", rec.Code)
	}
	if rec := doJSONReq(t, h, http.MethodGet, "/api/v1/conversations", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth conversations expected 401, got %d", rec.Code)
	}

	// 1. Register Alice
	regAlice := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":       "Alice@Example.com",
		"password":    "AlicePass!1234",
		"displayName": "Alice",
	}, nil, "")
	if regAlice.Code != http.StatusCreated {
		t.Fatalf("register Alice expected 201, got %d: %s", regAlice.Code, regAlice.Body.String())
	}
	aliceCookie := extractCookie(regAlice, "koda_session")
	if aliceCookie == nil || aliceCookie.Value == "" || !aliceCookie.HttpOnly {
		t.Fatalf("expected HttpOnly koda_session cookie on register, got %+v", aliceCookie)
	}
	if strings.Contains(regAlice.Body.String(), "argon2id") || strings.Contains(regAlice.Body.String(), "AlicePass!1234") {
		t.Fatalf("response leaked password or hash")
	}
	var aliceResp map[string]any
	_ = json.Unmarshal(regAlice.Body.Bytes(), &aliceResp)
	aliceID, _ := aliceResp["userId"].(string)
	if !strings.HasPrefix(aliceID, "koda_usr_") {
		t.Fatalf("expected koda_usr_ prefix, got %q", aliceID)
	}

	// 2. Duplicate registration returns non-revealing 400 REGISTRATION_UNABLE
	dupRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "alice@example.com",
		"password": "OtherPassword!999",
	}, nil, "")
	if dupRec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate registration expected 400, got %d", dupRec.Code)
	}
	var dupBody map[string]any
	_ = json.Unmarshal(dupRec.Body.Bytes(), &dupBody)
	if dupBody["code"] != "REGISTRATION_UNABLE" {
		t.Fatalf("expected non-revealing REGISTRATION_UNABLE, got %v", dupBody["code"])
	}

	// 3. Concurrent HTTP registration race with same email
	var okCount, errCount atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			rec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
				"email":       "race-http@example.com",
				"password":    "RaceHttp!1234",
				"displayName": fmt.Sprintf("R-%d", idx),
			}, nil, "")
			if rec.Code == http.StatusCreated {
				okCount.Add(1)
			} else if rec.Code == http.StatusBadRequest || rec.Code == http.StatusTooManyRequests {
				errCount.Add(1)
			} else {
				t.Errorf("unexpected race status: %d (%s)", rec.Code, rec.Body.String())
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if okCount.Load() != 1 {
		t.Fatalf("HTTP concurrent race expected exactly 1 success, got %d (rejected %d)", okCount.Load(), errCount.Load())
	}

	// 4 & 5. Login valid vs wrong password (anti-enumeration)
	badPwRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "alice@example.com",
		"password": "WrongPassword!99",
	}, nil, "")
	unknownRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "unknown-user@example.com",
		"password": "WrongPassword!99",
	}, nil, "")
	if badPwRec.Code != http.StatusUnauthorized || unknownRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad password & unknown user, got %d / %d", badPwRec.Code, unknownRec.Code)
	}
	if badPwRec.Body.String() != unknownRec.Body.String() {
		t.Fatalf("login error responses must be identical to prevent user enumeration: %s vs %s", badPwRec.Body.String(), unknownRec.Body.String())
	}

	// Valid Alice login via cookie
	loginAlice := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "alice@example.com",
		"password": "AlicePass!1234",
	}, nil, "")
	if loginAlice.Code != http.StatusOK {
		t.Fatalf("login Alice expected 200, got %d: %s", loginAlice.Code, loginAlice.Body.String())
	}
	aliceLoginCookie := extractCookie(loginAlice, "koda_session")
	if aliceLoginCookie == nil || aliceLoginCookie.Value == "" {
		t.Fatalf("expected koda_session cookie on login")
	}

	// 6. Register Bob and verify STRICT cross-account isolation on conversations & wallet
	regBob := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "bob@example.com",
		"password": "BobPassword!123",
	}, nil, "")
	if regBob.Code != http.StatusCreated {
		t.Fatalf("register Bob expected 201, got %d", regBob.Code)
	}
	bobCookie := extractCookie(regBob, "koda_session")

	// Alice tops up simulated wallet and creates private conversation
	quoteRec := doJSONReq(t, h, http.MethodPost, "/api/v1/payments/quotes", map[string]any{
		"amountInr": 500,
		"provider":  "simulated",
	}, []*http.Cookie{aliceLoginCookie}, "")
	if quoteRec.Code != http.StatusCreated {
		t.Fatalf("Alice quote expected 201, got %d: %s", quoteRec.Code, quoteRec.Body.String())
	}
	var quoteData map[string]any
	_ = json.Unmarshal(quoteRec.Body.Bytes(), &quoteData)
	quoteID, _ := quoteData["quoteId"].(string)
	if quoteID == "" {
		t.Fatalf("missing quoteId in quote response: %v", quoteData)
	}

	orderRec := doJSONReq(t, h, http.MethodPost, "/api/v1/payments/orders", map[string]any{
		"quoteId":  quoteID,
		"provider": "simulated",
	}, []*http.Cookie{aliceLoginCookie}, "")
	if orderRec.Code != http.StatusCreated {
		t.Fatalf("Alice order expected 201, got %d: %s", orderRec.Code, orderRec.Body.String())
	}
	var orderResp map[string]any
	_ = json.Unmarshal(orderRec.Body.Bytes(), &orderResp)
	orderObj := orderResp["order"].(map[string]any)
	orderID := orderObj["id"].(string)

	compRec := doJSONReq(t, h, http.MethodPost, "/api/v1/payments/simulate/complete", map[string]any{
		"orderId": orderID,
		"status":  "success",
	}, []*http.Cookie{aliceLoginCookie}, "")
	if compRec.Code != http.StatusOK {
		t.Fatalf("Alice complete expected 200, got %d: %s", compRec.Code, compRec.Body.String())
	}

	convCreate := doJSONReq(t, h, http.MethodPost, "/api/v1/conversations", map[string]any{
		"projectId": "proj_genesis01",
		"title":     "Alice Top Secret Thread",
	}, []*http.Cookie{aliceLoginCookie}, "")
	if convCreate.Code != http.StatusCreated {
		t.Fatalf("Alice create conv expected 201, got %d: %s", convCreate.Code, convCreate.Body.String())
	}
	var aliceConv map[string]any
	_ = json.Unmarshal(convCreate.Body.Bytes(), &aliceConv)
	aliceConvID := aliceConv["id"].(string)

	// Confirm Alice's wallet balance is > 0 before testing Bob's isolation
	aliceWallet := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{aliceLoginCookie}, "")
	var aliceWalMap map[string]any
	_ = json.Unmarshal(aliceWallet.Body.Bytes(), &aliceWalMap)
	if aBal, _ := aliceWalMap["wallet"].(map[string]any)["availableBalancePaise"].(float64); aBal <= 0 {
		t.Fatalf("expected Alice wallet > 0 after top-up, got %v", aliceWalMap)
	}

	// Bob must see 0 of Alice's wallet balance, 0 orders from Alice, 0 conversations from Alice
	bobWallet := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{bobCookie}, "")
	if bobWallet.Code != http.StatusOK {
		t.Fatalf("Bob wallet expected 200, got %d", bobWallet.Code)
	}
	var bobWalMap map[string]any
	_ = json.Unmarshal(bobWallet.Body.Bytes(), &bobWalMap)
	walObj := bobWalMap["wallet"].(map[string]any)
	if bal, ok := walObj["availableBalancePaise"].(float64); !ok || bal != 0 {
		t.Fatalf("Bob wallet leaked Alice balance or missing field: %v", walObj)
	}

	// Bob cannot read, rename, delete, or view Alice's order or conversation
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/conversations/"+aliceConvID, nil, []*http.Cookie{bobCookie}, ""); r.Code != http.StatusForbidden {
		t.Fatalf("Bob GET Alice conversation expected 403, got %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodPatch, "/api/v1/conversations/"+aliceConvID, map[string]any{"title": "Hijacked"}, []*http.Cookie{bobCookie}, ""); r.Code != http.StatusForbidden {
		t.Fatalf("Bob PATCH Alice conversation expected 403, got %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodDelete, "/api/v1/conversations/"+aliceConvID, nil, []*http.Cookie{bobCookie}, ""); r.Code != http.StatusForbidden {
		t.Fatalf("Bob DELETE Alice conversation expected 403, got %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/payments/orders/"+orderID, nil, []*http.Cookie{bobCookie}, ""); r.Code != http.StatusForbidden && r.Code != http.StatusNotFound {
		t.Fatalf("Bob GET Alice payment order expected 403/404, got %d", r.Code)
	}

	// 7. Logout invalidates Alice's login session immediately
	logoutRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/logout", nil, []*http.Cookie{aliceLoginCookie}, "")
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout expected 200, got %d", logoutRec.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{aliceLoginCookie}, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out session must return 401, got %d", r.Code)
	}
	// Earlier registration session is still valid until RevokeAllSessions
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{aliceCookie}, ""); r.Code != http.StatusOK {
		t.Fatalf("Alice initial session should still be valid before revoke-all, got %d", r.Code)
	}
	revAll := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/sessions/revoke-all", nil, []*http.Cookie{aliceCookie}, "")
	if revAll.Code != http.StatusOK {
		t.Fatalf("revoke-all expected 200, got %d", revAll.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{aliceCookie}, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session after revoke-all must return 401, got %d", r.Code)
	}
}

func TestNativeAuth_VerificationAndPasswordResetFlowsHTTP(t *testing.T) {
	srv, _ := setupNativeHostedServer(t, "")
	h := srv.Handler()

	// Unconfigured email provider returns explicit 503 identically regardless of email existence
	rMissing := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/request", map[string]any{"email": "nope@example.com"}, nil, "")
	if rMissing.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when email unconfigured, got %d", rMissing.Code)
	}

	reg := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "Carol@Example.com",
		"password": "CarolOldPass!123",
	}, nil, "")
	if reg.Code != http.StatusCreated {
		t.Fatalf("register Carol expected 201, got %d", reg.Code)
	}
	c1 := extractCookie(reg, "koda_session")

	// Still unconfigured: verify-email/request and password-reset/request both return 503 cleanly
	vUnconf := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/verify-email/request", nil, []*http.Cookie{c1}, "")
	rCarolUnconf := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/request", map[string]any{"email": "carol@example.com"}, nil, "")
	if vUnconf.Code != http.StatusServiceUnavailable || rCarolUnconf.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected explicit 503 when email provider unconfigured, got %d / %d", vUnconf.Code, rCarolUnconf.Code)
	}
	if rCarolUnconf.Body.String() != rMissing.Body.String() {
		t.Fatalf("unconfigured reset response differed between existing & missing user: %s vs %s", rCarolUnconf.Body.String(), rMissing.Body.String())
	}

	// Configure spy email transport
	mailer := newSpyHTTPMailer()
	srv.SetEmailSender(mailer)

	// 8. Email verification request & confirmation
	vReq := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/verify-email/request", nil, []*http.Cookie{c1}, "")
	if vReq.Code != http.StatusOK {
		t.Fatalf("verify-email/request expected 200, got %d: %s", vReq.Code, vReq.Body.String())
	}
	vTok := mailer.getVerify("carol@example.com")
	if vTok == "" {
		t.Fatalf("expected verification token in spy mailer")
	}
	vConf := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/verify-email/confirm", map[string]any{"token": vTok}, nil, "")
	if vConf.Code != http.StatusOK {
		t.Fatalf("verify-email/confirm expected 200, got %d: %s", vConf.Code, vConf.Body.String())
	}
	// 9. Reused verification token rejected
	vReuse := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/verify-email/confirm", map[string]any{"token": vTok}, nil, "")
	if vReuse.Code != http.StatusBadRequest {
		t.Fatalf("reused verification token expected 400, got %d", vReuse.Code)
	}

	// Second login session before password reset
	login2 := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "carol@example.com",
		"password": "CarolOldPass!123",
	}, nil, "")
	c2 := extractCookie(login2, "koda_session")

	// 10. Non-revealing password-reset/request (202 identical for existing & unknown email)
	rGhost := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/request", map[string]any{"email": "ghost@example.com"}, nil, "")
	rCarol := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/request", map[string]any{"email": "carol@example.com"}, nil, "")
	if rGhost.Code != http.StatusAccepted || rCarol.Code != http.StatusAccepted {
		t.Fatalf("reset request expected 202, got %d / %d", rGhost.Code, rCarol.Code)
	}
	if rGhost.Body.String() != rCarol.Body.String() {
		t.Fatalf("password reset responses must be identical: %s vs %s", rGhost.Body.String(), rCarol.Body.String())
	}
	resetTok := mailer.getReset("carol@example.com")
	if resetTok == "" {
		t.Fatalf("expected reset token for Carol")
	}

	// Confirm password reset
	resetConf := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/confirm", map[string]any{
		"token":       resetTok,
		"newPassword": "CarolNewPass!456",
	}, nil, "")
	if resetConf.Code != http.StatusOK {
		t.Fatalf("password-reset/confirm expected 200, got %d: %s", resetConf.Code, resetConf.Body.String())
	}
	// Reuse of reset token fails
	if reuse := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/password-reset/confirm", map[string]any{"token": resetTok, "newPassword": "OtherPass!111"}, nil, ""); reuse.Code != http.StatusBadRequest {
		t.Fatalf("reused reset token expected 400, got %d", reuse.Code)
	}

	// 11. Both old sessions c1 and c2 are revoked immediately
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{c1}, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("c1 session after password reset expected 401, got %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{c2}, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("c2 session after password reset expected 401, got %d", r.Code)
	}

	// Old password fails; new password works
	if r := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "carol@example.com", "password": "CarolOldPass!123"}, nil, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("old password expected 401, got %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "carol@example.com", "password": "CarolNewPass!456"}, nil, ""); r.Code != http.StatusOK {
		t.Fatalf("new password expected 200, got %d", r.Code)
	}
}

func TestNativeAuth_GoogleCoexistenceWithoutMergingOrCorrupting(t *testing.T) {
	// 13. Google OIDC user and native user with the SAME email must remain completely separate accounts!
	priv, kid, jwk := generateTestRSAKeyForServer(t)
	var capturedNonce string
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			now := time.Now().Unix()
			idTok := signTestJWTForServer(t, priv, kid, auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "g-client-id",
				Sub:           "google_sub_shared_email",
				Email:         "shared@example.com",
				EmailVerified: true,
				Name:          "Google Owner",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "acc", "id_token": idTok, "expires_in": 3600})
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{Keys: []auth.GoogleJWK{jwk}})
		}
	}))
	defer mockGoogle.Close()

	cfg := config.Config{
		Host:               "127.0.0.1",
		Port:               8420,
		DataDir:            t.TempDir(),
		Environment:        "staging",
		AllowedHosts:       []string{"127.0.0.1", "example.com"},
		GoogleClientID:     "g-client-id",
		GoogleClientSecret: "g-client-secret",
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
		OperatorToken:      "op_google_coexist_16",
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	srv, err := New(cfg, st, provider.NewRegistry(cfg, nil), nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	gAuth := auth.NewGoogleOAuthService(cfg, mockGoogle.Client())
	gAuth.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")
	srv.SetGoogleAuth(gAuth)
	h := srv.Handler()

	// Step A: Google user logs in via OIDC and creates a Google-owned conversation
	loginRec := doJSONReq(t, h, http.MethodGet, "/auth/google/login?return_to=/app.html", nil, nil, "")
	parsedURL, _ := url.Parse(loginRec.Header().Get("Location"))
	stateParam := parsedURL.Query().Get("state")
	capturedNonce = parsedURL.Query().Get("nonce")

	cbRec := doJSONReq(t, h, http.MethodGet, "/auth/google/callback?code=code1&state="+url.QueryEscape(stateParam), nil, loginRec.Result().Cookies(), "")
	if cbRec.Code != http.StatusFound {
		t.Fatalf("Google callback expected 302, got %d: %s", cbRec.Code, cbRec.Body.String())
	}
	googleCookie := extractCookie(cbRec, "koda_session")
	if googleCookie == nil || googleCookie.Value == "" {
		t.Fatalf("expected koda_session cookie from Google callback")
	}
	gConv := doJSONReq(t, h, http.MethodPost, "/api/v1/conversations", map[string]any{
		"projectId": "proj_genesis01",
		"title":     "Google Private Thread",
	}, []*http.Cookie{googleCookie}, "")
	if gConv.Code != http.StatusCreated {
		t.Fatalf("Google create conv expected 201, got %d: %s", gConv.Code, gConv.Body.String())
	}
	var gConvData map[string]any
	_ = json.Unmarshal(gConv.Body.Bytes(), &gConvData)
	gConvID := gConvData["id"].(string)

	// Step B: A native account registers with the SAME email "shared@example.com" -> distinct account, MUST NOT auto-merge
	nativeReg := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "shared@example.com",
		"password": "NativeSharedPass!123",
	}, nil, "")
	if nativeReg.Code != http.StatusCreated {
		t.Fatalf("native registration with shared email should succeed separately, got %d: %s", nativeReg.Code, nativeReg.Body.String())
	}
	nativeCookie := extractCookie(nativeReg, "koda_session")
	var nativeResp map[string]any
	_ = json.Unmarshal(nativeReg.Body.Bytes(), &nativeResp)
	nativeID := nativeResp["userId"].(string)
	if !strings.HasPrefix(nativeID, "koda_usr_") || nativeID == "google_sub_shared_email" {
		t.Fatalf("native ID must stay separated from Google sub: %q", nativeID)
	}

	// Native user cannot access Google user's conversation even though email matches!
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/conversations/"+gConvID, nil, []*http.Cookie{nativeCookie}, ""); r.Code != http.StatusForbidden {
		t.Fatalf("native user sharing email must NOT see Google conversation, got %d", r.Code)
	}

	// Google user remains authenticated with intact Google identity and sees Google conversation
	gStatus := doJSONReq(t, h, http.MethodGet, "/api/v1/auth/status", nil, []*http.Cookie{googleCookie}, "")
	var gStatusBody map[string]any
	_ = json.Unmarshal(gStatus.Body.Bytes(), &gStatusBody)
	if gStatusBody["authMethod"] != auth.AuthMethodGoogleOIDC || gStatusBody["userId"] != "google_sub_shared_email" {
		t.Fatalf("Google identity corrupted after native signup: %v", gStatusBody)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/v1/conversations/"+gConvID, nil, []*http.Cookie{googleCookie}, ""); r.Code != http.StatusOK {
		t.Fatalf("Google user lost access to own conversation: %d", r.Code)
	}
}

func TestPG_Mission016_NativeAuthFullPostgresE2E(t *testing.T) {
	// 14 & 15. End-to-end PG persistence across Server restart + production fail-closed checks
	dbURL := createIsolatedServerPostgresDB(t)
	dataDir := t.TempDir()

	bootPG := func(mailer auth.EmailSender) (*Server, *store.Store) {
		st, err := store.Open(dataDir)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		cfg := config.Config{
			Host:                    "127.0.0.1",
			Port:                    8420,
			DataDir:                 dataDir,
			DatabaseURL:             dbURL,
			AllowedHosts:            []string{"127.0.0.1"},
			Environment:             "staging",
			EnableSimulatedPayments: true,
			OperatorToken:           "pg_mission016_op_tok",
			FXRatePaisePerUSD:       8500,
			FXSource:                "pg_m16_fx",
		}
		srv, err := New(cfg, st, provider.NewRegistry(cfg, nil), nil, nil)
		if err != nil {
			_ = st.Close()
			t.Fatalf("server.New(PG): %v", err)
		}
		if mailer != nil {
			srv.SetEmailSender(mailer)
		}
		return srv, st
	}

	mailer1 := newSpyHTTPMailer()
	srv1, st1 := bootPG(mailer1)
	h1 := srv1.Handler()

	// Register + fund wallet + create conversation
	reg := doJSONReq(t, h1, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "e2e-pg@example.com",
		"password": "PGFirstPass!1234",
	}, nil, "")
	if reg.Code != http.StatusCreated {
		t.Fatalf("PG register expected 201, got %d: %s", reg.Code, reg.Body.String())
	}
	sessCookie := extractCookie(reg, "koda_session")

	// Verify email using spy mailer token
	vTok := mailer1.getVerify("e2e-pg@example.com")
	if vTok == "" {
		t.Fatalf("expected verification token sent on PG register")
	}
	if r := doJSONReq(t, h1, http.MethodPost, "/api/v1/auth/verify-email/confirm", map[string]any{"token": vTok}, nil, ""); r.Code != http.StatusOK {
		t.Fatalf("PG verify-email/confirm expected 200, got %d: %s", r.Code, r.Body.String())
	}

	// Fund wallet & create conversation
	qRec := doJSONReq(t, h1, http.MethodPost, "/api/v1/payments/quotes", map[string]any{"amountInr": 250, "provider": "simulated"}, []*http.Cookie{sessCookie}, "")
	if qRec.Code != http.StatusCreated {
		t.Fatalf("PG quote expected 201, got %d: %s", qRec.Code, qRec.Body.String())
	}
	var qMap map[string]any
	_ = json.Unmarshal(qRec.Body.Bytes(), &qMap)
	oRec := doJSONReq(t, h1, http.MethodPost, "/api/v1/payments/orders", map[string]any{"quoteId": qMap["quoteId"], "provider": "simulated"}, []*http.Cookie{sessCookie}, "")
	if oRec.Code != http.StatusCreated {
		t.Fatalf("PG order expected 201, got %d: %s", oRec.Code, oRec.Body.String())
	}
	var oMap map[string]any
	_ = json.Unmarshal(oRec.Body.Bytes(), &oMap)
	oObj := oMap["order"].(map[string]any)
	compRec := doJSONReq(t, h1, http.MethodPost, "/api/v1/payments/simulate/complete", map[string]any{"orderId": oObj["id"], "status": "success"}, []*http.Cookie{sessCookie}, "")
	if compRec.Code != http.StatusOK {
		t.Fatalf("PG simulate complete expected 200, got %d: %s", compRec.Code, compRec.Body.String())
	}

	// Simulate full server shutdown & restart against SAME PostgreSQL DB
	_ = srv1.Close()
	_ = st1.Close()

	mailer2 := newSpyHTTPMailer()
	srv2, st2 := bootPG(mailer2)
	defer func() {
		_ = srv2.Close()
		_ = st2.Close()
	}()
	h2 := srv2.Handler()

	// Session cookie, verified badge, and PG wallet balance ALL survive restart!
	authStat := doJSONReq(t, h2, http.MethodGet, "/api/v1/auth/status", nil, []*http.Cookie{sessCookie}, "")
	if authStat.Code != http.StatusOK {
		t.Fatalf("PG post-restart auth/status expected 200, got %d", authStat.Code)
	}
	var statMap map[string]any
	_ = json.Unmarshal(authStat.Body.Bytes(), &statMap)
	if statMap["authenticated"] != true || statMap["emailVerified"] != true {
		t.Fatalf("PG post-restart expected authenticated & verified, got %v", statMap)
	}

	wRec := doJSONReq(t, h2, http.MethodGet, "/api/v1/wallet/summary", nil, []*http.Cookie{sessCookie}, "")
	var wMap map[string]any
	_ = json.Unmarshal(wRec.Body.Bytes(), &wMap)
	if bal, _ := wMap["wallet"].(map[string]any)["availableBalancePaise"].(float64); bal <= 0 {
		t.Fatalf("PG wallet balance did not survive restart: %v", wMap)
	}
}

func TestNativeAuth_ProductionFailClosedConfig(t *testing.T) {
	// 15. Production config without PostgreSQL URL must fail closed on server startup,
	// and unsafe wildcard/short-secret production configs must fail Validate().
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	prodNoDB := config.Config{
		Environment:  "production",
		Host:         "0.0.0.0",
		Port:         8420,
		DataDir:      tmpDir,
		AllowedHosts: []string{"api.kodadev.in"},
	}
	if _, err := New(prodNoDB, st, provider.NewRegistry(prodNoDB, nil), nil, nil); err == nil {
		t.Fatalf("production server.New without DATABASE_URL must fail closed")
	}

	unsafeHost := config.Config{
		Environment:  "production",
		Port:         8420,
		AllowedHosts: []string{"*.up.railway.app"},
	}
	if err := unsafeHost.Validate(); err == nil {
		t.Fatalf("wildcard host in production Validate() must fail closed")
	}

	shortOp := config.Config{
		Environment:   "production",
		Port:          8420,
		OperatorToken: "too-short",
	}
	if err := shortOp.Validate(); err == nil {
		t.Fatalf("short operator token in production Validate() must fail closed")
	}
}

func TestNativeAuth_LogoutAndWorkspaceRoutesNever404(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{
		Environment:  "staging",
		AllowedHosts: []string{"127.0.0.1"},
	})
	h := srv.Handler()

	// GET /logout redirects cleanly rather than returning 404
	getLogout := doJSONReq(t, h, http.MethodGet, "/logout?return_to=/app.html", nil, nil, "")
	if getLogout.Code != http.StatusFound {
		t.Fatalf("GET /logout expected 302 redirect, got %d: %s", getLogout.Code, getLogout.Body.String())
	}
	if loc := getLogout.Header().Get("Location"); !strings.Contains(loc, "/app.html") || !strings.Contains(loc, "auth=logged_out") {
		t.Fatalf("GET /logout unexpected Location: %q", loc)
	}

	// POST /api/v1/auth/logout succeeds idempotently even without an active session (no 401/404)
	postLogout := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/logout", nil, nil, "")
	if postLogout.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/logout unauthenticated expected 200 idempotent clear, got %d: %s", postLogout.Code, postLogout.Body.String())
	}
	if gc := extractCookie(postLogout, "koda_google_user"); gc == nil || !gc.HttpOnly {
		t.Fatalf("expected HttpOnly on koda_google_user clear cookie, got %+v", gc)
	}

	// GET /app, /workspace, /settings, and /settings/account must serve HTML instead of 404
	for _, route := range []string{"/app", "/app.html", "/workspace", "/settings", "/settings.html", "/settings/account"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.Host = "127.0.0.1:8420"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", route, rec.Code)
		}
	}
}

type failingSessionRepo struct {
	auth.NativeAuthRepository
}

func (f *failingSessionRepo) CreateSession(_ context.Context, _ auth.NativeSession) error {
	return errors.New("simulated database outage")
}

func TestNativeAuth_GoogleCallbackRejectsMissingStateCookieAndFailsClosedOnPersistError(t *testing.T) {
	priv, kid, jwk := generateTestRSAKeyForServer(t)
	var capturedNonce string
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			now := time.Now().Unix()
			idTok := signTestJWTForServer(t, priv, kid, auth.IDTokenClaims{
				Iss:           "https://accounts.google.com",
				Aud:           "g-client-id",
				Sub:           "google_sub_csrf_test",
				Email:         "csrf-test@example.com",
				EmailVerified: true,
				Name:          "CSRF Test",
				Nonce:         capturedNonce,
				Iat:           now,
				Exp:           now + 3600,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "acc", "id_token": idTok, "expires_in": 3600})
		case "/certs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(auth.GoogleJWKS{Keys: []auth.GoogleJWK{jwk}})
		}
	}))
	defer mockGoogle.Close()

	cfg := config.Config{
		Host:               "127.0.0.1",
		Port:               8420,
		DataDir:            t.TempDir(),
		Environment:        "staging",
		AllowedHosts:       []string{"127.0.0.1"},
		GoogleClientID:     "g-client-id",
		GoogleClientSecret: "g-client-secret",
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
		OperatorToken:      "op_csrf_persist_16",
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	srv, err := New(cfg, st, provider.NewRegistry(cfg, nil), nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	gAuth := auth.NewGoogleOAuthService(cfg, mockGoogle.Client())
	gAuth.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")
	srv.SetGoogleAuth(gAuth)
	h := srv.Handler()

	// 1. Initiate OAuth login, then attempt callback WITHOUT koda_oauth_state cookie (Login CSRF)
	loginRec := doJSONReq(t, h, http.MethodGet, "/auth/google/login?return_to=/app.html", nil, nil, "")
	parsedURL, _ := url.Parse(loginRec.Header().Get("Location"))
	stateParam := parsedURL.Query().Get("state")
	capturedNonce = parsedURL.Query().Get("nonce")

	csrfRec := doJSONReq(t, h, http.MethodGet, "/auth/google/callback?code=code1&state="+url.QueryEscape(stateParam), nil, nil, "")
	if csrfRec.Code != http.StatusBadRequest {
		t.Fatalf("callback without koda_oauth_state cookie expected 400 (Login CSRF blocked), got %d: %s", csrfRec.Code, csrfRec.Body.String())
	}

	// 2. Even with valid state cookie, DB session persistence failure in hosted mode must fail closed (503, no cookie/redirect)
	srv.nativeAuth = auth.NewNativeAuthService(&failingSessionRepo{NativeAuthRepository: auth.NewMemoryNativeAuthRepository()}, nil)
	failRec := doJSONReq(t, h, http.MethodGet, "/auth/google/callback?code=code1&state="+url.QueryEscape(stateParam), nil, loginRec.Result().Cookies(), "")
	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("hosted callback with session persistence failure expected 503 fail-closed, got %d: %s", failRec.Code, failRec.Body.String())
	}
	if sessC := extractCookie(failRec, "koda_session"); sessC != nil {
		t.Fatalf("expected no koda_session cookie on persistence failure, got %+v", sessC)
	}
}

func TestNativeAuth_ProductionOriginSchemeEnforcement(t *testing.T) {
	srv, _ := setupAuthTestServer(t, config.Config{
		Environment:              "production",
		AllowInMemoryStoreInTest: true,
		AllowedHosts:             []string{"127.0.0.1", "koda-workspace.vercel.app"},
	})
	h := srv.Handler()

	for _, badOrigin := range []string{"http://koda-workspace.vercel.app", "ftp://koda-workspace.vercel.app", "null"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		req.Host = "127.0.0.1:8420"
		req.Header.Set("Origin", badOrigin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for Origin %q in production, got %d", badOrigin, rec.Code)
		}
	}

	goodReq := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	goodReq.Host = "127.0.0.1:8420"
	goodReq.Header.Set("Origin", "https://koda-workspace.vercel.app")
	goodRec := httptest.NewRecorder()
	h.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK || goodRec.Header().Get("Access-Control-Allow-Origin") != "https://koda-workspace.vercel.app" {
		t.Fatalf("expected 200 with HTTPS ACAO in production, got %d (ACAO=%q)", goodRec.Code, goodRec.Header().Get("Access-Control-Allow-Origin"))
	}
}
