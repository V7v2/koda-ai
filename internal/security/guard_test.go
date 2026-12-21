package security

import (
	"strings"
	"testing"
)

func TestValidateSafeContextRefRejectsTraversalAndAbsolutePaths(t *testing.T) {
	unsafeInputs := []string{
		"../secrets.env",
		"docs/../../etc/passwd",
		"/etc/shadow",
		"C:\\Windows\\System32\\cmd.exe",
		"\\\\server\\share\\file.txt",
	}

	for _, in := range unsafeInputs {
		if _, err := ValidateSafeContextRef(in); err == nil {
			t.Fatalf("expected error for unsafe path %q, got nil", in)
		}
	}

	safeInputs := []string{
		"internal/server/server.go",
		"ARCHITECTURE.md",
		"",
	}
	for _, in := range safeInputs {
		if _, err := ValidateSafeContextRef(in); err != nil {
			t.Fatalf("unexpected error for safe path %q: %v", in, err)
		}
	}
}

func TestValidateTitleAndTextLimits(t *testing.T) {
	if _, err := ValidateTitle("   "); err != ErrEmptyField {
		t.Fatalf("expected ErrEmptyField, got %v", err)
	}
	longTitle := strings.Repeat("a", MaxTitleBytes+1)
	if _, err := ValidateTitle(longTitle); err != ErrPayloadTooLarge {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}

	// ValidateOptionalText allows empty strings but rejects oversized or non-UTF8 text
	if opt, err := ValidateOptionalText("   ", 4096); err != nil || opt != "" {
		t.Fatalf("expected empty string and nil error, got opt=%q err=%v", opt, err)
	}
	if opt, err := ValidateOptionalText("", 4096); err != nil || opt != "" {
		t.Fatalf("expected empty string and nil error for empty string, got opt=%q err=%v", opt, err)
	}
	if opt, err := ValidateOptionalText("Valid optional description", 4096); err != nil || opt != "Valid optional description" {
		t.Fatalf("expected valid text preserved, got opt=%q err=%v", opt, err)
	}
	longOpt := strings.Repeat("x", 4097)
	if _, err := ValidateOptionalText(longOpt, 4096); err != ErrPayloadTooLarge {
		t.Fatalf("expected ErrPayloadTooLarge for oversized optional text, got %v", err)
	}
	invalidUTF8 := "\xff\xfe\xfd"
	if _, err := ValidateOptionalText(invalidUTF8, 4096); err != ErrInvalidUTF8 {
		t.Fatalf("expected ErrInvalidUTF8 for invalid UTF8 optional text, got %v", err)
	}

	tok, err := GenerateSessionToken()
	if err != nil || len(tok) != 64 {
		t.Fatalf("expected 64-char hex token, got %q (err=%v)", tok, err)
	}
	if !ValidateSessionToken(tok, tok) {
		t.Fatalf("expected valid token comparison to succeed")
	}
	var mutated string
	if tok[63] == '0' {
		mutated = tok[:63] + "1"
	} else {
		mutated = tok[:63] + "0"
	}
	if ValidateSessionToken(tok, "") || ValidateSessionToken(tok, mutated) {
		t.Fatalf("expected invalid token comparison to fail")
	}
}

func TestRedactSecretsScrubsCredentialsAndPreservesSafeText(t *testing.T) {
	raw := "Config note with sk-proj-1234567890abcdefghijklmnop and ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456 plus safe text."
	scrubbed, count := RedactSecrets(raw)
	if count != 2 {
		t.Fatalf("expected 2 redacted secrets, got %d (%q)", count, scrubbed)
	}
	if strings.Contains(scrubbed, "sk-proj-") || strings.Contains(scrubbed, "ghp_") {
		t.Fatalf("expected secret patterns to be scrubbed, got %q", scrubbed)
	}
	if !strings.Contains(scrubbed, "[REDACTED_SECRET]") || !strings.Contains(scrubbed, "plus safe text.") {
		t.Fatalf("expected placeholder and safe text preserved, got %q", scrubbed)
	}
}

func TestSignAndVerifyPayload(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	data := []byte(`{"state":"abc123xyz","nonce":"nonce456","verifier":"pkce_verifier"}`)

	token := SignPayload(data, key)
	if !strings.Contains(token, ".") {
		t.Fatalf("expected token with separator, got %q", token)
	}

	decoded, err := VerifyPayload(token, key)
	if err != nil {
		t.Fatalf("verify payload failed: %v", err)
	}
	if string(decoded) != string(data) {
		t.Fatalf("expected %s, got %s", string(data), string(decoded))
	}

	// Tampered token test
	tampered := token + "tampered"
	if _, err := VerifyPayload(tampered, key); err != ErrInvalidSignature {
		t.Fatalf("expected ErrInvalidSignature for tampered token, got %v", err)
	}

	// Wrong key test
	wrongKey := []byte("99999999999999999999999999999999")
	if _, err := VerifyPayload(token, wrongKey); err != ErrInvalidSignature {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got %v", err)
	}
}
