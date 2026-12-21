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

// GrokAdapter implements ProviderAdapter for xAI's Grok API (/v1/chat/completions).
type GrokAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewGrokAdapter(apiKey, baseURL string, client *http.Client) *GrokAdapter {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://api.x.ai/v1"
	}
	return &GrokAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "grok-3",
				ProviderID:  "grok",
				DisplayName: "Grok 3",
				Description: "xAI flagship reasoning model with high compute capability and 131K context.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 131072,
					MaxOutputTokens:  16384,
				},
			},
			{
				ID:          "grok-2",
				ProviderID:  "grok",
				DisplayName: "Grok 2",
				Description: "High-performance multimodal intelligence with low latency.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "standard",
					MaxContextTokens: 131072,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account credential.
func (a *GrokAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *GrokAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or use primary login."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live Grok completions."
	}
	return domain.ProviderInfo{
		ID:                 "grok",
		Name:               "Grok",
		Badge:              "xAI REASONING",
		Description:        "xAI Grok real-time multimodal intelligence API.",
		EnvKeyName:         "GROK_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *GrokAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

func (a *GrokAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if a.apiKey == "" {
		return false, ErrCredentialsMissing
	}

	modelSpec, ok := a.SupportsModel(req.ModelID)
	if !ok {
		return false, fmt.Errorf("%w: %s for Grok", ErrModelNotFound, req.ModelID)
	}

	var chatMessages []openAIChatMessage

	var sysParts []string
	if strings.TrimSpace(req.SystemPrompt) != "" {
		sysParts = append(sysParts, req.SystemPrompt)
	}
	if len(req.PinnedContext) > 0 {
		var ctxSb strings.Builder
		ctxSb.WriteString("## Pinned Project Context (Verified Knowledge)\n")
		for _, item := range req.PinnedContext {
			ctxSb.WriteString(fmt.Sprintf("### %s (%s)\n%s\n\n", item.Title, item.Kind, item.Content))
		}
		sysParts = append(sysParts, ctxSb.String())
	}
	if len(sysParts) > 0 {
		chatMessages = append(chatMessages, openAIChatMessage{
			Role:    "system",
			Content: strings.Join(sysParts, "\n\n"),
		})
	}

	for _, msg := range req.Messages {
		role := "user"
		if msg.Role == domain.RoleAssistant {
			role = "assistant"
		}
		chatMessages = append(chatMessages, openAIChatMessage{
			Role:    role,
			Content: msg.Content,
		})
	}

	payload := map[string]any{
		"model":       modelSpec.ID,
		"messages":    chatMessages,
		"stream":      true,
		"max_tokens":  modelSpec.Capabilities.MaxOutputTokens,
		"temperature": 0.3,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("marshal grok payload: %w", err)
	}

	endpoint := a.baseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, fmt.Errorf("build grok request: %w", err)
	}

	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("execute grok http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("grok api error (status %d): %s", resp.StatusCode, string(errBody))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		default:
		}

		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if strings.TrimSpace(data) == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if err := onDelta(chunk.Choices[0].Delta.Content); err != nil {
				return false, err
			}
		}
	}

	if err := scanner.Err(); err != nil && err != io.EOF {
		return false, fmt.Errorf("stream read error: %w", err)
	}

	return false, nil
}

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by xAI API.
// It issues a lightweight metadata query (GET /v1/models) to verify credentials without generating tokens.
func (a *GrokAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("grok api key is missing; configure in Account Center or GROK_API_KEY")
	}

	endpoint := "https://api.x.ai/v1/models"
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
		return fmt.Errorf("xai connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("grok API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
