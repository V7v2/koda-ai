package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultResendEndpoint = "https://api.resend.com/emails"

// ResendEmailSender dispatches verification and password recovery emails via Resend.
// It fails closed with ErrEmailProviderUnconfigured unless an API key is configured,
// and never logs raw tokens.
type ResendEmailSender struct {
	apiKey     string
	fromAddr   string
	endpoint   string
	httpClient *http.Client
}

// NewResendEmailSender creates a ResendEmailSender. If fromAddr is empty, a default Koda sender is used.
func NewResendEmailSender(apiKey, fromAddr string) *ResendEmailSender {
	key := strings.TrimSpace(apiKey)
	from := strings.TrimSpace(fromAddr)
	if from == "" {
		from = "Koda <onboarding@kodadev.in>"
	}
	return &ResendEmailSender{
		apiKey:     key,
		fromAddr:   from,
		endpoint:   defaultResendEndpoint,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func (r *ResendEmailSender) ProviderName() string {
	if !r.IsConfigured() {
		return "unconfigured"
	}
	return "resend"
}

func (r *ResendEmailSender) IsConfigured() bool {
	return r != nil && strings.TrimSpace(r.apiKey) != ""
}

func (r *ResendEmailSender) SendVerificationEmail(ctx context.Context, toEmail, rawToken string) error {
	if !r.IsConfigured() {
		return ErrEmailProviderUnconfigured
	}
	safeToken := html.EscapeString(strings.TrimSpace(rawToken))
	subject := "Verify your Koda account email"
	body := fmt.Sprintf(`<div style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;max-width:480px;margin:0 auto;padding:24px;color:#111;">
  <h2 style="margin:0 0 8px;">Verify your email address</h2>
  <p style="color:#555;margin:0 0 16px;">Use this single-use verification token to verify your Koda account:</p>
  <div style="font-family:monospace;font-size:14px;word-break:break-all;padding:12px 14px;background:#f4f4f5;border-radius:8px;border:1px solid #e4e4e7;">%s</div>
  <p style="color:#777;font-size:12px;margin-top:16px;">This token expires in 24 hours and can only be used once.</p>
</div>`, safeToken)
	return r.send(ctx, toEmail, subject, body)
}

func (r *ResendEmailSender) SendPasswordResetEmail(ctx context.Context, toEmail, rawToken string) error {
	if !r.IsConfigured() {
		return ErrEmailProviderUnconfigured
	}
	safeToken := html.EscapeString(strings.TrimSpace(rawToken))
	subject := "Reset your Koda account password"
	body := fmt.Sprintf(`<div style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;max-width:480px;margin:0 auto;padding:24px;color:#111;">
  <h2 style="margin:0 0 8px;">Password reset request</h2>
  <p style="color:#555;margin:0 0 16px;">Use this single-use reset token to set a new password for your Koda account:</p>
  <div style="font-family:monospace;font-size:14px;word-break:break-all;padding:12px 14px;background:#f4f4f5;border-radius:8px;border:1px solid #e4e4e7;">%s</div>
  <p style="color:#777;font-size:12px;margin-top:16px;">This token expires in 30 minutes and revokes all active sessions once used. If you did not request this, you can safely ignore this email.</p>
</div>`, safeToken)
	return r.send(ctx, toEmail, subject, body)
}

func (r *ResendEmailSender) send(ctx context.Context, toEmail, subject, htmlBody string) error {
	payload := map[string]any{
		"from":    r.fromAddr,
		"to":      []string{strings.TrimSpace(toEmail)},
		"subject": subject,
		"html":    htmlBody,
	}
	buf, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal email request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("build email request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send email: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("email provider returned status %d", resp.StatusCode)
	}
	return nil
}
