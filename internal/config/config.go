package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds server-only runtime configuration and provider credentials.
// Credentials must never be serialized to client responses.
type Config struct {
	Host                     string   `json:"-"`
	Port                     int      `json:"-"`
	DataDir                  string   `json:"-"`
	OpenAIAPIKey             string   `json:"-"`
	OpenAIBaseURL            string   `json:"-"`
	AnthropicAPIKey          string   `json:"-"`
	AnthropicBaseURL         string   `json:"-"`
	GeminiAPIKey             string   `json:"-"`
	GeminiBaseURL            string   `json:"-"`
	DeepSeekAPIKey           string   `json:"-"`
	DeepSeekBaseURL          string   `json:"-"`
	GrokAPIKey               string   `json:"-"`
	GrokBaseURL              string   `json:"-"`
	PerplexityAPIKey         string   `json:"-"`
	PerplexityBaseURL        string   `json:"-"`
	MistralAPIKey            string   `json:"-"`
	MistralBaseURL           string   `json:"-"`
	MetaAPIKey               string   `json:"-"`
	MetaBaseURL              string   `json:"-"`
	AiRouterAPIKey           string   `json:"-"`
	AiRouterBaseURL          string   `json:"-"`
	GoogleClientID           string   `json:"-"`
	GoogleClientSecret       string   `json:"-"`
	GoogleRedirectURL        string   `json:"-"`
	LivePaymentsEnabled      bool     `json:"-"`
	PaymentProvider          string   `json:"-"`
	PaymentWebhookSecret     string   `json:"-"`
	DatabaseURL              string   `json:"-"`
	AllowedHosts             []string `json:"-"`
	OperatorToken            string   `json:"-"`
	SessionSecret            string   `json:"-"`
	ResendAPIKey             string   `json:"-"`
	AuthEmailFrom            string   `json:"-"`
	Environment              string   `json:"-"`
	EnableSimulatedPayments  bool     `json:"-"`
	AllowInMemoryStoreInTest bool     `json:"-"`
	RequirePostgres          bool     `json:"-"`
	AutoMigrate              *bool    `json:"-"`
	FXRatePaisePerUSD        int64
	FXSpreadBps              int64
	FXSource                 string
	FXIsLive                 bool
}

// SafeRuntimeSummary is safe to expose to the workspace UI. It contains zero secret material.
type SafeRuntimeSummary struct {
	ProductDomain            string            `json:"productDomain"`
	Version                  string            `json:"version"`
	BindAddress              string            `json:"bindAddress"`
	DataDir                  string            `json:"dataDir"`
	GoogleAuthConfigured     bool              `json:"googleAuthConfigured"`
	PaymentGatewayConfigured bool              `json:"paymentGatewayConfigured"`
	DatabaseConfigured       bool              `json:"databaseConfigured"`
	ProviderCredentials      map[string]bool   `json:"providerCredentials"`
	ProviderEnvVars          map[string]string `json:"providerEnvVars"`
}

// Load reads optional .env file from the given directory and merges environment variables.
// Existing process environment variables take precedence over .env file entries.
func Load(workDir string) Config {
	if workDir != "" {
		loadDotEnv(filepath.Join(workDir, ".env"))
	}
	loadDotEnv(".env")

	host := strings.TrimSpace(os.Getenv("KODA_HOST"))
	if host == "" {
		host = strings.TrimSpace(os.Getenv("HOST"))
	}
	if host == "" {
		if os.Getenv("PORT") != "" {
			host = "0.0.0.0"
		} else {
			host = "127.0.0.1"
		}
	}

	port := 8420
	if rawPort := strings.TrimSpace(os.Getenv("KODA_PORT")); rawPort != "" {
		if parsed, err := strconv.Atoi(rawPort); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	} else if rawPort := strings.TrimSpace(os.Getenv("PORT")); rawPort != "" {
		if parsed, err := strconv.Atoi(rawPort); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	}

	dataDir := strings.TrimSpace(os.Getenv("KODA_DATA_DIR"))
	if dataDir == "" {
		if workDir != "" {
			dataDir = filepath.Join(workDir, ".koda", "data")
		} else {
			dataDir = filepath.Join(".koda", "data")
		}
	}

	openAIBase := strings.TrimRight(strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")), "/")
	if openAIBase == "" {
		openAIBase = "https://api.openai.com/v1"
	}

	anthropicBase := strings.TrimRight(strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")), "/")
	if anthropicBase == "" {
		anthropicBase = "https://api.anthropic.com/v1"
	}

	geminiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("GEMINI_BASE_URL")), "/")
	if geminiBase == "" {
		geminiBase = "https://generativelanguage.googleapis.com/v1beta"
	}

	var allowedHosts []string
	rawAllowed := strings.TrimSpace(os.Getenv("KODA_ALLOWED_HOSTS"))
	if rawAllowed == "" {
		rawAllowed = strings.TrimSpace(os.Getenv("ALLOWED_HOSTS"))
	}
	if rawAllowed == "" {
		rawAllowed = strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	}
	if rawAllowed != "" {
		for _, h := range strings.Split(rawAllowed, ",") {
			if normalized := normalizeAllowedHost(h); normalized != "" {
				allowedHosts = appendUniqueHost(allowedHosts, normalized)
			}
		}
	}
	// Explicit platform domains when provided by runtime environment
	rwDomain := normalizeAllowedHost(os.Getenv("RAILWAY_PUBLIC_DOMAIN"))
	if rwDomain != "" {
		allowedHosts = appendUniqueHost(allowedHosts, rwDomain)
	}
	if rwStatic := normalizeAllowedHost(os.Getenv("RAILWAY_STATIC_URL")); rwStatic != "" {
		allowedHosts = appendUniqueHost(allowedHosts, rwStatic)
	}
	if vercelURL := normalizeAllowedHost(os.Getenv("VERCEL_URL")); vercelURL != "" {
		allowedHosts = appendUniqueHost(allowedHosts, vercelURL)
	}
	// Explicit production domains only (never blanket *.vercel.app wildcard)
	for _, d := range []string{"koda-workspace.vercel.app", "koda-genesis.vercel.app", "kodadev.in", "*.kodadev.in"} {
		allowedHosts = appendUniqueHost(allowedHosts, d)
	}

	googleClientID := strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID"))
	if googleClientID == "" {
		googleClientID = strings.TrimSpace(os.Getenv("KODA_GOOGLE_CLIENT_ID"))
	}
	googleClientSecret := strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET"))
	if googleClientSecret == "" {
		googleClientSecret = strings.TrimSpace(os.Getenv("KODA_GOOGLE_CLIENT_SECRET"))
	}
	googleRedirect := strings.TrimSpace(os.Getenv("GOOGLE_REDIRECT_URL"))
	if googleRedirect == "" {
		googleRedirect = strings.TrimSpace(os.Getenv("KODA_GOOGLE_REDIRECT_URL"))
	}
	if googleRedirect == "" {
		if rwDomain != "" {
			googleRedirect = "https://" + rwDomain + "/auth/google/callback"
		} else {
			googleRedirect = "http://" + host + ":" + strconv.Itoa(port) + "/auth/google/callback"
		}
	}

	metaKey := strings.TrimSpace(os.Getenv("GROQ_API_KEY"))
	if metaKey == "" {
		metaKey = strings.TrimSpace(os.Getenv("META_API_KEY"))
	}
	metaBase := strings.TrimRight(strings.TrimSpace(os.Getenv("GROQ_BASE_URL")), "/")
	if metaBase == "" {
		metaBase = strings.TrimRight(strings.TrimSpace(os.Getenv("META_BASE_URL")), "/")
	}

	env := strings.TrimSpace(os.Getenv("KODA_ENV"))
	if env == "" {
		env = strings.TrimSpace(os.Getenv("APP_ENV"))
	}
	if env == "" {
		env = strings.TrimSpace(os.Getenv("ENV"))
	}
	if env == "" {
		env = "development"
	}

	rawSim := strings.ToLower(strings.TrimSpace(os.Getenv("KODA_ENABLE_SIMULATED_PAYMENTS")))
	if rawSim == "" {
		rawSim = strings.ToLower(strings.TrimSpace(os.Getenv("ENABLE_SIMULATED_PAYMENTS")))
	}
	enableSim := rawSim == "true" || rawSim == "1" || rawSim == "yes"
	if rawSim == "" && env != "production" {
		enableSim = true
	}

	var fxRatePaise int64
	if rawFX := strings.TrimSpace(os.Getenv("KODA_FX_USD_INR_PAISE")); rawFX != "" {
		if parsed, err := strconv.ParseInt(rawFX, 10, 64); err == nil && parsed > 0 {
			fxRatePaise = parsed
		}
	}
	var fxSpreadBps int64
	if rawSpread := strings.TrimSpace(os.Getenv("KODA_FX_SPREAD_BPS")); rawSpread != "" {
		if parsed, err := strconv.ParseInt(rawSpread, 10, 64); err == nil && parsed >= 0 {
			fxSpreadBps = parsed
		}
	}
	fxSource := strings.TrimSpace(os.Getenv("KODA_FX_SOURCE"))
	if fxSource == "" && fxRatePaise > 0 {
		fxSource = "env_configured_reference_fx"
	}
	fxIsLive := strings.EqualFold(strings.TrimSpace(os.Getenv("KODA_FX_IS_LIVE")), "true")

	var autoMigrate *bool
	if rawMig := strings.ToLower(strings.TrimSpace(os.Getenv("KODA_AUTO_MIGRATE"))); rawMig != "" {
		v := rawMig == "true" || rawMig == "1" || rawMig == "yes"
		autoMigrate = &v
	}

	rawReqPG := strings.ToLower(strings.TrimSpace(os.Getenv("KODA_REQUIRE_POSTGRES")))
	requirePostgres := rawReqPG == "true" || rawReqPG == "1" || rawReqPG == "yes"
	if rawReqPG == "" {
		if strings.TrimSpace(os.Getenv("RAILWAY_ENVIRONMENT")) != "" || strings.TrimSpace(os.Getenv("RAILWAY_SERVICE_ID")) != "" {
			requirePostgres = true
		}
	}

	rawLivePay := strings.ToLower(strings.TrimSpace(os.Getenv("KODA_LIVE_PAYMENTS_ENABLED")))
	livePaymentsEnabled := rawLivePay == "true" || rawLivePay == "1" || rawLivePay == "yes"
	paymentProvider := strings.ToLower(strings.TrimSpace(os.Getenv("KODA_PAYMENT_PROVIDER")))
	paymentWebhookSecret := strings.TrimSpace(os.Getenv("KODA_PAYMENT_WEBHOOK_SECRET"))

	return Config{
		Host:                    host,
		Port:                    port,
		DataDir:                 dataDir,
		Environment:             env,
		EnableSimulatedPayments: enableSim,
		RequirePostgres:         requirePostgres,
		AutoMigrate:             autoMigrate,
		FXRatePaisePerUSD:       fxRatePaise,
		FXSpreadBps:             fxSpreadBps,
		FXSource:                fxSource,
		FXIsLive:                fxIsLive,
		OpenAIAPIKey:            strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIBaseURL:           openAIBase,
		AnthropicAPIKey:         strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
		AnthropicBaseURL:        anthropicBase,
		GeminiAPIKey:            strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiBaseURL:           geminiBase,
		DeepSeekAPIKey:          strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")),
		DeepSeekBaseURL:         strings.TrimRight(strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL")), "/"),
		GrokAPIKey:              strings.TrimSpace(os.Getenv("GROK_API_KEY")),
		GrokBaseURL:             strings.TrimRight(strings.TrimSpace(os.Getenv("GROK_BASE_URL")), "/"),
		PerplexityAPIKey:        strings.TrimSpace(os.Getenv("PERPLEXITY_API_KEY")),
		PerplexityBaseURL:       strings.TrimRight(strings.TrimSpace(os.Getenv("PERPLEXITY_BASE_URL")), "/"),
		MistralAPIKey:           strings.TrimSpace(os.Getenv("MISTRAL_API_KEY")),
		MistralBaseURL:          strings.TrimRight(strings.TrimSpace(os.Getenv("MISTRAL_BASE_URL")), "/"),
		MetaAPIKey:              metaKey,
		MetaBaseURL:             metaBase,
		AiRouterAPIKey:          strings.TrimSpace(os.Getenv("AIROUTER_API_KEY")),
		AiRouterBaseURL:         strings.TrimRight(strings.TrimSpace(os.Getenv("AIROUTER_BASE_URL")), "/"),
		GoogleClientID:          googleClientID,
		GoogleClientSecret:      googleClientSecret,
		GoogleRedirectURL:       googleRedirect,
		LivePaymentsEnabled:     livePaymentsEnabled,
		PaymentProvider:         paymentProvider,
		PaymentWebhookSecret:    paymentWebhookSecret,
		DatabaseURL:             strings.TrimSpace(os.Getenv("DATABASE_URL")),
		AllowedHosts:            allowedHosts,
		OperatorToken:           loadOperatorToken(),
		SessionSecret:           strings.TrimSpace(os.Getenv("KODA_SESSION_SECRET")),
		ResendAPIKey:            strings.TrimSpace(os.Getenv("RESEND_API_KEY")),
		AuthEmailFrom:           strings.TrimSpace(os.Getenv("AUTH_EMAIL_FROM")),
	}
}

// IsProduction reports whether the server is configured in a production environment.
func (c Config) IsProduction() bool {
	env := strings.ToLower(strings.TrimSpace(c.Environment))
	return env == "production" || env == "prod"
}

// IsStaging reports whether the server is configured in a staging environment.
func (c Config) IsStaging() bool {
	env := strings.ToLower(strings.TrimSpace(c.Environment))
	return env == "staging" || env == "stage"
}

// IsHosted reports whether the server runs in a hosted multi-user environment (staging or production).
func (c Config) IsHosted() bool {
	return c.IsProduction() || c.IsStaging()
}

func normalizeAllowedHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimPrefix(trimmed, "https://")
	trimmed = strings.TrimPrefix(trimmed, "http://")
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return strings.TrimSpace(trimmed)
}

func appendUniqueHost(hosts []string, candidate string) []string {
	for _, existing := range hosts {
		if strings.EqualFold(existing, candidate) {
			return hosts
		}
	}
	return append(hosts, candidate)
}

// Validate checks hosted configuration consistency and fails closed on unsafe or partial settings.
func (c Config) Validate() error {
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("invalid server port %d", c.Port)
	}
	if !c.IsHosted() {
		return nil
	}

	if !c.AllowInMemoryStoreInTest {
		if (strings.TrimSpace(c.GoogleClientID) != "") != (strings.TrimSpace(c.GoogleClientSecret) != "") {
			return fmt.Errorf("incomplete Google OAuth configuration: both GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET are required")
		}
	}

	if c.LivePaymentsEnabled && !c.AllowInMemoryStoreInTest {
		prov := strings.ToLower(strings.TrimSpace(c.PaymentProvider))
		if prov == "" || prov == "simulated" {
			return fmt.Errorf("KODA_PAYMENT_PROVIDER must be configured to a non-simulated provider when KODA_LIVE_PAYMENTS_ENABLED=true")
		}
		if c.IsProduction() && strings.TrimSpace(c.PaymentWebhookSecret) == "" {
			return fmt.Errorf("KODA_PAYMENT_WEBHOOK_SECRET is required when KODA_LIVE_PAYMENTS_ENABLED=true in production")
		}
	}

	for _, rawHost := range c.AllowedHosts {
		h := strings.ToLower(strings.TrimSpace(rawHost))
		switch h {
		case "*", "*.*", "*.vercel.app", "*.up.railway.app", "*.railway.app", "*.onrender.com":
			return fmt.Errorf("unsafe wildcard host %q is forbidden in hosted environments", rawHost)
		}
	}

	if op := strings.TrimSpace(c.OperatorToken); op != "" && len(op) < 16 {
		return fmt.Errorf("KODA_OPERATOR_TOKEN must be at least 16 characters in hosted environments")
	}
	if sec := strings.TrimSpace(c.SessionSecret); sec != "" && len(sec) < 32 {
		return fmt.Errorf("KODA_SESSION_SECRET must be at least 32 characters in hosted environments")
	}

	if c.IsProduction() && !c.AllowInMemoryStoreInTest {
		if strings.TrimSpace(c.GoogleClientID) != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GoogleRedirectURL)), "https://") {
			return fmt.Errorf("GOOGLE_REDIRECT_URL must use https:// when Google OAuth is enabled in production")
		}
	}
	return nil
}

// AllowSimulatedPayments reports whether simulated payment endpoints and provider are permitted.
// In production, this always returns false regardless of configuration flags.
func (c Config) AllowSimulatedPayments() bool {
	if c.IsProduction() {
		return false
	}
	return c.EnableSimulatedPayments
}

// ShouldAutoMigrate reports whether database schema migrations should execute automatically at boot.
// Explicit KODA_AUTO_MIGRATE takes precedence; otherwise dev/staging auto-migrate and production requires explicit -migrate or opt-in.
func (c Config) ShouldAutoMigrate() bool {
	if c.AutoMigrate != nil {
		return *c.AutoMigrate
	}
	return !c.IsProduction()
}

func loadOperatorToken() string {
	tok := strings.TrimSpace(os.Getenv("KODA_OPERATOR_TOKEN"))
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("OPERATOR_TOKEN"))
	}
	return tok
}

// SafeSummary returns non-sensitive runtime metadata for UI inspection.
func (c Config) SafeSummary() SafeRuntimeSummary {
	dbConfigured := c.DatabaseURL != "" || strings.TrimSpace(os.Getenv("POSTGRES_URL")) != ""
	return SafeRuntimeSummary{
		ProductDomain:            "kodadev.in",
		Version:                  "0.1.0-genesis",
		BindAddress:              c.Host + ":" + strconv.Itoa(c.Port),
		DataDir:                  c.DataDir,
		GoogleAuthConfigured:     c.GoogleClientID != "",
		PaymentGatewayConfigured: c.LivePaymentsEnabled && strings.TrimSpace(c.PaymentProvider) != "" && !strings.EqualFold(strings.TrimSpace(c.PaymentProvider), "simulated"),
		DatabaseConfigured:       dbConfigured,
		ProviderCredentials: map[string]bool{
			"openai":       c.OpenAIAPIKey != "",
			"anthropic":    c.AnthropicAPIKey != "",
			"gemini":       c.GeminiAPIKey != "",
			"deepseek":     c.DeepSeekAPIKey != "",
			"grok":         c.GrokAPIKey != "",
			"perplexity":   c.PerplexityAPIKey != "",
			"mistral":      c.MistralAPIKey != "",
			"meta":         c.MetaAPIKey != "",
			"airouter":     c.AiRouterAPIKey != "",
			"koda-sandbox": true,
		},
		ProviderEnvVars: map[string]string{
			"openai":       "OPENAI_API_KEY",
			"anthropic":    "ANTHROPIC_API_KEY",
			"gemini":       "GEMINI_API_KEY",
			"deepseek":     "DEEPSEEK_API_KEY",
			"grok":         "GROK_API_KEY",
			"perplexity":   "PERPLEXITY_API_KEY",
			"mistral":      "MISTRAL_API_KEY",
			"meta":         "GROQ_API_KEY",
			"airouter":     "AIROUTER_API_KEY",
			"koda-sandbox": "(none required — local diagnostic sandbox)",
		},
	}
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		val = strings.Trim(val, `"'`)
		if key != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}
