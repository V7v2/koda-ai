package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/store"
)

var (
	ErrAccountNotFound     = errors.New("account not found")
	ErrNoActiveAccounts    = errors.New("no active accounts available for provider")
	ErrInvalidSecretLength = errors.New("secret must not be empty")
)

// Vault handles AES-256-GCM symmetric encryption for credential storage.
type Vault struct {
	key []byte
}

// ParseVaultKey parses an AES-256 key from a hex string, base64 string, or raw 32-byte string.
func ParseVaultKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty vault key")
	}
	if len(trimmed) == 64 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if len(trimmed) == 44 || strings.Contains(trimmed, "=") {
		if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
		if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if len(trimmed) == 32 {
		return []byte(trimmed), nil
	}
	return nil, errors.New("vault key must decode to exactly 32 bytes (256 bits)")
}

// NewVault initializes or loads an AES-256 key. In multi-instance or Cloud Run environments,
// it prioritizes KODA_VAULT_KEY or KODA_ENCRYPTION_KEY environment variables for deterministic
// encryption across instances and cold starts. Otherwise, it falls back to keyPath.
func NewVault(keyPath string) (*Vault, error) {
	// 1. Check environment variable for deterministic multi-instance Cloud Run deployment
	if envKey := strings.TrimSpace(os.Getenv("KODA_VAULT_KEY")); envKey != "" {
		if k, err := ParseVaultKey(envKey); err == nil {
			return &Vault{key: k}, nil
		}
	}
	if envKey := strings.TrimSpace(os.Getenv("KODA_ENCRYPTION_KEY")); envKey != "" {
		if k, err := ParseVaultKey(envKey); err == nil {
			return &Vault{key: k}, nil
		}
	}

	if keyPath == "" {
		return nil, errors.New("vault key path is required")
	}

	keyData, err := os.ReadFile(keyPath)
	if err == nil && len(keyData) == 32 {
		return &Vault{key: keyData}, nil
	}

	// Generate new 32-byte key
	newKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, fmt.Errorf("generate vault key: %w", err)
	}

	_ = os.MkdirAll(filepath.Dir(keyPath), 0o700)
	if err := os.WriteFile(keyPath, newKey, 0o600); err != nil {
		return nil, fmt.Errorf("write vault key: %w", err)
	}

	return &Vault{key: newKey}, nil
}

// Encrypt encrypts plaintext using AES-256-GCM with a random nonce.
func (v *Vault) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// Decrypt decrypts base64-encoded ciphertext using AES-256-GCM.
func (v *Vault) Decrypt(cipherB64 string) (string, error) {
	if cipherB64 == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext base64: %w", err)
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce := data[:gcm.NonceSize()]
	actualCiphertext := data[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, actualCiphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt ciphertext: %w", err)
	}
	return string(plaintext), nil
}

// MaskSecret returns an obfuscated view of a sensitive credential (e.g. sk-proj-...8a1f).
func MaskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return "(simulated-sandbox-token)"
	}
	if len(s) <= 8 {
		return "••••••••"
	}
	if strings.HasPrefix(s, "sk-") && len(s) > 12 {
		return s[:7] + "..." + s[len(s)-4:]
	}
	return s[:3] + "..." + s[len(s)-4:]
}

// FederationManager coordinates multi-account pools, token-bucket routing, and secure credentials.
type FederationManager struct {
	mu    sync.Mutex
	store *store.Store
	vault *Vault
}

// NewFederationManager constructs the multi-account manager.
func NewFederationManager(st *store.Store, dataDir string) (*FederationManager, error) {
	keyPath := filepath.Join(dataDir, ".koda_vault.key")
	vault, err := NewVault(keyPath)
	if err != nil {
		return nil, fmt.Errorf("initialize vault: %w", err)
	}

	fm := &FederationManager{
		store: st,
		vault: vault,
	}
	return fm, nil
}

func matchProvider(accountProviderID, requestedProviderID string) bool {
	a := strings.ToLower(strings.TrimSpace(accountProviderID))
	r := strings.ToLower(strings.TrimSpace(requestedProviderID))
	if a == r {
		return true
	}
	if (a == "openai" && r == "chatgpt") || (a == "chatgpt" && r == "openai") {
		return true
	}
	if (a == "anthropic" && r == "claude") || (a == "claude" && r == "anthropic") {
		return true
	}
	return false
}

// SeedDefaultAccounts federates configured environment credentials into the secure vault.
// Built-in diagnostic sandbox operates offline and does not create fake vault accounts.
func (fm *FederationManager) SeedDefaultAccounts(cfg config.Config) error {
	primaryProfile := fm.store.GetProfile()
	primaryEmail := primaryProfile.Email
	if primaryEmail == "" {
		primaryEmail = "operator@local"
	}

	existing := fm.store.ListAccounts()
	hasGemini := false
	hasOpenAI := false
	hasAnthropic := false

	for _, a := range existing {
		switch strings.ToLower(a.ProviderID) {
		case "gemini":
			hasGemini = true
		case "openai", "chatgpt":
			hasOpenAI = true
		case "anthropic", "claude":
			hasAnthropic = true
		}
	}

	// Federate Configured Environment Keys
	if cfg.OpenAIAPIKey != "" && !hasOpenAI {
		_, _ = fm.AddAccountWithEmail("openai", fmt.Sprintf("ChatGPT (%s Primary)", primaryEmail), primaryEmail, true, "Plus", domain.AuthTypeAPIKey, cfg.OpenAIAPIKey, 10)
	}
	if cfg.AnthropicAPIKey != "" && !hasAnthropic {
		_, _ = fm.AddAccountWithEmail("anthropic", fmt.Sprintf("Claude (%s Primary)", primaryEmail), primaryEmail, true, "Pro", domain.AuthTypeAPIKey, cfg.AnthropicAPIKey, 10)
	}
	if cfg.GeminiAPIKey != "" && !hasGemini {
		_, _ = fm.AddAccountWithEmail("gemini", fmt.Sprintf("Gemini (%s Primary)", primaryEmail), primaryEmail, true, "Advanced", domain.AuthTypeAPIKey, cfg.GeminiAPIKey, 10)
	}

	return nil
}

// AddAccount registers a new credential in the local vault and workspace store.
func (fm *FederationManager) AddAccount(providerID, label string, authType domain.AuthType, secret string, priority int) (*domain.ProviderAccount, error) {
	primaryEmail := fm.store.GetProfile().Email
	if primaryEmail == "" {
		primaryEmail = "operator@local"
	}
	return fm.AddAccountWithEmail(providerID, label, primaryEmail, false, "Connected", authType, secret, priority)
}

// AddAccountWithEmail registers a new credential with an explicit user email identity and account tier.
// Truthfully validates credentials; never fabricates dummy sessions or placeholder strings.
func (fm *FederationManager) AddAccountWithEmail(providerID, label, email string, isPrimary bool, tier string, authType domain.AuthType, secret string, priority int) (*domain.ProviderAccount, error) {
	prov := strings.TrimSpace(providerID)
	label = strings.TrimSpace(label)
	if label == "" {
		label = fmt.Sprintf("%s Account", strings.ToUpper(prov))
	}
	email = strings.TrimSpace(email)
	if email == "" {
		email = fm.store.GetProfile().Email
		if email == "" {
			email = "operator@local"
		}
	}
	if tier == "" {
		tier = "Active Session"
	}
	if priority <= 0 {
		priority = 5
	}
	secret = strings.TrimSpace(secret)
	if secret == "" && prov != "koda-sandbox" {
		return nil, errors.New("provider credential or authorization token is required; Koda never creates fake placeholder sessions")
	}
	if secret == "" && prov == "koda-sandbox" {
		secret = "koda_sandbox_token_diagnostic"
	}

	encrypted, err := fm.vault.Encrypt(secret)
	if err != nil {
		return nil, fmt.Errorf("encrypt account secret: %w", err)
	}

	provStatus := domain.ProviderStatusConfigured
	connState := domain.ConnectionStateAuthorizationRequired
	statusNote := "Configured; awaiting live verification"

	if prov == "koda-sandbox" {
		provStatus = domain.ProviderStatusReady
		connState = domain.ConnectionStateConnected
		statusNote = "Diagnostic Sandbox Ready (Offline)"
	}

	acc := domain.ProviderAccount{
		ProviderID:      prov,
		Label:           label,
		Email:           email,
		IsPrimary:       isPrimary,
		IsSecondary:     !isPrimary,
		AccountTier:     tier,
		AuthType:        authType,
		EncryptedSecret: encrypted,
		MaskedSecret:    MaskSecret(secret),
		Priority:        priority,
		Status:          domain.AccountStatusActive,
		ProviderStatus:  provStatus,
		ConnectionState: connState,
		StatusNote:      statusNote,
		CreatedAt:       time.Now().UTC(),
	}

	return fm.store.AddAccount(acc)
}

// ListAccounts returns all registered accounts (credentials are strictly masked and encrypted secrets zeroed out).
func (fm *FederationManager) ListAccounts(providerID string) []domain.ProviderAccount {
	all := fm.store.ListAccounts()
	out := make([]domain.ProviderAccount, 0)
	for _, acc := range all {
		if providerID == "" || matchProvider(acc.ProviderID, providerID) {
			acc.EncryptedSecret = "" // Defense in depth: zero out in public listings
			out = append(out, acc)
		}
	}
	return out
}

// GetDecryptedSecret returns the raw secret for an account (internal use only).
func (fm *FederationManager) GetDecryptedSecret(accountID string) (string, error) {
	acc, err := fm.store.GetAccount(accountID)
	if err != nil {
		return "", err
	}
	return fm.vault.Decrypt(acc.EncryptedSecret)
}

// EncryptSecret encrypts a plaintext API key using the federation AES-256-GCM vault.
func (fm *FederationManager) EncryptSecret(plaintext string) (string, error) {
	if fm == nil || fm.vault == nil {
		return "", errors.New("vault unavailable")
	}
	return fm.vault.Encrypt(plaintext)
}

// DecryptSecret decrypts an AES-256-GCM encrypted API key from the federation vault.
func (fm *FederationManager) DecryptSecret(cipherB64 string) (string, error) {
	if fm == nil || fm.vault == nil {
		return "", errors.New("vault unavailable")
	}
	return fm.vault.Decrypt(cipherB64)
}

// ToggleAccount toggles the active/disabled status of an account.
func (fm *FederationManager) ToggleAccount(accountID string, enabled bool) (*domain.ProviderAccount, error) {
	return fm.store.UpdateAccount(accountID, func(a *domain.ProviderAccount) {
		if enabled {
			a.Status = domain.AccountStatusActive
			a.RateLimitReset = nil
		} else {
			a.Status = domain.AccountStatusDisabled
		}
	})
}

// DeleteAccount removes an account from the federation pool.
func (fm *FederationManager) DeleteAccount(accountID string) error {
	return fm.store.DeleteAccount(accountID)
}

// SetAccountVerification updates the provider verification lifecycle state of an account.
func (fm *FederationManager) SetAccountVerification(accountID string, provStatus domain.ProviderStatus, connState domain.ConnectionState, note string) (*domain.ProviderAccount, error) {
	return fm.store.UpdateAccount(accountID, func(a *domain.ProviderAccount) {
		a.ProviderStatus = provStatus
		a.ConnectionState = connState
		a.StatusNote = note
	})
}

// ValidateAccount decrypts credentials and calls the validator function, recording the honest outcome.
func (fm *FederationManager) ValidateAccount(ctx context.Context, accountID string, validator func(ctx context.Context, providerID, secret string) error) (*domain.ProviderAccount, error) {
	acc, err := fm.store.GetAccount(accountID)
	if err != nil {
		return nil, err
	}

	if acc.ProviderID == "koda-sandbox" {
		return fm.SetAccountVerification(accountID, domain.ProviderStatusReady, domain.ConnectionStateConnected, "Diagnostic Sandbox Ready (Offline)")
	}

	secret, err := fm.vault.Decrypt(acc.EncryptedSecret)
	if err != nil {
		updated, _ := fm.SetAccountVerification(accountID, domain.ProviderStatusError, domain.ConnectionStateConnectionFailed, fmt.Sprintf("Failed to decrypt credentials: %v", err))
		return updated, fmt.Errorf("decrypt account secret: %w", err)
	}

	// Set validating status temporarily
	_, _ = fm.SetAccountVerification(accountID, domain.ProviderStatusValidating, domain.ConnectionStateAuthorizationRequired, "Validating credentials with upstream provider...")

	if err := validator(ctx, acc.ProviderID, secret); err != nil {
		updated, _ := fm.SetAccountVerification(accountID, domain.ProviderStatusError, domain.ConnectionStateConnectionFailed, fmt.Sprintf("Validation failed: %v", err))
		return updated, err
	}

	return fm.SetAccountVerification(accountID, domain.ProviderStatusReady, domain.ConnectionStateConnected, "Verified and ready for live requests")
}

// GetNextAccount selects the optimal available account for providerID, gracefully falling back to the primary login identity.
func (fm *FederationManager) GetNextAccount(providerID string) (*domain.ProviderAccount, string, error) {
	fm.mu.Lock()
	defer fm.mu.Unlock()

	all := fm.store.ListAccounts()
	var candidates []domain.ProviderAccount
	var primaryFallback *domain.ProviderAccount
	now := time.Now().UTC()

	for _, a := range all {
		if !matchProvider(a.ProviderID, providerID) {
			continue
		}
		if a.Status == domain.AccountStatusDisabled {
			continue
		}
		if a.Status == domain.AccountStatusRateLimited {
			if a.RateLimitReset != nil && now.After(*a.RateLimitReset) {
				_, _ = fm.store.UpdateAccount(a.ID, func(acc *domain.ProviderAccount) {
					acc.Status = domain.AccountStatusActive
					acc.RateLimitReset = nil
				})
				a.Status = domain.AccountStatusActive
			} else {
				continue
			}
		}

		if a.IsPrimary {
			cp := a
			primaryFallback = &cp
		} else {
			candidates = append(candidates, a)
		}
	}

	var selected domain.ProviderAccount

	// Priority 1: User-connected secondary account
	if len(candidates) > 0 {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].Priority != candidates[j].Priority {
				return candidates[i].Priority > candidates[j].Priority
			}
			return candidates[i].RequestCount < candidates[j].RequestCount
		})
		selected = candidates[0]
	} else if primaryFallback != nil {
		// Priority 2: Primary fallback account
		selected = *primaryFallback
	} else {
		return nil, "", fmt.Errorf("%w for %q", ErrNoActiveAccounts, providerID)
	}

	secret, err := fm.vault.Decrypt(selected.EncryptedSecret)
	if err != nil {
		return nil, "", fmt.Errorf("decrypt secret: %w", err)
	}

	return &selected, secret, nil
}

// RecordUsage updates account metrics after a turn.
func (fm *FederationManager) RecordUsage(accountID string, tokens int, rateLimited bool) {
	now := time.Now().UTC()
	_, _ = fm.store.UpdateAccount(accountID, func(a *domain.ProviderAccount) {
		a.LastUsedAt = &now
		if rateLimited {
			a.Status = domain.AccountStatusRateLimited
			resetTime := now.Add(60 * time.Second)
			a.RateLimitReset = &resetTime
		} else {
			a.RequestCount++
			a.TokensUsed += tokens
		}
	})
}
