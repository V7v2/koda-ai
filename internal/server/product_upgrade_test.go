package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
)

func addCookieSession(t *testing.T, st interface {
	SaveSession(sess domain.UserSession) error
}, sessID, sub, email, name string) {
	t.Helper()
	err := st.SaveSession(domain.UserSession{
		ID:        sessID,
		GoogleSub: sub,
		GoogleUser: &domain.GoogleUserIdentity{
			Subject:       sub,
			Email:         email,
			EmailVerified: true,
			Name:          name,
		},
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("save session %s: %v", sessID, err)
	}
}

func TestProductUpgrade_UserPreferencesIsolation(t *testing.T) {
	srv, st, provReg, _, _ := setupBillingTestEnv(t)

	// Add a second configured provider ("meta") alongside "gemini"
	metaAd := &testMockAdapter{
		info: domain.ProviderInfo{
			ID:             "meta",
			Name:           "Meta AI (Groq)",
			AuthConfigured: true,
			Models: []domain.ModelSpec{
				{ID: "llama-3.3-70b-versatile", ProviderID: "meta"},
				{ID: "llama-3.1-8b-instant", ProviderID: "meta"},
			},
		},
		models: []domain.ModelSpec{
			{ID: "llama-3.3-70b-versatile", ProviderID: "meta"},
			{ID: "llama-3.1-8b-instant", ProviderID: "meta"},
		},
	}
	provReg.RegisterAdapter("meta", metaAd)
	srv.Engine().Capabilities().SetProviderHealth("meta", true)

	addCookieSession(t, st, "sess_cookie_a", "google_sub_a", "alice@example.com", "Alice")
	addCookieSession(t, st, "sess_cookie_b", "google_sub_b", "bob@example.com", "Bob")

	// User A switches to manual mode and enables only meta/llama-3.1-8b-instant
	putBody := `{"routingMode":"manual","preferredManualModel":"meta/llama-3.1-8b-instant","enabledModels":["meta/llama-3.1-8b-instant"]}`
	reqA := httptest.NewRequest(http.MethodPut, "/api/v1/user/preferences", bytes.NewBufferString(putBody))
	reqA.Header.Set("Content-Type", "application/json")
	reqA.AddCookie(&http.Cookie{Name: "koda_session", Value: "sess_cookie_a"})
	recA := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("PUT preferences for user A failed (%d): %s", recA.Code, recA.Body.String())
	}

	// User B fetches preferences -> must still be isolated ("auto" with all configured defaults enabled)
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/user/preferences", nil)
	reqB.AddCookie(&http.Cookie{Name: "koda_session", Value: "sess_cookie_b"})
	recB := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recB, reqB)
	if recB.Code != http.StatusOK {
		t.Fatalf("GET preferences for user B failed (%d): %s", recB.Code, recB.Body.String())
	}

	var respB struct {
		RoutingMode string                      `json:"routingMode"`
		Preferences domain.UserModelPreferences `json:"preferences"`
	}
	if err := json.Unmarshal(recB.Body.Bytes(), &respB); err != nil {
		t.Fatalf("decode B prefs: %v", err)
	}
	if respB.RoutingMode != "auto" {
		t.Errorf("expected isolated user B routingMode='auto', got %q", respB.RoutingMode)
	}
	if len(respB.Preferences.EnabledModels) < 3 {
		t.Errorf("expected user B to retain default enabled configured models, got %v", respB.Preferences.EnabledModels)
	}

	// Verify bootstrap scopes session token and preferences to cookie user
	bootReq := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	bootReq.AddCookie(&http.Cookie{Name: "koda_session", Value: "sess_cookie_a"})
	bootRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("GET bootstrap failed (%d): %s", bootRec.Code, bootRec.Body.String())
	}
	var bootPayload struct {
		SessionToken         string                      `json:"sessionToken"`
		UserModelPreferences domain.UserModelPreferences `json:"userModelPreferences"`
	}
	if err := json.Unmarshal(bootRec.Body.Bytes(), &bootPayload); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if bootPayload.SessionToken != "sess_cookie_a" {
		t.Errorf("expected bootstrap to return user cookie session token, got %q", bootPayload.SessionToken)
	}
	if bootPayload.UserModelPreferences.RoutingMode != "manual" {
		t.Errorf("expected bootstrap preferences routingMode='manual' for A, got %q", bootPayload.UserModelPreferences.RoutingMode)
	}
}

func TestProductUpgrade_RoutingAndNoSandboxFallback(t *testing.T) {
	srv, st, provReg, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()

	_, _ = srv.WalletService().TopUp(ctx, "user_a", 10000000, "top_fund_route", "Fund", nil)

	conv, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Workspace Session", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create conv: %v", err)
	}

	// 1. Disable gemini-2.0-flash in user preferences -> Manual request to it must fail cleanly (400 MODEL_DISABLED)
	putPrefs := `{"routingMode":"manual","preferredManualModel":"gemini/gemini-2.5-pro","enabledModels":["gemini/gemini-2.5-pro"]}`
	reqP := httptest.NewRequest(http.MethodPut, "/api/v1/user/preferences", bytes.NewBufferString(putPrefs))
	reqP.Header.Set("Content-Type", "application/json")
	reqP.Header.Set("X-Koda-Session-Token", tokA)
	recP := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recP, reqP)
	if recP.Code != http.StatusOK {
		t.Fatalf("save prefs: %d %s", recP.Code, recP.Body.String())
	}

	reqDis := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"hi","mode":"manual","provider":"gemini","model":"gemini-2.0-flash"}`, conv.ID)))
	reqDis.Header.Set("Content-Type", "application/json")
	reqDis.Header.Set("X-Koda-Session-Token", tokA)
	recDis := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDis, reqDis)
	if recDis.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 MODEL_DISABLED for disabled model, got %d: %s", recDis.Code, recDis.Body.String())
	}

	// 2. Manual selection on unconfigured provider (e.g., openai/gpt-4o) -> 503 MANUAL_PROVIDER_UNAVAILABLE
	reqUnconf := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"hi","mode":"manual","provider":"openai","model":"gpt-4o"}`, conv.ID)))
	reqUnconf.Header.Set("Content-Type", "application/json")
	reqUnconf.Header.Set("X-Koda-Session-Token", tokA)
	recUnconf := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnconf, reqUnconf)
	if recUnconf.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 MANUAL_PROVIDER_UNAVAILABLE, got %d: %s", recUnconf.Code, recUnconf.Body.String())
	}

	// 3. Re-enable gemini-2.0-flash and make adapter fail upstream -> must return honest error, NOT sandbox fallback!
	putPrefs2 := `{"routingMode":"auto","enabledModels":["gemini/gemini-2.0-flash"]}`
	reqP2 := httptest.NewRequest(http.MethodPut, "/api/v1/user/preferences", bytes.NewBufferString(putPrefs2))
	reqP2.Header.Set("Content-Type", "application/json")
	reqP2.Header.Set("X-Koda-Session-Token", tokA)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), reqP2)

	provReg.RegisterAdapter("gemini", &testMockAdapter{
		info:   domain.ProviderInfo{ID: "gemini", Name: "Failing Gemini", AuthConfigured: true},
		models: []domain.ModelSpec{{ID: "gemini-2.0-flash", ProviderID: "gemini"}},
		onStream: func(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
			return false, errors.New("upstream 429 rate limit exceeded")
		},
	})

	reqFail := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"Analyze Q4 revenue drivers","mode":"auto"}`, conv.ID)))
	reqFail.Header.Set("Content-Type", "application/json")
	reqFail.Header.Set("X-Koda-Session-Token", tokA)
	recFail := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recFail, reqFail)
	if recFail.Code == http.StatusOK {
		t.Fatalf("expected error on real provider failure instead of fake 200 sandbox fallback, got 200: %s", recFail.Body.String())
	}
	if !strings.Contains(strings.ToLower(recFail.Body.String()), "rate-limited") && !strings.Contains(strings.ToLower(recFail.Body.String()), "rate limit") {
		t.Errorf("expected honest rate-limit error message, got: %s", recFail.Body.String())
	}
}

func TestProductUpgrade_ConversationAutoNamingAndRenameProtection(t *testing.T) {
	srv, st, _, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()
	_, _ = srv.WalletService().TopUp(ctx, "user_a", 10000000, "top_fund_name", "Fund", nil)

	// Conversation 1 with default title gets auto-named on first prompt
	conv1, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Workspace Session", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create conv1: %v", err)
	}
	req1 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"help me design a PostgreSQL connection pooler","mode":"auto"}`, conv1.ID)))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Koda-Session-Token", tokA)
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("chat1 failed: %d %s", rec1.Code, rec1.Body.String())
	}
	updated1, _ := st.GetConversation(conv1.ID)
	if updated1.Title == "Workspace Session" || updated1.Title == "" {
		t.Fatalf("expected non-generic auto-generated title, got %q", updated1.Title)
	}
	if updated1.TitleCustomized {
		t.Errorf("expected TitleCustomized=false for auto-generated title")
	}

	// Conversation 2 with same prompt gets deduplicated title "(2)"
	conv2, _ := st.CreateConversationForUser("user_a", "proj_genesis01", "Workspace Session", "gemini", "gemini-2.0-flash")
	req2 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"help me design a PostgreSQL connection pooler","mode":"auto"}`, conv2.ID)))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Koda-Session-Token", tokA)
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("chat2 failed: %d %s", rec2.Code, rec2.Body.String())
	}
	updated2, _ := st.GetConversation(conv2.ID)
	if updated2.Title == updated1.Title {
		t.Errorf("expected unique conversation title across threads, both got %q", updated2.Title)
	}

	// Conversation 3 manually renamed by user MUST NOT be overwritten on chat
	conv3, _ := st.CreateConversationForUser("user_a", "proj_genesis01", "Workspace Session", "gemini", "gemini-2.0-flash")
	renameReq := httptest.NewRequest(http.MethodPatch, "/api/v1/conversations/"+conv3.ID, bytes.NewBufferString(`{"title":"My Custom Thread Title"}`))
	renameReq.Header.Set("Content-Type", "application/json")
	renameReq.Header.Set("X-Koda-Session-Token", tokA)
	renameRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(renameRec, renameReq)
	if renameRec.Code != http.StatusOK {
		t.Fatalf("rename failed: %d %s", renameRec.Code, renameRec.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(fmt.Sprintf(`{"conversationId":%q,"prompt":"Explain Kafka offsets","mode":"auto"}`, conv3.ID)))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Koda-Session-Token", tokA)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req3)

	updated3, _ := st.GetConversation(conv3.ID)
	if updated3.Title != "My Custom Thread Title" || !updated3.TitleCustomized {
		t.Errorf("user-customized title was altered: title=%q customized=%v", updated3.Title, updated3.TitleCustomized)
	}
}

func TestProductUpgrade_WalletQuoteAndUsageCostSeparation(t *testing.T) {
	srv, _, _, tokA, _ := setupBillingTestEnv(t)
	ctx := context.Background()

	// 1. Check quote endpoint
	qReq := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/quote?packageId=pkg_builder", nil)
	qReq.Header.Set("X-Koda-Session-Token", tokA)
	qRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("quote failed (%d): %s", qRec.Code, qRec.Body.String())
	}
	var qPayload map[string]any
	if err := json.Unmarshal(qRec.Body.Bytes(), &qPayload); err != nil {
		t.Fatalf("decode quote: %v", err)
	}
	if qPayload["quoteId"] == "" || qPayload["feeBearerMode"] == "" {
		t.Errorf("expected quoteId and feeBearerMode in quote payload, got: %#v", qPayload)
	}
	if qPayload["requestedAmountPaise"] != float64(49900) {
		t.Errorf("expected requestedAmountPaise 49900 for pkg_builder, got: %v", qPayload["requestedAmountPaise"])
	}
	// Simulated provider is not enabled on setupBillingTestEnv, so quote must fail closed honestly
	if qPayload["available"] != false || qPayload["unavailableReason"] == "" {
		t.Errorf("expected unavailable fail-closed quote when simulation is disabled, got available=%v reason=%v", qPayload["available"], qPayload["unavailableReason"])
	}
	pkgs, _ := qPayload["packages"].([]any)
	if len(pkgs) == 0 {
		t.Errorf("expected packages list in quote payload")
	}
	for _, rawPkg := range pkgs {
		if pm, ok := rawPkg.(map[string]any); ok {
			if pm["bonusCredits"] != float64(0) {
				t.Errorf("expected 0 bonusCredits under cost pass-through, got %v for pkg %v", pm["bonusCredits"], pm["id"])
			}
		}
	}

	// 2. Record AI usage with distinct wholesale cost vs customer charge
	_ = srv.BillingRepo().RecordAIUsage(ctx, billing.AIUsage{
		ID:                  "use_sep_01",
		UserID:              "user_a",
		Provider:            "meta",
		Model:               "llama-3.3-70b-versatile",
		RequestID:           "req_sep_01",
		InputTokens:         1000,
		OutputTokens:        500,
		TotalTokens:         1500,
		ProviderCostCredits: 10,
		CreditsCharged:      15,
		PricingVersion:      billing.CurrentPricingVersion,
		CreatedAt:           time.Now().UTC(),
	})

	uReq := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/usage", nil)
	uReq.Header.Set("X-Koda-Session-Token", tokA)
	uRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(uRec, uReq)
	if uRec.Code != http.StatusOK {
		t.Fatalf("usage failed (%d): %s", uRec.Code, uRec.Body.String())
	}
	var uPayload struct {
		TotalCreditsConsumed       int64            `json:"totalCreditsConsumed"`
		TotalCustomerChargeCredits int64            `json:"totalCustomerChargeCredits"`
		TotalProviderCostCredits   int64            `json:"totalProviderCostCredits"`
		ByProvider                 []map[string]any `json:"byProvider"`
		ByModel                    []map[string]any `json:"byModel"`
		UsageOverTime              []map[string]any `json:"usageOverTime"`
		RecentRequests             []map[string]any `json:"recentRequests"`
	}
	if err := json.Unmarshal(uRec.Body.Bytes(), &uPayload); err != nil {
		t.Fatalf("decode usage: %v", err)
	}
	if uPayload.TotalCustomerChargeCredits != 15 || uPayload.TotalProviderCostCredits != 10 {
		t.Errorf("expected separated charge=15 wholesale=10, got charge=%d wholesale=%d", uPayload.TotalCustomerChargeCredits, uPayload.TotalProviderCostCredits)
	}
	foundMeta := false
	for _, p := range uPayload.ByProvider {
		if p["provider"] == "meta" && p["displayName"] == "Meta AI" {
			foundMeta = true
		}
	}
	if !foundMeta {
		t.Errorf("expected Meta AI provider bucket in usage analytics: %#v", uPayload.ByProvider)
	}
	if len(uPayload.UsageOverTime) == 0 || len(uPayload.ByModel) == 0 || len(uPayload.RecentRequests) == 0 {
		t.Errorf("expected non-empty usageOverTime, byModel, recentRequests")
	}
}
