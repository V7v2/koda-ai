package auth

import (
	"path/filepath"
	"testing"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/store"
)

func TestVaultEncryptionRoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	keyPath := filepath.Join(tmpDir, "vault.key")

	vault, err := NewVault(keyPath)
	if err != nil {
		t.Fatalf("NewVault failed: %v", err)
	}

	secret := "sk-proj-test1234567890abcdefghijklmnopqrstuvwxyz"
	encrypted, err := vault.Encrypt(secret)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}

	if encrypted == secret {
		t.Fatal("Encrypted text equals plaintext")
	}

	decrypted, err := vault.Decrypt(encrypted)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}

	if decrypted != secret {
		t.Fatalf("Decrypted mismatch: got %q, want %q", decrypted, secret)
	}
}

func TestVaultEnvironmentKeyDeterministic(t *testing.T) {
	// 32-byte key in hex (64 hex characters)
	hexKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("KODA_VAULT_KEY", hexKey)

	// Instance 1 loads vault from environment key
	vault1, err := NewVault("")
	if err != nil {
		t.Fatalf("NewVault with env key failed: %v", err)
	}

	secret := "sk-ant-test-credential-vault-key-consistency"
	ciphertext, err := vault1.Encrypt(secret)
	if err != nil {
		t.Fatalf("vault1.Encrypt failed: %v", err)
	}

	// Instance 2 loads vault independently in a fresh instance
	vault2, err := NewVault("")
	if err != nil {
		t.Fatalf("NewVault instance 2 failed: %v", err)
	}

	decrypted, err := vault2.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("vault2.Decrypt failed: %v", err)
	}
	if decrypted != secret {
		t.Fatalf("expected cross-instance decrypt %q, got %q", secret, decrypted)
	}
}

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"", "(simulated-sandbox-token)"},
		{"short", "••••••••"},
		{"sk-proj-123456789abcdef", "sk-proj...cdef"},
		{"my-token-1234567", "my-...4567"},
	}

	for _, tc := range cases {
		got := MaskSecret(tc.input)
		if got != tc.expected {
			t.Errorf("MaskSecret(%q) = %q, want %q", tc.input, got, tc.expected)
		}
	}
}

func TestFederationManager(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	fm, err := NewFederationManager(st, tmpDir)
	if err != nil {
		t.Fatalf("NewFederationManager failed: %v", err)
	}

	// Test default seeding
	cfg := config.Config{
		OpenAIAPIKey: "sk-proj-test-openai-key-9999",
	}
	if err := fm.SeedDefaultAccounts(cfg); err != nil {
		t.Fatalf("SeedDefaultAccounts failed: %v", err)
	}

	accounts := fm.ListAccounts("")
	if len(accounts) < 1 { // 1 openai seeded from config
		t.Fatalf("Expected at least 1 account, got %d", len(accounts))
	}

	// Verify all returned accounts have masked secrets (never plaintext)
	for _, a := range accounts {
		if a.EncryptedSecret != "" {
			t.Errorf("EncryptedSecret leaked in JSON representation for account %s", a.ID)
		}
		if a.MaskedSecret == "" {
			t.Errorf("MaskedSecret is empty for account %s", a.ID)
		}
	}

	// Test GetNextAccount
	acc, secret, err := fm.GetNextAccount("openai")
	if err != nil {
		t.Fatalf("GetNextAccount(openai) failed: %v", err)
	}
	if secret != "sk-proj-test-openai-key-9999" {
		t.Fatalf("Decrypted secret mismatch: got %q", secret)
	}
	if acc.ProviderID != "openai" {
		t.Fatalf("Unexpected provider: %s", acc.ProviderID)
	}

	// Test AddAccount with priority
	acc2, err := fm.AddAccount("openai", "OpenAI Work (High Priority)", domain.AuthTypeAPIKey, "sk-proj-work-account-key-1111", 20)
	if err != nil {
		t.Fatalf("AddAccount failed: %v", err)
	}

	// High priority account should be picked first
	picked, secret2, err := fm.GetNextAccount("openai")
	if err != nil {
		t.Fatalf("GetNextAccount failed: %v", err)
	}
	if picked.ID != acc2.ID || secret2 != "sk-proj-work-account-key-1111" {
		t.Fatalf("Expected higher priority account %s, got %s", acc2.ID, picked.ID)
	}

	// Test Rate Limiting fallback
	fm.RecordUsage(picked.ID, 500, true) // simulate 429 rate limit
	// Next pick should skip rate-limited account and fall back to the other account
	fallback, _, err := fm.GetNextAccount("openai")
	if err != nil {
		t.Fatalf("GetNextAccount fallback failed: %v", err)
	}
	if fallback.ID == picked.ID {
		t.Fatalf("Expected rate-limited account to be skipped")
	}

	// Test ToggleAccount
	_, err = fm.ToggleAccount(acc2.ID, false)
	if err != nil {
		t.Fatalf("ToggleAccount failed: %v", err)
	}
	accList := fm.ListAccounts("openai")
	for _, a := range accList {
		if a.ID == acc2.ID && a.Status != domain.AccountStatusDisabled {
			t.Fatalf("Expected account to be disabled")
		}
	}

	// Test DeleteAccount
	if err := fm.DeleteAccount(acc2.ID); err != nil {
		t.Fatalf("DeleteAccount failed: %v", err)
	}
	if len(fm.ListAccounts("openai")) != 1 {
		t.Fatalf("Expected 1 account remaining for openai")
	}
}
