package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

func TestAiRouterBYOKAndTaskBasedRouting_NoKodaPayBlocking(t *testing.T) {
	var mu sync.Mutex
	var capturedAuth []string
	var capturedModels []string

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		capturedAuth = append(capturedAuth, r.Header.Get("Authorization"))
		mu.Unlock()

		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"claude-3-7-sonnet-latest"},{"id":"gemini-2.0-flash"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			capturedModels = append(capturedModels, req.Model)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			chunk1 := fmt.Sprintf(`{"choices":[{"delta":{"content":"Routed via AiRouter to %s"}}]}`, req.Model)
			chunk2 := `{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}`
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockRouter.Close()

	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Config{
		Host:                     "127.0.0.1",
		Port:                     0,
		DataDir:                  dataDir,
		AllowedHosts:             []string{"example.com"},
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "test-op-token",
		// Intentionally zero FXRatePaisePerUSD and zero provider env keys!
	}
	prov := provider.NewRegistry(cfg, nil)
	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, prov, rt, distFS)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	handler := srv.Handler()

	// 1. Save user's AiRouter API key via website endpoint
	saveBody, _ := json.Marshal(map[string]any{
		"providerId": "airouter",
		"apiKey":     "sk-airouter-user-secret-9999",
		"baseUrl":    mockRouter.URL + "/v1",
		"validate":   true,
	})
	reqSave := httptest.NewRequest(http.MethodPut, "/api/v1/user/api-keys", bytes.NewReader(saveBody))
	reqSave.Header.Set("X-Koda-Operator-Token", "test-op-token")
	reqSave.Header.Set("Content-Type", "application/json")
	recSave := httptest.NewRecorder()
	handler.ServeHTTP(recSave, reqSave)
	if recSave.Code != http.StatusOK {
		t.Fatalf("expected 200 saving AiRouter key, got %d: %s", recSave.Code, recSave.Body.String())
	}

	var saveResp struct {
		AiRouterConfigured     bool             `json:"airouterConfigured"`
		HasConfiguredProviders bool             `json:"hasConfiguredProviders"`
		APIKeys                []map[string]any `json:"apiKeys"`
		ExecutableModels       []map[string]any `json:"executableModels"`
	}
	if err := json.Unmarshal(recSave.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("decode saveResp: %v", err)
	}
	if !saveResp.AiRouterConfigured || !saveResp.HasConfiguredProviders {
		t.Fatalf("expected airouterConfigured=true and hasConfiguredProviders=true, got %+v", saveResp)
	}
	if len(saveResp.ExecutableModels) == 0 {
		t.Fatalf("expected executableModels to be populated after AiRouter key save")
	}
	for _, em := range saveResp.ExecutableModels {
		if em["executable"] != true {
			t.Fatalf("expected model %v to be executable via AiRouter", em["key"])
		}
	}

	// Verify masked secret is returned and raw secret is NOT leaked
	if strings.Contains(recSave.Body.String(), "sk-airouter-user-secret-9999") {
		t.Fatalf("raw API key leaked in response body!")
	}

	// 2. Create a conversation
	convBody, _ := json.Marshal(map[string]any{
		"projectId":  "proj_genesis01",
		"title":      "AiRouter Task Routing Test",
		"providerId": "auto",
		"modelId":    "auto",
	})
	reqConv := httptest.NewRequest(http.MethodPost, "/api/v1/conversations", bytes.NewReader(convBody))
	reqConv.Header.Set("X-Koda-Operator-Token", "test-op-token")
	reqConv.Header.Set("Content-Type", "application/json")
	recConv := httptest.NewRecorder()
	handler.ServeHTTP(recConv, reqConv)
	if recConv.Code != http.StatusCreated && recConv.Code != http.StatusOK {
		t.Fatalf("create conversation failed: %d %s", recConv.Code, recConv.Body.String())
	}
	var convResp map[string]any
	_ = json.Unmarshal(recConv.Body.Bytes(), &convResp)
	convID, _ := convResp["id"].(string)
	if convID == "" {
		if inner, ok := convResp["conversation"].(map[string]any); ok {
			convID, _ = inner["id"].(string)
		}
	}
	if convID == "" {
		t.Fatalf("missing conversation id in %s", recConv.Body.String())
	}

	// 3. Send a coding prompt in auto mode (with 0 wallet balance & no FX!)
	chat1Body, _ := json.Marshal(map[string]any{
		"prompt":         "Debug this golang concurrency function and refactor the API endpoint",
		"conversationId": convID,
		"mode":           "auto",
	})
	reqChat1 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(chat1Body))
	reqChat1.Header.Set("X-Koda-Operator-Token", "test-op-token")
	reqChat1.Header.Set("Content-Type", "application/json")
	recChat1 := httptest.NewRecorder()
	handler.ServeHTTP(recChat1, reqChat1)
	if recChat1.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/chat without Koda Pay, got %d: %s", recChat1.Code, recChat1.Body.String())
	}
	var chat1Resp struct {
		Model    string `json:"model"`
		Provider string `json:"provider"`
		Response string `json:"response"`
		Decision struct {
			TaskIntent string `json:"taskIntent"`
		} `json:"decision"`
	}
	if err := json.Unmarshal(recChat1.Body.Bytes(), &chat1Resp); err != nil {
		t.Fatalf("decode chat1Resp: %v", err)
	}
	if chat1Resp.Decision.TaskIntent != "coding" {
		t.Fatalf("expected coding intent, got %q", chat1Resp.Decision.TaskIntent)
	}
	if !strings.Contains(chat1Resp.Response, "Routed via AiRouter") {
		t.Fatalf("expected response from mock AiRouter, got %q", chat1Resp.Response)
	}

	// 4. Send a simple general prompt in auto mode -> should pick a different fast/low-cost model
	chat2Body, _ := json.Marshal(map[string]any{
		"prompt":         "Hello there",
		"conversationId": convID,
		"mode":           "auto",
	})
	reqChat2 := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(chat2Body))
	reqChat2.Header.Set("X-Koda-Operator-Token", "test-op-token")
	reqChat2.Header.Set("Content-Type", "application/json")
	recChat2 := httptest.NewRecorder()
	handler.ServeHTTP(recChat2, reqChat2)
	if recChat2.Code != http.StatusOK {
		t.Fatalf("expected 200 on second /api/chat, got %d: %s", recChat2.Code, recChat2.Body.String())
	}
	t.Logf("chat2 response: %s", recChat2.Body.String())

	mu.Lock()
	defer mu.Unlock()
	if len(capturedModels) != 2 {
		t.Fatalf("expected 2 AiRouter completions, got %d (%v)", len(capturedModels), capturedModels)
	}
	if capturedModels[0] == capturedModels[1] {
		t.Fatalf("expected task-based routing to choose different models for coding vs simple greeting, both chose %q", capturedModels[0])
	}
	for _, authHdr := range capturedAuth {
		if authHdr != "Bearer sk-airouter-user-secret-9999" {
			t.Fatalf("expected user's AiRouter key in Authorization header, got %q", authHdr)
		}
	}
}
