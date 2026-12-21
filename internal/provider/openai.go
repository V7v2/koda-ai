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

// OpenAIAdapter implements ProviderAdapter for OpenAI's Chat Completions SSE API.
type OpenAIAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewOpenAIAdapter(apiKey, baseURL string, client *http.Client) *OpenAIAdapter {
	return &OpenAIAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "gpt-4.1",
				ProviderID:  "chatgpt",
				DisplayName: "GPT-4.1",
				Description: "Lead software engineering, programming & code synthesis model.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 128000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "gpt-4o",
				ProviderID:  "chatgpt",
				DisplayName: "GPT-4o",
				Description: "High-intelligence multimodal flagship model with tool calling and vision.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "standard",
					MaxContextTokens: 128000,
					MaxOutputTokens:  16384,
				},
			},
			{
				ID:          "o3-mini",
				ProviderID:  "chatgpt",
				DisplayName: "o3-mini (Reasoning)",
				Description: "Specialized STEM & code reasoning model with transparent chain-of-thought.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  100000,
				},
			},
			{
				ID:          "gpt-4.1-mini",
				ProviderID:  "chatgpt",
				DisplayName: "GPT-4.1 Mini",
				Description: "Fast, low-latency model with 1M context window and tool calling.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 1047576,
					MaxOutputTokens:  32768,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account API key.
func (a *OpenAIAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *OpenAIAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or use primary login."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live HTTPS streaming."
	}
	return domain.ProviderInfo{
		ID:                 "chatgpt",
		Name:               "ChatGPT",
		Badge:              "FLAGSHIP AI",
		Description:        "OpenAI ChatGPT Chat Completions API with multimodal vision and reasoning.",
		EnvKeyName:         "OPENAI_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *OpenAIAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

type openAIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatRequest struct {
	Model         string               `json:"model"`
	Messages      []openAIChatMessage  `json:"messages"`
	Stream        bool                 `json:"stream"`
	StreamOptions *openAIStreamOptions `json:"stream_options,omitempty"`
}

type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details,omitempty"`
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage,omitempty"`
}

type openAIStreamError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func (a *OpenAIAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if _, ok := a.SupportsModel(req.ModelID); !ok {
		return false, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
	}
	if a.apiKey == "" {
		return false, fmt.Errorf("%w: set OPENAI_API_KEY in the server environment or .env to use OpenAI (%s)", ErrCredentialsMissing, req.ModelID)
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

	payload, err := json.Marshal(openAIChatRequest{
		Model:         req.ModelID,
		Messages:      msgs,
		Stream:        true,
		StreamOptions: &openAIStreamOptions{IncludeUsage: true},
	})
	if err != nil {
		return false, fmt.Errorf("encode openai request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("openai request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("openai upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	const (
		initialScanBufSize  = 64 * 1024
		maxScannerLineBytes = 4 * 1024 * 1024 // 4 MB maximum single SSE line limit
	)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := make([]byte, initialScanBufSize)
	scanner.Buffer(scanBuf, maxScannerLineBytes)
	currentEvent := ""
	var capturedUsage *openAIUsage
	var generatedChars int64

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			if req.OnUsage != nil {
				a.reportUsageFallback(req, generatedChars, capturedUsage)
			}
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
		if data == "[DONE]" {
			break
		}

		var errPayload openAIStreamError
		if err := json.Unmarshal([]byte(data), &errPayload); err == nil && errPayload.Error.Message != "" {
			errType := errPayload.Error.Type
			if errType == "" {
				errType = "stream_error"
			}
			return false, fmt.Errorf("openai stream error (%s): %s", errType, errPayload.Error.Message)
		}
		if currentEvent == "error" {
			return false, fmt.Errorf("openai stream error event: %s", data)
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			capturedUsage = chunk.Usage
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				generatedChars += int64(len(c.Delta.Content))
				if err := onDelta(c.Delta.Content); err != nil {
					return false, err
				}
			}
		}
	}
	if req.OnUsage != nil {
		a.reportUsageFallback(req, generatedChars, capturedUsage)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("read openai stream: %w", err)
	}
	return false, nil
}

func (a *OpenAIAdapter) reportUsageFallback(req CompletionRequest, generatedChars int64, captured *openAIUsage) {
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

	// Honest reconciliation policy when provider usage is omitted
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

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by OpenAI API.
// It issues a lightweight metadata query (GET /v1/models) to verify credentials without generating tokens.
func (a *OpenAIAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("openai api key is missing; configure in Account Center or OPENAI_API_KEY")
	}

	endpoint := "https://api.openai.com/v1/models"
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
		return fmt.Errorf("openai connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("openai API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
