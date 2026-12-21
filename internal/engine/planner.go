package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrEmptyTaskGoal = errors.New("task goal cannot be empty")
)

// TaskPlanner decomposes high-level user goals into structured, executable stages.
type TaskPlanner struct {
	router *AutonomousRouter
}

// NewTaskPlanner creates a new task planner.
func NewTaskPlanner(router *AutonomousRouter) *TaskPlanner {
	return &TaskPlanner{
		router: router,
	}
}

func generateStageID(stageNum int) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("stg_%d_%s", stageNum, hex.EncodeToString(b))
}

// PlanGoal deconstructs a user goal into an ordered multi-stage execution plan.
func (tp *TaskPlanner) PlanGoal(ctx context.Context, userID, goal string, mode OperatingMode, manualProvider, manualModel string) (*TaskRecord, error) {
	return tp.PlanGoalDynamic(ctx, userID, goal, mode, manualProvider, manualModel, nil)
}

// PlanGoalDynamic deconstructs a user goal into a DAG execution plan using Level 3 dynamic planning.
func (tp *TaskPlanner) PlanGoalDynamic(ctx context.Context, userID, goal string, mode OperatingMode, manualProvider, manualModel string, classification *AIClassification) (*TaskRecord, error) {
	trimmed := strings.TrimSpace(goal)
	if trimmed == "" {
		return nil, ErrEmptyTaskGoal
	}

	intent, complexity := tp.router.AnalyzeIntent(trimmed, 0)
	if classification != nil && classification.PrimaryIntent != "" {
		intent = classification.PrimaryIntent
		complexity = classification.Complexity
	}

	decision, err := tp.router.SelectModel(ctx, intent, complexity, mode, manualProvider, manualModel)
	if err != nil {
		return nil, err
	}

	taskID := fmt.Sprintf("task_%d", time.Now().UnixNano())
	now := time.Now().UTC()

	stages := make([]TaskStage, 0)

	// If intent is complex multi-stage project or collaboration is explicitly requested
	if intent == IntentComplexProject || (classification != nil && classification.CollaborationNecessary && len(classification.RequiredSpecialists) > 1) {
		// Stage 1: Live Research & Context Gathering
		stg1ID := generateStageID(1)
		stages = append(stages, TaskStage{
			ID:               stg1ID,
			StageNumber:      1,
			Title:            "Ecosystem & Requirements Research",
			Description:      "Gather live context, analyze reference material, and establish technical constraints.",
			Intent:           IntentResearch,
			AssignedProvider: ProviderPerplexity,
			AssignedModel:    ModelSonarPro,
			DependsOn:        []string{},
			Strategy:         "sequential",
			RequiredTier:     Tier0ReadOnly,
			Tools:            []string{"workspace.search_context"},
			Status:           StatusCreated,
		})

		// Stage 2: Deep Algorithmic & Logical Breakdown (DeepSeek)
		stg2ID := generateStageID(2)
		stages = append(stages, TaskStage{
			ID:               stg2ID,
			StageNumber:      2,
			Title:            "Algorithmic & System Architecture Analysis",
			Description:      "Analyze invariants, state transitions, mathematical proofs, and performance bottlenecks.",
			Intent:           IntentMathLogic,
			AssignedProvider: ProviderDeepSeek,
			AssignedModel:    ModelDeepSeekFlash,
			DependsOn:        []string{stg1ID},
			Strategy:         "parallel",
			RequiredTier:     Tier0ReadOnly,
			Tools:            []string{"workspace.calculate_math"},
			Status:           StatusCreated,
		})

		// Stage 3: UI/UX & Creative Direction (Claude Haiku 5.5 - Can run in PARALLEL with Stage 2)
		stg3ID := generateStageID(3)
		stages = append(stages, TaskStage{
			ID:               stg3ID,
			StageNumber:      3,
			Title:            "Interface & Experience Design",
			Description:      "Design ergonomic layouts, visual component hierarchy, and user-facing aesthetics.",
			Intent:           IntentDesign,
			AssignedProvider: ProviderClaude,
			AssignedModel:    ModelClaudeHaiku,
			DependsOn:        []string{stg1ID},
			Strategy:         "parallel",
			RequiredTier:     Tier0ReadOnly,
			Tools:            []string{"browser.inspect_page"},
			Status:           StatusCreated,
		})

		// Stage 4: Engineering & Code Implementation (GPT-4.1 - Depends on both Stage 2 & Stage 3)
		stg4ID := generateStageID(4)
		stages = append(stages, TaskStage{
			ID:               stg4ID,
			StageNumber:      4,
			Title:            "Engineering & Code Implementation",
			Description:      "Synthesize architecture and design into a verified, robust code implementation.",
			Intent:           IntentCoding,
			AssignedProvider: ProviderChatGPT,
			AssignedModel:    ModelGPT41,
			DependsOn:        []string{stg2ID, stg3ID},
			Strategy:         "collaborative",
			RequiredTier:     Tier1Reversible,
			Tools:            []string{"workspace.create_file_draft"},
			Status:           StatusCreated,
		})

		// Stage 5: Final Review & Synthesis (Gemini 3.5 Flash)
		stg5ID := generateStageID(5)
		stages = append(stages, TaskStage{
			ID:               stg5ID,
			StageNumber:      5,
			Title:            "Final Verification & Synthesis",
			Description:      "Verify all deliverables against original constraints and synthesize final deliverable.",
			Intent:           IntentGeneral,
			AssignedProvider: ProviderGemini,
			AssignedModel:    ModelGeminiFlash,
			DependsOn:        []string{stg4ID},
			Strategy:         "sequential",
			RequiredTier:     Tier0ReadOnly,
			Tools:            []string{"workspace.calculate_math", "workspace.pin_memory_note"},
			Status:           StatusCreated,
		})
	} else if intent == IntentCoding && complexity == ComplexityHigh {
		// 2-stage coding task with explicit dependency
		stg1ID := generateStageID(1)
		stg2ID := generateStageID(2)

		stages = append(stages, TaskStage{
			ID:               stg1ID,
			StageNumber:      1,
			Title:            "Technical Specification & Plan",
			Description:      "Analyze invariants, interfaces, and architecture.",
			Intent:           IntentAnalysis,
			AssignedProvider: ProviderDeepSeek,
			AssignedModel:    ModelDeepSeekFlash,
			DependsOn:        []string{},
			Strategy:         "sequential",
			RequiredTier:     Tier0ReadOnly,
			Tools:            []string{"workspace.search_context"},
			Status:           StatusCreated,
		})
		stages = append(stages, TaskStage{
			ID:               stg2ID,
			StageNumber:      2,
			Title:            "Code Synthesis & Verification",
			Description:      "Generate verified code implementation.",
			Intent:           IntentCoding,
			AssignedProvider: decision.SelectedProvider,
			AssignedModel:    decision.SelectedModel,
			DependsOn:        []string{stg1ID},
			Strategy:         "sequential",
			RequiredTier:     Tier1Reversible,
			Tools:            []string{"workspace.create_file_draft"},
			Status:           StatusCreated,
		})
	} else {
		// Single-stage targeted task
		stages = append(stages, TaskStage{
			ID:               generateStageID(1),
			StageNumber:      1,
			Title:            "Objective Execution",
			Description:      fmt.Sprintf("Execute %s task with %s", intent, decision.SelectedModel),
			Intent:           intent,
			AssignedProvider: decision.SelectedProvider,
			AssignedModel:    decision.SelectedModel,
			DependsOn:        []string{},
			Strategy:         "sequential",
			RequiredTier:     Tier0ReadOnly,
			Status:           StatusCreated,
		})
	}

	task := &TaskRecord{
		ID:             taskID,
		UserID:         userID,
		Goal:           trimmed,
		Mode:           mode,
		Status:         StatusCreated,
		Intent:         intent,
		Complexity:     complexity,
		Stages:         stages,
		CurrentStage:   0,
		Decision:       &decision,
		Classification: classification,
		EstimatedCost:  decision.EstimatedCost * int64(len(stages)),
		CreatedAt:      now,
		UpdatedAt:      now,
		Metadata:       make(map[string]string),
	}

	return task, nil
}
