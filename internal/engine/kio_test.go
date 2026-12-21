package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
)

func newTestRegistryWithAdapters(adapters map[string]provider.ProviderAdapter) *provider.Registry {
	reg := provider.NewRegistry(config.Config{}, nil)
	for id, ad := range adapters {
		reg.RegisterAdapter(id, ad)
	}
	return reg
}

// mockSpecialistAdapter simulates an authenticated AI provider for zero-cost offline test verification.
type mockSpecialistAdapter struct {
	providerID     string
	supportedModel string
	invokedModel   string
	invokedCount   int32
	simulateDelay  time.Duration
	failWith       error
	responseChunk  string
}

func (m *mockSpecialistAdapter) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:             m.providerID,
		Name:           "Mock Specialist " + m.providerID,
		AuthConfigured: true,
	}
}

func (m *mockSpecialistAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	if m.supportedModel != "" && modelID != m.supportedModel {
		return domain.ModelSpec{}, false
	}
	return domain.ModelSpec{
		ID:          modelID,
		DisplayName: modelID,
	}, true
}

func (m *mockSpecialistAdapter) StreamCompletion(ctx context.Context, req provider.CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	atomic.AddInt32(&m.invokedCount, 1)
	m.invokedModel = req.ModelID

	if m.failWith != nil {
		return false, m.failWith
	}

	if m.simulateDelay > 0 {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(m.simulateDelay):
		}
	}

	reply := m.responseChunk
	if reply == "" {
		reply = fmt.Sprintf("Verified deliverable produced by %s/%s for prompt.", req.ProviderID, req.ModelID)
	}

	if onDelta != nil {
		_ = onDelta(reply)
	}

	return true, nil
}

// 1. Simple General Conversation -> Google Gemini 3.5 Flash
func TestKIO_1_SimpleGeneralConversation(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Hello Koda, how are you doing today?"
	intent, comp := router.AnalyzeIntent(prompt, 0)

	if intent != IntentGeneral {
		t.Fatalf("expected IntentGeneral, got %s", intent)
	}
	if comp != ComplexityLow {
		t.Fatalf("expected ComplexityLow, got %s", comp)
	}

	decision, err := router.SelectModel(context.Background(), intent, comp, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderGemini || decision.SelectedModel != ModelGeminiFlash {
		t.Fatalf("expected %s/%s, got %s/%s", ProviderGemini, ModelGeminiFlash, decision.SelectedProvider, decision.SelectedModel)
	}
}

// 2. Research Request -> Perplexity Sonar Pro
func TestKIO_2_ResearchRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Search the web and find research papers and citations on quantum computing error correction."
	intent, _ := router.AnalyzeIntent(prompt, 0)

	if intent != IntentResearch {
		t.Fatalf("expected IntentResearch, got %s", intent)
	}

	decision, err := router.SelectModel(context.Background(), intent, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderPerplexity || decision.SelectedModel != ModelSonarPro {
		t.Fatalf("expected %s/%s, got %s/%s", ProviderPerplexity, ModelSonarPro, decision.SelectedProvider, decision.SelectedModel)
	}
}

// 3. Website Design Request -> Anthropic Claude Haiku 5.5
func TestKIO_3_WebsiteDesignRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Design a modern UI dashboard with CSS grid layout, responsive typography, and dark theme palette."
	intent, _ := router.AnalyzeIntent(prompt, 0)

	if intent != IntentDesign {
		t.Fatalf("expected IntentDesign, got %s", intent)
	}

	decision, err := router.SelectModel(context.Background(), intent, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderClaude || decision.SelectedModel != ModelClaudeHaiku {
		t.Fatalf("expected %s/%s, got %s/%s", ProviderClaude, ModelClaudeHaiku, decision.SelectedProvider, decision.SelectedModel)
	}
}

// 4. Programming Request -> OpenAI GPT-4.1
func TestKIO_4_ProgrammingRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Write a high-performance Go function implementing Raft leader election with mutexes and goroutines."
	intent, _ := router.AnalyzeIntent(prompt, 0)

	if intent != IntentCoding {
		t.Fatalf("expected IntentCoding, got %s", intent)
	}

	decision, err := router.SelectModel(context.Background(), intent, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderChatGPT || decision.SelectedModel != ModelGPT41 {
		t.Fatalf("expected %s/%s, got %s/%s", ProviderChatGPT, ModelGPT41, decision.SelectedProvider, decision.SelectedModel)
	}
}

// 5. Mathematics Request -> DeepSeek V4.1 Flash
func TestKIO_5_MathematicsRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Calculate the mathematical proof and solve the recurrence equation for algorithm complexity."
	intent, _ := router.AnalyzeIntent(prompt, 0)

	if intent != IntentMathLogic {
		t.Fatalf("expected IntentMathLogic, got %s", intent)
	}

	decision, err := router.SelectModel(context.Background(), intent, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderDeepSeek || decision.SelectedModel != ModelDeepSeekFlash {
		t.Fatalf("expected %s/%s, got %s/%s", ProviderDeepSeek, ModelDeepSeekFlash, decision.SelectedProvider, decision.SelectedModel)
	}
}

// 6. Ambiguous Multi-Intent Request (Level 2 AI Classification)
func TestKIO_6_AmbiguousMultiIntentRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	prompt := "Maybe research some data, or maybe write a quick script or calculate something, compare and help me decide."
	if !router.IsAmbiguous(prompt) {
		t.Fatalf("expected prompt to be detected as ambiguous")
	}

	// Mock classification response from Gemini 3.5 Flash
	mockClassifier := &mockSpecialistAdapter{
		providerID:     ProviderGemini,
		supportedModel: ModelGeminiFlash,
		responseChunk: `{
			"primary_intent": "coding",
			"secondary_intents": ["research", "math_logic"],
			"complexity": "medium",
			"required_capabilities": ["coding", "research"],
			"required_specialists": ["gpt-4.1", "sonar-pro", "unsupported-model-999"],
			"collaboration_necessary": true,
			"research_necessary": true,
			"planning_necessary": true,
			"confidence": 0.94,
			"reasoning": "Primary request involves script implementation after researching options."
		}`,
	}

	classification, err := router.ClassifyIntentAI(context.Background(), prompt, mockClassifier)
	if err != nil {
		t.Fatalf("ClassifyIntentAI failed: %v", err)
	}

	if classification.PrimaryIntent != IntentCoding {
		t.Fatalf("expected PrimaryIntent 'coding', got %s", classification.PrimaryIntent)
	}

	// Verify unsupported model IDs are strictly filtered out
	for _, spec := range classification.RequiredSpecialists {
		if !IsPermittedModel(spec) {
			t.Fatalf("unsupported specialist %q was not filtered out", spec)
		}
	}
	if len(classification.RequiredSpecialists) != 2 {
		t.Fatalf("expected 2 permitted specialists, got %d: %v", len(classification.RequiredSpecialists), classification.RequiredSpecialists)
	}

	intent, comp, returnedClass := router.AnalyzeIntentHybrid(context.Background(), prompt, 0, mockClassifier)
	if intent != IntentCoding || comp != ComplexityMedium || returnedClass == nil {
		t.Fatalf("AnalyzeIntentHybrid did not adopt Level 2 AI classification")
	}
}

// 7. Complex Multi-Specialist Request (Level 3 Dynamic DAG Planning)
func TestKIO_7_ComplexMultiSpecialistRequest(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)
	planner := NewTaskPlanner(router)

	prompt := "Build an end-to-end full stack system: research competitors, design the website UI, and implement in Go."
	task, err := planner.PlanGoal(context.Background(), "user-test-1", prompt, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("PlanGoal failed: %v", err)
	}

	if task.Intent != IntentComplexProject {
		t.Fatalf("expected IntentComplexProject, got %s", task.Intent)
	}

	if len(task.Stages) != 5 {
		t.Fatalf("expected 5 dynamic stages, got %d", len(task.Stages))
	}

	// Stage 1: Research (Perplexity Sonar Pro)
	if task.Stages[0].AssignedModel != ModelSonarPro || len(task.Stages[0].DependsOn) != 0 {
		t.Fatalf("stage 1 invalid: %s (deps: %v)", task.Stages[0].AssignedModel, task.Stages[0].DependsOn)
	}

	// Stage 2: DeepSeek Logic Analysis (Depends on Stage 1)
	stg1ID := task.Stages[0].ID
	if task.Stages[1].AssignedModel != ModelDeepSeekFlash || len(task.Stages[1].DependsOn) != 1 || task.Stages[1].DependsOn[0] != stg1ID {
		t.Fatalf("stage 2 invalid dependencies: %v", task.Stages[1].DependsOn)
	}

	// Stage 3: Claude UI Design (Depends on Stage 1 - runs parallel with Stage 2)
	if task.Stages[2].AssignedModel != ModelClaudeHaiku || len(task.Stages[2].DependsOn) != 1 || task.Stages[2].DependsOn[0] != stg1ID {
		t.Fatalf("stage 3 invalid dependencies: %v", task.Stages[2].DependsOn)
	}
	if task.Stages[1].Strategy != "parallel" || task.Stages[2].Strategy != "parallel" {
		t.Fatalf("expected parallel strategy for stages 2 and 3")
	}

	// Stage 4: GPT-4.1 Implementation (Depends on both Stage 2 & Stage 3)
	stg2ID := task.Stages[1].ID
	stg3ID := task.Stages[2].ID
	if task.Stages[3].AssignedModel != ModelGPT41 || len(task.Stages[3].DependsOn) != 2 {
		t.Fatalf("stage 4 invalid: expected dependencies on both stage 2 and 3, got: %v", task.Stages[3].DependsOn)
	}
	if task.Stages[3].DependsOn[0] != stg2ID || task.Stages[3].DependsOn[1] != stg3ID {
		t.Fatalf("stage 4 deps mismatch")
	}

	// Stage 5: Synthesis (Gemini 3.5 Flash)
	if task.Stages[4].AssignedModel != ModelGeminiFlash {
		t.Fatalf("stage 5 invalid model: %s", task.Stages[4].AssignedModel)
	}
}

// 8. Parallel Execution Verification
func TestKIO_8_ParallelExecution(t *testing.T) {
	stg1ID := generateStageID(1)
	stg2ID := generateStageID(2)
	stg3ID := generateStageID(3)

	var runningConcurrent int32
	var maxConcurrent int32

	mockAd := &mockSpecialistAdapter{
		providerID: "sandbox",
		simulateDelay: 50 * time.Millisecond,
	}

	provReg := newTestRegistryWithAdapters(map[string]provider.ProviderAdapter{
		"sandbox":    mockAd,
		"perplexity": mockAd,
		"claude":     mockAd,
		"deepseek":   mockAd,
		"chatgpt":    mockAd,
		"gemini":     mockAd,
	})

	caps := NewCapabilityRegistry()
	provAPI := NewUnifiedProviderAPI(provReg, caps)
	policy := NewPolicyEngine(DefaultSafetyLimits())
	tools := NewToolRegistry(nil)
	browser := NewBrowserManager()
	eval := NewDeterministicEvaluator(10)
	repo := NewMemoryTaskRepository()

	orc := NewOrchestrator(policy, tools, browser, caps, provAPI, nil, eval, repo)

	// Custom tool that tracks concurrent execution count
	tools.Register(EngineTool{
		ID:   "workspace.track_concurrency",
		Tier: Tier0ReadOnly,
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			cur := atomic.AddInt32(&runningConcurrent, 1)
			for {
				old := atomic.LoadInt32(&maxConcurrent)
				if cur <= old || atomic.CompareAndSwapInt32(&maxConcurrent, old, cur) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			atomic.AddInt32(&runningConcurrent, -1)
			return "tracked", nil
		},
	})

	task := &TaskRecord{
		ID:     "task-par-1",
		UserID: "user-test",
		Goal:   "Execute parallel workflows",
		Status: StatusCreated,
		Stages: []TaskStage{
			{
				ID:               stg1ID,
				StageNumber:      1,
				Title:            "Root Stage",
				AssignedProvider: "sandbox",
				AssignedModel:    ModelDiagnosticSandbox,
				DependsOn:        []string{},
				Status:           StatusCreated,
			},
			{
				ID:               stg2ID,
				StageNumber:      2,
				Title:            "Parallel Branch A",
				AssignedProvider: "sandbox",
				AssignedModel:    ModelDiagnosticSandbox,
				DependsOn:        []string{stg1ID},
				Strategy:         "parallel",
				Tools:            []string{"workspace.track_concurrency"},
				Status:           StatusCreated,
			},
			{
				ID:               stg3ID,
				StageNumber:      3,
				Title:            "Parallel Branch B",
				AssignedProvider: "sandbox",
				AssignedModel:    ModelDiagnosticSandbox,
				DependsOn:        []string{stg1ID},
				Strategy:         "parallel",
				Tools:            []string{"workspace.track_concurrency"},
				Status:           StatusCreated,
			},
		},
	}

	orc.RegisterTask(task)
	err := orc.ExecuteTask(context.Background(), task.ID, nil)
	if err != nil {
		t.Fatalf("ExecuteTask failed: %v", err)
	}

	finalTask, _ := orc.GetTask(task.ID)
	if finalTask.Status != StatusCompleted {
		t.Fatalf("expected task status completed, got %s", finalTask.Status)
	}

	if atomic.LoadInt32(&maxConcurrent) < 2 {
		t.Fatalf("expected at least 2 parallel stages executing concurrently, got max: %d", maxConcurrent)
	}
}

// 9. Sequential Execution with Context Chaining
func TestKIO_9_SequentialExecution(t *testing.T) {
	stg1ID := generateStageID(1)
	stg2ID := generateStageID(2)

	var stage2ReceivedContext string

	mockStage1 := &mockSpecialistAdapter{
		providerID:    "sandbox",
		responseChunk: "KEY_OUTPUT_ARTIFACT_STAGE_1",
	}

	mockStage2 := &mockSpecialistAdapter{
		providerID: "sandbox",
	}

	provReg := newTestRegistryWithAdapters(map[string]provider.ProviderAdapter{
		"sandbox": mockStage1,
	})

	caps := NewCapabilityRegistry()
	provAPI := NewUnifiedProviderAPI(provReg, caps)
	policy := NewPolicyEngine(DefaultSafetyLimits())
	tools := NewToolRegistry(nil)
	browser := NewBrowserManager()
	eval := NewDeterministicEvaluator(10)
	repo := NewMemoryTaskRepository()

	orc := NewOrchestrator(policy, tools, browser, caps, provAPI, nil, eval, repo)

	task := &TaskRecord{
		ID:     "task-seq-1",
		UserID: "user-test",
		Goal:   "Verify sequential context passing",
		Status: StatusCreated,
		Stages: []TaskStage{
			{
				ID:               stg1ID,
				StageNumber:      1,
				Title:            "Stage 1 Producer",
				AssignedProvider: "sandbox",
				AssignedModel:    ModelDiagnosticSandbox,
				DependsOn:        []string{},
				Status:           StatusCreated,
			},
			{
				ID:               stg2ID,
				StageNumber:      2,
				Title:            "Stage 2 Consumer",
				AssignedProvider: "sandbox",
				AssignedModel:    ModelDiagnosticSandbox,
				DependsOn:        []string{stg1ID},
				Status:           StatusCreated,
			},
		},
	}

	orc.RegisterTask(task)
	err := orc.ExecuteTask(context.Background(), task.ID, nil)
	if err != nil {
		t.Fatalf("ExecuteTask failed: %v", err)
	}

	finalTask, _ := orc.GetTask(task.ID)
	stage2ReceivedContext = finalTask.Stages[1].InputContext

	if !strings.Contains(stage2ReceivedContext, "KEY_OUTPUT_ARTIFACT_STAGE_1") {
		t.Fatalf("Stage 2 did not receive Stage 1 deliverable in InputContext: %s", stage2ReceivedContext)
	}
	_ = mockStage2
}

// 10. Provider Unavailable in Manual Mode
func TestKIO_10_ProviderUnavailable(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	// Degrade Claude provider health
	caps.SetProviderHealth(ProviderClaude, false)

	_, err := router.SelectModel(context.Background(), IntentDesign, ComplexityMedium, ModeManual, ProviderClaude, ModelClaudeHaiku)
	if err == nil {
		t.Fatalf("expected error for unavailable provider in manual mode, got nil")
	}
	if !errors.Is(err, ErrManualProviderUnavailable) {
		t.Fatalf("expected ErrManualProviderUnavailable, got: %v", err)
	}
}

// 11. Invalid Model ID
func TestKIO_11_InvalidModelID(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	_, err := router.SelectModel(context.Background(), IntentCoding, ComplexityMedium, ModeManual, ProviderChatGPT, "non-existent-gpt-model-id")
	if err == nil {
		t.Fatalf("expected error for non-existent model, got nil")
	}
	if !errors.Is(err, ErrManualModelNotFound) {
		t.Fatalf("expected ErrManualModelNotFound, got: %v", err)
	}
}

// 12. AiRouter Authentication Failure Validation
func TestKIO_12_AiRouterAuthenticationFailure(t *testing.T) {
	adapter := provider.NewAiRouterAdapter("", "", nil)

	// Blank key should immediately fail validation
	err := adapter.ValidateKey(context.Background(), "")
	if err == nil {
		t.Fatalf("expected error validating blank key, got nil")
	}

	// Malformed key prefix
	err = adapter.ValidateKey(context.Background(), "invalid-random-key-string")
	if err == nil {
		t.Fatalf("expected error validating invalid key, got nil")
	}
}

// 13. Manual Model Selection Honored Unaltered
func TestKIO_13_ManualModelSelection(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	// User explicitly selects Claude Haiku for a coding prompt
	decision, err := router.SelectModel(context.Background(), IntentCoding, ComplexityHigh, ModeManual, ProviderClaude, ModelClaudeHaiku)
	if err != nil {
		t.Fatalf("SelectModel failed: %v", err)
	}

	if decision.SelectedProvider != ProviderClaude || decision.SelectedModel != ModelClaudeHaiku {
		t.Fatalf("manual selection was not honored: got %s/%s", decision.SelectedProvider, decision.SelectedModel)
	}
}

// 14. Autonomous Model Selection Scoring
func TestKIO_14_AutonomousModelSelection(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	// Autonomous mode without manual provider/model
	decCoding, err := router.SelectModel(context.Background(), IntentCoding, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil || decCoding.SelectedModel != ModelGPT41 {
		t.Fatalf("expected GPT-4.1 for coding, got: %s (err: %v)", decCoding.SelectedModel, err)
	}

	decResearch, err := router.SelectModel(context.Background(), IntentResearch, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil || decResearch.SelectedModel != ModelSonarPro {
		t.Fatalf("expected Sonar Pro for research, got: %s (err: %v)", decResearch.SelectedModel, err)
	}

	decDesign, err := router.SelectModel(context.Background(), IntentDesign, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil || decDesign.SelectedModel != ModelClaudeHaiku {
		t.Fatalf("expected Claude Haiku for design, got: %s (err: %v)", decDesign.SelectedModel, err)
	}

	decMath, err := router.SelectModel(context.Background(), IntentMathLogic, ComplexityHigh, ModeAutonomous, "", "")
	if err != nil || decMath.SelectedModel != ModelDeepSeekFlash {
		t.Fatalf("expected DeepSeek V4.1 Flash for math, got: %s (err: %v)", decMath.SelectedModel, err)
	}

	decGeneral, err := router.SelectModel(context.Background(), IntentGeneral, ComplexityLow, ModeAutonomous, "", "")
	if err != nil || decGeneral.SelectedModel != ModelGeminiFlash {
		t.Fatalf("expected Gemini 3.5 Flash for general conversation, got: %s (err: %v)", decGeneral.SelectedModel, err)
	}
}

// 15. Exact Selected-Model versus Invoked-Model Consistency (No Silent Fallback or Substitution)
func TestKIO_15_ExactSelectedVsInvokedModelConsistency(t *testing.T) {
	mockGPT := &mockSpecialistAdapter{providerID: "chatgpt", supportedModel: ModelGPT41}
	mockClaude := &mockSpecialistAdapter{providerID: "claude", supportedModel: ModelClaudeHaiku}
	mockGemini := &mockSpecialistAdapter{providerID: "gemini", supportedModel: ModelGeminiFlash}
	mockPerplexity := &mockSpecialistAdapter{providerID: "perplexity", supportedModel: ModelSonarPro}
	mockDeepSeek := &mockSpecialistAdapter{providerID: "deepseek", supportedModel: ModelDeepSeekFlash}

	provReg := newTestRegistryWithAdapters(map[string]provider.ProviderAdapter{
		ProviderChatGPT:    mockGPT,
		ProviderClaude:     mockClaude,
		ProviderGemini:     mockGemini,
		ProviderPerplexity: mockPerplexity,
		ProviderDeepSeek:   mockDeepSeek,
	})

	caps := NewCapabilityRegistry()
	provAPI := NewUnifiedProviderAPI(provReg, caps)

	// Test each permitted model
	tests := []struct {
		providerID   string
		modelID      string
		adapter      *mockSpecialistAdapter
	}{
		{ProviderChatGPT, ModelGPT41, mockGPT},
		{ProviderClaude, ModelClaudeHaiku, mockClaude},
		{ProviderGemini, ModelGeminiFlash, mockGemini},
		{ProviderPerplexity, ModelSonarPro, mockPerplexity},
		{ProviderDeepSeek, ModelDeepSeekFlash, mockDeepSeek},
	}

	for _, tc := range tests {
		t.Run(tc.providerID+"/"+tc.modelID, func(t *testing.T) {
			req := ProviderRequest{
				ProviderID: tc.providerID,
				ModelID:    tc.modelID,
				Messages: []domain.Message{
					{Role: domain.RoleUser, Content: "Hello"},
				},
				NoSandboxFallback: true,
			}

			resp, err := provAPI.ExecuteTurn(context.Background(), req)
			if err != nil {
				t.Fatalf("ExecuteTurn failed: %v", err)
			}

			// Verify that the exact model invoked upstream matches the selected model
			if resp.ModelID != tc.modelID {
				t.Fatalf("model mismatch: requested %s, response claimed %s", tc.modelID, resp.ModelID)
			}
			if tc.adapter.invokedModel != tc.modelID {
				t.Fatalf("upstream adapter received wrong model: expected %s, received %s", tc.modelID, tc.adapter.invokedModel)
			}
		})
	}
}

// 16. Disambiguation and Anti-Silent Substitution Verification
func TestKIO_16_DisambiguationAndAntiSilentSubstitution(t *testing.T) {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)

	// 1. General conversation / explanation prompt must route to Gemini 3.5 Flash
	genPrompt := "Explain Koda's capabilities and how it chooses AI models."
	genIntent, _ := router.AnalyzeIntent(genPrompt, 0)
	if genIntent != IntentGeneral {
		t.Fatalf("expected IntentGeneral for capabilities explanation, got: %s", genIntent)
	}
	genDecision, err := router.SelectModel(context.Background(), genIntent, ComplexityLow, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed for IntentGeneral: %v", err)
	}
	if genDecision.SelectedProvider != ProviderGemini || genDecision.SelectedModel != ModelGeminiFlash {
		t.Fatalf("expected %s/%s for general explanation, got: %s/%s", ProviderGemini, ModelGeminiFlash, genDecision.SelectedProvider, genDecision.SelectedModel)
	}

	// 2. Landing page prompt must route to Claude Haiku 5.5
	designPrompt := "Design a landing page for our new SaaS product."
	designIntent, _ := router.AnalyzeIntent(designPrompt, 0)
	if designIntent != IntentDesign {
		t.Fatalf("expected IntentDesign for landing page prompt, got: %s", designIntent)
	}
	designDecision, err := router.SelectModel(context.Background(), designIntent, ComplexityMedium, ModeAutonomous, "", "")
	if err != nil {
		t.Fatalf("SelectModel failed for IntentDesign: %v", err)
	}
	if designDecision.SelectedProvider != ProviderClaude || designDecision.SelectedModel != ModelClaudeHaiku {
		t.Fatalf("expected %s/%s for landing page, got: %s/%s", ProviderClaude, ModelClaudeHaiku, designDecision.SelectedProvider, designDecision.SelectedModel)
	}

	// 3. Silent Substitution Rejection:
	// If required model for design (Claude Haiku 5.5) is disallowed or disabled, router MUST return an error
	// and never silently substitute another model or fall back to sandbox.
	_, subErr := router.SelectModelWithFilter(context.Background(), IntentDesign, ComplexityMedium, ModeAutonomous, "", "", func(provID, modID string) bool {
		// Simulate Claude being disabled
		return provID != ProviderClaude
	})
	if subErr == nil {
		t.Fatalf("expected error when required model is unavailable, but got nil")
	}
	if !strings.Contains(subErr.Error(), "silent substitution is disabled") {
		t.Fatalf("expected error to enforce no silent substitution, got: %v", subErr)
	}
}
