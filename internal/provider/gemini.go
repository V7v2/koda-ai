package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"kodadev.in/koda/internal/domain"
)

// GeminiAdapter implements ProviderAdapter for Google Gemini's streamGenerateContent SSE API.
type GeminiAdapter struct {
	mu                 sync.RWMutex
	apiKey             string
	baseURL            string
	client             *http.Client
	models             []domain.ModelSpec
	verificationStatus domain.VerificationStatus
	statusNote         string
}

func NewGeminiAdapter(apiKey, baseURL string, client *http.Client) *GeminiAdapter {
	cleanKey := strings.TrimSpace(apiKey)
	cleanURL := strings.TrimRight(baseURL, "/")
	if cleanURL == "" {
		cleanURL = "https://generativelanguage.googleapis.com/v1beta"
	}

	status := domain.VerificationMissingCredentials
	note := "Not configured: set GEMINI_API_KEY in the server environment or .env file."
	if cleanKey != "" {
		status = domain.VerificationConfiguredReady
		note = "Configured, not yet tested: GEMINI_API_KEY loaded, ready for live streaming."
	}

	return &GeminiAdapter{
		apiKey:             cleanKey,
		baseURL:            cleanURL,
		client:             client,
		verificationStatus: status,
		statusNote:         note,
		models: []domain.ModelSpec{
			{
				ID:          "gemini-3.5-flash",
				ProviderID:  "gemini",
				DisplayName: "Gemini 3.5 Flash",
				Description: "High-speed conversational dialogue, classification & fast reasoning workhorse with 1M context.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       true,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 1048576,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gemini-2.0-flash",
				ProviderID:  "gemini",
				DisplayName: "Gemini 2.0 Flash",
				Description: "Next-gen multimodal workhorse with sub-second response times and 1M context.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       true,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 1048576,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gemini-1.5-flash",
				ProviderID:  "gemini",
				DisplayName: "Gemini 1.5 Flash",
				Description: "Fast, cost-efficient multimodal model optimized for low-latency tasks with 1M context window.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       true,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 1048576,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gemini-1.5-pro",
				ProviderID:  "gemini",
				DisplayName: "Gemini 1.5 Pro",
				Description: "High-reasoning multimodal model with 2M token context window.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       true,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 2097152,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gemini-2.5-pro",
				ProviderID:  "gemini",
				DisplayName: "Gemini 2.5 Pro",
				Description: "1M-token context multimodal & deep reasoning model with native audio/vision input.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       true,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 1048576,
					MaxOutputTokens:  65536,
				},
			},
		},
	}
}

func (a *GeminiAdapter) recordResult(status domain.VerificationStatus, note string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.verificationStatus = status
	a.statusNote = note
}

type geminiListModelsResponse struct {
	Models []struct {
		Name                       string   `json:"name"`
		Version                    string   `json:"version"`
		DisplayName                string   `json:"displayName"`
		Description                string   `json:"description"`
		InputTokenLimit            int      `json:"inputTokenLimit"`
		OutputTokenLimit           int      `json:"outputTokenLimit"`
		SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
	} `json:"models"`
}

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by Google Gemini API.
// It discovers available generation models using the official GET /models catalog endpoint. If /models returns
// 404 (e.g. single-model mock test servers), it falls back to querying metadata for the primary configured model.
func (a *GeminiAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		a.mu.RLock()
		key = a.apiKey
		a.mu.RUnlock()
	}
	if key == "" {
		err := errors.New("gemini api key is missing; configure in Account Center or GEMINI_API_KEY")
		a.recordResult(domain.VerificationMissingCredentials, err.Error())
		return err
	}

	client := a.client
	if client == nil {
		client = http.DefaultClient
	}

	// 1. Primary path: Official Gemini catalog query to discover available models
	catalogEndpoint := fmt.Sprintf("%s/models", a.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogEndpoint, nil)
	if err != nil {
		a.recordResult(domain.VerificationRequestFailed, err.Error())
		return err
	}
	httpReq.Header.Set("x-goog-api-key", key)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := client.Do(httpReq)
	if err != nil {
		connErr := fmt.Errorf("gemini connection failed: %w", err)
		a.recordResult(domain.VerificationRequestFailed, connErr.Error())
		return connErr
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		var listResp geminiListModelsResponse
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		if err := json.Unmarshal(bodyBytes, &listResp); err == nil && len(listResp.Models) > 0 {
			var discovered []domain.ModelSpec
			for _, m := range listResp.Models {
				cleanID := strings.TrimPrefix(m.Name, "models/")
				hasGen := false
				for _, method := range m.SupportedGenerationMethods {
					if method == "generateContent" || method == "streamGenerateContent" {
						hasGen = true
						break
					}
				}
				if !hasGen && len(m.SupportedGenerationMethods) > 0 {
					continue
				}
				inputTokens := m.InputTokenLimit
				if inputTokens <= 0 {
					inputTokens = 1048576
				}
				outputTokens := m.OutputTokenLimit
				if outputTokens <= 0 {
					outputTokens = 8192
				}
				displayName := m.DisplayName
				if displayName == "" {
					displayName = cleanID
				}
				reasoningTier := "fast"
				if strings.Contains(cleanID, "pro") {
					reasoningTier = "deep_reasoning"
				}
				discovered = append(discovered, domain.ModelSpec{
					ID:          cleanID,
					ProviderID:  "gemini",
					DisplayName: displayName,
					Description: m.Description,
					Capabilities: domain.Capabilities{
						Streaming:        true,
						ToolCalling:      true,
						VisionInput:      true,
						AudioInput:       true,
						AudioOutput:      false,
						SystemPrompt:     true,
						ReasoningTier:    reasoningTier,
						MaxContextTokens: inputTokens,
						MaxOutputTokens:  outputTokens,
					},
				})
			}
			if len(discovered) > 0 {
				a.mu.Lock()
				a.models = discovered
				a.mu.Unlock()
				note := fmt.Sprintf("Connection verified: Google Gemini API validated successfully (%d generation models discovered).", len(discovered))
				a.recordResult(domain.VerificationConnectionVerified, note)
				return nil
			}
		}
		a.recordResult(domain.VerificationConnectionVerified, "Connection verified: Google Gemini API validated successfully.")
		return nil
	}

	// 2. Fallback check for single-model test stubs or custom proxies returning 404 on /models
	if resp.StatusCode == http.StatusNotFound {
		targetModels := []string{"gemini-3.5-flash", "gemini-2.0-flash"}
		a.mu.RLock()
		if len(a.models) > 0 {
			targetModels = append([]string{a.models[0].ID}, targetModels...)
		}
		a.mu.RUnlock()

		for _, targetModel := range targetModels {
			fallbackEndpoint := fmt.Sprintf("%s/models/%s", a.baseURL, targetModel)
			fallbackReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fallbackEndpoint, nil)
			if err == nil {
				fallbackReq.Header.Set("x-goog-api-key", key)
				fallbackReq.Header.Set("Accept", "application/json")
				fbResp, err := client.Do(fallbackReq)
				if err == nil {
					defer fbResp.Body.Close()
					if fbResp.StatusCode == http.StatusOK {
						a.recordResult(domain.VerificationConnectionVerified, fmt.Sprintf("Connection verified: Google Gemini API validated for model %q.", targetModel))
						return nil
					}
				}
			}
		}
	}

	// 3. Upstream error parsing
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var errPayload geminiStreamError
	var valErr error
	if err := json.Unmarshal(bodyBytes, &errPayload); err == nil && errPayload.Error.Message != "" {
		valErr = fmt.Errorf("gemini API error (HTTP %d, %s): %s", resp.StatusCode, errPayload.Error.Status, errPayload.Error.Message)
	} else {
		valErr = fmt.Errorf("gemini API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	a.recordResult(domain.VerificationRequestFailed, valErr.Error())
	return valErr
}

// WithAPIKey returns a copy of the adapter configured with a specific account API key.
func (a *GeminiAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cleanKey := strings.TrimSpace(apiKey)
	modelsCopy := make([]domain.ModelSpec, len(a.models))
	copy(modelsCopy, a.models)
	cp := &GeminiAdapter{
		apiKey:             cleanKey,
		baseURL:            a.baseURL,
		client:             a.client,
		models:             modelsCopy,
		verificationStatus: a.verificationStatus,
		statusNote:         a.statusNote,
	}
	if cleanKey != "" {
		cp.verificationStatus = domain.VerificationConfiguredReady
		cp.statusNote = "Configured, awaiting live verification: account API key loaded from Vault."
	}
	return cp
}

func (a *GeminiAdapter) Info() domain.ProviderInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()

	configured := a.apiKey != ""
	status := a.verificationStatus
	note := a.statusNote

	if status == "" {
		if configured {
			status = domain.VerificationConfiguredReady
			note = "Configured, awaiting live verification: GEMINI_API_KEY loaded, ready for validation or first live turn."
		} else {
			status = domain.VerificationMissingCredentials
			note = "Not configured: set GEMINI_API_KEY in the server environment or .env file."
		}
	}

	var pStatus domain.ProviderStatus
	var connState domain.ConnectionState

	switch status {
	case domain.VerificationConnectionVerified:
		pStatus = domain.ProviderStatusReady
		connState = domain.ConnectionStateConnected
	case domain.VerificationConfiguredReady:
		pStatus = domain.ProviderStatusConfigured
		connState = domain.ConnectionStateAuthorizationRequired // Configured but not yet verified against live endpoint!
	case domain.VerificationRequestFailed:
		pStatus = domain.ProviderStatusError
		connState = domain.ConnectionStateConnectionFailed
	default:
		pStatus = domain.ProviderStatusUnconfigured
		connState = domain.ConnectionStateAuthorizationRequired
	}

	return domain.ProviderInfo{
		ID:                 "gemini",
		Name:               "Gemini",
		Badge:              "MULTIMODAL AI",
		Description:        "Google Gemini Generative Language API with 1M-2M token context.",
		EnvKeyName:         "GEMINI_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		ProviderStatus:     pStatus,
		ConnectionState:    connState,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *GeminiAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cleanID := strings.TrimSpace(modelID)
	for _, m := range a.models {
		if m.ID == cleanID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	Contents          []geminiContent `json:"contents"`
}

type geminiUsageMetadata struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
}

type geminiStreamResponse struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason,omitempty"`
	} `json:"candidates"`
	UsageMetadata *geminiUsageMetadata `json:"usageMetadata,omitempty"`
}

type geminiStreamError struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

func (a *GeminiAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" {
		a.mu.RLock()
		if len(a.models) > 0 {
			modelID = a.models[0].ID
		}
		a.mu.RUnlock()
	}
	if _, ok := a.SupportsModel(modelID); !ok {
		err := fmt.Errorf("%w: %s", ErrModelNotFound, modelID)
		a.recordResult(domain.VerificationRequestFailed, err.Error())
		return false, err
	}
	if a.apiKey == "" {
		err := fmt.Errorf("%w: set GEMINI_API_KEY in the server environment or .env to use Google Gemini (%s)", ErrCredentialsMissing, modelID)
		a.recordResult(domain.VerificationMissingCredentials, "Not configured: GEMINI_API_KEY is missing.")
		return false, err
	}

	var gReq geminiRequest
	if strings.TrimSpace(req.SystemPrompt) != "" {
		gReq.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: req.SystemPrompt}},
		}
	}
	for _, m := range req.Messages {
		role := "user"
		if m.Role == domain.RoleAssistant {
			role = "model"
		}
		gReq.Contents = append(gReq.Contents, geminiContent{
			Role:  role,
			Parts: []geminiPart{{Text: m.Content}},
		})
	}

	payload, err := json.Marshal(gReq)
	if err != nil {
		encodeErr := fmt.Errorf("encode gemini request: %w", err)
		a.recordResult(domain.VerificationRequestFailed, encodeErr.Error())
		return false, encodeErr
	}

	endpoint := fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", a.baseURL, modelID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		a.recordResult(domain.VerificationRequestFailed, err.Error())
		return false, err
	}
	httpReq.Header.Set("x-goog-api-key", a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	client := a.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		netErr := fmt.Errorf("gemini request failed: %w", err)
		a.recordResult(domain.VerificationRequestFailed, netErr.Error())
		return false, netErr
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		var errPayload geminiStreamError
		var streamErr error
		if err := json.Unmarshal(bodyBytes, &errPayload); err == nil && errPayload.Error.Message != "" {
			status := errPayload.Error.Status
			if status == "" {
				status = fmt.Sprintf("HTTP_%d", resp.StatusCode)
			}
			streamErr = fmt.Errorf("gemini upstream HTTP %d (%s): %s", resp.StatusCode, status, errPayload.Error.Message)
		} else {
			streamErr = fmt.Errorf("gemini upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		}
		a.recordResult(domain.VerificationRequestFailed, streamErr.Error())
		return false, streamErr
	}

	const (
		initialScanBufSize  = 64 * 1024
		maxScannerLineBytes = 4 * 1024 * 1024 // 4 MB maximum single SSE line limit
	)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := make([]byte, initialScanBufSize)
	scanner.Buffer(scanBuf, maxScannerLineBytes)
	currentEvent := ""
	deltaCount := 0
	var capturedUsage *geminiUsageMetadata
	var generatedChars int64

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			if req.OnUsage != nil {
				a.reportUsageFallback(req, generatedChars, capturedUsage)
			}
			a.recordResult(domain.VerificationRequestFailed, err.Error())
			return false, err
		}
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "event:") {
			currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if line == "" {
			currentEvent = ""
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var errPayload geminiStreamError
		if err := json.Unmarshal([]byte(data), &errPayload); err == nil && (errPayload.Error.Message != "" || errPayload.Error.Code != 0) {
			status := errPayload.Error.Status
			if status == "" {
				status = "ERROR"
			}
			streamErr := fmt.Errorf("gemini stream error (%s): %s", status, errPayload.Error.Message)
			a.recordResult(domain.VerificationRequestFailed, streamErr.Error())
			return false, streamErr
		}
		if currentEvent == "error" {
			streamErr := fmt.Errorf("gemini stream error event: %s", data)
			a.recordResult(domain.VerificationRequestFailed, streamErr.Error())
			return false, streamErr
		}
		var chunk geminiStreamResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.UsageMetadata != nil {
			capturedUsage = chunk.UsageMetadata
		}
		for _, cand := range chunk.Candidates {
			for _, part := range cand.Content.Parts {
				if part.Text != "" {
					deltaCount++
					generatedChars += int64(len(part.Text))
					if err := onDelta(part.Text); err != nil {
						a.recordResult(domain.VerificationRequestFailed, err.Error())
						return false, err
					}
				}
			}
		}
	}

	if req.OnUsage != nil {
		a.reportUsageFallback(req, generatedChars, capturedUsage)
	}

	if err := ctx.Err(); err != nil {
		a.recordResult(domain.VerificationRequestFailed, err.Error())
		return false, err
	}
	if err := scanner.Err(); err != nil {
		scanErr := fmt.Errorf("read gemini stream: %w", err)
		a.recordResult(domain.VerificationRequestFailed, scanErr.Error())
		return false, scanErr
	}

	a.recordResult(domain.VerificationConnectionVerified, fmt.Sprintf("Connection verified: successfully received %d chunks from %s", deltaCount, req.ModelID))
	return false, nil
}

func (a *GeminiAdapter) reportUsageFallback(req CompletionRequest, generatedChars int64, captured *geminiUsageMetadata) {
	if captured != nil && captured.TotalTokenCount > 0 {
		req.OnUsage(TokenUsage{
			InputTokens:  captured.PromptTokenCount,
			OutputTokens: captured.CandidatesTokenCount,
			TotalTokens:  captured.TotalTokenCount,
			CachedTokens: captured.CachedContentTokenCount,
			Reconciled:   false,
		})
		return
	}

	inputEst := int64(domain.EstimateTokens(req.SystemPrompt))
	for _, m := range req.Messages {
		inputEst += int64(domain.EstimateTokens(m.Content))
	}
	outputEst := (generatedChars + 3) / 4
	if outputEst < 1 && generatedChars > 0 {
		outputEst = 1
	}
	req.OnUsage(TokenUsage{
		InputTokens:  inputEst,
		OutputTokens: outputEst,
		TotalTokens:  inputEst + outputEst,
		CachedTokens: 0,
		Reconciled:   true,
	})
}
