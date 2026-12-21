package billing

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	LegacyPricingVersion  = "2026.11-v1"
	CurrentPricingVersion = "2026.11-passthrough-v1"
)

// ModelPricing defines exact wholesale provider token pricing rules.
// Rates are stored as integer micro-USD per 1,000,000 tokens (e.g. $0.10/M = 100,000 micro-USD).
// Under Koda's locked cost pass-through policy, MarkupPercent is strictly 0.
type ModelPricing struct {
	Provider            string `json:"provider"`
	Model               string `json:"model"`
	InputCostPerM       int64  `json:"inputCostPerM"`       // micro-USD per 1,000,000 input tokens
	OutputCostPerM      int64  `json:"outputCostPerM"`      // micro-USD per 1,000,000 output tokens
	CachedInputCostPerM int64  `json:"cachedInputCostPerM"` // micro-USD per 1,000,000 cached input tokens
	MarkupPercent       int64  `json:"markupPercent"`       // Strictly 0 under cost pass-through policy
	DefaultMaxOutput    int64  `json:"defaultMaxOutput"`    // Worst-case max output tokens for reservation buffer
	PricingVersion      string `json:"pricingVersion"`
	Active              bool   `json:"active"`
}

// PricingEngine manages versioned wholesale model pricing rules and pure integer pass-through calculations.
type PricingEngine struct {
	mu    sync.RWMutex
	rules map[string]ModelPricing // key: "provider/model"
	fx    *FXSnapshot
}

// NewPricingEngine initializes pass-through pricing rules with no implicit FX assumption.
func NewPricingEngine() *PricingEngine {
	pe := &PricingEngine{
		rules: make(map[string]ModelPricing),
	}
	pe.loadDefaultRules()
	return pe
}

// NewPricingEngineWithFX initializes pass-through pricing rules bound to an explicit FX snapshot.
func NewPricingEngineWithFX(fx *FXSnapshot) *PricingEngine {
	pe := NewPricingEngine()
	pe.SetFXSnapshot(fx)
	return pe
}

// SetFXSnapshot configures the active USD->INR FX snapshot used when converting wholesale USD costs into wallet micro-paise.
func (pe *PricingEngine) SetFXSnapshot(fx *FXSnapshot) {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	if fx == nil {
		pe.fx = nil
		return
	}
	cp := *fx
	pe.fx = &cp
}

// FXSnapshot returns a copy of the configured FX snapshot (including if expired, for observability), or nil if unset.
func (pe *PricingEngine) FXSnapshot() *FXSnapshot {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	if pe.fx == nil {
		return nil
	}
	cp := *pe.fx
	return &cp
}

// ActiveFXSnapshotAt validates and returns the active FX snapshot at the supplied time, failing closed
// if none is set or if it is expired, inactive, future-dated, or malformed.
func (pe *PricingEngine) ActiveFXSnapshotAt(now time.Time) (*FXSnapshot, error) {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	if pe.fx == nil {
		return nil, ErrFXSnapshotRequired
	}
	if err := pe.fx.ValidateForUseAt(now, DefaultMaxFXAge); err != nil {
		return nil, err
	}
	cp := *pe.fx
	return &cp, nil
}

func (pe *PricingEngine) loadDefaultRules() {
	// All wholesale rates in integer micro-USD per 1,000,000 tokens ($1.00 = 1,000,000).
	// Cost pass-through invariant: MarkupPercent is 0 across every model.
	defaults := []ModelPricing{
		// 1. Google Gemini
		{
			Provider:            "gemini",
			Model:               "gemini-2.0-flash",
			InputCostPerM:       100_000, // $0.10 / 1M
			OutputCostPerM:      400_000, // $0.40 / 1M
			CachedInputCostPerM: 25_000,  // $0.025 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "gemini",
			Model:               "gemini-2.5-pro",
			InputCostPerM:       1_250_000, // $1.25 / 1M
			OutputCostPerM:      5_000_000, // $5.00 / 1M
			CachedInputCostPerM: 312_000,   // $0.312 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    8192,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "gemini",
			Model:               "gemini-1.5-pro",
			InputCostPerM:       1_250_000, // $1.25 / 1M
			OutputCostPerM:      5_000_000, // $5.00 / 1M
			CachedInputCostPerM: 312_000,   // $0.312 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "gemini",
			Model:               "gemini-1.5-flash",
			InputCostPerM:       75_000,  // $0.075 / 1M
			OutputCostPerM:      300_000, // $0.30 / 1M
			CachedInputCostPerM: 18_000,  // $0.018 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 2. OpenAI
		{
			Provider:            "openai",
			Model:               "gpt-4o",
			InputCostPerM:       2_500_000,  // $2.50 / 1M
			OutputCostPerM:      10_000_000, // $10.00 / 1M
			CachedInputCostPerM: 1_250_000,  // $1.25 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "openai",
			Model:               "gpt-4o-mini",
			InputCostPerM:       150_000, // $0.15 / 1M
			OutputCostPerM:      600_000, // $0.60 / 1M
			CachedInputCostPerM: 75_000,  // $0.075 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "openai",
			Model:               "o3-mini",
			InputCostPerM:       1_100_000, // $1.10 / 1M
			OutputCostPerM:      4_400_000, // $4.40 / 1M
			CachedInputCostPerM: 550_000,   // $0.55 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 3. Anthropic Claude
		{
			Provider:            "claude",
			Model:               "claude-3-7-sonnet-latest",
			InputCostPerM:       3_000_000,  // $3.00 / 1M
			OutputCostPerM:      15_000_000, // $15.00 / 1M
			CachedInputCostPerM: 300_000,    // $0.30 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "claude",
			Model:               "claude-3-5-haiku-latest",
			InputCostPerM:       800_000,   // $0.80 / 1M
			OutputCostPerM:      4_000_000, // $4.00 / 1M
			CachedInputCostPerM: 80_000,    // $0.08 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 4. Perplexity
		{
			Provider:            "perplexity",
			Model:               "sonar-pro",
			InputCostPerM:       3_000_000,  // $3.00 / 1M
			OutputCostPerM:      15_000_000, // $15.00 / 1M
			CachedInputCostPerM: 1_500_000,  // $1.50 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "perplexity",
			Model:               "sonar",
			InputCostPerM:       1_000_000, // $1.00 / 1M
			OutputCostPerM:      1_000_000, // $1.00 / 1M
			CachedInputCostPerM: 500_000,   // $0.50 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 5. Meta Llama (via Groq / Open Weights Inference)
		{
			Provider:            "meta",
			Model:               "llama-3.3-70b-versatile",
			InputCostPerM:       590_000, // $0.59 / 1M
			OutputCostPerM:      790_000, // $0.79 / 1M
			CachedInputCostPerM: 295_000, // $0.295 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "meta",
			Model:               "llama-3.1-8b-instant",
			InputCostPerM:       50_000, // $0.05 / 1M
			OutputCostPerM:      80_000, // $0.08 / 1M
			CachedInputCostPerM: 25_000, // $0.025 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 6. DeepSeek
		{
			Provider:            "deepseek",
			Model:               "deepseek-chat",
			InputCostPerM:       140_000, // $0.14 / 1M
			OutputCostPerM:      280_000, // $0.28 / 1M
			CachedInputCostPerM: 70_000,  // $0.07 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "deepseek",
			Model:               "deepseek-reasoner",
			InputCostPerM:       550_000,   // $0.55 / 1M
			OutputCostPerM:      2_190_000, // $2.19 / 1M
			CachedInputCostPerM: 140_000,   // $0.14 / 1M
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},

		// 7. Offline Diagnostic Sandbox (0 cost)
		{
			Provider:            "koda-sandbox",
			Model:               "koda-diagnostic-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "koda-sandbox",
			Model:               "koda-critic-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "koda-sandbox",
			Model:               "koda-synthesizer-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "sandbox",
			Model:               "koda-diagnostic-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "sandbox",
			Model:               "koda-critic-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
		{
			Provider:            "sandbox",
			Model:               "koda-synthesizer-v1",
			InputCostPerM:       0,
			OutputCostPerM:      0,
			CachedInputCostPerM: 0,
			MarkupPercent:       0,
			DefaultMaxOutput:    4096,
			PricingVersion:      CurrentPricingVersion,
			Active:              true,
		},
	}

	for _, rule := range defaults {
		rule.MarkupPercent = 0 // Enforce pass-through invariant
		key := strings.ToLower(rule.Provider + "/" + rule.Model)
		pe.rules[key] = rule
	}
}

// GetPricing retrieves pricing rules for a provider/model pair.
// Provider-level and unknown fallbacks also enforce MarkupPercent = 0.
func (pe *PricingEngine) GetPricing(provider, model string) ModelPricing {
	pe.mu.RLock()
	defer pe.mu.RUnlock()

	key := strings.ToLower(provider + "/" + model)
	if rule, ok := pe.rules[key]; ok && rule.Active {
		rule.MarkupPercent = 0
		return rule
	}

	for _, rule := range pe.rules {
		if strings.EqualFold(rule.Provider, provider) && rule.Active {
			rule.MarkupPercent = 0
			return rule
		}
	}

	return ModelPricing{
		Provider:         provider,
		Model:            model,
		InputCostPerM:    1_500_000, // $1.50 / 1M conservative unlisted reservation baseline
		OutputCostPerM:   6_000_000, // $6.00 / 1M
		MarkupPercent:    0,
		DefaultMaxOutput: 4096,
		PricingVersion:   CurrentPricingVersion,
		Active:           true,
	}
}

// CalculateWholesaleCostNanoUSD computes exact wholesale AI provider cost in nano-USD (1 USD = 10^9 nano-USD)
// using pure integer arithmetic with zero markup.
func (pe *PricingEngine) CalculateWholesaleCostNanoUSD(provider, model string, inputTokens, outputTokens, cachedTokens int64) (int64, string, error) {
	if inputTokens < 0 || outputTokens < 0 || cachedTokens < 0 {
		return 0, "", ErrNegativeAmount
	}
	rule := pe.GetPricing(provider, model)
	if rule.InputCostPerM == 0 && rule.OutputCostPerM == 0 {
		return 0, rule.PricingVersion, nil
	}

	regularInput := inputTokens - cachedTokens
	if regularInput < 0 {
		regularInput = 0
	}

	// Rate is micro-USD per 1M tokens -> nano-USD cost = ceil((tokens * rate) / 1000).
	inNano, err := SafeMulDivCeilInt64(regularInput, rule.InputCostPerM, 1_000)
	if err != nil {
		return 0, rule.PricingVersion, fmt.Errorf("input token cost overflow: %w", err)
	}
	cachedNano, err := SafeMulDivCeilInt64(cachedTokens, rule.CachedInputCostPerM, 1_000)
	if err != nil {
		return 0, rule.PricingVersion, fmt.Errorf("cached token cost overflow: %w", err)
	}
	outNano, err := SafeMulDivCeilInt64(outputTokens, rule.OutputCostPerM, 1_000)
	if err != nil {
		return 0, rule.PricingVersion, fmt.Errorf("output token cost overflow: %w", err)
	}

	totalNano, err := SafeAddInt64(inNano, cachedNano)
	if err != nil {
		return 0, rule.PricingVersion, err
	}
	totalNano, err = SafeAddInt64(totalNano, outNano)
	if err != nil {
		return 0, rule.PricingVersion, err
	}
	return totalNano, rule.PricingVersion, nil
}

// CalculateUsageChargeWithFX computes exact pass-through usage charge in wallet micro-paise (0% markup)
// converted from exact provider nano-USD using the provided FXSnapshot.
func (pe *PricingEngine) CalculateUsageChargeWithFX(provider, model string, inputTokens, outputTokens, cachedTokens int64, fx *FXSnapshot) (chargeMicroPaise, wholesaleNanoUSD int64, pricingVersion string, err error) {
	wholesaleNanoUSD, pricingVersion, err = pe.CalculateWholesaleCostNanoUSD(provider, model, inputTokens, outputTokens, cachedTokens)
	if err != nil {
		return 0, 0, pricingVersion, err
	}
	if wholesaleNanoUSD == 0 {
		return 0, 0, pricingVersion, nil
	}
	if fx == nil {
		return 0, wholesaleNanoUSD, pricingVersion, ErrFXSnapshotRequired
	}
	chargeMicroPaise, err = fx.ConvertNanoUSDToMicroPaise(wholesaleNanoUSD)
	if err != nil {
		return 0, wholesaleNanoUSD, pricingVersion, err
	}
	return chargeMicroPaise, wholesaleNanoUSD, pricingVersion, nil
}

// CalculateMaxReservationStrict computes the worst-case pass-through reservation in wallet micro-paise.
func (pe *PricingEngine) CalculateMaxReservationStrict(provider, model string, estimatedPromptTokens int64, fx *FXSnapshot) (int64, error) {
	rule := pe.GetPricing(provider, model)
	if rule.InputCostPerM == 0 && rule.OutputCostPerM == 0 {
		return 0, nil // Free / local sandbox
	}
	if estimatedPromptTokens < 1 {
		estimatedPromptTokens = 1
	}
	maxOutput := rule.DefaultMaxOutput
	if maxOutput < 512 {
		maxOutput = 4096
	}
	if fx == nil {
		var err error
		fx, err = pe.ActiveFXSnapshotAt(time.Now().UTC())
		if err != nil {
			return 0, err
		}
	} else if err := fx.ValidateForUseAt(time.Now().UTC(), DefaultMaxFXAge); err != nil {
		return 0, err
	}
	charge, _, _, err := pe.CalculateUsageChargeWithFX(provider, model, estimatedPromptTokens, maxOutput, 0, fx)
	return charge, err
}

// CalculateMaxReservation computes the worst-case reservation in wallet micro-paise using the active FX snapshot.
// Callers needing explicit FX errors should prefer CalculateMaxReservationStrict.
func (pe *PricingEngine) CalculateMaxReservation(provider, model string, estimatedPromptTokens int64) int64 {
	charge, err := pe.CalculateMaxReservationStrict(provider, model, estimatedPromptTokens, pe.FXSnapshot())
	if err != nil {
		return 0
	}
	return charge
}

// CalculateWholesaleCost returns the wholesale AI provider cost in wallet micro-paise using the active FX snapshot.
func (pe *PricingEngine) CalculateWholesaleCost(provider, model string, inputTokens, outputTokens, cachedTokens int64) int64 {
	charge, _, _, err := pe.CalculateUsageChargeWithFX(provider, model, inputTokens, outputTokens, cachedTokens, pe.FXSnapshot())
	if err != nil {
		return 0
	}
	return charge
}

// CalculateActualCharge computes final zero-markup pass-through consumption in wallet micro-paise.
func (pe *PricingEngine) CalculateActualCharge(provider, model string, inputTokens, outputTokens, cachedTokens int64) (int64, string) {
	charge, _, ver, err := pe.CalculateUsageChargeWithFX(provider, model, inputTokens, outputTokens, cachedTokens, pe.FXSnapshot())
	if err != nil {
		return 0, ver
	}
	return charge, ver
}

// ListAllPricing returns all active zero-markup wholesale model pricing rules.
func (pe *PricingEngine) ListAllPricing() []ModelPricing {
	pe.mu.RLock()
	defer pe.mu.RUnlock()

	var result []ModelPricing
	for _, rule := range pe.rules {
		if rule.Active {
			rule.MarkupPercent = 0
			result = append(result, rule)
		}
	}
	return result
}
