package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
)

// ProviderRequest encapsulates provider-neutral completion inputs.
type ProviderRequest struct {
	ProviderID        string
	ModelID           string
	SystemPrompt      string
	Messages          []domain.Message
	MaxTokens         int
	Stream            bool
	NoSandboxFallback bool
	AdapterOverride   provider.ProviderAdapter
	OnDelta           func(chunk string) error
	OnUsage           func(usage provider.TokenUsage)
}

// ProviderResponse is the normalized output of an AI provider call.
type ProviderResponse struct {
	ProviderID  string              `json:"providerId"`
	ModelID     string              `json:"modelId"`
	Content     string              `json:"content"`
	Usage       provider.TokenUsage `json:"usage"`
	Simulated   bool                `json:"simulated"`
	DurationMs  int64               `json:"durationMs"`
	CompletedAt time.Time           `json:"completedAt"`
}

// UnifiedProviderAPI coordinates provider adapters and handles resilient fallbacks.
type UnifiedProviderAPI struct {
	registry     *provider.Registry
	capabilities *CapabilityRegistry
}

// NewUnifiedProviderAPI constructs a unified provider API facade.
func NewUnifiedProviderAPI(reg *provider.Registry, caps *CapabilityRegistry) *UnifiedProviderAPI {
	return &UnifiedProviderAPI{
		registry:     reg,
		capabilities: caps,
	}
}

// ExecuteTurn dispatches a completion request with fallback handling.
func (upa *UnifiedProviderAPI) ExecuteTurn(ctx context.Context, req ProviderRequest) (*ProviderResponse, error) {
	start := time.Now()

	// 1. Check primary adapter (use override if provided, e.g. user-supplied AiRouter or BYOK key)
	var adapter provider.ProviderAdapter
	var err error
	if req.AdapterOverride != nil {
		adapter = req.AdapterOverride
	} else {
		adapter, err = upa.registry.GetAdapter(req.ProviderID)
	}
	if err != nil {
		if req.NoSandboxFallback {
			return nil, err
		}
		return upa.fallbackExecution(ctx, req, err)
	}

	var capturedUsage provider.TokenUsage
	var collected strings.Builder

	completionReq := provider.CompletionRequest{
		ProviderID:   req.ProviderID,
		ModelID:      req.ModelID,
		SystemPrompt: req.SystemPrompt,
		Messages:     req.Messages,
		OnUsage: func(u provider.TokenUsage) {
			capturedUsage = u
			if req.OnUsage != nil {
				req.OnUsage(u)
			}
		},
	}

	deltaHandler := func(chunk string) error {
		collected.WriteString(chunk)
		if req.OnDelta != nil {
			return req.OnDelta(chunk)
		}
		return nil
	}

	simulated, err := adapter.StreamCompletion(ctx, completionReq, deltaHandler)
	if err != nil {
		if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			upa.capabilities.SetProviderHealth(req.ProviderID, false)
		}
		if req.NoSandboxFallback {
			return nil, err
		}
		return upa.fallbackExecution(ctx, req, err)
	}

	upa.capabilities.SetProviderHealth(req.ProviderID, true)

	return &ProviderResponse{
		ProviderID:  req.ProviderID,
		ModelID:     req.ModelID,
		Content:     collected.String(),
		Usage:       capturedUsage,
		Simulated:   simulated,
		DurationMs:  time.Since(start).Milliseconds(),
		CompletedAt: time.Now().UTC(),
	}, nil
}

func (upa *UnifiedProviderAPI) fallbackExecution(ctx context.Context, req ProviderRequest, origErr error) (*ProviderResponse, error) {
	sandboxAdapter, err := upa.registry.GetAdapter("sandbox")
	if err != nil {
		return nil, fmt.Errorf("primary provider failed (%w) and sandbox unavailable: %v", origErr, err)
	}

	var collected strings.Builder
	compReq := provider.CompletionRequest{
		ProviderID:   "sandbox",
		ModelID:      "koda-sandbox-v1",
		SystemPrompt: req.SystemPrompt,
		Messages:     req.Messages,
	}

	deltaHandler := func(chunk string) error {
		collected.WriteString(chunk)
		if req.OnDelta != nil {
			return req.OnDelta(chunk)
		}
		return nil
	}

	_, sErr := sandboxAdapter.StreamCompletion(ctx, compReq, deltaHandler)
	if sErr != nil {
		return nil, fmt.Errorf("fallback failed: %w (original error: %v)", sErr, origErr)
	}

	return &ProviderResponse{
		ProviderID: "sandbox",
		ModelID:    "koda-sandbox-v1",
		Content:    collected.String(),
		Usage: provider.TokenUsage{
			InputTokens:  int64(len(req.SystemPrompt) / 4),
			OutputTokens: int64(collected.Len() / 4),
			TotalTokens:  int64((len(req.SystemPrompt) + collected.Len()) / 4),
			Reconciled:   true,
		},
		Simulated:   true,
		DurationMs:  15,
		CompletedAt: time.Now().UTC(),
	}, nil
}
