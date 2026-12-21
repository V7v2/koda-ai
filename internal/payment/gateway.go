package payment

import (
	"context"
	"errors"

	"kodadev.in/koda/internal/billing"
)

var (
	ErrGatewayUnconfigured = errors.New("payment gateway is unconfigured")
	ErrInvalidPackage      = errors.New("invalid or unknown credit package selected")
	ErrInvalidSignature    = errors.New("cryptographic webhook signature mismatch")
	ErrAmountMismatch      = errors.New("payment amount does not match order record")
	ErrCurrencyMismatch    = errors.New("payment currency does not match order record")
)

// OrderRequest parameters for creating a new checkout session.
type OrderRequest struct {
	UserID  string
	Package billing.CreditPackage
	Receipt string
}

// OrderResponse returned to frontend checkout client.
type OrderResponse struct {
	OrderID        string `json:"orderId"`
	AmountMinor    int64  `json:"amountMinor"`
	Currency       string `json:"currency"`
	KeyID          string `json:"keyId"`
	Gateway        string `json:"gateway"`
	PackageID      string `json:"packageId"`
	CreditsGranted int64  `json:"creditsGranted"`
	IsSandbox      bool   `json:"isSandbox"`
	StatusNote     string `json:"statusNote,omitempty"`
}

// WebhookEvent parsed from incoming gateway HTTP webhooks.
type WebhookEvent struct {
	Event             string                `json:"event"`
	ProviderOrderID   string                `json:"orderId"`
	ProviderPaymentID string                `json:"paymentId"`
	AmountMinor       int64                 `json:"amountMinor"`
	Currency          string                `json:"currency"`
	Status            billing.PaymentStatus `json:"status"`
	RawPayload        []byte                `json:"-"`
}

// Gateway defines the interface for payment processors (Razorpay, Stripe, etc.).
type Gateway interface {
	Name() string
	IsConfigured() bool
	IsSandbox() bool
	CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error)
	VerifyWebhook(payload []byte, signature string) (*WebhookEvent, error)
	VerifyPaymentSignature(orderID, paymentID, signature string) bool
}
