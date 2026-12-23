package domain

import "time"

// ImplementationMode distinguishes real live provider adapters from simulated local sandbox adapters.
type ImplementationMode string

const (
	ModeLiveHTTP         ImplementationMode = "live_http"
	ModeSimulatedSandbox ImplementationMode = "simulated_sandbox"
)

// VerificationStatus communicates the honest verification state of an integration.
type VerificationStatus string

const (
	VerificationMissingCredentials VerificationStatus = "unverified_missing_credentials"
	VerificationConfiguredReady    VerificationStatus = "configured_awaiting_live_call"
	VerificationConnectionVerified VerificationStatus = "connection_verified"
	VerificationRequestFailed      VerificationStatus = "request_failed"
	VerificationSimulatedSandbox   VerificationStatus = "verified_simulated_sandbox"
)

// ProviderStatus communicates the honest lifecycle and readiness status of an AI provider or account:
// unconfigured | configured | validating | ready | error
type ProviderStatus string

const (
	ProviderStatusUnconfigured ProviderStatus = "unconfigured"
	ProviderStatusConfigured   ProviderStatus = "configured"
	ProviderStatusValidating   ProviderStatus = "validating"
	ProviderStatusReady        ProviderStatus = "ready"
	ProviderStatusError        ProviderStatus = "error"
)

// Capabilities explicitly surfaces what a specific provider and model support.
// Koda never assumes uniform capabilities across providers or models.
type Capabilities struct {
	Streaming        bool   `json:"streaming"`
	ToolCalling      bool   `json:"toolCalling"`
	VisionInput      bool   `json:"visionInput"`
	AudioInput       bool   `json:"audioInput"`
	AudioOutput      bool   `json:"audioOutput"`
	SystemPrompt     bool   `json:"systemPrompt"`
	ReasoningTier    string `json:"reasoningTier"`
	MaxContextTokens int    `json:"maxContextTokens"`
	MaxOutputTokens  int    `json:"maxOutputTokens"`
}

// EvidenceStatus indicates the verified implementation and runtime state of an architectural feature.
type EvidenceStatus string

const (
	EvidenceStatusProposed        EvidenceStatus = "Proposed"
	EvidenceStatusImplemented     EvidenceStatus = "Implemented"
	EvidenceStatusRuntimeVerified EvidenceStatus = "Runtime-verified"
	EvidenceStatusMockedSimulated EvidenceStatus = "Mocked/Simulated"
)

// EvidenceRecord documents an audited capability, verification milestone, or security mechanism.
type EvidenceRecord struct {
	ID                   string         `json:"id"`
	Title                string         `json:"title"`
	Category             string         `json:"category"` // Security, Architecture, Verification, Runtime
	Status               EvidenceStatus `json:"status"`   // Proposed | Implemented | Runtime-verified | Mocked/Simulated
	Summary              string         `json:"summary"`
	VerificationArtifact string         `json:"verificationArtifact"`
	VerifiedAt           string         `json:"verifiedAt"`
}

// ModelSpec defines a specific model exposed by a provider adapter.
type ModelSpec struct {
	ID           string       `json:"id"`
	ProviderID   string       `json:"providerId"`
	DisplayName  string       `json:"displayName"`
	Description  string       `json:"description"`
	Capabilities Capabilities `json:"capabilities"`
}

// IntegrationMechanism classifies the official integration architecture supported for an ecosystem.
type IntegrationMechanism string

const (
	MechanismLocalDiagnostic   IntegrationMechanism = "local_diagnostic"   // Built-in offline simulation; zero network/credentials
	MechanismOAuth2PKCE        IntegrationMechanism = "oauth2_pkce"        // Standard 3rd-party OAuth 2.0 PKCE / Device flow
	MechanismEnterprisePartner IntegrationMechanism = "enterprise_partner" // Enterprise partner agreement / Copilot Studio certification
	MechanismDeveloperAPIKey   IntegrationMechanism = "developer_api_key"  // Direct developer API Key (BYOK fallback)
	MechanismClosedEcosystem   IntegrationMechanism = "closed_ecosystem"   // Closed proprietary service; no public client API
)

// ProviderInfo describes a registered AI provider and its current runtime readiness.
type ProviderInfo struct {
	ID                    string               `json:"id"`
	Name                  string               `json:"name"`
	Badge                 string               `json:"badge"`
	Description           string               `json:"description"`
	EnvKeyName            string               `json:"envKeyName"`
	EndpointHost          string               `json:"endpointHost"`
	AuthConfigured        bool                 `json:"authConfigured"`
	ImplementationMode    ImplementationMode   `json:"implementationMode"`
	VerificationStatus    VerificationStatus   `json:"verificationStatus"`
	ProviderStatus        ProviderStatus       `json:"providerStatus"`
	ConnectionState       ConnectionState      `json:"connectionState"`
	StatusNote            string               `json:"statusNote"`
	TargetEcosystemNumber int                  `json:"targetEcosystemNumber,omitempty"` // 1-12
	OfficialAuthMethod    string               `json:"officialAuthMethod,omitempty"`
	ConsumerSubStatus     string               `json:"consumerSubStatus,omitempty"`
	IntegrationMechanism  IntegrationMechanism `json:"integrationMechanism,omitempty"`
	IntegrationBlocker    string               `json:"integrationBlocker,omitempty"`
	Models                []ModelSpec          `json:"models"`
}

// ContextItemKind classifies project context items.
type ContextItemKind string

const (
	ContextKindMemoryNote      ContextItemKind = "memory_note"
	ContextKindFileSnippet     ContextItemKind = "file_snippet"
	ContextKindArchitecturePin ContextItemKind = "architecture_pin"
)

// ProjectContextItem represents a shared piece of project knowledge, file snippet, or pinned memory.
type ProjectContextItem struct {
	ID            string          `json:"id"`
	ProjectID     string          `json:"projectId"`
	Title         string          `json:"title"`
	Kind          ContextItemKind `json:"kind"`
	PathOrRef     string          `json:"pathOrRef,omitempty"`
	Content       string          `json:"content"`
	Pinned        bool            `json:"pinned"`
	TokenEstimate int             `json:"tokenEstimate"`
	CreatedAt     time.Time       `json:"createdAt"`
}

// TaskStatus represents the lifecycle state of a project action item.
type TaskStatus string

const (
	TaskStatusPending    TaskStatus = "pending"
	TaskStatusInProgress TaskStatus = "in_progress"
	TaskStatusCompleted  TaskStatus = "completed"
)

// TaskPriority represents the priority level of a task.
type TaskPriority string

const (
	TaskPriorityLow    TaskPriority = "low"
	TaskPriorityMedium TaskPriority = "medium"
	TaskPriorityHigh   TaskPriority = "high"
)

// TaskItem represents an actionable task or to-do item within a project workspace.
type TaskItem struct {
	ID          string       `json:"id"`
	ProjectID   string       `json:"projectId"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Status      TaskStatus   `json:"status"`
	Priority    TaskPriority `json:"priority"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

// Project represents a workspace container with shared instructions, context, and conversations.
type Project struct {
	ID                 string               `json:"id"`
	UserID             string               `json:"userId,omitempty"`
	Name               string               `json:"name"`
	Slug               string               `json:"slug"`
	Description        string               `json:"description"`
	SystemInstructions string               `json:"systemInstructions"`
	ContextItems       []ProjectContextItem `json:"contextItems"`
	Tasks              []TaskItem           `json:"tasks,omitempty"`
	CreatedAt          time.Time            `json:"createdAt"`
	UpdatedAt          time.Time            `json:"updatedAt"`
}

// SearchResultType classifies matches found during project workspace search.
type SearchResultType string

const (
	SearchResultContextItem  SearchResultType = "context_item"
	SearchResultTask         SearchResultType = "task"
	SearchResultConversation SearchResultType = "conversation"
)

// ProjectSearchResultItem represents a matching record found during deterministic local search.
type ProjectSearchResultItem struct {
	Type      SearchResultType `json:"type"`
	ID        string           `json:"id"`
	ProjectID string           `json:"projectId"`
	Title     string           `json:"title"`
	Snippet   string           `json:"snippet"`
	Details   string           `json:"details,omitempty"`
	Score     int              `json:"score"`
}

// ProjectSearchResults contains aggregate results of a project search query.
type ProjectSearchResults struct {
	ProjectID string                    `json:"projectId"`
	Query     string                    `json:"query"`
	Total     int                       `json:"total"`
	Results   []ProjectSearchResultItem `json:"results"`
}

// ProjectArchive represents an exported sovereign bundle of a project's context, tasks, and conversations.
type ProjectArchive struct {
	ExportedAt        time.Time      `json:"exportedAt"`
	Project           Project        `json:"project"`
	Conversations     []Conversation `json:"conversations"`
	ContextItemCount  int            `json:"contextItemCount"`
	TaskCount         int            `json:"taskCount"`
	ConversationCount int            `json:"conversationCount"`
}

// MessageRole identifies the speaker in a conversation turn.
type MessageRole string

const (
	RoleSystem    MessageRole = "system"
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
	RoleTool      MessageRole = "tool"
)

// Message represents a single turn in a conversation.
type Message struct {
	ID               string      `json:"id"`
	ConversationID   string      `json:"conversationId"`
	Role             MessageRole `json:"role"`
	Content          string      `json:"content"`
	ProviderID       string      `json:"providerId,omitempty"`
	ModelID          string      `json:"modelId,omitempty"`
	Simulated        bool        `json:"simulated"`
	ContextItemCount int         `json:"contextItemCount"`
	TokenEstimate    int         `json:"tokenEstimate"`
	LatencyMs        int64       `json:"latencyMs,omitempty"`
	ToolApprovalID   string      `json:"toolApprovalId,omitempty"`
	CreatedAt        time.Time   `json:"createdAt"`
}

// Conversation represents a persistent thread of messages bound to a project.
type Conversation struct {
	ID              string    `json:"id"`
	UserID          string    `json:"userId,omitempty"`
	ProjectID       string    `json:"projectId"`
	Title           string    `json:"title"`
	TitleCustomized bool      `json:"titleCustomized,omitempty"`
	ProviderID      string    `json:"providerId"`
	ModelID         string    `json:"modelId"`
	Messages        []Message `json:"messages"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// ToolRiskLevel classifies the security impact of an agent tool.
type ToolRiskLevel string

const (
	RiskReadOnly          ToolRiskLevel = "read_only"
	RiskWorkspaceWrite    ToolRiskLevel = "workspace_write"
	RiskExternalExecution ToolRiskLevel = "external_execution"
)

// ToolSpec defines a bounded capability in the Koda agent runtime.
type ToolSpec struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	RiskLevel        ToolRiskLevel `json:"riskLevel"`
	RequiresApproval bool          `json:"requiresApproval"`
	InputSchemaHint  string        `json:"inputSchemaHint"`
}

// ApprovalStatus tracks the lifecycle of a consequential tool execution request.
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalExecuted ApprovalStatus = "executed"
	ApprovalFailed   ApprovalStatus = "failed"
)

// ToolApprovalRequest records a permission-gated tool invocation requiring explicit user consent.
type ToolApprovalRequest struct {
	ID             string            `json:"id"`
	ProjectID      string            `json:"projectId"`
	ConversationID string            `json:"conversationId,omitempty"`
	ToolID         string            `json:"toolId"`
	ToolName       string            `json:"toolName"`
	RiskLevel      ToolRiskLevel     `json:"riskLevel"`
	Arguments      map[string]string `json:"arguments"`
	Reason         string            `json:"reason"`
	Status         ApprovalStatus    `json:"status"`
	Output         string            `json:"output,omitempty"`
	ResolvedBy     string            `json:"resolvedBy,omitempty"`
	CreatedAt      time.Time         `json:"createdAt"`
	ResolvedAt     *time.Time        `json:"resolvedAt,omitempty"`
}

// AuditEvent captures security-relevant actions in the workspace.
type AuditEvent struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	TargetID  string    `json:"targetId"`
	Summary   string    `json:"summary"`
}

// EstimateTokens provides a fast, deterministic heuristic (~4 chars per token) for context budgeting.
func EstimateTokens(text string) int {
	if len(text) == 0 {
		return 0
	}
	est := (len(text) + 3) / 4
	if est < 1 {
		return 1
	}
	return est
}

// StepStatus describes the lifecycle state of an execution step in a TaskPlan.
type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepCompleted  StepStatus = "completed"
	StepFailed     StepStatus = "failed"
)

// PlanStep defines an inspectable single action within a TaskPlan.
type PlanStep struct {
	ID          string            `json:"id"`
	MilestoneID string            `json:"milestoneId,omitempty"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	ToolName    string            `json:"toolName,omitempty"`
	ToolArgs    map[string]string `json:"toolArgs,omitempty"`
	Status      StepStatus        `json:"status"`
	Result      string            `json:"result,omitempty"`
	Error       string            `json:"error,omitempty"`
	StartedAt   *time.Time        `json:"startedAt,omitempty"`
	CompletedAt *time.Time        `json:"completedAt,omitempty"`
}

// Milestone groups related steps toward a key deliverable.
type Milestone struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      StepStatus `json:"status"`
}

// TaskPlan represents an ordered, inspectable plan synthesized to achieve a specific goal.
type TaskPlan struct {
	ID               string      `json:"id"`
	ProjectID        string      `json:"projectId"`
	ConversationID   string      `json:"conversationId,omitempty"`
	Goal             string      `json:"goal"`
	Complexity       string      `json:"complexity"` // simple, medium, complex
	Milestones       []Milestone `json:"milestones"`
	Steps            []PlanStep  `json:"steps"`
	CurrentStepIndex int         `json:"currentStepIndex"`
	Status           StepStatus  `json:"status"`
	Deliverable      string      `json:"deliverable,omitempty"`
	CreatedAt        time.Time   `json:"createdAt"`
	UpdatedAt        time.Time   `json:"updatedAt"`
}

// PlanExecutionEvent is streamed over SSE during plan execution.
type PlanExecutionEvent struct {
	Type        string    `json:"type"` // "plan_created", "step_started", "step_completed", "plan_completed", "plan_failed"
	PlanID      string    `json:"planId"`
	StepIndex   int       `json:"stepIndex"`
	Step        *PlanStep `json:"step,omitempty"`
	Deliverable string    `json:"deliverable,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// AuthType identifies the credential mechanism for an account.
type AuthType string

const (
	AuthTypeAPIKey       AuthType = "api_key"
	AuthTypeSessionToken AuthType = "session_token"
	AuthTypeOAuthBearer  AuthType = "oauth_bearer"
)

// AccountStatus tracks the operational health of a connected provider account.
type AccountStatus string

const (
	AccountStatusActive      AccountStatus = "active"
	AccountStatusDisabled    AccountStatus = "disabled"
	AccountStatusRateLimited AccountStatus = "rate_limited"
)

// ConnectionState communicates the truthful connection status of a provider or account.
// Koda never fabricates or pretends a provider is connected without genuine credentials.
type ConnectionState string

const (
	// Primary lifecycle states (Section 6)
	ConnectionStateNotConnected           ConnectionState = "not_connected"
	ConnectionStateMissingCredentials     ConnectionState = "missing_credentials"
	ConnectionStateConfiguredUnvalidated  ConnectionState = "configured_unvalidated"
	ConnectionStateAuthFailed             ConnectionState = "auth_failed"
	ConnectionStateConnectedValidated     ConnectionState = "connected_validated"
	ConnectionStateTemporarilyUnavailable ConnectionState = "temporarily_unavailable"
	ConnectionStateUnsupportedIntegration ConnectionState = "unsupported_integration"
	ConnectionStateDevelopmentSimulator   ConnectionState = "development_simulator"

	// Aliases maintained for backwards compatibility with tests and domain models
	ConnectionStateAuthorizationRequired   ConnectionState = "authorization_required"
	ConnectionStateConnected               ConnectionState = "connected"
	ConnectionStateConnectionFailed        ConnectionState = "connection_failed"
	ConnectionStateUnavailable             ConnectionState = "unavailable"
	ConnectionStateLimitedCapabilities     ConnectionState = "limited_capabilities"
	ConnectionStateReauthorizationRequired ConnectionState = "reauthorization_required"
)

// TaskCategory classifies tasks for intelligent routing assignments.
type TaskCategory string

const (
	TaskCategoryGeneral  TaskCategory = "general"
	TaskCategoryCoding   TaskCategory = "coding"
	TaskCategoryResearch TaskCategory = "research"
	TaskCategoryDesign   TaskCategory = "design_uiux"
	TaskCategoryAnalysis TaskCategory = "analysis_synthesis"
)

// CodingSelectionPolicy determines how coding tasks are routed.
type CodingSelectionPolicy string

const (
	CodingPolicyAskEachTime      CodingSelectionPolicy = "ask_each_time" // Mandatory default policy
	CodingPolicyAssignedProvider CodingSelectionPolicy = "assigned_provider"
)

// RoutingPreferences controls persistent task-specific provider selection and multi-model policies.
type RoutingPreferences struct {
	DefaultCodingPolicy     CodingSelectionPolicy   `json:"defaultCodingPolicy"`     // "ask_each_time" (DEFAULT)
	MultiModelCollaboration bool                    `json:"multiModelCollaboration"` // false (OFF by default)
	ProviderAssignments     map[TaskCategory]string `json:"providerAssignments"`     // TaskCategory -> ProviderID
	UpdatedAt               time.Time               `json:"updatedAt"`
}

// UserModelPreferences stores per-user routing mode and enabled manual models.
type UserModelPreferences struct {
	RoutingMode          string    `json:"routingMode"`          // "auto" | "manual"
	EnabledModels        []string  `json:"enabledModels"`        // ["provider:model", ...]
	PreferredManualModel string    `json:"preferredManualModel"` // "provider:model"
	UpdatedAt            time.Time `json:"updatedAt"`
}

// UserAPIKey stores a user-supplied encrypted provider or AiRouter API key.
type UserAPIKey struct {
	ProviderID      string    `json:"providerId"`
	BaseURL         string    `json:"baseUrl,omitempty"`
	EncryptedSecret string    `json:"encryptedSecret,omitempty"`
	MaskedSecret    string    `json:"maskedSecret"`
	Enabled         bool      `json:"enabled"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// UserAPIKeyView is the safe, non-secret representation returned to clients.
type UserAPIKeyView struct {
	ProviderID   string    `json:"providerId"`
	BaseURL      string    `json:"baseUrl,omitempty"`
	MaskedSecret string    `json:"maskedSecret"`
	Enabled      bool      `json:"enabled"`
	Configured   bool      `json:"configured"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// DefaultRoutingPreferences returns Koda's standard baseline routing policies:
// Coding selection: ASK EACH TIME; Multi-model collaboration: OFF BY DEFAULT.
func DefaultRoutingPreferences() RoutingPreferences {
	return RoutingPreferences{
		DefaultCodingPolicy:     CodingPolicyAskEachTime,
		MultiModelCollaboration: false,
		ProviderAssignments: map[TaskCategory]string{
			TaskCategoryGeneral:  "gemini",
			TaskCategoryCoding:   "", // Empty enforces Ask Each Time
			TaskCategoryResearch: "perplexity",
			TaskCategoryDesign:   "claude",
			TaskCategoryAnalysis: "gemini",
		},
		UpdatedAt: time.Now().UTC(),
	}
}

// UserProfile represents the primary user identity and their linked emails for federated routing.
type UserProfile struct {
	ID                 string              `json:"id"`
	Email              string              `json:"email"`
	Name               string              `json:"name"`
	AvatarURL          string              `json:"avatarUrl,omitempty"`
	IsPrimary          bool                `json:"isPrimary"`
	LinkedEmails       []string            `json:"linkedEmails"`
	RoutingPreferences RoutingPreferences  `json:"routingPreferences"`
	AuthStatus         string              `json:"authStatus"` // "local_configured" (offline) or "google_authenticated" (signed in with Google)
	GoogleIdentity     *GoogleUserIdentity `json:"googleIdentity,omitempty"`
	CreatedAt          time.Time           `json:"createdAt"`
	UpdatedAt          time.Time           `json:"updatedAt"`
}

// GoogleUserIdentity captures cryptographically verified OpenID Connect claims from Google.
type GoogleUserIdentity struct {
	Subject         string    `json:"sub"` // Stable, immutable Google Subject ID
	Email           string    `json:"email"`
	EmailVerified   bool      `json:"emailVerified"`
	Name            string    `json:"name"`
	GivenName       string    `json:"givenName,omitempty"`
	FamilyName      string    `json:"familyName,omitempty"`
	Picture         string    `json:"picture,omitempty"`
	AuthenticatedAt time.Time `json:"authenticatedAt"`
}

// UserSession represents an active authenticated Koda application session.
type UserSession struct {
	ID         string              `json:"id"`
	UserID     string              `json:"userId,omitempty"`
	AuthMethod string              `json:"authMethod,omitempty"` // "koda_native" | "google_oidc"
	GoogleSub  string              `json:"googleSub,omitempty"`
	GoogleUser *GoogleUserIdentity `json:"googleUser,omitempty"`
	CreatedAt  time.Time           `json:"createdAt"`
	ExpiresAt  time.Time           `json:"expiresAt"`
	LastSeenAt time.Time           `json:"lastSeenAt"`
}

// ProviderAccount represents an individual connected account for a provider.
// Koda allows multiple accounts per provider (e.g. Primary Work vs Secondary Personal).
type ProviderAccount struct {
	ID               string          `json:"id"`
	ProviderID       string          `json:"providerId"`
	Label            string          `json:"label"`
	Email            string          `json:"email"`
	IsPrimary        bool            `json:"isPrimary"`
	IsSecondary      bool            `json:"isSecondary"`
	AccountTier      string          `json:"accountTier,omitempty"` // e.g. "Plus", "Pro", "Team", "Free"
	AuthType         AuthType        `json:"authType"`
	EncryptedSecret  string          `json:"-"`
	MaskedSecret     string          `json:"maskedSecret"`
	Priority         int             `json:"priority"` // Higher = preferred
	Status           AccountStatus   `json:"status"`
	ProviderStatus   ProviderStatus  `json:"providerStatus"`
	ConnectionState  ConnectionState `json:"connectionState"`
	StatusNote       string          `json:"statusNote,omitempty"`
	AssignedCategory TaskCategory    `json:"assignedCategory,omitempty"`
	RequestCount     int             `json:"requestCount"`
	TokensUsed       int             `json:"tokensUsed"`
	RateLimitReset   *time.Time      `json:"rateLimitReset,omitempty"`
	CreatedAt        time.Time       `json:"createdAt"`
	LastUsedAt       *time.Time      `json:"lastUsedAt,omitempty"`
}

// ModelContribution records a single model's generation in a debate session.
type ModelContribution struct {
	AccountID     string `json:"accountId"`
	ProviderID    string `json:"providerId"`
	ModelID       string `json:"modelId"`
	ModelName     string `json:"modelName"`
	Content       string `json:"content"`
	LatencyMs     int64  `json:"latencyMs"`
	TokenEstimate int    `json:"tokenEstimate"`
}

// PeerCritique records an adversarial evaluation from one model assessing another.
type PeerCritique struct {
	ReviewerModelID string   `json:"reviewerModelId"`
	ReviewerName    string   `json:"reviewerName"`
	TargetModelID   string   `json:"targetModelId"`
	TargetName      string   `json:"targetName"`
	Score           int      `json:"score"` // 1 - 10
	Critique        string   `json:"critique"`
	FallaciesFound  []string `json:"fallaciesFound,omitempty"`
}

// AttributionItem maps a specific component of the synthesized output to its contributing model.
type AttributionItem struct {
	Section string `json:"section"`
	ModelID string `json:"modelId"`
	Role    string `json:"role"`
}

// DebateConsensusReport represents the final synthesized result of a multi-model debate.
type DebateConsensusReport struct {
	ID               string              `json:"id"`
	Prompt           string              `json:"prompt"`
	Stage            string              `json:"stage"` // "generating", "critiquing", "synthesizing", "consensus_reached"
	Contributions    []ModelContribution `json:"contributions"`
	Critiques        []PeerCritique      `json:"critiques"`
	SynthesizedBody  string              `json:"synthesizedBody"`
	ConsensusScore   float64             `json:"consensusScore"` // e.g. 9.4 / 10
	Attributions     []AttributionItem   `json:"attributions"`
	DissentingNotes  []string            `json:"dissentingNotes,omitempty"`
	LeadModelID      string              `json:"leadModelId"`
	RequiresApproval bool                `json:"requiresApproval"`
	CreatedAt        time.Time           `json:"createdAt"`
}

// DebateStreamEvent is streamed over SSE during debate-consensus execution.
type DebateStreamEvent struct {
	Type         string                 `json:"type"` // "debate_started", "contribution_received", "critique_completed", "consensus_synthesized", "debate_failed"
	Stage        string                 `json:"stage"`
	Contribution *ModelContribution     `json:"contribution,omitempty"`
	Critique     *PeerCritique          `json:"critique,omitempty"`
	Report       *DebateConsensusReport `json:"report,omitempty"`
	Error        string                 `json:"error,omitempty"`
}
