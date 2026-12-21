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

// MistralAdapter implements ProviderAdapter for Mistral AI's official Chat Completions SSE API.
type MistralAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
	models  []domain.ModelSpec
}

func NewMistralAdapter(apiKey, baseURL string, client *http.Client) *MistralAdapter {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://api.mistral.ai/v1"
	}
	return &MistralAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		client:  client,
		models: []domain.ModelSpec{
			{
				ID:          "mistral-large-latest",
				ProviderID:  "mistral",
				DisplayName: "Mistral Large",
				Description: "Mistral AI flagship reasoning and multilingual model with 128k context.",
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
				ID:          "codestral-latest",
				ProviderID:  "mistral",
				DisplayName: "Codestral",
				Description: "Mistral AI state-of-the-art coding and fill-in-the-middle model with 256k context.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "fast",
					MaxContextTokens: 256000,
					MaxOutputTokens:  8192,
				},
			},
			{
				ID:          "mistral-small-latest",
				ProviderID:  "mistral",
				DisplayName: "Mistral Small",
				Description: "Lightweight, ultra-fast model for low-latency conversational tasks.",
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
func (a *MistralAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	cp.apiKey = strings.TrimSpace(apiKey)
	return &cp
}

func (a *MistralAdapter) Info() domain.ProviderInfo {
	configured := a.apiKey != ""
	status := domain.VerificationMissingCredentials
	note := "Federated session ready. Link account or enter Mistral API key."
	if configured {
		status = domain.VerificationConfiguredReady
		note = "Active session connected. Ready for live Mistral completions."
	}
	return domain.ProviderInfo{
		ID:                 "mistral",
		Name:               "Mistral",
		Badge:              "MISTRAL AI",
		Description:        "Mistral AI La Plateforme official Chat Completions API.",
		EnvKeyName:         "MISTRAL_API_KEY",
		EndpointHost:       a.baseURL,
		AuthConfigured:     configured,
		ImplementationMode: domain.ModeLiveHTTP,
		VerificationStatus: status,
		StatusNote:         note,
		Models:             a.models,
	}
}

func (a *MistralAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

type mistralChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type mistralChatRequest struct {
	Model    string               `json:"model"`
	Messages []mistralChatMessage `json:"messages"`
	Stream   bool                 `json:"stream"`
}

func (a *MistralAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if _, ok := a.SupportsModel(req.ModelID); !ok {
		return false, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
	}
	if a.apiKey == "" {
		return false, fmt.Errorf("%w: set MISTRAL_API_KEY in server environment or Account Center to use Mistral (%s)", ErrCredentialsMissing, req.ModelID)
	}

	var msgs []mistralChatMessage
	if req.SystemPrompt != "" {
		msgs = append(msgs, mistralChatMessage{Role: "system", Content: req.SystemPrompt})
	}
	for _, m := range req.Messages {
		role := string(m.Role)
		if role != "system" && role != "user" && role != "assistant" {
			role = "user"
		}
		msgs = append(msgs, mistralChatMessage{Role: role, Content: m.Content})
	}

	reqBody := mistralChatRequest{
		Model:    req.ModelID,
		Messages: msgs,
		Stream:   true,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return false, fmt.Errorf("marshal mistral request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/chat/completions", a.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return false, fmt.Errorf("create mistral request: %w", err)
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
		return false, fmt.Errorf("execute mistral http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("mistral api error (status %d): %s", resp.StatusCode, string(errBody))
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

// ValidateKey checks whether the provided API key (or configured key if empty) is accepted by Mistral API.
// It issues a lightweight metadata query (GET /v1/models) to verify credentials without generating tokens.
func (a *MistralAdapter) ValidateKey(ctx context.Context, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = a.apiKey
	}
	if key == "" {
		return errors.New("mistral api key is missing; configure in Account Center or MISTRAL_API_KEY")
	}

	endpoint := "https://api.mistral.ai/v1/models"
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
		return fmt.Errorf("mistral connection failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("mistral API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}
