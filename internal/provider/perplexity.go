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

// PerplexityAdapter implements ProviderAdapter for Perplexity's OpenAI-compatible Chat Completions SSE API.
type PerplexityAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewPerplexityAdapter(apiKey, baseURL string, client *http.Client) *PerplexityAdapter {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://api.perplexity.ai"
	}
	if client == nil {
		client = DefaultStreamingHTTPClient()
	}
	return &PerplexityAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "sonar-pro",
				ProviderID:  "perplexity",
				DisplayName: "Sonar Pro",
				Description: "Flagship search-grounded reasoning model with 200K context and citation synthesis.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      false,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "sonar",
				ProviderID:  "perplexity",
				DisplayName: "Sonar",
				Description: "Lightweight, ultra-fast online search model with real-time web retrieval.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      false,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 128000,
					MaxOutputTokens:  4096,
				},
			},
			{
				ID:          "sonar-reasoning-pro",
				ProviderID:  "perplexity",
				DisplayName: "Sonar Reasoning Pro",
				Description: "Chain-of-thought mathematical and analytical search model.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      false,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account credential.
func (a *PerplexityAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *PerplexityAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or use primary login."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live web-grounded completions."
	}
	return domain.ProviderInfo{
		ID:                 "perplexity",
		Name:               "Perplexity",
		Badge:              "SEARCH REASONING",
		Description:        "Perplexity AI Chat Completions with real-time web citation integration.",
		EnvKeyName:         "PERPLEXITY_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *PerplexityAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

func (a *PerplexityAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if a.apiKey == "" {
		return false, ErrCredentialsMissing
	}

	modelSpec, ok := a.SupportsModel(req.ModelID)
	if !ok {
		return false, fmt.Errorf("%w: %s for Perplexity", ErrModelNotFound, req.ModelID)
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
		"temperature": 0.2,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("marshal perplexity payload: %w", err)
	}

	endpoint := a.baseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, fmt.Errorf("build perplexity request: %w", err)
	}

	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("execute perplexity http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("perplexity api error (status %d): %s", resp.StatusCode, string(errBody))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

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
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
				TotalTokens      int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil && req.OnUsage != nil {
			req.OnUsage(TokenUsage{
				InputTokens:  int64(chunk.Usage.PromptTokens),
				OutputTokens: int64(chunk.Usage.CompletionTokens),
				TotalTokens:  int64(chunk.Usage.TotalTokens),
				Reconciled:   false,
			})
		}
		if len(chunk.Choices) > 0 {
			text := chunk.Choices[0].Delta.Content
			if text == "" {
				text = chunk.Choices[0].Message.Content
			}
			if text != "" {
				if err := onDelta(text); err != nil {
					return false, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil && err != io.EOF {
		return false, fmt.Errorf("stream read error: %w", err)
	}

	return false, nil
}

// ValidateKey checks whether the provided API key (or configured key if empty) conforms to Perplexity standards.
func (a *PerplexityAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("perplexity api key is missing; configure in Account Center or PERPLEXITY_API_KEY")
	}
	if !strings.HasPrefix(key, "pplx-") {
		return errors.New("invalid perplexity api key format: key must begin with 'pplx-'")
	}
	if len(key) < 16 {
		return errors.New("invalid perplexity api key: length is too short")
	}
	return nil
}
