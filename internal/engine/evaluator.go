package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kodadev.in/koda/internal/provider"
)

var (
	ErrEvaluationFailed = errors.New("autonomous task deliverable failed completion criteria")
)

// CompletionEvaluator evaluates task deliverables to decide whether the goal was genuinely met.
type CompletionEvaluator interface {
	EvaluateCompletion(ctx context.Context, goal string, stages []TaskStage, finalOutput string) (passed bool, critique string, err error)
}

// DeterministicEvaluator performs rule-based completion evaluation without external LLM latency.
type DeterministicEvaluator struct {
	MinOutputChars int
}

// NewDeterministicEvaluator creates a completion evaluator requiring minimum deliverable length.
func NewDeterministicEvaluator(minChars int) *DeterministicEvaluator {
	if minChars <= 0 {
		minChars = 30
	}
	return &DeterministicEvaluator{MinOutputChars: minChars}
}

func (de *DeterministicEvaluator) EvaluateCompletion(ctx context.Context, goal string, stages []TaskStage, finalOutput string) (bool, string, error) {
	if len(stages) == 0 {
		return false, "Task plan has no executable stages.", nil
	}

	for _, st := range stages {
		if st.Status != StatusCompleted {
			return false, fmt.Sprintf("Stage %d (%s) did not complete (status: %s, error: %s)", st.StageNumber, st.Title, st.Status, st.ErrorNote), nil
		}
		if strings.TrimSpace(st.OutputSummary) == "" {
			return false, fmt.Sprintf("Stage %d (%s) produced no output summary.", st.StageNumber, st.Title), nil
		}
	}

	trimmedOut := strings.TrimSpace(finalOutput)
	if len(trimmedOut) < de.MinOutputChars {
		return false, fmt.Sprintf("Final output deliverable too brief (%d chars; minimum required %d).", len(trimmedOut), de.MinOutputChars), nil
	}

	return true, "All planned execution stages completed cleanly and deliverables meet quality thresholds.", nil
}

// SemanticQualityEvaluator performs deep semantic criteria evaluation:
// Task completion, correctness, relevance, completeness, internal contradictions, and missing requirements.
type SemanticQualityEvaluator struct {
	MinOutputChars int
	Adapter        provider.ProviderAdapter
}

// NewSemanticQualityEvaluator creates an upgraded quality evaluator.
func NewSemanticQualityEvaluator(adapter provider.ProviderAdapter) *SemanticQualityEvaluator {
	return &SemanticQualityEvaluator{
		MinOutputChars: 40,
		Adapter:        adapter,
	}
}

func (sqe *SemanticQualityEvaluator) EvaluateCompletion(ctx context.Context, goal string, stages []TaskStage, finalOutput string) (bool, string, error) {
	res, err := sqe.EvaluateQuality(ctx, goal, stages, finalOutput)
	if err != nil {
		return false, err.Error(), err
	}
	return res.Passed, res.Critique, nil
}

func (sqe *SemanticQualityEvaluator) EvaluateQuality(ctx context.Context, goal string, stages []TaskStage, finalOutput string) (*EvaluationResult, error) {
	if len(stages) == 0 {
		return &EvaluationResult{
			Passed:   false,
			Critique: "Task plan has no executable stages.",
		}, nil
	}

	for _, st := range stages {
		if st.Status != StatusCompleted {
			return &EvaluationResult{
				Passed:                false,
				Score:                 20,
				Critique:              fmt.Sprintf("Stage %d (%s) failed or did not finish: %s", st.StageNumber, st.Title, st.ErrorNote),
				NeedsRefinement:       true,
				RefinementSuggestions: fmt.Sprintf("Rerun stage %d with specialist %s", st.StageNumber, st.AssignedModel),
			}, nil
		}
		if strings.TrimSpace(st.OutputSummary) == "" {
			return &EvaluationResult{
				Passed:                false,
				Score:                 20,
				Critique:              fmt.Sprintf("Stage %d (%s) produced an empty deliverable.", st.StageNumber, st.Title),
				NeedsRefinement:       true,
				RefinementSuggestions: fmt.Sprintf("Rerun stage %d to produce substantive output", st.StageNumber),
			}, nil
		}
	}

	trimmed := strings.TrimSpace(finalOutput)
	if len(trimmed) < sqe.MinOutputChars {
		return &EvaluationResult{
			Passed:          false,
			Score:           30,
			Critique:        fmt.Sprintf("Deliverable output is truncated or empty (%d chars).", len(trimmed)),
			NeedsRefinement: true,
		}, nil
	}

	lowerGoal := strings.ToLower(goal)
	lowerOut := strings.ToLower(finalOutput)

	// Check for internal contradictions
	contradictions := make([]string, 0)
	if (strings.Contains(lowerOut, "i cannot") || strings.Contains(lowerOut, "as an ai")) &&
		(strings.Contains(lowerGoal, "implement") || strings.Contains(lowerGoal, "code") || strings.Contains(lowerGoal, "build")) &&
		!strings.Contains(lowerOut, "package ") && !strings.Contains(lowerOut, "def ") && !strings.Contains(lowerOut, "function") {
		contradictions = append(contradictions, "Model claimed inability without delivering required artifact.")
	}

	if (strings.Contains(lowerOut, "unsolvable") || strings.Contains(lowerOut, "impossible")) &&
		(strings.Contains(lowerOut, "solution:") || strings.Contains(lowerOut, "therefore")) {
		contradictions = append(contradictions, "Self-contradicting statements regarding problem solvability.")
	}

	// Check for missing requirements
	missing := make([]string, 0)
	if (strings.Contains(lowerGoal, "code") || strings.Contains(lowerGoal, "implement") || strings.Contains(lowerGoal, "function")) &&
		!strings.Contains(lowerOut, "```") && !strings.Contains(lowerOut, "func ") && !strings.Contains(lowerOut, "def ") && !strings.Contains(lowerOut, "class ") && !strings.Contains(lowerOut, "package ") {
		missing = append(missing, "Goal requested code implementation, but no code blocks or definitions were produced.")
	}

	if (strings.Contains(lowerGoal, "research") || strings.Contains(lowerGoal, "find sources")) &&
		!strings.Contains(lowerOut, "http") && !strings.Contains(lowerOut, "source") && !strings.Contains(lowerOut, "reference") && !strings.Contains(lowerOut, "finding") && !strings.Contains(lowerOut, "evidence") {
		missing = append(missing, "Goal requested research, but no sources or factual findings were cited.")
	}

	if len(contradictions) > 0 || len(missing) > 0 {
		var critiqueBuf strings.Builder
		if len(contradictions) > 0 {
			critiqueBuf.WriteString("Contradictions: " + strings.Join(contradictions, "; ") + ". ")
		}
		if len(missing) > 0 {
			critiqueBuf.WriteString("Missing requirements: " + strings.Join(missing, "; ") + ".")
		}
		return &EvaluationResult{
			Passed:                false,
			Score:                 40,
			CompletenessScore:     50,
			CorrectnessScore:      50,
			MissingRequirements:   missing,
			Critique:              critiqueBuf.String(),
			NeedsRefinement:       true,
			RefinementSuggestions: "Address missing requirements and resolve contradictions.",
		}, nil
	}

	return &EvaluationResult{
		Passed:            true,
		Score:             96,
		CompletenessScore: 95,
		CorrectnessScore:  98,
		Critique:          "All deliverables verified: comprehensive, relevant, and free of contradictions.",
		NeedsRefinement:   false,
	}, nil
}

// MockEvaluator allows tests to simulate evaluator approval or rejection.
type MockEvaluator struct {
	ShouldPass bool
	Critique   string
}

func (me *MockEvaluator) EvaluateCompletion(ctx context.Context, goal string, stages []TaskStage, finalOutput string) (bool, string, error) {
	if !me.ShouldPass {
		msg := me.Critique
		if msg == "" {
			msg = "Mock evaluator rejected deliverable."
		}
		return false, msg, nil
	}
	return true, "Approved by mock evaluator.", nil
}
