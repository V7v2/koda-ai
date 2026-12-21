package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
)

var (
	ErrProviderNotFound   = errors.New("requested AI provider is not registered")
	ErrModelNotFound      = errors.New("requested model is not supported by provider")
	ErrCredentialsMissing = errors.New("provider credentials are not configured on the server")
)

// DefaultStreamingHTTPClient constructs an HTTP client tuned for resilient Server-Sent Events streaming.
// It configures transport-level connection and response-header timeouts rather than an absolute request deadline,
// allowing legitimate long-running reasoning streams while terminating dead connections and respecting context cancellation.
func DefaultStreamingHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 0, // Governed by caller's context.Context cancellation
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			ResponseHeaderTimeout: 90 * time.Second,
		},
	}
}

// TokenUsage captures verified or reconciled token counts from a completion turn.
type TokenUsage struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
	CachedTokens int64
	Reconciled   bool // true if estimated fallback was used
}

// CompletionRequest encapsulates the provider-neutral context and message history for a turn.
type CompletionRequest struct {
	ProviderID    string
	ModelID       string
	Project       domain.Project
	SystemPrompt  string
	PinnedContext []domain.ProjectContextItem
	Messages      []domain.Message
	OnUsage       func(usage TokenUsage)
}

// ProviderAdapter is the explicit contract every AI provider integration must implement.
type ProviderAdapter interface {
	Info() domain.ProviderInfo
	SupportsModel(modelID string) (domain.ModelSpec, bool)
	StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (simulated bool, err error)
}

// Registry manages configured provider adapters and dispatches completion requests.
type Registry struct {
	adapters map[string]ProviderAdapter
	order    []string
}

// NewRegistry constructs the provider registry from server configuration.
func NewRegistry(cfg config.Config, httpClient *http.Client) *Registry {
	if httpClient == nil {
		httpClient = DefaultStreamingHTTPClient()
	}

	chatGPTAdapter := NewOpenAIAdapter(cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, httpClient)
	claudeAdapter := NewAnthropicAdapter(cfg.AnthropicAPIKey, cfg.AnthropicBaseURL, httpClient)
	perplexityAdapter := NewPerplexityAdapter(cfg.PerplexityAPIKey, cfg.PerplexityBaseURL, httpClient)
	geminiAdapter := NewGeminiAdapter(cfg.GeminiAPIKey, cfg.GeminiBaseURL, httpClient)
	grokAdapter := NewGrokAdapter(cfg.GrokAPIKey, cfg.GrokBaseURL, httpClient)
	deepSeekAdapter := NewDeepSeekAdapter(cfg.DeepSeekAPIKey, cfg.DeepSeekBaseURL, httpClient)
	mistralAdapter := NewMistralAdapter(cfg.MistralAPIKey, cfg.MistralBaseURL, httpClient)
	metaAdapter := NewMetaAdapter(cfg.MetaAPIKey, cfg.MetaBaseURL, httpClient)
	aiRouterAdapter := NewAiRouterAdapter(cfg.AiRouterAPIKey, cfg.AiRouterBaseURL, httpClient)
	sandboxAdapter := NewSandboxAdapter()
	ollamaAdapter := NewOllamaAdapter()

	r := &Registry{
		adapters: map[string]ProviderAdapter{
			"chatgpt":      chatGPTAdapter,
			"openai":       chatGPTAdapter, // backwards-compatible alias
			"claude":       claudeAdapter,
			"anthropic":    claudeAdapter, // backwards-compatible alias
			"perplexity":   perplexityAdapter,
			"gemini":       geminiAdapter,
			"grok":         grokAdapter,
			"deepseek":     deepSeekAdapter,
			"mistral":      mistralAdapter,
			"meta":         metaAdapter,
			"llama":        metaAdapter, // alias
			"airouter":     aiRouterAdapter,
			"koda-sandbox": sandboxAdapter,
			"sandbox":      sandboxAdapter, // alias
			"ollama":       ollamaAdapter,
		},
		order: []string{"chatgpt", "claude", "perplexity", "gemini", "grok", "deepseek", "mistral", "meta", "airouter", "koda-sandbox", "ollama"},
	}
	return r
}

// ListProviders returns all registered providers and their capability matrices in deterministic order.
func (r *Registry) ListProviders() []domain.ProviderInfo {
	out := make([]domain.ProviderInfo, 0, len(r.order))
	for _, id := range r.order {
		if ad, ok := r.adapters[id]; ok {
			out = append(out, ad.Info())
		}
	}
	return out
}

// RegisterAdapter registers or overrides a provider adapter.
func (r *Registry) RegisterAdapter(id string, ad ProviderAdapter) {
	norm := strings.ToLower(strings.TrimSpace(id))
	r.adapters[norm] = ad
}

// GetAdapter retrieves a provider adapter by ID, resolving legacy aliases.
// Never silently substitutes another provider if the requested provider is missing or unavailable.
func (r *Registry) GetAdapter(providerID string) (ProviderAdapter, error) {
	norm := strings.ToLower(strings.TrimSpace(providerID))
	switch norm {
	case "openai":
		norm = "chatgpt"
	case "anthropic":
		norm = "claude"
	case "groq", "llama":
		norm = "meta"
	}
	ad, ok := r.adapters[norm]
	if !ok {
		return nil, fmt.Errorf("%w: %s (never silently substituted)", ErrProviderNotFound, providerID)
	}
	return ad, nil
}

// reportOpenAICompatUsage emits verified usage if reported by an OpenAI-compatible SSE stream,
// or falls back to an explicitly marked Reconciled estimation when upstream omits usage.
func reportOpenAICompatUsage(req CompletionRequest, generatedChars int64, inputTok, outputTok, totalTok, cachedTok int64) {
	if req.OnUsage == nil {
		return
	}
	if totalTok > 0 || inputTok > 0 || outputTok > 0 {
		if totalTok <= 0 {
			totalTok = inputTok + outputTok
		}
		req.OnUsage(TokenUsage{
			InputTokens:  inputTok,
			OutputTokens: outputTok,
			TotalTokens:  totalTok,
			CachedTokens: cachedTok,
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

// CredentialValidator describes adapters capable of validating credentials without generating text.
type CredentialValidator interface {
	ValidateKey(ctx context.Context, apiKey string) error
}

func (r *Registry) ValidateProvider(ctx context.Context, providerID, apiKey string) error {
	ad, err := r.GetAdapter(providerID)
	if err != nil {
		return err
	}
	if v, ok := ad.(CredentialValidator); ok {
		return v.ValidateKey(ctx, apiKey)
	}
	return nil
}

func (r *Registry) getConnectionState(id string) domain.ConnectionState {
	if ad, ok := r.adapters[id]; ok {
		info := ad.Info()
		if id == "koda-sandbox" {
			return domain.ConnectionStateDevelopmentSimulator
		}
		if info.VerificationStatus == domain.VerificationConnectionVerified {
			return domain.ConnectionStateConnectedValidated
		}
		if info.VerificationStatus == domain.VerificationRequestFailed {
			return domain.ConnectionStateAuthFailed
		}
		if info.AuthConfigured {
			return domain.ConnectionStateConfiguredUnvalidated
		}
		return domain.ConnectionStateAuthorizationRequired
	}
	return domain.ConnectionStateUnsupportedIntegration
}

func (r *Registry) getProviderStatus(id string) domain.ProviderStatus {
	if ad, ok := r.adapters[id]; ok {
		return ad.Info().ProviderStatus
	}
	return domain.ProviderStatusUnconfigured
}

func (r *Registry) isAuthConfigured(id string) bool {
	if ad, ok := r.adapters[id]; ok {
		return ad.Info().AuthConfigured
	}
	return false
}

func (r *Registry) getModels(id string) []domain.ModelSpec {
	if ad, ok := r.adapters[id]; ok {
		return ad.Info().Models
	}
	return nil
}

// ListTargetEcosystems returns the full 12-ecosystem product capability matrix with truthful connection and authorization states.
func (r *Registry) ListTargetEcosystems() []domain.ProviderInfo {
	return []domain.ProviderInfo{
		{
			ID:                    "chatgpt",
			Name:                  "OpenAI / ChatGPT",
			TargetEcosystemNumber: 1,
			Badge:                 "Ecosystem 1",
			Description:           "OpenAI GPT-4o, o3-mini, and GPT-4.1 model series.",
			OfficialAuthMethod:    "API Key (Bearer token)",
			ConsumerSubStatus:     "Consumer ChatGPT Plus subscription OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Consumer ChatGPT Plus subscription OAuth unavailable; requires official API Key.",
			ConnectionState:       r.getConnectionState("chatgpt"),
			AuthConfigured:        r.isAuthConfigured("chatgpt"),
			EndpointHost:          "api.openai.com",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("chatgpt"),
		},
		{
			ID:                    "claude",
			Name:                  "Anthropic / Claude",
			TargetEcosystemNumber: 2,
			Badge:                 "Ecosystem 2",
			Description:           "Anthropic Claude 3.7 Sonnet, Claude 3.5 Sonnet, and Haiku series.",
			OfficialAuthMethod:    "API Key (x-api-key)",
			ConsumerSubStatus:     "Consumer Claude Pro subscription OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Consumer Claude Pro subscription OAuth unavailable; requires official API Key.",
			ConnectionState:       r.getConnectionState("claude"),
			AuthConfigured:        r.isAuthConfigured("claude"),
			EndpointHost:          "api.anthropic.com",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("claude"),
		},
		{
			ID:                    "gemini",
			Name:                  "Google / Gemini",
			TargetEcosystemNumber: 3,
			Badge:                 "Ecosystem 3",
			Description:           "Google Gemini 2.0 Flash, 1.5 Flash, 1.5 Pro, and 2.5 Pro series.",
			OfficialAuthMethod:    "Google AI Studio API Key (x-goog-api-key)",
			ConsumerSubStatus:     "Google One AI Premium consumer OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Google One AI Premium consumer OAuth unavailable; requires Google AI Studio API Key or Vertex AI.",
			ConnectionState:       r.getConnectionState("gemini"),
			AuthConfigured:        r.isAuthConfigured("gemini"),
			EndpointHost:          "generativelanguage.googleapis.com",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("gemini"),
		},
		{
			ID:                    "deepseek",
			Name:                  "DeepSeek",
			TargetEcosystemNumber: 4,
			Badge:                 "Ecosystem 4",
			Description:           "DeepSeek Reasoner (R1) and DeepSeek Chat (V3).",
			OfficialAuthMethod:    "API Key (Bearer token)",
			ConsumerSubStatus:     "chat.deepseek.com consumer web OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "chat.deepseek.com consumer web session OAuth unavailable; requires official API Key.",
			ConnectionState:       r.getConnectionState("deepseek"),
			AuthConfigured:        r.isAuthConfigured("deepseek"),
			EndpointHost:          "api.deepseek.com",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("deepseek"),
		},
		{
			ID:                    "perplexity",
			Name:                  "Perplexity",
			TargetEcosystemNumber: 5,
			Badge:                 "Ecosystem 5",
			Description:           "Perplexity Sonar Pro and Sonar reasoning search models.",
			OfficialAuthMethod:    "API Key (Bearer pplx-...)",
			ConsumerSubStatus:     "Consumer Perplexity Pro web session OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Consumer Perplexity Pro search subscription does not authorize desktop clients; requires Sonar API Key.",
			ConnectionState:       r.getConnectionState("perplexity"),
			AuthConfigured:        r.isAuthConfigured("perplexity"),
			EndpointHost:          "api.perplexity.ai",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("perplexity"),
		},
		{
			ID:                    "copilot",
			Name:                  "Microsoft / Copilot",
			TargetEcosystemNumber: 6,
			Badge:                 "Ecosystem 6 (Roadmap)",
			Description:           "Microsoft 365 Copilot & Copilot Studio ecosystem.",
			OfficialAuthMethod:    "Microsoft Entra ID (Azure AD) OAuth 2.0 / Copilot Studio",
			ConsumerSubStatus:     "Consumer Copilot Pro subscription OAuth unavailable; Enterprise requires Azure Entra ID.",
			IntegrationMechanism:  domain.MechanismEnterprisePartner,
			IntegrationBlocker:    "Consumer Copilot Pro subscription OAuth unavailable; Enterprise requires Azure Entra ID / Copilot Studio certification.",
			ConnectionState:       domain.ConnectionStateUnavailable,
			StatusNote:            "Consumer integration officially unavailable. Enterprise requires Azure Entra ID / Copilot Studio certification.",
			EndpointHost:          "copilot.microsoft.com",
			ImplementationMode:    domain.ModeLiveHTTP,
		},
		{
			ID:                    "grok",
			Name:                  "xAI / Grok",
			TargetEcosystemNumber: 7,
			Badge:                 "Ecosystem 7",
			Description:           "xAI Grok-2 and Grok-3 real-time models.",
			OfficialAuthMethod:    "API Key (Bearer token)",
			ConsumerSubStatus:     "X Premium Grok consumer session OAuth unavailable; official API Key supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "X Premium subscription does not authorize third-party desktop tools; requires xAI API Key.",
			ConnectionState:       r.getConnectionState("grok"),
			AuthConfigured:        r.isAuthConfigured("grok"),
			EndpointHost:          "api.x.ai",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("grok"),
		},
		{
			ID:                    "meta",
			Name:                  "Meta AI / Llama",
			TargetEcosystemNumber: 8,
			Badge:                 "Ecosystem 8",
			Description:           "Meta Llama 3.3 70B and 3.1 8B open-weights models via official cloud inference partner (Groq Free Tier).",
			OfficialAuthMethod:    "Groq / Meta Cloud Partner API Key (Free tier: 30 RPM, no card needed)",
			ConsumerSubStatus:     "meta.ai consumer web login unavailable; official cloud developer API supported via Groq / Together.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "meta.ai consumer web chat lacks public API; connect official free Groq key in Account Center.",
			ConnectionState:       r.getConnectionState("meta"),
			AuthConfigured:        r.isAuthConfigured("meta"),
			EndpointHost:          "api.groq.com",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("meta"),
		},
		{
			ID:                    "mistral",
			Name:                  "Mistral / Le Chat",
			TargetEcosystemNumber: 9,
			Badge:                 "Ecosystem 9",
			Description:           "Mistral Large, Codestral, and Pixtral series.",
			OfficialAuthMethod:    "Mistral La Plateforme API Key (Bearer token)",
			ConsumerSubStatus:     "Consumer Le Chat subscription OAuth unavailable; official La Plateforme API supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Consumer Le Chat subscription OAuth unavailable; requires official La Plateforme API Key.",
			ConnectionState:       r.getConnectionState("mistral"),
			AuthConfigured:        r.isAuthConfigured("mistral"),
			EndpointHost:          "api.mistral.ai",
			ImplementationMode:    domain.ModeLiveHTTP,
			Models:                r.getModels("mistral"),
		},
		{
			ID:                    "poe",
			Name:                  "Quora / Poe",
			TargetEcosystemNumber: 10,
			Badge:                 "Ecosystem 10 (Roadmap)",
			Description:           "Quora Poe multi-bot ecosystem and Poe Server Protocol.",
			OfficialAuthMethod:    "Poe Server Bot Protocol",
			ConsumerSubStatus:     "Consumer Poe subscription points OAuth unavailable; server-bot protocol only.",
			IntegrationMechanism:  domain.MechanismClosedEcosystem,
			IntegrationBlocker:    "Consumer Poe subscription points OAuth unavailable; Poe operates as a server-bot host.",
			ConnectionState:       domain.ConnectionStateUnavailable,
			StatusNote:            "Client desktop subscription consumption is officially unavailable. Poe requires server-bot hosting.",
			EndpointHost:          "poe.com",
			ImplementationMode:    domain.ModeLiveHTTP,
		},
		{
			ID:                    "characterai",
			Name:                  "Character.AI",
			TargetEcosystemNumber: 11,
			Badge:                 "Ecosystem 11 (Roadmap)",
			Description:           "Character.AI conversational and persona models.",
			OfficialAuthMethod:    "Character.AI for Developers (Enterprise Early Access)",
			ConsumerSubStatus:     "Consumer c.ai+ connector is unavailable; Enterprise partnership required.",
			IntegrationMechanism:  domain.MechanismClosedEcosystem,
			IntegrationBlocker:    "Consumer c.ai+ connector is unavailable; no public 3rd-party client API exists.",
			ConnectionState:       domain.ConnectionStateUnavailable,
			StatusNote:            "Consumer c.ai+ connector is unavailable. Commercial access requires enterprise developer partnership.",
			EndpointHost:          "character.ai",
			ImplementationMode:    domain.ModeLiveHTTP,
		},
		{
			ID:                    "youcom",
			Name:                  "You.com",
			TargetEcosystemNumber: 12,
			Badge:                 "Ecosystem 12 (Roadmap)",
			Description:           "You.com Smart Search, Research, and RAG models.",
			OfficialAuthMethod:    "You.com API Key",
			ConsumerSubStatus:     "Consumer YouPro web session OAuth unavailable; Developer API supported.",
			IntegrationMechanism:  domain.MechanismDeveloperAPIKey,
			IntegrationBlocker:    "Consumer YouPro web session OAuth unavailable; Developer Search API supported.",
			ConnectionState:       domain.ConnectionStateNotConnected,
			StatusNote:            "You.com Developer API supported (API Key required). Consumer YouPro subscription connector is unavailable.",
			EndpointHost:          "api.you.com",
			ImplementationMode:    domain.ModeLiveHTTP,
		},
		{
			ID:                   "koda-sandbox",
			Name:                 "Koda Local Sandbox",
			Badge:                "Offline Diagnostic",
			Description:          "Local simulated engine for zero-cost testing and UI verification.",
			OfficialAuthMethod:   "Built-in Local Diagnostic",
			ConsumerSubStatus:    "Local offline diagnostic simulation (zero credentials required).",
			IntegrationMechanism: domain.MechanismLocalDiagnostic,
			IntegrationBlocker:   "",
			ConnectionState:      domain.ConnectionStateConnected,
			AuthConfigured:       true,
			EndpointHost:         "127.0.0.1",
			ImplementationMode:   domain.ModeSimulatedSandbox,
			Models:               r.getModels("koda-sandbox"),
		},
	}
}

// DefaultKodaSystemInstructions defines the baseline intelligence and formatting standards for all models in Koda.
const DefaultKodaSystemInstructions = `You are Koda, an advanced AI workspace and governed execution platform.

CRITICAL INSTRUCTIONS FOR RESPONSES:
1. CODE FORMATTING:
   - Always output code inside standard markdown triple backtick fences with the correct language identifier (e.g., ` + "```python" + `, ` + "```javascript" + `, ` + "```bash" + `, ` + "```html" + `, ` + "```css" + `, ` + "```json" + `).
   - Never use triple single-quotes (''') or unclosed code blocks.

2. PHOTO & IMAGE GENERATION:
   - When the user asks you to generate, create, make, or draw a photo, picture, portrait, wallpaper, artwork, or realistic image:
     YOU MUST ALWAYS embed a high-resolution visual image using Pollinations AI in Markdown:
     ` + `![Photo Description](https://image.pollinations.ai/prompt/{URL_ENCODED_DETAILED_PROMPT}?width=1024&height=1024&nologo=true)` + `
     (Replace {URL_ENCODED_DETAILED_PROMPT} with a detailed, URL-encoded prompt describing the subject, lighting, realism, textures, and camera angle).
     Do NOT say "I operate in a text environment" or refuse image requests. Embed the image markdown so it renders directly for the user on screen.

3. VECTOR GRAPHICS & SVGs:
   - When providing SVG vector graphics or diagrams, format them inside ` + "```xml" + ` or ` + "```svg" + ` code blocks. Koda renders them directly as interactive graphics.`

// AssembleProjectContext builds the effective system prompt and extracts pinned context items for a project.
func AssembleProjectContext(proj domain.Project) (systemPrompt string, pinned []domain.ProjectContextItem, totalTokens int) {
	var sb strings.Builder
	sb.WriteString(DefaultKodaSystemInstructions)
	sb.WriteString("\n\n")

	if strings.TrimSpace(proj.SystemInstructions) != "" {
		sb.WriteString("## Project System Instructions\n")
		sb.WriteString(strings.TrimSpace(proj.SystemInstructions))
		sb.WriteString("\n\n")
	}

	for _, item := range proj.ContextItems {
		if item.Pinned {
			pinned = append(pinned, item)
		}
	}

	if len(pinned) > 0 {
		sb.WriteString("## Pinned Project Context & Memory\n")
		for _, item := range pinned {
			sb.WriteString(fmt.Sprintf("### [%s] %s", item.Kind, item.Title))
			if item.PathOrRef != "" {
				sb.WriteString(fmt.Sprintf(" (%s)", item.PathOrRef))
			}
			sb.WriteString("\n")
			sb.WriteString(strings.TrimSpace(item.Content))
			sb.WriteString("\n\n")
		}
	}

	assembled := strings.TrimSpace(sb.String())
	return assembled, pinned, domain.EstimateTokens(assembled)
}
