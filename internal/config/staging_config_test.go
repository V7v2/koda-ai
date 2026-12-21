package config

import (
	"slices"
	"testing"
)

func TestConfig_EnvironmentHelpersAndCORSOriginNormalization(t *testing.T) {
	cases := []struct {
		name         string
		env          string
		simFlag      bool
		wantProd     bool
		wantStaging  bool
		wantHosted   bool
		wantSimAllow bool
	}{
		{name: "development default", env: "development", simFlag: true, wantProd: false, wantStaging: false, wantHosted: false, wantSimAllow: true},
		{name: "staging", env: "staging", simFlag: true, wantProd: false, wantStaging: true, wantHosted: true, wantSimAllow: true},
		{name: "stage alias", env: "stage", simFlag: false, wantProd: false, wantStaging: true, wantHosted: true, wantSimAllow: false},
		{name: "production", env: "production", simFlag: true, wantProd: true, wantStaging: false, wantHosted: true, wantSimAllow: false},
		{name: "prod alias", env: "prod", simFlag: true, wantProd: true, wantStaging: false, wantHosted: true, wantSimAllow: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				Environment:             tc.env,
				EnableSimulatedPayments: tc.simFlag,
			}
			if cfg.IsProduction() != tc.wantProd {
				t.Fatalf("IsProduction() = %v, want %v", cfg.IsProduction(), tc.wantProd)
			}
			if cfg.IsStaging() != tc.wantStaging {
				t.Fatalf("IsStaging() = %v, want %v", cfg.IsStaging(), tc.wantStaging)
			}
			if cfg.IsHosted() != tc.wantHosted {
				t.Fatalf("IsHosted() = %v, want %v", cfg.IsHosted(), tc.wantHosted)
			}
			if cfg.AllowSimulatedPayments() != tc.wantSimAllow {
				t.Fatalf("AllowSimulatedPayments() = %v, want %v", cfg.AllowSimulatedPayments(), tc.wantSimAllow)
			}
		})
	}

	t.Setenv("KODA_ALLOWED_HOSTS", "")
	t.Setenv("ALLOWED_HOSTS", "")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://koda-staging.vercel.app/, http://localhost:3000/app, *.kodadev.in")
	t.Setenv("ENV", "staging")

	loaded := Load(t.TempDir())
	if !loaded.IsStaging() || !loaded.IsHosted() || loaded.IsProduction() {
		t.Fatalf("expected staging hosted non-production config, got %+v", loaded.SafeSummary())
	}
	for _, wantHost := range []string{"koda-staging.vercel.app", "localhost:3000", "*.kodadev.in"} {
		if !slices.Contains(loaded.AllowedHosts, wantHost) {
			t.Fatalf("expected AllowedHosts %v to contain normalized host %q", loaded.AllowedHosts, wantHost)
		}
	}

	// Production defaults AutoMigrate=false unless explicitly opted in; dev/staging default true
	if (Config{Environment: "production"}).ShouldAutoMigrate() {
		t.Fatalf("expected production ShouldAutoMigrate() default to be false")
	}
	if !(Config{Environment: "staging"}).ShouldAutoMigrate() {
		t.Fatalf("expected staging ShouldAutoMigrate() default to be true")
	}
	t.Setenv("ENV", "production")
	t.Setenv("KODA_AUTO_MIGRATE", "true")
	prodOptIn := Load(t.TempDir())
	if !prodOptIn.ShouldAutoMigrate() {
		t.Fatalf("expected explicit KODA_AUTO_MIGRATE=true to enable auto-migrate")
	}
}

func TestConfig_RailwayNormalizationAndHostedValidation(t *testing.T) {
	t.Setenv("ENV", "staging")
	t.Setenv("RAILWAY_PUBLIC_DOMAIN", "https://koda-staging.up.railway.app/")
	t.Setenv("RAILWAY_ENVIRONMENT", "staging")
	t.Setenv("GOOGLE_REDIRECT_URL", "")
	t.Setenv("KODA_GOOGLE_REDIRECT_URL", "")
	t.Setenv("KODA_ALLOWED_HOSTS", "")
	t.Setenv("ALLOWED_HOSTS", "")
	t.Setenv("CORS_ALLOWED_ORIGINS", "")

	loaded := Load(t.TempDir())
	if !slices.Contains(loaded.AllowedHosts, "koda-staging.up.railway.app") {
		t.Fatalf("expected normalized Railway domain in AllowedHosts, got %v", loaded.AllowedHosts)
	}
	if !loaded.RequirePostgres {
		t.Fatalf("expected RAILWAY_ENVIRONMENT to default RequirePostgres=true")
	}
	if loaded.GoogleRedirectURL != "https://koda-staging.up.railway.app/auth/google/callback" {
		t.Fatalf("expected HTTPS Railway OAuth callback default, got %q", loaded.GoogleRedirectURL)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("expected valid staging config, got %v", err)
	}

	// Wildcard hosts must fail closed in hosted environments
	for _, badHost := range []string{"*", "*.vercel.app", "*.up.railway.app"} {
		bad := Config{Environment: "staging", AllowedHosts: []string{badHost}}
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected wildcard host %q to fail validation in hosted mode", badHost)
		}
	}

	// Partial OAuth secrets must fail closed; production with zero Razorpay config must succeed cleanly
	if err := (Config{Environment: "staging", GoogleClientID: "cid"}).Validate(); err == nil {
		t.Fatalf("expected partial Google OAuth credentials to fail validation")
	}
	if err := (Config{Environment: "production"}).Validate(); err != nil {
		t.Fatalf("expected production config without any Razorpay credentials to validate cleanly, got: %v", err)
	}

	// Production requires HTTPS OAuth callback when enabled; live payments fail closed without valid adapter/webhook secret
	if err := (Config{
		Environment:        "production",
		GoogleClientID:     "cid",
		GoogleClientSecret: "csec",
		GoogleRedirectURL:  "http://koda.up.railway.app/auth/google/callback",
	}).Validate(); err == nil {
		t.Fatalf("expected http:// GoogleRedirectURL to fail production validation")
	}
	if err := (Config{
		Environment:         "production",
		LivePaymentsEnabled: true,
	}).Validate(); err == nil {
		t.Fatalf("expected LivePaymentsEnabled=true without PaymentProvider to fail validation")
	}
	if err := (Config{
		Environment:         "production",
		LivePaymentsEnabled: true,
		PaymentProvider:     "simulated",
	}).Validate(); err == nil {
		t.Fatalf("expected LivePaymentsEnabled=true with simulated provider to fail validation")
	}
	if err := (Config{
		Environment:         "production",
		LivePaymentsEnabled: true,
		PaymentProvider:     "custom_gateway",
	}).Validate(); err == nil {
		t.Fatalf("expected LivePaymentsEnabled=true without KODA_PAYMENT_WEBHOOK_SECRET to fail production validation")
	}
	if err := (Config{
		Environment:          "production",
		LivePaymentsEnabled:  true,
		PaymentProvider:      "custom_gateway",
		PaymentWebhookSecret: "whsec_valid_secret_1234567890",
	}).Validate(); err != nil {
		t.Fatalf("expected provider-neutral live payment config with webhook secret to validate cleanly, got: %v", err)
	}
	if err := (Config{Environment: "production", SessionSecret: "too-short"}).Validate(); err == nil {
		t.Fatalf("expected short KODA_SESSION_SECRET to fail hosted validation")
	}
}
