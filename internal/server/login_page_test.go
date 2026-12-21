package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

func TestLoginPageRoutesAndAuthFlow(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("web.DistFS: %v", err)
	}

	cfg := config.Config{
		Host:         "127.0.0.1",
		Port:         8420,
		DataDir:      tmpDir,
		AllowedHosts: []string{"127.0.0.1"},
		Environment:  "staging",
	}

	srv, err := New(cfg, st, nil, nil, distFS)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	h := srv.Handler()

	// 1. Verify /login, /login.html, and /signup serve the login page
	for _, route := range []string{"/login", "/login.html", "/signup"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.Host = "127.0.0.1:8420"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", route, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s expected text/html, got %q", route, ct)
		}
		if !strings.Contains(rec.Body.String(), "koda-login-root") {
			t.Fatalf("GET %s did not serve Koda login page", route)
		}
	}

	// 2. Verify unauthorized access fails closed
	for _, protected := range []string{"/api/v1/wallet/summary", "/api/v1/conversations"} {
		rec := doJSONReq(t, h, http.MethodGet, protected, nil, nil, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s expected 401, got %d", protected, rec.Code)
		}
	}

	// 3. Signup + duplicate account rejection
	regRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":       "ada@example.com",
		"password":    "KodaDevSecurePass!2026",
		"displayName": "Ada Lovelace",
	}, nil, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register expected 201, got %d: %s", regRec.Code, regRec.Body.String())
	}
	dupRec := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":       "ada@example.com",
		"password":    "KodaDevSecurePass!2026",
		"displayName": "Ada Duplicate",
	}, nil, "")
	if dupRec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate register expected 400, got %d", dupRec.Code)
	}

	// 4. Invalid login + valid login + HttpOnly session cookie + session persistence
	badLogin := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "ada@example.com",
		"password": "WrongPassword123",
	}, nil, "")
	if badLogin.Code != http.StatusUnauthorized {
		t.Fatalf("invalid login expected 401, got %d", badLogin.Code)
	}

	goodLogin := doJSONReq(t, h, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    "ada@example.com",
		"password": "KodaDevSecurePass!2026",
	}, nil, "")
	if goodLogin.Code != http.StatusOK {
		t.Fatalf("valid login expected 200, got %d: %s", goodLogin.Code, goodLogin.Body.String())
	}
	sessCookie := extractCookie(goodLogin, "koda_session")
	if sessCookie == nil || sessCookie.Value == "" || !sessCookie.HttpOnly || sessCookie.Path != "/" {
		t.Fatalf("expected HttpOnly koda_session cookie on login, got %+v", sessCookie)
	}

	statusRec := doJSONReq(t, h, http.MethodGet, "/api/v1/auth/status", nil, []*http.Cookie{sessCookie}, "")
	if statusRec.Code != http.StatusOK {
		t.Fatalf("auth/status expected 200, got %d", statusRec.Code)
	}
	var statusBody struct {
		Authenticated bool   `json:"authenticated"`
		AuthMethod    string `json:"authMethod"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil || !statusBody.Authenticated || statusBody.AuthMethod != "koda_native" {
		t.Fatalf("expected persisted authenticated=true (koda_native), got %s", statusRec.Body.String())
	}
}
