package engine

import (
	"time"
)

// OperatingMode defines whether Koda autonomously orchestrates or respects manual user selection.
type OperatingMode string

const (
	ModeAutonomous OperatingMode = "autonomous" // Default: Koda chooses models, tools, and plans
	ModeManual     OperatingMode = "manual"     // User explicitly selects provider and model
)

// TaskStatus represents the lifecycle states of an autonomous task.
type TaskStatus string

const (
	StatusCreated            TaskStatus = "CREATED"
	StatusPlanning           TaskStatus = "PLANNING"
	StatusWaitingForApproval TaskStatus = "WAITING_FOR_APPROVAL"
	StatusExecuting          TaskStatus = "EXECUTING"
	StatusObserving          TaskStatus = "OBSERVING"
	StatusEvaluating         TaskStatus = "EVALUATING"
	StatusCompleted          TaskStatus = "COMPLETED"
	StatusFailed             TaskStatus = "FAILED"
	StatusCancelled          TaskStatus = "CANCELLED"
	StatusPaused             TaskStatus = "PAUSED"
)

// TaskIntent classifies the primary nature of a user's request.
type TaskIntent string

const (
	IntentCoding         TaskIntent = "coding"
	IntentResearch       TaskIntent = "research"
	IntentDesign         TaskIntent = "design"
	IntentAnalysis       TaskIntent = "analysis"
	IntentMathLogic      TaskIntent = "math_logic"
	IntentGeneral        TaskIntent = "general"
	IntentComplexProject TaskIntent = "complex_project"
)

// AIClassification represents structured classification produced by Level 2 AI classification.
type AIClassification struct {
	PrimaryIntent          TaskIntent      `json:"primary_intent"`
	SecondaryIntents       []TaskIntent    `json:"secondary_intents"`
	Complexity             ComplexityLevel `json:"complexity"`
	RequiredCapabilities   []string        `json:"required_capabilities"`
	RequiredSpecialists    []string        `json:"required_specialists"`
	CollaborationNecessary bool            `json:"collaboration_necessary"`
	ResearchNecessary      bool            `json:"research_necessary"`
	PlanningNecessary      bool            `json:"planning_necessary"`
	Confidence             float64         `json:"confidence"`
	Reasoning              string          `json:"reasoning,omitempty"`
}

// EvaluationResult represents detailed quality assessment from the Phase 4 evaluator.
type EvaluationResult struct {
	Passed                bool     `json:"passed"`
	Critique              string   `json:"critique"`
	Score                 int      `json:"score"` // 0-100
	CompletenessScore     int      `json:"completeness_score"`
	CorrectnessScore      int      `json:"correctness_score"`
	NeedsRefinement       bool     `json:"needs_refinement"`
	RefinementSuggestions string   `json:"refinement_suggestions,omitempty"`
	MissingRequirements   []string `json:"missing_requirements,omitempty"`
}

// ComplexityLevel classifies computational and planning complexity.
type ComplexityLevel string

const (
	ComplexityLow    ComplexityLevel = "low"
	ComplexityMedium ComplexityLevel = "medium"
	ComplexityHigh   ComplexityLevel = "high"
)

// PermissionTier defines the risk and authorization boundary of a tool or action.
type PermissionTier string

const (
	Tier0ReadOnly   PermissionTier = "TIER_0_READ_ONLY"  // Safe information inspection, web reading, search
	Tier1Reversible PermissionTier = "TIER_1_REVERSIBLE" // Local project file creation, draft edits, memory pinning
	Tier2Sensitive  PermissionTier = "TIER_2_SENSITIVE"  // Deployment, deletion, external execution, publishing (Requires approval)
)

// ModelCapability describes the verified features, capabilities, and pricing of a registered model.
type ModelCapability struct {
	ProviderID       string   `json:"providerId"`
	ModelID          string   `json:"modelId"`
	DisplayName      string   `json:"displayName"`
	CodingScore      int      `json:"codingScore"`    // 0-100 rating
	ResearchScore    int      `json:"researchScore"`  // 0-100 rating
	ReasoningScore   int      `json:"reasoningScore"` // 0-100 rating
	DesignScore      int      `json:"designScore"`    // 0-100 rating
	VisionSupport    bool     `json:"visionSupport"`
	ToolCallSupport  bool     `json:"toolCallSupport"`
	StreamingSupport bool     `json:"streamingSupport"`
	ContextLimit     int      `json:"contextLimit"`   // in tokens
	MaxOutput        int      `json:"maxOutput"`      // in tokens
	InputCostPerM    int64    `json:"inputCostPerM"`  // in integer credit units
	OutputCostPerM   int64    `json:"outputCostPerM"` // in integer credit units
	Available        bool     `json:"available"`
	ReliabilityScore float64  `json:"reliabilityScore"` // 0.0 to 1.0 based on health checks
	Tags             []string `json:"tags,omitempty"`
}

// RoutingDecision records an explainable model selection choice.
type RoutingDecision struct {
	SelectedProvider string          `json:"selectedProvider"`
	SelectedModel    string          `json:"selectedModel"`
	Reason           string          `json:"reason"`
	TaskIntent       TaskIntent      `json:"taskIntent"`
	Complexity       ComplexityLevel `json:"complexity"`
	Alternatives     []string        `json:"alternatives"`
	EstimatedCost    int64           `json:"estimatedCost"`
	Capabilities     []string        `json:"capabilities"`
	FallbackOptions  []string        `json:"fallbackOptions"`
	ConfidenceScore  float64         `json:"confidenceScore"`
	Timestamp        time.Time       `json:"timestamp"`
}

// TaskStage represents a discrete step in a multi-stage execution plan.
type TaskStage struct {
	ID               string         `json:"id"`
	StageNumber      int            `json:"stageNumber"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Intent           TaskIntent     `json:"intent"`
	AssignedProvider string         `json:"assignedProvider"`
	AssignedModel    string         `json:"assignedModel"`
	RequiredTier     PermissionTier `json:"requiredTier"`
	Tools            []string       `json:"tools,omitempty"`
	Status           TaskStatus     `json:"status"`
	DependsOn        []string       `json:"dependsOn,omitempty"` // IDs of stages that must complete before this stage starts
	Strategy         string         `json:"strategy,omitempty"`  // "single", "parallel", "sequential", "collaborative"
	InputContext     string         `json:"inputContext,omitempty"`
	InputArtifacts   []string       `json:"inputArtifacts,omitempty"`
	OutputSummary    string         `json:"outputSummary,omitempty"`
	Artifacts        []string       `json:"artifacts,omitempty"`
	TokensUsed       int64          `json:"tokensUsed"`
	CreditsCharged   int64          `json:"creditsCharged"`
	StartedAt        *time.Time     `json:"startedAt,omitempty"`
	CompletedAt      *time.Time     `json:"completedAt,omitempty"`
	ErrorNote        string         `json:"errorNote,omitempty"`
}

// TaskRecord represents an end-to-end autonomous task tracked by Koda.
type TaskRecord struct {
	ID              string            `json:"id"`
	UserID          string            `json:"userId"`
	ProjectID       string            `json:"projectId"`
	ConversationID  string            `json:"conversationId,omitempty"`
	Goal            string            `json:"goal"`
	Mode            OperatingMode     `json:"mode"`
	Status          TaskStatus        `json:"status"`
	Intent          TaskIntent        `json:"intent"`
	Complexity      ComplexityLevel   `json:"complexity"`
	Stages          []TaskStage       `json:"stages"`
	CurrentStage    int               `json:"currentStage"`
	Decision        *RoutingDecision  `json:"decision,omitempty"`
	Classification  *AIClassification `json:"classification,omitempty"`
	Evaluation      *EvaluationResult `json:"evaluation,omitempty"`
	RefinementCount int               `json:"refinementCount,omitempty"`
	PendingAction   *PendingApproval  `json:"pendingAction,omitempty"`
	EstimatedCost   int64             `json:"estimatedCost"`
	TotalTokens     int64             `json:"totalTokens"`
	TotalCredits    int64             `json:"totalCredits"`
	FinalOutput     string            `json:"finalOutput,omitempty"`
	CreatedAt       time.Time         `json:"createdAt"`
	UpdatedAt       time.Time         `json:"updatedAt"`
	CompletedAt     *time.Time        `json:"completedAt,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// PendingApproval represents a sensitive operation awaiting explicit user confirmation.
type PendingApproval struct {
	ApprovalID     string         `json:"approvalId"`
	TaskID         string         `json:"taskId"`
	StageID        string         `json:"stageId"`
	UserID         string         `json:"userId,omitempty"`
	Tier           PermissionTier `json:"tier"`
	ActionTitle    string         `json:"actionTitle"`
	Description    string         `json:"description"`
	ToolName       string         `json:"toolName"`
	Parameters     map[string]any `json:"parameters"`
	CreatedAt      time.Time      `json:"createdAt"`
	ExpiresAt      time.Time      `json:"expiresAt"`
	Resolved       bool           `json:"resolved"`
	AutoApprovable bool           `json:"autoApprovable"`
}

// EngineEvent defines an SSE progress event streamed during task execution.
type EngineEvent struct {
	EventID   string    `json:"eventId"`
	Type      string    `json:"type"` // e.g. task.created, stage.started, model.selected, execution.completed
	TaskID    string    `json:"taskId"`
	StageID   string    `json:"stageId,omitempty"`
	Message   string    `json:"message"`
	Payload   any       `json:"payload,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// EngineSettings encapsulates user-configurable engine defaults and thresholds.
type EngineSettings struct {
	DefaultMode        OperatingMode `json:"defaultMode"`
	MaxHandoffs        int           `json:"maxHandoffs"`       // e.g. 5
	MaxExecutionSteps  int           `json:"maxExecutionSteps"` // e.g. 20
	MaxRetries         int           `json:"maxRetries"`        // e.g. 3
	MaxTaskBudget      int64         `json:"maxTaskBudget"`     // in credits
	MaxRequestBudget   int64         `json:"maxRequestBudget"`  // in credits
	CloudBrowserActive bool          `json:"cloudBrowserActive"`
	RequireTier2Prompt bool          `json:"requireTier2Prompt"`
}

// DefaultEngineSettings provides safe production defaults.
func DefaultEngineSettings() EngineSettings {
	return EngineSettings{
		DefaultMode:        ModeAutonomous,
		MaxHandoffs:        5,
		MaxExecutionSteps:  20,
		MaxRetries:         3,
		MaxTaskBudget:      5000, // 5000 credits = $5.00 limit
		MaxRequestBudget:   1500, // 1500 credits = $1.50 limit
		CloudBrowserActive: true,
		RequireTier2Prompt: true,
	}
}
