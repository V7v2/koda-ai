package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
)

var (
	ErrTaskNotFound    = errors.New("autonomous task was not found")
	ErrTaskAlreadyDone = errors.New("task is already in a terminal state (completed, failed, or cancelled)")
	ErrTaskPaused      = errors.New("task is currently paused")
	ErrTaskDeadlocked  = errors.New("task execution deadlocked: remaining stages have unsatisfied dependencies")
)

// Hard Execution & Safety Limits
const (
	MaxParallelStages      = 4
	MaxExecutionIterations = 10
	MaxContextBytes        = 512 * 1024 // 512 KB
	MaxProviderRetries     = 2
	DefaultStageTimeout    = 120 * time.Second
)

// AdapterResolverFunc dynamically provides an authenticated provider adapter for a user and target provider.
type AdapterResolverFunc func(ctx context.Context, userID, providerID string) (provider.ProviderAdapter, error)

// Orchestrator executes multi-stage task plans while coordinating models, tools, billing, and safety gates.
type Orchestrator struct {
	mu              sync.RWMutex
	tasks           map[string]*TaskRecord
	cancels         map[string]context.CancelFunc
	subscribers     map[string][]chan EngineEvent // key: taskID
	policy          *PolicyEngine
	tools           *ToolRegistry
	browser         *BrowserManager
	capabilities    *CapabilityRegistry
	providerAPI     *UnifiedProviderAPI
	billing         BillingAuthorizer
	evaluator       CompletionEvaluator
	repo            TaskRepository
	adapterResolver AdapterResolverFunc
}

// NewOrchestrator creates a new execution orchestrator.
func NewOrchestrator(
	policy *PolicyEngine,
	tools *ToolRegistry,
	browser *BrowserManager,
	caps *CapabilityRegistry,
	provAPI *UnifiedProviderAPI,
	bill BillingAuthorizer,
	eval CompletionEvaluator,
	repo TaskRepository,
) *Orchestrator {
	if bill == nil {
		bill = NewMockBillingAuthorizer(100000)
	}
	if eval == nil {
		eval = NewSemanticQualityEvaluator(nil)
	}
	if repo == nil {
		repo = NewMemoryTaskRepository()
	}

	orc := &Orchestrator{
		tasks:        make(map[string]*TaskRecord),
		cancels:      make(map[string]context.CancelFunc),
		subscribers:  make(map[string][]chan EngineEvent),
		policy:       policy,
		tools:        tools,
		browser:      browser,
		capabilities: caps,
		providerAPI:  provAPI,
		billing:      bill,
		evaluator:    eval,
		repo:         repo,
	}

	// Rehydrate any persisted tasks from repository on startup
	if existing, err := repo.ListTasks(context.Background(), ""); err == nil {
		for _, t := range existing {
			orc.tasks[t.ID] = cloneTask(t)
		}
	}

	return orc
}

// SetAdapterResolver attaches the dynamic user adapter resolver to the orchestrator.
func (o *Orchestrator) SetAdapterResolver(fn AdapterResolverFunc) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.adapterResolver = fn
}

func cloneTask(t *TaskRecord) *TaskRecord {
	if t == nil {
		return nil
	}
	cp := *t
	if len(t.Stages) > 0 {
		cp.Stages = make([]TaskStage, len(t.Stages))
		copy(cp.Stages, t.Stages)
		for j := range cp.Stages {
			if len(t.Stages[j].Tools) > 0 {
				cp.Stages[j].Tools = make([]string, len(t.Stages[j].Tools))
				copy(cp.Stages[j].Tools, t.Stages[j].Tools)
			}
			if len(t.Stages[j].Artifacts) > 0 {
				cp.Stages[j].Artifacts = make([]string, len(t.Stages[j].Artifacts))
				copy(cp.Stages[j].Artifacts, t.Stages[j].Artifacts)
			}
			if len(t.Stages[j].DependsOn) > 0 {
				cp.Stages[j].DependsOn = make([]string, len(t.Stages[j].DependsOn))
				copy(cp.Stages[j].DependsOn, t.Stages[j].DependsOn)
			}
			if len(t.Stages[j].InputArtifacts) > 0 {
				cp.Stages[j].InputArtifacts = make([]string, len(t.Stages[j].InputArtifacts))
				copy(cp.Stages[j].InputArtifacts, t.Stages[j].InputArtifacts)
			}
		}
	}
	if t.Decision != nil {
		dec := *t.Decision
		cp.Decision = &dec
	}
	if t.Classification != nil {
		classCopy := *t.Classification
		cp.Classification = &classCopy
	}
	if t.Evaluation != nil {
		evalCopy := *t.Evaluation
		cp.Evaluation = &evalCopy
	}
	if t.PendingAction != nil {
		pa := *t.PendingAction
		cp.PendingAction = &pa
	}
	if t.Metadata != nil {
		cp.Metadata = make(map[string]string, len(t.Metadata))
		for k, v := range t.Metadata {
			cp.Metadata[k] = v
		}
	}
	return &cp
}

// RegisterTask stores a planned task in the orchestrator state manager and persistent repository.
func (o *Orchestrator) RegisterTask(task *TaskRecord) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tasks[task.ID] = cloneTask(task)
	_ = o.repo.SaveTask(context.Background(), task)
}

// GetTask retrieves a deep copy of a task record by ID.
func (o *Orchestrator) GetTask(taskID string) (*TaskRecord, error) {
	o.mu.RLock()
	defer o.mu.RUnlock()

	task, ok := o.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	return cloneTask(task), nil
}

// ListTasks returns safe copies of all tracked tasks for a specific user (or all if userID is empty).
func (o *Orchestrator) ListTasks(userID string) []*TaskRecord {
	o.mu.RLock()
	defer o.mu.RUnlock()

	out := make([]*TaskRecord, 0, len(o.tasks))
	for _, t := range o.tasks {
		if userID == "" || t.UserID == userID {
			out = append(out, cloneTask(t))
		}
	}
	return out
}

// Subscribe returns a channel receiving real-time SSE progress events for a task.
func (o *Orchestrator) Subscribe(taskID string) (chan EngineEvent, func()) {
	o.mu.Lock()
	defer o.mu.Unlock()

	ch := make(chan EngineEvent, 64)
	o.subscribers[taskID] = append(o.subscribers[taskID], ch)

	cleanup := func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		subs := o.subscribers[taskID]
		for i, sub := range subs {
			if sub == ch {
				o.subscribers[taskID] = append(subs[:i], subs[i+1:]...)
				close(ch)
				break
			}
		}
	}

	return ch, cleanup
}

func (o *Orchestrator) emitEvent(evt EngineEvent) {
	o.mu.RLock()
	subs, ok := o.subscribers[evt.TaskID]
	if !ok || len(subs) == 0 {
		o.mu.RUnlock()
		return
	}
	activeSubs := make([]chan EngineEvent, len(subs))
	copy(activeSubs, subs)
	o.mu.RUnlock()

	for _, ch := range activeSubs {
		select {
		case ch <- evt:
		default:
			// Non-blocking drop if consumer buffer is full
		}
	}
}

// CancelTask cancels an in-flight autonomous task.
func (o *Orchestrator) CancelTask(taskID string) error {
	o.mu.Lock()
	t, ok := o.tasks[taskID]
	if !ok {
		o.mu.Unlock()
		return ErrTaskNotFound
	}

	if t.Status == StatusCompleted || t.Status == StatusFailed || t.Status == StatusCancelled {
		o.mu.Unlock()
		return ErrTaskAlreadyDone
	}

	t.Status = StatusCancelled
	t.UpdatedAt = time.Now().UTC()
	if cancel, hasCancel := o.cancels[taskID]; hasCancel {
		cancel()
	}
	_ = o.repo.SaveTask(context.Background(), t)
	o.mu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "task.cancelled",
		TaskID:    t.ID,
		Message:   "Task was cancelled by operator.",
		Timestamp: time.Now().UTC(),
	})

	return nil
}

// PauseTask pauses execution of a running task.
func (o *Orchestrator) PauseTask(taskID string) error {
	o.mu.Lock()
	t, ok := o.tasks[taskID]
	if !ok {
		o.mu.Unlock()
		return ErrTaskNotFound
	}
	if t.Status != StatusExecuting && t.Status != StatusWaitingForApproval {
		o.mu.Unlock()
		return fmt.Errorf("task cannot be paused in status %s", t.Status)
	}

	t.Status = StatusPaused
	t.UpdatedAt = time.Now().UTC()
	_ = o.repo.SaveTask(context.Background(), t)
	o.mu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "task.paused",
		TaskID:    t.ID,
		Message:   "Task paused by operator.",
		Timestamp: time.Now().UTC(),
	})
	return nil
}

// ResumeTask resumes execution of a paused task.
func (o *Orchestrator) ResumeTask(taskID string) error {
	o.mu.Lock()
	t, ok := o.tasks[taskID]
	if !ok {
		o.mu.Unlock()
		return ErrTaskNotFound
	}
	if t.Status != StatusPaused {
		o.mu.Unlock()
		return fmt.Errorf("task is not paused (current status: %s)", t.Status)
	}

	t.Status = StatusExecuting
	t.UpdatedAt = time.Now().UTC()
	_ = o.repo.SaveTask(context.Background(), t)
	o.mu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "task.resumed",
		TaskID:    t.ID,
		Message:   "Task resumed by operator.",
		Timestamp: time.Now().UTC(),
	})
	return nil
}

// ApprovePendingAction resolves a Tier-2 approval and resumes stage execution.
func (o *Orchestrator) ApprovePendingAction(ctx context.Context, taskID, approvalID, userID string, approved bool) error {
	o.mu.Lock()
	task, ok := o.tasks[taskID]
	if !ok {
		o.mu.Unlock()
		return ErrTaskNotFound
	}
	if task.PendingAction == nil || task.PendingAction.ApprovalID != approvalID {
		o.mu.Unlock()
		return ErrApprovalNotFound
	}
	if task.UserID != "" && userID != "" && task.UserID != userID {
		o.mu.Unlock()
		return ErrApprovalUnauthorized
	}

	task.PendingAction = nil
	if approved {
		task.Status = StatusExecuting
	} else {
		task.Status = StatusCancelled
	}
	task.UpdatedAt = time.Now().UTC()
	_ = o.repo.SaveTask(ctx, task)
	o.mu.Unlock()

	res, err := o.tools.ResolveApproval(ctx, approvalID, userID, approved)
	if err != nil {
		return err
	}

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "approval.resolved",
		TaskID:    taskID,
		Message:   fmt.Sprintf("Approval %s resolved (approved: %v): %s", approvalID, approved, res),
		Timestamp: time.Now().UTC(),
	})

	return nil
}

// executeSingleStage executes an individual stage with context chaining, tool dispatch, and LLM turns.
func (o *Orchestrator) executeSingleStage(ctx context.Context, task *TaskRecord, stageIdx int, completedOutputs map[string]string, outputsMu *sync.Mutex, onDelta func(chunk string) error) error {
	stageCtx, stageCancel := context.WithTimeout(ctx, 120*time.Second)
	defer stageCancel()

	stageNow := time.Now().UTC()

	o.mu.Lock()
	if task.Status == StatusCancelled || ctx.Err() != nil {
		o.mu.Unlock()
		return errors.New("task execution cancelled")
	}
	stage := &task.Stages[stageIdx]
	task.CurrentStage = stageIdx + 1
	stage.StartedAt = &stageNow
	stage.Status = StatusExecuting
	_ = o.repo.SaveTask(ctx, task)
	stageSnap := *stage
	taskIDVal := task.ID
	taskGoal := task.Goal
	taskUserID := task.UserID
	stageCount := len(task.Stages)
	o.mu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "stage.started",
		TaskID:    taskIDVal,
		StageID:   stageSnap.ID,
		Message:   fmt.Sprintf("Stage %d/%d started: %s (Specialist: %s)", stageSnap.StageNumber, stageCount, stageSnap.Title, stageSnap.AssignedModel),
		Payload:   stageSnap,
		Timestamp: time.Now().UTC(),
	})

	// Internal Billing authorization check when not using a user-supplied BYOK adapter
	usesBYOK := false
	if o.adapterResolver != nil {
		if customAdapter, _ := o.adapterResolver(ctx, taskUserID, stageSnap.AssignedProvider); customAdapter != nil {
			usesBYOK = true
		}
	}
	if o.billing != nil && stageSnap.AssignedProvider != "sandbox" && stageSnap.AssignedProvider != "koda-sandbox" && !usesBYOK {
		estTokens := int64(1500)
		_, _, resErr := o.billing.AuthorizeAndReserve(ctx, taskUserID, stageSnap.AssignedProvider, stageSnap.AssignedModel, taskIDVal, estTokens)
		if resErr != nil {
			o.mu.Lock()
			stage.Status = StatusFailed
			stage.ErrorNote = fmt.Sprintf("Billing authorization failed: %v", resErr)
			task.Status = StatusFailed
			task.UpdatedAt = time.Now().UTC()
			_ = o.repo.SaveTask(ctx, task)
			o.mu.Unlock()

			o.emitEvent(EngineEvent{
				EventID:   generateToken("evt"),
				Type:      "task.failed",
				TaskID:    taskIDVal,
				StageID:   stageSnap.ID,
				Message:   fmt.Sprintf("Execution blocked by billing authorization: %v", resErr),
				Timestamp: time.Now().UTC(),
			})
			return resErr
		}
	}

	// Execute tools if configured
	var toolOutputs strings.Builder
	for _, toolID := range stageSnap.Tools {
		args := map[string]any{"query": taskGoal, "description": stageSnap.Description}
		toolOut, pending, err := o.tools.ExecuteTool(ctx, taskIDVal, stageSnap.ID, taskUserID, toolID, args)

		if errors.Is(err, ErrApprovalRequired) && pending != nil {
			o.mu.Lock()
			task.Status = StatusWaitingForApproval
			task.PendingAction = pending
			task.UpdatedAt = time.Now().UTC()
			_ = o.repo.SaveTask(ctx, task)
			o.mu.Unlock()

			o.emitEvent(EngineEvent{
				EventID:   generateToken("evt"),
				Type:      "approval.required",
				TaskID:    taskIDVal,
				StageID:   stageSnap.ID,
				Message:   fmt.Sprintf("Approval required for action: %s", pending.ActionTitle),
				Payload:   pending,
				Timestamp: time.Now().UTC(),
			})
			return ErrApprovalRequired
		}

		if err != nil {
			o.mu.Lock()
			stage.ErrorNote = fmt.Sprintf("Tool %s error: %v", toolID, err)
			o.mu.Unlock()
		} else {
			toolOutputs.WriteString(fmt.Sprintf("[%s output: %s]\n", toolID, toolOut))
		}
	}

	// Build context from dependencies
	var contextBuf strings.Builder
	contextBuf.WriteString(fmt.Sprintf("Overall Goal: %s\n", taskGoal))

	outputsMu.Lock()
	if len(stageSnap.DependsOn) > 0 {
		contextBuf.WriteString("\n--- DEPENDENCY DELIVERABLES ---\n")
		for _, depID := range stageSnap.DependsOn {
			if depOut, exists := completedOutputs[depID]; exists {
				contextBuf.WriteString(fmt.Sprintf("### Dependency %s Deliverable:\n%s\n\n", depID, depOut))
			}
		}
	} else if len(completedOutputs) > 0 {
		contextBuf.WriteString("\n--- PRIOR CONTEXT ---\n")
		for k, v := range completedOutputs {
			contextBuf.WriteString(fmt.Sprintf("### Stage %s:\n%s\n\n", k, v))
		}
	}
	outputsMu.Unlock()

	if toolOutputs.Len() > 0 {
		contextBuf.WriteString("\n--- TOOL OUTPUTS ---\n")
		contextBuf.WriteString(toolOutputs.String())
	}

	// Context size hard limit
	inputCtxStr := contextBuf.String()
	if len(inputCtxStr) > MaxContextBytes {
		inputCtxStr = inputCtxStr[:MaxContextBytes] + "\n[Context truncated due to size limit]"
	}

	o.mu.Lock()
	stage.InputContext = inputCtxStr
	o.mu.Unlock()

	// Dynamic Adapter Resolution for authenticated multi-model turns
	var adapterOverride provider.ProviderAdapter
	if o.adapterResolver != nil && taskUserID != "" {
		if ad, err := o.adapterResolver(ctx, taskUserID, stageSnap.AssignedProvider); err == nil && ad != nil {
			adapterOverride = ad
		}
	}

	systemPrompt := fmt.Sprintf("You are the Koda Intelligence Orchestrator (KIO) executing Stage %d of %d (%s) for the user's objective.\nRole: Specialist in %s using model %s.\nStrategy: %s.",
		stageSnap.StageNumber, stageCount, stageSnap.Title, stageSnap.Intent, stageSnap.AssignedModel, stageSnap.Strategy)

	if stageSnap.Strategy == "collaborative" {
		systemPrompt += "\nCOLLABORATIVE MANDATE: Review all upstream deliverables from your dependencies, resolve any conflicts, fill missing details, and synthesize an integrated deliverable."
	}

	provReq := ProviderRequest{
		ProviderID:      stageSnap.AssignedProvider,
		ModelID:         stageSnap.AssignedModel,
		AdapterOverride: adapterOverride,
		SystemPrompt:    systemPrompt,
		Messages: []domain.Message{
			{
				Role:      domain.RoleUser,
				Content:   fmt.Sprintf("%s\n\nCurrent Stage Objective: %s\nPlease execute this stage thoroughly and produce a structured, high-quality deliverable.", inputCtxStr, stageSnap.Description),
				CreatedAt: time.Now().UTC(),
			},
		},
		Stream: true,
		OnDelta: func(chunk string) error {
			if onDelta != nil {
				return onDelta(chunk)
			}
			return nil
		},
	}

	// Provider execution with retries
	var resp *ProviderResponse
	var execErr error
	for attempt := 0; attempt <= MaxProviderRetries; attempt++ {
		resp, execErr = o.providerAPI.ExecuteTurn(stageCtx, provReq)
		if execErr == nil && resp != nil {
			break
		}
		if stageCtx.Err() != nil {
			execErr = stageCtx.Err()
			break
		}
		time.Sleep(time.Duration(attempt*500) * time.Millisecond)
	}

	if execErr != nil {
		o.mu.Lock()
		stage.Status = StatusFailed
		stage.ErrorNote = fmt.Sprintf("Provider turn failed after retries: %v", execErr)
		task.Status = StatusFailed
		task.UpdatedAt = time.Now().UTC()
		_ = o.repo.SaveTask(ctx, task)
		o.mu.Unlock()
		return execErr
	}

	stageTokens := resp.Usage.TotalTokens
	if stageTokens <= 0 {
		stageTokens = resp.Usage.InputTokens + resp.Usage.OutputTokens
	}
	if stageTokens <= 0 {
		stageTokens = int64(len(resp.Content) / 4)
	}

	compNow := time.Now().UTC()
	o.mu.Lock()
	stage.OutputSummary = resp.Content
	stage.CompletedAt = &compNow
	stage.Status = StatusCompleted
	stage.TokensUsed = stageTokens
	task.TotalTokens += stageTokens
	task.UpdatedAt = compNow
	_ = o.repo.SaveTask(ctx, task)
	completedStageCopy := *stage
	o.mu.Unlock()

	outputsMu.Lock()
	completedOutputs[stageSnap.ID] = resp.Content
	outputsMu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "stage.completed",
		TaskID:    taskIDVal,
		StageID:   completedStageCopy.ID,
		Message:   fmt.Sprintf("Completed stage %d: %s", completedStageCopy.StageNumber, completedStageCopy.Title),
		Payload:   completedStageCopy,
		Timestamp: time.Now().UTC(),
	})

	return nil
}

// ExecuteTask runs the task through its planned DAG stages to completion with parallel execution, context chaining, and bounded evaluation.
func (o *Orchestrator) ExecuteTask(ctx context.Context, taskID string, onDelta func(chunk string) error) error {
	o.mu.Lock()
	task, ok := o.tasks[taskID]
	if !ok {
		o.mu.Unlock()
		return ErrTaskNotFound
	}

	taskCtx, taskCancel := context.WithCancel(ctx)
	defer taskCancel()
	o.cancels[taskID] = taskCancel

	task.Status = StatusExecuting
	task.UpdatedAt = time.Now().UTC()
	_ = o.repo.SaveTask(taskCtx, task)
	taskIDVal := task.ID
	taskGoal := task.Goal
	o.mu.Unlock()

	defer func() {
		o.mu.Lock()
		delete(o.cancels, taskID)
		o.mu.Unlock()
	}()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "task.started",
		TaskID:    taskIDVal,
		Message:   fmt.Sprintf("KIO Autonomous DAG execution started for goal: %q", taskGoal),
		Timestamp: time.Now().UTC(),
	})

	defer o.policy.ClearTaskHistory(taskIDVal)

	completedOutputs := make(map[string]string)
	var outputsMu sync.Mutex
	iteration := 0

	for iteration < MaxExecutionIterations {
		iteration++

		if err := taskCtx.Err(); err != nil {
			o.mu.Lock()
			task.Status = StatusCancelled
			task.UpdatedAt = time.Now().UTC()
			_ = o.repo.SaveTask(context.Background(), task)
			o.mu.Unlock()
			return err
		}

		o.mu.Lock()
		if task.Status == StatusCancelled {
			o.mu.Unlock()
			return errors.New("task execution cancelled")
		}

		allCompleted := true
		for _, s := range task.Stages {
			if s.Status != StatusCompleted {
				allCompleted = false
				break
			}
		}
		if allCompleted {
			o.mu.Unlock()
			break
		}

		// Find ready stages
		readyIndices := make([]int, 0)
		outputsMu.Lock()
		for idx, s := range task.Stages {
			if s.Status == StatusCreated {
				depsMet := true
				for _, depID := range s.DependsOn {
					if _, met := completedOutputs[depID]; !met {
						depsMet = false
						break
					}
				}
				if depsMet {
					readyIndices = append(readyIndices, idx)
				}
			}
		}
		outputsMu.Unlock()
		o.mu.Unlock()

		if len(readyIndices) == 0 {
			o.mu.Lock()
			task.Status = StatusFailed
			task.UpdatedAt = time.Now().UTC()
			_ = o.repo.SaveTask(context.Background(), task)
			o.mu.Unlock()
			return ErrTaskDeadlocked
		}

		// Dispatch ready stages: single or parallel
		if len(readyIndices) == 1 {
			idx := readyIndices[0]
			if err := o.executeSingleStage(taskCtx, task, idx, completedOutputs, &outputsMu, onDelta); err != nil {
				return err
			}
		} else {
			// Bounded parallel execution
			sem := make(chan struct{}, MaxParallelStages)
			var wg sync.WaitGroup
			var stageErr error
			var stageErrMu sync.Mutex

			for _, idx := range readyIndices {
				wg.Add(1)
				sem <- struct{}{}
				go func(stageIdx int) {
					defer wg.Done()
					defer func() { <-sem }()

					if err := o.executeSingleStage(taskCtx, task, stageIdx, completedOutputs, &outputsMu, nil); err != nil {
						stageErrMu.Lock()
						if stageErr == nil {
							stageErr = err
						}
						stageErrMu.Unlock()
					}
				}(idx)
			}
			wg.Wait()

			if stageErr != nil {
				return stageErr
			}
		}
	}

	// Synthesize final deliverable from stage outputs in stage order
	o.mu.Lock()
	var finalDeliverableBuf strings.Builder
	for _, st := range task.Stages {
		if st.OutputSummary != "" {
			finalDeliverableBuf.WriteString(fmt.Sprintf("### %s\n%s\n\n", st.Title, st.OutputSummary))
		}
	}
	finalDeliverable := strings.TrimSpace(finalDeliverableBuf.String())
	task.FinalOutput = finalDeliverable
	taskCopyForEval := cloneTask(task)
	o.mu.Unlock()

	// Phase 4: Quality Evaluation & Bounded Refinement
	passed, critique, evalErr := o.evaluator.EvaluateCompletion(taskCtx, taskCopyForEval.Goal, taskCopyForEval.Stages, finalDeliverable)

	if (evalErr != nil || !passed) && taskCopyForEval.RefinementCount < 1 {
		// Bounded refinement turn
		o.mu.Lock()
		task.RefinementCount++
		refineStageNum := len(task.Stages) + 1
		lastStageID := task.Stages[len(task.Stages)-1].ID
		refineStage := TaskStage{
			ID:               generateStageID(refineStageNum),
			StageNumber:      refineStageNum,
			Title:            "Collaborative Quality Refinement",
			Description:      fmt.Sprintf("Address quality critique and refine final deliverable: %s", critique),
			Intent:           IntentAnalysis,
			AssignedProvider: ProviderClaude,
			AssignedModel:    ModelClaudeHaiku,
			DependsOn:        []string{lastStageID},
			Strategy:         "collaborative",
			RequiredTier:     Tier0ReadOnly,
			Status:           StatusCreated,
		}
		task.Stages = append(task.Stages, refineStage)
		_ = o.repo.SaveTask(taskCtx, task)
		refineIdx := len(task.Stages) - 1
		o.mu.Unlock()

		o.emitEvent(EngineEvent{
			EventID:   generateToken("evt"),
			Type:      "task.refining",
			TaskID:    taskIDVal,
			Message:   fmt.Sprintf("Quality critique received; initiating bounded refinement stage %d.", refineStageNum),
			Payload:   critique,
			Timestamp: time.Now().UTC(),
		})

		if refErr := o.executeSingleStage(taskCtx, task, refineIdx, completedOutputs, &outputsMu, onDelta); refErr == nil {
			o.mu.Lock()
			finalDeliverable = finalDeliverable + "\n\n### Refinement Deliverable:\n" + task.Stages[refineIdx].OutputSummary
			task.FinalOutput = finalDeliverable
			_ = o.repo.SaveTask(taskCtx, task)
			taskCopyForEval = cloneTask(task)
			o.mu.Unlock()

			passed, critique, evalErr = o.evaluator.EvaluateCompletion(taskCtx, taskCopyForEval.Goal, taskCopyForEval.Stages, finalDeliverable)
		}
	}

	taskDoneNow := time.Now().UTC()
	o.mu.Lock()
	task.FinalOutput = finalDeliverable
	task.UpdatedAt = taskDoneNow

	if evalErr != nil || !passed {
		task.Status = StatusFailed
		if task.Metadata == nil {
			task.Metadata = make(map[string]string)
		}
		task.Metadata["evaluation_critique"] = critique
		_ = o.repo.SaveTask(context.Background(), task)
		o.mu.Unlock()

		o.emitEvent(EngineEvent{
			EventID:   generateToken("evt"),
			Type:      "task.failed",
			TaskID:    taskIDVal,
			Message:   fmt.Sprintf("Task deliverable did not meet completion criteria: %s", critique),
			Timestamp: time.Now().UTC(),
		})
		return fmt.Errorf("%w: %s", ErrEvaluationFailed, critique)
	}

	task.Status = StatusCompleted
	task.CompletedAt = &taskDoneNow
	_ = o.repo.SaveTask(context.Background(), task)
	o.mu.Unlock()

	o.emitEvent(EngineEvent{
		EventID:   generateToken("evt"),
		Type:      "task.completed",
		TaskID:    taskIDVal,
		Message:   "KIO Autonomous workflow successfully completed and verified all stages.",
		Payload:   map[string]any{"finalOutput": finalDeliverable, "totalTokens": task.TotalTokens},
		Timestamp: time.Now().UTC(),
	})

	return nil
}
