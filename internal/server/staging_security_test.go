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

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func TestMission008_ProductionFailsFastWithoutDatabaseURL(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:        "0.0.0.0",
		Port:        8080,
		DataDir:     t.TempDir(),
		Environment: "production",
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)

	srv, err := New(cfg, st, prov, rt, nil)
	if err == nil {
		_ = srv.Close()
		t.Fatalf("expected server.New in production without DATABASE_URL to fail fast, but it succeeded")
	}
	if !errors.Is(err, billing.ErrPostgresUnconfigured) {
		t.Fatalf("expected ErrPostgresUnconfigured, got: %v", err)
	}
}

func TestMission008_ProductionBootstrapRedactionAndCORS(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:                     "0.0.0.0",
		Port:                     8080,
		DataDir:                  t.TempDir(),
		Environment:              "production",
		AllowInMemoryStoreInTest: true,
		AllowedHosts:             []string{"koda-genesis.vercel.app", "kodadev.in", "*.kodadev.in"},
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	srv, err := New(cfg, st, prov, rt, nil)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer srv.Close()

	// 1. Blanket arbitrary *.vercel.app origin must be rejected in production
	evilReq := httptest.NewRequest(http.MethodGet, "https://koda-genesis.vercel.app/api/v1/bootstrap", nil)
	evilReq.Header.Set("Origin", "https://attacker-clone.vercel.app")
	evilRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CROSS_ORIGIN_FORBIDDEN for untrusted *.vercel.app origin, got %d", evilRec.Code)
	}

	// 2. Allowed production origin receives bootstrap, but unauthenticated caller gets NO sessionToken or tenant data
	req := httptest.NewRequest(http.MethodGet, "https://koda-genesis.vercel.app/api/v1/bootstrap", nil)
	req.Header.Set("Origin", "https://koda-genesis.vercel.app")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowed production bootstrap, got %d: %s", rec.Code, rec.Body.String())
	}

	var boot map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if tok, _ := boot["sessionToken"].(string); tok != "" {
		t.Fatalf("SECURITY LEAK: unauthenticated production bootstrap returned non-empty sessionToken: %q", tok)
	}
	if boot["profile"] != nil {
		t.Fatalf("SECURITY LEAK: unauthenticated production bootstrap returned profile: %v", boot["profile"])
	}
	if convs, _ := boot["conversations"].([]any); len(convs) != 0 {
		t.Fatalf("SECURITY LEAK: unauthenticated production bootstrap leaked conversations: %d", len(convs))
	}
	if accts, _ := boot["accounts"].([]any); len(accts) != 0 {
		t.Fatalf("SECURITY LEAK: unauthenticated production bootstrap leaked accounts: %d", len(accts))
	}

	// 3. Unauthenticated GET /api/v1/conversations in production must return 401
	convListReq := httptest.NewRequest(http.MethodGet, "https://kodadev.in/api/v1/conversations", nil)
	convListRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(convListRec, convListReq)
	if convListRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated conversation list in production, got %d", convListRec.Code)
	}

	// 4. Legacy unbilled /api/v1/conversations/{id}/messages/stream disabled in production (410 Gone)
	addCookieSession(t, st, "tok_prod_a", "sub_prod_a", "a@kodadev.in", "A")
	convA, err := st.CreateConversationForUser("sub_prod_a", "proj_genesis01", "Prod Conv", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create convA: %v", err)
	}
	legacyReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("https://kodadev.in/api/v1/conversations/%s/messages/stream", convA.ID), strings.NewReader(`{"content":"free bypass attempt"}`))
	legacyReq.Header.Set("Content-Type", "application/json")
	legacyReq.Header.Set("X-Koda-Session-Token", "tok_prod_a")
	legacyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(legacyRec, legacyReq)
	if legacyRec.Code != http.StatusGone {
		t.Fatalf("expected 410 GONE for legacy unbilled stream endpoint in production, got %d: %s", legacyRec.Code, legacyRec.Body.String())
	}

	// 5. Ordinary authenticated user cannot reset or import global workspace state
	resetReq := httptest.NewRequest(http.MethodPost, "https://kodadev.in/api/v1/workspace/reset", bytes.NewBufferString(`{"confirm":"RESET_WORKSPACE"}`))
	resetReq.Header.Set("Content-Type", "application/json")
	resetReq.Header.Set("X-Koda-Session-Token", "tok_prod_a")
	resetRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 FORBIDDEN when non-operator session calls workspace reset, got %d: %s", resetRec.Code, resetRec.Body.String())
	}
}

func TestMission008_ConversationIDORProtectionAndSecretRedaction(t *testing.T) {
	srv, st, _, tokA, tokB := setupBillingTestEnv(t)
	convA, err := st.CreateConversationForUser("user_a", "proj_genesis01", "Private A Thread", "gemini", "gemini-2.0-flash")
	if err != nil {
		t.Fatalf("create convA: %v", err)
	}

	// 1. Unauthenticated GET of owned conversation must fail (401)
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+convA.ID, nil)
	unauthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated GET on owned conversation, got %d", unauthRec.Code)
	}

	// 2. Cross-user GET by User B must fail (403)
	getB := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+convA.ID, nil)
	getB.Header.Set("X-Koda-Session-Token", tokB)
	recGetB := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGetB, getB)
	if recGetB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for User B GET on User A conversation, got %d", recGetB.Code)
	}

	// 3. Cross-user DELETE by User B must fail (403)
	delB := httptest.NewRequest(http.MethodDelete, "/api/v1/conversations/"+convA.ID, nil)
	delB.Header.Set("X-Koda-Session-Token", tokB)
	recDelB := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDelB, delB)
	if recDelB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for User B DELETE on User A conversation, got %d", recDelB.Code)
	}

	// Verify User A still owns & can read the conversation
	getA := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+convA.ID, nil)
	getA.Header.Set("X-Koda-Session-Token", tokA)
	recGetA := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGetA, getA)
	if recGetA.Code != http.StatusOK {
		t.Fatalf("expected 200 for User A GET on own conversation, got %d", recGetA.Code)
	}

	// 4. formatProviderError must scrub API keys (gsk_, sk-, pplx-)
	rawLeakErr := errors.New("upstream failed with key gsk_testsecret1234567890abcdef and pplx-abcdefghijklmnopqrstuv")
	safeMsg := formatProviderError("meta", rawLeakErr)
	if strings.Contains(safeMsg, "gsk_testsecret") || strings.Contains(safeMsg, "pplx-abcdef") {
		t.Fatalf("formatProviderError leaked raw API key in message: %s", safeMsg)
	}
	if !strings.Contains(safeMsg, "[REDACTED_SECRET]") {
		t.Fatalf("expected redacted placeholder in formatted error: %s", safeMsg)
	}

	// 5. Verify DeepSeek streaming adapter captures usage via stream_options
	dsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		so, _ := body["stream_options"].(map[string]any)
		if so == nil || so["include_usage"] != true {
			t.Errorf("expected DeepSeek payload to include stream_options.include_usage=true, got %#v", body["stream_options"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":8,\"total_tokens\":20}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer dsServer.Close()

	dsAd := provider.NewDeepSeekAdapter("sk-deepseek-test-1234567890", dsServer.URL, dsServer.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var usageSeen provider.TokenUsage
	_, streamErr := dsAd.StreamCompletion(ctx, provider.CompletionRequest{
		ModelID:  "deepseek-chat",
		Messages: []domain.Message{{Role: domain.RoleUser, Content: "hi"}},
		OnUsage:  func(u provider.TokenUsage) { usageSeen = u },
	}, func(chunk string) error { return nil })
	if streamErr != nil {
		t.Fatalf("deepseek StreamCompletion error: %v", streamErr)
	}
	if usageSeen.TotalTokens != 20 || usageSeen.Reconciled {
		t.Fatalf("expected authoritative DeepSeek usage total=20 reconciled=false, got %+v", usageSeen)
	}
}
