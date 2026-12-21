package payment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/billing"
)

var (
	ErrPaymentAlreadySucceeded = errors.New("payment order has already succeeded")
	ErrProviderMismatch        = errors.New("provider mismatch for payment order")
)

// PaymentEngine orchestrates provider-independent payment lifecycles, immutable quotes, and ledgered wallet credits.
type PaymentEngine struct {
	repo            billing.Repository
	walletService   *billing.WalletService
	allowSimulation bool
	providers       map[string]PaymentProvider
	verifiers       map[string]WebhookVerifier
	mu              sync.RWMutex
}

// NewPaymentEngine constructs a PaymentEngine instance and registers simulated test schedules only when opted in.
func NewPaymentEngine(repo billing.Repository, walletService *billing.WalletService, allowSimulation bool) *PaymentEngine {
	pe := &PaymentEngine{
		repo:            repo,
		walletService:   walletService,
		allowSimulation: allowSimulation,
		providers:       make(map[string]PaymentProvider),
		verifiers:       make(map[string]WebhookVerifier),
	}

	pe.RegisterProvider(NewSimulatedProvider(allowSimulation))
	if walletService != nil && walletService.FeeEngine() != nil {
		_ = pe.LoadPersistedFeeRules(context.Background())
		if allowSimulation {
			_ = walletService.FeeEngine().RegisterSimulatedTestRule()
		}
	}

	return pe
}

// LoadPersistedFeeRules loads all valid persisted fee rules from the repository into FeeEngine,
// returning any storage or validation error instead of silently ignoring configuration failures.
func (pe *PaymentEngine) LoadPersistedFeeRules(ctx context.Context) error {
	if pe == nil || pe.repo == nil || pe.walletService == nil || pe.walletService.FeeEngine() == nil {
		return nil
	}
	persistedRules, err := pe.repo.ListFeeRules(ctx)
	if err != nil {
		return fmt.Errorf("load persisted fee rules: %w", err)
	}
	for _, rule := range persistedRules {
		if err := pe.walletService.FeeEngine().RegisterRule(rule); err != nil {
			return fmt.Errorf("invalid persisted fee rule %q: %w", rule.RuleVersion, err)
		}
	}
	return nil
}

// RegisterProvider registers a payment provider with the engine.
func (pe *PaymentEngine) RegisterProvider(p PaymentProvider) {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	pe.providers[strings.ToLower(p.Name())] = p
}

// RegisterWebhookVerifier registers a server-side webhook signature verifier for a provider adapter.
func (pe *PaymentEngine) RegisterWebhookVerifier(v WebhookVerifier) {
	if v == nil {
		return
	}
	pe.mu.Lock()
	defer pe.mu.Unlock()
	pe.verifiers[strings.ToLower(strings.TrimSpace(v.Name()))] = v
}

// HasAvailableLiveProvider reports whether a configured, non-simulated live payment provider is active.
func (pe *PaymentEngine) HasAvailableLiveProvider(expectedName string) bool {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	target := strings.ToLower(strings.TrimSpace(expectedName))
	if target != "" {
		if target == "simulated" {
			return false
		}
		p, ok := pe.providers[target]
		return ok && p.IsAvailable()
	}
	for name, p := range pe.providers {
		if name != "simulated" && p.IsAvailable() {
			return true
		}
	}
	return false
}

// VerifyAndProcessWebhook authenticates an incoming provider webhook cryptographically and settles it idempotently.
func (pe *PaymentEngine) VerifyAndProcessWebhook(ctx context.Context, providerName string, payload []byte, signature string) (*billing.Payment, *billing.WalletTransaction, error) {
	norm := strings.ToLower(strings.TrimSpace(providerName))
	if norm == "" || norm == "simulated" {
		return nil, nil, ErrProviderNotFound
	}
	pe.mu.RLock()
	verifier, ok := pe.verifiers[norm]
	pe.mu.RUnlock()
	if !ok || verifier == nil {
		return nil, nil, ErrGatewayUnconfigured
	}
	if !verifier.IsConfigured() {
		return nil, nil, ErrGatewayUnconfigured
	}
	ev, err := verifier.VerifyWebhook(payload, signature)
	if err != nil {
		return nil, nil, err
	}
	if ev == nil || strings.TrimSpace(ev.ProviderOrderID) == "" {
		return nil, nil, errors.New("verified webhook payload missing provider order id")
	}
	switch ev.Status {
	case billing.PaymentStatusCaptured, billing.PaymentStatusSucceeded:
		return pe.ProcessVerifiedPayment(ctx, norm, ev.ProviderOrderID, ev.ProviderPaymentID, ev.AmountMinor, ev.Currency, map[string]any{
			"webhookEvent": ev.Event,
		})
	case billing.PaymentStatusFailed:
		pay, fErr := pe.ProcessFailedPayment(ctx, norm, ev.ProviderOrderID, ev.ProviderPaymentID, ev.Event)
		return pay, nil, fErr
	default:
		pay, pErr := pe.repo.GetPaymentByOrderID(ctx, ev.ProviderOrderID)
		return pay, nil, pErr
	}
}

// GetProvider retrieves a registered provider by name.
func (pe *PaymentEngine) GetProvider(name string) (PaymentProvider, error) {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	p, ok := pe.providers[strings.ToLower(name)]
	if !ok {
		return nil, ErrProviderNotFound
	}
	return p, nil
}

// CreateQuote computes and persists an immutable CheckoutQuote using the authoritative FeeEngine.
func (pe *PaymentEngine) CreateQuote(ctx context.Context, req billing.QuoteRequest) (*billing.CheckoutQuote, error) {
	if strings.TrimSpace(req.UserID) == "" {
		return nil, errors.New("userID is required to create a checkout quote")
	}
	if pe.walletService == nil || pe.walletService.FeeEngine() == nil {
		return nil, errors.New("fee engine is not initialized")
	}

	if req.PackageID != "" && req.RequestedAmountPaise <= 0 {
		pkg, found := billing.GetPackageByID(req.PackageID)
		if !found {
			return nil, ErrInvalidPackage
		}
		req.RequestedAmountPaise = pkg.PriceMinor
	}
	if req.RequestedAmountPaise <= 0 {
		return nil, ErrInvalidPaymentAmount
	}

	if strings.TrimSpace(req.Provider) == "" {
		req.Provider = "simulated"
	}
	provName := strings.ToLower(strings.TrimSpace(req.Provider))

	now := time.Now().UTC()
	if req.FXSnapshot == nil && pe.walletService.Pricing() != nil {
		activeFX, fxErr := pe.walletService.Pricing().ActiveFXSnapshotAt(now)
		if fxErr != nil {
			if !errors.Is(fxErr, billing.ErrFXSnapshotRequired) {
				return nil, fxErr
			}
		} else {
			req.FXSnapshot = activeFX
		}
	}

	quote, err := pe.walletService.FeeEngine().CalculateQuote(req, now)
	if err != nil {
		return nil, err
	}

	// Enforce environment/provider availability honestly
	prov, pErr := pe.GetProvider(provName)
	if pErr != nil || !prov.IsAvailable() {
		quote.Available = false
		if provName == "simulated" && !pe.allowSimulation {
			quote.UnavailableReason = ErrSimulatedProviderDisabled.Error()
		} else {
			quote.UnavailableReason = "Selected payment provider is not configured or unavailable"
		}
	}

	if quote.FXSnapshot != nil {
		_ = pe.repo.SaveFXSnapshot(ctx, quote.FXSnapshot)
	}
	if err := pe.repo.SaveCheckoutQuote(ctx, quote); err != nil {
		return nil, err
	}
	return quote, nil
}

// CreatePaymentOrderFromQuote creates a payment order strictly bound to an immutable stored CheckoutQuote.
func (pe *PaymentEngine) CreatePaymentOrderFromQuote(ctx context.Context, userID, quoteID string) (*billing.Payment, *ProviderOrderResponse, *billing.CheckoutQuote, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, nil, nil, errors.New("userID is strictly required to create a payment order")
	}
	quote, err := pe.repo.GetCheckoutQuote(ctx, strings.TrimSpace(quoteID))
	if err != nil {
		return nil, nil, nil, err
	}
	if quote.UserID != userID {
		return nil, nil, nil, billing.ErrQuoteForbidden
	}
	if !quote.Available {
		if quote.Provider == "simulated" && !pe.allowSimulation {
			return nil, nil, nil, ErrSimulatedProviderDisabled
		}
		return nil, nil, nil, billing.ErrQuoteUnavailable
	}
	if quote.IsExpired(time.Now().UTC()) {
		return nil, nil, nil, billing.ErrQuoteExpired
	}
	if quote.ConsumedOrderID != "" {
		return nil, nil, nil, billing.ErrQuoteAlreadyConsumed
	}

	provider, err := pe.GetProvider(quote.Provider)
	if err != nil {
		return nil, nil, nil, err
	}
	if !provider.IsAvailable() {
		if provider.Name() == "simulated" && !pe.allowSimulation {
			return nil, nil, nil, ErrSimulatedProviderDisabled
		}
		return nil, nil, nil, ErrGatewayUnconfigured
	}

	internalID := generateID("pay")
	if err := pe.repo.ConsumeCheckoutQuote(ctx, quote.ID, internalID); err != nil {
		return nil, nil, nil, err
	}

	orderReq := ProviderOrderRequest{
		InternalOrderID: internalID,
		UserID:          userID,
		AmountMinor:     quote.TotalPayablePaise,
		Currency:        quote.Currency,
		Description:     fmt.Sprintf("Koda Pay AI funding ₹%s for %s", billing.FormatPaiseINR(quote.AIAllocationPaise), userID),
		Metadata: map[string]any{
			"quoteId":        quote.ID,
			"packageId":      quote.PackageID,
			"feeRuleVersion": quote.FeeRuleVersion,
		},
	}

	provResp, err := provider.CreateOrder(ctx, orderReq)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := billing.ValidateProviderOrderID(provResp.ProviderOrderID); err != nil {
		return nil, nil, nil, err
	}

	payment := billing.Payment{
		ID:                    internalID,
		UserID:                userID,
		QuoteID:               quote.ID,
		Gateway:               provider.Name(),
		PaymentMethod:         quote.PaymentMethod,
		FeeBearerMode:         string(quote.FeeBearerMode),
		ProviderOrderID:       provResp.ProviderOrderID,
		ProviderPaymentID:     "",
		AmountMinor:           quote.TotalPayablePaise,
		AIAllocationPaise:     quote.AIAllocationPaise,
		PGFeePaise:            quote.PGFeePaise,
		PGFeeTaxPaise:         quote.PGFeeTaxPaise,
		FXConversionCostPaise: quote.FXConversionCostPaise,
		KodaServiceFeePaise:   quote.KodaServiceFeePaise,
		AbsorbedFeePaise:      quote.AbsorbedFeePaise,
		Currency:              quote.Currency,
		CreditsGranted:        quote.AIAllocationMicroPaise,
		FeeRuleVersion:        quote.FeeRuleVersion,
		FXSnapshotID:          quote.FXSnapshotID,
		Status:                billing.PaymentStatusCreated,
		Metadata: map[string]any{
			"quoteId":        quote.ID,
			"packageId":      quote.PackageID,
			"provider":       provider.Name(),
			"feeRuleVersion": quote.FeeRuleVersion,
			"fxSnapshotId":   quote.FXSnapshotID,
			"isTestSchedule": quote.IsTestSchedule,
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}

	savedPayment, err := pe.repo.CreatePayment(ctx, payment)
	if err != nil {
		return nil, nil, nil, err
	}
	return savedPayment, provResp, quote, nil
}

// CreatePaymentOrder creates an immutable quote and initiates a payment order in one step.
func (pe *PaymentEngine) CreatePaymentOrder(ctx context.Context, userID, packageID string, customAmountMinor int64, currency, providerName string) (*billing.Payment, *ProviderOrderResponse, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, nil, errors.New("userID is strictly required to create a payment order")
	}

	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = billing.CurrencyINR
	}
	if curr != billing.CurrencyINR {
		return nil, nil, ErrInvalidCurrency
	}

	requestedPaise := customAmountMinor
	if packageID != "" {
		pkg, found := billing.GetPackageByID(packageID)
		if !found {
			return nil, nil, ErrInvalidPackage
		}
		requestedPaise = pkg.PriceMinor
	}
	if requestedPaise <= 0 {
		return nil, nil, ErrInvalidPaymentAmount
	}

	if providerName == "" {
		providerName = "simulated"
	}

	prov, err := pe.GetProvider(providerName)
	if err != nil {
		return nil, nil, err
	}
	if !prov.IsAvailable() {
		if prov.Name() == "simulated" && !pe.allowSimulation {
			return nil, nil, ErrSimulatedProviderDisabled
		}
		return nil, nil, ErrGatewayUnconfigured
	}

	quote, err := pe.CreateQuote(ctx, billing.QuoteRequest{
		UserID:               userID,
		Provider:             providerName,
		FeeBearerMode:        billing.FeeModeDeductedFromGross,
		RequestedAmountPaise: requestedPaise,
		PackageID:            packageID,
	})
	if err != nil {
		return nil, nil, err
	}
	if !quote.Available {
		return nil, nil, ErrGatewayUnconfigured
	}

	order, provResp, _, err := pe.CreatePaymentOrderFromQuote(ctx, userID, quote.ID)
	return order, provResp, err
}

// GetPaymentOrder retrieves an order and enforces ownership.
func (pe *PaymentEngine) GetPaymentOrder(ctx context.Context, userID, orderID string) (*billing.Payment, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, billing.ErrPaymentForbidden
	}

	order, err := pe.repo.GetPaymentByOrderID(ctx, orderID)
	if err != nil {
		return nil, err
	}

	if order.UserID != userID {
		return nil, billing.ErrPaymentForbidden
	}

	return order, nil
}

// ProcessVerifiedPayment verifies and transitions a payment order to SUCCEEDED, records ledger fees, and credits the wallet once.
func (pe *PaymentEngine) ProcessVerifiedPayment(ctx context.Context, providerName, orderID, paymentID string, amountMinor int64, currency string, metadata map[string]any) (*billing.Payment, *billing.WalletTransaction, error) {
	order, err := pe.repo.GetPaymentByOrderID(ctx, orderID)
	if err != nil {
		return nil, nil, err
	}

	if strings.ToLower(order.Gateway) != strings.ToLower(providerName) {
		return nil, nil, fmt.Errorf("%w: expected %s, got %s", ErrProviderMismatch, order.Gateway, providerName)
	}
	if order.AmountMinor != amountMinor {
		return nil, nil, fmt.Errorf("%w: order expects %d, received %d", ErrAmountMismatch, order.AmountMinor, amountMinor)
	}
	if strings.ToUpper(order.Currency) != strings.ToUpper(currency) {
		return nil, nil, fmt.Errorf("%w: order expects %s, received %s", ErrCurrencyMismatch, order.Currency, currency)
	}

	normStatus := billing.NormalizePaymentStatus(order.Status)
	if normStatus == billing.PaymentStatusFailed || normStatus == billing.PaymentStatusExpired || normStatus == billing.PaymentStatusRefunded {
		return nil, nil, billing.ErrInvalidPaymentTransition
	}

	claimedOrder, err := pe.repo.ClaimPaymentOrderForSettlement(ctx, order.ProviderOrderID, paymentID)
	if err != nil {
		return nil, nil, err
	}

	if billing.NormalizePaymentStatus(claimedOrder.Status) == billing.PaymentStatusSucceeded {
		if claimedOrder.ProviderPaymentID == paymentID {
			return claimedOrder, nil, nil
		}
		return nil, nil, billing.ErrDuplicatePayment
	}

	refID := fmt.Sprintf("%s:order:%s", providerName, claimedOrder.ID)
	desc := fmt.Sprintf("Top-up INR ₹%s (order %s)", billing.FormatMicroPaiseINR(claimedOrder.CreditsGranted), claimedOrder.ID)

	topUpMeta := make(map[string]any)
	for k, v := range metadata {
		topUpMeta[k] = v
	}
	topUpMeta["orderId"] = claimedOrder.ID
	topUpMeta["quoteId"] = claimedOrder.QuoteID
	topUpMeta["totalPayablePaise"] = claimedOrder.AmountMinor
	topUpMeta["aiAllocationPaise"] = claimedOrder.AIAllocationPaise
	topUpMeta["pgFeePaise"] = claimedOrder.PGFeePaise
	topUpMeta["pgFeeTaxPaise"] = claimedOrder.PGFeeTaxPaise
	topUpMeta["fxConversionCostPaise"] = claimedOrder.FXConversionCostPaise
	topUpMeta["kodaServiceFeePaise"] = claimedOrder.KodaServiceFeePaise
	topUpMeta["absorbedFeePaise"] = claimedOrder.AbsorbedFeePaise
	topUpMeta["feeRuleVersion"] = claimedOrder.FeeRuleVersion
	topUpMeta["fxSnapshotId"] = claimedOrder.FXSnapshotID

	topUpTx, err := pe.walletService.TopUp(ctx, claimedOrder.UserID, claimedOrder.CreditsGranted, refID, desc, topUpMeta)
	if err != nil {
		return nil, nil, err
	}
	if topUpTx.UserID != claimedOrder.UserID || topUpTx.Amount != claimedOrder.CreditsGranted {
		return nil, nil, fmt.Errorf("%w: wallet transaction mismatch", billing.ErrDuplicateReferenceConflict)
	}

	// Emit payment clearing & itemized fee assessment ledger entries idempotently
	now := time.Now().UTC()
	entries := []billing.LedgerEntry{
		{
			UserID:         claimedOrder.UserID,
			WalletID:       topUpTx.WalletID,
			PaymentID:      claimedOrder.ID,
			OrderID:        claimedOrder.ProviderOrderID,
			QuoteID:        claimedOrder.QuoteID,
			EventType:      billing.LedgerTopUpReceived,
			AccountBucket:  "PAYMENT_CLEARING",
			Amount:         claimedOrder.AmountMinor,
			Unit:           "PAISE",
			Currency:       billing.CurrencyINR,
			ReferenceID:    refID,
			IdempotencyKey: "topup_rx:" + claimedOrder.ID,
			FXSnapshotID:   claimedOrder.FXSnapshotID,
			CreatedAt:      now,
		},
	}
	appendFeeEntry := func(bucket string, paise int64) {
		if paise <= 0 {
			return
		}
		entries = append(entries, billing.LedgerEntry{
			UserID:         claimedOrder.UserID,
			PaymentID:      claimedOrder.ID,
			OrderID:        claimedOrder.ProviderOrderID,
			QuoteID:        claimedOrder.QuoteID,
			EventType:      billing.LedgerFeeAssessed,
			AccountBucket:  bucket,
			Amount:         paise,
			Unit:           "PAISE",
			Currency:       billing.CurrencyINR,
			ReferenceID:    refID,
			IdempotencyKey: fmt.Sprintf("fee:%s:%s", claimedOrder.ID, bucket),
			CreatedAt:      now,
		})
	}
	appendFeeEntry("PG_FEE_EXPENSE", claimedOrder.PGFeePaise)
	appendFeeEntry("PG_FEE_TAX", claimedOrder.PGFeeTaxPaise)
	appendFeeEntry("FX_CONVERSION_COST", claimedOrder.FXConversionCostPaise)
	appendFeeEntry("KODA_SERVICE_FEE_REVENUE", claimedOrder.KodaServiceFeePaise)
	appendFeeEntry("ABSORBED_FEE_EXPENSE", claimedOrder.AbsorbedFeePaise)
	_ = pe.repo.AppendLedgerEntries(ctx, entries)

	updatedOrder, err := pe.repo.UpdatePaymentStatus(ctx, claimedOrder.ProviderOrderID, paymentID, billing.PaymentStatusSucceeded, "")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to finalize payment order status to SUCCEEDED: %w", err)
	}

	return updatedOrder, topUpTx, nil
}

// ProcessFailedPayment records a failed payment attempt. Zero balance is credited.
func (pe *PaymentEngine) ProcessFailedPayment(ctx context.Context, providerName, orderID, paymentID, reason string) (*billing.Payment, error) {
	order, err := pe.repo.GetPaymentByOrderID(ctx, orderID)
	if err != nil {
		return nil, err
	}

	if strings.ToLower(order.Gateway) != strings.ToLower(providerName) {
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrProviderMismatch, order.Gateway, providerName)
	}

	normStatus := billing.NormalizePaymentStatus(order.Status)
	if normStatus == billing.PaymentStatusSucceeded {
		return nil, billing.ErrInvalidPaymentTransition
	}
	if normStatus == billing.PaymentStatusFailed {
		return order, nil
	}

	if !billing.IsValidPaymentTransition(order.Status, billing.PaymentStatusFailed) {
		return nil, billing.ErrInvalidPaymentTransition
	}

	updatedOrder, err := pe.repo.UpdatePaymentStatus(ctx, order.ProviderOrderID, paymentID, billing.PaymentStatusFailed, "")
	if err != nil {
		return nil, err
	}

	return updatedOrder, nil
}

// SimulatePaymentCompletion completes a simulated payment order in development or testing.
// Strictly rejected unless simulation is explicitly enabled and non-production.
func (pe *PaymentEngine) SimulatePaymentCompletion(ctx context.Context, userID, orderID string, success bool) (*billing.Payment, *billing.WalletTransaction, error) {
	if !pe.allowSimulation {
		return nil, nil, ErrSimulatedProviderDisabled
	}

	order, err := pe.GetPaymentOrder(ctx, userID, orderID)
	if err != nil {
		return nil, nil, err
	}

	if order.Gateway != "simulated" {
		return nil, nil, fmt.Errorf("order %s was created with gateway %s, cannot simulate", orderID, order.Gateway)
	}

	if success {
		simPayID := fmt.Sprintf("simulated:pay_%s", order.ID)
		return pe.ProcessVerifiedPayment(ctx, "simulated", order.ProviderOrderID, simPayID, order.AmountMinor, order.Currency, map[string]any{
			"simulated": true,
			"orderId":   order.ID,
		})
	}

	failedOrder, err := pe.ProcessFailedPayment(ctx, "simulated", order.ProviderOrderID, "", "simulated_decline")
	if err != nil {
		return nil, nil, err
	}
	return failedOrder, nil, nil
}

func generateID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}
