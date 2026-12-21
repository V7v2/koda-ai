package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/domain"
)

// KeyConfigurable describes adapters that can be cloned with a specific account credential.
type KeyConfigurable interface {
	WithAPIKey(apiKey string) ProviderAdapter
}

// RouteTarget defines an account-model destination in the Omni-Router.
type RouteTarget struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	ProviderID  string `json:"providerId"`
	ModelID     string `json:"modelId"`
	ModelName   string `json:"modelName"`
}

// OmniRouter provides multi-account load balancing, fallback routing, and parallel multi-model dispatch.
type OmniRouter struct {
	registry   *Registry
	federation *auth.FederationManager
}

// NewOmniRouter constructs an OmniRouter instance.
func NewOmniRouter(reg *Registry, fm *auth.FederationManager) *OmniRouter {
	return &OmniRouter{
		registry:   reg,
		federation: fm,
	}
}

// Registry returns the underlying provider registry.
func (r *OmniRouter) Registry() *Registry {
	return r.registry
}

// Federation returns the underlying federation manager.
func (r *OmniRouter) Federation() *auth.FederationManager {
	return r.federation
}

// RouteCompletion routes a turn to the best available account for req.ProviderID, load-balancing if multiple exist.
func (r *OmniRouter) RouteCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, string, error) {
	adapter, err := r.registry.GetAdapter(req.ProviderID)
	if err != nil {
		return false, "", err
	}

	accountID := ""
	if r.federation != nil {
		acc, secret, err := r.federation.GetNextAccount(req.ProviderID)
		if err == nil && acc != nil {
			accountID = acc.ID
			if secret != "" {
				if configurable, ok := adapter.(KeyConfigurable); ok {
					adapter = configurable.WithAPIKey(secret)
				}
			}
		}
	}

	start := time.Now()
	var totalText strings.Builder
	wrappedOnDelta := func(chunk string) error {
		totalText.WriteString(chunk)
		if onDelta != nil {
			return onDelta(chunk)
		}
		return nil
	}

	simulated, err := adapter.StreamCompletion(ctx, req, wrappedOnDelta)
	latency := time.Since(start)

	if r.federation != nil && accountID != "" {
		tokens := domain.EstimateTokens(totalText.String())
		isRateLimit := err != nil && (strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "rate_limit") || strings.Contains(err.Error(), "RESOURCE_EXHAUSTED"))
		r.federation.RecordUsage(accountID, tokens, isRateLimit)
	}

	_ = latency
	return simulated, accountID, err
}

// ListActiveRouteTargets returns all available model targets across all configured accounts.
func (r *OmniRouter) ListActiveRouteTargets() []RouteTarget {
	var targets []RouteTarget

	if r.federation != nil {
		accounts := r.federation.ListAccounts("")
		for _, acc := range accounts {
			if acc.Status != domain.AccountStatusActive {
				continue
			}
			ad, err := r.registry.GetAdapter(acc.ProviderID)
			if err != nil {
				continue
			}
			info := ad.Info()
			for _, m := range info.Models {
				targets = append(targets, RouteTarget{
					AccountID:   acc.ID,
					AccountName: acc.Label,
					ProviderID:  acc.ProviderID,
					ModelID:     m.ID,
					ModelName:   fmt.Sprintf("%s (%s)", m.DisplayName, acc.Label),
				})
			}
		}
	}

	// Fallback to registry default models ONLY if federation is uninitialized (e.g. headless unit tests)
	if r.federation == nil && len(targets) == 0 {
		for _, prov := range r.registry.ListProviders() {
			for _, m := range prov.Models {
				targets = append(targets, RouteTarget{
					AccountID:   "default",
					AccountName: prov.Name,
					ProviderID:  prov.ID,
					ModelID:     m.ID,
					ModelName:   m.DisplayName,
				})
			}
		}
	}

	return targets
}

// DispatchParallel concurrently queries candidate targets with the given prompt.
func (r *OmniRouter) DispatchParallel(ctx context.Context, targets []RouteTarget, prompt string, project domain.Project) ([]domain.ModelContribution, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("no route targets provided for parallel dispatch")
	}

	contributions := make([]domain.ModelContribution, len(targets))
	var wg sync.WaitGroup

	systemPrompt, pinned, _ := AssembleProjectContext(project)

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, tgt RouteTarget) {
			defer wg.Done()

			start := time.Now()
			req := CompletionRequest{
				ProviderID:    tgt.ProviderID,
				ModelID:       tgt.ModelID,
				Project:       project,
				SystemPrompt:  systemPrompt,
				PinnedContext: pinned,
				Messages: []domain.Message{
					{
						Role:    domain.RoleUser,
						Content: prompt,
					},
				},
			}

			var sb strings.Builder
			_, accID, err := r.RouteCompletion(ctx, req, func(chunk string) error {
				sb.WriteString(chunk)
				return nil
			})

			latency := time.Since(start).Milliseconds()
			content := sb.String()
			if err != nil && content == "" {
				content = fmt.Sprintf("[Model dispatch error: %v]", err)
			}

			contributions[idx] = domain.ModelContribution{
				AccountID:     accID,
				ProviderID:    tgt.ProviderID,
				ModelID:       tgt.ModelID,
				ModelName:     tgt.ModelName,
				Content:       content,
				LatencyMs:     latency,
				TokenEstimate: domain.EstimateTokens(content),
			}
		}(i, target)
	}

	wg.Wait()
	return contributions, nil
}
