package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
)

var (
	ErrTaskBudgetExceeded    = errors.New("task budget limit exceeded; execution stopped by policy engine")
	ErrRequestBudgetExceeded = errors.New("single request cost estimate exceeds maximum permitted ceiling")
	ErrMaxStepsExceeded      = errors.New("maximum execution steps threshold reached; preventing run-away execution")
	ErrMaxHandoffsExceeded   = errors.New("maximum cross-model handoffs limit reached")
	ErrLoopDetected          = errors.New("execution loop detected: identical actions repeated consecutively")
	ErrEmergencyShutdown     = errors.New("engine emergency execution shutdown is active; all paid operations halted")
)

// SafetyLimits defines configurable boundaries for autonomous tasks.
type SafetyLimits struct {
	MaxTaskBudgetCredits    int64 `json:"maxTaskBudgetCredits"`    // e.g. 5000 credits
	MaxRequestBudgetCredits int64 `json:"maxRequestBudgetCredits"` // e.g. 1500 credits
	MaxHandoffs             int   `json:"maxHandoffs"`             // e.g. 5
	MaxExecutionSteps       int   `json:"maxExecutionSteps"`       // e.g. 20
	MaxConsecutiveRetries   int   `json:"maxConsecutiveRetries"`   // e.g. 3
	MaxLoopRepetitions      int   `json:"maxLoopRepetitions"`      // e.g. 2 identical hashes
}

// DefaultSafetyLimits provides production-tested guardrails.
func DefaultSafetyLimits() SafetyLimits {
	return SafetyLimits{
		MaxTaskBudgetCredits:    5000,
		MaxRequestBudgetCredits: 1500,
		MaxHandoffs:             5,
		MaxExecutionSteps:       20,
		MaxConsecutiveRetries:   3,
		MaxLoopRepetitions:      2,
	}
}

// PolicyEngine enforces spending limits, step caps, loop guards, and emergency stop controls.
type PolicyEngine struct {
	mu                sync.RWMutex
	limits            SafetyLimits
	emergencyShutdown bool
	shutdownReason    string
	actionHistory     map[string][]string // key: taskID -> slice of action hashes
}

// NewPolicyEngine creates a safety policy engine.
func NewPolicyEngine(limits SafetyLimits) *PolicyEngine {
	return &PolicyEngine{
		limits:        limits,
		actionHistory: make(map[string][]string),
	}
}

// CheckEmergencyStatus verifies that the emergency kill switch is not engaged.
func (pe *PolicyEngine) CheckEmergencyStatus() error {
	pe.mu.RLock()
	defer pe.mu.RUnlock()

	if pe.emergencyShutdown {
		return fmt.Errorf("%w: %s", ErrEmergencyShutdown, pe.shutdownReason)
	}
	return nil
}

// ActivateEmergencyShutdown halts all running operations immediately.
func (pe *PolicyEngine) ActivateEmergencyShutdown(reason string) {
	pe.mu.Lock()
	defer pe.mu.Unlock()

	pe.emergencyShutdown = true
	pe.shutdownReason = reason
}

// DeactivateEmergencyShutdown restores normal operations after review.
func (pe *PolicyEngine) DeactivateEmergencyShutdown() {
	pe.mu.Lock()
	defer pe.mu.Unlock()

	pe.emergencyShutdown = false
	pe.shutdownReason = ""
}

// IsEmergencyActive returns whether shutdown is active.
func (pe *PolicyEngine) IsEmergencyActive() bool {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	return pe.emergencyShutdown
}

// ValidateRequestCost checks if an estimated request fits within policy limits.
func (pe *PolicyEngine) ValidateRequestCost(estimatedCredits int64) error {
	if err := pe.CheckEmergencyStatus(); err != nil {
		return err
	}
	if estimatedCredits > pe.limits.MaxRequestBudgetCredits {
		return fmt.Errorf("%w: estimated %d credits exceeds limit of %d",
			ErrRequestBudgetExceeded, estimatedCredits, pe.limits.MaxRequestBudgetCredits)
	}
	return nil
}

// ValidateTaskProgress checks budget, step count, and handoff count.
func (pe *PolicyEngine) ValidateTaskProgress(currentCredits, stepCount, handoffCount int64) error {
	if err := pe.CheckEmergencyStatus(); err != nil {
		return err
	}

	if currentCredits > pe.limits.MaxTaskBudgetCredits {
		return fmt.Errorf("%w: consumed %d credits exceeds limit %d",
			ErrTaskBudgetExceeded, currentCredits, pe.limits.MaxTaskBudgetCredits)
	}

	if int(stepCount) > pe.limits.MaxExecutionSteps {
		return fmt.Errorf("%w: current steps %d exceeds limit %d",
			ErrMaxStepsExceeded, stepCount, pe.limits.MaxExecutionSteps)
	}

	if int(handoffCount) > pe.limits.MaxHandoffs {
		return fmt.Errorf("%w: handoffs %d exceeds limit %d",
			ErrMaxHandoffsExceeded, handoffCount, pe.limits.MaxHandoffs)
	}

	return nil
}

// RecordActionAndCheckLoop hashes an action signature to detect repetitive loops.
func (pe *PolicyEngine) RecordActionAndCheckLoop(taskID, actionIdentifier, payload string) error {
	pe.mu.Lock()
	defer pe.mu.Unlock()

	h := sha256.Sum256([]byte(fmt.Sprintf("%s:%s", actionIdentifier, payload)))
	hashStr := hex.EncodeToString(h[:8])

	history := pe.actionHistory[taskID]
	consecutive := 0
	for i := len(history) - 1; i >= 0; i-- {
		if history[i] == hashStr {
			consecutive++
		} else {
			break
		}
	}

	pe.actionHistory[taskID] = append(history, hashStr)

	if consecutive >= pe.limits.MaxLoopRepetitions {
		return fmt.Errorf("%w: action %q repeated %d times in sequence",
			ErrLoopDetected, actionIdentifier, consecutive+1)
	}
	return nil
}

// ClearTaskHistory cleans up memory when a task completes.
func (pe *PolicyEngine) ClearTaskHistory(taskID string) {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	delete(pe.actionHistory, taskID)
}
