package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
)

var (
	ErrOAuthConfigMissing      = errors.New("google oauth client id is not configured")
	ErrOAuthStateInvalid       = errors.New("oauth state parameter is invalid or has expired")
	ErrOAuthStateAlreadyUsed   = errors.New("oauth state parameter has already been used (replay detected)")
	ErrOAuthCallbackFailed     = errors.New("google authorization server returned an error")
	ErrInvalidIDTokenFormat    = errors.New("invalid jwt format in id_token")
	ErrInvalidIDTokenAlgorithm = errors.New("unsupported jwt signing algorithm; expected RS256")
	ErrIDTokenExpired          = errors.New("google id_token has expired")
	ErrInvalidIDTokenIssuer    = errors.New("invalid id_token issuer; expected accounts.google.com")
	ErrInvalidIDTokenAudience  = errors.New("invalid id_token audience; client_id mismatch")
	ErrInvalidIDTokenNonce     = errors.New("id_token nonce does not match original authorization request")
	ErrMissingSubject          = errors.New("id_token missing stable subject identifier (sub)")
	ErrEmailUnverified         = errors.New("google email is unverified; verified email is required")
	ErrSigningKeyNotFound      = errors.New("matching rsa public key not found in google jwks")
	ErrSignatureVerification   = errors.New("id_token signature verification failed")
)

// GoogleJWK represents an RSA public key in a JSON Web Key Set.
type GoogleJWK struct {
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	N   string `json:"n"` // Modulus (base64url)
	E   string `json:"e"` // Exponent (base64url)
}

// GoogleJWKS represents the certificate endpoint response from Google.
type GoogleJWKS struct {
	Keys []GoogleJWK `json:"keys"`
}

// IDTokenHeader represents the JOSE header of an ID Token.
type IDTokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// IDTokenClaims captures standard and Google-specific OpenID Connect claims.
type IDTokenClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Picture       string `json:"picture"`
	Nonce         string `json:"nonce"`
	Iat           int64  `json:"iat"`
	Exp           int64  `json:"exp"`
}

// OAuthState holds single-use verification state for an in-flight authorization request.
type OAuthState struct {
	State        string
	Nonce        string
	CodeVerifier string
	ReturnURL    string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	Used         bool
}

// GoogleOAuthService manages the official Google OpenID Connect flow.
type GoogleOAuthService struct {
	mu           sync.RWMutex
	cfg          config.Config
	httpClient   *http.Client
	states       map[string]*OAuthState
	authURL      string
	tokenURL     string
	jwksURL      string
	jwksCache    *GoogleJWKS
	jwksCachedAt time.Time
	jwksTTL      time.Duration
}

// NewGoogleOAuthService initializes the service with configurable endpoints (supporting test mocks).
func NewGoogleOAuthService(cfg config.Config, httpClient *http.Client) *GoogleOAuthService {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &GoogleOAuthService{
		cfg:        cfg,
		httpClient: httpClient,
		states:     make(map[string]*OAuthState),
		authURL:    "https://accounts.google.com/o/oauth2/v2/auth",
		tokenURL:   "https://oauth2.googleapis.com/token",
		jwksURL:    "https://www.googleapis.com/oauth2/v3/certs",
		jwksTTL:    1 * time.Hour,
	}
}

// SetEndpoints allows overriding authorization, token, and JWKS endpoints for unit testing.
func (s *GoogleOAuthService) SetEndpoints(authURL, tokenURL, jwksURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if authURL != "" {
		s.authURL = authURL
	}
	if tokenURL != "" {
		s.tokenURL = tokenURL
	}
	if jwksURL != "" {
		s.jwksURL = jwksURL
	}
}

// IsConfigured returns true if Google Client ID is configured.
func (s *GoogleOAuthService) IsConfigured() bool {
	return strings.TrimSpace(s.cfg.GoogleClientID) != ""
}

// GeneratePKCE creates a cryptographically random code_verifier and S256 code_challenge.
func GeneratePKCE() (verifier string, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", "", fmt.Errorf("generate pkce verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(h[:])
	return verifier, challenge, nil
}

// BeginAuth initializes an authorization request with PKCE and default return destination.
func (s *GoogleOAuthService) BeginAuth() (authURL string, state *OAuthState, err error) {
	return s.BeginAuthWithReturn("")
}

// BeginAuthWithReturn initializes an authorization request with PKCE and a validated return destination.
func (s *GoogleOAuthService) BeginAuthWithReturn(returnURL string) (authURL string, state *OAuthState, err error) {
	if !s.IsConfigured() {
		return "", nil, ErrOAuthConfigMissing
	}

	stateBytes := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, stateBytes); err != nil {
		return "", nil, fmt.Errorf("generate state: %w", err)
	}
	stateStr := hex.EncodeToString(stateBytes)

	nonceBytes := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, nonceBytes); err != nil {
		return "", nil, fmt.Errorf("generate nonce: %w", err)
	}
	nonceStr := hex.EncodeToString(nonceBytes)

	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return "", nil, err
	}

	now := time.Now().UTC()
	oauthState := &OAuthState{
		State:        stateStr,
		Nonce:        nonceStr,
		CodeVerifier: verifier,
		ReturnURL:    returnURL,
		CreatedAt:    now,
		ExpiresAt:    now.Add(10 * time.Minute),
		Used:         false,
	}

	s.mu.Lock()
	// Evict expired states
	for k, v := range s.states {
		if v.ExpiresAt.Before(now) {
			delete(s.states, k)
		}
	}
	s.states[stateStr] = oauthState
	authEndpoint := s.authURL
	s.mu.Unlock()

	params := url.Values{}
	params.Set("client_id", s.cfg.GoogleClientID)
	params.Set("redirect_uri", s.cfg.GoogleRedirectURL)
	params.Set("response_type", "code")
	params.Set("scope", "openid email profile")
	params.Set("state", stateStr)
	params.Set("nonce", nonceStr)
	params.Set("code_challenge", challenge)
	params.Set("code_challenge_method", "S256")
	params.Set("access_type", "online")
	params.Set("prompt", "select_account")

	fullURL := authEndpoint + "?" + params.Encode()
	return fullURL, oauthState, nil
}

// ConsumeState validates and consumes an OAuth state parameter (single-use to prevent replay).
func (s *GoogleOAuthService) ConsumeState(stateParam string) (*OAuthState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stateParam = strings.TrimSpace(stateParam)
	if stateParam == "" {
		return nil, ErrOAuthStateInvalid
	}

	st, exists := s.states[stateParam]
	if !exists {
		return nil, ErrOAuthStateInvalid
	}
	if st.Used {
		return nil, ErrOAuthStateAlreadyUsed
	}
	if time.Now().UTC().After(st.ExpiresAt) {
		delete(s.states, stateParam)
		return nil, ErrOAuthStateInvalid
	}

	// Mark used and remove immediately to prevent any concurrent or sequential replay
	st.Used = true
	delete(s.states, stateParam)
	return st, nil
}

// ExchangeAndVerify exchanges the authorization code for tokens and verifies the ID token.
func (s *GoogleOAuthService) ExchangeAndVerify(ctx context.Context, code string, oauthState *OAuthState) (*domain.GoogleUserIdentity, error) {
	if code == "" {
		return nil, errors.New("authorization code is required")
	}
	if oauthState == nil {
		return nil, ErrOAuthStateInvalid
	}

	s.mu.RLock()
	tokenEndpoint := s.tokenURL
	clientID := s.cfg.GoogleClientID
	clientSecret := s.cfg.GoogleClientSecret
	redirectURL := s.cfg.GoogleRedirectURL
	s.mu.RUnlock()

	data := url.Values{}
	data.Set("code", code)
	data.Set("client_id", clientID)
	if clientSecret != "" {
		data.Set("client_secret", clientSecret)
	}
	data.Set("redirect_uri", redirectURL)
	data.Set("grant_type", "authorization_code")
	data.Set("code_verifier", oauthState.CodeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token exchange http request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read token response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errPayload struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(bodyBytes, &errPayload)
		errMsg := errPayload.ErrorDescription
		if errMsg == "" {
			errMsg = errPayload.Error
		}
		if errMsg == "" {
			errMsg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("%w: %s", ErrOAuthCallbackFailed, errMsg)
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(bodyBytes, &tokenResp); err != nil {
		return nil, fmt.Errorf("decode token response: %w", err)
	}
	if tokenResp.IDToken == "" {
		return nil, errors.New("token endpoint did not return an id_token")
	}

	return s.VerifyIDToken(ctx, tokenResp.IDToken, oauthState.Nonce)
}

// VerifyIDToken cryptographically verifies a Google ID token and returns the verified user identity.
func (s *GoogleOAuthService) VerifyIDToken(ctx context.Context, idToken, expectedNonce string) (*domain.GoogleUserIdentity, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidIDTokenFormat
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("decode id_token header: %w", err)
	}
	var header IDTokenHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("parse id_token header: %w", err)
	}
	if header.Alg != "RS256" {
		return nil, ErrInvalidIDTokenAlgorithm
	}
	if header.Kid == "" {
		return nil, errors.New("id_token header missing kid (key id)")
	}

	// 1. Cryptographically Verify Signature using Google's published JWKS first
	jwks, err := s.getJWKS(ctx)
	if err != nil {
		return nil, fmt.Errorf("retrieve google certificates: %w", err)
	}

	var matchingKey *GoogleJWK
	for _, k := range jwks.Keys {
		if k.Kid == header.Kid {
			matchingKey = &k
			break
		}
	}
	if matchingKey == nil {
		// Force refresh cache once if key not found (key rotation)
		jwks, err = s.refreshJWKS(ctx)
		if err == nil {
			for _, k := range jwks.Keys {
				if k.Kid == header.Kid {
					matchingKey = &k
					break
				}
			}
		}
	}
	if matchingKey == nil {
		return nil, fmt.Errorf("%w: kid=%q", ErrSigningKeyNotFound, header.Kid)
	}

	pubKey, err := parseRSAPublicKey(matchingKey)
	if err != nil {
		return nil, fmt.Errorf("parse rsa public key: %w", err)
	}

	signedContent := []byte(parts[0] + "." + parts[1])
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}

	hash := sha256.Sum256(signedContent)
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, hash[:], sigBytes); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSignatureVerification, err)
	}

	// 2. Decode and verify payload claims
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decode id_token payload: %w", err)
	}
	var claims IDTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("parse id_token claims: %w", err)
	}

	// 3. Verify Issuer
	if claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com" {
		return nil, fmt.Errorf("%w: got %q", ErrInvalidIDTokenIssuer, claims.Iss)
	}

	// 4. Verify Audience (Must match our configured client_id)
	s.mu.RLock()
	expectedAud := s.cfg.GoogleClientID
	s.mu.RUnlock()
	if expectedAud != "" && claims.Aud != expectedAud {
		return nil, fmt.Errorf("%w: expected %q, got %q", ErrInvalidIDTokenAudience, expectedAud, claims.Aud)
	}

	// 5. Verify Expiration with 2-minute clock skew tolerance
	now := time.Now().UTC().Unix()
	if claims.Exp < (now - 120) {
		return nil, fmt.Errorf("%w: expired at %s", ErrIDTokenExpired, time.Unix(claims.Exp, 0).UTC().Format(time.RFC3339))
	}

	// 6. Verify Nonce (prevents cross-session injection)
	if expectedNonce != "" && claims.Nonce != expectedNonce {
		return nil, fmt.Errorf("%w: expected %q, got %q", ErrInvalidIDTokenNonce, expectedNonce, claims.Nonce)
	}

	// 7. Verify Stable Subject Identifier (sub)
	if strings.TrimSpace(claims.Sub) == "" {
		return nil, ErrMissingSubject
	}

	// 8. Verify Email Verification
	if !claims.EmailVerified {
		return nil, ErrEmailUnverified
	}

	return &domain.GoogleUserIdentity{
		Subject:         claims.Sub,
		Email:           claims.Email,
		EmailVerified:   claims.EmailVerified,
		Name:            claims.Name,
		GivenName:       claims.GivenName,
		FamilyName:      claims.FamilyName,
		Picture:         claims.Picture,
		AuthenticatedAt: time.Now().UTC(),
	}, nil
}

func (s *GoogleOAuthService) getJWKS(ctx context.Context) (*GoogleJWKS, error) {
	s.mu.RLock()
	if s.jwksCache != nil && time.Since(s.jwksCachedAt) < s.jwksTTL {
		cached := s.jwksCache
		s.mu.RUnlock()
		return cached, nil
	}
	s.mu.RUnlock()

	return s.refreshJWKS(ctx)
}

func (s *GoogleOAuthService) refreshJWKS(ctx context.Context) (*GoogleJWKS, error) {
	s.mu.RLock()
	endpoint := s.jwksURL
	s.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks endpoint returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	if err != nil {
		return nil, err
	}

	var jwks GoogleJWKS
	if err := json.Unmarshal(body, &jwks); err != nil {
		return nil, fmt.Errorf("decode jwks json: %w", err)
	}
	if len(jwks.Keys) == 0 {
		return nil, errors.New("empty jwks key set returned")
	}

	s.mu.Lock()
	s.jwksCache = &jwks
	s.jwksCachedAt = time.Now().UTC()
	s.mu.Unlock()

	return &jwks, nil
}

func parseRSAPublicKey(jwk *GoogleJWK) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
	if err != nil {
		return nil, fmt.Errorf("decode modulus n: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
	if err != nil {
		return nil, fmt.Errorf("decode exponent e: %w", err)
	}

	var eVal int
	for _, b := range eBytes {
		eVal = (eVal << 8) | int(b)
	}
	if eVal <= 0 {
		return nil, errors.New("invalid rsa exponent")
	}

	pubKey := &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: eVal,
	}
	return pubKey, nil
}
