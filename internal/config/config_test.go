package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndSafeSummaryRedactsSecrets(t *testing.T) {
	tmpDir := t.TempDir()
	envContent := "KODA_PORT=9123\nOPENAI_API_KEY=sk-secret-do-not-leak-999\n"
	if err := os.WriteFile(filepath.Join(tmpDir, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	t.Setenv("KODA_PORT", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	cfg := Load(tmpDir)
	if cfg.Port != 9123 {
		t.Fatalf("expected port 9123, got %d", cfg.Port)
	}
	if cfg.OpenAIAPIKey != "sk-secret-do-not-leak-999" {
		t.Fatalf("expected OpenAI key loaded from .env")
	}

	summary := cfg.SafeSummary()
	if !summary.ProviderCredentials["openai"] {
		t.Fatalf("expected openai credential presence true")
	}
	if summary.ProviderCredentials["anthropic"] {
		t.Fatalf("expected anthropic credential presence false")
	}

	rawJSON, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	if strings.Contains(string(rawJSON), "sk-secret-do-not-leak-999") {
		t.Fatalf("secret key leaked in SafeSummary JSON: %s", string(rawJSON))
	}
}
