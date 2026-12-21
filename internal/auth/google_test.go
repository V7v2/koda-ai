package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kodadev.in/koda/internal/config"
)

func generateTestRSAKey(t *testing.T) (*rsa.PrivateKey, string, GoogleJWK) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	kid := "test-key-1"
	nB64 := base64.RawURLEncoding.EncodeToString(priv.N.Bytes())
	eBytes := big.NewInt(int64(priv.E)).Bytes()
	eB64 := base64.RawURLEncoding.EncodeToString(eBytes)

	jwk := GoogleJWK{
		Kty: "RSA",
		Alg: "RS256",
		Use: "sig",
		Kid: kid,
		N:   nB64,
		E:   eB64,
	}
	return priv, kid, jwk
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims IDTokenClaims) string {
	t.Helper()
	header := IDTokenHeader{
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

func TestGoogleOAuth_MissingConfiguration(t *testing.T) {
	cfg := config.Config{}
	svc := NewGoogleOAuthService(cfg, nil)

	if svc.IsConfigured() {
		t.Fatalf("expected IsConfigured to be false with empty client_id")
	}

	_, _, err := svc.BeginAuth()
	if err != ErrOAuthConfigMissing {
		t.Fatalf("expected ErrOAuthConfigMissing, got %v", err)
	}
}

func TestGoogleOAuth_BeginAuthAndStateValidation(t *testing.T) {
	cfg := config.Config{
		GoogleClientID:    "123456789-test.apps.googleusercontent.com",
		GoogleRedirectURL: "http://127.0.0.1:8420/auth/google/callback",
	}
	svc := NewGoogleOAuthService(cfg, nil)

	authURL, st, err := svc.BeginAuth()
	if err != nil {
		t.Fatalf("BeginAuth: %v", err)
	}
	if !strings.Contains(authURL, "client_id="+cfg.GoogleClientID) {
		t.Fatalf("authURL missing client_id: %s", authURL)
	}
	if !strings.Contains(authURL, "scope=openid+email+profile") && !strings.Contains(authURL, "scope=openid%20email%20profile") {
		t.Fatalf("authURL missing oidc scopes: %s", authURL)
	}
	if !strings.Contains(authURL, "code_challenge_method=S256") {
		t.Fatalf("authURL missing PKCE S256 method: %s", authURL)
	}

	// First consumption succeeds
	consumed, err := svc.ConsumeState(st.State)
	if err != nil {
		t.Fatalf("consume state: %v", err)
	}
	if consumed.State != st.State || consumed.Nonce != st.Nonce {
		t.Fatalf("consumed state mismatch")
	}

	// State replay is strictly blocked
	_, err = svc.ConsumeState(st.State)
	if err != ErrOAuthStateInvalid && err != ErrOAuthStateAlreadyUsed {
		t.Fatalf("expected ErrOAuthStateInvalid/Used on replay, got %v", err)
	}

	// Invalid state rejected
	_, err = svc.ConsumeState("invalid-nonexistent-state")
	if err != ErrOAuthStateInvalid {
		t.Fatalf("expected ErrOAuthStateInvalid, got %v", err)
	}
}

func TestGoogleOAuth_StateExpiration(t *testing.T) {
	cfg := config.Config{
		GoogleClientID:    "123456789-test.apps.googleusercontent.com",
		GoogleRedirectURL: "http://127.0.0.1:8420/auth/google/callback",
	}
	svc := NewGoogleOAuthService(cfg, nil)

	_, st, err := svc.BeginAuth()
	if err != nil {
		t.Fatalf("BeginAuth: %v", err)
	}

	// Artificially expire the state
	svc.mu.Lock()
	st.ExpiresAt = time.Now().UTC().Add(-1 * time.Minute)
	svc.mu.Unlock()

	_, err = svc.ConsumeState(st.State)
	if err != ErrOAuthStateInvalid {
		t.Fatalf("expected ErrOAuthStateInvalid for expired state, got %v", err)
	}
}

func TestGoogleOAuth_IDTokenVerification(t *testing.T) {
	priv, kid, jwk := generateTestRSAKey(t)

	// Mock JWKS Server
	jwksHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GoogleJWKS{
			Keys: []GoogleJWK{jwk},
		})
	})
	jwksSrv := httptest.NewServer(jwksHandler)
	defer jwksSrv.Close()

	clientID := "test-client-id.apps.googleusercontent.com"
	cfg := config.Config{
		GoogleClientID: clientID,
	}
	svc := NewGoogleOAuthService(cfg, jwksSrv.Client())
	svc.SetEndpoints("", "", jwksSrv.URL)

	nonce := "random-nonce-12345"
	now := time.Now().UTC().Unix()

	// 1. Valid Token Verification
	validClaims := IDTokenClaims{
		Iss:           "https://accounts.google.com",
		Aud:           clientID,
		Sub:           "google-sub-987654321",
		Email:         "verified.user@gmail.com",
		EmailVerified: true,
		Name:          "Verified Google User",
		GivenName:     "Verified",
		FamilyName:    "User",
		Picture:       "https://lh3.googleusercontent.com/a/test-avatar",
		Nonce:         nonce,
		Iat:           now,
		Exp:           now + 3600,
	}
	validToken := signTestJWT(t, priv, kid, validClaims)

	identity, err := svc.VerifyIDToken(context.Background(), validToken, nonce)
	if err != nil {
		t.Fatalf("expected successful verification, got error: %v", err)
	}
	if identity.Subject != validClaims.Sub {
		t.Fatalf("expected sub %q, got %q", validClaims.Sub, identity.Subject)
	}
	if identity.Email != validClaims.Email {
		t.Fatalf("expected email %q, got %q", validClaims.Email, identity.Email)
	}
	if !identity.EmailVerified {
		t.Fatalf("expected emailVerified true")
	}

	// 2. Reject Expired Token
	expiredClaims := validClaims
	expiredClaims.Exp = now - 300 // expired 5 minutes ago
	expiredToken := signTestJWT(t, priv, kid, expiredClaims)
	_, err = svc.VerifyIDToken(context.Background(), expiredToken, nonce)
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired error, got %v", err)
	}

	// 3. Reject Issuer Mismatch
	badIssClaims := validClaims
	badIssClaims.Iss = "https://malicious-issuer.com"
	badIssToken := signTestJWT(t, priv, kid, badIssClaims)
	_, err = svc.VerifyIDToken(context.Background(), badIssToken, nonce)
	if err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("expected issuer error, got %v", err)
	}

	// 4. Reject Audience Mismatch
	badAudClaims := validClaims
	badAudClaims.Aud = "unauthorized-client-id"
	badAudToken := signTestJWT(t, priv, kid, badAudClaims)
	_, err = svc.VerifyIDToken(context.Background(), badAudToken, nonce)
	if err == nil || !strings.Contains(err.Error(), "audience") {
		t.Fatalf("expected audience error, got %v", err)
	}

	// 5. Reject Nonce Mismatch
	_, err = svc.VerifyIDToken(context.Background(), validToken, "different-nonce")
	if err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("expected nonce error, got %v", err)
	}

	// 6. Reject Missing Subject
	noSubClaims := validClaims
	noSubClaims.Sub = ""
	noSubToken := signTestJWT(t, priv, kid, noSubClaims)
	_, err = svc.VerifyIDToken(context.Background(), noSubToken, nonce)
	if err != ErrMissingSubject {
		t.Fatalf("expected ErrMissingSubject, got %v", err)
	}

	// 7. Reject Unverified Email
	unverifiedClaims := validClaims
	unverifiedClaims.EmailVerified = false
	unverifiedToken := signTestJWT(t, priv, kid, unverifiedClaims)
	_, err = svc.VerifyIDToken(context.Background(), unverifiedToken, nonce)
	if err != ErrEmailUnverified {
		t.Fatalf("expected ErrEmailUnverified, got %v", err)
	}

	// 8. Reject Tampered Signature
	tamperedParts := strings.Split(validToken, ".")
	tamperedParts[1] = base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"tampered"}`))
	tamperedToken := strings.Join(tamperedParts, ".")
	_, err = svc.VerifyIDToken(context.Background(), tamperedToken, nonce)
	if err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected signature verification failure, got %v", err)
	}
}

func TestGoogleOAuth_FullMockedExchangeFlow(t *testing.T) {
	priv, kid, jwk := generateTestRSAKey(t)
	clientID := "mock-client-id.apps.googleusercontent.com"
	clientSecret := "mock-client-secret"

	var tokenCalled bool
	var expectedCodeVerifier string
	now := time.Now().UTC().Unix()

	// Mock Google Token & JWKS Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /certs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GoogleJWKS{Keys: []GoogleJWK{jwk}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		tokenCalled = true
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "authorization_code" {
			http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			return
		}
		if r.Form.Get("code_verifier") != expectedCodeVerifier {
			http.Error(w, `{"error":"invalid_grant","error_description":"pkce verification failed"}`, http.StatusBadRequest)
			return
		}

		claims := IDTokenClaims{
			Iss:           "https://accounts.google.com",
			Aud:           clientID,
			Sub:           "google-sub-mock-112233",
			Email:         "aaran.test@gmail.com",
			EmailVerified: true,
			Name:          "Aaran Test",
			Picture:       "https://lh3.googleusercontent.com/avatar.jpg",
			Nonce:         r.Form.Get("code") + "-nonce",
			Iat:           now,
			Exp:           now + 3600,
		}
		idToken := signTestJWT(t, priv, kid, claims)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.mock_access_token",
			"id_token":     idToken,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	})

	mockGoogle := httptest.NewServer(mux)
	defer mockGoogle.Close()

	cfg := config.Config{
		GoogleClientID:     clientID,
		GoogleClientSecret: clientSecret,
		GoogleRedirectURL:  "http://127.0.0.1:8420/auth/google/callback",
	}
	svc := NewGoogleOAuthService(cfg, mockGoogle.Client())
	svc.SetEndpoints(mockGoogle.URL+"/auth", mockGoogle.URL+"/token", mockGoogle.URL+"/certs")

	// 1. BeginAuth
	_, oauthState, err := svc.BeginAuth()
	if err != nil {
		t.Fatalf("BeginAuth: %v", err)
	}

	authCode := "mock-auth-code-777"
	oauthState.Nonce = authCode + "-nonce"
	expectedCodeVerifier = oauthState.CodeVerifier

	// 2. ConsumeState
	consumed, err := svc.ConsumeState(oauthState.State)
	if err != nil {
		t.Fatalf("ConsumeState: %v", err)
	}

	// 3. ExchangeAndVerify
	identity, err := svc.ExchangeAndVerify(context.Background(), authCode, consumed)
	if err != nil {
		t.Fatalf("ExchangeAndVerify: %v", err)
	}
	if !tokenCalled {
		t.Fatalf("token endpoint was never called")
	}
	if identity.Subject != "google-sub-mock-112233" {
		t.Fatalf("expected sub google-sub-mock-112233, got %s", identity.Subject)
	}
	if identity.Email != "aaran.test@gmail.com" {
		t.Fatalf("expected email aaran.test@gmail.com, got %s", identity.Email)
	}
}
