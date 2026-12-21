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

// AnthropicAdapter implements ProviderAdapter for Anthropic's Messages SSE API (/v1/messages).
type AnthropicAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewAnthropicAdapter(apiKey, baseURL string, client *http.Client) *AnthropicAdapter {
	return &AnthropicAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "claude-haiku-5.5",
				ProviderID:  "claude",
				DisplayName: "Claude Haiku 5.5",
				Description: "UI/UX, visual styling, design architecture & creative frontend model.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-3-7-sonnet-20250219",
				ProviderID:  "claude",
				DisplayName: "Claude 3.7 Sonnet",
				Description: "Hybrid reasoning & deep engineering model with 200K context and tool use.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-3-7-sonnet-latest",
				ProviderID:  "claude",
				DisplayName: "Claude 3.7 Sonnet (Latest)",
				Description: "Hybrid reasoning & deep engineering model with 200K context and tool use.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "deep_reasoning",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-3-5-sonnet-20241022",
				ProviderID:  "claude",
				DisplayName: "Claude 3.5 Sonnet",
				Description: "High-intelligence code generation and multimodal reasoning.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "standard",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-3-5-haiku-20241022",
				ProviderID:  "claude",
				DisplayName: "Claude 3.5 Haiku",
				Description: "Ultra-fast, cost-efficient model for rapid interactive iterations.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "claude-3-5-haiku-latest",
				ProviderID:  "claude",
				DisplayName: "Claude 3.5 Haiku (Latest)",
				Description: "Ultra-fast, cost-efficient model for rapid interactive iterations.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      true,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 200000,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with a specific account API key.
func (a *AnthropicAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *AnthropicAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or use primary login."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live HTTPS streaming."
	}
	return domain.ProviderInfo{
		ID:                 "claude",
		Name:               "Claude",
		Badge:              "HYBRID REASONING",
		Description:        "Anthropic Claude Messages API with extended thinking and vision.",
		EnvKeyName:         "ANTHROPIC_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *AnthropicAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Stream    bool               `json:"stream"`
}

type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Message *struct {
		Usage struct {
			InputTokens     int64 `json:"input_tokens"`
			CacheReadTokens int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message,omitempty"`
	Usage *struct {
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage,omitempty"`
	Delta struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"delta"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (a *AnthropicAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	spec, ok := a.SupportsModel(req.ModelID)
	if !ok {
		return false, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
	}
	if a.apiKey == "" {
		return false, fmt.Errorf("%w: set ANTHROPIC_API_KEY in the server environment or .env to use Anthropic (%s)", ErrCredentialsMissing, req.ModelID)
	}

	var msgs []anthropicMessage
	for _, m := range req.Messages {
		role := "user"
		if m.Role == domain.RoleAssistant {
			role = "assistant"
		}
		msgs = append(msgs, anthropicMessage{
			Role:    role,
			Content: m.Content,
		})
	}
	if len(msgs) == 0 {
		return false, fmt.Errorf("anthropic request requires at least one message")
	}

	payload, err := json.Marshal(anthropicRequest{
		Model:     req.ModelID,
		MaxTokens: spec.Capabilities.MaxOutputTokens,
		System:    req.SystemPrompt,
		Messages:  msgs,
		Stream:    true,
	})
	if err != nil {
		return false, fmt.Errorf("encode anthropic request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/messages", bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	httpReq.Header.Set("x-api-key", a.apiKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("anthropic request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("anthropic upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	const (
		initialScanBufSize  = 64 * 1024
		maxScannerLineBytes = 4 * 1024 * 1024 // 4 MB maximum single SSE line limit
	)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := make([]byte, initialScanBufSize)
	scanner.Buffer(scanBuf, maxScannerLineBytes)
	currentEvent := ""
	var inputTokens int64
	var outputTokens int64
	var cachedTokens int64
	var generatedChars int64

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			if req.OnUsage != nil {
				a.reportUsageFallback(req, generatedChars, inputTokens, outputTokens, cachedTokens)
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
		var ev anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			if currentEvent == "error" {
				return false, fmt.Errorf("anthropic stream error: %s", data)
			}
			continue
		}
		if ev.Type == "message_start" && ev.Message != nil {
			inputTokens = ev.Message.Usage.InputTokens
			cachedTokens = ev.Message.Usage.CacheReadTokens
		}
		if ev.Type == "message_delta" && ev.Usage != nil {
			outputTokens = ev.Usage.OutputTokens
		}
		if ev.Type == "error" || ev.Error.Message != "" || currentEvent == "error" {
			errMsg := ev.Error.Message
			if errMsg == "" {
				errMsg = "stream error from anthropic"
			}
			errType := ev.Error.Type
			if errType == "" {
				errType = "stream_error"
			}
			return false, fmt.Errorf("anthropic stream error (%s): %s", errType, errMsg)
		}
		if ev.Type == "content_block_delta" && ev.Delta.Text != "" {
			generatedChars += int64(len(ev.Delta.Text))
			if err := onDelta(ev.Delta.Text); err != nil {
				return false, err
			}
		}
	}
	if req.OnUsage != nil {
		a.reportUsageFallback(req, generatedChars, inputTokens, outputTokens, cachedTokens)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("read anthropic stream: %w", err)
	}
	return false, nil
}

func (a *AnthropicAdapter) reportUsageFallback(req CompletionRequest, generatedChars int64, inTokens, outTokens, cachedTokens int64) {
	if inTokens > 0 || outTokens > 0 {
		req.OnUsage(TokenUsage{
			InputTokens:  inTokens,
			OutputTokens: outTokens,
			TotalTokens:  inTokens + outTokens,
			CachedTokens: cachedTokens,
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

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by Anthropic API.
// It issues a lightweight metadata query (GET /v1/models) to verify credentials without generating tokens.
func (a *AnthropicAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("anthropic api key is missing; configure in Account Center or ANTHROPIC_API_KEY")
	}

	endpoint := "https://api.anthropic.com/v1/models"
	if a.baseURL != "" {
		endpoint = fmt.Sprintf("%s/models", a.baseURL)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("x-api-key", key)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	httpReq.Header.Set("Accept", "application/json")

	client := a.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("anthropic connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("anthropic API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
