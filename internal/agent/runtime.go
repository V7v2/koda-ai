package agent

import (
	"errors"
	"fmt"
	"strings"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/security"
	"kodadev.in/koda/internal/store"
)

var (
	ErrUnknownTool       = errors.New("requested agent tool is not registered")
	ErrAlreadyResolved   = errors.New("tool approval request has already been resolved")
	ErrInvalidToolParams = errors.New("invalid or missing tool arguments")
)

// Runtime manages bounded agent tools, risk policies, and explicit permission gates.
// Arbitrary shell execution is intentionally excluded by design.
type Runtime struct {
	store     *store.Store
	tools     []domain.ToolSpec
	loopGuard *LoopGuard
}

func NewRuntime(st *store.Store) *Runtime {
	return &Runtime{
		store:     st,
		loopGuard: NewLoopGuard(DefaultLoopGuardConfig()),
		tools: []domain.ToolSpec{
			{
				ID:               "workspace.search_context",
				Name:             "Search Project Context & History",
				Description:      "Read-only search across the active project's context items and conversation messages.",
				RiskLevel:        domain.RiskReadOnly,
				RequiresApproval: false,
				InputSchemaHint:  `{"query": "search keyword"}`,
			},
			{
				ID:               "workspace.calculate_math",
				Name:             "Deterministic Math Evaluator",
				Description:      "Safely evaluates mathematical and arithmetic expressions without external code execution.",
				RiskLevel:        domain.RiskReadOnly,
				RequiresApproval: false,
				InputSchemaHint:  `{"expression": "(150000 - 12000) / 150000 * 100"}`,
			},
			{
				ID:               "workspace.pin_memory_note",
				Name:             "Pin Contextual Memory Note",
				Description:      "Writes a new persistent memory note into the project's shared context window. Requires explicit operator approval.",
				RiskLevel:        domain.RiskWorkspaceWrite,
				RequiresApproval: true,
				InputSchemaHint:  `{"title": "Note title", "content": "Note body"}`,
			},
			{
				ID:               "workspace.snapshot_audit_summary",
				Name:             "Write Security Audit Digest to Project",
				Description:      "Compiles recent workspace security audit events and writes a pinned digest into the project context. Requires explicit operator approval.",
				RiskLevel:        domain.RiskWorkspaceWrite,
				RequiresApproval: true,
				InputSchemaHint:  `{"title": "Audit Digest Title"}`,
			},
		},
	}
}

// ResetLoopGuard clears all tool call loop-tracking histories.
func (r *Runtime) ResetLoopGuard() {
	if r.loopGuard != nil {
		r.loopGuard.ResetAll()
	}
}

// ListTools returns all bounded tools registered in the agent runtime.
func (r *Runtime) ListTools() []domain.ToolSpec {
	out := make([]domain.ToolSpec, len(r.tools))
	copy(out, r.tools)
	return out
}

// FindTool looks up a tool specification by ID.
func (r *Runtime) FindTool(toolID string) (domain.ToolSpec, bool) {
	for _, t := range r.tools {
		if t.ID == toolID {
			return t, true
		}
	}
	return domain.ToolSpec{}, false
}

// RequestExecution either executes a read-only tool immediately or queues a pending approval request for consequential tools.
func (r *Runtime) RequestExecution(projectID, conversationID, toolID string, args map[string]string, reason string) (domain.ToolApprovalRequest, error) {
	spec, ok := r.FindTool(toolID)
	if !ok {
		return domain.ToolApprovalRequest{}, fmt.Errorf("%w: %s", ErrUnknownTool, toolID)
	}
	if _, err := r.store.GetProject(projectID); err != nil {
		return domain.ToolApprovalRequest{}, err
	}
	if args == nil {
		args = map[string]string{}
	}

	if r.loopGuard != nil {
		scopeKey := projectID + ":" + strings.TrimSpace(conversationID)
		if err := r.loopGuard.CheckAndRecord(scopeKey, spec.ID, args); err != nil {
			r.store.RecordAudit("loop_guard", "agent.loop_guard_blocked", spec.ID, err.Error())
			return domain.ToolApprovalRequest{}, err
		}
	}

	req := domain.ToolApprovalRequest{
		ProjectID:      projectID,
		ConversationID: conversationID,
		ToolID:         spec.ID,
		ToolName:       spec.Name,
		RiskLevel:      spec.RiskLevel,
		Arguments:      args,
		Reason:         strings.TrimSpace(reason),
		Status:         domain.ApprovalPending,
	}

	created, err := r.store.CreateToolApproval(req)
	if err != nil {
		return domain.ToolApprovalRequest{}, err
	}

	// Read-only tools that do not require manual approval execute immediately while still leaving an audit trail.
	if !spec.RequiresApproval {
		out, execErr := r.executeBoundedTool(created)
		if execErr != nil {
			return r.store.UpdateToolApproval(created.ID, domain.ApprovalFailed, execErr.Error(), "auto_readonly_policy")
		}
		return r.store.UpdateToolApproval(created.ID, domain.ApprovalExecuted, out, "auto_readonly_policy")
	}

	return created, nil
}

// ResolveApproval processes an explicit operator Approve or Deny action on a pending tool request.
func (r *Runtime) ResolveApproval(approvalID string, approve bool, actor string) (domain.ToolApprovalRequest, error) {
	req, err := r.store.GetToolApproval(approvalID)
	if err != nil {
		return domain.ToolApprovalRequest{}, err
	}
	if req.Status != domain.ApprovalPending {
		return domain.ToolApprovalRequest{}, ErrAlreadyResolved
	}
	if strings.TrimSpace(actor) == "" {
		actor = "operator"
	}

	if !approve {
		return r.store.UpdateToolApproval(approvalID, domain.ApprovalDenied, "Execution denied by operator.", actor)
	}

	out, execErr := r.executeBoundedTool(req)
	if execErr != nil {
		return r.store.UpdateToolApproval(approvalID, domain.ApprovalFailed, execErr.Error(), actor)
	}
	return r.store.UpdateToolApproval(approvalID, domain.ApprovalExecuted, out, actor)
}

func (r *Runtime) executeBoundedTool(req domain.ToolApprovalRequest) (string, error) {
	proj, err := r.store.GetProject(req.ProjectID)
	if err != nil {
		return "", err
	}

	switch req.ToolID {
	case "workspace.search_context":
		q := strings.ToLower(strings.TrimSpace(req.Arguments["query"]))
		if q == "" {
			return "", fmt.Errorf("%w: 'query' argument is required", ErrInvalidToolParams)
		}
		var matches []string
		for _, item := range proj.ContextItems {
			if strings.Contains(strings.ToLower(item.Title), q) || strings.Contains(strings.ToLower(item.Content), q) {
				matches = append(matches, fmt.Sprintf("[Context: %s] %s", item.Kind, item.Title))
			}
		}
		convs := r.store.ListConversations(proj.ID)
		for _, c := range convs {
			for _, m := range c.Messages {
				if strings.Contains(strings.ToLower(m.Content), q) {
					matches = append(matches, fmt.Sprintf("[Conversation %q / %s] matched query", c.Title, m.Role))
				}
			}
		}
		if len(matches) == 0 {
			return fmt.Sprintf("No matches found in project %q for query %q.", proj.Name, q), nil
		}
		return fmt.Sprintf("Found %d match(es) for %q:\n- %s", len(matches), q, strings.Join(matches, "\n- ")), nil

	case "workspace.calculate_math":
		expr := strings.TrimSpace(req.Arguments["expression"])
		if expr == "" {
			return "", fmt.Errorf("%w: 'expression' argument is required", ErrInvalidToolParams)
		}
		eval := NewMathEvaluator()
		_, str, err := eval.Evaluate(expr)
		if err != nil {
			return "", fmt.Errorf("math evaluation failed: %w", err)
		}
		return fmt.Sprintf("Calculated: %s = %s", expr, str), nil

	case "workspace.pin_memory_note":
		title, err := security.ValidateTitle(req.Arguments["title"])
		if err != nil {
			return "", fmt.Errorf("%w: invalid title: %v", ErrInvalidToolParams, err)
		}
		content, err := security.ValidateText(req.Arguments["content"], security.MaxContextBytes)
		if err != nil {
			return "", fmt.Errorf("%w: invalid content: %v", ErrInvalidToolParams, err)
		}
		content, redactions := security.RedactSecrets(content)
		if redactions > 0 {
			r.store.RecordAudit("security_guard", "security.secrets_redacted", proj.ID, fmt.Sprintf("Redacted %d secret pattern(s) from agent memory note %q", redactions, title))
		}
		item, err := r.store.AddContextItem(proj.ID, title, domain.ContextKindMemoryNote, "agent://memory-note", content, true)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Pinned memory note %q (%s, ~%d tokens) to project %q.", item.Title, item.ID, item.TokenEstimate, proj.Name), nil

	case "workspace.snapshot_audit_summary":
		title := strings.TrimSpace(req.Arguments["title"])
		if title == "" {
			title = "Workspace Security Audit Digest"
		}
		title, err := security.ValidateTitle(title)
		if err != nil {
			return "", err
		}
		events := r.store.ListAuditEvents(10)
		var lines []string
		for _, ev := range events {
			lines = append(lines, fmt.Sprintf("- [%s] (%s) %s: %s", ev.Timestamp.Format("2006-01-02 15:04:05 UTC"), ev.Actor, ev.Action, ev.Summary))
		}
		body := "Recent Workspace Audit Events:\n" + strings.Join(lines, "\n")
		item, err := r.store.AddContextItem(proj.ID, title, domain.ContextKindArchitecturePin, "audit://digest", body, true)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Created pinned audit digest %q (%s) with %d audit entries.", item.Title, item.ID, len(events)), nil

	default:
		return "", fmt.Errorf("%w: %s", ErrUnknownTool, req.ToolID)
	}
}

// ExecuteToolDirect runs a registered bounded tool directly without going through the approval queue.
// This is used for internal deterministic planning pipelines and safe read-only operations.
func (r *Runtime) ExecuteToolDirect(projectID, conversationID, toolID string, args map[string]string) (string, error) {
	spec, ok := r.FindTool(toolID)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownTool, toolID)
	}
	if args == nil {
		args = map[string]string{}
	}
	req := domain.ToolApprovalRequest{
		ProjectID:      projectID,
		ConversationID: conversationID,
		ToolID:         spec.ID,
		ToolName:       spec.Name,
		RiskLevel:      spec.RiskLevel,
		Arguments:      args,
		Status:         domain.ApprovalExecuted,
	}
	return r.executeBoundedTool(req)
}
