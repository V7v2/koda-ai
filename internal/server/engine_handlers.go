package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/security"
)

// handleCreateEngineTask handles POST /api/engine/tasks
func (s *Server) handleCreateEngineTask(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	if !s.checkRateLimit("chat:"+userID, 120, time.Minute) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many chat requests in a short window; please slow down.")
		return
	}

	var body struct {
		Goal     string               `json:"goal"`
		Mode     engine.OperatingMode `json:"mode"`
		Provider string               `json:"provider"`
		Model    string               `json:"model"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON payload")
		return
	}

	if strings.TrimSpace(body.Goal) == "" {
		writeError(w, http.StatusBadRequest, "EMPTY_GOAL", "Goal cannot be empty")
		return
	}

	var class *engine.AIClassification
	if userAdapter, _, adErr := s.resolveExecutionAdapter(userID, "airouter"); adErr == nil && userAdapter != nil {
		if s.engine.Router().IsAmbiguous(body.Goal) {
			class, _ = s.engine.Router().ClassifyIntentAI(r.Context(), body.Goal, userAdapter)
		}
	}
	task, err := s.engine.CreateTaskDynamic(r.Context(), userID, body.Goal, body.Mode, body.Provider, body.Model, class)
	if err != nil {
		if errors.Is(err, engine.ErrManualProviderUnavailable) || errors.Is(err, engine.ErrManualModelNotFound) || errors.Is(err, engine.ErrManualSelectionRequired) {
			writeError(w, http.StatusServiceUnavailable, "MANUAL_PROVIDER_UNAVAILABLE", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "TASK_PLANNING_FAILED", err.Error())
		return
	}

	// Kick off execution in background tied to server shutdown lifecycle
	parentCtx := s.shutdownCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		bgCtx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
		defer cancel()
		_ = s.engine.LaunchTask(bgCtx, task.ID, nil)
	}()

	writeJSON(w, http.StatusCreated, map[string]any{
		"task":    task,
		"message": "Autonomous task created and execution launched.",
	})
}

// handleListEngineTasks handles GET /api/engine/tasks
func (s *Server) handleListEngineTasks(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	tasks := s.engine.ListTasks(userID)
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks": tasks,
		"count": len(tasks),
	})
}

// handleGetEngineTask handles GET /api/engine/tasks/{id}
func (s *Server) handleGetEngineTask(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	taskID := r.PathValue("id")
	task, err := s.engine.GetTask(taskID)
	if err != nil || (task.UserID != "" && task.UserID != userID) {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "Task not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task": task,
	})
}

// handleCancelEngineTask handles POST /api/engine/tasks/{id}/cancel
func (s *Server) handleCancelEngineTask(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	taskID := r.PathValue("id")
	task, err := s.engine.GetTask(taskID)
	if err != nil || (task.UserID != "" && task.UserID != userID) {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "Task not found")
		return
	}

	if err := s.engine.CancelTask(taskID); err != nil {
		writeError(w, http.StatusBadRequest, "CANCEL_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "cancelled",
		"message": "Task cancelled successfully",
	})
}

// handleApproveEngineTask handles POST /api/engine/tasks/{id}/approve
func (s *Server) handleApproveEngineTask(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	taskID := r.PathValue("id")
	task, err := s.engine.GetTask(taskID)
	if err != nil || (task.UserID != "" && task.UserID != userID) {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "Task not found")
		return
	}

	var body struct {
		ApprovalID string `json:"approvalId"`
		Approved   bool   `json:"approved"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid approval payload")
		return
	}

	if err := s.engine.ApproveAction(r.Context(), taskID, body.ApprovalID, userID, body.Approved); err != nil {
		if errors.Is(err, engine.ErrApprovalUnauthorized) {
			writeError(w, http.StatusForbidden, "UNAUTHORIZED_APPROVAL", err.Error())
			return
		}
		if errors.Is(err, engine.ErrApprovalExpired) || errors.Is(err, engine.ErrApprovalNotFound) {
			writeError(w, http.StatusBadRequest, "APPROVAL_INVALID", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "APPROVAL_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "resolved",
		"approved": body.Approved,
	})
}

// handleStreamEngineTaskEvents handles GET /api/engine/tasks/{id}/events
func (s *Server) handleStreamEngineTaskEvents(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	taskID := r.PathValue("id")
	task, err := s.engine.GetTask(taskID)
	if err != nil || (task.UserID != "" && task.UserID != userID) {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "Task not found")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAMING_UNSUPPORTED", "HTTP response flusher required")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Initial snapshot event
	initData, _ := json.Marshal(map[string]any{
		"type":    "task.snapshot",
		"task":    task,
		"message": fmt.Sprintf("Current status: %s", task.Status),
	})
	fmt.Fprintf(w, "event: task.snapshot\ndata: %s\n\n", initData)
	flusher.Flush()

	// Subscribe to live events
	eventCh, cleanup := s.engine.SubscribeTaskEvents(taskID)
	defer cleanup()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-eventCh:
			if !ok {
				return
			}
			data, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Type, data)
			flusher.Flush()

			if evt.Type == "task.completed" || evt.Type == "task.failed" || evt.Type == "task.cancelled" {
				return
			}
		}
	}
}

func canonicalProviderID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "chatgpt":
		return "openai"
	case "claude":
		return "anthropic"
	case "google":
		return "gemini"
	case "groq", "llama":
		return "meta"
	default:
		return strings.ToLower(strings.TrimSpace(id))
	}
}

func capabilityProviderID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "openai":
		return "chatgpt"
	case "anthropic":
		return "claude"
	case "google":
		return "gemini"
	case "groq", "llama":
		return "meta"
	default:
		return strings.ToLower(strings.TrimSpace(id))
	}
}

func modelPrefKey(providerID, modelID string) string {
	return fmt.Sprintf("%s/%s", canonicalProviderID(providerID), strings.TrimSpace(modelID))
}

func (s *Server) isProviderConfigured(providerID string) bool {
	if s.providers == nil {
		return false
	}
	canon := canonicalProviderID(providerID)
	if canon == "" || canon == "sandbox" || canon == "koda-sandbox" {
		return false
	}
	ad, err := s.providers.GetAdapter(canon)
	if err != nil || ad == nil {
		return false
	}
	return ad.Info().AuthConfigured
}

func (s *Server) resolveUserDecryptedKey(userID, providerID string) (string, string, bool) {
	canon := canonicalProviderID(providerID)
	if canon == "" || canon == "sandbox" || canon == "koda-sandbox" {
		return "", "", false
	}
	if s.store != nil && userID != "" {
		if rec, ok := s.store.GetUserAPIKey(userID, canon); ok {
			if s.federation != nil {
				if plain, err := s.federation.DecryptSecret(rec.EncryptedSecret); err == nil && strings.TrimSpace(plain) != "" {
					return strings.TrimSpace(plain), rec.BaseURL, true
				}
			}
		}
	}
	if s.federation != nil && (!s.cfg.IsHosted() || userID == "user_primary") {
		if _, sec, err := s.federation.GetNextAccount(canon); err == nil && strings.TrimSpace(sec) != "" {
			return strings.TrimSpace(sec), "", true
		}
	}
	return "", "", false
}

func (s *Server) isAiRouterConfiguredForUser(userID string) bool {
	if s.isProviderConfigured("airouter") {
		return true
	}
	_, _, ok := s.resolveUserDecryptedKey(userID, "airouter")
	return ok
}

func (s *Server) isProviderConfiguredForUser(userID, providerID string) bool {
	canon := canonicalProviderID(providerID)
	if canon == "" || canon == "sandbox" || canon == "koda-sandbox" {
		return false
	}
	if s.isProviderConfigured(canon) {
		return true
	}
	if _, _, ok := s.resolveUserDecryptedKey(userID, canon); ok {
		return true
	}
	return s.isAiRouterConfiguredForUser(userID)
}

func (s *Server) hasAnyConfiguredCloudProvider() bool {
	if s.providers == nil {
		return false
	}
	for _, info := range s.providers.ListProviders() {
		canon := canonicalProviderID(info.ID)
		if canon != "" && canon != "sandbox" && canon != "koda-sandbox" && canon != "ollama" && info.AuthConfigured {
			return true
		}
	}
	return false
}

func (s *Server) hasAnyConfiguredCloudProviderForUser(userID string) bool {
	if s.hasAnyConfiguredCloudProvider() {
		return true
	}
	if s.isAiRouterConfiguredForUser(userID) {
		return true
	}
	if s.store != nil && userID != "" {
		for _, k := range s.store.ListUserAPIKeys(userID) {
			if k.Configured {
				return true
			}
		}
	}
	return false
}

// resolveExecutionAdapter picks a user's direct key for targetProvider first, then server key, then user's AiRouter key, then server AiRouter key.
func (s *Server) resolveExecutionAdapter(userID, targetProvider string) (provider.ProviderAdapter, string, error) {
	canon := canonicalProviderID(targetProvider)
	if canon == "sandbox" || canon == "koda-sandbox" {
		ad, err := s.providers.GetAdapter("sandbox")
		return ad, "sandbox", err
	}

	// 1. User's direct API key for this provider
	if userKey, _, ok := s.resolveUserDecryptedKey(userID, canon); ok {
		if baseAd, err := s.providers.GetAdapter(canon); err == nil {
			if cfgAd, ok := baseAd.(provider.KeyConfigurable); ok {
				return cfgAd.WithAPIKey(userKey), canon, nil
			}
			return baseAd, canon, nil
		}
	}

	// 2. Server-side .env key for this provider
	if s.isProviderConfigured(canon) {
		if ad, err := s.providers.GetAdapter(canon); err == nil {
			return ad, canon, nil
		}
	}

	// 3. User's AiRouter API key (unified multi-model router)
	if routerKey, routerBaseURL, ok := s.resolveUserDecryptedKey(userID, "airouter"); ok {
		if baseAd, err := s.providers.GetAdapter("airouter"); err == nil {
			if routerAd, ok := baseAd.(*provider.AiRouterAdapter); ok {
				if strings.TrimSpace(routerBaseURL) != "" {
					routerAd = routerAd.WithBaseURL(routerBaseURL)
				}
				return routerAd.WithAPIKey(routerKey), "airouter", nil
			}
			if cfgAd, ok := baseAd.(provider.KeyConfigurable); ok {
				return cfgAd.WithAPIKey(routerKey), "airouter", nil
			}
		}
	}

	// 4. Server-side AIROUTER_API_KEY fallback
	if s.isProviderConfigured("airouter") {
		if ad, err := s.providers.GetAdapter("airouter"); err == nil {
			return ad, "airouter", nil
		}
	}

	return nil, "", provider.ErrCredentialsMissing
}

func (s *Server) firstConfiguredProvider() string {
	preferredOrder := []string{"openai", "anthropic", "gemini", "meta", "deepseek", "perplexity", "grok", "mistral"}
	for _, id := range preferredOrder {
		if s.isProviderConfigured(id) {
			return id
		}
	}
	if s.providers != nil {
		var others []string
		for _, info := range s.providers.ListProviders() {
			canon := canonicalProviderID(info.ID)
			if canon != "" && canon != "sandbox" && canon != "koda-sandbox" && canon != "ollama" && info.AuthConfigured {
				others = append(others, canon)
			}
		}
		sort.Strings(others)
		if len(others) > 0 {
			return others[0]
		}
	}
	return ""
}

func (s *Server) getExecutableModels() []map[string]any {
	return s.getExecutableModelsForUser("")
}

func (s *Server) getExecutableModelsForUser(userID string) []map[string]any {
	if s.engine == nil || s.engine.Capabilities() == nil {
		return nil
	}
	caps := s.engine.Capabilities().ListModels()
	sort.Slice(caps, func(i, j int) bool {
		ci, cj := canonicalProviderID(caps[i].ProviderID), canonicalProviderID(caps[j].ProviderID)
		if ci != cj {
			return ci < cj
		}
		return caps[i].ModelID < caps[j].ModelID
	})

	out := make([]map[string]any, 0, len(caps))
	for _, m := range caps {
		canon := canonicalProviderID(m.ProviderID)
		if canon == "sandbox" || canon == "koda-sandbox" {
			continue
		}
		configured := s.isProviderConfiguredForUser(userID, canon)
		out = append(out, map[string]any{
			"key":              modelPrefKey(canon, m.ModelID),
			"providerId":       canon,
			"capabilityProvId": m.ProviderID,
			"modelId":          m.ModelID,
			"displayName":      m.DisplayName,
			"configured":       configured,
			"executable":       configured && m.Available,
			"available":        m.Available,
			"codingScore":      m.CodingScore,
			"reasoningScore":   m.ReasoningScore,
			"researchScore":    m.ResearchScore,
			"designScore":      m.DesignScore,
			"inputCostPerM":    m.InputCostPerM,
			"outputCostPerM":   m.OutputCostPerM,
			"supportsTools":    m.ToolCallSupport,
			"supportsStreaming": m.StreamingSupport,
			"contextWindow":    m.ContextLimit,
			"maxOutput":        m.MaxOutput,
		})
	}
	return out
}

func (s *Server) defaultEnabledModels() []string {
	return s.defaultEnabledModelsForUser("")
}

func (s *Server) defaultEnabledModelsForUser(userID string) []string {
	if s.engine == nil || s.engine.Capabilities() == nil {
		return nil
	}
	caps := s.engine.Capabilities().ListModels()
	sort.Slice(caps, func(i, j int) bool {
		ci, cj := canonicalProviderID(caps[i].ProviderID), canonicalProviderID(caps[j].ProviderID)
		if ci != cj {
			return ci < cj
		}
		return caps[i].ModelID < caps[j].ModelID
	})
	var enabled []string
	for _, m := range caps {
		if s.isProviderConfiguredForUser(userID, m.ProviderID) && m.Available {
			enabled = append(enabled, modelPrefKey(m.ProviderID, m.ModelID))
		}
	}
	return enabled
}

// handleGetEngineModels handles GET /api/engine/models
func (s *Server) handleGetEngineModels(w http.ResponseWriter, r *http.Request) {
	uid, _ := s.resolveUserID(r)
	models := s.engine.Capabilities().ListModels()
	resp := map[string]any{
		"models":                 models,
		"count":                  len(models),
		"executableModels":       s.getExecutableModelsForUser(uid),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(uid),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(uid),
	}
	if uid != "" {
		resp["preferences"] = s.store.GetUserModelPreferences(uid, s.defaultEnabledModelsForUser(uid))
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleGetUserModelPreferences handles GET /api/v1/user/preferences
func (s *Server) handleGetUserModelPreferences(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	prefs := s.store.GetUserModelPreferences(userID, s.defaultEnabledModelsForUser(userID))
	writeJSON(w, http.StatusOK, map[string]any{
		"preferences":            prefs,
		"routingMode":            prefs.RoutingMode,
		"executableModels":       s.getExecutableModelsForUser(userID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(userID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(userID),
	})
}

func maskUserSecret(sec string) string {
	s := strings.TrimSpace(sec)
	if len(s) <= 8 {
		return "••••••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

// handleListUserAPIKeys handles GET /api/v1/user/api-keys
func (s *Server) handleListUserAPIKeys(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apiKeys":                s.store.ListUserAPIKeys(userID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(userID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(userID),
		"executableModels":       s.getExecutableModelsForUser(userID),
		"defaultAiRouterBaseUrl": provider.DefaultAiRouterBaseURL,
	})
}

// handleUpsertUserAPIKey handles PUT/POST /api/v1/user/api-keys
func (s *Server) handleUpsertUserAPIKey(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	var body struct {
		ProviderID string `json:"providerId"`
		APIKey     string `json:"apiKey"`
		BaseURL    string `json:"baseUrl"`
		Validate   bool   `json:"validate"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid JSON payload")
		return
	}
	provID := canonicalProviderID(body.ProviderID)
	if provID == "" {
		provID = "airouter"
	}
	rawKey := strings.TrimSpace(body.APIKey)
	if rawKey == "" {
		writeError(w, http.StatusBadRequest, "API_KEY_REQUIRED", "API key cannot be empty")
		return
	}
	baseURL := strings.TrimSpace(body.BaseURL)
	if provID == "airouter" {
		baseURL = provider.NormalizeAiRouterBaseURL(baseURL)
	}

	if body.Validate && s.providers != nil {
		if provID == "airouter" {
			if baseAd, gErr := s.providers.GetAdapter("airouter"); gErr == nil {
				if routerAd, ok := baseAd.(*provider.AiRouterAdapter); ok {
					if vErr := routerAd.WithBaseURL(baseURL).ValidateKey(r.Context(), rawKey); vErr != nil {
						writeError(w, http.StatusBadRequest, "API_KEY_INVALID", vErr.Error())
						return
					}
				}
			}
		} else {
			if vErr := s.providers.ValidateProvider(r.Context(), provID, rawKey); vErr != nil {
				writeError(w, http.StatusBadRequest, "API_KEY_INVALID", vErr.Error())
				return
			}
		}
	}

	if s.federation == nil {
		writeError(w, http.StatusInternalServerError, "VAULT_UNAVAILABLE", "Encryption vault is unavailable")
		return
	}
	enc, encErr := s.federation.EncryptSecret(rawKey)
	if encErr != nil {
		writeError(w, http.StatusInternalServerError, "ENCRYPTION_FAILED", encErr.Error())
		return
	}
	view, saveErr := s.store.SetUserAPIKey(userID, provID, baseURL, enc, maskUserSecret(rawKey))
	if saveErr != nil {
		writeError(w, http.StatusInternalServerError, "SAVE_FAILED", saveErr.Error())
		return
	}

	// Ensure newly unlocked models are enabled in user preferences if they had none enabled yet
	defEnabled := s.defaultEnabledModelsForUser(userID)
	prefs := s.store.GetUserModelPreferences(userID, defEnabled)
	if len(prefs.EnabledModels) == 0 && len(defEnabled) > 0 {
		prefs.EnabledModels = defEnabled
		prefs, _ = s.store.UpdateUserModelPreferences(userID, prefs)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"apiKey":                 view,
		"apiKeys":                s.store.ListUserAPIKeys(userID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(userID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(userID),
		"executableModels":       s.getExecutableModelsForUser(userID),
		"preferences":            prefs,
	})
}

// handleDeleteUserAPIKey handles DELETE /api/v1/user/api-keys/{providerId}
func (s *Server) handleDeleteUserAPIKey(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	provID := canonicalProviderID(r.PathValue("providerId"))
	if provID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PROVIDER", "providerId is required")
		return
	}
	if err := s.store.DeleteUserAPIKey(userID, provID); err != nil {
		writeError(w, http.StatusInternalServerError, "DELETE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":                provID,
		"apiKeys":                s.store.ListUserAPIKeys(userID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(userID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(userID),
		"executableModels":       s.getExecutableModelsForUser(userID),
	})
}

// handleValidateUserAPIKey handles POST /api/v1/user/api-keys/{providerId}/validate
func (s *Server) handleValidateUserAPIKey(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	provID := canonicalProviderID(r.PathValue("providerId"))
	if provID == "" {
		provID = "airouter"
	}
	var body struct {
		APIKey  string `json:"apiKey"`
		BaseURL string `json:"baseUrl"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body)
	}
	key := strings.TrimSpace(body.APIKey)
	baseURL := strings.TrimSpace(body.BaseURL)
	if key == "" {
		k, b, ok := s.resolveUserDecryptedKey(userID, provID)
		if !ok {
			writeError(w, http.StatusBadRequest, "CREDENTIAL_REQUIRED", "No API key provided or saved for "+provID)
			return
		}
		key = k
		if baseURL == "" {
			baseURL = b
		}
	}
	var vErr error
	if provID == "airouter" {
		if baseAd, gErr := s.providers.GetAdapter("airouter"); gErr == nil {
			if routerAd, ok := baseAd.(*provider.AiRouterAdapter); ok {
				vErr = routerAd.WithBaseURL(baseURL).ValidateKey(r.Context(), key)
			}
		}
	} else {
		vErr = s.providers.ValidateProvider(r.Context(), provID, key)
	}
	if vErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "providerId": provID, "error": vErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "providerId": provID})
}

// handleUpdateUserModelPreferences handles PUT /api/v1/user/preferences
func (s *Server) handleUpdateUserModelPreferences(w http.ResponseWriter, r *http.Request) {
	userID, err := s.resolveUserID(r)
	if err != nil || userID == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}

	var body struct {
		RoutingMode          string   `json:"routingMode"`
		PreferredManualModel string   `json:"preferredManualModel"`
		EnabledModels        []string `json:"enabledModels"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
		return
	}

	existing := s.store.GetUserModelPreferences(userID, s.defaultEnabledModelsForUser(userID))
	next := existing

	if strings.TrimSpace(body.RoutingMode) != "" {
		rm := strings.ToLower(strings.TrimSpace(body.RoutingMode))
		switch rm {
		case "auto", "autonomous":
			next.RoutingMode = "auto"
		case "manual":
			next.RoutingMode = "manual"
		default:
			writeError(w, http.StatusBadRequest, "INVALID_ROUTING_MODE", "routingMode must be 'auto' or 'manual'")
			return
		}
	}

	if body.EnabledModels != nil {
		validCaps := make(map[string]bool)
		if s.engine != nil && s.engine.Capabilities() != nil {
			for _, m := range s.engine.Capabilities().ListModels() {
				validCaps[modelPrefKey(m.ProviderID, m.ModelID)] = true
			}
		}
		seen := make(map[string]bool)
		cleaned := make([]string, 0, len(body.EnabledModels))
		for _, k := range body.EnabledModels {
			parts := strings.SplitN(strings.TrimSpace(k), "/", 2)
			if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
				continue
			}
			norm := modelPrefKey(parts[0], parts[1])
			if len(validCaps) > 0 && !validCaps[norm] {
				continue
			}
			if !seen[norm] {
				seen[norm] = true
				cleaned = append(cleaned, norm)
			}
		}
		next.EnabledModels = cleaned
	}

	if body.PreferredManualModel != "" {
		parts := strings.SplitN(strings.TrimSpace(body.PreferredManualModel), "/", 2)
		if len(parts) != 2 {
			writeError(w, http.StatusBadRequest, "INVALID_MODEL_KEY", "preferredManualModel must be formatted as 'provider/model'")
			return
		}
		next.PreferredManualModel = modelPrefKey(parts[0], parts[1])
	}

	saved, err := s.store.UpdateUserModelPreferences(userID, next)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PREFERENCES_SAVE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preferences":            saved,
		"routingMode":            saved.RoutingMode,
		"executableModels":       s.getExecutableModelsForUser(userID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(userID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(userID),
	})
}

// handleGetEngineCapabilities handles GET /api/engine/capabilities
func (s *Server) handleGetEngineCapabilities(w http.ResponseWriter, r *http.Request) {
	caps := s.engine.Capabilities()
	writeJSON(w, http.StatusOK, map[string]any{
		"models": caps.ListModels(),
		"tools":  s.engine.Tools().ListTools(),
	})
}

// handleGetEngineSettings handles GET /api/engine/settings
func (s *Server) handleGetEngineSettings(w http.ResponseWriter, r *http.Request) {
	settings := s.engine.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": settings,
	})
}

// handleUpdateEngineSettings handles PUT /api/engine/settings
func (s *Server) handleUpdateEngineSettings(w http.ResponseWriter, r *http.Request) {
	var body engine.EngineSettings
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_SETTINGS", "Invalid settings JSON")
		return
	}
	s.engine.UpdateSettings(body)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": s.engine.GetSettings(),
		"status":   "updated",
	})
}

// handlePairCompanion handles POST /api/engine/companion/pair
func (s *Server) handlePairCompanion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceName      string `json:"deviceName"`
		AuthorizedPorts []int  `json:"authorizedPorts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.DeviceName == "" {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Missing deviceName")
		return
	}
	if len(body.AuthorizedPorts) == 0 {
		body.AuthorizedPorts = []int{3000, 5173, 8080}
	}

	token, err := s.engine.Browser().GeneratePairingToken(body.DeviceName, body.AuthorizedPorts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PAIRING_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"pairingToken":    token,
		"deviceName":      body.DeviceName,
		"authorizedPorts": body.AuthorizedPorts,
		"expiresIn":       "15m",
	})
}

// handleConnectCompanion handles POST /api/engine/companion/connect
func (s *Server) handleConnectCompanion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PairingToken string `json:"pairingToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.PairingToken == "" {
		writeError(w, http.StatusBadRequest, "INVALID_TOKEN", "Missing pairing token")
		return
	}

	session, err := s.engine.Browser().CompletePairing(body.PairingToken)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "PAIRING_REJECTED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"session": session,
		"status":  "connected",
	})
}

func generateServerID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

// handleUnifiedChat handles POST /api/chat with end-to-end authenticated wallet billing,
// conversation ownership validation, request idempotency, and crash-safe attempt settlement.
func (s *Server) handleUnifiedChat(w http.ResponseWriter, r *http.Request) {
	// 1. Authenticate the incoming request & resolve user identity
	userID, err := s.resolveUserID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	var body struct {
		Prompt         string               `json:"prompt"`
		ConversationID string               `json:"conversationId"`
		Mode           engine.OperatingMode `json:"mode"`
		Provider       string               `json:"provider"`
		Model          string               `json:"model"`
		RequestID      string               `json:"requestId"`
		IdempotencyKey string               `json:"idempotencyKey"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PAYLOAD", "Invalid JSON request")
		return
	}

	if strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "EMPTY_PROMPT", "Prompt cannot be empty")
		return
	}

	// 2. Validate the conversation ID
	convID := strings.TrimSpace(body.ConversationID)
	if convID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_CONVERSATION_ID", "conversationId is required")
		return
	}

	// 3. Verify conversation existence and ownership
	conv, err := s.store.GetConversation(convID)
	if err != nil {
		writeError(w, http.StatusNotFound, "CONVERSATION_NOT_FOUND", "conversation not found")
		return
	}

	// 4. Reject unauthorized access and ownerless legacy conversations by default
	if conv.UserID == "" {
		writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "conversation has no assigned owner: ownerless legacy conversation access is forbidden")
		return
	}
	if conv.UserID != userID {
		writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "unauthorized access to conversation")
		return
	}

	// 5. Validate request idempotency
	requestID := strings.TrimSpace(body.RequestID)
	if requestID == "" {
		requestID = strings.TrimSpace(body.IdempotencyKey)
	}
	if requestID == "" {
		requestID = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if requestID == "" {
		requestID = strings.TrimSpace(r.Header.Get("X-Request-ID"))
	}
	if requestID == "" {
		requestID = generateServerID("req")
	}

	attemptID := requestID
	if !strings.HasPrefix(attemptID, "att_") {
		attemptID = fmt.Sprintf("att_%s", requestID)
	}

	reqHash := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s", convID, body.Prompt, body.Provider, body.Model)))
	if val, ok := s.idempotencyRequests.Load(attemptID); ok {
		prevHash := val.([32]byte)
		if prevHash != reqHash {
			writeError(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "idempotency key reused with conflicting request parameters")
			return
		}
	} else {
		s.idempotencyRequests.Store(attemptID, reqHash)
	}

	// Check if attempt already exists for this deterministic requestID
	if s.attemptTracker != nil {
		existingAtt, getErr := s.attemptTracker.GetAttempt(r.Context(), attemptID)
		if getErr == nil && existingAtt != nil {
			if existingAtt.UserID != userID {
				writeError(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "request ID belongs to a different user")
				return
			}
			if existingAtt.Status == billing.AttemptStatusSettled {
				// Idempotent replay: already successfully settled without double charging
				writeJSON(w, http.StatusOK, map[string]any{
					"status":    "IDEMPOTENT_REPLAY",
					"attemptId": existingAtt.ID,
					"provider":  existingAtt.Provider,
					"model":     existingAtt.Model,
					"credits":   existingAtt.ActualCredits,
				})
				return
			}
			if existingAtt.Status == billing.AttemptStatusAttemptSubmitted || existingAtt.Status == billing.AttemptStatusSettlement {
				writeError(w, http.StatusConflict, "REQUEST_IN_FLIGHT", "request with this ID is currently in flight")
				return
			}
			if existingAtt.Status == billing.AttemptStatusReconciliationRequired || existingAtt.Status == billing.AttemptStatusOutcomeUnknown {
				writeError(w, http.StatusConflict, "RECONCILIATION_PENDING", "previous attempt with this ID requires reconciliation")
				return
			}
		}
	}

	// 6. Routing mode & model selection (User-isolated preferences + AiRouter / BYOK configurability)
	userPrefs := s.store.GetUserModelPreferences(userID, s.defaultEnabledModelsForUser(userID))
	enabledSet := make(map[string]bool, len(userPrefs.EnabledModels))
	for _, ek := range userPrefs.EnabledModels {
		enabledSet[ek] = true
	}

	reqModeRaw := strings.ToLower(strings.TrimSpace(string(body.Mode)))
	providerReq := canonicalProviderID(body.Provider)
	modelReq := strings.TrimSpace(body.Model)

	var mode engine.OperatingMode
	switch {
	case reqModeRaw == "auto" || reqModeRaw == "autonomous":
		mode = engine.ModeAutonomous
		providerReq = ""
		modelReq = ""
	case reqModeRaw == "manual" || (providerReq != "" && modelReq != ""):
		mode = engine.ModeManual
		if providerReq == "" && userPrefs.PreferredManualModel != "" {
			if parts := strings.SplitN(userPrefs.PreferredManualModel, "/", 2); len(parts) == 2 {
				providerReq = parts[0]
				modelReq = parts[1]
			}
		}
		if providerReq == "" && conv.ProviderID != "" {
			providerReq = canonicalProviderID(conv.ProviderID)
			modelReq = conv.ModelID
		}
	default:
		if userPrefs.RoutingMode == "manual" {
			mode = engine.ModeManual
			if parts := strings.SplitN(userPrefs.PreferredManualModel, "/", 2); len(parts) == 2 {
				providerReq = parts[0]
				modelReq = parts[1]
			}
			if providerReq == "" && conv.ProviderID != "" {
				providerReq = canonicalProviderID(conv.ProviderID)
				modelReq = conv.ModelID
			}
		} else if conv.ProviderID != "" && conv.ModelID != "" && strings.ToLower(strings.TrimSpace(conv.ProviderID)) != "auto" {
			mode = engine.ModeManual
			providerReq = canonicalProviderID(conv.ProviderID)
			modelReq = conv.ModelID
		} else {
			mode = engine.ModeAutonomous
			providerReq = ""
			modelReq = ""
		}
	}

	userClassAdapter, _, _ := s.resolveExecutionAdapter(userID, "airouter")
	intent, comp, _ := s.engine.Router().AnalyzeIntentHybrid(r.Context(), body.Prompt, len(conv.Messages), userClassAdapter)
	hasConfigured := s.hasAnyConfiguredCloudProviderForUser(userID)

	var decision engine.RoutingDecision
	if mode == engine.ModeManual {
		if providerReq == "" || modelReq == "" {
			writeError(w, http.StatusBadRequest, "MANUAL_MODEL_REQUIRED", "Select an enabled model before sending in Manual mode.")
			return
		}
		if !s.isProviderConfiguredForUser(userID, providerReq) {
			writeError(w, http.StatusServiceUnavailable, "API_KEY_REQUIRED", fmt.Sprintf("Model '%s/%s' requires an AiRouter API key or a %s API key. Connect your key in API Keys.", providerReq, modelReq, providerReq))
			return
		}
		decision, err = s.engine.Router().SelectModel(r.Context(), intent, comp, engine.ModeManual, capabilityProviderID(providerReq), modelReq)
		if err != nil {
			if errors.Is(err, engine.ErrManualProviderUnavailable) || errors.Is(err, engine.ErrManualModelNotFound) || errors.Is(err, engine.ErrManualSelectionRequired) {
				writeError(w, http.StatusServiceUnavailable, "MANUAL_PROVIDER_UNAVAILABLE", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "MODEL_SELECTION_FAILED", err.Error())
			return
		}
		if len(enabledSet) > 0 && !enabledSet[modelPrefKey(providerReq, modelReq)] {
			writeError(w, http.StatusBadRequest, "MODEL_DISABLED", fmt.Sprintf("Model '%s/%s' is disabled in your Settings. Enable it in Settings > Models or switch to Auto mode.", providerReq, modelReq))
			return
		}
	} else if !hasConfigured && reqModeRaw == "autonomous" {
		// Explicit autonomous diagnostic test without configured cloud providers
		decision = engine.RoutingDecision{
			SelectedProvider: "sandbox",
			SelectedModel:    "koda-sandbox-v1",
			Reason:           "Diagnostic autonomous sandbox execution (no API key configured yet).",
			Complexity:       comp,
			TaskIntent:       intent,
		}
	} else {
		if !hasConfigured {
			writeError(w, http.StatusServiceUnavailable, "API_KEY_REQUIRED", "No API key is connected yet. Add your AiRouter API key (or a provider API key) in API Keys to start chatting.")
			return
		}
		if len(enabledSet) == 0 {
			for _, k := range s.defaultEnabledModelsForUser(userID) {
				enabledSet[k] = true
			}
		}
		if len(enabledSet) == 0 {
			writeError(w, http.StatusServiceUnavailable, "NO_ENABLED_MODELS", "No models are enabled in your Settings. Enable at least one configured model in Settings > Models.")
			return
		}
		decision, err = s.engine.Router().SelectModelWithFilter(r.Context(), intent, comp, engine.ModeAutonomous, "", "", func(provID, modID string) bool {
			return s.isProviderConfiguredForUser(userID, provID) && enabledSet[modelPrefKey(provID, modID)]
		})
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", fmt.Sprintf("No configured & enabled AI model could be selected: %v", err))
			return
		}
	}

	targetProvider := decision.SelectedProvider
	targetModel := decision.SelectedModel

	// 7. Resolve execution adapter (user's direct key -> server key -> user's AiRouter key -> server AiRouter key)
	adapterOverride, _, adapterErr := s.resolveExecutionAdapter(userID, targetProvider)
	if adapterErr != nil {
		writeError(w, http.StatusServiceUnavailable, "API_KEY_REQUIRED", "No API key is configured for this model. Connect your AiRouter API key in API Keys.")
		return
	}

	// 8. Preflight token estimation & strict fail-closed FX validation
	estimatedPromptTokens := int64(len(strings.Fields(body.Prompt))*4/3 + 10)
	if estimatedPromptTokens < 10 {
		estimatedPromptTokens = 10
	}

	_, _, hasUserKey := s.resolveUserDecryptedKey(userID, canonicalProviderID(targetProvider))
	if !hasUserKey {
		_, _, hasUserKey = s.resolveUserDecryptedKey(userID, "airouter")
	}
	isPrepaidManaged := !s.isOperatorAuth(r) && !hasUserKey && targetProvider != "sandbox" && targetProvider != "koda-sandbox"

	var maxReservation int64
	if isPrepaidManaged && s.walletService != nil && s.walletService.Pricing() != nil {
		var estErr error
		maxReservation, estErr = s.walletService.Pricing().CalculateMaxReservationStrict(targetProvider, targetModel, estimatedPromptTokens, nil)
		if estErr != nil {
			s.idempotencyRequests.Delete(attemptID)
			if errors.Is(estErr, billing.ErrFXSnapshotRequired) ||
				errors.Is(estErr, billing.ErrFXSnapshotExpired) ||
				errors.Is(estErr, billing.ErrFXSnapshotFutureDated) ||
				errors.Is(estErr, billing.ErrFXSnapshotInactive) ||
				strings.Contains(estErr.Error(), "FX snapshot") {
				writeError(w, http.StatusServiceUnavailable, "FX_SNAPSHOT_REQUIRED", estErr.Error())
				return
			}
			writeError(w, http.StatusServiceUnavailable, "BILLING_CALCULATION_FAILED", estErr.Error())
			return
		}
	}

	// 9. Pre-flight wallet reservation & attempt tracking
	var currentAttempt *billing.ProviderAttempt
	if s.attemptTracker != nil {
		var attErr error
		currentAttempt, attErr = s.attemptTracker.CreateAndReserveWithID(
			r.Context(),
			attemptID,
			userID,
			convID,
			targetProvider,
			targetModel,
			estimatedPromptTokens,
			maxReservation,
		)
		if attErr != nil {
			s.idempotencyRequests.Delete(attemptID)
			if errors.Is(attErr, billing.ErrInsufficientBalance) {
				writeError(w, http.StatusPaymentRequired, "INSUFFICIENT_BALANCE", "insufficient credit balance for chat completion")
				return
			}
			writeError(w, http.StatusInternalServerError, "WALLET_RESERVATION_FAILED", attErr.Error())
			return
		}
	} else if s.walletService != nil && maxReservation > 0 {
		_, _, resErr := s.walletService.EstimateAndReserve(r.Context(), userID, targetProvider, targetModel, attemptID, estimatedPromptTokens)
		if resErr != nil {
			s.idempotencyRequests.Delete(attemptID)
			if errors.Is(resErr, billing.ErrInsufficientBalance) {
				writeError(w, http.StatusPaymentRequired, "INSUFFICIENT_BALANCE", "insufficient credit balance for chat completion")
				return
			}
			writeError(w, http.StatusInternalServerError, "WALLET_RESERVATION_FAILED", resErr.Error())
			return
		}
	}

	// 10. Transition attempt to submitted before external provider dispatch
	if s.attemptTracker != nil && currentAttempt != nil {
		var subErr error
		currentAttempt, subErr = s.attemptTracker.MarkSubmitted(r.Context(), attemptID, "")
		if subErr != nil && !errors.Is(subErr, billing.ErrInvalidAttemptTransition) {
			_ = s.attemptTracker.RecordKnownNonDispatch(r.Context(), attemptID, fmt.Sprintf("Failed to submit attempt: %v", subErr))
			s.idempotencyRequests.Delete(attemptID)
			writeError(w, http.StatusInternalServerError, "ATTEMPT_SUBMISSION_FAILED", subErr.Error())
			return
		}
	}

	// 11. Configure streaming or standard response
	isSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	var flusher http.Flusher
	if isSSE {
		var ok bool
		flusher, ok = w.(http.Flusher)
		if !ok {
			if s.attemptTracker != nil {
				_ = s.attemptTracker.RecordKnownNonDispatch(r.Context(), attemptID, "Flusher required for SSE")
			}
			writeError(w, http.StatusInternalServerError, "STREAMING_UNSUPPORTED", "Flusher required for SSE")
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
	}

	var onDelta func(chunk string) error
	if isSSE {
		onDelta = func(chunk string) error {
			data, _ := json.Marshal(map[string]string{"delta": chunk})
			_, writeErr := fmt.Fprintf(w, "data: %s\n\n", data)
			if writeErr != nil {
				return writeErr
			}
			flusher.Flush()
			return nil
		}
	}

	// 12. Execute provider request (strict mode: never silently replace real provider failure with sandbox)
	noSandboxFallback := targetProvider != "sandbox" && targetProvider != "koda-sandbox"
	execDecision, resp, execErr := s.engine.ExecuteChatTurnWithAdapter(r.Context(), body.Prompt, conv.Messages, engine.ModeManual, targetProvider, targetModel, noSandboxFallback, adapterOverride, onDelta)
	if execErr != nil {
		if errors.Is(execErr, context.Canceled) || r.Context().Err() != nil {
			// Client cancelled the request or disconnected (e.g. Stop button pressed)
			if s.attemptTracker != nil {
				_, _ = s.attemptTracker.RecordOutcomeUnknown(context.Background(), attemptID, "Client disconnected or request cancelled")
			}
			return
		}
		if s.attemptTracker != nil {
			_, _ = s.attemptTracker.RecordOutcomeUnknown(context.Background(), attemptID, fmt.Sprintf("Provider execution failed: %v", execErr))
		}
		friendlyErr := formatProviderError(targetProvider, execErr)
		if isSSE {
			errData, _ := json.Marshal(map[string]any{
				"error":    friendlyErr,
				"code":     "PROVIDER_EXECUTION_FAILED",
				"provider": targetProvider,
				"model":    targetModel,
			})
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", errData)
			flusher.Flush()
		} else {
			writeError(w, http.StatusBadGateway, "PROVIDER_EXECUTION_FAILED", friendlyErr)
		}
		return
	}
	if execDecision != nil && decision.Reason != "" {
		execDecision.Reason = decision.Reason
		execDecision.TaskIntent = decision.TaskIntent
		execDecision.Complexity = decision.Complexity
	}

	// 13. Reconcile or settle provider attempt and usage
	if resp.Simulated && targetProvider != "sandbox" && targetProvider != "koda-sandbox" {
		// Real provider fell back to simulated: record outcome unknown, preserving reservation
		if s.attemptTracker != nil {
			_, _ = s.attemptTracker.RecordOutcomeUnknown(r.Context(), attemptID, "Provider fallback to simulated response: preserving reservation for audit")
		}
	} else if resp.Usage.Reconciled {
		// Estimated usage fallback: mark for audit/reconciliation, customer is not settled as final charge
		if s.attemptTracker != nil {
			_, _ = s.attemptTracker.RecordCompletion(
				r.Context(),
				attemptID,
				int64(resp.Usage.InputTokens),
				int64(resp.Usage.OutputTokens),
				int64(resp.Usage.TotalTokens),
				int64(resp.Usage.CachedTokens),
				resp.Content,
			)
			recStatus := "ESTIMATED_USAGE_PENDING_AUDIT"
			recNote := "Estimated usage pending audit"
			reconciled := true
			_, _ = s.attemptTracker.Repository().UpdateAttemptStatus(
				r.Context(),
				attemptID,
				billing.AttemptStatusCompleted,
				billing.AttemptStatusReconciliationRequired,
				billing.AttemptUpdate{
					UsageReconciled:      &reconciled,
					ReconciliationStatus: &recStatus,
					ReconciliationNote:   &recNote,
				},
			)
		}
	} else if resp.Usage.InputTokens == 0 && resp.Usage.OutputTokens == 0 && resp.Usage.TotalTokens == 0 {
		// Missing provider usage: transition to RECONCILIATION_REQUIRED, reservation PRESERVED, no free usage
		if s.attemptTracker != nil {
			_, _ = s.attemptTracker.RecordCompletion(r.Context(), attemptID, 0, 0, 0, 0, "")
			settleRef := fmt.Sprintf("set_%s", attemptID)
			settleDesc := fmt.Sprintf("Attempt settlement for %s/%s", targetProvider, targetModel)
			_, _ = s.attemptTracker.SettleAttempt(r.Context(), attemptID, 0, settleRef, settleDesc)
		}
	} else {
		// Verified provider usage: record completion and settle against actual charge
		if s.attemptTracker != nil {
			_, _ = s.attemptTracker.RecordCompletion(
				r.Context(),
				attemptID,
				int64(resp.Usage.InputTokens),
				int64(resp.Usage.OutputTokens),
				int64(resp.Usage.TotalTokens),
				int64(resp.Usage.CachedTokens),
				resp.Content,
			)

			var actualCost int64
			if s.walletService != nil && s.walletService.Pricing() != nil {
				fx := s.walletService.Pricing().FXSnapshot()
				cost, _, _, err := s.walletService.Pricing().CalculateUsageChargeWithFX(
					targetProvider,
					targetModel,
					int64(resp.Usage.InputTokens),
					int64(resp.Usage.OutputTokens),
					int64(resp.Usage.CachedTokens),
					fx,
				)
				if err == nil {
					actualCost = cost
				}
			}

			settleRef := fmt.Sprintf("set_%s", attemptID)
			settleDesc := fmt.Sprintf("Pass-through charge for %s/%s (in:%d, out:%d)", targetProvider, targetModel, resp.Usage.InputTokens, resp.Usage.OutputTokens)
			_, _ = s.attemptTracker.SettleAttempt(r.Context(), attemptID, actualCost, settleRef, settleDesc)
		}
	}

	// 14. Persist turn in conversation history
	now := time.Now().UTC()
	userMsg := domain.Message{
		ID:             generateServerID("msg"),
		ConversationID: convID,
		Role:           domain.RoleUser,
		Content:        body.Prompt,
		CreatedAt:      now,
	}
	asstMsg := domain.Message{
		ID:             generateServerID("msg"),
		ConversationID: convID,
		Role:           domain.RoleAssistant,
		Content:        resp.Content,
		ProviderID:     resp.ProviderID,
		ModelID:        resp.ModelID,
		Simulated:      resp.Simulated,
		LatencyMs:      resp.DurationMs,
		CreatedAt:      resp.CompletedAt,
	}
	_, _ = s.store.AppendMessage(convID, userMsg)
	_, _ = s.store.AppendMessage(convID, asstMsg)

	// Auto-title conversation on first user prompt unless user explicitly customized it
	var newTitle string
	if !conv.TitleCustomized && isDefaultConversationTitle(conv.Title) {
		candidate := generateConversationTitle(body.Prompt)
		if candidate != "" && candidate != "Workspace Session" {
			newTitle = s.ensureUniqueConversationTitle(userID, conv.ID, candidate)
			_, _ = s.store.UpdateConversationWithFlags(conv.ID, newTitle, "", "", false)
			if s.hasAnyConfiguredCloudProviderForUser(userID) && (strings.HasSuffix(newTitle, "...") || len(strings.Fields(body.Prompt)) >= 12) {
				s.launchAsyncAITitle(userID, conv.ID, newTitle, body.Prompt)
			}
		}
	}

	// 13. Return response
	if isSSE {
		routingModeStr := "auto"
		if mode == engine.ModeManual {
			routingModeStr = "manual"
		}
		metaData, _ := json.Marshal(map[string]any{
			"decision":          execDecision,
			"usage":             resp.Usage,
			"model":             resp.ModelID,
			"provider":          resp.ProviderID,
			"routingMode":       routingModeStr,
			"attemptId":         attemptID,
			"conversationTitle": newTitle,
		})
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", metaData)
		flusher.Flush()
		return
	}

	routingModeStr := "auto"
	if mode == engine.ModeManual {
		routingModeStr = "manual"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"decision":          execDecision,
		"response":          resp.Content,
		"provider":          resp.ProviderID,
		"model":             resp.ModelID,
		"routingMode":       routingModeStr,
		"usage":             resp.Usage,
		"attemptId":         attemptID,
		"conversationTitle": newTitle,
	})
}

func generateConversationTitle(prompt string) string {
	clean := strings.TrimSpace(prompt)
	if clean == "" {
		return "Workspace Session"
	}
	low := strings.ToLower(clean)
	prefixes := []string{
		"can you please help me with ",
		"can you help me with ",
		"can you please help me ",
		"can you help me ",
		"help me design a ",
		"help me design ",
		"help me build a ",
		"help me build ",
		"help me write a ",
		"help me write ",
		"help me with ",
		"please help me with ",
		"please help me ",
		"please write a ",
		"please design a ",
		"please build a ",
		"how do i design a ",
		"how do i build a ",
		"how do i implement a ",
		"how do i implement ",
		"how do i use ",
		"how do i ",
		"how to design a ",
		"how to build a ",
		"how to implement a ",
		"how to implement ",
		"how to ",
		"what is the best way to ",
		"what is the difference between ",
		"what is ",
		"tell me about ",
		"write a ",
		"write an ",
		"create a ",
		"create an ",
		"design a ",
		"design an ",
		"build a ",
		"build an ",
		"implement a ",
		"implement an ",
		"explain how to ",
		"explain ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(low, p) {
			clean = strings.TrimSpace(clean[len(p):])
			low = strings.ToLower(clean)
			break
		}
	}

	clean = strings.TrimRight(clean, "?!.:;,")
	words := strings.Fields(clean)
	if len(words) == 0 {
		return "Workspace Session"
	}
	if len(words) > 6 {
		words = words[:6]
	}

	smallWords := map[string]bool{
		"a": true, "an": true, "and": true, "as": true, "at": true, "but": true,
		"by": true, "for": true, "in": true, "nor": true, "of": true, "on": true,
		"or": true, "so": true, "the": true, "to": true, "up": true, "yet": true,
		"with": true,
	}

	for i, w := range words {
		lw := strings.ToLower(w)
		if i > 0 && smallWords[lw] {
			words[i] = lw
		} else if len(w) > 0 {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}

	res := strings.Join(words, " ")
	if len(res) > 42 {
		res = res[:40] + "..."
	}
	return res
}

func formatProviderError(providerID string, err error) string {
	if err == nil {
		return ""
	}
	msg, _ := security.RedactSecrets(err.Error())
	low := strings.ToLower(msg)
	if errors.Is(err, provider.ErrCredentialsMissing) || strings.Contains(low, "not configured") || strings.Contains(low, "api key") {
		return fmt.Sprintf("Provider '%s' is not configured on the backend server. Select another enabled model or switch to Auto mode.", providerID)
	}
	if strings.Contains(low, "rate limit") || strings.Contains(low, "429") || strings.Contains(low, "quota") {
		return fmt.Sprintf("The %s provider is currently rate-limited. Please retry in a moment or switch to Auto mode.", providerID)
	}
	if strings.Contains(low, "timeout") || strings.Contains(low, "deadline exceeded") {
		return fmt.Sprintf("The request to %s timed out before completion. Please try again.", providerID)
	}
	return fmt.Sprintf("Provider '%s' failed to complete this turn: %s", providerID, msg)
}

func isDefaultConversationTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" ||
		t == "New Workspace Session" ||
		t == "Workspace Session" ||
		t == "New Workspace Thread" ||
		t == "New Thread" ||
		t == "New Chat" ||
		strings.HasPrefix(t, "Untitled")
}

func (s *Server) ensureUniqueConversationTitle(userID, excludeConvID, candidate string) string {
	convs := s.store.ListConversationsForUser(userID, "")
	used := make(map[string]bool, len(convs))
	for _, c := range convs {
		if c.ID != excludeConvID {
			used[strings.ToLower(strings.TrimSpace(c.Title))] = true
		}
	}
	base := strings.TrimSpace(candidate)
	if base == "" {
		base = "Workspace Session"
	}
	if !used[strings.ToLower(base)] {
		return base
	}
	for i := 2; i < 50; i++ {
		next := fmt.Sprintf("%s (%d)", base, i)
		if !used[strings.ToLower(next)] {
			return next
		}
	}
	return base
}

func (s *Server) launchAsyncAITitle(userID, convID, expectedCurrentTitle, prompt string) {
	if _, loaded := s.titleInFlight.LoadOrStore(convID, struct{}{}); loaded {
		return
	}
	go func() {
		defer s.titleInFlight.Delete(convID)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()

		var titleProv, titleModel string
		if s.engine != nil && s.engine.Capabilities() != nil {
			for _, m := range s.engine.Capabilities().ListModels() {
				if m.Available && s.isProviderConfiguredForUser(userID, m.ProviderID) {
					if titleProv == "" || (m.InputCostPerM > 0 && m.InputCostPerM <= 500) {
						titleProv = m.ProviderID
						titleModel = m.ModelID
					}
				}
			}
		}
		if titleProv == "" || titleModel == "" || s.engine == nil {
			return
		}
		titleAdapter, _, adErr := s.resolveExecutionAdapter(userID, titleProv)
		if adErr != nil {
			return
		}

		sysPrompt := fmt.Sprintf("Generate a concise 3 to 5 word title for a chat that starts with the following user request. Return ONLY the plain title text with no quotes, no markdown, and no punctuation at the end:\n\n%s", strings.TrimSpace(prompt))
		_, resp, err := s.engine.ExecuteChatTurnWithAdapter(ctx, sysPrompt, nil, engine.ModeManual, titleProv, titleModel, true, titleAdapter, nil)
		if err != nil || resp == nil || resp.Simulated {
			return
		}
		cleaned := strings.TrimSpace(resp.Content)
		cleaned = strings.Trim(cleaned, "\"'`.*#:-")
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = strings.TrimSpace(cleaned[:idx])
		}
		words := strings.Fields(cleaned)
		if len(words) == 0 || len(words) > 9 {
			return
		}
		aiTitle := strings.Join(words, " ")
		if len(aiTitle) > 48 {
			aiTitle = strings.TrimSpace(aiTitle[:45]) + "..."
		}
		curr, getErr := s.store.GetConversation(convID)
		if getErr != nil || curr.TitleCustomized || curr.Title != expectedCurrentTitle {
			return
		}
		unique := s.ensureUniqueConversationTitle(userID, convID, aiTitle)
		_, _ = s.store.UpdateConversationWithFlags(convID, unique, "", "", false)
	}()
}
