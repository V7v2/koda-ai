package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/domain"
)

const CurrentSchemaVersion = 1

var (
	ErrNotFound      = errors.New("requested resource not found")
	ErrUnauthorized  = errors.New("unauthorized: account does not own this resource")
	ErrInvalidOwner  = errors.New("invalid owner identifier")
	ErrInvalidTask   = errors.New("invalid task payload")
)

type persistedState struct {
	SchemaVersion      int                          `json:"schemaVersion"`
	UpdatedAt          time.Time                    `json:"updatedAt"`
	Profile            domain.UserProfile           `json:"profile"`
	RoutingPreferences domain.RoutingPreferences    `json:"routingPreferences"`
	Projects           []domain.Project             `json:"projects"`
	Conversations      []domain.Conversation        `json:"conversations"`
	ToolApprovals      []domain.ToolApprovalRequest `json:"toolApprovals"`
	Accounts           []domain.ProviderAccount     `json:"accounts"`
	AuditLog           []domain.AuditEvent                    `json:"auditLog"`
	Sessions           []domain.UserSession                   `json:"sessions,omitempty"`
	UserPreferences    map[string]domain.UserModelPreferences `json:"userPreferences,omitempty"`
	UserAPIKeys        map[string]map[string]domain.UserAPIKey `json:"userApiKeys,omitempty"`
	Tasks              []domain.Task                `json:"tasks,omitempty"`
}

// Store provides concurrency-safe, atomic file-backed persistence for Koda workspaces.
type Store struct {
	mu       sync.RWMutex
	filePath string
	dirLock  *DirLock
	state    persistedState
}

// Open initializes or loads a persistent workspace store from dataDir,
// acquiring an exclusive cross-process directory lock.
func Open(dataDir string) (*Store, error) {
	dirLock, err := AcquireDirLock(dataDir)
	if err != nil {
		return nil, err
	}

	fp := filepath.Join(dataDir, "workspace_state.json")
	s := &Store{
		filePath: fp,
		dirLock:  dirLock,
	}

	raw, err := os.ReadFile(fp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.seedInitialWorkspace()
			if err := s.saveLocked(); err != nil {
				_ = dirLock.Release()
				return nil, err
			}
			return s, nil
		}
		_ = dirLock.Release()
		return nil, fmt.Errorf("read workspace state: %w", err)
	}

	var loaded persistedState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		// Attempt corruption recovery from .bak
		bakPath := fp + ".bak"
		recovered := false
		if bakRaw, bakErr := os.ReadFile(bakPath); bakErr == nil {
			var bakLoaded persistedState
			if errBakJSON := json.Unmarshal(bakRaw, &bakLoaded); errBakJSON == nil {
				loaded = bakLoaded
				recovered = true
			}
		}
		if !recovered {
			tmpPath := fp + ".tmp"
			if tmpRaw, tmpErr := os.ReadFile(tmpPath); tmpErr == nil {
				var tmpLoaded persistedState
				if errTmpJSON := json.Unmarshal(tmpRaw, &tmpLoaded); errTmpJSON == nil {
					loaded = tmpLoaded
					recovered = true
					bakPath = tmpPath
				}
			}
		}

		corruptPath := filepath.Join(dataDir, fmt.Sprintf("workspace_state.corrupt.%d.json", time.Now().UnixNano()))
		_ = os.Rename(fp, corruptPath)

		if recovered {
			s.state = loaded
			s.recordAuditLocked("system", "store.corruption_recovered_from_backup", corruptPath,
				fmt.Sprintf("Corrupt workspace state quarantined to %s; recovered from %s: %v", filepath.Base(corruptPath), filepath.Base(bakPath), err))
			if saveErr := s.saveLocked(); saveErr != nil {
				_ = dirLock.Release()
				return nil, fmt.Errorf("persist recovered state: %w", saveErr)
			}
			return s, nil
		}

		// If no valid .bak exists, quarantine corrupt file and re-seed workspace safely
		s.seedInitialWorkspace()
		s.recordAuditLocked("system", "store.corruption_quarantined_fresh_seeded", corruptPath,
			fmt.Sprintf("Corrupt workspace state quarantined to %s; seeded initial workspace: %v", filepath.Base(corruptPath), err))
		if saveErr := s.saveLocked(); saveErr != nil {
			_ = dirLock.Release()
			return nil, fmt.Errorf("persist seeded recovery state: %w", saveErr)
		}
		return s, nil
	}
	if loaded.SchemaVersion < CurrentSchemaVersion {
		loaded.SchemaVersion = CurrentSchemaVersion
	}
	if loaded.RoutingPreferences.DefaultCodingPolicy == "" {
		loaded.RoutingPreferences = domain.DefaultRoutingPreferences()
	}
	if loaded.Profile.ID == "" {
		loaded.Profile = domain.UserProfile{
			ID:                 "user_primary",
			Email:              "",
			Name:               "Workspace Operator",
			IsPrimary:          true,
			LinkedEmails:       []string{},
			RoutingPreferences: loaded.RoutingPreferences,
			AuthStatus:         "unauthenticated",
			CreatedAt:          time.Now().UTC(),
			UpdatedAt:          time.Now().UTC(),
		}
	} else {
		if loaded.Profile.AuthStatus == "" {
			loaded.Profile.AuthStatus = "local_configured"
		}
		if loaded.Profile.RoutingPreferences.DefaultCodingPolicy == "" {
			loaded.Profile.RoutingPreferences = loaded.RoutingPreferences
		}
	}
	s.state = loaded
	return s, nil
}

// DataDir returns the root data directory holding the store files.
func (s *Store) DataDir() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return filepath.Dir(s.filePath)
}

// Close releases the cross-process directory lock held by this store.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirLock != nil {
		err := s.dirLock.Release()
		s.dirLock = nil
		return err
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "project"
	}
	return s
}

func (s *Store) seedInitialWorkspace() {
	now := time.Now().UTC()
	projID := "proj_genesis01"
	ctx1 := domain.ProjectContextItem{
		ID:        "ctx_arch_adapters",
		ProjectID: projID,
		Title:     "Multi-Provider Adapter Specification",
		Kind:      domain.ContextKindArchitecturePin,
		PathOrRef: "internal/provider/registry.go",
		Content:   "Koda routes every conversation turn through an explicit ProviderAdapter contract. Each provider (OpenAI, Anthropic, Gemini, Koda Local Sandbox) exposes a strict Capabilities matrix (streaming, toolCalling, visionInput, audioInput, audioOutput, maxContextTokens). Missing API keys return structured errors rather than fabricated completions.",
		Pinned:    true,
		CreatedAt: now,
	}
	ctx1.TokenEstimate = domain.EstimateTokens(ctx1.Content)

	ctx2 := domain.ProjectContextItem{
		ID:        "ctx_sec_boundary",
		ProjectID: projID,
		Title:     "Security & Permission-Gated Tools Policy",
		Kind:      domain.ContextKindMemoryNote,
		PathOrRef: "internal/agent/runtime.go",
		Content:   "Provider API keys reside strictly in the Go server process. Consequential agent tools (workspace_write, external_execution) cannot run autonomously; they emit a pending ToolApprovalRequest that requires explicit operator approval and writes an immutable AuditEvent.",
		Pinned:    true,
		CreatedAt: now,
	}
	ctx2.TokenEstimate = domain.EstimateTokens(ctx2.Content)

	task1 := domain.TaskItem{
		ID:          "task_seed01",
		ProjectID:   projID,
		Title:       "Establish sovereign multi-model workspace foundation",
		Description: "Verify model capabilities matrix and local session security boundary.",
		Status:      domain.TaskStatusCompleted,
		Priority:    domain.TaskPriorityHigh,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	task2 := domain.TaskItem{
		ID:          "task_seed02",
		ProjectID:   projID,
		Title:       "Connect verified external AI provider credentials",
		Description: "Add official developer API key in Account Center to enable genuine cloud inference.",
		Status:      domain.TaskStatusPending,
		Priority:    domain.TaskPriorityHigh,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	project := domain.Project{
		ID:                 projID,
		Name:               "Koda Core Architecture",
		Slug:               "koda-core-architecture",
		Description:        "Founding workspace for kodadev.in — multi-provider runtime, contextual memory, and permission-gated agent tools.",
		SystemInstructions: "You are operating inside Koda (kodadev.in). Be precise, cite active project context items when relevant, and distinguish verified facts from assumptions.",
		ContextItems:       []domain.ProjectContextItem{ctx1, ctx2},
		Tasks:              []domain.TaskItem{task1, task2},
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	convID := "conv_genesis01"
	welcomeMsg := domain.Message{
		ID:               "msg_welcome01",
		ConversationID:   convID,
		Role:             domain.RoleAssistant,
		Content:          "### Welcome to Koda\n\nA desktop workspace that attaches persistent memory and human tool approvals to any external AI provider.\n\n- **Workspace Memory**: Pinned context items are injected into model turns automatically.\n- **Tool Approval Gate**: File writes and terminal executions require operator sign-off.\n- **Multi-Provider Engine**: Connect your own API keys or explore with the Diagnostic Sandbox.",
		ProviderID:       "koda",
		ModelID:          "koda-system",
		Simulated:        false,
		ContextItemCount: 2,
		TokenEstimate:    58,
		CreatedAt:        now,
	}

	conv := domain.Conversation{
		ID:         convID,
		ProjectID:  projID,
		Title:      "Genesis Architecture & Runtime Verification",
		ProviderID: "gemini",
		ModelID:    "gemini-2.0-flash",
		Messages:   []domain.Message{welcomeMsg},
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	routingPrefs := domain.DefaultRoutingPreferences()
	s.state = persistedState{
		SchemaVersion:      CurrentSchemaVersion,
		UpdatedAt:          now,
		RoutingPreferences: routingPrefs,
		Profile: domain.UserProfile{
			ID:                 "user_primary",
			Email:              "",
			Name:               "Workspace Operator",
			IsPrimary:          true,
			LinkedEmails:       []string{},
			RoutingPreferences: routingPrefs,
			AuthStatus:         "unauthenticated",
			CreatedAt:          now,
			UpdatedAt:          now,
		},
		Projects:      []domain.Project{project},
		Conversations: []domain.Conversation{conv},
		ToolApprovals: []domain.ToolApprovalRequest{},
		AuditLog: []domain.AuditEvent{
			{
				ID:        newID("aud"),
				Timestamp: now,
				Actor:     "system",
				Action:    "workspace.initialized",
				TargetID:  projID,
				Summary:   "Initialized Koda Genesis workspace store (schema v1)",
			},
		},
	}
}

func (s *Store) saveLocked() error {
	s.state.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspace state: %w", err)
	}
	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		return fmt.Errorf("commit state file: %w", err)
	}
	// Synchronize backup file with the latest valid committed state
	bakPath := s.filePath + ".bak"
	_ = os.WriteFile(bakPath, data, 0o600)
	return nil
}

// ListProjects returns all projects ordered by UpdatedAt descending.
func (s *Store) ListProjects() []domain.Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Project, len(s.state.Projects))
	copy(out, s.state.Projects)
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// GetProject retrieves a project by ID.
func (s *Store) GetProject(projectID string) (domain.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.state.Projects {
		if p.ID == projectID {
			return p, nil
		}
	}
	return domain.Project{}, ErrNotFound
}

// CreateProject creates and persists a new project.
func (s *Store) CreateProject(name, description, systemInstructions string) (domain.Project, error) {
	return s.CreateProjectForUser("", name, description, systemInstructions)
}

// CreateProjectForUser creates and persists a new project owned by userID.
func (s *Store) CreateProjectForUser(userID, name, description, systemInstructions string) (domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	p := domain.Project{
		ID:                 newID("proj"),
		UserID:             userID,
		Name:               name,
		Slug:               slugify(name),
		Description:        description,
		SystemInstructions: systemInstructions,
		ContextItems:       []domain.ProjectContextItem{},
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	s.state.Projects = append(s.state.Projects, p)
	s.recordAuditLocked("operator", "project.created", p.ID, fmt.Sprintf("Created project %q", p.Name))
	if err := s.saveLocked(); err != nil {
		return domain.Project{}, err
	}
	return p, nil
}

// UpdateProject updates a project's metadata and system instructions.
func (s *Store) UpdateProject(projectID, name, description, systemInstructions string) (domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			s.state.Projects[i].Name = name
			s.state.Projects[i].Slug = slugify(name)
			s.state.Projects[i].Description = description
			s.state.Projects[i].SystemInstructions = systemInstructions
			s.state.Projects[i].UpdatedAt = time.Now().UTC()
			s.recordAuditLocked("operator", "project.updated", projectID, fmt.Sprintf("Updated project %q", name))
			if err := s.saveLocked(); err != nil {
				return domain.Project{}, err
			}
			return s.state.Projects[i], nil
		}
	}
	return domain.Project{}, ErrNotFound
}

// DeleteProject deletes a project and cascades deletion to its conversations and tool approvals.
func (s *Store) DeleteProject(projectID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	var projName string
	for i, p := range s.state.Projects {
		if p.ID == projectID {
			idx = i
			projName = p.Name
			break
		}
	}
	if idx == -1 {
		return ErrNotFound
	}
	s.state.Projects = append(s.state.Projects[:idx], s.state.Projects[idx+1:]...)

	filteredConvs := s.state.Conversations[:0]
	for _, c := range s.state.Conversations {
		if c.ProjectID != projectID {
			filteredConvs = append(filteredConvs, c)
		}
	}
	s.state.Conversations = filteredConvs

	filteredApprovals := s.state.ToolApprovals[:0]
	for _, a := range s.state.ToolApprovals {
		if a.ProjectID != projectID {
			filteredApprovals = append(filteredApprovals, a)
		}
	}
	s.state.ToolApprovals = filteredApprovals

	s.recordAuditLocked("operator", "project.deleted", projectID, fmt.Sprintf("Deleted project %q and associated conversations", projName))
	return s.saveLocked()
}

// AddContextItem adds a context/memory/file item to a project.
func (s *Store) AddContextItem(projectID, title string, kind domain.ContextItemKind, pathOrRef, content string, pinned bool) (domain.ProjectContextItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			now := time.Now().UTC()
			item := domain.ProjectContextItem{
				ID:            newID("ctx"),
				ProjectID:     projectID,
				Title:         title,
				Kind:          kind,
				PathOrRef:     pathOrRef,
				Content:       content,
				Pinned:        pinned,
				TokenEstimate: domain.EstimateTokens(content),
				CreatedAt:     now,
			}
			s.state.Projects[i].ContextItems = append(s.state.Projects[i].ContextItems, item)
			s.state.Projects[i].UpdatedAt = now
			s.recordAuditLocked("operator", "context.added", item.ID, fmt.Sprintf("Added context item %q (%s) to project %s", title, kind, projectID))
			if err := s.saveLocked(); err != nil {
				return domain.ProjectContextItem{}, err
			}
			return item, nil
		}
	}
	return domain.ProjectContextItem{}, ErrNotFound
}

// ToggleContextItemPin toggles the pinned status of a project context item.
func (s *Store) ToggleContextItemPin(projectID, itemID string) (domain.ProjectContextItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			for j := range s.state.Projects[i].ContextItems {
				if s.state.Projects[i].ContextItems[j].ID == itemID {
					s.state.Projects[i].ContextItems[j].Pinned = !s.state.Projects[i].ContextItems[j].Pinned
					s.state.Projects[i].UpdatedAt = time.Now().UTC()
					item := s.state.Projects[i].ContextItems[j]
					if err := s.saveLocked(); err != nil {
						return domain.ProjectContextItem{}, err
					}
					return item, nil
				}
			}
		}
	}
	return domain.ProjectContextItem{}, ErrNotFound
}

// DeleteContextItem removes a context item from a project.
func (s *Store) DeleteContextItem(projectID, itemID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			items := s.state.Projects[i].ContextItems
			for j := range items {
				if items[j].ID == itemID {
					s.state.Projects[i].ContextItems = append(items[:j], items[j+1:]...)
					s.state.Projects[i].UpdatedAt = time.Now().UTC()
					s.recordAuditLocked("operator", "context.deleted", itemID, fmt.Sprintf("Removed context item %s from project %s", itemID, projectID))
					return s.saveLocked()
				}
			}
		}
	}
	return ErrNotFound
}

// AddTask creates an actionable task or to-do item inside a project.
func (s *Store) AddTask(projectID, title, description string, priority domain.TaskPriority) (domain.TaskItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			now := time.Now().UTC()
			if priority != domain.TaskPriorityLow && priority != domain.TaskPriorityHigh {
				priority = domain.TaskPriorityMedium
			}
			task := domain.TaskItem{
				ID:          newID("tsk"),
				ProjectID:   projectID,
				Title:       title,
				Description: description,
				Status:      domain.TaskStatusPending,
				Priority:    priority,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			s.state.Projects[i].Tasks = append(s.state.Projects[i].Tasks, task)
			s.state.Projects[i].UpdatedAt = now
			s.recordAuditLocked("operator", "task.added", task.ID, fmt.Sprintf("Added task %q [%s] to project %s", title, priority, projectID))
			if err := s.saveLocked(); err != nil {
				return domain.TaskItem{}, err
			}
			return task, nil
		}
	}
	return domain.TaskItem{}, ErrNotFound
}

// UpdateTask updates the title, description, status, or priority of a project task.
func (s *Store) UpdateTask(projectID, taskID string, title, description *string, status *domain.TaskStatus, priority *domain.TaskPriority) (domain.TaskItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			for j := range s.state.Projects[i].Tasks {
				if s.state.Projects[i].Tasks[j].ID == taskID {
					now := time.Now().UTC()
					if title != nil && strings.TrimSpace(*title) != "" {
						s.state.Projects[i].Tasks[j].Title = strings.TrimSpace(*title)
					}
					if description != nil {
						s.state.Projects[i].Tasks[j].Description = strings.TrimSpace(*description)
					}
					if status != nil {
						s.state.Projects[i].Tasks[j].Status = *status
					}
					if priority != nil {
						s.state.Projects[i].Tasks[j].Priority = *priority
					}
					s.state.Projects[i].Tasks[j].UpdatedAt = now
					s.state.Projects[i].UpdatedAt = now
					task := s.state.Projects[i].Tasks[j]
					s.recordAuditLocked("operator", "task.updated", taskID, fmt.Sprintf("Updated task %s (status: %s) in project %s", taskID, task.Status, projectID))
					if err := s.saveLocked(); err != nil {
						return domain.TaskItem{}, err
					}
					return task, nil
				}
			}
		}
	}
	return domain.TaskItem{}, ErrNotFound
}

// DeleteTask removes an actionable task from a project.
func (s *Store) DeleteTask(projectID, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			tasks := s.state.Projects[i].Tasks
			for j := range tasks {
				if tasks[j].ID == taskID {
					s.state.Projects[i].Tasks = append(tasks[:j], tasks[j+1:]...)
					s.state.Projects[i].UpdatedAt = time.Now().UTC()
					s.recordAuditLocked("operator", "task.deleted", taskID, fmt.Sprintf("Deleted task %s from project %s", taskID, projectID))
					return s.saveLocked()
				}
			}
		}
	}
	return ErrNotFound
}

// ListTasks returns all tasks for a project.
func (s *Store) ListTasks(projectID string) ([]domain.TaskItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.state.Projects {
		if p.ID == projectID {
			out := make([]domain.TaskItem, len(p.Tasks))
			copy(out, p.Tasks)
			return out, nil
		}
	}
	return nil, ErrNotFound
}

// CreateExecutionTask stores a new execution task tagged exclusively with a server-assigned ownerID.
func (s *Store) CreateExecutionTask(ownerID string, task domain.Task) (domain.Task, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return domain.Task{}, ErrInvalidOwner
	}
	if strings.TrimSpace(task.Objective) == "" {
		return domain.Task{}, ErrInvalidTask
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	if strings.TrimSpace(task.ID) == "" {
		task.ID = newID("task")
	}
	// Strictly enforce server-derived ownerID
	task.OwnerID = ownerID
	task.CreatedAt = now
	task.UpdatedAt = now
	if strings.TrimSpace(task.Status) == "" {
		task.Status = "created"
	}

	s.state.Tasks = append(s.state.Tasks, task)
	s.recordAuditLocked(ownerID, "task.created", task.ID, fmt.Sprintf("Created execution task %s for owner %s", task.ID, ownerID))
	if err := s.saveLocked(); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

// GetExecutionTask retrieves an execution task by ID, enforcing strict owner match.
func (s *Store) GetExecutionTask(ownerID, taskID string) (domain.Task, error) {
	ownerID = strings.TrimSpace(ownerID)
	taskID = strings.TrimSpace(taskID)
	if ownerID == "" {
		return domain.Task{}, ErrInvalidOwner
	}
	if taskID == "" {
		return domain.Task{}, ErrNotFound
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, t := range s.state.Tasks {
		if t.ID == taskID {
			// Cross-account isolation: if owner doesn't match, return ErrUnauthorized or ErrNotFound
			if t.OwnerID != ownerID {
				return domain.Task{}, ErrUnauthorized
			}
			return t, nil
		}
	}
	return domain.Task{}, ErrNotFound
}

// ListExecutionTasks returns all execution tasks owned by the specified ownerID.
func (s *Store) ListExecutionTasks(ownerID string) ([]domain.Task, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, ErrInvalidOwner
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []domain.Task
	for _, t := range s.state.Tasks {
		if t.OwnerID == ownerID {
			out = append(out, t)
		}
	}
	return out, nil
}

// UpdateExecutionTask updates an execution task, verifying ownership before mutating.
func (s *Store) UpdateExecutionTask(ownerID, taskID string, mutateFn func(*domain.Task)) (domain.Task, error) {
	ownerID = strings.TrimSpace(ownerID)
	taskID = strings.TrimSpace(taskID)
	if ownerID == "" {
		return domain.Task{}, ErrInvalidOwner
	}
	if taskID == "" {
		return domain.Task{}, ErrNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.state.Tasks {
		if s.state.Tasks[i].ID == taskID {
			if s.state.Tasks[i].OwnerID != ownerID {
				return domain.Task{}, ErrUnauthorized
			}
			if mutateFn != nil {
				mutateFn(&s.state.Tasks[i])
			}
			// Prevent mutateFn from tampering with ownerID or ID
			s.state.Tasks[i].ID = taskID
			s.state.Tasks[i].OwnerID = ownerID
			s.state.Tasks[i].UpdatedAt = time.Now().UTC()
			updated := s.state.Tasks[i]

			s.recordAuditLocked(ownerID, "task.updated", taskID, fmt.Sprintf("Updated execution task %s (status=%s)", taskID, updated.Status))
			if err := s.saveLocked(); err != nil {
				return domain.Task{}, err
			}
			return updated, nil
		}
	}
	return domain.Task{}, ErrNotFound
}

// CancelExecutionTask transitions a task to "cancelled" status, checking ownership.
func (s *Store) CancelExecutionTask(ownerID, taskID, reason string) (domain.Task, error) {
	return s.UpdateExecutionTask(ownerID, taskID, func(t *domain.Task) {
		t.Status = "cancelled"
		if reason != "" {
			t.ErrorDetail = reason
			t.Log = append(t.Log, fmt.Sprintf("[%s] Task cancelled: %s", time.Now().UTC().Format(time.RFC3339), reason))
		}
	})
}

func extractSnippet(text, query string, maxLen int) string {
	idx := strings.Index(strings.ToLower(text), strings.ToLower(query))
	if idx == -1 {
		if len(text) <= maxLen {
			return text
		}
		return text[:maxLen] + "..."
	}
	start := idx - 30
	if start < 0 {
		start = 0
	}
	end := idx + len(query) + 60
	if end > len(text) {
		end = len(text)
	}
	snippet := text[start:end]
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(text) {
		snippet = snippet + "..."
	}
	return snippet
}

// SearchProject performs a fast, deterministic, keyless full-text search across project notes, tasks, and conversations.
func (s *Store) SearchProject(projectID, query string) (domain.ProjectSearchResults, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var targetProject *domain.Project
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			targetProject = &s.state.Projects[i]
			break
		}
	}
	if targetProject == nil {
		return domain.ProjectSearchResults{}, ErrNotFound
	}

	cleanQ := strings.ToLower(strings.TrimSpace(query))
	results := domain.ProjectSearchResults{
		ProjectID: projectID,
		Query:     query,
		Results:   []domain.ProjectSearchResultItem{},
	}
	if cleanQ == "" {
		return results, nil
	}

	// 1. Search Project Context Items
	for _, ctx := range targetProject.ContextItems {
		titleLower := strings.ToLower(ctx.Title)
		contentLower := strings.ToLower(ctx.Content)
		pathLower := strings.ToLower(ctx.PathOrRef)

		score := 0
		if titleLower == cleanQ {
			score += 100
		} else if strings.Contains(titleLower, cleanQ) {
			score += 60
		}
		if strings.Contains(contentLower, cleanQ) {
			score += 40
		}
		if strings.Contains(pathLower, cleanQ) {
			score += 20
		}

		if score > 0 {
			snippet := extractSnippet(ctx.Content, cleanQ, 120)
			results.Results = append(results.Results, domain.ProjectSearchResultItem{
				Type:      domain.SearchResultContextItem,
				ID:        ctx.ID,
				ProjectID: projectID,
				Title:     ctx.Title,
				Snippet:   snippet,
				Details:   fmt.Sprintf("Kind: %s | Pinned: %v | Ref: %s", ctx.Kind, ctx.Pinned, ctx.PathOrRef),
				Score:     score,
			})
		}
	}

	// 2. Search Project Tasks
	for _, t := range targetProject.Tasks {
		titleLower := strings.ToLower(t.Title)
		descLower := strings.ToLower(t.Description)

		score := 0
		if titleLower == cleanQ {
			score += 90
		} else if strings.Contains(titleLower, cleanQ) {
			score += 50
		}
		if strings.Contains(descLower, cleanQ) {
			score += 30
		}

		if score > 0 {
			snippet := t.Description
			if snippet == "" {
				snippet = t.Title
			} else {
				snippet = extractSnippet(snippet, cleanQ, 120)
			}
			results.Results = append(results.Results, domain.ProjectSearchResultItem{
				Type:      domain.SearchResultTask,
				ID:        t.ID,
				ProjectID: projectID,
				Title:     t.Title,
				Snippet:   snippet,
				Details:   fmt.Sprintf("Status: %s | Priority: %s", t.Status, t.Priority),
				Score:     score,
			})
		}
	}

	// 3. Search Project Conversations and Messages
	for _, conv := range s.state.Conversations {
		if conv.ProjectID != projectID {
			continue
		}
		titleLower := strings.ToLower(conv.Title)
		convMatched := false
		if strings.Contains(titleLower, cleanQ) {
			results.Results = append(results.Results, domain.ProjectSearchResultItem{
				Type:      domain.SearchResultConversation,
				ID:        conv.ID,
				ProjectID: projectID,
				Title:     conv.Title,
				Snippet:   fmt.Sprintf("Conversation with %d turns (Model: %s)", len(conv.Messages), conv.ModelID),
				Details:   fmt.Sprintf("Updated %s", conv.UpdatedAt.Format(time.RFC3339)),
				Score:     45,
			})
			convMatched = true
		}

		for _, m := range conv.Messages {
			msgLower := strings.ToLower(m.Content)
			if strings.Contains(msgLower, cleanQ) {
				snippet := extractSnippet(m.Content, cleanQ, 120)
				score := 25
				if !convMatched {
					score += 15
				}
				results.Results = append(results.Results, domain.ProjectSearchResultItem{
					Type:      domain.SearchResultConversation,
					ID:        m.ID,
					ProjectID: projectID,
					Title:     fmt.Sprintf("%s turn in %q", strings.ToUpper(string(m.Role)), conv.Title),
					Snippet:   snippet,
					Details:   fmt.Sprintf("Role: %s | Provider: %s", m.Role, m.ProviderID),
					Score:     score,
				})
			}
		}
	}

	// Sort results by score descending
	sort.Slice(results.Results, func(i, j int) bool {
		return results.Results[i].Score > results.Results[j].Score
	})
	results.Total = len(results.Results)
	return results, nil
}

// ExportProjectArchive bundles a project's full context, task list, and conversation transcripts.
func (s *Store) ExportProjectArchive(projectID string) (*domain.ProjectArchive, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var targetProject *domain.Project
	for i := range s.state.Projects {
		if s.state.Projects[i].ID == projectID {
			targetProject = &s.state.Projects[i]
			break
		}
	}
	if targetProject == nil {
		return nil, ErrNotFound
	}

	var convs []domain.Conversation
	for _, c := range s.state.Conversations {
		if c.ProjectID == projectID {
			convs = append(convs, c)
		}
	}

	archive := &domain.ProjectArchive{
		ExportedAt:        time.Now().UTC(),
		Project:           *targetProject,
		Conversations:     convs,
		ContextItemCount:  len(targetProject.ContextItems),
		TaskCount:         len(targetProject.Tasks),
		ConversationCount: len(convs),
	}
	return archive, nil
}

// ExportProjectMarkdown formats a project's state into a readable sovereign Markdown archive.
func (s *Store) ExportProjectMarkdown(projectID string) (string, error) {
	archive, err := s.ExportProjectArchive(projectID)
	if err != nil {
		return "", err
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# Koda Project Archive: %s\n\n", archive.Project.Name))
	sb.WriteString(fmt.Sprintf("- **Project ID**: `%s`\n", archive.Project.ID))
	sb.WriteString(fmt.Sprintf("- **Exported At**: %s (UTC)\n", archive.ExportedAt.Format(time.RFC3339)))
	sb.WriteString(fmt.Sprintf("- **Description**: %s\n", archive.Project.Description))
	sb.WriteString(fmt.Sprintf("- **System Instructions**: %s\n\n", archive.Project.SystemInstructions))

	sb.WriteString(fmt.Sprintf("## 1. Project Context & Pins (%d items)\n\n", archive.ContextItemCount))
	if len(archive.Project.ContextItems) == 0 {
		sb.WriteString("_No context items defined._\n\n")
	} else {
		for i, ctx := range archive.Project.ContextItems {
			pinnedTag := ""
			if ctx.Pinned {
				pinnedTag = " [PINNED]"
			}
			sb.WriteString(fmt.Sprintf("### %d. %s%s\n", i+1, ctx.Title, pinnedTag))
			sb.WriteString(fmt.Sprintf("- **Kind**: `%s` | **Ref**: `%s` | **Tokens**: ~%d\n", ctx.Kind, ctx.PathOrRef, ctx.TokenEstimate))
			sb.WriteString(fmt.Sprintf("\n```text\n%s\n```\n\n", ctx.Content))
		}
	}

	sb.WriteString(fmt.Sprintf("## 2. Action Items & Tasks (%d items)\n\n", archive.TaskCount))
	if len(archive.Project.Tasks) == 0 {
		sb.WriteString("_No tasks in this project._\n\n")
	} else {
		for _, t := range archive.Project.Tasks {
			check := " "
			if t.Status == domain.TaskStatusCompleted {
				check = "x"
			}
			sb.WriteString(fmt.Sprintf("- [%s] **%s** `[%s]` (Priority: %s)\n", check, t.Title, t.Status, t.Priority))
			if t.Description != "" {
				sb.WriteString(fmt.Sprintf("  - %s\n", t.Description))
			}
		}
		sb.WriteString("\n")
	}

	sb.WriteString(fmt.Sprintf("## 3. Conversations & Transcripts (%d sessions)\n\n", archive.ConversationCount))
	if len(archive.Conversations) == 0 {
		sb.WriteString("_No conversations recorded._\n\n")
	} else {
		for _, conv := range archive.Conversations {
			sb.WriteString(fmt.Sprintf("### Session: %s\n", conv.Title))
			sb.WriteString(fmt.Sprintf("- **ID**: `%s` | **Provider**: `%s` | **Model**: `%s`\n\n", conv.ID, conv.ProviderID, conv.ModelID))
			for _, m := range conv.Messages {
				sb.WriteString(fmt.Sprintf("**[%s]** (%s):\n\n%s\n\n---\n\n", strings.ToUpper(string(m.Role)), m.CreatedAt.Format("15:04:05"), m.Content))
			}
		}
	}

	return sb.String(), nil
}

// ListConversationsForUser returns conversations scoped to a specific user (and optional projectID).
func (s *Store) ListConversationsForUser(userID, projectID string) []domain.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Conversation
	for _, c := range s.state.Conversations {
		if projectID != "" && c.ProjectID != projectID {
			continue
		}
		if userID != "" && c.UserID != userID {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// ListConversations returns conversations for a project (or all if projectID == "").
func (s *Store) ListConversations(projectID string) []domain.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Conversation
	for _, c := range s.state.Conversations {
		if projectID == "" || c.ProjectID == projectID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// GetConversation returns a conversation by ID.
func (s *Store) GetConversation(convID string) (domain.Conversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.state.Conversations {
		if c.ID == convID {
			return c, nil
		}
	}
	return domain.Conversation{}, ErrNotFound
}

// CreateConversation creates a new conversation thread in a project without a specific user owner.
func (s *Store) CreateConversation(projectID, title, providerID, modelID string) (domain.Conversation, error) {
	return s.CreateConversationForUser("", projectID, title, providerID, modelID)
}

// CreateConversationForUser creates a new conversation thread in a project bound to a specific user.
func (s *Store) CreateConversationForUser(userID, projectID, title, providerID, modelID string) (domain.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	projExists := false
	for _, p := range s.state.Projects {
		if p.ID == projectID {
			projExists = true
			break
		}
	}
	if !projExists {
		return domain.Conversation{}, ErrNotFound
	}
	if providerID == "" {
		providerID = "gemini"
	}
	if modelID == "" {
		modelID = "gemini-2.0-flash"
	}
	now := time.Now().UTC()
	conv := domain.Conversation{
		ID:         newID("conv"),
		UserID:     userID,
		ProjectID:  projectID,
		Title:      title,
		ProviderID: providerID,
		ModelID:    modelID,
		Messages:   []domain.Message{},
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	s.state.Conversations = append(s.state.Conversations, conv)
	s.recordAuditLocked("operator", "conversation.created", conv.ID, fmt.Sprintf("Created conversation %q for user %q (%s/%s)", title, userID, providerID, modelID))
	if err := s.saveLocked(); err != nil {
		return domain.Conversation{}, err
	}
	return conv, nil
}

// AssignConversationUser sets or changes the user owner of a conversation.
func (s *Store) AssignConversationUser(convID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.state.Conversations {
		if s.state.Conversations[i].ID == convID {
			s.state.Conversations[i].UserID = userID
			s.state.Conversations[i].UpdatedAt = time.Now().UTC()
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

// UpdateConversation updates a conversation's title, providerId, or modelId, marking user-edited titles as customized.
func (s *Store) UpdateConversation(convID, title, providerID, modelID string) (domain.Conversation, error) {
	return s.UpdateConversationWithFlags(convID, title, providerID, modelID, title != "")
}

// UpdateConversationWithFlags updates a conversation and controls whether TitleCustomized is set or respected.
func (s *Store) UpdateConversationWithFlags(convID, title, providerID, modelID string, markTitleCustomized bool) (domain.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Conversations {
		if s.state.Conversations[i].ID == convID {
			if title != "" {
				if markTitleCustomized || !s.state.Conversations[i].TitleCustomized {
					s.state.Conversations[i].Title = title
					if markTitleCustomized {
						s.state.Conversations[i].TitleCustomized = true
					}
				}
			}
			if providerID != "" {
				s.state.Conversations[i].ProviderID = providerID
			}
			if modelID != "" {
				s.state.Conversations[i].ModelID = modelID
			}
			s.state.Conversations[i].UpdatedAt = time.Now().UTC()
			conv := s.state.Conversations[i]
			if err := s.saveLocked(); err != nil {
				return domain.Conversation{}, err
			}
			return conv, nil
		}
	}
	return domain.Conversation{}, ErrNotFound
}

// GetUserModelPreferences retrieves per-user routing and enabled model preferences cleanly isolated by userID.
func (s *Store) GetUserModelPreferences(userID string, defaultEnabled []string) domain.UserModelPreferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if userID == "" {
		userID = "user_primary"
	}
	if s.state.UserPreferences != nil {
		if p, ok := s.state.UserPreferences[userID]; ok {
			cp := p
			if cp.RoutingMode != "manual" {
				cp.RoutingMode = "auto"
			}
			if cp.EnabledModels != nil {
				cp.EnabledModels = append([]string(nil), cp.EnabledModels...)
			} else {
				cp.EnabledModels = append([]string(nil), defaultEnabled...)
			}
			return cp
		}
	}
	defCopy := append([]string(nil), defaultEnabled...)
	prefManual := ""
	if len(defCopy) > 0 {
		prefManual = defCopy[0]
	}
	return domain.UserModelPreferences{
		RoutingMode:          "auto",
		EnabledModels:        defCopy,
		PreferredManualModel: prefManual,
	}
}

// UpdateUserModelPreferences persists isolated per-user routing mode and model preferences.
func (s *Store) UpdateUserModelPreferences(userID string, prefs domain.UserModelPreferences) (domain.UserModelPreferences, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if userID == "" {
		userID = "user_primary"
	}
	if s.state.UserPreferences == nil {
		s.state.UserPreferences = make(map[string]domain.UserModelPreferences)
	}
	mode := strings.ToLower(strings.TrimSpace(prefs.RoutingMode))
	if mode != "manual" {
		mode = "auto"
	}
	seen := make(map[string]bool)
	var cleaned []string
	for _, m := range prefs.EnabledModels {
		m = strings.TrimSpace(m)
		if m != "" && !seen[m] {
			seen[m] = true
			cleaned = append(cleaned, m)
		}
	}
	next := domain.UserModelPreferences{
		RoutingMode:          mode,
		EnabledModels:        cleaned,
		PreferredManualModel: strings.TrimSpace(prefs.PreferredManualModel),
		UpdatedAt:            time.Now().UTC(),
	}
	s.state.UserPreferences[userID] = next
	s.recordAuditLocked(userID, "user.model_preferences_updated", userID,
		fmt.Sprintf("Updated model preferences (mode=%s, enabled=%d)", next.RoutingMode, len(next.EnabledModels)))
	if err := s.saveLocked(); err != nil {
		return domain.UserModelPreferences{}, err
	}
	return next, nil
}

// SetUserAPIKey stores or updates an encrypted API key for a user and provider.
func (s *Store) SetUserAPIKey(userID, providerID, baseURL, encryptedSecret, maskedSecret string) (domain.UserAPIKeyView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if userID == "" {
		userID = "user_primary"
	}
	prov := strings.ToLower(strings.TrimSpace(providerID))
	if prov == "" {
		return domain.UserAPIKeyView{}, fmt.Errorf("providerId is required")
	}
	if s.state.UserAPIKeys == nil {
		s.state.UserAPIKeys = make(map[string]map[string]domain.UserAPIKey)
	}
	if s.state.UserAPIKeys[userID] == nil {
		s.state.UserAPIKeys[userID] = make(map[string]domain.UserAPIKey)
	}
	rec := domain.UserAPIKey{
		ProviderID:      prov,
		BaseURL:         strings.TrimSpace(baseURL),
		EncryptedSecret: encryptedSecret,
		MaskedSecret:    maskedSecret,
		Enabled:         true,
		UpdatedAt:       time.Now().UTC(),
	}
	s.state.UserAPIKeys[userID][prov] = rec
	s.recordAuditLocked(userID, "user.api_key_saved", prov, fmt.Sprintf("Saved API key for provider %s", prov))
	if err := s.saveLocked(); err != nil {
		return domain.UserAPIKeyView{}, err
	}
	return domain.UserAPIKeyView{
		ProviderID:   rec.ProviderID,
		BaseURL:      rec.BaseURL,
		MaskedSecret: rec.MaskedSecret,
		Enabled:      rec.Enabled,
		Configured:   true,
		UpdatedAt:    rec.UpdatedAt,
	}, nil
}

// DeleteUserAPIKey removes a user's stored API key for a provider.
func (s *Store) DeleteUserAPIKey(userID, providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if userID == "" {
		userID = "user_primary"
	}
	prov := strings.ToLower(strings.TrimSpace(providerID))
	if s.state.UserAPIKeys != nil && s.state.UserAPIKeys[userID] != nil {
		delete(s.state.UserAPIKeys[userID], prov)
		s.recordAuditLocked(userID, "user.api_key_deleted", prov, fmt.Sprintf("Removed API key for provider %s", prov))
		return s.saveLocked()
	}
	return nil
}

// GetUserAPIKey retrieves a user's stored encrypted API key record for a provider.
func (s *Store) GetUserAPIKey(userID, providerID string) (domain.UserAPIKey, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if userID == "" {
		userID = "user_primary"
	}
	prov := strings.ToLower(strings.TrimSpace(providerID))
	if s.state.UserAPIKeys == nil || s.state.UserAPIKeys[userID] == nil {
		return domain.UserAPIKey{}, false
	}
	rec, ok := s.state.UserAPIKeys[userID][prov]
	return rec, ok && rec.Enabled && rec.EncryptedSecret != ""
}

// ListUserAPIKeys returns safe, non-secret views of all API keys saved by a user.
func (s *Store) ListUserAPIKeys(userID string) []domain.UserAPIKeyView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if userID == "" {
		userID = "user_primary"
	}
	if s.state.UserAPIKeys == nil || s.state.UserAPIKeys[userID] == nil {
		return []domain.UserAPIKeyView{}
	}
	out := make([]domain.UserAPIKeyView, 0, len(s.state.UserAPIKeys[userID]))
	for _, rec := range s.state.UserAPIKeys[userID] {
		out = append(out, domain.UserAPIKeyView{
			ProviderID:   rec.ProviderID,
			BaseURL:      rec.BaseURL,
			MaskedSecret: rec.MaskedSecret,
			Enabled:      rec.Enabled,
			Configured:   rec.Enabled && rec.EncryptedSecret != "",
			UpdatedAt:    rec.UpdatedAt,
		})
	}
	return out
}

// DeleteConversation deletes a conversation by ID.
func (s *Store) DeleteConversation(convID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.state.Conversations {
		if c.ID == convID {
			s.state.Conversations = append(s.state.Conversations[:i], s.state.Conversations[i+1:]...)
			s.recordAuditLocked("operator", "conversation.deleted", convID, fmt.Sprintf("Deleted conversation %q", c.Title))
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

// AppendMessage appends a message to a conversation and updates its timestamp.
func (s *Store) AppendMessage(convID string, msg domain.Message) (domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Conversations {
		if s.state.Conversations[i].ID == convID {
			now := time.Now().UTC()
			if msg.ID == "" {
				msg.ID = newID("msg")
			}
			msg.ConversationID = convID
			if msg.CreatedAt.IsZero() {
				msg.CreatedAt = now
			}
			if msg.TokenEstimate == 0 {
				msg.TokenEstimate = domain.EstimateTokens(msg.Content)
			}
			s.state.Conversations[i].Messages = append(s.state.Conversations[i].Messages, msg)
			s.state.Conversations[i].UpdatedAt = now
			if err := s.saveLocked(); err != nil {
				return domain.Message{}, err
			}
			return msg, nil
		}
	}
	return domain.Message{}, ErrNotFound
}

// CreateToolApproval registers a new pending or immediate tool approval record.
func (s *Store) CreateToolApproval(req domain.ToolApprovalRequest) (domain.ToolApprovalRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if req.ID == "" {
		req.ID = newID("appr")
	}
	req.CreatedAt = now
	s.state.ToolApprovals = append(s.state.ToolApprovals, req)
	s.recordAuditLocked("agent_runtime", "tool.approval_requested", req.ID, fmt.Sprintf("Tool %q (%s) requested permission", req.ToolName, req.RiskLevel))
	if err := s.saveLocked(); err != nil {
		return domain.ToolApprovalRequest{}, err
	}
	return req, nil
}

// ListToolApprovals returns tool approval requests for a project (or all if projectID == "").
func (s *Store) ListToolApprovals(projectID string) []domain.ToolApprovalRequest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ToolApprovalRequest
	for _, a := range s.state.ToolApprovals {
		if projectID == "" || a.ProjectID == projectID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// GetToolApproval finds a tool approval request by ID.
func (s *Store) GetToolApproval(id string) (domain.ToolApprovalRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.state.ToolApprovals {
		if a.ID == id {
			return a, nil
		}
	}
	return domain.ToolApprovalRequest{}, ErrNotFound
}

// UpdateToolApproval updates the status and output of a tool approval request.
func (s *Store) UpdateToolApproval(id string, status domain.ApprovalStatus, output, resolvedBy string) (domain.ToolApprovalRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.ToolApprovals {
		if s.state.ToolApprovals[i].ID == id {
			now := time.Now().UTC()
			s.state.ToolApprovals[i].Status = status
			s.state.ToolApprovals[i].Output = output
			s.state.ToolApprovals[i].ResolvedBy = resolvedBy
			s.state.ToolApprovals[i].ResolvedAt = &now
			s.recordAuditLocked(resolvedBy, "tool.approval_"+string(status), id, fmt.Sprintf("Tool %q transitioned to %s", s.state.ToolApprovals[i].ToolName, status))
			if err := s.saveLocked(); err != nil {
				return domain.ToolApprovalRequest{}, err
			}
			return s.state.ToolApprovals[i], nil
		}
	}
	return domain.ToolApprovalRequest{}, ErrNotFound
}

// ListAuditEvents returns the most recent security & operational audit events.
func (s *Store) ListAuditEvents(limit int) []domain.AuditEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.state.AuditLog)
	if limit <= 0 || limit > total {
		limit = total
	}
	out := make([]domain.AuditEvent, limit)
	for i := 0; i < limit; i++ {
		out[i] = s.state.AuditLog[total-1-i]
	}
	return out
}

// ListAccounts returns all registered provider accounts.
func (s *Store) ListAccounts() []domain.ProviderAccount {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.ProviderAccount, len(s.state.Accounts))
	copy(out, s.state.Accounts)
	return out
}

// GetAccount finds an account by ID.
func (s *Store) GetAccount(id string) (*domain.ProviderAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.state.Accounts {
		if s.state.Accounts[i].ID == id {
			acc := s.state.Accounts[i]
			return &acc, nil
		}
	}
	return nil, ErrNotFound
}

// AddAccount registers a new provider account and persists state.
func (s *Store) AddAccount(acc domain.ProviderAccount) (*domain.ProviderAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if acc.ID == "" {
		acc.ID = newID("acc")
	}
	if acc.CreatedAt.IsZero() {
		acc.CreatedAt = time.Now().UTC()
	}
	if acc.Status == "" {
		acc.Status = domain.AccountStatusActive
	}
	s.state.Accounts = append(s.state.Accounts, acc)
	s.recordAuditLocked("operator", "account.created", acc.ID, fmt.Sprintf("Added %s account %q (status=%s)", acc.ProviderID, acc.Label, acc.Status))
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return &acc, nil
}

// UpdateAccount modifies an existing account via a mutation closure.
func (s *Store) UpdateAccount(id string, updateFn func(*domain.ProviderAccount)) (*domain.ProviderAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Accounts {
		if s.state.Accounts[i].ID == id {
			updateFn(&s.state.Accounts[i])
			s.recordAuditLocked("operator", "account.updated", id, fmt.Sprintf("Updated account %q", s.state.Accounts[i].Label))
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
			acc := s.state.Accounts[i]
			return &acc, nil
		}
	}
	return nil, ErrNotFound
}

// DeleteAccount removes an account by ID.
func (s *Store) DeleteAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	var updated []domain.ProviderAccount
	for _, acc := range s.state.Accounts {
		if acc.ID == id {
			found = true
			s.recordAuditLocked("operator", "account.deleted", id, fmt.Sprintf("Removed %s account %q", acc.ProviderID, acc.Label))
			continue
		}
		updated = append(updated, acc)
	}
	if !found {
		return ErrNotFound
	}
	s.state.Accounts = updated
	return s.saveLocked()
}

// ExportSnapshot returns a serialized JSON snapshot of the workspace state (excluding any server secrets).
func (s *Store) ExportSnapshot() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return json.MarshalIndent(s.state, "", "  ")
}

// ImportSnapshot safely restores workspace state from an exported snapshot.
// It validates schema version, updates state atomically, and records an audit log event.
func (s *Store) ImportSnapshot(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var incoming persistedState
	if err := json.Unmarshal(data, &incoming); err != nil {
		return fmt.Errorf("invalid snapshot format: %w", err)
	}
	if incoming.SchemaVersion <= 0 {
		return errors.New("invalid snapshot schema version")
	}

	prevProjects := len(s.state.Projects)
	prevConvs := len(s.state.Conversations)

	s.state = incoming
	s.recordAuditLocked("operator", "workspace.imported_snapshot", "global",
		fmt.Sprintf("Imported snapshot: restored %d projects (was %d) and %d conversations (was %d)",
			len(incoming.Projects), prevProjects, len(incoming.Conversations), prevConvs))

	return s.saveLocked()
}

// ResetWorkspace clears all user conversations, projects, and approvals and restores clean initial state.
func (s *Store) ResetWorkspace() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seedInitialWorkspace()
	s.recordAuditLocked("operator", "workspace.reset", "global", "Operator triggered full workspace data reset")
	return s.saveLocked()
}

// RecordAudit appends an operational or security audit event and persists state.
func (s *Store) RecordAudit(actor, action, targetID, summary string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordAuditLocked(actor, action, targetID, summary)
	_ = s.saveLocked()
}

func (s *Store) recordAuditLocked(actor, action, targetID, summary string) {
	ev := domain.AuditEvent{
		ID:        newID("aud"),
		Timestamp: time.Now().UTC(),
		Actor:     actor,
		Action:    action,
		TargetID:  targetID,
		Summary:   summary,
	}
	s.state.AuditLog = append(s.state.AuditLog, ev)
	if len(s.state.AuditLog) > 500 {
		s.state.AuditLog = s.state.AuditLog[len(s.state.AuditLog)-500:]
	}
}

// GetProfile retrieves the primary user profile and linked federation identities.
func (s *Store) GetProfile() domain.UserProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Profile
}

// UpdateProfile updates the profile display name.
func (s *Store) UpdateProfile(name string) (domain.UserProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Profile.Name = strings.TrimSpace(name)
	s.state.Profile.UpdatedAt = time.Now().UTC()
	s.recordAuditLocked("operator", "profile.updated", s.state.Profile.ID, fmt.Sprintf("Updated profile name to %q", s.state.Profile.Name))
	if err := s.saveLocked(); err != nil {
		return domain.UserProfile{}, err
	}
	return s.state.Profile, nil
}

// AddLinkedEmail attaches a secondary email to the user's federated profile.
func (s *Store) AddLinkedEmail(email string) (domain.UserProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || !strings.Contains(email, "@") {
		return domain.UserProfile{}, fmt.Errorf("invalid email address: %q", email)
	}
	if email == strings.ToLower(s.state.Profile.Email) {
		return s.state.Profile, nil
	}
	for _, existing := range s.state.Profile.LinkedEmails {
		if strings.ToLower(existing) == email {
			return s.state.Profile, nil
		}
	}
	s.state.Profile.LinkedEmails = append(s.state.Profile.LinkedEmails, email)
	s.state.Profile.UpdatedAt = time.Now().UTC()
	s.recordAuditLocked("operator", "profile.email_linked", email, fmt.Sprintf("Linked secondary email %q", email))
	if err := s.saveLocked(); err != nil {
		return domain.UserProfile{}, err
	}
	return s.state.Profile, nil
}

// RemoveLinkedEmail detaches a secondary email from the user's federated profile.
func (s *Store) RemoveLinkedEmail(email string) (domain.UserProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	email = strings.TrimSpace(strings.ToLower(email))
	var remaining []string
	found := false
	for _, existing := range s.state.Profile.LinkedEmails {
		if strings.ToLower(existing) == email {
			found = true
			continue
		}
		remaining = append(remaining, existing)
	}
	if !found {
		return s.state.Profile, ErrNotFound
	}
	s.state.Profile.LinkedEmails = remaining
	s.state.Profile.UpdatedAt = time.Now().UTC()
	s.recordAuditLocked("operator", "profile.email_removed", email, fmt.Sprintf("Removed secondary email %q", email))
	if err := s.saveLocked(); err != nil {
		return domain.UserProfile{}, err
	}
	return s.state.Profile, nil
}

// GetRoutingPreferences returns the persistent task-specific routing preferences.
func (s *Store) GetRoutingPreferences() domain.RoutingPreferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.state.RoutingPreferences.DefaultCodingPolicy == "" {
		return domain.DefaultRoutingPreferences()
	}
	return s.state.RoutingPreferences
}

// UpdateRoutingPreferences updates the persistent routing preferences.
func (s *Store) UpdateRoutingPreferences(prefs domain.RoutingPreferences) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prefs.DefaultCodingPolicy == "" {
		if s.state.RoutingPreferences.DefaultCodingPolicy != "" {
			prefs.DefaultCodingPolicy = s.state.RoutingPreferences.DefaultCodingPolicy
		} else {
			prefs.DefaultCodingPolicy = domain.CodingPolicyAskEachTime
		}
	}
	if prefs.ProviderAssignments == nil {
		if s.state.RoutingPreferences.ProviderAssignments != nil {
			prefs.ProviderAssignments = s.state.RoutingPreferences.ProviderAssignments
		} else {
			prefs.ProviderAssignments = domain.DefaultRoutingPreferences().ProviderAssignments
		}
	}
	prefs.UpdatedAt = time.Now().UTC()
	s.state.RoutingPreferences = prefs
	s.state.Profile.RoutingPreferences = prefs
	s.recordAuditLocked("operator", "routing.preferences_updated", "preferences",
		fmt.Sprintf("Updated routing preferences: coding=%s, multiModel=%v", prefs.DefaultCodingPolicy, prefs.MultiModelCollaboration))
	return s.saveLocked()
}

// SaveSession stores an authenticated user session, automatically evicting expired sessions.
func (s *Store) SaveSession(sess domain.UserSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	var active []domain.UserSession
	for _, existing := range s.state.Sessions {
		if existing.ExpiresAt.After(now) && existing.ID != sess.ID {
			active = append(active, existing)
		}
	}
	active = append(active, sess)
	s.state.Sessions = active
	return s.saveLocked()
}

// GetSession retrieves an active session by ID if it has not expired.
func (s *Store) GetSession(sessionID string) (*domain.UserSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if sessionID == "" {
		return nil, false
	}
	now := time.Now().UTC()
	for _, sess := range s.state.Sessions {
		if sess.ID == sessionID {
			if sess.ExpiresAt.Before(now) {
				return nil, false
			}
			cp := sess
			return &cp, true
		}
	}
	return nil, false
}

// DeleteSession removes a session by ID during logout.
func (s *Store) DeleteSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var kept []domain.UserSession
	found := false
	for _, sess := range s.state.Sessions {
		if sess.ID == sessionID {
			found = true
			continue
		}
		kept = append(kept, sess)
	}
	if !found {
		return nil
	}
	s.state.Sessions = kept
	return s.saveLocked()
}

// DeleteSessionsForUser revokes every persisted session belonging to userID.
func (s *Store) DeleteSessionsForUser(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var kept []domain.UserSession
	changed := false
	for _, sess := range s.state.Sessions {
		uid := strings.TrimSpace(sess.UserID)
		if uid == "" {
			uid = strings.TrimSpace(sess.GoogleSub)
		}
		if uid == userID {
			changed = true
			continue
		}
		kept = append(kept, sess)
	}
	if !changed {
		return nil
	}
	s.state.Sessions = kept
	return s.saveLocked()
}

// SetGoogleIdentity updates the primary profile with verified Google OpenID Connect claims.
func (s *Store) SetGoogleIdentity(identity domain.GoogleUserIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state.Profile.GoogleIdentity = &identity
	s.state.Profile.AuthStatus = "google_authenticated"
	if identity.Email != "" {
		s.state.Profile.Email = identity.Email
	}
	if identity.Name != "" {
		s.state.Profile.Name = identity.Name
	}
	if identity.Picture != "" {
		s.state.Profile.AvatarURL = identity.Picture
	}
	s.state.Profile.UpdatedAt = time.Now().UTC()
	s.recordAuditLocked("google_oauth", "auth.google_sign_in", identity.Subject,
		fmt.Sprintf("Authenticated Google OpenID Connect user: sub=%s, email=%s", identity.Subject, identity.Email))
	return s.saveLocked()
}

// ClearGoogleIdentity revokes Google authenticated status and reverts to local workspace profile.
func (s *Store) ClearGoogleIdentity() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var prevSub string
	if s.state.Profile.GoogleIdentity != nil {
		prevSub = s.state.Profile.GoogleIdentity.Subject
	}
	s.state.Profile.GoogleIdentity = nil
	s.state.Profile.AuthStatus = "local_configured"
	s.state.Profile.UpdatedAt = time.Now().UTC()
	s.recordAuditLocked("google_oauth", "auth.google_logout", prevSub, "User signed out from Google authentication")
	return s.saveLocked()
}
