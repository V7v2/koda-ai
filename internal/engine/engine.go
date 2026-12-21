package engine

import (
	"context"
	"fmt"
	"sync"
	"time"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

// Engine is the central brain of Koda Genesis, coordinating models, planning, tools, and safety.
type Engine struct {
	mu           sync.RWMutex
	settings     EngineSettings
	registry     *CapabilityRegistry
	router       *AutonomousRouter
	planner      *TaskPlanner
	orchestrator *Orchestrator
	tools        *ToolRegistry
	browser      *BrowserManager
	policy       *PolicyEngine
	providerAPI  *UnifiedProviderAPI
	billing      BillingAuthorizer
	evaluator    CompletionEvaluator
	repo         TaskRepository
	store        *store.Store
}

// NewEngine creates and wires the central Koda Engine.
func NewEngine(st *store.Store, provReg *provider.Registry) *Engine {
	caps := NewCapabilityRegistry()
	router := NewAutonomousRouter(caps)
	planner := NewTaskPlanner(router)
	limits := DefaultSafetyLimits()
	policy := NewPolicyEngine(limits)
	tools := NewToolRegistry(st)
	browser := NewBrowserManager()
	provAPI := NewUnifiedProviderAPI(provReg, caps)

	var repo TaskRepository
	if st != nil && st.DataDir() != "" {
		if fileRepo, err := NewFileTaskRepository(st.DataDir()); err == nil {
			repo = fileRepo
		}
	}
	if repo == nil {
		repo = NewMemoryTaskRepository()
	}

	bill := NewMockBillingAuthorizer(100000)
	eval := NewDeterministicEvaluator(20)

	orchestrator := NewOrchestrator(policy, tools, browser, caps, provAPI, bill, eval, repo)

	return &Engine{
		settings:     DefaultEngineSettings(),
		registry:     caps,
		router:       router,
		planner:      planner,
		orchestrator: orchestrator,
		tools:        tools,
		browser:      browser,
		policy:       policy,
		providerAPI:  provAPI,
		billing:      bill,
		evaluator:    eval,
		repo:         repo,
		store:        st,
	}
}

// SetBillingAuthorizer assigns a custom billing authorizer (e.g. WalletBillingAdapter).
func (e *Engine) SetBillingAuthorizer(ba BillingAuthorizer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.billing = ba
	e.orchestrator.billing = ba
}

// SetCompletionEvaluator assigns a custom completion evaluator.
func (e *Engine) SetCompletionEvaluator(eval CompletionEvaluator) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.evaluator = eval
	e.orchestrator.evaluator = eval
}

// SetAdapterResolver assigns a dynamic user adapter resolver to the orchestrator.
func (e *Engine) SetAdapterResolver(fn AdapterResolverFunc) {
	e.orchestrator.SetAdapterResolver(fn)
}

// Router returns the autonomous router.
func (e *Engine) Router() *AutonomousRouter {
	return e.router
}

// Repository returns the underlying task repository.
func (e *Engine) Repository() TaskRepository {
	return e.repo
}

// Capabilities returns the capability registry.
func (e *Engine) Capabilities() *CapabilityRegistry {
	return e.registry
}

// Tools returns the tool registry.
func (e *Engine) Tools() *ToolRegistry {
	return e.tools
}

// Browser returns the browser manager.
func (e *Engine) Browser() *BrowserManager {
	return e.browser
}

// Policy returns the safety policy engine.
func (e *Engine) Policy() *PolicyEngine {
	return e.policy
}

// Orchestrator returns the task orchestrator.
func (e *Engine) Orchestrator() *Orchestrator {
	return e.orchestrator
}

// ProviderAPI returns the unified provider API.
func (e *Engine) ProviderAPI() *UnifiedProviderAPI {
	return e.providerAPI
}

// GetSettings returns current engine settings.
func (e *Engine) GetSettings() EngineSettings {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.settings
}

// UpdateSettings safely modifies engine configuration.
func (e *Engine) UpdateSettings(s EngineSettings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settings = s
}

// CreateTask synthesizes a plan and registers the task for execution, binding to userID.
func (e *Engine) CreateTask(ctx context.Context, userID, goal string, mode OperatingMode, manualProvider, manualModel string) (*TaskRecord, error) {
	return e.CreateTaskDynamic(ctx, userID, goal, mode, manualProvider, manualModel, nil)
}

// CreateTaskDynamic synthesizes a dynamic DAG plan with optional AI classification and registers the task.
func (e *Engine) CreateTaskDynamic(ctx context.Context, userID, goal string, mode OperatingMode, manualProvider, manualModel string, classification *AIClassification) (*TaskRecord, error) {
	if mode == "" {
		mode = e.GetSettings().DefaultMode
	}
	task, err := e.planner.PlanGoalDynamic(ctx, userID, goal, mode, manualProvider, manualModel, classification)
	if err != nil {
		return nil, err
	}
	e.orchestrator.RegisterTask(task)
	return task, nil
}

// LaunchTask begins execution of a previously planned task in background or foreground.
func (e *Engine) LaunchTask(ctx context.Context, taskID string, onDelta func(chunk string) error) error {
	return e.orchestrator.ExecuteTask(ctx, taskID, onDelta)
}

// GetTask retrieves task details.
func (e *Engine) GetTask(taskID string) (*TaskRecord, error) {
	return e.orchestrator.GetTask(taskID)
}

// ListTasks returns all tasks owned by userID (or all if userID is empty).
func (e *Engine) ListTasks(userID string) []*TaskRecord {
	return e.orchestrator.ListTasks(userID)
}

// CancelTask cancels an ongoing task.
func (e *Engine) CancelTask(taskID string) error {
	return e.orchestrator.CancelTask(taskID)
}

// ApproveAction approves a Tier-2 pending action verifying user ownership.
func (e *Engine) ApproveAction(ctx context.Context, taskID, approvalID, userID string, approved bool) error {
	return e.orchestrator.ApprovePendingAction(ctx, taskID, approvalID, userID, approved)
}

// SubscribeTaskEvents subscribes to live SSE events for a task.
func (e *Engine) SubscribeTaskEvents(taskID string) (chan EngineEvent, func()) {
	return e.orchestrator.Subscribe(taskID)
}

// ExecuteChatTurn executes a conversational turn with autonomous model selection or manual override.
func (e *Engine) ExecuteChatTurn(ctx context.Context, prompt string, history []domain.Message, mode OperatingMode, manualProvider, manualModel string, onDelta func(chunk string) error) (*RoutingDecision, *ProviderResponse, error) {
	return e.ExecuteChatTurnStrict(ctx, prompt, history, mode, manualProvider, manualModel, false, onDelta)
}

// ExecuteChatTurnStrict executes a conversational turn with optional strict no-sandbox-fallback enforcement.
func (e *Engine) ExecuteChatTurnStrict(ctx context.Context, prompt string, history []domain.Message, mode OperatingMode, manualProvider, manualModel string, noSandboxFallback bool, onDelta func(chunk string) error) (*RoutingDecision, *ProviderResponse, error) {
	return e.ExecuteChatTurnWithAdapter(ctx, prompt, history, mode, manualProvider, manualModel, noSandboxFallback, nil, onDelta)
}

// ExecuteChatTurnWithAdapter executes a conversational turn using an optional per-request ProviderAdapter override (e.g. user-supplied AiRouter or BYOK key).
func (e *Engine) ExecuteChatTurnWithAdapter(ctx context.Context, prompt string, history []domain.Message, mode OperatingMode, manualProvider, manualModel string, noSandboxFallback bool, adapterOverride provider.ProviderAdapter, onDelta func(chunk string) error) (*RoutingDecision, *ProviderResponse, error) {
	if mode == "" {
		mode = e.GetSettings().DefaultMode
	}

	intent, comp, _ := e.router.AnalyzeIntentHybrid(ctx, prompt, len(history), adapterOverride)
	decision, err := e.router.SelectModel(ctx, intent, comp, mode, manualProvider, manualModel)
	if err != nil {
		return &decision, nil, err
	}

	// Validate estimated cost against policy
	if err := e.policy.ValidateRequestCost(decision.EstimatedCost); err != nil {
		return &decision, nil, err
	}

	// Build messages
	msgs := make([]domain.Message, 0, len(history)+1)
	msgs = append(msgs, history...)
	msgs = append(msgs, domain.Message{
		Role:      domain.RoleUser,
		Content:   prompt,
		CreatedAt: time.Now().UTC(),
	})

	var formattingGuidance string
	switch intent {
	case IntentGeneral:
		formattingGuidance = " Provide direct, clear, articulate natural language explanations. Do not generate code blocks or programmatic templates unless the user explicitly requested code."
	case IntentResearch:
		formattingGuidance = " Provide thorough, structured, and factual analysis with clear headings and balanced comparative tables where helpful."
	case IntentMathLogic:
		formattingGuidance = " Present clear step-by-step mathematical derivations with standard LaTeX formatting ($...$ for inline math, $$...$$ for display equations) and highlight your final result with \\boxed{}."
	case IntentDesign:
		formattingGuidance = " Deliver polished, modern visual designs and clean frontend specifications with high aesthetic standards."
	case IntentCoding:
		formattingGuidance = " Write production-grade, well-commented, reliable code with context cancellation, error handling, and clear architectural explanations."
	}

	sysPrompt := fmt.Sprintf("You are Koda, an advanced autonomous multi-model AI assistant. Current Intent: %s. Model Selected: %s.%s",
		intent, decision.SelectedModel, formattingGuidance)

	req := ProviderRequest{
		ProviderID:        decision.SelectedProvider,
		ModelID:           decision.SelectedModel,
		SystemPrompt:      sysPrompt,
		Messages:          msgs,
		Stream:            true,
		NoSandboxFallback: noSandboxFallback,
		AdapterOverride:   adapterOverride,
		OnDelta:           onDelta,
	}

	resp, err := e.providerAPI.ExecuteTurn(ctx, req)
	if err != nil {
		return &decision, nil, err
	}

	return &decision, resp, nil
}
