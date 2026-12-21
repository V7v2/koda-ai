package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"kodadev.in/koda/internal/domain"
)

const DefaultAiRouterBaseURL = "https://airouter.one/v1"

// AiRouterAdapter implements ProviderAdapter for AiRouter and OpenAI-compatible multi-model gateways.
type AiRouterAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

// NormalizeAiRouterBaseURL normalizes a user-supplied router base URL and defaults to DefaultAiRouterBaseURL.
func NormalizeAiRouterBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return DefaultAiRouterBaseURL
	}
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, "/chat/completions")
	u = strings.TrimRight(u, "/")
	if u == "" {
		return DefaultAiRouterBaseURL
	}
	return u
}

func NewAiRouterAdapter(apiKey, baseURL string, client *http.Client) *AiRouterAdapter {
	if client == nil {
		client = DefaultStreamingHTTPClient()
	}
	return &AiRouterAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: NormalizeAiRouterBaseURL(baseURL),
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "sonar-pro",
				ProviderID:  "airouter",
				DisplayName: "Sonar Pro (via AiRouter)",
				Description: "Live web-grounded research via Perplexity Sonar Pro on AiRouter.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "standard",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-haiku-5.5",
				ProviderID:  "airouter",
				DisplayName: "Claude Haiku 5.5 (via AiRouter)",
				Description: "Design, aesthetic styling & creative UI via Anthropic Claude Haiku 5.5 on AiRouter.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gemini-3.5-flash",
				ProviderID:  "airouter",
				DisplayName: "Gemini 3.5 Flash (via AiRouter)",
				Description: "High-speed conversational dialogue & classification via Google Gemini 3.5 Flash on AiRouter.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 1048576,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gpt-4.1",
				ProviderID:  "airouter",
				DisplayName: "GPT-4.1 (via AiRouter)",
				Description: "Programming, coding & full software engineering via OpenAI GPT-4.1 on AiRouter.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "deepseek-v4.1-flash-1017",
				ProviderID:  "airouter",
				DisplayName: "DeepSeek V4.1 Flash (via AiRouter)",
				Description: "Mathematical proofs, deep logic & algorithmic reasoning via DeepSeek V4.1 Flash on AiRouter.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific AiRouter API key.
func (a *AiRouterAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

// WithBaseURL returns a copy of the adapter configured with a specific base URL.
func (a *AiRouterAdapter) WithBaseURL(baseURL string) *AiRouterAdapter {
	cp := *a
	cp.baseURL = NormalizeAiRouterBaseURL(baseURL)
	return &cp
}

func (a *AiRouterAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Enter your AiRouter API key to unlock all models."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "AiRouter API key connected. Multi-model task routing active."
	}
	return domain.ProviderInfo{
		ID:                 "airouter",
		Name:               "AiRouter",
		Badge:              "UNIFIED ROUTER",
		Description:        "Single API key gateway for GPT-4o, Claude, Gemini, DeepSeek, and more.",
		EnvKeyName:         "AIROUTER_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

// SupportsModel accepts any non-empty model ID so AiRouter can execute any model chosen by the backend router.
func (a *AiRouterAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return domain.ModelSpec{}, false
	}
	for _, m := range a.models {
		if m.ID == id {
			return m, true
		}
	}
	return domain.ModelSpec{
		ID:          id,
		ProviderID:  "airouter",
		DisplayName: id,
		Capabilities: domain.Capabilities{
			Streaming:        true,
			ToolCalling:      true,
			SystemPrompt:     true,
			MaxContextTokens: 128000,
			MaxOutputTokens:  8192,
		},
	}, true
}

func (a *AiRouterAdapter) resolveUpstreamModelID(modelID string) string {
	id := strings.TrimSpace(modelID)
	if strings.Contains(id, "/") {
		return id
	}
	// Strict canonical mappings for the 5 permitted KIO models
	canonicalMap := map[string]string{
		"gemini-3.5-flash":         "google/gemini-3.5-flash",
		"claude-haiku-5.5":         "anthropic/claude-haiku-5.5",
		"gpt-4.1":                  "openai/gpt-4.1",
		"deepseek-v4.1-flash-1017": "deepseek/deepseek-v4.1-flash-1017",
		"sonar-pro":                "perplexity/sonar-pro",
	}
	if mapped, ok := canonicalMap[id]; ok {
		return mapped
	}
	lowerID := strings.ToLower(id)
	switch {
	case strings.HasPrefix(lowerID, "gpt-") || strings.HasPrefix(lowerID, "o1") || strings.HasPrefix(lowerID, "o3") || strings.HasPrefix(lowerID, "o4"):
		return "openai/" + id
	case strings.HasPrefix(lowerID, "claude-"):
		return "anthropic/" + id
	case strings.HasPrefix(lowerID, "gemini-"):
		return "google/" + id
	case strings.HasPrefix(lowerID, "deepseek-"):
		return "deepseek/" + id
	case strings.HasPrefix(lowerID, "sonar"):
		return "perplexity/" + id
	}
	return id
}

// ValidateKey verifies an AiRouter API key against the configured router's /models endpoint.
func (a *AiRouterAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return fmt.Errorf("%w: AiRouter API key is required", ErrCredentialsMissing)
	}
	if !strings.HasPrefix(key, "sk-") && !strings.HasPrefix(key, "air-") {
		return fmt.Errorf("invalid API key format: AiRouter keys must start with 'sk-' or 'air-'")
	}
	upstreamBase := a.baseURL
	if (upstreamBase == "" || upstreamBase == DefaultAiRouterBaseURL) && strings.HasPrefix(key, "sk-air-") {
		upstreamBase = "https://api.airouter.in/v1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstreamBase+"/models", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("airouter connection error: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("airouter rejected API key (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("airouter HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}

func (a *AiRouterAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if strings.TrimSpace(req.ModelID) == "" {
		return false, fmt.Errorf("%w: empty model ID", ErrModelNotFound)
	}
	if a.apiKey == "" {
		return false, fmt.Errorf("%w: connect your AiRouter API key in API Keys settings or set AIROUTER_API_KEY", ErrCredentialsMissing)
	}

	var msgs []openAIChatMessage
	if strings.TrimSpace(req.SystemPrompt) != "" {
		msgs = append(msgs, openAIChatMessage{
			Role:    "system",
			Content: req.SystemPrompt,
		})
	}
	for _, m := range req.Messages {
		role := string(m.Role)
		if role != "user" && role != "assistant" && role != "system" {
			role = "user"
		}
		msgs = append(msgs, openAIChatMessage{
			Role:    role,
			Content: m.Content,
		})
	}

	upstreamModel := a.resolveUpstreamModelID(req.ModelID)
	payload, err := json.Marshal(openAIChatRequest{
		Model:         upstreamModel,
		Messages:      msgs,
		Stream:        true,
		StreamOptions: &openAIStreamOptions{IncludeUsage: true},
	})
	if err != nil {
		return false, fmt.Errorf("encode airouter request: %w", err)
	}

	upstreamBase := a.baseURL
	if (upstreamBase == "" || upstreamBase == DefaultAiRouterBaseURL) && strings.HasPrefix(a.apiKey, "sk-air-") {
		upstreamBase = "https://api.airouter.in/v1"
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamBase+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("airouter request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("airouter upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	const (
		initialScanBufSize  = 64 * 1024
		maxScannerLineBytes = 4 * 1024 * 1024
	)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := make([]byte, initialScanBufSize)
	scanner.Buffer(scanBuf, maxScannerLineBytes)
	var capturedUsage *openAIUsage
	var generatedChars int64

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			a.reportUsageFallback(req, generatedChars, capturedUsage)
			return false, err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var errObj openAIStreamError
		if json.Unmarshal([]byte(data), &errObj) == nil && errObj.Error.Message != "" {
			return false, fmt.Errorf("airouter error: %s", errObj.Error.Message)
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			capturedUsage = chunk.Usage
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			delta := chunk.Choices[0].Delta.Content
			generatedChars += int64(len(delta))
			if onDelta != nil {
				if err := onDelta(delta); err != nil {
					return false, err
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("airouter stream read error: %w", err)
	}

	a.reportUsageFallback(req, generatedChars, capturedUsage)
	return false, nil
}

func (a *AiRouterAdapter) reportUsageFallback(req CompletionRequest, generatedChars int64, captured *openAIUsage) {
	if req.OnUsage == nil {
		return
	}
	if captured != nil && captured.TotalTokens > 0 {
		var cached int64
		if captured.PromptTokensDetails != nil {
			cached = captured.PromptTokensDetails.CachedTokens
		}
		req.OnUsage(TokenUsage{
			InputTokens:  captured.PromptTokens,
			OutputTokens: captured.CompletionTokens,
			TotalTokens:  captured.TotalTokens,
			CachedTokens: cached,
			Reconciled:   false,
		})
		return
	}
	var promptChars int64 = int64(len(req.SystemPrompt))
	for _, m := range req.Messages {
		promptChars += int64(len(m.Content))
	}
	inEst := (promptChars + 3) / 4
	outEst := (generatedChars + 3) / 4
	req.OnUsage(TokenUsage{
		InputTokens:  inEst,
		OutputTokens: outEst,
		TotalTokens:  inEst + outEst,
		Reconciled:   true,
	})
}
