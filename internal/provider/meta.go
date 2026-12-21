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

	"kodadev.in/koda/internal/domain"
)

// MetaAdapter implements ProviderAdapter for Meta AI Llama 3 models via official cloud inference partners (Groq, Together, vLLM).
// Groq provides a 100% free developer tier (30 RPM, 14,400 RPD) with no credit card required.
type MetaAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewMetaAdapter(apiKey, baseURL string, client *http.Client) *MetaAdapter {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://api.groq.com/openai/v1"
	}
	return &MetaAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "llama-3.3-70b-versatile",
				ProviderID:  "meta",
				DisplayName: "Meta Llama 3.3 70B (Versatile)",
				Description: "Flagship 70B open-weights model by Meta AI, optimized for advanced reasoning, coding, and multi-turn workflows.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "flagship",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "llama-3.1-8b-instant",
				ProviderID:  "meta",
				DisplayName: "Meta Llama 3.1 8B (Instant)",
				Description: "Ultra-fast lightweight open-weights model by Meta AI, ideal for rapid responses, routing, and high-frequency tasks.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account credential.
func (a *MetaAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *MetaAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Enter your free Groq API key (console.groq.com) in Account Center."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live Meta Llama completions."
	}
	return domain.ProviderInfo{
		ID:                 "meta",
		Name:               "Meta AI / Llama",
		Badge:              "OPEN WEIGHTS",
		Description:        "Meta Llama 3 models served via official cloud partner (Groq free tier: 30 RPM, no credit card required).",
		EnvKeyName:         "GROQ_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *MetaAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

func (a *MetaAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if _, ok := a.SupportsModel(req.ModelID); !ok {
		return false, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
	}

	if a.apiKey == "" {
		return false, fmt.Errorf("%w: set GROQ_API_KEY in the server environment or .env to use Meta Llama (%s)", ErrCredentialsMissing, req.ModelID)
	}

	messages := make([]openAIChatMessage, 0, len(req.Messages)+1)
	if req.SystemPrompt != "" {
		messages = append(messages, openAIChatMessage{
			Role:    "system",
			Content: req.SystemPrompt,
		})
	}

	for _, msg := range req.Messages {
		role := string(msg.Role)
		if role == "developer" {
			role = "system"
		}
		if role != "user" && role != "assistant" && role != "system" {
			role = "user"
		}
		messages = append(messages, openAIChatMessage{
			Role:    role,
			Content: msg.Content,
		})
	}

	bodyMap := map[string]any{
		"model":          req.ModelID,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"temperature":    0.7,
	}

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return false, fmt.Errorf("failed to encode request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/chat/completions", a.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, fmt.Errorf("failed to build request: %w", err)
	}

	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	client := a.client
	if client == nil {
		client = http.DefaultClient
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("request to meta cloud endpoint failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("meta/groq returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBytes)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var generatedChars, inTok, outTok, totalTok, cachedTok int64
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			reportOpenAICompatUsage(req, generatedChars, inTok, outTok, totalTok, cachedTok)
			return false, err
		}
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *openAIUsage `json:"usage"`
			XGroq *struct {
				Usage *openAIUsage `json:"usage"`
			} `json:"x_groq"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		var u *openAIUsage
		if chunk.Usage != nil {
			u = chunk.Usage
		} else if chunk.XGroq != nil && chunk.XGroq.Usage != nil {
			u = chunk.XGroq.Usage
		}
		if u != nil && u.TotalTokens > 0 {
			inTok = u.PromptTokens
			outTok = u.CompletionTokens
			totalTok = u.TotalTokens
			if u.PromptTokensDetails != nil {
				cachedTok = u.PromptTokensDetails.CachedTokens
			}
		}

		if len(chunk.Choices) > 0 {
			content := chunk.Choices[0].Delta.Content
			if content != "" {
				generatedChars += int64(len(content))
				if err := onDelta(content); err != nil {
					return false, err
				}
			}
		}
	}

	reportOpenAICompatUsage(req, generatedChars, inTok, outTok, totalTok, cachedTok)

	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("stream read error: %w", err)
	}

	return false, nil
}

// ValidateKey tests the configured or supplied key against the cloud inference endpoint.
// It issues a lightweight metadata query (GET /models) to verify credentials without generating tokens.
func (a *MetaAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("meta / groq api key is missing; configure in Account Center")
	}

	endpoint := "https://api.groq.com/openai/v1/models"
	if a.baseURL != "" {
		endpoint = fmt.Sprintf("%s/models", a.baseURL)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Accept", "application/json")

	client := a.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("meta cloud connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("meta/groq API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
