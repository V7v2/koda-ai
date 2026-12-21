package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/payment"
)

type CreateCheckoutQuoteRequest struct {
	PackageID            string `json:"packageId,omitempty"`
	RequestedAmountPaise int64  `json:"requestedAmountPaise,omitempty"`
	AmountMinor          int64  `json:"amountMinor,omitempty"`
	AmountInr            int64  `json:"amountInr,omitempty"`
	Provider             string `json:"provider,omitempty"`
	PaymentMethod        string `json:"paymentMethod,omitempty"`
	FeeBearerMode        string `json:"feeBearerMode,omitempty"`
}

type CreatePaymentOrderRequest struct {
	QuoteID       string `json:"quoteId,omitempty"`
	PackageID     string `json:"packageId,omitempty"`
	AmountMinor   int64  `json:"amountMinor,omitempty"`
	Currency      string `json:"currency,omitempty"`
	Provider      string `json:"provider,omitempty"`
	PaymentMethod string `json:"paymentMethod,omitempty"`
	FeeBearerMode string `json:"feeBearerMode,omitempty"`
}

type SimulatePaymentRequest struct {
	OrderID string `json:"orderId"`
	Status  string `json:"status"` // "success" or "failed"
}

func formatQuotePayload(q *billing.CheckoutQuote, walletSvc *billing.WalletService) map[string]any {
	totalFeesPaise := q.PGFeePaise + q.PGFeeTaxPaise + q.FXConversionCostPaise + q.KodaServiceFeePaise
	return map[string]any{
		"quoteId":               q.ID,
		"userId":                q.UserID,
		"provider":              q.Provider,
		"paymentMethod":         q.PaymentMethod,
		"feeBearerMode":         q.FeeBearerMode,
		"packageId":             q.PackageID,
		"requestedAmountPaise":  q.RequestedAmountPaise,
		"aiAllocationPaise":     q.AIAllocationPaise,
		"aiAllocationMicroPaise": q.AIAllocationMicroPaise,
		"aiAllocationInr":       billing.FormatPaiseINR(q.AIAllocationPaise),
		"pgFeePaise":            q.PGFeePaise,
		"pgFeeInr":              billing.FormatPaiseINR(q.PGFeePaise),
		"pgFeeTaxPaise":         q.PGFeeTaxPaise,
		"pgFeeTaxInr":           billing.FormatPaiseINR(q.PGFeeTaxPaise),
		"fxConversionCostPaise": q.FXConversionCostPaise,
		"fxConversionCostInr":   billing.FormatPaiseINR(q.FXConversionCostPaise),
		"kodaServiceFeePaise":   q.KodaServiceFeePaise,
		"kodaServiceFeeInr":     billing.FormatPaiseINR(q.KodaServiceFeePaise),
		"absorbedFeePaise":      q.AbsorbedFeePaise,
		"absorbedFeeInr":        billing.FormatPaiseINR(q.AbsorbedFeePaise),
		"totalCustomerFeesPaise": totalFeesPaise,
		"totalCustomerFeesInr":   billing.FormatPaiseINR(totalFeesPaise),
		"totalPayablePaise":     q.TotalPayablePaise,
		"totalPayableInr":       billing.FormatPaiseINR(q.TotalPayablePaise),
		"currency":              q.Currency,
		"feeRuleVersion":        q.FeeRuleVersion,
		"fxSnapshotId":          q.FXSnapshotID,
		"fxSnapshot":            q.FXSnapshot,
		"calculationVersion":    q.CalculationVersion,
		"disclosedLabel":        q.DisclosedLabel,
		"isTestSchedule":        q.IsTestSchedule,
		"available":             q.Available,
		"unavailableReason":     q.UnavailableReason,
		"consumedOrderId":       q.ConsumedOrderID,
		"createdAt":             q.CreatedAt,
		"expiresAt":             q.ExpiresAt,
		// Legacy structured fields mapped directly to authoritative integers (no duplicate float formulas)
		"grossAmountPaise": q.TotalPayablePaise,
		"grossAmountInr":   billing.FormatPaiseINR(q.TotalPayablePaise),
		"breakdown": map[string]any{
			"aiAllocationPaise":     q.AIAllocationPaise,
			"aiAllocationMicroPaise": q.AIAllocationMicroPaise,
			"aiAllocationInr":       billing.FormatPaiseINR(q.AIAllocationPaise),
			"pgFeePaise":            q.PGFeePaise,
			"pgFeeTaxPaise":         q.PGFeeTaxPaise,
			"fxConversionCostPaise": q.FXConversionCostPaise,
			"kodaServiceFeePaise":   q.KodaServiceFeePaise,
			"absorbedFeePaise":      q.AbsorbedFeePaise,
			"totalPayablePaise":     q.TotalPayablePaise,
			"totalPayableInr":       billing.FormatPaiseINR(q.TotalPayablePaise),
			"totalMicroPaise":       q.AIAllocationMicroPaise,
		},
		"packages": billing.PredefinedPackages(),
	}
}

func (s *Server) handleCreateCheckoutQuote(w http.ResponseWriter, r *http.Request) {
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}

	var req CreateCheckoutQuoteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Malformed JSON request body")
		return
	}

	paise := req.RequestedAmountPaise
	if paise <= 0 {
		paise = req.AmountMinor
	}
	if paise <= 0 && req.AmountInr > 0 {
		paise = req.AmountInr * billing.PaisePerINR
	}

	mode, err := billing.ParseFeeBearerMode(req.FeeBearerMode)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FEE_MODE", err.Error())
		return
	}

	quote, err := s.paymentEngine.CreateQuote(r.Context(), billing.QuoteRequest{
		UserID:               userID,
		Provider:             req.Provider,
		PaymentMethod:        req.PaymentMethod,
		FeeBearerMode:        mode,
		RequestedAmountPaise: paise,
		PackageID:            strings.TrimSpace(req.PackageID),
	})
	if err != nil {
		if errors.Is(err, payment.ErrInvalidPackage) || errors.Is(err, payment.ErrInvalidPaymentAmount) || errors.Is(err, billing.ErrFeesExceedTopUpAmount) {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "QUOTE_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, formatQuotePayload(quote, s.walletService))
}

func (s *Server) handleGetCheckoutQuote(w http.ResponseWriter, r *http.Request) {
	if s.billingRepo == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Billing repository is not initialized")
		return
	}
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	quoteID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v1/payments/quotes/"))
	if quoteID == "" {
		writeError(w, http.StatusBadRequest, "MISSING_QUOTE_ID", "Quote ID is required")
		return
	}
	quote, err := s.billingRepo.GetCheckoutQuote(r.Context(), quoteID)
	if err != nil {
		if errors.Is(err, billing.ErrQuoteNotFound) {
			writeError(w, http.StatusNotFound, "QUOTE_NOT_FOUND", "Checkout quote not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "QUOTE_ERROR", err.Error())
		return
	}
	if quote.UserID != userID {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this checkout quote")
		return
	}
	writeJSON(w, http.StatusOK, formatQuotePayload(quote, s.walletService))
}

func (s *Server) handleCreatePaymentOrder(w http.ResponseWriter, r *http.Request) {
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to create payment orders")
		return
	}

	var req CreatePaymentOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Malformed JSON request body")
		return
	}

	var order *billing.Payment
	var provResp *payment.ProviderOrderResponse
	var boundQuote *billing.CheckoutQuote

	if strings.TrimSpace(req.QuoteID) != "" {
		order, provResp, boundQuote, err = s.paymentEngine.CreatePaymentOrderFromQuote(r.Context(), userID, req.QuoteID)
	} else {
		order, provResp, err = s.paymentEngine.CreatePaymentOrder(r.Context(), userID, req.PackageID, req.AmountMinor, req.Currency, req.Provider)
	}
	if err != nil {
		if errors.Is(err, billing.ErrQuoteNotFound) {
			writeError(w, http.StatusNotFound, "QUOTE_NOT_FOUND", err.Error())
			return
		}
		if errors.Is(err, billing.ErrQuoteForbidden) {
			writeError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
			return
		}
		if errors.Is(err, billing.ErrQuoteExpired) {
			writeError(w, http.StatusConflict, "QUOTE_EXPIRED", err.Error())
			return
		}
		if errors.Is(err, billing.ErrQuoteAlreadyConsumed) {
			writeError(w, http.StatusConflict, "QUOTE_ALREADY_CONSUMED", err.Error())
			return
		}
		if errors.Is(err, payment.ErrInvalidPackage) || errors.Is(err, payment.ErrInvalidPaymentAmount) || errors.Is(err, payment.ErrInvalidCurrency) || errors.Is(err, billing.ErrFeesExceedTopUpAmount) {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", err.Error())
			return
		}
		if errors.Is(err, payment.ErrSimulatedProviderDisabled) {
			writeError(w, http.StatusForbidden, "SIMULATION_DISABLED", err.Error())
			return
		}
		if errors.Is(err, payment.ErrProviderNotFound) || errors.Is(err, payment.ErrGatewayUnconfigured) || errors.Is(err, billing.ErrQuoteUnavailable) {
			writeError(w, http.StatusBadGateway, "PROVIDER_UNAVAILABLE", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "PAYMENT_ORDER_ERROR", fmt.Sprintf("Failed to create payment order: %v", err))
		return
	}

	resp := map[string]any{
		"order":    order,
		"checkout": provResp,
	}
	if boundQuote != nil {
		resp["quote"] = formatQuotePayload(boundQuote, s.walletService)
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleGetPaymentOrder(w http.ResponseWriter, r *http.Request) {
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to view payment orders")
		return
	}

	p := strings.TrimPrefix(r.URL.Path, "/api/v1/payments/orders/")
	orderID := strings.TrimSpace(p)
	if orderID == "" {
		writeError(w, http.StatusBadRequest, "MISSING_ORDER_ID", "Payment order ID is required")
		return
	}

	order, err := s.paymentEngine.GetPaymentOrder(r.Context(), userID, orderID)
	if err != nil {
		if errors.Is(err, billing.ErrPaymentNotFound) {
			writeError(w, http.StatusNotFound, "ORDER_NOT_FOUND", "Payment order not found")
			return
		}
		if errors.Is(err, billing.ErrAmbiguousPaymentOrder) {
			writeError(w, http.StatusConflict, "AMBIGUOUS_ORDER", err.Error())
			return
		}
		if errors.Is(err, billing.ErrPaymentForbidden) {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this payment order")
			return
		}
		writeError(w, http.StatusInternalServerError, "PAYMENT_QUERY_ERROR", fmt.Sprintf("Failed to retrieve order: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"order": order,
	})
}

func (s *Server) handleSimulatePaymentComplete(w http.ResponseWriter, r *http.Request) {
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}

	if !s.cfg.AllowSimulatedPayments() {
		writeError(w, http.StatusForbidden, "SIMULATION_DISABLED", "Simulated payments are disabled (requires explicit opt-in and non-production environment)")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to complete payments")
		return
	}

	var req SimulatePaymentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Malformed JSON request body")
		return
	}

	if strings.TrimSpace(req.OrderID) == "" {
		writeError(w, http.StatusBadRequest, "MISSING_ORDER_ID", "orderId is required")
		return
	}

	isSuccess := strings.ToLower(strings.TrimSpace(req.Status)) != "failed"

	order, tx, err := s.paymentEngine.SimulatePaymentCompletion(r.Context(), userID, req.OrderID, isSuccess)
	if err != nil {
		if errors.Is(err, billing.ErrPaymentNotFound) {
			writeError(w, http.StatusNotFound, "ORDER_NOT_FOUND", "Payment order not found")
			return
		}
		if errors.Is(err, billing.ErrAmbiguousPaymentOrder) {
			writeError(w, http.StatusConflict, "AMBIGUOUS_ORDER", err.Error())
			return
		}
		if errors.Is(err, billing.ErrPaymentForbidden) {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this payment order")
			return
		}
		if errors.Is(err, billing.ErrDuplicatePayment) {
			writeError(w, http.StatusConflict, "DUPLICATE_PAYMENT", "Payment order was already processed with conflicting details")
			return
		}
		if errors.Is(err, billing.ErrInvalidPaymentTransition) {
			writeError(w, http.StatusConflict, "INVALID_STATE", "Payment order cannot transition to the requested state")
			return
		}
		writeError(w, http.StatusInternalServerError, "SIMULATION_ERROR", fmt.Sprintf("Simulation failed: %v", err))
		return
	}

	var walletPayload map[string]any
	if s.walletService != nil {
		wObj, err := s.walletService.GetWallet(r.Context(), userID)
		if err == nil && wObj != nil {
			walletPayload = walletToJSON(*wObj)
		}
	}

	var availBal int64
	if walletPayload != nil {
		availBal, _ = walletPayload["availableBalance"].(int64)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":            order,
		"transaction":      tx,
		"wallet":           walletPayload,
		"availableBalance": availBal,
	})
}

func (s *Server) handlePaymentWebhook(w http.ResponseWriter, r *http.Request) {
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}
	providerName := strings.TrimSpace(r.PathValue("provider"))
	if providerName == "" {
		providerName = strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v1/payments/webhooks/"))
	}
	if providerName == "" || strings.EqualFold(providerName, "simulated") {
		writeError(w, http.StatusBadRequest, "INVALID_PROVIDER", "Valid payment provider name is required")
		return
	}

	payload, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_WEBHOOK_BODY", "Failed to read webhook body")
		return
	}

	signature := strings.TrimSpace(r.Header.Get("X-Koda-Webhook-Signature"))
	if signature == "" {
		signature = strings.TrimSpace(r.Header.Get("X-Webhook-Signature"))
	}
	if signature == "" {
		signature = strings.TrimSpace(r.Header.Get("X-Razorpay-Signature"))
	}
	if signature == "" {
		signature = strings.TrimSpace(r.Header.Get("Stripe-Signature"))
	}

	pay, tx, err := s.paymentEngine.VerifyAndProcessWebhook(r.Context(), providerName, payload, signature)
	if err != nil {
		if errors.Is(err, payment.ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "INVALID_WEBHOOK_SIGNATURE", "Webhook signature verification failed")
			return
		}
		if errors.Is(err, payment.ErrProviderNotFound) || errors.Is(err, payment.ErrGatewayUnconfigured) {
			writeError(w, http.StatusBadGateway, "PROVIDER_UNAVAILABLE", err.Error())
			return
		}
		if errors.Is(err, billing.ErrDuplicatePayment) || errors.Is(err, billing.ErrInvalidPaymentTransition) || errors.Is(err, billing.ErrDuplicateReferenceConflict) {
			writeError(w, http.StatusConflict, "WEBHOOK_CONFLICT", err.Error())
			return
		}
		if errors.Is(err, billing.ErrPaymentNotFound) {
			writeError(w, http.StatusNotFound, "ORDER_NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "WEBHOOK_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"verified":    true,
		"provider":    strings.ToLower(providerName),
		"order":       pay,
		"transaction": tx,
	})
}
