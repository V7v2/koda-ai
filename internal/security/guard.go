package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxTitleBytes   = 160
	MaxPromptBytes  = 64 * 1024
	MaxContextBytes = 128 * 1024
)

var (
	ErrEmptyField      = errors.New("required field cannot be empty")
	ErrPayloadTooLarge = errors.New("input exceeds maximum permitted size")
	ErrInvalidUTF8     = errors.New("input is not valid UTF-8")
	ErrUnsafePathRef   = errors.New("path reference contains forbidden traversal or host system path")
	ErrUnauthorized    = errors.New("missing or invalid session authentication token")
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_\-]{16,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z\-_]{30,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{16,}\b`),
	regexp.MustCompile(`\bgsk_[A-Za-z0-9_\-]{16,}\b`),
	regexp.MustCompile(`\bpplx-[A-Za-z0-9_\-]{16,}\b`),
	regexp.MustCompile(`\bxai-[A-Za-z0-9_\-]{16,}\b`),
	regexp.MustCompile(`\brzp_(?:live|test)_[A-Za-z0-9]{10,}\b`),
	regexp.MustCompile(`\bwhsec_[A-Za-z0-9_\-]{16,}\b`),
}

var urlPasswordPattern = regexp.MustCompile(`((?:postgres(?:ql)?|redis|mysql|https?)://[^\s:/@]+:)([^\s/@]+)(@)`)

// ValidateTitle validates project, conversation, or context item titles.
func ValidateTitle(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", ErrEmptyField
	}
	if !utf8.ValidString(cleaned) {
		return "", ErrInvalidUTF8
	}
	if len(cleaned) > MaxTitleBytes {
		return "", ErrPayloadTooLarge
	}
	return cleaned, nil
}

// ValidateText validates prompt or context bodies within configured byte limits.
func ValidateText(raw string, maxBytes int) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", ErrEmptyField
	}
	if !utf8.ValidString(cleaned) {
		return "", ErrInvalidUTF8
	}
	if len(cleaned) > maxBytes {
		return "", ErrPayloadTooLarge
	}
	return cleaned, nil
}

// ValidateOptionalText validates text within configured byte limits, permitting empty strings.
func ValidateOptionalText(raw string, maxBytes int) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", nil
	}
	if !utf8.ValidString(cleaned) {
		return "", ErrInvalidUTF8
	}
	if len(cleaned) > maxBytes {
		return "", ErrPayloadTooLarge
	}
	return cleaned, nil
}

// RedactSecrets scrubs recognizable API keys, tokens, and PEM private keys from text
// before persistence or audit logging, returning the scrubbed text and number of redactions.
func RedactSecrets(raw string) (string, int) {
	scrubbed := raw
	count := 0
	if matches := urlPasswordPattern.FindAllStringIndex(scrubbed, -1); len(matches) > 0 {
		count += len(matches)
		scrubbed = urlPasswordPattern.ReplaceAllString(scrubbed, "${1}[REDACTED_SECRET]${3}")
	}
	for _, pat := range secretPatterns {
		matches := pat.FindAllStringIndex(scrubbed, -1)
		if len(matches) > 0 {
			count += len(matches)
			scrubbed = pat.ReplaceAllString(scrubbed, "[REDACTED_SECRET]")
		}
	}
	return scrubbed, count
}

// ValidateSafeContextRef ensures a file or artifact reference is a workspace-relative label,
// rejecting path traversal (".."), UNC paths, drive roots, or absolute system paths.
func ValidateSafeContextRef(ref string) (string, error) {
	cleaned := strings.TrimSpace(ref)
	if cleaned == "" {
		return "", nil
	}
	if !utf8.ValidString(cleaned) || len(cleaned) > 256 {
		return "", ErrUnsafePathRef
	}
	normalized := strings.ReplaceAll(filepath.ToSlash(cleaned), "\\", "/")
	if strings.HasPrefix(normalized, "/") || strings.HasPrefix(normalized, "//") || strings.Contains(normalized, ":") {
		return "", ErrUnsafePathRef
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", ErrUnsafePathRef
		}
	}
	return normalized, nil
}

// GenerateSessionToken creates a cryptographically random 256-bit hex token.
func GenerateSessionToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ValidateSessionToken performs a constant-time comparison of the expected session token
// and a candidate token supplied via X-Koda-Session-Token or Bearer authorization.
func ValidateSessionToken(expected, candidate string) bool {
	exp := strings.TrimSpace(expected)
	cand := strings.TrimSpace(candidate)
	if exp == "" || len(exp) != len(cand) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(exp), []byte(cand)) == 1
}

// ErrInvalidSignature indicates HMAC signature mismatch or corrupted token structure.
var ErrInvalidSignature = errors.New("tampered or invalid payload signature")

// SignPayload creates a URL-safe, base64-encoded HMAC-SHA256 signed token for stateless verification.
func SignPayload(data []byte, key []byte) string {
	payloadB64 := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64
}

// VerifyPayload verifies the HMAC-SHA256 signature of a token and returns the decoded payload.
func VerifyPayload(token string, key []byte) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, ErrInvalidSignature
	}
	payloadB64, sigB64 := parts[0], parts[1]

	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, ErrInvalidSignature
	}

	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadB64))
	expectedSig := mac.Sum(nil)

	if subtle.ConstantTimeCompare(expectedSig, sig) != 1 {
		return nil, ErrInvalidSignature
	}

	data, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	return data, nil
}
