package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/security"
)

func parseINRStringToPaise(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, billing.ErrInvalidAmount
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, billing.ErrInvalidAmount
	}
	rupeesStr := parts[0]
	if rupeesStr == "" {
		rupeesStr = "0"
	}
	rupees, err := strconv.ParseInt(rupeesStr, 10, 64)
	if err != nil || rupees < 0 {
		return 0, billing.ErrInvalidAmount
	}
	var paisePart int64
	if len(parts) == 2 && parts[1] != "" {
		frac := parts[1]
		if len(frac) > 2 {
			return 0, errors.New("amountInr cannot exceed 2 decimal places (paise precision)")
		}
		if len(frac) == 1 {
			frac += "0"
		}
		paisePart, err = strconv.ParseInt(frac, 10, 64)
		if err != nil || paisePart < 0 {
			return 0, billing.ErrInvalidAmount
		}
	}
	total, err := billing.SafeMulInt64(rupees, billing.PaisePerINR)
	if err != nil {
		return 0, err
	}
	return billing.SafeAddInt64(total, paisePart)
}

type TopUpRequest struct {
	UserID           string         `json:"userId,omitempty"`
	Amount           int64          `json:"amount"`
	Currency         string         `json:"currency"`
	PaymentReference string         `json:"paymentReference"`
	Description      string         `json:"description"`
	Metadata         map[string]any `json:"metadata,omitempty"`
}

// isOperatorAuth returns true if the request contains valid operator-level authorization.
// Ordinary session tokens, standard user logins, and ambient cookies are strictly rejected.
func (s *Server) isOperatorAuth(r *http.Request) bool {
	if s.operatorToken == "" {
		return false
	}

	// 1. Check dedicated operator token header
	if candidate := strings.TrimSpace(r.Header.Get("X-Koda-Operator-Token")); candidate != "" {
		return security.ValidateSessionToken(s.operatorToken, candidate)
	}

	// 2. Check standard auth headers (strictly avoiding ambient cookies or query parameters)
	sessionHeader := strings.TrimSpace(r.Header.Get("X-Koda-Session-Token"))
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))

	var bearerToken string
	if authHeader != "" {
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			bearerToken = strings.TrimSpace(authHeader[7:])
		} else {
			return false
		}
	}

	// Reject if conflicting credentials are supplied
	if sessionHeader != "" && bearerToken != "" && sessionHeader != bearerToken {
		return false
	}

	if bearerToken != "" && security.ValidateSessionToken(s.operatorToken, bearerToken) {
		return true
	}

	if sessionHeader != "" && security.ValidateSessionToken(s.operatorToken, sessionHeader) {
		return true
	}

	return false
}

func walletToJSON(w billing.Wallet) map[string]any {
	avail := w.AvailableBalance()
	return map[string]any{
		"id":                    w.ID,
		"userId":                w.UserID,
		"balance":               w.Balance,
		"reservedBalance":       w.ReservedBalance,
		"availableBalance":      avail,
		"balancePaise":          billing.MicroPaiseToPaiseFloor(w.Balance),
		"reservedBalancePaise":  billing.MicroPaiseToPaiseFloor(w.ReservedBalance),
		"availableBalancePaise": billing.MicroPaiseToPaiseFloor(avail),
		"balanceInr":            billing.FormatMicroPaiseINR(w.Balance),
		"reservedInr":           billing.FormatMicroPaiseINR(w.ReservedBalance),
		"availableInr":          billing.FormatMicroPaiseINR(avail),
		"currency":              w.Currency,
		"unit":                  billing.WalletUnitMicroPaise,
		"disputeFrozen":         w.DisputeFrozen,
		"disputeReason":         w.DisputeReason,
		"updatedAt":             w.UpdatedAt,
	}
}

func (s *Server) handleGetWalletSummary(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to access wallet data")
		return
	}

	summary, err := s.walletService.GetWalletSummary(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "WALLET_ERROR", fmt.Sprintf("Failed to retrieve wallet: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"wallet":             walletToJSON(summary.Wallet),
		"recentTransactions": summary.RecentLedger,
		"recentUsage":        summary.RecentAIUsage,
		"packages":           billing.PredefinedPackages(),
		"simulationOnly":     s.cfg.AllowSimulatedPayments(),
		"fxSnapshot":         s.walletService.Pricing().FXSnapshot(),
	})
}

func (s *Server) handleTopUpWallet(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}

	// 1. If caller attempts operator authorization on an unconfigured server, return 503
	if s.operatorToken == "" && strings.TrimSpace(r.Header.Get("X-Koda-Operator-Token")) != "" {
		writeError(w, http.StatusServiceUnavailable, "OPERATOR_AUTH_UNCONFIGURED", "Operator administration is not configured on this server instance (set KODA_OPERATOR_TOKEN or --operator-token)")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to top up wallet")
		return
	}

	// 2. If operator token is unconfigured on this instance, direct topup cannot proceed
	if s.operatorToken == "" {
		writeError(w, http.StatusForbidden, "DIRECT_TOPUP_RESTRICTED", "Direct wallet credit top-up via API is restricted to authorized operators")
		return
	}

	// 3. Direct wallet top-up via public API is forbidden; restricted to authorized operators
	if !s.isOperatorAuth(r) {
		if s.store != nil {
			s.store.RecordAudit("security_guard", "wallet.topup_forbidden", r.URL.Path,
				fmt.Sprintf("Direct credit top-up rejected for non-operator user %s", userID))
		}
		writeError(w, http.StatusForbidden, "DIRECT_TOPUP_RESTRICTED", "Direct wallet credit top-up via API is restricted to authorized operators")
		return
	}

	var req TopUpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse top-up request body")
		return
	}

	if req.Amount <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_AMOUNT", "Credit amount must be strictly greater than zero")
		return
	}

	refID := req.PaymentReference
	if refID == "" {
		refID = fmt.Sprintf("admin_grant_%d", time.Now().UnixNano())
	}
	desc := req.Description
	if desc == "" {
		desc = fmt.Sprintf("Operator credit grant (%d credits)", req.Amount)
	}

	meta := req.Metadata
	if meta == nil {
		meta = make(map[string]any)
	}
	if req.Currency != "" {
		meta["currency"] = req.Currency
	} else {
		meta["currency"] = "CREDITS"
	}
	meta["grantedBy"] = "operator_admin"

	targetUserID := strings.TrimSpace(req.UserID)
	if targetUserID == "" {
		targetUserID = userID
	}

	tx, err := s.walletService.TopUp(r.Context(), targetUserID, req.Amount, refID, desc, meta)
	if err != nil {
		if errors.Is(err, billing.ErrDuplicateReferenceConflict) {
			writeError(w, http.StatusConflict, "DUPLICATE_REFERENCE_CONFLICT", err.Error())
			return
		}
		if errors.Is(err, billing.ErrBalanceOverflow) {
			writeError(w, http.StatusBadRequest, "BALANCE_OVERFLOW", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "TOPUP_FAILED", fmt.Sprintf("Failed to top-up wallet: %v", err))
		return
	}

	if s.store != nil {
		s.store.RecordAudit("operator", "wallet.credit_granted", refID,
			fmt.Sprintf("Operator granted %d credits to %s (ref: %s)", req.Amount, targetUserID, refID))
	}

	wallet, _ := s.walletService.GetWallet(r.Context(), targetUserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"transaction": tx,
		"wallet": map[string]any{
			"id":               wallet.ID,
			"userId":           wallet.UserID,
			"balance":          wallet.Balance,
			"reservedBalance":  wallet.ReservedBalance,
			"availableBalance": wallet.AvailableBalance(),
			"currency":         wallet.Currency,
		},
	})
}

func (s *Server) handleListWalletTransactions(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to view wallet transactions")
		return
	}

	txs, err := s.walletService.ListTransactions(r.Context(), userID, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TRANSACTION_LIST_FAILED", fmt.Sprintf("Failed to list transactions: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"userId":       userID,
		"transactions": txs,
	})
}

// handleGetWalletQuote delegates quote calculation to the authoritative FeeEngine (immutable stored quote).
func (s *Server) handleGetWalletQuote(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	if s.paymentEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "PAYMENTS_UNAVAILABLE", "Payment engine is not initialized")
		return
	}

	pkgID := strings.TrimSpace(r.URL.Query().Get("packageId"))
	amountInrStr := strings.TrimSpace(r.URL.Query().Get("amountInr"))
	amountMinorStr := strings.TrimSpace(r.URL.Query().Get("amountMinor"))
	providerStr := strings.TrimSpace(r.URL.Query().Get("provider"))
	methodStr := strings.TrimSpace(r.URL.Query().Get("paymentMethod"))
	modeStr := strings.TrimSpace(r.URL.Query().Get("feeBearerMode"))

	var requestedPaise int64
	if pkgID != "" {
		pkg, found := billing.GetPackageByID(pkgID)
		if !found {
			writeError(w, http.StatusBadRequest, "INVALID_PACKAGE", "Unknown top-up preset ID")
			return
		}
		requestedPaise = pkg.PriceMinor
	} else {
		if amountMinorStr != "" {
			if parsed, pErr := strconv.ParseInt(amountMinorStr, 10, 64); pErr == nil && parsed > 0 {
				requestedPaise = parsed
			}
		} else if amountInrStr != "" {
			if parsedPaise, pErr := parseINRStringToPaise(amountInrStr); pErr == nil && parsedPaise > 0 {
				requestedPaise = parsedPaise
			} else if pErr != nil {
				writeError(w, http.StatusBadRequest, "INVALID_AMOUNT", pErr.Error())
				return
			}
		}
		if requestedPaise <= 0 {
			requestedPaise = 49900
		}
	}

	mode, mErr := billing.ParseFeeBearerMode(modeStr)
	if mErr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FEE_MODE", mErr.Error())
		return
	}

	quote, qErr := s.paymentEngine.CreateQuote(r.Context(), billing.QuoteRequest{
		UserID:               userID,
		Provider:             providerStr,
		PaymentMethod:        methodStr,
		FeeBearerMode:        mode,
		RequestedAmountPaise: requestedPaise,
		PackageID:            pkgID,
	})
	if qErr != nil {
		writeError(w, http.StatusBadRequest, "QUOTE_ERROR", qErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, formatQuotePayload(quote, s.walletService))
}

func (s *Server) handleGetWalletUsage(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}

	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required to view usage")
		return
	}

	usages, err := s.walletService.ListAIUsage(r.Context(), userID, 500)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "USAGE_LIST_FAILED", fmt.Sprintf("Failed to list usage: %v", err))
		return
	}

	type providerAgg struct {
		provider            string
		displayName         string
		creditsUsed         int64
		providerCostCredits int64
		requestCount        int
		inputTokens         int64
		outputTokens        int64
		totalTokens         int64
	}

	type modelAgg struct {
		model               string
		provider            string
		creditsUsed         int64
		providerCostCredits int64
		requestCount        int
		totalTokens         int64
	}

	type dayAgg struct {
		date                string
		creditsUsed         int64
		providerCostCredits int64
		requestCount        int
		totalTokens         int64
	}

	provMap := make(map[string]*providerAgg)
	modMap := make(map[string]*modelAgg)
	dayMap := make(map[string]*dayAgg)
	var totalCredits int64
	var totalProviderCostCredits int64

	getDisplayName := func(p string) string {
		switch strings.ToLower(p) {
		case "openai", "chatgpt":
			return "OpenAI"
		case "anthropic", "claude":
			return "Anthropic"
		case "gemini", "google":
			return "Google"
		case "meta", "llama", "groq":
			return "Meta AI"
		case "perplexity":
			return "Perplexity AI"
		case "deepseek":
			return "DeepSeek"
		case "sandbox", "koda-sandbox":
			return "Koda Sandbox"
		default:
			if len(p) > 0 {
				return strings.ToUpper(p[:1]) + p[1:]
			}
			return p
		}
	}

	canonicalProv := func(p string) string {
		lp := strings.ToLower(strings.TrimSpace(p))
		switch lp {
		case "chatgpt":
			return "openai"
		case "claude":
			return "anthropic"
		case "google":
			return "gemini"
		case "llama", "groq":
			return "meta"
		default:
			return lp
		}
	}

	recentEnriched := make([]map[string]any, 0, len(usages))
	for _, u := range usages {
		provCost := u.ProviderCostCredits
		if provCost == 0 && u.TotalTokens > 0 && s.walletService.Pricing() != nil {
			provLower := strings.ToLower(u.Provider)
			if provLower != "sandbox" && provLower != "koda-sandbox" {
				provCost = s.walletService.Pricing().CalculateWholesaleCost(u.Provider, u.Model, u.InputTokens, u.OutputTokens, 0)
			}
		}

		totalCredits += u.CreditsCharged
		totalProviderCostCredits += provCost

		cProv := canonicalProv(u.Provider)
		pAgg, exists := provMap[cProv]
		if !exists {
			pAgg = &providerAgg{
				provider:    cProv,
				displayName: getDisplayName(cProv),
			}
			provMap[cProv] = pAgg
		}
		pAgg.creditsUsed += u.CreditsCharged
		pAgg.providerCostCredits += provCost
		pAgg.requestCount++
		pAgg.inputTokens += u.InputTokens
		pAgg.outputTokens += u.OutputTokens
		pAgg.totalTokens += u.TotalTokens

		modKey := fmt.Sprintf("%s/%s", cProv, u.Model)
		mAgg, mExists := modMap[modKey]
		if !mExists {
			mAgg = &modelAgg{
				model:    u.Model,
				provider: cProv,
			}
			modMap[modKey] = mAgg
		}
		mAgg.creditsUsed += u.CreditsCharged
		mAgg.providerCostCredits += provCost
		mAgg.requestCount++
		mAgg.totalTokens += u.TotalTokens

		dayKey := u.CreatedAt.UTC().Format("2006-01-02")
		dAgg, dExists := dayMap[dayKey]
		if !dExists {
			dAgg = &dayAgg{date: dayKey}
			dayMap[dayKey] = dAgg
		}
		dAgg.creditsUsed += u.CreditsCharged
		dAgg.providerCostCredits += provCost
		dAgg.requestCount++
		dAgg.totalTokens += u.TotalTokens

		recentEnriched = append(recentEnriched, map[string]any{
			"id":                    u.ID,
			"userId":                u.UserID,
			"requestId":             u.RequestID,
			"provider":              u.Provider,
			"displayProvider":       getDisplayName(cProv),
			"model":                 u.Model,
			"inputTokens":           u.InputTokens,
			"outputTokens":          u.OutputTokens,
			"totalTokens":           u.TotalTokens,
			"providerCostNanoUsd":   u.ProviderCostNanoUSD,
			"creditsCharged":        u.CreditsCharged,
			"customerChargeCredits": u.CreditsCharged,
			"walletCreditsDeducted": u.CreditsCharged,
			"usageCostMicroPaise":   u.UsageCostMicroPaise,
			"usageCostInr":          billing.FormatMicroPaiseINR(u.CreditsCharged),
			"kodaMarkupMicroPaise":  u.KodaMarkupMicroPaise,
			"fxSnapshotId":          u.FXSnapshotID,
			"usageEstimated":        u.UsageEstimated,
			"providerCostCredits":   provCost,
			"pricingVersion":        u.PricingVersion,
			"createdAt":             u.CreatedAt,
		})
	}

	standardProviders := []string{"openai", "anthropic", "gemini", "meta", "perplexity", "deepseek"}
	byProvider := make([]map[string]any, 0, len(standardProviders)+len(provMap))
	seenProv := make(map[string]bool)

	for _, sp := range standardProviders {
		agg, ok := provMap[sp]
		if ok {
			byProvider = append(byProvider, map[string]any{
				"provider":              agg.provider,
				"displayName":           agg.displayName,
				"creditsUsed":           agg.creditsUsed,
				"customerChargeCredits": agg.creditsUsed,
				"providerCostCredits":   agg.providerCostCredits,
				"requestCount":          agg.requestCount,
				"inputTokens":           agg.inputTokens,
				"outputTokens":          agg.outputTokens,
				"totalTokens":           agg.totalTokens,
			})
		} else {
			byProvider = append(byProvider, map[string]any{
				"provider":              sp,
				"displayName":           getDisplayName(sp),
				"creditsUsed":           int64(0),
				"customerChargeCredits": int64(0),
				"providerCostCredits":   int64(0),
				"requestCount":          0,
				"inputTokens":           int64(0),
				"outputTokens":          int64(0),
				"totalTokens":           int64(0),
			})
		}
		seenProv[sp] = true
	}

	for k, agg := range provMap {
		if !seenProv[k] {
			byProvider = append(byProvider, map[string]any{
				"provider":              agg.provider,
				"displayName":           agg.displayName,
				"creditsUsed":           agg.creditsUsed,
				"customerChargeCredits": agg.creditsUsed,
				"providerCostCredits":   agg.providerCostCredits,
				"requestCount":          agg.requestCount,
				"inputTokens":           agg.inputTokens,
				"outputTokens":          agg.outputTokens,
				"totalTokens":           agg.totalTokens,
			})
		}
	}

	byModel := make([]map[string]any, 0, len(modMap))
	for _, m := range modMap {
		byModel = append(byModel, map[string]any{
			"model":                 m.model,
			"provider":              m.provider,
			"displayProvider":       getDisplayName(m.provider),
			"creditsUsed":           m.creditsUsed,
			"customerChargeCredits": m.creditsUsed,
			"providerCostCredits":   m.providerCostCredits,
			"requestCount":          m.requestCount,
			"totalTokens":           m.totalTokens,
		})
	}
	sort.Slice(byModel, func(i, j int) bool {
		ci := byModel[i]["creditsUsed"].(int64)
		cj := byModel[j]["creditsUsed"].(int64)
		if ci != cj {
			return ci > cj
		}
		return byModel[i]["model"].(string) < byModel[j]["model"].(string)
	})

	days := make([]string, 0, len(dayMap))
	for d := range dayMap {
		days = append(days, d)
	}
	sort.Strings(days)
	usageOverTime := make([]map[string]any, 0, len(days))
	for _, d := range days {
		agg := dayMap[d]
		usageOverTime = append(usageOverTime, map[string]any{
			"date":                  agg.date,
			"creditsUsed":           agg.creditsUsed,
			"customerChargeCredits": agg.creditsUsed,
			"providerCostCredits":   agg.providerCostCredits,
			"requestCount":          agg.requestCount,
			"totalTokens":           agg.totalTokens,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"userId":                     userID,
		"unit":                       billing.WalletUnitMicroPaise,
		"totalCreditsConsumed":       totalCredits,
		"totalCustomerChargeCredits": totalCredits,
		"totalCustomerChargeInr":     billing.FormatMicroPaiseINR(totalCredits),
		"totalProviderCostCredits":   totalProviderCostCredits,
		"totalProviderCostInr":       billing.FormatMicroPaiseINR(totalProviderCostCredits),
		"totalRequests":              len(usages),
		"byProvider":                 byProvider,
		"byModel":                    byModel,
		"usageOverTime":              usageOverTime,
		"recentRequests":             recentEnriched,
	})
}

func (s *Server) handleListWalletLedger(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	entries, err := s.walletService.ListLedgerEntries(r.Context(), userID, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "LEDGER_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"userId":  userID,
		"entries": entries,
	})
}

func (s *Server) handleOperatorGoodwillCredit(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}
	if s.operatorToken == "" {
		writeError(w, http.StatusServiceUnavailable, "OPERATOR_AUTH_UNCONFIGURED", "Operator administration is not configured")
		return
	}
	if !s.isOperatorAuth(r) {
		writeError(w, http.StatusForbidden, "OPERATOR_REQUIRED", "Operator token is required to grant goodwill credits")
		return
	}
	var req struct {
		UserID           string `json:"userId"`
		AmountMicroPaise int64  `json:"amountMicroPaise"`
		ReferenceID      string `json:"referenceId"`
		Reason           string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Malformed JSON request")
		return
	}
	if strings.TrimSpace(req.UserID) == "" || req.AmountMicroPaise <= 0 || strings.TrimSpace(req.ReferenceID) == "" || strings.TrimSpace(req.Reason) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "userId, amountMicroPaise (>0), referenceId, and reason are required")
		return
	}
	tx, err := s.walletService.GrantGoodwillCredit(r.Context(), req.UserID, req.AmountMicroPaise, req.ReferenceID, req.Reason)
	if err != nil {
		if errors.Is(err, billing.ErrDuplicateReferenceConflict) {
			writeError(w, http.StatusConflict, "DUPLICATE_REFERENCE_CONFLICT", err.Error())
			return
		}
		if errors.Is(err, billing.ErrWalletNotFound) {
			writeError(w, http.StatusNotFound, "WALLET_NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "GOODWILL_FAILED", err.Error())
		return
	}
	wal, _ := s.walletService.GetWallet(r.Context(), req.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"transaction": tx,
		"wallet":      walletToJSON(*wal),
	})
}

func (s *Server) handleOperatorReverseCredit(w http.ResponseWriter, r *http.Request) {
	if s.walletService == nil {
		writeError(w, http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", "Wallet service is not initialized")
		return
	}
	if s.operatorToken == "" {
		writeError(w, http.StatusServiceUnavailable, "OPERATOR_AUTH_UNCONFIGURED", "Operator administration is not configured")
		return
	}
	if !s.isOperatorAuth(r) {
		writeError(w, http.StatusForbidden, "OPERATOR_REQUIRED", "Operator token is required to reverse wallet credits")
		return
	}
	var req struct {
		UserID           string `json:"userId"`
		AmountMicroPaise int64  `json:"amountMicroPaise"`
		TargetRefID      string `json:"targetReferenceId"`
		ReferenceID      string `json:"referenceId"`
		Reason           string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Malformed JSON request")
		return
	}
	if strings.TrimSpace(req.UserID) == "" || req.AmountMicroPaise <= 0 || strings.TrimSpace(req.ReferenceID) == "" || strings.TrimSpace(req.Reason) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "userId, amountMicroPaise (>0), referenceId, and reason are required")
		return
	}
	tx, err := s.walletService.ReverseWalletCredit(r.Context(), req.UserID, req.AmountMicroPaise, req.TargetRefID, req.ReferenceID, req.Reason)
	if err != nil {
		if errors.Is(err, billing.ErrDuplicateReferenceConflict) {
			writeError(w, http.StatusConflict, "DUPLICATE_REFERENCE_CONFLICT", err.Error())
			return
		}
		if errors.Is(err, billing.ErrInsufficientBalance) {
			writeError(w, http.StatusConflict, "INSUFFICIENT_BALANCE_FOR_REVERSAL", err.Error())
			return
		}
		if errors.Is(err, billing.ErrWalletNotFound) {
			writeError(w, http.StatusNotFound, "WALLET_NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "REVERSAL_FAILED", err.Error())
		return
	}
	wal, _ := s.walletService.GetWallet(r.Context(), req.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"transaction": tx,
		"wallet":      walletToJSON(*wal),
	})
}
