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

// DeepSeekAdapter implements ProviderAdapter for DeepSeek's OpenAI-compatible API (/chat/completions).
type DeepSeekAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewDeepSeekAdapter(apiKey, baseURL string, client *http.Client) *DeepSeekAdapter {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://api.deepseek.com"
	}
	return &DeepSeekAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "deepseek-v4.1-flash-1017",
				ProviderID:  "deepseek",
				DisplayName: "DeepSeek V4.1 Flash",
				Description: "Deep mathematical reasoning, algorithms & formal logic model.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "deepseek-reasoner",
				ProviderID:  "deepseek",
				DisplayName: "DeepSeek R1 (Reasoner)",
				Description: "Open-weight deep reasoning model with transparent chain-of-thought and math proofs.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      false,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 64000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "deepseek-chat",
				ProviderID:  "deepseek",
				DisplayName: "DeepSeek V3",
				Description: "Fast, versatile conversational model for general development and architecture tasks.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 64000,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account credential.
func (a *DeepSeekAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *DeepSeekAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or use primary login."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live DeepSeek completions."
	}
	return domain.ProviderInfo{
		ID:                 "deepseek",
		Name:               "DeepSeek",
		Badge:              "OPEN REASONING",
		Description:        "DeepSeek R1 and V3 reasoning models with chain-of-thought streaming.",
		EnvKeyName:         "DEEPSEEK_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *DeepSeekAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

func (a *DeepSeekAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if a.apiKey == "" {
		return false, ErrCredentialsMissing
	}

	modelSpec, ok := a.SupportsModel(req.ModelID)
	if !ok {
		return false, fmt.Errorf("%w: %s for DeepSeek", ErrModelNotFound, req.ModelID)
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
		"model":          modelSpec.ID,
		"messages":       chatMessages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"max_tokens":     modelSpec.Capabilities.MaxOutputTokens,
		"temperature":    0.2,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("marshal deepseek payload: %w", err)
	}

	endpoint := a.baseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, fmt.Errorf("build deepseek request: %w", err)
	}

	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("execute deepseek http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("deepseek api error (status %d): %s", resp.StatusCode, string(errBody))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var generatedChars int64
	var inTok, outTok, totalTok, cachedTok int64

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
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int64 `json:"prompt_tokens"`
				CompletionTokens    int64 `json:"completion_tokens"`
				TotalTokens         int64 `json:"total_tokens"`
				PromptTokensDetails struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			inTok = chunk.Usage.PromptTokens
			outTok = chunk.Usage.CompletionTokens
			totalTok = chunk.Usage.TotalTokens
			cachedTok = chunk.Usage.PromptTokensDetails.CachedTokens
		}
		if len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta
			toEmit := delta.Content
			if toEmit == "" && delta.ReasoningContent != "" {
				toEmit = delta.ReasoningContent
			}
			if toEmit != "" {
				generatedChars += int64(len(toEmit))
				if err := onDelta(toEmit); err != nil {
					reportOpenAICompatUsage(req, generatedChars, inTok, outTok, totalTok, cachedTok)
					return false, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil && err != io.EOF {
		return false, fmt.Errorf("stream read error: %w", err)
	}

	reportOpenAICompatUsage(req, generatedChars, inTok, outTok, totalTok, cachedTok)
	return false, nil
}

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by DeepSeek API.
// It issues a lightweight metadata query (GET /models) to verify credentials without generating tokens.
func (a *DeepSeekAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("deepseek api key is missing; configure in Account Center")
	}

	endpoint := "https://api.deepseek.com/models"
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
		return fmt.Errorf("deepseek connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("deepseek API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
