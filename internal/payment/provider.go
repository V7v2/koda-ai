package payment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

var (
	ErrProviderNotFound                      = errors.New("payment provider not found or unsupported")
	ErrLivePaymentsUnconfigured              = errors.New("live payments are enabled without a configured live payment provider adapter")
	ErrSimulatedProviderDisabled             = errors.New("simulated payment provider is disabled (requires explicit opt-in and non-production environment)")
	ErrSimulatedProviderDisabledInProduction = ErrSimulatedProviderDisabled
	ErrInvalidPaymentAmount                  = errors.New("payment amount must be positive integer paise")
	ErrInvalidCurrency                       = errors.New("unsupported currency: only INR is currently supported")
	ErrOrderExpired                          = errors.New("payment order has expired")
)

// WebhookVerifier defines a provider-neutral adapter interface for authenticating gateway webhooks server-side.
type WebhookVerifier interface {
	Name() string
	IsConfigured() bool
	VerifyWebhook(payload []byte, signature string) (*WebhookEvent, error)
}

// ProviderOrderRequest is sent to a PaymentProvider to initiate a checkout order.
type ProviderOrderRequest struct {
	InternalOrderID string
	UserID          string
	AmountMinor     int64  // in paise (e.g. 49900 = ₹499.00)
	Currency        string // "INR"
	Description     string
	Metadata        map[string]any
}

// ProviderOrderResponse returned by a PaymentProvider after order initiation.
type ProviderOrderResponse struct {
	ProviderName    string         `json:"providerName"`
	ProviderOrderID string         `json:"providerOrderId"`
	AmountMinor     int64          `json:"amountMinor"`
	Currency        string         `json:"currency"`
	ClientPayload   map[string]any `json:"clientPayload"`
	ExpiresAt       time.Time      `json:"expiresAt"`
}

// PaymentProvider defines the pluggable interface for payment processors.
type PaymentProvider interface {
	Name() string
	IsAvailable() bool
	CreateOrder(ctx context.Context, req ProviderOrderRequest) (*ProviderOrderResponse, error)
}

// SimulatedProvider is an in-memory/test payment provider.
// It is strictly disabled unless explicitly enabled and non-production.
type SimulatedProvider struct {
	allowSimulation bool
}

// NewSimulatedProvider constructs a SimulatedProvider.
func NewSimulatedProvider(allowSimulation bool) *SimulatedProvider {
	return &SimulatedProvider{allowSimulation: allowSimulation}
}

// Name returns the provider identifier.
func (s *SimulatedProvider) Name() string {
	return "simulated"
}

// IsAvailable returns whether the simulated provider can be used.
func (s *SimulatedProvider) IsAvailable() bool {
	return s.allowSimulation
}

// CreateOrder initiates a simulated checkout order.
func (s *SimulatedProvider) CreateOrder(ctx context.Context, req ProviderOrderRequest) (*ProviderOrderResponse, error) {
	if !s.allowSimulation {
		return nil, ErrSimulatedProviderDisabled
	}
	if req.AmountMinor <= 0 {
		return nil, ErrInvalidPaymentAmount
	}

	b := make([]byte, 8)
	_, _ = rand.Read(b)
	providerOrderID := fmt.Sprintf("simulated:ord_%s", hex.EncodeToString(b))

	return &ProviderOrderResponse{
		ProviderName:    "simulated",
		ProviderOrderID: providerOrderID,
		AmountMinor:     req.AmountMinor,
		Currency:        req.Currency,
		ClientPayload: map[string]any{
			"provider":        "simulated",
			"providerOrderId": providerOrderID,
			"instructions":    "Test/dev mode only. Invoke POST /api/v1/payments/simulate/complete to simulate payment completion.",
		},
		ExpiresAt: time.Now().UTC().Add(30 * time.Minute),
	}, nil
}
