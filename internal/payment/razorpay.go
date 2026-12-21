package payment

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"kodadev.in/koda/internal/billing"
)

// RazorpayGateway handles order creation, checkout verification, and webhook signature validation.
type RazorpayGateway struct {
	keyID         string
	keySecret     string
	webhookSecret string
	client        *http.Client
	baseURL       string
}

// NewRazorpayGateway constructs a Razorpay gateway handler.
func NewRazorpayGateway(keyID, keySecret, webhookSecret string, client *http.Client) *RazorpayGateway {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &RazorpayGateway{
		keyID:         strings.TrimSpace(keyID),
		keySecret:     strings.TrimSpace(keySecret),
		webhookSecret: strings.TrimSpace(webhookSecret),
		client:        client,
		baseURL:       "https://api.razorpay.com/v1",
	}
}

func (r *RazorpayGateway) Name() string {
	return "razorpay"
}

func (r *RazorpayGateway) IsConfigured() bool {
	return r.keyID != "" && r.keySecret != ""
}

func (r *RazorpayGateway) IsSandbox() bool {
	return !r.IsConfigured()
}

// CreateOrder generates an order with Razorpay or creates a sandbox order if keys are unconfigured.
func (r *RazorpayGateway) CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error) {
	totalCredits := req.Package.Credits + req.Package.BonusCredits

	// Sandbox Mode if live merchant credentials are not configured
	if !r.IsConfigured() {
		rnd := make([]byte, 8)
		_, _ = rand.Read(rnd)
		orderID := fmt.Sprintf("order_test_%s", hex.EncodeToString(rnd))

		return &OrderResponse{
			OrderID:        orderID,
			AmountMinor:    req.Package.PriceMinor,
			Currency:       req.Package.Currency,
			KeyID:          "rzp_test_sandbox_unconfigured",
			Gateway:        r.Name(),
			PackageID:      req.Package.ID,
			CreditsGranted: totalCredits,
			IsSandbox:      true,
			StatusNote:     "Sandbox Simulation: Live Razorpay merchant keys unconfigured. Use test webhook or simulated checkout.",
		}, nil
	}

	// Live Gateway Request
	orderPayload := map[string]any{
		"amount":   req.Package.PriceMinor,
		"currency": req.Package.Currency,
		"receipt":  req.Receipt,
		"notes": map[string]any{
			"userId":         req.UserID,
			"packageId":      req.Package.ID,
			"creditsGranted": totalCredits,
		},
	}

	rawBody, err := json.Marshal(orderPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal razorpay order request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/orders", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	httpReq.SetBasicAuth(r.keyID, r.keySecret)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := r.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("execute razorpay order http request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("razorpay order creation HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var apiResp struct {
		ID     string `json:"id"`
		Amount int64  `json:"amount"`
		Curr   string `json:"currency"`
	}
	if err := json.Unmarshal(bodyBytes, &apiResp); err != nil {
		return nil, fmt.Errorf("parse razorpay order response: %w", err)
	}

	return &OrderResponse{
		OrderID:        apiResp.ID,
		AmountMinor:    apiResp.Amount,
		Currency:       apiResp.Curr,
		KeyID:          r.keyID,
		Gateway:        r.Name(),
		PackageID:      req.Package.ID,
		CreditsGranted: totalCredits,
		IsSandbox:      false,
	}, nil
}

// ComputeWebhookSignature calculates the expected HMAC-SHA256 hex string for a given payload and secret.
func ComputeWebhookSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhook validates the incoming webhook body against the X-Razorpay-Signature header.
// It uses constant-time comparison to protect against timing attacks.
func (r *RazorpayGateway) VerifyWebhook(payload []byte, signature string) (*WebhookEvent, error) {
	cleanSig := strings.TrimSpace(signature)
	if cleanSig == "" {
		return nil, ErrInvalidSignature
	}

	secret := r.webhookSecret
	if secret == "" {
		return nil, ErrGatewayUnconfigured
	}

	expectedSig := ComputeWebhookSignature(payload, secret)
	if !hmac.Equal([]byte(expectedSig), []byte(cleanSig)) {
		return nil, ErrInvalidSignature
	}

	var rawMap struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity struct {
					ID          string `json:"id"`
					OrderID     string `json:"order_id"`
					Amount      int64  `json:"amount"`
					Currency    string `json:"currency"`
					Status      string `json:"status"` // captured, failed, refunded
					Description string `json:"description"`
				} `json:"entity"`
			} `json:"payment"`
			Order struct {
				Entity struct {
					ID     string `json:"id"`
					Amount int64  `json:"amount"`
					Status string `json:"status"` // paid
				} `json:"entity"`
			} `json:"order"`
		} `json:"payload"`
	}

	if err := json.Unmarshal(payload, &rawMap); err != nil {
		return nil, fmt.Errorf("decode razorpay webhook json: %w", err)
	}

	paymentEntity := rawMap.Payload.Payment.Entity
	orderID := paymentEntity.OrderID
	if orderID == "" {
		orderID = rawMap.Payload.Order.Entity.ID
	}

	var status billing.PaymentStatus
	switch rawMap.Event {
	case "payment.captured", "order.paid":
		status = billing.PaymentStatusCaptured
	case "payment.failed":
		status = billing.PaymentStatusFailed
	case "refund.processed":
		status = billing.PaymentStatusRefunded
	default:
		if paymentEntity.Status == "captured" {
			status = billing.PaymentStatusCaptured
		} else {
			status = billing.PaymentStatusCreated
		}
	}

	return &WebhookEvent{
		Event:             rawMap.Event,
		ProviderOrderID:   orderID,
		ProviderPaymentID: paymentEntity.ID,
		AmountMinor:       paymentEntity.Amount,
		Currency:          paymentEntity.Currency,
		Status:            status,
		RawPayload:        payload,
	}, nil
}

// VerifyPaymentSignature validates client-side Razorpay checkout callback signatures:
// HMAC_SHA256(order_id + "|" + payment_id, key_secret) == signature
func (r *RazorpayGateway) VerifyPaymentSignature(orderID, paymentID, signature string) bool {
	if strings.TrimSpace(orderID) == "" || strings.TrimSpace(paymentID) == "" || strings.TrimSpace(signature) == "" {
		return false
	}

	secret := r.keySecret
	if secret == "" {
		return false
	}

	data := orderID + "|" + paymentID
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(data))
	expected := hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expected), []byte(signature))
}
