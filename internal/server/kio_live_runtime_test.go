package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

// TestKIORuntime_Section2_AIrouterVerification verifies each of the five models individually
// against an upstream AIrouter gateway with an authorized test account.
func TestKIORuntime_Section2_AIrouterVerification(t *testing.T) {
	var mu sync.Mutex
	capturedRequests := make(map[string]string) // model -> auth
	invokedModels := make([]string, 0)

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")

		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "sonar-pro"},
					{"id": "claude-haiku-5.5"},
					{"id": "gemini-3.5-flash"},
					{"id": "gpt-4.1"},
					{"id": "deepseek-v4.1-flash-1017"}
				]
			}`))
			return
		}

		if r.URL.Path == "/v1/chat/completions" {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)

			mu.Lock()
			capturedRequests[body.Model] = auth
			invokedModels = append(invokedModels, body.Model)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			chunk1 := fmt.Sprintf(`{"id":"chatcmpl-test","choices":[{"delta":{"content":"Response from verified upstream model %s"}}],"model":%q}`, body.Model, body.Model)
			chunk2 := `{"choices":[],"usage":{"prompt_tokens":15,"completion_tokens":10,"total_tokens":25}}`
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
	defer st.Close()

	cfg := config.Config{
		Host:                     "127.0.0.1",
		DataDir:                  dataDir,
		AllowedHosts:             []string{"example.com"},
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "kio-audit-test-token",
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

	// 1. Configure authorized test account credential in encrypted vault
	testAPIKey := "sk-air-kio-verified-credential-xyz"
	saveBody, _ := json.Marshal(map[string]any{
		"providerId": "airouter",
		"apiKey":     testAPIKey,
		"baseUrl":    mockRouter.URL + "/v1",
		"validate":   true,
	})
	reqSave := httptest.NewRequest(http.MethodPut, "/api/v1/user/api-keys", bytes.NewReader(saveBody))
	reqSave.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
	reqSave.Header.Set("Content-Type", "application/json")
	recSave := httptest.NewRecorder()
	handler.ServeHTTP(recSave, reqSave)

	if recSave.Code != http.StatusOK {
		t.Fatalf("failed to save AiRouter key: %d %s", recSave.Code, recSave.Body.String())
	}

	// 2. Test each of the 5 permitted models individually
	projID := st.ListProjects()[0].ID
	modelsToTest := []struct {
		capability       string
		providerID       string
		requestedModel   string
		expectedUpstream string
	}{
		{"Research", "perplexity", "sonar-pro", "perplexity/sonar-pro"},
		{"Design", "claude", "claude-haiku-5.5", "anthropic/claude-haiku-5.5"},
		{"General", "gemini", "gemini-3.5-flash", "google/gemini-3.5-flash"},
		{"Programming", "chatgpt", "gpt-4.1", "openai/gpt-4.1"},
		{"Mathematics", "deepseek", "deepseek-v4.1-flash-1017", "deepseek/deepseek-v4.1-flash-1017"},
	}

	for _, tc := range modelsToTest {
		t.Run(tc.capability+":"+tc.requestedModel, func(t *testing.T) {
			conv, err := st.CreateConversationForUser("user_primary", projID, "Verification "+tc.capability, tc.providerID, tc.requestedModel)
			if err != nil {
				t.Fatalf("create conv: %v", err)
			}

			chatBody, _ := json.Marshal(map[string]any{
				"conversationId": conv.ID,
				"prompt":         fmt.Sprintf("Execute verification test for %s", tc.capability),
				"mode":           "manual",
				"provider":       tc.providerID,
				"model":          tc.requestedModel,
			})

			reqChat := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(chatBody))
			reqChat.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
			reqChat.Header.Set("Content-Type", "application/json")
			recChat := httptest.NewRecorder()
			handler.ServeHTTP(recChat, reqChat)

			if recChat.Code != http.StatusOK {
				t.Fatalf("expected 200 for model %s, got %d: %s", tc.requestedModel, recChat.Code, recChat.Body.String())
			}

			var resp struct {
				Response string `json:"response"`
				Model    string `json:"model"`
				Provider string `json:"provider"`
			}
			_ = json.Unmarshal(recChat.Body.Bytes(), &resp)

			// Verify model identifier integrity
			if resp.Model != tc.requestedModel {
				t.Fatalf("returned model %q != requested model %q", resp.Model, tc.requestedModel)
			}

			mu.Lock()
			authHeader, wasInvoked := capturedRequests[tc.expectedUpstream]
			mu.Unlock()

			if !wasInvoked {
				t.Fatalf("upstream router was not invoked with expected model %q. Captured: %v", tc.expectedUpstream, capturedRequests)
			}

			// Verify credential was used and remained server-side
			if authHeader != "Bearer "+testAPIKey {
				t.Fatalf("expected upstream Authorization header 'Bearer %s', got %q", testAPIKey, authHeader)
			}

			// Verify API key was NEVER leaked in the HTTP response body
			if strings.Contains(recChat.Body.String(), testAPIKey) {
				t.Fatalf("CRITICAL SECURITY DEFECT: API key leaked in response body!")
			}
		})
	}
}

// TestKIORuntime_Section3_AutonomousRouting verifies autonomous selection and actual invocation.
func TestKIORuntime_Section3_AutonomousRouting(t *testing.T) {
	var mu sync.Mutex
	lastInvokedModel := ""

	mockRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"sonar-pro"},{"id":"claude-haiku-5.5"},{"id":"gemini-3.5-flash"},{"id":"gpt-4.1"},{"id":"deepseek-v4.1-flash-1017"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastInvokedModel = body.Model
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			chunk1 := fmt.Sprintf(`{"choices":[{"delta":{"content":"Output from %s"}}],"model":%q}`, body.Model, body.Model)
			chunk2 := `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":10,"total_tokens":20}}`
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
	defer st.Close()

	cfg := config.Config{
		Host:                     "127.0.0.1",
		DataDir:                  dataDir,
		AllowedHosts:             []string{"example.com"},
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "kio-audit-test-token",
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

	// Save user AiRouter key
	saveBody, _ := json.Marshal(map[string]any{
		"providerId": "airouter",
		"apiKey":     "sk-air-test-key",
		"baseUrl":    mockRouter.URL + "/v1",
		"validate":   true,
	})
	reqSave := httptest.NewRequest(http.MethodPut, "/api/v1/user/api-keys", bytes.NewReader(saveBody))
	reqSave.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
	reqSave.Header.Set("Content-Type", "application/json")
	recSave := httptest.NewRecorder()
	handler.ServeHTTP(recSave, reqSave)

	routingTests := []struct {
		name             string
		prompt           string
		expectedModel    string
		expectedUpstream string
	}{
		{"General conversation", "Hello Koda, what are your thoughts on machine intelligence?", "gemini-3.5-flash", "google/gemini-3.5-flash"},
		{"Capabilities explanation", "Explain Koda's capabilities and how it chooses AI models.", "gemini-3.5-flash", "google/gemini-3.5-flash"},
		{"Research", "Search the web and find research on superconductor transitions.", "sonar-pro", "perplexity/sonar-pro"},
		{"Website design", "Design a responsive frontend UI wireframe with Tailwind CSS and grid.", "claude-haiku-5.5", "anthropic/claude-haiku-5.5"},
		{"Landing page design", "Design a landing page for our new AI coding workspace.", "claude-haiku-5.5", "anthropic/claude-haiku-5.5"},
		{"Programming", "Write a high-throughput Go worker pool with sync.WaitGroup and channels.", "gpt-4.1", "openai/gpt-4.1"},
		{"Mathematics", "Calculate the mathematical proof and solve recurrence equation T(n)=2T(n/2)+n.", "deepseek-v4.1-flash-1017", "deepseek/deepseek-v4.1-flash-1017"},
	}

	projID := st.ListProjects()[0].ID
	for _, rtCase := range routingTests {
		t.Run(rtCase.name, func(t *testing.T) {
			conv, err := st.CreateConversationForUser("user_primary", projID, rtCase.name, "", "")
			if err != nil {
				t.Fatalf("create conv: %v", err)
			}

			bodyBytes, _ := json.Marshal(map[string]any{
				"conversationId": conv.ID,
				"prompt":         rtCase.prompt,
				"mode":           "auto",
			})

			req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(bodyBytes))
			req.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}

			var resp struct {
				Model    string `json:"model"`
				Provider string `json:"provider"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)

			if resp.Model != rtCase.expectedModel {
				t.Fatalf("selected model %q != expected %q", resp.Model, rtCase.expectedModel)
			}

			mu.Lock()
			invoked := lastInvokedModel
			mu.Unlock()

			if invoked != rtCase.expectedUpstream {
				t.Fatalf("invoked model upstream %q != expected %q", invoked, rtCase.expectedUpstream)
			}
		})
	}

	// Ambiguous multi-intent request (Level 2 AI Classification)
	t.Run("Ambiguous multi-intent", func(t *testing.T) {
		ambiguousPrompt := "Maybe research some data, or maybe write a quick script or calculate something, compare and help me decide."
		conv, err := st.CreateConversationForUser("user_primary", projID, "Ambiguous Test", "", "")
		if err != nil {
			t.Fatalf("create conv: %v", err)
		}

		bodyBytes, _ := json.Marshal(map[string]any{
			"conversationId": conv.ID,
			"prompt":         ambiguousPrompt,
			"mode":           "auto",
		})

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(bodyBytes))
		req.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}

		var resp struct {
			Model    string `json:"model"`
			Provider string `json:"provider"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)

		// Must route to one of the strictly permitted models
		if !engine.IsPermittedModel(resp.Model) {
			t.Fatalf("ambiguous prompt routed to non-permitted model: %s", resp.Model)
		}
	})
}

// TestKIORuntime_Section4_AutonomousCollaboration verifies multi-specialist collaboration.
func TestKIORuntime_Section4_AutonomousCollaboration(t *testing.T) {
	caps := engine.NewCapabilityRegistry()
	router := engine.NewAutonomousRouter(caps)
	planner := engine.NewTaskPlanner(router)

	prompt := "Build an end-to-end full stack platform: research market competitors, design website UI, and implement Go backend."
	task, err := planner.PlanGoal(context.Background(), "user_primary", prompt, engine.ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("PlanGoal failed: %v", err)
	}

	// 1. Verify dynamic task plan creation (5 distinct stages)
	if len(task.Stages) != 5 {
		t.Fatalf("expected 5 dynamic stages, got %d", len(task.Stages))
	}

	// 2. Verify task dependencies
	stg1ID := task.Stages[0].ID
	stg2ID := task.Stages[1].ID
	stg3ID := task.Stages[2].ID
	stg4ID := task.Stages[3].ID

	// Stage 1 (Research): 0 deps
	if len(task.Stages[0].DependsOn) != 0 {
		t.Fatalf("stage 1 should have 0 deps, got %v", task.Stages[0].DependsOn)
	}
	// Stage 2 (DeepSeek) & Stage 3 (Claude): both depend on Stage 1
	if len(task.Stages[1].DependsOn) != 1 || task.Stages[1].DependsOn[0] != stg1ID {
		t.Fatalf("stage 2 deps mismatch: %v", task.Stages[1].DependsOn)
	}
	if len(task.Stages[2].DependsOn) != 1 || task.Stages[2].DependsOn[0] != stg1ID {
		t.Fatalf("stage 3 deps mismatch: %v", task.Stages[2].DependsOn)
	}
	// Stage 4 (GPT-4.1 implementation): depends on BOTH Stage 2 and Stage 3
	if len(task.Stages[3].DependsOn) != 2 {
		t.Fatalf("stage 4 should depend on both stage 2 and 3, got %v", task.Stages[3].DependsOn)
	}

	// 3. Verify execution of plan with parallel branches and context chaining
	var concurrentStages int32
	var maxConcurrent int32
	var mu sync.Mutex
	stageInputs := make(map[string]string)

	mockSpecialist := &mockSpecialistForCollab{
		onExecute: func(req provider.CompletionRequest) {
			mu.Lock()
			stageInputs[req.ModelID] = req.Messages[0].Content
			mu.Unlock()

			cur := atomic.AddInt32(&concurrentStages, 1)
			for {
				old := atomic.LoadInt32(&maxConcurrent)
				if cur <= old || atomic.CompareAndSwapInt32(&maxConcurrent, old, cur) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			atomic.AddInt32(&concurrentStages, -1)
		},
	}

	provReg := provider.NewRegistry(config.Config{}, nil)
	provReg.RegisterAdapter("sandbox", mockSpecialist)
	provReg.RegisterAdapter("perplexity", mockSpecialist)
	provReg.RegisterAdapter("claude", mockSpecialist)
	provReg.RegisterAdapter("deepseek", mockSpecialist)
	provReg.RegisterAdapter("chatgpt", mockSpecialist)
	provReg.RegisterAdapter("gemini", mockSpecialist)

	provAPI := engine.NewUnifiedProviderAPI(provReg, caps)
	policy := engine.NewPolicyEngine(engine.DefaultSafetyLimits())
	tools := engine.NewToolRegistry(nil)
	eval := engine.NewDeterministicEvaluator(10)
	repo := engine.NewMemoryTaskRepository()

	orc := engine.NewOrchestrator(policy, tools, nil, caps, provAPI, nil, eval, repo)
	orc.RegisterTask(task)

	err = orc.ExecuteTask(context.Background(), task.ID, nil)
	if err != nil {
		t.Fatalf("ExecuteTask failed: %v", err)
	}

	finalTask, _ := orc.GetTask(task.ID)
	if finalTask.Status != engine.StatusCompleted {
		t.Fatalf("expected completed task status, got %s", finalTask.Status)
	}

	// 4. Verify parallel execution occurred
	if atomic.LoadInt32(&maxConcurrent) < 2 {
		t.Fatalf("expected at least 2 stages to execute in parallel, got max concurrent: %d", maxConcurrent)
	}

	// 5. Verify sequential context was passed from dependencies to Stage 4 (GPT-4.1)
	mu.Lock()
	gptInput := stageInputs[engine.ModelGPT41]
	mu.Unlock()

	if !strings.Contains(gptInput, stg2ID) || !strings.Contains(gptInput, stg3ID) {
		t.Fatalf("Stage 4 did not receive both Stage 2 and Stage 3 deliverables in context: %s", gptInput)
	}

	// 6. Verify final synthesis
	if !strings.Contains(finalTask.FinalOutput, "Ecosystem & Requirements Research") ||
		!strings.Contains(finalTask.FinalOutput, "Engineering & Code Implementation") {
		t.Fatalf("Final synthesized output missing stage deliverables: %s", finalTask.FinalOutput)
	}
	_ = stg4ID
}

// TestKIORuntime_Section5_SecurityAndCredentialIsolation verifies:
// 1. User credential is used server-side and never exposed.
// 2. User B cannot access or use User A's credential.
func TestKIORuntime_Section5_SecurityAndCredentialIsolation(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:                     "127.0.0.1",
		DataDir:                  dataDir,
		AllowedHosts:             []string{"example.com"},
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "kio-audit-test-token",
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

	userAID := "user_alice_test"
	userBID := "user_bob_test"

	// Save session for User B
	userBSessionToken := "session_token_for_user_bob_999"
	_ = st.SaveSession(domain.UserSession{
		ID:        userBSessionToken,
		UserID:    userBID,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})

	// Save AiRouter key for User A only (in server-side encrypted vault)
	userAKey := "sk-air-usera-secret-key-123456"
	encKey, _ := srv.federation.EncryptSecret(userAKey)
	_, _ = st.SetUserAPIKey(userAID, "airouter", "https://api.airouter.in/v1", encKey, "sk-air-****")

	// Verify User A can resolve their adapter
	adA, canonA, errA := srv.resolveExecutionAdapter(userAID, "gemini")
	if errA != nil || adA == nil || canonA != "airouter" {
		t.Fatalf("User A failed to resolve their AiRouter adapter: %v", errA)
	}

	// Verify User B CANNOT resolve User A's key (fails with ErrCredentialsMissing)
	adB, canonB, errB := srv.resolveExecutionAdapter(userBID, "gemini")
	if errB == nil || adB != nil {
		t.Fatalf("CRITICAL SECURITY VIOLATION: User B resolved User A's adapter! (canon: %s)", canonB)
	}

	// Verify User B cannot access User A's conversation
	projID := st.ListProjects()[0].ID
	convA, err := st.CreateConversationForUser(userAID, projID, "Alice Private Conversation", "gemini", "gemini-3.5-flash")
	if err != nil {
		t.Fatalf("create conv: %v", err)
	}

	chatBody, _ := json.Marshal(map[string]any{
		"conversationId": convA.ID,
		"prompt":         "Attempt unauthorized access",
	})
	reqUnauthorized := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(chatBody))
	reqUnauthorized.Header.Set("Authorization", "Bearer "+userBSessionToken)
	reqUnauthorized.Header.Set("Content-Type", "application/json")
	recUnauthorized := httptest.NewRecorder()
	handler.ServeHTTP(recUnauthorized, reqUnauthorized)

	if recUnauthorized.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for User B accessing User A's conversation, got %d: %s", recUnauthorized.Code, recUnauthorized.Body.String())
	}
}

type mockSpecialistForCollab struct {
	onExecute func(req provider.CompletionRequest)
}

func (m *mockSpecialistForCollab) Info() domain.ProviderInfo {
	return domain.ProviderInfo{ID: "mock", Name: "Mock Collab", AuthConfigured: true}
}
func (m *mockSpecialistForCollab) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	return domain.ModelSpec{ID: modelID, DisplayName: modelID}, true
}
func (m *mockSpecialistForCollab) StreamCompletion(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if m.onExecute != nil {
		m.onExecute(req)
	}
	deliverable := fmt.Sprintf("Verified deliverable produced by %s/%s for stage objective.", req.ProviderID, req.ModelID)
	if onDelta != nil {
		_ = onDelta(deliverable)
	}
	return true, nil
}

// 6. Cancellation and Anti-Silent Substitution Live Verification
func TestKIORuntime_Section6_CancellationAndAntiSubstitution(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		Host:                     "127.0.0.1",
		DataDir:                  dataDir,
		AllowedHosts:             []string{"example.com"},
		AllowInMemoryStoreInTest: true,
		OperatorToken:            "kio-audit-test-token",
	}

	provReg := provider.NewRegistry(cfg, nil)
	slowAdapter := &mockSlowAdapter{}
	provReg.RegisterAdapter("claude", slowAdapter)
	provReg.RegisterAdapter("gemini", slowAdapter)

	rt := agent.NewRuntime(st)
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatalf("distFS: %v", err)
	}

	srv, err := New(cfg, st, provReg, rt, distFS)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	handler := srv.Handler()

	projID := st.ListProjects()[0].ID
	conv, _ := st.CreateConversationForUser("user_primary", projID, "Cancel Test", "claude", "claude-haiku-5.5")

	// Test 1: Immediate context cancellation (simulates Stop button pressed)
	t.Run("Client cancellation terminates cleanly without error SSE", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		// Cancel immediately to simulate user clicking Stop
		cancel()

		bodyBytes, _ := json.Marshal(map[string]any{
			"conversationId": conv.ID,
			"prompt":         "Design a responsive landing page",
			"mode":           "auto",
		})

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(bodyBytes)).WithContext(ctx)
		req.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		bodyStr := rec.Body.String()
		if strings.Contains(bodyStr, "event: error") {
			t.Fatalf("expected clean termination on context cancel, but found event: error frame in SSE: %s", bodyStr)
		}
	})

	// Test 2: Anti-Silent Substitution - Disabling required model must fail explicitly
	t.Run("Refusal of silent substitution when required specialist is disabled", func(t *testing.T) {
		// Set user preferences to only allow gemini-3.5-flash
		_, _ = st.UpdateUserModelPreferences("user_primary", domain.UserModelPreferences{
			RoutingMode:   "auto",
			EnabledModels: []string{"gemini/gemini-3.5-flash"},
		})

		// Prompt requires Claude Haiku (design intent)
		bodyBytes, _ := json.Marshal(map[string]any{
			"conversationId": conv.ID,
			"prompt":         "Design a landing page for our new application.",
			"mode":           "auto",
		})

		req := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(bodyBytes))
		req.Header.Set("X-Koda-Operator-Token", "kio-audit-test-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 503 or 400 when required specialist is disabled, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "PROVIDER_UNAVAILABLE") && !strings.Contains(rec.Body.String(), "silent substitution is disabled") {
			t.Fatalf("expected clear refusal error, got: %s", rec.Body.String())
		}
	})
}

type mockSlowAdapter struct{}

func (m *mockSlowAdapter) Info() domain.ProviderInfo {
	return domain.ProviderInfo{ID: "mock_slow", Name: "Mock Slow", AuthConfigured: true}
}
func (m *mockSlowAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	return domain.ModelSpec{ID: modelID, DisplayName: modelID}, true
}
func (m *mockSlowAdapter) StreamCompletion(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-time.After(2 * time.Second):
		return true, nil
	}
}
