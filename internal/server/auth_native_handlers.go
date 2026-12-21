package server

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"kodadev.in/koda/internal/auth"
)

func clientRateKey(r *http.Request, action, identifier string) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		if first, _, ok := strings.Cut(forwarded, ","); ok {
			host = strings.TrimSpace(first)
		} else {
			host = forwarded
		}
	}
	return action + ":" + strings.ToLower(host) + ":" + strings.ToLower(strings.TrimSpace(identifier))
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	cookieSameSite := http.SameSiteLaxMode
	if s.cfg.IsHosted() && isRequestSecure(r) {
		cookieSameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_session",
		Value:    rawToken,
		Path:     "/",
		MaxAge:   86400,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})
}

func (s *Server) clearSessionCookies(w http.ResponseWriter, r *http.Request) {
	cookieSameSite := http.SameSiteLaxMode
	if s.cfg.IsHosted() && isRequestSecure(r) {
		cookieSameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_google_user",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})
}

func (s *Server) handleNativeRegister(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	var req struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Malformed JSON request")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "register", req.Email), 10, time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many registration attempts; please try again shortly")
		return
	}

	res, err := s.nativeAuth.Register(r.Context(), req.Email, req.Password, req.DisplayName)
	if err != nil {
		// Non-revealing response prevents email enumeration while blocking duplicates & invalid credentials
		if errors.Is(err, auth.ErrDuplicateAccount) || errors.Is(err, auth.ErrInvalidEmail) || errors.Is(err, auth.ErrWeakPassword) {
			writeError(w, http.StatusBadRequest, "REGISTRATION_UNABLE", "Unable to register with the supplied credentials. Try signing in or resetting your password.")
			return
		}
		writeError(w, http.StatusInternalServerError, "REGISTRATION_ERROR", "Unable to complete registration")
		return
	}

	s.setSessionCookie(w, r, res.SessionToken)
	writeJSON(w, http.StatusCreated, map[string]any{
		"authenticated":           true,
		"authMethod":              auth.AuthMethodKodaNative,
		"userId":                  res.User.ID,
		"user":                    res.User,
		"sessionToken":            res.SessionToken,
		"emailProviderConfigured": s.nativeAuth.IsEmailProviderConfigured(),
		"emailVerificationSent":   res.EmailVerificationSent,
	})
}

func (s *Server) handleNativeLogin(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Malformed JSON request")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "login", req.Email), 8, time.Minute) ||
		!s.checkRateLimit(clientRateKey(r, "login_ip", "ip"), 20, time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many login attempts; please wait before trying again")
		return
	}

	user, rawTok, _, err := s.nativeAuth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid email or password")
		return
	}

	s.setSessionCookie(w, r, rawTok)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":           true,
		"authMethod":              auth.AuthMethodKodaNative,
		"userId":                  user.ID,
		"user":                    user,
		"sessionToken":            rawTok,
		"emailProviderConfigured": s.nativeAuth.IsEmailProviderConfigured(),
	})
}

func (s *Server) handleRequestEmailVerification(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	sess, nativeUser, ok := s.resolveSessionDetails(r)
	if !ok || sess == nil || nativeUser == nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Sign in with a Koda account to verify your email")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "verify_req", nativeUser.ID), 5, 5*time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many verification requests; please wait before retrying")
		return
	}

	sent, err := s.nativeAuth.RequestEmailVerification(r.Context(), nativeUser.ID)
	if err != nil {
		if errors.Is(err, auth.ErrEmailProviderUnconfigured) {
			writeError(w, http.StatusServiceUnavailable, "EMAIL_PROVIDER_UNCONFIGURED", "No email delivery provider is configured on this server; verification email cannot be sent")
			return
		}
		writeError(w, http.StatusBadRequest, "VERIFICATION_REQUEST_FAILED", "Unable to dispatch verification email")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sent":          sent,
		"emailVerified": nativeUser.EmailVerified,
		"message":       "Verification instructions processed.",
	})
}

func (s *Server) handleConfirmEmailVerification(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Malformed JSON request")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "verify_confirm", "ip"), 20, time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many verification attempts")
		return
	}

	user, err := s.nativeAuth.ConfirmEmailVerification(r.Context(), req.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_OR_EXPIRED_TOKEN", "Verification token is invalid or has expired")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"verified":      true,
		"emailVerified": user.EmailVerified,
		"user":          user,
	})
}

func (s *Server) handleRequestPasswordReset(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Malformed JSON request")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "pw_reset_req", req.Email), 5, 5*time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many password recovery requests; please wait before retrying")
		return
	}

	err := s.nativeAuth.RequestPasswordReset(r.Context(), req.Email)
	if err != nil {
		if errors.Is(err, auth.ErrEmailProviderUnconfigured) {
			writeError(w, http.StatusServiceUnavailable, "EMAIL_PROVIDER_UNCONFIGURED", "No email delivery provider is configured on this server; automated password recovery emails are unavailable")
			return
		}
		if errors.Is(err, auth.ErrInvalidEmail) {
			writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "EMAIL_DELIVERY_FAILED", "Unable to dispatch recovery instructions right now")
		return
	}

	// Non-revealing response whether or not an account exists for the supplied email
	writeJSON(w, http.StatusAccepted, map[string]any{
		"accepted": true,
		"message":  "If an account matches this email address, password recovery instructions have been dispatched.",
	})
}

func (s *Server) handleConfirmPasswordReset(w http.ResponseWriter, r *http.Request) {
	if s.nativeAuth == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "Authentication service is unavailable")
		return
	}
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Malformed JSON request")
		return
	}
	if !s.checkRateLimit(clientRateKey(r, "pw_reset_confirm", "ip"), 10, time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many password reset attempts")
		return
	}

	userID, err := s.nativeAuth.ConfirmPasswordReset(r.Context(), req.Token, req.NewPassword)
	if err != nil {
		if errors.Is(err, auth.ErrWeakPassword) {
			writeError(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_OR_EXPIRED_TOKEN", "Password reset token is invalid or has expired")
		return
	}

	_ = s.store.DeleteSessionsForUser(userID)
	s.clearSessionCookies(w, r)

	writeJSON(w, http.StatusOK, map[string]any{
		"reset":   true,
		"message": "Password updated cleanly and all prior sessions revoked. Sign in with your new password.",
	})
}

func (s *Server) handleRevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	if s.nativeAuth != nil {
		_ = s.nativeAuth.RevokeAllSessions(r.Context(), userID)
	}
	_ = s.store.DeleteSessionsForUser(userID)
	s.clearSessionCookies(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"revokedAll": true,
		"message":    "All active sessions for this account have been revoked.",
	})
}
