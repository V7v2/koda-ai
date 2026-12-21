package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kodadev.in/koda/internal/domain"
)

// SandboxAdapter provides a deterministic, explicitly labeled local simulation provider
// for verifying SSE streaming, project context assembly, and tool permission flows offline.
type SandboxAdapter struct {
	models []domain.ModelSpec
	delay  time.Duration
}

func NewSandboxAdapter() *SandboxAdapter {
	return &SandboxAdapter{
		delay: 14 * time.Millisecond,
		models: []domain.ModelSpec{
			{
				ID:          "koda-sandbox-v1",
				ProviderID:  "koda-sandbox",
				DisplayName: "Koda Autonomous Diagnostic Sandbox",
				Description: "Deterministic local diagnostic responder for offline verification.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "diagnostic",
					MaxContextTokens: 32768,
					MaxOutputTokens:  4096,
				},
			},
			{
				ID:          "koda-diagnostic-v1",
				ProviderID:  "koda-sandbox",
				DisplayName: "Koda Local Diagnostic v1 (Simulated)",
				Description: "Deterministic local diagnostic responder that inspects assembled project context and verifies SSE streaming without external network calls.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "diagnostic",
					MaxContextTokens: 32768,
					MaxOutputTokens:  4096,
				},
			},
			{
				ID:          "koda-critic-v1",
				ProviderID:  "koda-sandbox",
				DisplayName: "Koda Adversarial Critic v1",
				Description: "Deterministic adversarial peer reviewer assessing logic, constraints, and hallucinations.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      false,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "critic",
					MaxContextTokens: 32768,
					MaxOutputTokens:  4096,
				},
			},
			{
				ID:          "koda-synthesizer-v1",
				ProviderID:  "koda-sandbox",
				DisplayName: "Koda Consensus Synthesizer v1",
				Description: "Consensus synthesis judge reconciling multi-model perspectives into verified output.",
				Capabilities: domain.Capabilities{
					Streaming:        true,
					ToolCalling:      true,
					VisionInput:      false,
					AudioInput:       false,
					AudioOutput:      false,
					SystemPrompt:     true,
					ReasoningTier:    "consensus_judge",
					MaxContextTokens: 65536,
					MaxOutputTokens:  8192,
				},
			},
		},
	}
}

// WithAPIKey returns a copy of the adapter configured with an account credential.
func (a *SandboxAdapter) WithAPIKey(apiKey string) ProviderAdapter {
	cp := *a
	return &cp
}

func (a *SandboxAdapter) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:                 "koda-sandbox",
		Name:               "Koda Local Sandbox (Simulated)",
		Badge:              "SIMULATED / OFFLINE",
		Description:        "Built-in local diagnostic adapter for verifying Koda streaming, context assembly, and agent tool gates when cloud provider API keys are not set.",
		EnvKeyName:         "(none — local diagnostic mode)",
		EndpointHost:       "loopback://koda-sandbox",
		AuthConfigured:     true,
		ImplementationMode: domain.ModeSimulatedSandbox,
		VerificationStatus: domain.VerificationSimulatedSandbox,
		StatusNote:         "Active offline diagnostic mode. Responses are deterministically synthesized and explicitly labeled as simulated.",
		Models:             a.models,
	}
}

func (a *SandboxAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
	for _, m := range a.models {
		if m.ID == modelID {
			return m, true
		}
	}
	return domain.ModelSpec{}, false
}

func (a *SandboxAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
	if _, ok := a.SupportsModel(req.ModelID); !ok {
		return true, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
	}

	lastUserMsg := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == domain.RoleUser {
			lastUserMsg = req.Messages[i].Content
			break
		}
	}

	var contextTitles []string
	for _, c := range req.PinnedContext {
		contextTitles = append(contextTitles, fmt.Sprintf("`%s` (%s, ~%d tok)", c.Title, c.Kind, c.TokenEstimate))
	}
	contextSummary := "None pinned"
	if len(contextTitles) > 0 {
		contextSummary = strings.Join(contextTitles, ", ")
	}

	var sb strings.Builder

	switch req.ModelID {
	case "koda-critic-v1":
		sb.WriteString("> **[SIMULATED — KODA ADVERSARIAL CRITIC]**\n")
		sb.WriteString("> _Deterministic peer critique assessing logic, boundaries, and validation guarantees._\n\n")
		sb.WriteString("### Adversarial Peer Review\n")
		sb.WriteString(fmt.Sprintf("- **Inspected Prompt**: %q\n", truncatePreview(lastUserMsg, 120)))
		sb.WriteString("- **Risk Assessment**: Moderate · Dependency on unverified upstream inputs.\n")
		sb.WriteString("- **Recommendation**: Verify schema invariants before dispatch and bound retry backoffs.\n")

	case "koda-synthesizer-v1":
		sb.WriteString("> **[SIMULATED — KODA CONSENSUS SYNTHESIZER]**\n")
		sb.WriteString("> _Deterministic multi-perspective synthesis judge._\n\n")
		sb.WriteString("### Synthesized Output\n")
		sb.WriteString(fmt.Sprintf("Based on project context `%s` and supplied constraints, the optimal synthesis prioritizes modular adapter boundaries and honest provider attribution.", req.Project.Name))

	default: // koda-diagnostic-v1
		clean := strings.ToLower(strings.TrimSpace(lastUserMsg))
		clean = strings.TrimRight(clean, "?!.,")

		if strings.Contains(clean, "context") || strings.Contains(clean, "memory") || strings.Contains(clean, "solar system") || strings.Contains(clean, "who are you") || strings.Contains(clean, "what is koda") || strings.Contains(clean, "calculate") {
			sb.WriteString("> **[SIMULATED — KODA LOCAL DIAGNOSTIC SANDBOX]**\n")
		}

		switch {
		case clean == "hello" || clean == "hi" || clean == "hey" || strings.HasPrefix(clean, "hello") || strings.HasPrefix(clean, "hi "):
			sb.WriteString("Hey! How can I help you today?")

		case strings.Contains(clean, "solar system") || strings.Contains(clean, "planets"):
			sb.WriteString("The Solar System consists of our central star, the **Sun**, gravitationally binding eight major planets and billions of smaller celestial objects:\n\n")
			sb.WriteString("- **Terrestrial (Inner) Planets**: **Mercury**, **Venus**, **Earth**, and **Mars** — dense, rocky worlds with solid planetary surfaces.\n")
			sb.WriteString("- **Gas Giants**: **Jupiter** and **Saturn**.\n")
			sb.WriteString("- **Ice Giants**: **Uranus** and **Neptune**.\n")
			sb.WriteString("- **Asteroid & Kuiper Belts**: The main asteroid belt separates Mars and Jupiter, while the distant Kuiper Belt and Oort Cloud harbor dwarf planets and comets.")

		case clean == "who are you" || clean == "what are you" || strings.Contains(clean, "identity") || strings.Contains(clean, "tell me about yourself"):
			sb.WriteString("### Identity & Operating Mode\nI am Koda, an autonomous AI workspace designed to orchestrate multiple external AI providers with persistent project memory and human-in-the-loop tool gates.")

		case clean == "what is koda" || strings.Contains(clean, "about koda") || strings.Contains(clean, "explain koda"):
			sb.WriteString("### About Koda Genesis\nKoda is a sovereign AI workspace and personal operating system engineered to orchestrate external AI providers from a single desktop interface with persistent memory, tool safety gates, and local data sovereignty.")

		case strings.Contains(clean, "context") || strings.Contains(clean, "memory") || strings.Contains(clean, "pinned"):
			sb.WriteString("### Project Context Overview\n")
			sb.WriteString(fmt.Sprintf("- **Active Workspace**: `%s` (`%s`)\n", req.Project.Name, req.Project.ID))
			sb.WriteString(fmt.Sprintf("- **Pinned Items Injected**: %d items\n", len(req.PinnedContext)))
			sb.WriteString(fmt.Sprintf("- **Items List**: %s\n", contextSummary))
			sb.WriteString("- **Token Overhead**: Context items are prepended to model turns to preserve workspace focus.")

		default:
			cleanEcho := strings.TrimRight(strings.TrimSpace(lastUserMsg), ".?!,;:")
			sb.WriteString(fmt.Sprintf("I received: %q. I am currently in offline diagnostic mode. Supported Demonstration Prompts include \"Explain the solar system\", \"Who are you?\", and \"What is Koda?\". To enable live open-ended conversational responses, connect a provider API key in the Account Center.", truncatePreview(cleanEcho, 60)))
		}
	}

	fullText := sb.String()
	words := strings.SplitAfter(fullText, " ")
	for _, w := range words {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		default:
		}
		if err := onDelta(w); err != nil {
			return true, err
		}
		if a.delay > 0 {
			time.Sleep(a.delay)
		}
	}
	return true, nil
}

func truncatePreview(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
