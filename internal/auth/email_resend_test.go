package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResendEmailSender_FailsClosedWhenUnconfigured(t *testing.T) {
	sender := NewResendEmailSender("", "")
	if sender.IsConfigured() {
		t.Fatalf("expected unconfigured sender when apiKey is empty")
	}
	if sender.ProviderName() != "unconfigured" {
		t.Fatalf("expected ProviderName()=unconfigured, got %q", sender.ProviderName())
	}

	ctx := context.Background()
	if err := sender.SendVerificationEmail(ctx, "user@example.com", "secret-verify-tok"); !errors.Is(err, ErrEmailProviderUnconfigured) {
		t.Fatalf("SendVerificationEmail expected ErrEmailProviderUnconfigured, got %v", err)
	}
	if err := sender.SendPasswordResetEmail(ctx, "user@example.com", "secret-reset-tok"); !errors.Is(err, ErrEmailProviderUnconfigured) {
		t.Fatalf("SendPasswordResetEmail expected ErrEmailProviderUnconfigured, got %v", err)
	}
}

func TestResendEmailSender_SendsPayloadsAndNeverLeaksTokensOnError(t *testing.T) {
	type capturedReq struct {
		AuthHeader string
		From       string   `json:"from"`
		To         []string `json:"to"`
		Subject    string   `json:"subject"`
		HTML       string   `json:"html"`
	}
	var captured []capturedReq
	var returnErr bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if returnErr {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream timeout"}`))
			return
		}
		var body struct {
			From    string   `json:"from"`
			To      []string `json:"to"`
			Subject string   `json:"subject"`
			HTML    string   `json:"html"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		captured = append(captured, capturedReq{
			AuthHeader: r.Header.Get("Authorization"),
			From:       body.From,
			To:         body.To,
			Subject:    body.Subject,
			HTML:       body.HTML,
		})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"email_123"}`))
	}))
	defer srv.Close()

	sender := NewResendEmailSender("re_test_key_123", "Koda Security <security@kodadev.in>")
	sender.endpoint = srv.URL

	if !sender.IsConfigured() {
		t.Fatalf("expected IsConfigured() == true")
	}
	if sender.ProviderName() != "resend" {
		t.Fatalf("expected ProviderName() == resend, got %q", sender.ProviderName())
	}

	ctx := context.Background()
	if err := sender.SendVerificationEmail(ctx, "alice@example.com", "verify_tok_<abc>"); err != nil {
		t.Fatalf("SendVerificationEmail: %v", err)
	}
	if err := sender.SendPasswordResetEmail(ctx, "alice@example.com", "reset_tok_xyz"); err != nil {
		t.Fatalf("SendPasswordResetEmail: %v", err)
	}

	if len(captured) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(captured))
	}
	if captured[0].AuthHeader != "Bearer re_test_key_123" {
		t.Fatalf("unexpected Authorization header: %q", captured[0].AuthHeader)
	}
	if captured[0].From != "Koda Security <security@kodadev.in>" {
		t.Fatalf("unexpected From address: %q", captured[0].From)
	}
	if len(captured[0].To) != 1 || captured[0].To[0] != "alice@example.com" {
		t.Fatalf("unexpected To recipients: %v", captured[0].To)
	}
	if !strings.Contains(captured[0].HTML, "verify_tok_&lt;abc&gt;") {
		t.Fatalf("expected HTML-escaped verification token in body, got %q", captured[0].HTML)
	}
	if !strings.Contains(captured[1].HTML, "reset_tok_xyz") {
		t.Fatalf("expected reset token in body, got %q", captured[1].HTML)
	}

	returnErr = true
	err := sender.SendVerificationEmail(ctx, "alice@example.com", "super_sensitive_raw_token")
	if err == nil {
		t.Fatalf("expected error on upstream 502")
	}
	if strings.Contains(err.Error(), "super_sensitive_raw_token") || strings.Contains(err.Error(), "re_test_key_123") {
		t.Fatalf("error leaked sensitive token or API key: %v", err)
	}
}
