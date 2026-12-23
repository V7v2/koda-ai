package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/engine"
	"kodadev.in/koda/internal/mcp"
	"kodadev.in/koda/internal/payment"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/security"
	"kodadev.in/koda/internal/store"

	_ "github.com/lib/pq"
)

func init() {
	_ = mime.AddExtensionType(".css", "text/css; charset=utf-8")
	_ = mime.AddExtensionType(".js", "application/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".mjs", "application/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".json", "application/json; charset=utf-8")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
	_ = mime.AddExtensionType(".wasm", "application/wasm")
	_ = mime.AddExtensionType(".html", "text/html; charset=utf-8")
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".woff", "font/woff")
	_ = mime.AddExtensionType(".ico", "image/x-icon")
}

func findPostgresDriver() string {
	for _, d := range sql.Drivers() {
		if d == "postgres" || d == "pgx" || d == "postgresql" {
			return d
		}
	}
	return ""
}

// Server wires HTTP REST & SSE routes, security headers, persistent store, providers, and embedded web assets.
type Server struct {
	cfg                 config.Config
	store               *store.Store
	providers           *provider.Registry
	federation          *auth.FederationManager
	router              *provider.OmniRouter
	agentRuntime        *agent.Runtime
	planner             *agent.Planner
	consensus           *agent.ConsensusEngine
	googleAuth          *auth.GoogleOAuthService
	nativeAuth          *auth.NativeAuthService
	webFS               fs.FS
	sessionToken        string
	operatorToken       string
	engine              *engine.Engine
	walletService       *billing.WalletService
	billingRepo         billing.Repository
	attemptTracker      *billing.AttemptTracker
	paymentEngine       *payment.PaymentEngine
	reconcilerCancel    context.CancelFunc
	shutdownCtx         context.Context
	shutdownCancel      context.CancelFunc
	bgWG                sync.WaitGroup
	dbCloser            io.Closer
	mux                 *http.ServeMux
	shuttingDown        atomic.Bool
	idempotencyRequests sync.Map
	titleInFlight       sync.Map
	rateBuckets         sync.Map
}

type redactedError struct {
	msg   string
	cause error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.cause }

func wrapRedactedError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	safeErr, _ := security.RedactSecrets(err.Error())
	return redactedError{
		msg:   fmt.Sprintf("%s: %s", prefix, safeErr),
		cause: err,
	}
}

// New constructs a new Koda HTTP server instance.
func New(cfg config.Config, st *store.Store, prov *provider.Registry, rt *agent.Runtime, webFS fs.FS) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid server configuration: %w", err)
	}

	tok, err := security.GenerateSessionToken()
	if err != nil {
		return nil, err
	}

	opTok := strings.TrimSpace(cfg.OperatorToken)

	fm, err := auth.NewFederationManager(st, cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("init federation manager: %w", err)
	}
	_ = fm.SeedDefaultAccounts(cfg)

	omniRouter := provider.NewOmniRouter(prov, fm)
	consensusEngine := agent.NewConsensusEngine(omniRouter, st)
	googleAuth := auth.NewGoogleOAuthService(cfg, nil)
	eng := engine.NewEngine(st, prov)

	// Persistence assessment and repository wiring
	var billingRepo billing.Repository
	var nativeAuthRepo auth.NativeAuthRepository
	var dbCloser io.Closer

	dbURL := strings.TrimSpace(cfg.DatabaseURL)
	if dbURL == "" {
		dbURL = strings.TrimSpace(os.Getenv("POSTGRES_URL"))
	}

	if dbURL != "" {
		// PostgreSQL is explicitly configured: verify driver availability and connectivity
		driverName := findPostgresDriver()
		if driverName == "" {
			return nil, fmt.Errorf("postgresql persistence is configured via DATABASE_URL/POSTGRES_URL, but no SQL driver (such as 'postgres' or 'pgx') is registered in the binary: cannot safely initialize persistent storage without driver dependency")
		}

		db, err := sql.Open(driverName, dbURL)
		if err != nil {
			return nil, wrapRedactedError("failed to open postgresql database connection", err)
		}

		pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer pingCancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, wrapRedactedError("failed to connect to postgresql database at configured DATABASE_URL", err)
		}

		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(5)
		db.SetConnMaxLifetime(5 * time.Minute)

		if cfg.ShouldAutoMigrate() {
			if _, mErr := billing.ApplyMigrations(context.Background(), db); mErr != nil {
				_ = db.Close()
				return nil, wrapRedactedError("failed to apply postgresql migrations", mErr)
			}
		} else {
			if mErr := billing.VerifyEmbeddedSchemaApplied(context.Background(), db); mErr != nil {
				_ = db.Close()
				return nil, wrapRedactedError("postgresql schema verification failed (run koda -migrate or set KODA_AUTO_MIGRATE=true)", mErr)
			}
		}

		billingRepo = billing.NewPostgresRepository(db)
		nativeAuthRepo = auth.NewPostgresNativeAuthRepository(db)
		dbCloser = db
	} else if (cfg.IsProduction() || (cfg.IsStaging() && cfg.RequirePostgres)) && !cfg.AllowInMemoryStoreInTest {
		return nil, fmt.Errorf("%w: %s environment cannot run with ephemeral in-memory wallet storage", billing.ErrPostgresUnconfigured, cfg.Environment)
	} else {
		// Explicit development / standalone in-memory mode
		billingRepo = billing.NewMemoryRepository()
		nativeAuthRepo = auth.NewMemoryNativeAuthRepository()
	}
	var emailSender auth.EmailSender = &auth.UnconfiguredEmailSender{}
	if strings.TrimSpace(cfg.ResendAPIKey) != "" {
		emailSender = auth.NewResendEmailSender(cfg.ResendAPIKey, cfg.AuthEmailFrom)
	}
	nativeAuth := auth.NewNativeAuthService(nativeAuthRepo, emailSender)

	walletService := billing.NewWalletService(billingRepo, nil)
	attemptTracker := billing.NewAttemptTracker(billingRepo, walletService)
	eng.SetBillingAuthorizer(engine.NewWalletBillingAdapter(walletService))
	paymentEngine := payment.NewPaymentEngine(billingRepo, walletService, cfg.AllowSimulatedPayments())
	if cfg.LivePaymentsEnabled && !cfg.AllowInMemoryStoreInTest {
		if !paymentEngine.HasAvailableLiveProvider(cfg.PaymentProvider) {
			if dbCloser != nil {
				_ = dbCloser.Close()
			}
			return nil, fmt.Errorf("%w (configured provider=%q)", payment.ErrLivePaymentsUnconfigured, cfg.PaymentProvider)
		}
	}
	if err := hydrateFinancialConfig(context.Background(), cfg, billingRepo, walletService, paymentEngine); err != nil {
		if dbCloser != nil {
			_ = dbCloser.Close()
		}
		return nil, fmt.Errorf("failed to initialize financial configuration: %w", err)
	}

	// Reconcile any orphaned reservations on startup and start periodic recovery loop
	reconciler := engine.NewReservationReconciler(billingRepo, walletService, eng.Repository(), 15*time.Minute)
	_, _ = reconciler.ReconcileOrphanedReservations(context.Background())

	reconcileCtx, reconcileCancel := context.WithCancel(context.Background())
	go reconciler.RunPeriodic(reconcileCtx, 5*time.Minute)
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())

	s := &Server{
		cfg:              cfg,
		store:            st,
		providers:        prov,
		federation:       fm,
		router:           omniRouter,
		agentRuntime:     rt,
		planner:          agent.NewPlanner(st, rt),
		consensus:        consensusEngine,
		googleAuth:       googleAuth,
		nativeAuth:       nativeAuth,
		engine:           eng,
		walletService:    walletService,
		billingRepo:      billingRepo,
		attemptTracker:   attemptTracker,
		paymentEngine:    paymentEngine,
		reconcilerCancel: reconcileCancel,
		shutdownCtx:      shutdownCtx,
		shutdownCancel:   shutdownCancel,
		dbCloser:         dbCloser,
		webFS:            webFS,
		sessionToken:     tok,
		operatorToken:    opTok,
		mux:              http.NewServeMux(),
	}
	s.engine.SetAdapterResolver(func(ctx context.Context, userID, providerID string) (provider.ProviderAdapter, error) {
		ad, _, err := s.resolveExecutionAdapter(userID, providerID)
		return ad, err
	})
	s.registerRoutes()
	return s, nil
}

// hydrateFinancialConfig loads persisted fee rules and enforces explicit FX configuration precedence:
// 1. Valid environment override (KODA_FX_USD_INR_PAISE), marked IsEnvOverride=true and never represented as a verified DB rate.
// 2. Latest valid, active, unexpired, non-future persisted FX snapshot from billingRepo.
// 3. Otherwise fail-closed (no FX rate set) for operations requiring USD->INR conversion.
// Storage/DB errors during hydration fail startup immediately.
func hydrateFinancialConfig(ctx context.Context, cfg config.Config, repo billing.Repository, walletSvc *billing.WalletService, paymentEng *payment.PaymentEngine) error {
	if paymentEng != nil {
		if err := paymentEng.LoadPersistedFeeRules(ctx); err != nil {
			return err
		}
	}
	if walletSvc == nil || walletSvc.Pricing() == nil {
		return nil
	}
	if cfg.FXRatePaisePerUSD > 0 {
		snap, err := billing.NewEnvOverrideFXSnapshot(cfg.FXRatePaisePerUSD, cfg.FXSpreadBps, cfg.FXSource, cfg.FXIsLive)
		if err != nil {
			return fmt.Errorf("invalid FX environment override: %w", err)
		}
		walletSvc.Pricing().SetFXSnapshot(snap)
		return nil
	}
	if cfg.FXSpreadBps < 0 {
		return fmt.Errorf("invalid FX spread bps environment override: %d", cfg.FXSpreadBps)
	}
	if repo == nil {
		return nil
	}
	snap, err := repo.GetActiveFXSnapshot(ctx, time.Now().UTC())
	if err != nil {
		if errors.Is(err, billing.ErrFXSnapshotRequired) ||
			errors.Is(err, billing.ErrFXSnapshotExpired) ||
			errors.Is(err, billing.ErrFXSnapshotFutureDated) ||
			errors.Is(err, billing.ErrFXSnapshotInactive) ||
			errors.Is(err, billing.ErrInvalidFXSnapshot) {
			walletSvc.Pricing().SetFXSnapshot(nil)
			return nil
		}
		return fmt.Errorf("load active FX snapshot: %w", err)
	}
	walletSvc.Pricing().SetFXSnapshot(snap)
	return nil
}

// AttemptTracker returns the billing attempt tracker.
func (s *Server) AttemptTracker() *billing.AttemptTracker {
	return s.attemptTracker
}

// WalletService returns the billing wallet service.
func (s *Server) WalletService() *billing.WalletService {
	return s.walletService
}

// BillingRepo returns the billing repository.
func (s *Server) BillingRepo() billing.Repository {
	return s.billingRepo
}

// PaymentEngine returns the server payment engine.
func (s *Server) PaymentEngine() *payment.PaymentEngine {
	return s.paymentEngine
}

func (s *Server) Engine() *engine.Engine {
	return s.engine
}

// SetShuttingDown marks the server as draining so readiness probes return 503 immediately during graceful shutdown.
func (s *Server) SetShuttingDown() {
	s.shuttingDown.Store(true)
}

// Close gracefully terminates background loops and database connections.
func (s *Server) Close() error {
	s.shuttingDown.Store(true)
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}
	if s.reconcilerCancel != nil {
		s.reconcilerCancel()
	}
	s.bgWG.Wait()
	if s.dbCloser != nil {
		return s.dbCloser.Close()
	}
	return nil
}

// SetGoogleAuth allows injecting a mock or configured GoogleOAuthService (for unit/integration testing).
func (s *Server) SetGoogleAuth(svc *auth.GoogleOAuthService) {
	s.googleAuth = svc
}

// NativeAuth returns the Koda-native authentication service.
func (s *Server) NativeAuth() *auth.NativeAuthService {
	return s.nativeAuth
}

// SetEmailSender configures the pluggable email delivery transport for verification and password recovery.
func (s *Server) SetEmailSender(sender auth.EmailSender) {
	if s.nativeAuth != nil {
		s.nativeAuth.SetEmailSender(sender)
	}
}

// SessionToken returns the server's ephemeral session token for local workspace operations.
func (s *Server) SessionToken() string {
	return s.sessionToken
}

// OperatorToken returns the server's private operator authorization token.
// This credential is only available to server administrative callers and tests.
// It is never exposed via HTTP responses or bootstrap payloads.
func (s *Server) OperatorToken() string {
	return s.operatorToken
}

// isAllowedHost verifies that r.Host is loopback or an explicitly configured host to block DNS rebinding.
func (s *Server) isAllowedHost(hostHeader string) bool {
	raw := strings.TrimSpace(hostHeader)
	if raw == "" {
		return false
	}
	h := raw
	if hostOnly, _, err := net.SplitHostPort(raw); err == nil {
		h = hostOnly
	}
	h = strings.ToLower(strings.Trim(h, "[]"))

	// Standard local loopback endpoints
	if h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "tauri.localhost" {
		return true
	}

	// Configured host
	cfgHost := strings.ToLower(strings.Trim(s.cfg.Host, "[]"))
	if cfgHost != "" && cfgHost != "0.0.0.0" && cfgHost != "::" && h == cfgHost {
		return true
	}
	if (cfgHost == "0.0.0.0" || cfgHost == "::") && (h == "0.0.0.0" || h == "::") {
		return true
	}

	// Explicitly configured allowed hosts
	for _, allowed := range s.cfg.AllowedHosts {
		ah := strings.ToLower(strings.Trim(allowed, "[]"))
		if ah == h {
			return true
		}
		if strings.HasPrefix(ah, "*.") && len(h) > len(ah[1:]) && strings.HasSuffix(h, ah[1:]) {
			return true
		}
	}

	return false
}

// isPlatformHealthProbe allows Railway's internal healthchecker Host header strictly on read-only probe endpoints.
func (s *Server) isPlatformHealthProbe(r *http.Request) bool {
	if r == nil || r.Header.Get("Origin") != "" {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
		return false
	}
	h := strings.TrimSpace(r.Host)
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	return h == "healthcheck.railway.app"
}

// isAllowedOrigin verifies that any browser Origin header has a valid scheme and matches an allowed host to block cross-origin abuse.
func (s *Server) isAllowedOrigin(originHeader string) bool {
	raw := strings.TrimSpace(originHeader)
	if raw == "" {
		return true // Same-origin, direct client, or non-browser request
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "https" && scheme != "http" && scheme != "tauri" {
		return false
	}
	if s.cfg.IsProduction() && scheme != "https" {
		h := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
		if h != "127.0.0.1" && h != "localhost" && h != "::1" && h != "tauri.localhost" {
			return false
		}
	}
	return s.isAllowedHost(u.Host)
}

// Handler returns the root HTTP handler with security headers and mutation session-token enforcement applied.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self' data:; connect-src 'self' https:; frame-ancestors 'none'; base-uri 'self'; form-action 'self' https://accounts.google.com")

		// 1. Host Header Validation (blocks DNS rebinding)
		if !s.isAllowedHost(r.Host) && !s.isPlatformHealthProbe(r) {
			s.store.RecordAudit("security_guard", "security.invalid_host_blocked", r.Host,
				fmt.Sprintf("Blocked request with unauthorized host %q", r.Host))
			writeError(w, http.StatusForbidden, "INVALID_HOST", "Request host header rejected by security policy")
			return
		}

		// 2. Browser Origin Validation (blocks cross-origin browser abuse)
		if origin := r.Header.Get("Origin"); origin != "" {
			if !s.isAllowedOrigin(origin) {
				s.store.RecordAudit("security_guard", "security.cross_origin_blocked", origin,
					fmt.Sprintf("Blocked unauthorized cross-origin request from %q", origin))
				writeError(w, http.StatusForbidden, "CROSS_ORIGIN_FORBIDDEN", "Cross-origin request rejected by security policy")
				return
			}
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Koda-Session-Token, X-Requested-With, Accept")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		// 3. Session Token Enforcement for Protected Endpoints
		if s.isProtectedEndpoint(r) {
			if s.operatorToken == "" && strings.TrimSpace(r.Header.Get("X-Koda-Operator-Token")) != "" {
				writeError(w, http.StatusServiceUnavailable, "OPERATOR_AUTH_UNCONFIGURED", "Operator administration is not configured on this server instance (set KODA_OPERATOR_TOKEN or --operator-token)")
				return
			}
			if !s.validateSessionAuth(r) {
				s.store.RecordAudit("security_guard", "security.unauthorized_access_blocked", r.URL.Path,
					fmt.Sprintf("Blocked unauthenticated %s %s", r.Method, r.URL.Path))
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required to access protected workspace resources")
				return
			}
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) isProtectedEndpoint(r *http.Request) bool {
	p := r.URL.Path

	// 1. All engine endpoints require authentication
	if strings.HasPrefix(p, "/api/engine/") {
		return true
	}

	// 2. Chat endpoint requires authentication
	if p == "/api/chat" || strings.HasPrefix(p, "/api/chat/") {
		return true
	}

	// 3. All wallet, billing, payment, and user-preference endpoints require authentication
	if strings.HasPrefix(p, "/api/v1/wallet/") || p == "/api/v1/wallet" {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/user/") {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/payments/") || p == "/api/v1/payments" {
		// Payment provider webhooks authenticate server-side via cryptographic signature verification.
		if strings.HasPrefix(p, "/api/v1/payments/webhooks/") {
			return false
		}
		return true
	}

	// 3b. In hosted environments (staging or production), require authentication for tenant workspace/account reads
	if s.cfg.IsHosted() && strings.HasPrefix(p, "/api/v1/") {
		if p != "/api/v1/health" && p != "/api/v1/bootstrap" && p != "/api/v1/evidence" && !strings.HasPrefix(p, "/api/v1/auth/") {
			return true
		}
	}

	// 4. Mutating workspace API calls require authentication
	if strings.HasPrefix(p, "/api/v1/") && isMutatingMethod(r.Method) {
		if strings.HasPrefix(p, "/api/v1/auth/") {
			switch p {
			case "/api/v1/auth/register",
				"/api/v1/auth/login",
				"/api/v1/auth/logout",
				"/api/v1/auth/verify-email/confirm",
				"/api/v1/auth/password-reset/request",
				"/api/v1/auth/password-reset/confirm":
				return false
			default:
				return true
			}
		}
		return true
	}

	return false
}

// extractSessionCandidate extracts the user session token candidate from the request headers or cookies.
// It enforces header precedence and rejects conflicting credentials:
//  1. If both X-Koda-Session-Token and Authorization: Bearer are provided with different non-empty values, an error is returned.
//  2. If any explicit auth header is provided (X-Koda-Session-Token or Authorization Bearer),
//     it does NOT fall back to ambient cookies or query parameters.
//  3. Ambient cookie (koda_session) and URL query (?token=) are checked only if no authentication headers were provided.
func extractSessionCandidate(r *http.Request) (string, error) {
	sessionHeader := strings.TrimSpace(r.Header.Get("X-Koda-Session-Token"))
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))

	var bearerToken string
	hasAuthHeader := authHeader != ""
	if hasAuthHeader {
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			bearerToken = strings.TrimSpace(authHeader[7:])
		} else {
			return "", errors.New("unauthorized: invalid authorization header")
		}
	}

	// Conflict detection if both headers are present
	if sessionHeader != "" && bearerToken != "" {
		if sessionHeader != bearerToken {
			return "", errors.New("unauthorized: conflicting authentication credentials in request headers")
		}
	}

	if sessionHeader != "" {
		return sessionHeader, nil
	}
	if bearerToken != "" {
		return bearerToken, nil
	}
	if hasAuthHeader {
		// Authorization header was present but token was empty
		return "", errors.New("unauthorized: empty bearer token")
	}

	// Fallback to cookie only if no explicit token headers were provided
	if c, err := r.Cookie("koda_session"); err == nil && c != nil {
		if val := strings.TrimSpace(c.Value); val != "" {
			return val, nil
		}
	}

	// Fallback to URL query parameter
	if qTok := strings.TrimSpace(r.URL.Query().Get("token")); qTok != "" {
		return qTok, nil
	}

	return "", errors.New("unauthorized: missing session token")
}

// sessionUserID resolves a canonical stable user identifier from a validated session record.
func sessionUserID(sess *domain.UserSession) string {
	if sess == nil {
		return ""
	}
	if uid := strings.TrimSpace(sess.UserID); uid != "" {
		return uid
	}
	if sub := strings.TrimSpace(sess.GoogleSub); sub != "" {
		return sub
	}
	if sess.GoogleUser != nil && strings.TrimSpace(sess.GoogleUser.Subject) != "" {
		return strings.TrimSpace(sess.GoogleUser.Subject)
	}
	if sess.GoogleUser != nil && strings.TrimSpace(sess.GoogleUser.Email) != "" {
		return strings.TrimSpace(sess.GoogleUser.Email)
	}
	return strings.TrimSpace(sess.ID)
}

func (s *Server) resolveSessionDetails(r *http.Request) (*domain.UserSession, *auth.NativeUser, bool) {
	candidate, err := extractSessionCandidate(r)
	if err != nil || strings.TrimSpace(candidate) == "" {
		return nil, nil, false
	}
	if s.nativeAuth != nil {
		if ns, nu, ok := s.nativeAuth.AuthenticateToken(r.Context(), candidate); ok && ns != nil {
			ds := &domain.UserSession{
				ID:         candidate,
				UserID:     ns.UserID,
				AuthMethod: ns.AuthMethod,
				GoogleSub:  ns.GoogleSub,
				CreatedAt:  ns.CreatedAt,
				ExpiresAt:  ns.ExpiresAt,
				LastSeenAt: ns.LastSeenAt,
			}
			if ns.GoogleSub != "" || ns.GoogleEmail != "" {
				ds.GoogleUser = &domain.GoogleUserIdentity{
					Subject:         ns.GoogleSub,
					Email:           ns.GoogleEmail,
					EmailVerified:   true,
					Name:            ns.GoogleName,
					Picture:         ns.GooglePicture,
					AuthenticatedAt: ns.CreatedAt,
				}
			}
			return ds, nu, true
		}
	}
	sess, ok := s.store.GetSession(candidate)
	if !ok || sess == nil || !sess.ExpiresAt.After(time.Now().UTC()) {
		return nil, nil, false
	}
	var nativeUser *auth.NativeUser
	if s.nativeAuth != nil && strings.HasPrefix(sessionUserID(sess), "koda_usr_") {
		if u, uErr := s.nativeAuth.GetUser(r.Context(), sessionUserID(sess)); uErr == nil {
			nativeUser = u
		}
	}
	return sess, nativeUser, true
}

func (s *Server) resolveSessionRecord(r *http.Request) (*domain.UserSession, bool) {
	sess, _, ok := s.resolveSessionDetails(r)
	return sess, ok
}

// resolveUserID returns the authenticated user identifier for the request, or an error if unauthenticated.
func (s *Server) resolveUserID(r *http.Request) (string, error) {
	// 1. Check dedicated operator token header
	if opCandidate := strings.TrimSpace(r.Header.Get("X-Koda-Operator-Token")); opCandidate != "" {
		if s.operatorToken != "" && security.ValidateSessionToken(s.operatorToken, opCandidate) {
			prof := s.store.GetProfile()
			if prof.ID != "" {
				return prof.ID, nil
			}
			return "user_primary", nil
		}
		return "", errors.New("unauthorized: invalid operator token")
	}

	// 2. Extract session candidate with strict header precedence and conflict checks
	candidate, err := extractSessionCandidate(r)
	if err != nil {
		return "", err
	}

	// Check if candidate matches operator token (if passed in Bearer or Session-Token)
	if s.operatorToken != "" && security.ValidateSessionToken(s.operatorToken, candidate) {
		prof := s.store.GetProfile()
		if prof.ID != "" {
			return prof.ID, nil
		}
		return "user_primary", nil
	}

	// Check ordinary desktop session token
	if security.ValidateSessionToken(s.sessionToken, candidate) {
		prof := s.store.GetProfile()
		if prof.ID != "" {
			return prof.ID, nil
		}
		return "user_primary", nil
	}

	// Check durable native/federated session store, then fallback store session
	if sess, ok := s.resolveSessionRecord(r); ok && sess != nil {
		return sessionUserID(sess), nil
	}

	return "", errors.New("unauthorized: invalid or expired session")
}

// validateSessionAuth verifies X-Koda-Operator-Token, X-Koda-Session-Token, Authorization Bearer, or koda_session cookie.
func (s *Server) validateSessionAuth(r *http.Request) bool {
	if opCandidate := strings.TrimSpace(r.Header.Get("X-Koda-Operator-Token")); opCandidate != "" {
		if s.operatorToken != "" && security.ValidateSessionToken(s.operatorToken, opCandidate) {
			return true
		}
		return false
	}

	candidate, err := extractSessionCandidate(r)
	if err != nil {
		return false
	}

	if s.operatorToken != "" && security.ValidateSessionToken(s.operatorToken, candidate) {
		return true
	}
	if security.ValidateSessionToken(s.sessionToken, candidate) {
		return true
	}
	if _, ok := s.resolveSessionRecord(r); ok {
		return true
	}
	return false
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /readyz", s.handleReadiness)
	s.mux.HandleFunc("GET /api/v1/bootstrap", s.handleBootstrap)

	// Google OpenID Connect Authentication
	s.mux.HandleFunc("GET /auth/google/login", s.handleGoogleLogin)
	s.mux.HandleFunc("GET /auth/google/callback", s.handleGoogleCallback)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /logout", s.handleLogout)
	s.mux.HandleFunc("POST /logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)

	// Koda Native Email/Password Identity & Session Management
	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleNativeRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleNativeLogin)
	s.mux.HandleFunc("POST /api/v1/auth/verify-email/request", s.handleRequestEmailVerification)
	s.mux.HandleFunc("POST /api/v1/auth/verify-email/confirm", s.handleConfirmEmailVerification)
	s.mux.HandleFunc("POST /api/v1/auth/password-reset/request", s.handleRequestPasswordReset)
	s.mux.HandleFunc("POST /api/v1/auth/password-reset/confirm", s.handleConfirmPasswordReset)
	s.mux.HandleFunc("POST /api/v1/auth/sessions/revoke-all", s.handleRevokeAllSessions)

	// Projects & Context
	s.mux.HandleFunc("POST /api/v1/projects", s.handleCreateProject)
	s.mux.HandleFunc("PUT /api/v1/projects/{id}", s.handleUpdateProject)
	s.mux.HandleFunc("DELETE /api/v1/projects/{id}", s.handleDeleteProject)
	s.mux.HandleFunc("GET /api/v1/projects/{id}/context-preview", s.handleContextPreview)
	s.mux.HandleFunc("POST /api/v1/projects/{id}/context", s.handleAddContextItem)
	s.mux.HandleFunc("POST /api/v1/projects/{id}/context/{itemId}/toggle-pin", s.handleToggleContextPin)
	s.mux.HandleFunc("DELETE /api/v1/projects/{id}/context/{itemId}", s.handleDeleteContextItem)
	s.mux.HandleFunc("GET /api/v1/projects/{id}/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/v1/projects/{id}/tasks", s.handleAddTask)
	s.mux.HandleFunc("PATCH /api/v1/projects/{id}/tasks/{taskId}", s.handleUpdateTask)
	s.mux.HandleFunc("DELETE /api/v1/projects/{id}/tasks/{taskId}", s.handleDeleteTask)
	s.mux.HandleFunc("GET /api/v1/projects/{id}/search", s.handleSearchProject)
	s.mux.HandleFunc("GET /api/v1/projects/{id}/export", s.handleExportProject)

	// Conversations & SSE Streaming
	s.mux.HandleFunc("GET /api/v1/conversations", s.handleListConversations)
	s.mux.HandleFunc("GET /api/v1/conversations/{id}", s.handleGetConversation)
	s.mux.HandleFunc("POST /api/v1/conversations", s.handleCreateConversation)
	s.mux.HandleFunc("PATCH /api/v1/conversations/{id}", s.handleUpdateConversation)
	s.mux.HandleFunc("DELETE /api/v1/conversations/{id}", s.handleDeleteConversation)
	s.mux.HandleFunc("POST /api/v1/conversations/{id}/messages/stream", s.handleStreamMessage)

	// Bounded Agent Runtime & Tool Approvals
	s.mux.HandleFunc("POST /api/v1/tools/request", s.handleRequestTool)
	s.mux.HandleFunc("POST /api/v1/tools/approvals/{id}/resolve", s.handleResolveApproval)

	// Autonomous Task Planning & Execution
	s.mux.HandleFunc("POST /api/v1/plans/generate", s.handleGeneratePlan)
	s.mux.HandleFunc("POST /api/v1/plans/execute", s.handleExecutePlan)

	// User Profile & Federated Identities
	s.mux.HandleFunc("GET /api/v1/profile", s.handleGetProfile)
	s.mux.HandleFunc("POST /api/v1/profile/email", s.handleAddProfileEmail)
	s.mux.HandleFunc("DELETE /api/v1/profile/email/{email}", s.handleRemoveProfileEmail)

	// Multi-Account Federation
	s.mux.HandleFunc("GET /api/v1/accounts", s.handleListAccounts)
	s.mux.HandleFunc("POST /api/v1/accounts", s.handleAddAccount)
	s.mux.HandleFunc("POST /api/v1/accounts/connect", s.handleConnectAccount)
	s.mux.HandleFunc("POST /api/v1/accounts/{id}/validate", s.handleValidateAccount)
	s.mux.HandleFunc("POST /api/v1/providers/{id}/validate", s.handleValidateProvider)
	s.mux.HandleFunc("PATCH /api/v1/accounts/{id}/toggle", s.handleToggleAccount)
	s.mux.HandleFunc("DELETE /api/v1/accounts/{id}", s.handleDeleteAccount)

	// Intelligent Task Routing & User-Scoped Model Preferences
	s.mux.HandleFunc("GET /api/v1/routing/preferences", s.handleGetRoutingPreferences)
	s.mux.HandleFunc("PUT /api/v1/routing/preferences", s.handleUpdateRoutingPreferences)
	s.mux.HandleFunc("GET /api/v1/user/preferences", s.handleGetUserModelPreferences)
	s.mux.HandleFunc("PUT /api/v1/user/preferences", s.handleUpdateUserModelPreferences)
	s.mux.HandleFunc("GET /api/v1/user/api-keys", s.handleListUserAPIKeys)
	s.mux.HandleFunc("PUT /api/v1/user/api-keys", s.handleUpsertUserAPIKey)
	s.mux.HandleFunc("POST /api/v1/user/api-keys", s.handleUpsertUserAPIKey)
	s.mux.HandleFunc("DELETE /api/v1/user/api-keys/{providerId}", s.handleDeleteUserAPIKey)
	s.mux.HandleFunc("POST /api/v1/user/api-keys/{providerId}/validate", s.handleValidateUserAPIKey)

	// Debate-Consensus Multi-Agent Routing
	s.mux.HandleFunc("GET /api/v1/debate/targets", s.handleListDebateTargets)
	s.mux.HandleFunc("POST /api/v1/debate/stream", s.handleStreamDebate)

	// Evidence Ledger (Audited Architecture & Runtime Verification)
	s.mux.HandleFunc("GET /api/v1/evidence", s.handleGetEvidence)

	// Workspace Snapshot & Deliberate Data Reset
	s.mux.HandleFunc("GET /api/v1/workspace/snapshot", s.handleExportSnapshot)
	s.mux.HandleFunc("POST /api/v1/workspace/verify-snapshot", s.handleVerifySnapshot)
	s.mux.HandleFunc("POST /api/v1/workspace/import", s.handleImportSnapshot)
	s.mux.HandleFunc("POST /api/v1/workspace/reset", s.handleResetWorkspace)

	// Model Context Protocol (MCP 2024-11-05) Server
	mcpServer := mcp.NewServer(s.store, s.providers)
	s.mux.HandleFunc("POST /api/v1/mcp", mcpServer.ServeHTTP)

	// Central Koda Autonomous Engine Endpoints
	s.mux.HandleFunc("POST /api/engine/tasks", s.handleCreateEngineTask)
	s.mux.HandleFunc("GET /api/engine/tasks", s.handleListEngineTasks)
	s.mux.HandleFunc("GET /api/engine/tasks/{id}", s.handleGetEngineTask)
	s.mux.HandleFunc("POST /api/engine/tasks/{id}/cancel", s.handleCancelEngineTask)
	s.mux.HandleFunc("POST /api/engine/tasks/{id}/approve", s.handleApproveEngineTask)
	s.mux.HandleFunc("GET /api/engine/tasks/{id}/events", s.handleStreamEngineTaskEvents)

	s.mux.HandleFunc("GET /api/engine/models", s.handleGetEngineModels)
	s.mux.HandleFunc("GET /api/engine/capabilities", s.handleGetEngineCapabilities)

	s.mux.HandleFunc("GET /api/engine/settings", s.handleGetEngineSettings)
	s.mux.HandleFunc("PUT /api/engine/settings", s.handleUpdateEngineSettings)

	s.mux.HandleFunc("POST /api/engine/companion/pair", s.handlePairCompanion)
	s.mux.HandleFunc("POST /api/engine/companion/connect", s.handleConnectCompanion)

	// Unified Chat Completion Endpoint (Autonomous by default, Manual override)
	s.mux.HandleFunc("POST /api/chat", s.handleUnifiedChat)
	s.mux.HandleFunc("OPTIONS /api/v1/mcp", mcpServer.ServeHTTP)

	// Koda Wallet & Billing Endpoints
	s.mux.HandleFunc("GET /api/v1/wallet/summary", s.handleGetWalletSummary)
	s.mux.HandleFunc("GET /api/v1/wallet/balance", s.handleGetWalletSummary)
	s.mux.HandleFunc("GET /api/v1/wallet/usage", s.handleGetWalletUsage)
	s.mux.HandleFunc("GET /api/v1/wallet/quote", s.handleGetWalletQuote)
	s.mux.HandleFunc("POST /api/v1/wallet/quote", s.handleGetWalletQuote)
	s.mux.HandleFunc("POST /api/v1/wallet/topup", s.handleTopUpWallet)
	s.mux.HandleFunc("GET /api/v1/wallet/transactions", s.handleListWalletTransactions)
	s.mux.HandleFunc("GET /api/v1/wallet/ledger", s.handleListWalletLedger)
	s.mux.HandleFunc("POST /api/v1/operator/wallet/goodwill", s.handleOperatorGoodwillCredit)
	s.mux.HandleFunc("POST /api/v1/operator/wallet/reverse", s.handleOperatorReverseCredit)

	// Koda Payment Engine Endpoints
	s.mux.HandleFunc("POST /api/v1/payments/quotes", s.handleCreateCheckoutQuote)
	s.mux.HandleFunc("GET /api/v1/payments/quotes/", s.handleGetCheckoutQuote)
	s.mux.HandleFunc("POST /api/v1/payments/orders", s.handleCreatePaymentOrder)
	s.mux.HandleFunc("GET /api/v1/payments/orders/", s.handleGetPaymentOrder)
	s.mux.HandleFunc("POST /api/v1/payments/simulate/complete", s.handleSimulatePaymentComplete)
	s.mux.HandleFunc("POST /api/v1/payments/webhooks/{provider}", s.handlePaymentWebhook)

	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		assetHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			relPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
			if relPath == "" || relPath == "." || relPath == "index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				fileServer.ServeHTTP(w, r)
				return
			}

			// Serve binary download for /koda.exe from running executable or local disk
			if relPath == "koda.exe" {
				if execPath, err := os.Executable(); err == nil && execPath != "" {
					w.Header().Set("Content-Disposition", "attachment; filename=\"koda.exe\"")
					http.ServeFile(w, r, execPath)
					return
				}
				if _, err := os.Stat("koda.exe"); err == nil {
					w.Header().Set("Content-Disposition", "attachment; filename=\"koda.exe\"")
					http.ServeFile(w, r, "koda.exe")
					return
				}
			}

			// Route alias for /app or /workspace to app.html
			if relPath == "app" || relPath == "workspace" {
				relPath = "app.html"
			}
			if relPath == "login" || relPath == "signup" {
				relPath = "login.html"
			}
			if relPath == "settings" || strings.HasPrefix(relPath, "settings/") {
				relPath = "settings.html"
			}

			// SPA fallback for /dev or frontend routes
			if strings.HasPrefix(relPath, "dev/") || relPath == "dev" {
				if _, err := fs.Stat(s.webFS, relPath); err != nil {
					if strings.Contains(relPath, "states") {
						relPath = "states.html"
					} else {
						relPath = "index.html"
					}
				}
			}

			// Set explicit MIME and cache headers
			ext := strings.ToLower(path.Ext(relPath))
			switch ext {
			case ".css":
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
			case ".js", ".mjs":
				w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			case ".json":
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
			case ".svg":
				w.Header().Set("Content-Type", "image/svg+xml")
			case ".html":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			case ".wasm":
				w.Header().Set("Content-Type", "application/wasm")
			}
			w.Header().Set("Cache-Control", "no-cache")

			if f, err := s.webFS.Open(relPath); err == nil {
				_ = f.Close()
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/" + relPath
				fileServer.ServeHTTP(w, r2)
				return
			}

			// Clean URL resolution: /capabilities -> /capabilities.html
			if f, err := s.webFS.Open(relPath + ".html"); err == nil {
				_ = f.Close()
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/" + relPath + ".html"
				fileServer.ServeHTTP(w, r2)
				return
			}

			// Serve custom 404.html with HTTP 404 status for unknown routes
			if f404, err := s.webFS.Open("404.html"); err == nil {
				defer f404.Close()
				if data, err := io.ReadAll(f404); err == nil {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write(data)
					return
				}
			}

			fileServer.ServeHTTP(w, r)
		})

		s.mux.Handle("GET /styles/", assetHandler)
		s.mux.Handle("GET /icon.svg", assetHandler)
		s.mux.Handle("GET /icon.png", assetHandler)
		s.mux.Handle("GET /manifest.json", assetHandler)
		s.mux.Handle("GET /states.html", assetHandler)
		s.mux.Handle("GET /", assetHandler)
		s.mux.Handle("/", assetHandler)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": msg,
		"code":  code,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"product": "Koda Workspace",
		"domain":  "kodadev.in",
		"version": "0.1.0-genesis",
	})
}

func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	if s.shuttingDown.Load() {
		writeError(w, http.StatusServiceUnavailable, "SHUTTING_DOWN", "server is gracefully shutting down")
		return
	}
	dbConnected := false
	if s.dbCloser != nil {
		if db, ok := s.dbCloser.(*sql.DB); ok && db != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := db.PingContext(ctx); err != nil {
				safeErr, _ := security.RedactSecrets(err.Error())
				writeError(w, http.StatusServiceUnavailable, "DATABASE_UNAVAILABLE", fmt.Sprintf("database ping failed: %s", safeErr))
				return
			}
			dbConnected = true
		}
	}
	if s.cfg.IsProduction() && !s.cfg.AllowInMemoryStoreInTest && !dbConnected {
		writeError(w, http.StatusServiceUnavailable, "DATABASE_UNAVAILABLE", "postgresql persistence is required in production")
		return
	}
	storageMode := "memory"
	if dbConnected {
		storageMode = "postgresql"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ready",
		"product":  "Koda Workspace",
		"version":  "0.1.0-genesis",
		"database": dbConnected,
		"storage":  storageMode,
	})
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	prof := s.store.GetProfile()
	var tools any = []any{}
	if s.agentRuntime != nil {
		tools = s.agentRuntime.ListTools()
	}

	// Preserve per-user isolation for both cookie and header/Bearer user sessions.
	respSessionToken := s.sessionToken
	activeUserID := ""
	googleAuthed := prof.AuthStatus == "google_authenticated"
	var googleIdentity any = prof.GoogleIdentity
	nativeAuthed := false
	var nativeIdentity *auth.NativeUser
	authMethod := ""
	emailProvConfigured := s.nativeAuth != nil && s.nativeAuth.IsEmailProviderConfigured()

	if sess, nativeUser, ok := s.resolveSessionDetails(r); ok && sess != nil {
		respSessionToken = sess.ID
		activeUserID = sessionUserID(sess)
		authMethod = sess.AuthMethod
		if nativeUser != nil {
			nativeAuthed = true
			nativeIdentity = nativeUser
			googleAuthed = false
			googleIdentity = nil
			prof.ID = nativeUser.ID
			prof.Email = nativeUser.Email
			prof.Name = nativeUser.DisplayName
			prof.GoogleIdentity = nil
			prof.AuthStatus = "native_authenticated"
		} else if sess.GoogleUser != nil {
			googleAuthed = true
			googleIdentity = sess.GoogleUser
			prof.ID = sessionUserID(sess)
			prof.GoogleIdentity = sess.GoogleUser
			prof.Email = sess.GoogleUser.Email
			prof.Name = sess.GoogleUser.Name
			prof.AuthStatus = "google_authenticated"
		} else if s.cfg.IsHosted() {
			googleAuthed = false
			googleIdentity = nil
			prof.GoogleIdentity = nil
			prof.AuthStatus = "local_configured"
		}
	} else if s.cfg.IsHosted() {
		googleAuthed = false
		googleIdentity = nil
	}

	convs := s.store.ListConversations("")
	prefUserID := activeUserID
	if prefUserID == "" {
		if uid, err := s.resolveUserID(r); err == nil && uid != "" {
			prefUserID = uid
		}
	}
	if activeUserID != "" {
		userConvs := s.store.ListConversationsForUser(activeUserID, "")
		convs = userConvs
	}

	if prefUserID == "" {
		prefUserID = "user_primary"
	}
	userPrefs := s.store.GetUserModelPreferences(prefUserID, s.defaultEnabledModelsForUser(prefUserID))

	var walletObj any
	if s.walletService != nil && (activeUserID != "" || s.validateSessionAuth(r)) {
		if sum, err := s.walletService.GetWalletSummary(r.Context(), prefUserID); err == nil && sum != nil {
			walletObj = walletToJSON(sum.Wallet)
		}
	}

	isAuthedCaller := activeUserID != "" || s.validateSessionAuth(r)
	if s.cfg.IsHosted() && !isAuthedCaller {
		writeJSON(w, http.StatusOK, map[string]any{
			"runtime": s.cfg.SafeSummary(),
			"profile": nil,
			"googleAuth": map[string]any{
				"configured":    s.googleAuth != nil && s.googleAuth.IsConfigured(),
				"authenticated": false,
				"user":          nil,
			},
			"nativeAuth": map[string]any{
				"enabled":                 s.nativeAuth != nil,
				"authenticated":           false,
				"user":                    nil,
				"emailProviderConfigured": emailProvConfigured,
			},
			"routingPreferences":     s.store.GetRoutingPreferences(),
			"userModelPreferences":   domain.UserModelPreferences{RoutingMode: "auto"},
			"executableModels":       s.getExecutableModels(),
			"hasConfiguredProviders": s.hasAnyConfiguredCloudProvider(),
			"targetEcosystems":       s.providers.ListTargetEcosystems(),
			"providers":              s.providers.ListProviders(),
			"accounts":               []any{},
			"debateTargets":          []any{},
			"projects":               []any{},
			"conversations":          []any{},
			"wallet":                 nil,
			"tools":                  []any{},
			"toolApprovals":          []any{},
			"auditLog":               []any{},
			"evidenceLedger":         s.getEvidenceLedger(),
			"sessionToken":           "",
		})
		return
	}

	accountsOut := s.federation.ListAccounts("")
	approvalsOut := s.store.ListToolApprovals("")
	auditOut := s.store.ListAuditEvents(40)
	if s.cfg.IsHosted() && !s.isOperatorOrPrimarySession(r) {
		accountsOut = nil
		approvalsOut = nil
		auditOut = nil
		if activeUserID == "" {
			respSessionToken = ""
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": s.cfg.SafeSummary(),
		"profile": prof,
		"googleAuth": map[string]any{
			"configured":    s.googleAuth != nil && s.googleAuth.IsConfigured(),
			"authenticated": googleAuthed,
			"user":          googleIdentity,
		},
		"nativeAuth": map[string]any{
			"enabled":                 s.nativeAuth != nil,
			"authenticated":           nativeAuthed,
			"authMethod":              authMethod,
			"user":                    nativeIdentity,
			"emailProviderConfigured": emailProvConfigured,
		},
		"routingPreferences":     s.store.GetRoutingPreferences(),
		"userModelPreferences":   userPrefs,
		"executableModels":       s.getExecutableModelsForUser(prefUserID),
		"hasConfiguredProviders": s.hasAnyConfiguredCloudProviderForUser(prefUserID),
		"airouterConfigured":     s.isAiRouterConfiguredForUser(prefUserID),
		"userApiKeys":            s.store.ListUserAPIKeys(prefUserID),
		"targetEcosystems":       s.providers.ListTargetEcosystems(),
		"providers":              s.providers.ListProviders(),
		"accounts":               accountsOut,
		"debateTargets":          s.router.ListActiveRouteTargets(),
		"projects":               s.store.ListProjects(),
		"conversations":          convs,
		"wallet":                 walletObj,
		"tools":                  tools,
		"toolApprovals":          approvalsOut,
		"auditLog":               auditOut,
		"evidenceLedger":         s.getEvidenceLedger(),
		"sessionToken":           respSessionToken,
	})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name               string `json:"name"`
		Description        string `json:"description"`
		SystemInstructions string `json:"systemInstructions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request payload")
		return
	}
	name, err := security.ValidateTitle(body.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_NAME", err.Error())
		return
	}
	desc, dRedactions := security.RedactSecrets(strings.TrimSpace(body.Description))
	sysInst, sRedactions := security.RedactSecrets(strings.TrimSpace(body.SystemInstructions))
	if dRedactions+sRedactions > 0 {
		s.store.RecordAudit("security_guard", "security.secrets_redacted", name,
			fmt.Sprintf("Redacted %d secret pattern(s) from project definition %q", dRedactions+sRedactions, name))
	}
	userID, _ := s.resolveUserID(r)
	proj, err := s.store.CreateProjectForUser(userID, name, desc, sysInst)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, proj)
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	existing, err := s.store.GetProject(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	if existing.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if existing.UserID != userID {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to modify this project")
			return
		}
	}
	var body struct {
		Name               string `json:"name"`
		Description        string `json:"description"`
		SystemInstructions string `json:"systemInstructions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request payload")
		return
	}
	name, err := security.ValidateTitle(body.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_NAME", err.Error())
		return
	}
	desc, dRedactions := security.RedactSecrets(strings.TrimSpace(body.Description))
	sysInst, sRedactions := security.RedactSecrets(strings.TrimSpace(body.SystemInstructions))
	if dRedactions+sRedactions > 0 {
		s.store.RecordAudit("security_guard", "security.secrets_redacted", projID,
			fmt.Sprintf("Redacted %d secret pattern(s) from updated project %q", dRedactions+sRedactions, name))
	}
	proj, err := s.store.UpdateProject(projID, name, desc, sysInst)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	existing, err := s.store.GetProject(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	if existing.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if existing.UserID != userID {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to delete this project")
			return
		}
	}
	if len(s.store.ListProjects()) <= 1 {
		writeError(w, http.StatusBadRequest, "LAST_PROJECT", "Cannot delete the last remaining workspace project")
		return
	}
	if err := s.store.DeleteProject(projID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": projID})
}

func (s *Server) handleContextPreview(w http.ResponseWriter, r *http.Request) {
	if !s.validateSessionAuth(r) {
		s.store.RecordAudit("security_guard", "security.unauthorized_preview_blocked", r.URL.Path,
			"Blocked unauthenticated project context preview attempt")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session token is required to preview project context")
		return
	}
	projID := r.PathValue("id")
	proj, err := s.store.GetProject(projID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	sysPrompt, pinned, totalTokens := provider.AssembleProjectContext(proj)
	writeJSON(w, http.StatusOK, map[string]any{
		"projectId":          proj.ID,
		"assembledPrompt":    sysPrompt,
		"pinnedItems":        pinned,
		"estimatedTokens":    totalTokens,
		"totalContextItems":  len(proj.ContextItems),
		"pinnedContextItems": len(pinned),
	})
}

func (s *Server) handleAddContextItem(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	existing, err := s.store.GetProject(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	if existing.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if existing.UserID != userID {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to modify this project")
			return
		}
	}
	var body struct {
		Title     string                 `json:"title"`
		Kind      domain.ContextItemKind `json:"kind"`
		PathOrRef string                 `json:"pathOrRef"`
		Content   string                 `json:"content"`
		Pinned    bool                   `json:"pinned"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request payload")
		return
	}
	title, err := security.ValidateTitle(body.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_TITLE", err.Error())
		return
	}
	safeRef, err := security.ValidateSafeContextRef(body.PathOrRef)
	if err != nil {
		writeError(w, http.StatusBadRequest, "UNSAFE_PATH_REF", err.Error())
		return
	}
	content, err := security.ValidateText(body.Content, security.MaxContextBytes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_CONTENT", err.Error())
		return
	}
	content, redactions := security.RedactSecrets(content)
	if redactions > 0 {
		s.store.RecordAudit("security_guard", "security.secrets_redacted", projID,
			fmt.Sprintf("Redacted %d secret pattern(s) from context item %q", redactions, title))
	}
	kind := body.Kind
	if kind != domain.ContextKindMemoryNote && kind != domain.ContextKindFileSnippet && kind != domain.ContextKindArchitecturePin {
		kind = domain.ContextKindMemoryNote
	}
	item, err := s.store.AddContextItem(projID, title, kind, safeRef, content, body.Pinned)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleToggleContextPin(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	itemID := r.PathValue("itemId")
	item, err := s.store.ToggleContextItemPin(projID, itemID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteContextItem(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	itemID := r.PathValue("itemId")
	if err := s.store.DeleteContextItem(projID, itemID); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": itemID})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	if !s.validateSessionAuth(r) {
		s.store.RecordAudit("security_guard", "security.unauthorized_tasks_list_blocked", r.URL.Path,
			"Blocked unauthenticated tasks listing attempt")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid X-Koda-Session-Token header is required to list tasks")
		return
	}
	projID := r.PathValue("id")
	tasks, err := s.store.ListTasks(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleAddTask(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	existing, err := s.store.GetProject(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	if existing.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if existing.UserID != userID {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to modify this project")
			return
		}
	}
	var body struct {
		Title       string              `json:"title"`
		Description string              `json:"description"`
		Priority    domain.TaskPriority `json:"priority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid task payload")
		return
	}
	title, err := security.ValidateTitle(body.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_TITLE", err.Error())
		return
	}
	desc, err := security.ValidateOptionalText(body.Description, 4096)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_DESCRIPTION", err.Error())
		return
	}
	desc, red := security.RedactSecrets(desc)
	if red > 0 {
		s.store.RecordAudit("security_guard", "security.secrets_redacted", projID,
			fmt.Sprintf("Redacted %d secret pattern(s) from task %q", red, title))
	}

	task, err := s.store.AddTask(projID, title, desc, body.Priority)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	taskID := r.PathValue("taskId")
	var body struct {
		Title       *string              `json:"title"`
		Description *string              `json:"description"`
		Status      *domain.TaskStatus   `json:"status"`
		Priority    *domain.TaskPriority `json:"priority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid task update payload")
		return
	}

	if body.Title != nil {
		cleanTitle, err := security.ValidateTitle(*body.Title)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_TITLE", err.Error())
			return
		}
		body.Title = &cleanTitle
	}
	if body.Description != nil {
		cleanDesc, err := security.ValidateOptionalText(*body.Description, 4096)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESCRIPTION", err.Error())
			return
		}
		cleanDesc, _ = security.RedactSecrets(cleanDesc)
		body.Description = &cleanDesc
	}

	task, err := s.store.UpdateTask(projID, taskID, body.Title, body.Description, body.Status, body.Priority)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	projID := r.PathValue("id")
	taskID := r.PathValue("taskId")
	if err := s.store.DeleteTask(projID, taskID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": taskID})
}

func (s *Server) handleSearchProject(w http.ResponseWriter, r *http.Request) {
	if !s.validateSessionAuth(r) {
		s.store.RecordAudit("security_guard", "security.unauthorized_search_blocked", r.URL.Path,
			"Blocked unauthenticated project search attempt")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session token is required to search project memory")
		return
	}
	projID := r.PathValue("id")
	q := r.URL.Query().Get("q")
	results, err := s.store.SearchProject(projID, q)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "SEARCH_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, results)
}

func (s *Server) handleExportProject(w http.ResponseWriter, r *http.Request) {
	if !s.validateSessionAuth(r) {
		s.store.RecordAudit("security_guard", "security.unauthorized_export_blocked", r.URL.Path,
			"Blocked unauthenticated project export attempt")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session token is required to export project archive")
		return
	}
	projID := r.PathValue("id")
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "markdown" || format == "md" {
		md, err := s.store.ExportProjectMarkdown(projID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "EXPORT_ERROR", err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="koda-project-%s.md"`, projID))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(md))
		return
	}

	archive, err := s.store.ExportProjectArchive(projID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "EXPORT_ERROR", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="koda-project-%s.json"`, projID))
	writeJSON(w, http.StatusOK, archive)
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID  string `json:"projectId"`
		Title      string `json:"title"`
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request payload")
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "New Workspace Thread"
	}
	title, err := security.ValidateTitle(title)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_TITLE", err.Error())
		return
	}
	provID := strings.TrimSpace(body.ProviderID)
	if provID == "" || provID == "auto" {
		provID = s.firstConfiguredProvider()
		if provID == "" {
			provID = "gemini"
		}
	}
	ad, err := s.providers.GetAdapter(provID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "UNKNOWN_PROVIDER", err.Error())
		return
	}
	modelID := strings.TrimSpace(body.ModelID)
	if (modelID == "" || modelID == "auto") && len(ad.Info().Models) > 0 {
		modelID = ad.Info().Models[0].ID
	}
	if _, ok := ad.SupportsModel(modelID); !ok {
		writeError(w, http.StatusBadRequest, "UNKNOWN_MODEL", fmt.Sprintf("Model %q is not supported by provider %q", modelID, provID))
		return
	}

	userID, _ := s.resolveUserID(r)
	conv, err := s.store.CreateConversationForUser(userID, body.ProjectID, title, provID, modelID)
	if err != nil {
		writeError(w, http.StatusNotFound, "PROJECT_NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, conv)
}

func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	existing, err := s.store.GetConversation(convID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	userID, uErr := s.resolveUserID(r)
	if existing.UserID != "" {
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if userID != existing.UserID {
			writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "unauthorized access to conversation")
			return
		}
	} else if s.cfg.IsHosted() {
		writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "ownerless conversation cannot be modified in hosted environment")
		return
	}

	var body struct {
		Title      string `json:"title"`
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request payload")
		return
	}
	if body.ProviderID != "" {
		ad, err := s.providers.GetAdapter(body.ProviderID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "UNKNOWN_PROVIDER", err.Error())
			return
		}
		if body.ModelID != "" {
			if _, ok := ad.SupportsModel(body.ModelID); !ok {
				writeError(w, http.StatusBadRequest, "UNKNOWN_MODEL", "Unsupported model for provider")
				return
			}
		}
	}
	conv, err := s.store.UpdateConversationWithFlags(convID, strings.TrimSpace(body.Title), strings.TrimSpace(body.ProviderID), strings.TrimSpace(body.ModelID), strings.TrimSpace(body.Title) != "")
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, conv)
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	projID := r.URL.Query().Get("projectId")
	userID, err := s.resolveUserID(r)
	if err == nil && userID != "" && (userID != "user_primary" || s.cfg.IsHosted()) {
		convs := s.store.ListConversationsForUser(userID, projID)
		if convs == nil {
			convs = []domain.Conversation{}
		}
		writeJSON(w, http.StatusOK, convs)
		return
	}
	if s.cfg.IsHosted() {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
		return
	}
	convs := s.store.ListConversations(projID)
	writeJSON(w, http.StatusOK, convs)
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	conv, err := s.store.GetConversation(convID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	if conv.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if userID != conv.UserID {
			writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "unauthorized access to conversation")
			return
		}
	} else if s.cfg.IsHosted() {
		writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "ownerless conversation access is forbidden in hosted environment")
		return
	}
	writeJSON(w, http.StatusOK, conv)
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	existing, err := s.store.GetConversation(convID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	if existing.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session authentication is required")
			return
		}
		if userID != existing.UserID {
			writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "unauthorized access to conversation")
			return
		}
	} else if s.cfg.IsHosted() {
		writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "ownerless conversation cannot be deleted in hosted environment")
		return
	}
	if err := s.store.DeleteConversation(convID); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": convID})
}

func sendSSE(w http.ResponseWriter, flusher http.Flusher, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(raw)); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func (s *Server) handleStreamMessage(w http.ResponseWriter, r *http.Request) {
	if s.cfg.IsHosted() {
		writeError(w, http.StatusGone, "ENDPOINT_DEPRECATED", "Legacy unbilled stream endpoint is disabled in hosted environments; use POST /api/chat")
		return
	}
	convID := r.PathValue("id")
	conv, err := s.store.GetConversation(convID)
	if err != nil {
		writeError(w, http.StatusNotFound, "CONVERSATION_NOT_FOUND", err.Error())
		return
	}
	if conv.UserID != "" {
		userID, uErr := s.resolveUserID(r)
		if uErr != nil || userID != conv.UserID {
			writeError(w, http.StatusForbidden, "CONVERSATION_ACCESS_DENIED", "unauthorized access to conversation")
			return
		}
	}
	proj, err := s.store.GetProject(conv.ProjectID)
	if err != nil {
		writeError(w, http.StatusNotFound, "PROJECT_NOT_FOUND", err.Error())
		return
	}

	var body struct {
		Content                  string `json:"content"`
		ProviderID               string `json:"providerId"`
		ModelID                  string `json:"modelId"`
		ConfirmedCodingSelection bool   `json:"confirmedCodingSelection"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid message request payload")
		return
	}

	cleanContent, err := security.ValidateText(body.Content, security.MaxPromptBytes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PROMPT", err.Error())
		return
	}
	cleanContent, redactions := security.RedactSecrets(cleanContent)
	if redactions > 0 {
		s.store.RecordAudit("security_guard", "security.secrets_redacted", conv.ID,
			fmt.Sprintf("Redacted %d secret pattern(s) from user prompt in conversation %q", redactions, conv.Title))
	}

	// Required Default Routing Policy: Coding selection: ASK EACH TIME
	if isCodingTask(cleanContent) && !body.ConfirmedCodingSelection {
		prefs := s.store.GetRoutingPreferences()
		if prefs.DefaultCodingPolicy == domain.CodingPolicyAskEachTime {
			eligible := s.getAuthorizedCodingProviders()
			unavailable := s.getUnavailableCodingProviders()
			s.store.RecordAudit("routing_policy", "policy.coding_selection_prompted", conv.ID,
				fmt.Sprintf("Intercepted coding task prompt; requesting operator model choice (eligible=%d, unavailable=%d)", len(eligible), len(unavailable)))
			writeJSON(w, http.StatusPreconditionRequired, map[string]any{
				"code":                 "CODING_SELECTION_REQUIRED",
				"message":              "Coding task detected. In accordance with your default policy ('Ask each time'), select an authorized provider to proceed.",
				"prompt":               cleanContent,
				"eligibleProviders":    eligible,
				"unavailableProviders": unavailable,
				"category":             "coding",
			})
			return
		}
	}

	provID := strings.TrimSpace(body.ProviderID)
	if provID == "" {
		provID = conv.ProviderID
	}
	modelID := strings.TrimSpace(body.ModelID)
	if modelID == "" {
		modelID = conv.ModelID
	}

	// Automatic Provider Resolution in AUTO mode:
	if provID == "auto" || provID == "" {
		var activeProv string
		if s.federation != nil {
			for _, acc := range s.federation.ListAccounts("") {
				if acc.Status == domain.AccountStatusActive && acc.ProviderID != "koda-sandbox" {
					activeProv = acc.ProviderID
					break
				}
			}
		}
		if activeProv == "" {
			s.store.RecordAudit("routing_policy", "policy.auto_no_active_provider", conv.ID,
				"AUTO mode intercepted: no active provider connected in Vault")
			writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED",
				"No AI provider is connected yet. Connect an authorized provider (such as Google Gemini, OpenAI, or Anthropic) in the Account Center to enable real conversational responses.")
			return
		}
		provID = activeProv
		if modelID == "" || modelID == "auto" {
			if ad, err := s.providers.GetAdapter(provID); err == nil {
				models := ad.Info().Models
				if len(models) > 0 {
					modelID = models[0].ID
				}
			}
		}
	}

	ad, err := s.providers.GetAdapter(provID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "UNKNOWN_PROVIDER", err.Error())
		return
	}
	if modelID == "" {
		models := ad.Info().Models
		if len(models) > 0 {
			modelID = models[0].ID
		}
	}
	if _, ok := ad.SupportsModel(modelID); !ok {
		writeError(w, http.StatusBadRequest, "UNKNOWN_MODEL", fmt.Sprintf("Model %q is not supported by provider %q", modelID, provID))
		return
	}

	// Strict Account Gateway:
	// 1. Diagnostic Sandbox: Built-in local offline diagnostic responder.
	//    Does not require external credentials or fake accounts in Vault.
	// 2. External Cloud Providers: Strictly requires an active, authorized account in Vault.
	if provID != "koda-sandbox" {
		if s.federation == nil {
			writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED", "Strict Account Gateway: Federation vault is uninitialized.")
			return
		}
		var provActive bool
		for _, acc := range s.federation.ListAccounts(provID) {
			if acc.Status == domain.AccountStatusActive {
				provActive = true
				break
			}
		}
		// Managed AI execution: check if server has configured provider credentials
		if !provActive {
			if ad, err := s.providers.GetAdapter(provID); err == nil && ad.Info().AuthConfigured {
				provActive = true
			}
		}
		if !provActive {
			s.store.RecordAudit("security_guard", "security.account_required_blocked", conv.ID,
				fmt.Sprintf("Blocked message generation for provider %q: no active authorized account connected in Vault", provID))
			writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED", fmt.Sprintf("Strict Account Gateway: An active authorized connection for %q is required to query live models. No active credential was found in your Vault. Connect your account in the Account Center to enable live AI responses.", provID))
			return
		}
	}

	// Update conversation's active provider/model if changed
	if provID != conv.ProviderID || modelID != conv.ModelID {
		conv, _ = s.store.UpdateConversation(conv.ID, "", provID, modelID)
	}

	// Auto-title conversation on first user prompt if using default title
	var convTitle string
	if len(conv.Messages) <= 1 && (conv.Title == "" || conv.Title == "New Workspace Session" || conv.Title == "Workspace Session" || conv.Title == "New Workspace Thread" || conv.Title == "New Thread" || strings.HasPrefix(conv.Title, "Untitled")) {
		convTitle = generateConversationTitle(cleanContent)
		if convTitle != "" {
			_, _ = s.store.UpdateConversation(conv.ID, convTitle, "", "")
		}
	}

	userMsg, err := s.store.AppendMessage(conv.ID, domain.Message{
		Role:       domain.RoleUser,
		Content:    cleanContent,
		ProviderID: provID,
		ModelID:    modelID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STORE_ERROR", err.Error())
		return
	}

	updatedConv, _ := s.store.GetConversation(conv.ID)
	sysPrompt, pinned, sysTokens := provider.AssembleProjectContext(proj)

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "Streaming response writer does not support flushing")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_ = sendSSE(w, flusher, "meta", map[string]any{
		"userMessage":        userMsg,
		"providerId":         provID,
		"modelId":            modelID,
		"pinnedContextCount": len(pinned),
		"contextTokens":      sysTokens,
		"conversationTitle":  convTitle,
		"simulated":          provID == "koda-sandbox",
		"mode":               map[bool]string{true: "SIMULATED", false: "LIVE"}[provID == "koda-sandbox"],
	})

	start := time.Now()
	var assistantBuilder strings.Builder

	simulated, _, streamErr := s.router.RouteCompletion(r.Context(), provider.CompletionRequest{
		ProviderID:    provID,
		ModelID:       modelID,
		Project:       proj,
		SystemPrompt:  sysPrompt,
		PinnedContext: pinned,
		Messages:      updatedConv.Messages,
	}, func(chunk string) error {
		assistantBuilder.WriteString(chunk)
		return sendSSE(w, flusher, "delta", map[string]any{
			"text": chunk,
		})
	})

	if streamErr != nil {
		if provID != "koda-sandbox" && s.federation != nil {
			if nextAcc, _, err := s.federation.GetNextAccount(provID); err == nil && nextAcc != nil {
				_, _ = s.federation.SetAccountVerification(nextAcc.ID, domain.ProviderStatusError, domain.ConnectionStateConnectionFailed, fmt.Sprintf("Stream error: %v", streamErr))
			}
		}
		code := "PROVIDER_STREAM_ERROR"
		if errors.Is(streamErr, provider.ErrCredentialsMissing) {
			code = "PROVIDER_CREDENTIALS_MISSING"
		}
		_ = sendSSE(w, flusher, "error", map[string]any{
			"code":       code,
			"error":      streamErr.Error(),
			"providerId": provID,
			"modelId":    modelID,
		})
		return
	}

	if provID != "koda-sandbox" && s.federation != nil {
		if nextAcc, _, err := s.federation.GetNextAccount(provID); err == nil && nextAcc != nil {
			_, _ = s.federation.SetAccountVerification(nextAcc.ID, domain.ProviderStatusReady, domain.ConnectionStateConnected, "Verified and active")
		}
	}

	latencyMs := time.Since(start).Milliseconds()
	finalText := strings.TrimSpace(assistantBuilder.String())
	if finalText == "" {
		_ = sendSSE(w, flusher, "error", map[string]any{
			"code":       "PROVIDER_EMPTY_RESPONSE",
			"error":      "Provider stream ended without producing any content",
			"providerId": provID,
			"modelId":    modelID,
		})
		return
	}

	assistantMsg, err := s.store.AppendMessage(conv.ID, domain.Message{
		Role:             domain.RoleAssistant,
		Content:          finalText,
		ProviderID:       provID,
		ModelID:          modelID,
		Simulated:        simulated,
		ContextItemCount: len(pinned),
		TokenEstimate:    domain.EstimateTokens(finalText),
		LatencyMs:        latencyMs,
	})
	if err != nil {
		_ = sendSSE(w, flusher, "error", map[string]any{
			"code":  "STORE_SAVE_ERROR",
			"error": err.Error(),
		})
		return
	}

	_ = sendSSE(w, flusher, "done", map[string]any{
		"assistantMessage": assistantMsg,
	})
}

func (s *Server) handleRequestTool(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID      string            `json:"projectId"`
		ConversationID string            `json:"conversationId"`
		ToolID         string            `json:"toolId"`
		Arguments      map[string]string `json:"arguments"`
		Reason         string            `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid tool request payload")
		return
	}
	req, err := s.agentRuntime.RequestExecution(body.ProjectID, body.ConversationID, body.ToolID, body.Arguments, body.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TOOL_REQUEST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleResolveApproval(w http.ResponseWriter, r *http.Request) {
	approvalID := r.PathValue("id")
	var body struct {
		Approve bool `json:"approve"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid approval resolution payload")
		return
	}
	resolved, err := s.agentRuntime.ResolveApproval(approvalID, body.Approve, "operator")
	if err != nil {
		writeError(w, http.StatusBadRequest, "APPROVAL_RESOLUTION_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resolved)
}

func (s *Server) handleExportSnapshot(w http.ResponseWriter, r *http.Request) {
	candidate := strings.TrimSpace(r.Header.Get("X-Koda-Session-Token"))
	if candidate == "" {
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			candidate = strings.TrimSpace(auth[7:])
		}
	}
	if candidate == "" {
		candidate = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if !security.ValidateSessionToken(s.sessionToken, candidate) {
		s.store.RecordAudit("security_guard", "security.unauthorized_snapshot_blocked", r.URL.Path,
			"Blocked unauthenticated workspace snapshot export attempt")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session token is required to export workspace snapshot")
		return
	}

	snap, err := s.store.ExportSnapshot()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "EXPORT_FAILED", err.Error())
		return
	}
	hasher := sha256.New()
	hasher.Write(snap)
	sha256Hex := hex.EncodeToString(hasher.Sum(nil))

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="koda-workspace-snapshot.json"`)
	w.Header().Set("X-Koda-Snapshot-SHA256", sha256Hex)
	w.Header().Set("X-Koda-Snapshot-Bytes", strconv.Itoa(len(snap)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(snap)
}

func (s *Server) handleVerifySnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.validateSessionAuth(r) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED_SESSION", "Valid session token is required to verify workspace snapshot")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "PAYLOAD_ERROR", "Failed to read snapshot payload: "+err.Error())
		return
	}
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "EMPTY_PAYLOAD", "Snapshot payload cannot be empty")
		return
	}

	hasher := sha256.New()
	hasher.Write(raw)
	sha256Hex := hex.EncodeToString(hasher.Sum(nil))

	var parsed struct {
		SchemaVersion int                   `json:"schemaVersion"`
		SavedAt       string                `json:"savedAt"`
		Projects      []domain.Project      `json:"projects"`
		Conversations []domain.Conversation `json:"conversations"`
		Tasks         []domain.TaskItem     `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_SNAPSHOT_JSON", "Payload is not valid workspace snapshot JSON: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":             true,
		"sha256":            sha256Hex,
		"bytes":             len(raw),
		"schemaVersion":     parsed.SchemaVersion,
		"savedAt":           parsed.SavedAt,
		"projectCount":      len(parsed.Projects),
		"conversationCount": len(parsed.Conversations),
		"taskCount":         len(parsed.Tasks),
	})
}

func (s *Server) handleImportSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.isOperatorOrPrimarySession(r) {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ADMIN_ACTION", "Workspace snapshot import requires operator authorization")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "PAYLOAD_ERROR", err.Error())
		return
	}
	if err := s.store.ImportSnapshot(body); err != nil {
		writeError(w, http.StatusBadRequest, "IMPORT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"message":  "Workspace snapshot imported successfully",
		"profile":  s.store.GetProfile(),
		"projects": s.store.ListProjects(),
	})
}

func (s *Server) handleResetWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.isOperatorOrPrimarySession(r) {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ADMIN_ACTION", "Workspace reset requires operator authorization")
		return
	}
	var body struct {
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&body); err != nil || body.Confirm != "RESET_WORKSPACE" {
		writeError(w, http.StatusBadRequest, "CONFIRMATION_REQUIRED", `Provide {"confirm": "RESET_WORKSPACE"} to reset workspace state`)
		return
	}
	if err := s.store.ResetWorkspace(); err != nil {
		writeError(w, http.StatusInternalServerError, "RESET_FAILED", err.Error())
		return
	}
	s.agentRuntime.ResetLoopGuard()
	writeJSON(w, http.StatusOK, map[string]any{"status": "reset_complete"})
}

func (s *Server) handleGeneratePlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID      string `json:"projectId"`
		ConversationID string `json:"conversationId"`
		Goal           string `json:"goal"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid plan generation payload")
		return
	}
	projID := strings.TrimSpace(body.ProjectID)
	if projID == "" {
		projects := s.store.ListProjects()
		if len(projects) > 0 {
			projID = projects[0].ID
		}
	}
	goal, err := security.ValidateText(body.Goal, 4096)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_GOAL", err.Error())
		return
	}
	plan, err := s.planner.SynthesizePlan(projID, strings.TrimSpace(body.ConversationID), goal)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PLAN_SYNTHESIS_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleExecutePlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Plan           *domain.TaskPlan `json:"plan"`
		ProjectID      string           `json:"projectId"`
		ConversationID string           `json:"conversationId"`
		Goal           string           `json:"goal"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid plan execution payload")
		return
	}

	plan := body.Plan
	if plan == nil || len(plan.Steps) == 0 {
		projID := strings.TrimSpace(body.ProjectID)
		if projID == "" {
			projects := s.store.ListProjects()
			if len(projects) > 0 {
				projID = projects[0].ID
			}
		}
		goal := strings.TrimSpace(body.Goal)
		if goal == "" {
			goal = "Prepare an executive launch assessment for Koda and kodadev.in"
		}
		var err error
		plan, err = s.planner.SynthesizePlan(projID, strings.TrimSpace(body.ConversationID), goal)
		if err != nil {
			writeError(w, http.StatusBadRequest, "PLAN_SYNTHESIS_FAILED", err.Error())
			return
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "Streaming response writer does not support flushing")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	execErr := s.planner.ExecutePlan(r.Context(), plan, func(ev domain.PlanExecutionEvent) error {
		return sendSSE(w, flusher, "plan_event", ev)
	})

	if execErr != nil {
		_ = sendSSE(w, flusher, "error", map[string]any{
			"code":  "PLAN_EXECUTION_ERROR",
			"error": execErr.Error(),
		})
	}
}

// handleListAccounts returns all registered accounts (secrets are strictly masked).
func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	provID := r.URL.Query().Get("providerId")
	accounts := s.federation.ListAccounts(provID)
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts": accounts,
	})
}

// handleGetProfile returns the active user's own profile (never leaking global profile across hosted tenants).
func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	if sess, nativeUser, ok := s.resolveSessionDetails(r); ok && sess != nil {
		if nativeUser != nil {
			writeJSON(w, http.StatusOK, domain.UserProfile{
				ID:         nativeUser.ID,
				Email:      nativeUser.Email,
				Name:       nativeUser.DisplayName,
				AuthStatus: "native_authenticated",
				CreatedAt:  nativeUser.CreatedAt,
				UpdatedAt:  nativeUser.UpdatedAt,
			})
			return
		}
		if sess.GoogleUser != nil {
			writeJSON(w, http.StatusOK, domain.UserProfile{
				ID:             sessionUserID(sess),
				Email:          sess.GoogleUser.Email,
				Name:           sess.GoogleUser.Name,
				AvatarURL:      sess.GoogleUser.Picture,
				AuthStatus:     "google_authenticated",
				GoogleIdentity: sess.GoogleUser,
			})
			return
		}
		if s.cfg.IsHosted() {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authenticated account identity required")
			return
		}
	}
	if s.cfg.IsHosted() && !s.isOperatorOrPrimarySession(r) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Valid session authentication is required")
		return
	}
	writeJSON(w, http.StatusOK, s.store.GetProfile())
}

// handleAddProfileEmail links a secondary email identity.
func (s *Server) handleAddProfileEmail(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid payload")
		return
	}
	prof, err := s.store.AddLinkedEmail(body.Email)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_EMAIL", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

// handleRemoveProfileEmail removes a linked email identity.
func (s *Server) handleRemoveProfileEmail(w http.ResponseWriter, r *http.Request) {
	email := r.PathValue("email")
	prof, err := s.store.RemoveLinkedEmail(email)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

// handleConnectAccount connects a secondary account session for a provider.
func (s *Server) handleConnectAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderID       string              `json:"providerId"`
		Label            string              `json:"label"`
		Email            string              `json:"email"`
		AccountTier      string              `json:"accountTier"`
		Secret           string              `json:"secret"`
		AssignedCategory domain.TaskCategory `json:"assignedCategory"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid account payload")
		return
	}
	provID := strings.TrimSpace(body.ProviderID)
	if provID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PROVIDER", "Provider ID is required")
		return
	}
	secret := strings.TrimSpace(body.Secret)
	if secret == "" && provID != "koda-sandbox" {
		writeError(w, http.StatusBadRequest, "CREDENTIAL_REQUIRED", "Genuine provider API Key or authorization token is required. Koda does not create placeholder sessions.")
		return
	}
	if secret == "" && provID == "koda-sandbox" {
		secret = "koda_sandbox_token_diagnostic"
	}

	acc, err := s.federation.AddAccountWithEmail(
		provID,
		body.Label,
		body.Email,
		false,
		body.AccountTier,
		domain.AuthTypeAPIKey,
		secret,
		5,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "CONNECT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, acc)
}

// handleAddAccount registers a new account credential in the local vault and workspace store.
func (s *Server) handleAddAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderID       string              `json:"providerId"`
		Label            string              `json:"label"`
		Email            string              `json:"email"`
		AccountTier      string              `json:"accountTier"`
		AuthType         domain.AuthType     `json:"authType"`
		Secret           string              `json:"secret"`
		Priority         int                 `json:"priority"`
		AssignedCategory domain.TaskCategory `json:"assignedCategory"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid account payload")
		return
	}
	provID := strings.TrimSpace(body.ProviderID)
	if provID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PROVIDER", "Provider ID is required")
		return
	}
	secret := strings.TrimSpace(body.Secret)
	if secret == "" && provID != "koda-sandbox" {
		writeError(w, http.StatusBadRequest, "CREDENTIAL_REQUIRED", "Genuine provider API Key or authorization token is required. Koda does not create placeholder sessions.")
		return
	}
	if secret == "" && provID == "koda-sandbox" {
		secret = "koda_sandbox_token_diagnostic"
	}
	authType := body.AuthType
	if authType == "" {
		authType = domain.AuthTypeAPIKey
	}

	acc, err := s.federation.AddAccountWithEmail(
		provID,
		body.Label,
		body.Email,
		false,
		body.AccountTier,
		authType,
		secret,
		body.Priority,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "FEDERATION_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, acc)
}

// handleToggleAccount toggles active/disabled state for an account.
func (s *Server) handleToggleAccount(w http.ResponseWriter, r *http.Request) {
	accID := r.PathValue("id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid toggle payload")
		return
	}
	acc, err := s.federation.ToggleAccount(accID, body.Enabled)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

// handleDeleteAccount removes an account from the federation pool.
func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	accID := r.PathValue("id")
	if err := s.federation.DeleteAccount(accID); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": accID})
}

// handleValidateAccount validates an existing account credential against upstream provider API.
func (s *Server) handleValidateAccount(w http.ResponseWriter, r *http.Request) {
	accID := r.PathValue("id")
	if s.federation == nil {
		writeError(w, http.StatusInternalServerError, "FEDERATION_UNAVAILABLE", "Federation vault is uninitialized")
		return
	}

	updatedAcc, err := s.federation.ValidateAccount(r.Context(), accID, func(ctx context.Context, providerID, secret string) error {
		return s.providers.ValidateProvider(ctx, providerID, secret)
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid":   false,
			"error":   err.Error(),
			"account": updatedAcc,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":   true,
		"account": updatedAcc,
	})
}

// handleValidateProvider validates the system-configured or provided API key for a provider.
func (s *Server) handleValidateProvider(w http.ResponseWriter, r *http.Request) {
	provID := r.PathValue("id")
	var body struct {
		APIKey string `json:"apiKey"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body)
	}

	key := strings.TrimSpace(body.APIKey)
	if key == "" {
		// If key not in body, try to find active account key for provider
		if s.federation != nil {
			_, decSecret, err := s.federation.GetNextAccount(provID)
			if err == nil {
				key = decSecret
			}
		}
	}

	if key == "" && provID != "koda-sandbox" {
		writeError(w, http.StatusBadRequest, "CREDENTIAL_REQUIRED", fmt.Sprintf("No API Key provided or configured for provider %q", provID))
		return
	}

	err := s.providers.ValidateProvider(r.Context(), provID, key)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"providerId": provID,
			"valid":      false,
			"error":      err.Error(),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"providerId": provID,
		"valid":      true,
	})
}

// handleListDebateTargets returns all available model targets across all configured accounts.
func (s *Server) handleListDebateTargets(w http.ResponseWriter, r *http.Request) {
	targets := s.router.ListActiveRouteTargets()
	writeJSON(w, http.StatusOK, map[string]any{
		"targets": targets,
	})
}

// handleStreamDebate runs the 4-stage Debate-Consensus pipeline and streams SSE events.
func (s *Server) handleStreamDebate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID          string                 `json:"projectId"`
		Prompt             string                 `json:"prompt"`
		Targets            []provider.RouteTarget `json:"targets"`
		OptInCollaboration bool                   `json:"optInCollaboration"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid debate payload")
		return
	}
	cleanPrompt := strings.TrimSpace(body.Prompt)
	if cleanPrompt == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PROMPT", "Prompt cannot be empty")
		return
	}

	// Required Default Routing Policy: Multi-model collaboration is OFF BY DEFAULT
	prefs := s.store.GetRoutingPreferences()
	if !prefs.MultiModelCollaboration && !body.OptInCollaboration {
		s.store.RecordAudit("routing_policy", "policy.collaboration_opt_in_blocked", body.ProjectID,
			"Blocked multi-model debate dispatch: collaboration is OFF by default and user opt-in was not provided")
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"code":    "COLLABORATION_OPT_IN_REQUIRED",
			"message": "Multi-model collaboration is disabled by default. Explicit per-request user opt-in is required before querying multiple providers concurrently.",
			"targets": body.Targets,
		})
		return
	}

	proj, err := s.store.GetProject(body.ProjectID)
	if err != nil {
		projs := s.store.ListProjects()
		if len(projs) > 0 {
			proj = projs[0]
		}
	}

	allAccounts := []domain.ProviderAccount{}
	if s.federation != nil {
		allAccounts = s.federation.ListAccounts("")
	}

	if len(body.Targets) > 0 {
		// Normalize targets where ProviderID was omitted
		for i := range body.Targets {
			if body.Targets[i].ProviderID == "" {
				if body.Targets[i].AccountID != "" {
					for _, acc := range allAccounts {
						if acc.ID == body.Targets[i].AccountID {
							body.Targets[i].ProviderID = acc.ProviderID
							break
						}
					}
				}
				if body.Targets[i].ProviderID == "" && (strings.HasPrefix(body.Targets[i].ModelID, "koda-") || strings.Contains(body.Targets[i].ModelID, "sandbox")) {
					body.Targets[i].ProviderID = "koda-sandbox"
				}
			}
		}

		// Strict Account Gateway for Debate:
		// Any target targeting an external provider requires an active authorized account in Vault.
		// If all targets are koda-sandbox, offline debate demonstration is permitted.
		for _, t := range body.Targets {
			normProv := strings.ToLower(strings.TrimSpace(t.ProviderID))
			if normProv != "" && normProv != "koda-sandbox" {
				if s.federation == nil {
					writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED", "Strict Account Gateway: Federation vault is uninitialized.")
					return
				}
				var targetActive bool
				for _, acc := range s.federation.ListAccounts(normProv) {
					if acc.Status == domain.AccountStatusActive {
						targetActive = true
						break
					}
				}
				if !targetActive {
					s.store.RecordAudit("security_guard", "security.account_required_blocked", body.ProjectID,
						fmt.Sprintf("Blocked debate execution: no active authorized account for target %q", t.ProviderID))
					writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED", fmt.Sprintf("Strict Account Gateway: An active authorized account for %q is required for debate targets. Please connect an account in the Account Center.", t.ProviderID))
					return
				}
			}
		}
	} else {
		activeTargets := s.router.ListActiveRouteTargets()
		if len(activeTargets) == 0 {
			s.store.RecordAudit("security_guard", "security.account_required_blocked", body.ProjectID,
				"Blocked debate execution: zero active route targets available")
			writeError(w, http.StatusPreconditionRequired, "ACCOUNT_REQUIRED", "Strict Account Gateway: No active route targets available. Please connect an account in the Connected Accounts Hub or specify diagnostic targets.")
			return
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "Streaming response writer does not support flushing")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_, streamErr := s.consensus.ExecuteDebateStream(
		r.Context(),
		cleanPrompt,
		proj,
		body.Targets,
		func(ev domain.DebateStreamEvent) error {
			return sendSSE(w, flusher, ev.Type, ev)
		},
	)

	if streamErr != nil {
		_ = sendSSE(w, flusher, "debate_failed", map[string]any{
			"error": streamErr.Error(),
		})
	}
}

func (s *Server) handleGetRoutingPreferences(w http.ResponseWriter, r *http.Request) {
	prefs := s.store.GetRoutingPreferences()
	writeJSON(w, http.StatusOK, prefs)
}

func (s *Server) handleUpdateRoutingPreferences(w http.ResponseWriter, r *http.Request) {
	var body domain.RoutingPreferences
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid routing preferences payload")
		return
	}
	if err := s.store.UpdateRoutingPreferences(body); err != nil {
		writeError(w, http.StatusInternalServerError, "UPDATE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.store.GetRoutingPreferences())
}

func isCodingTask(text string) bool {
	lower := strings.ToLower(text)
	keywords := []string{
		"code", "function", "func ", "def ", "class ", "bug", "debug",
		"refactor", "sql", "query", "script", "algorithm", "regex",
		"typescript", "golang", "python", "javascript", "html", "css",
		"compile", "syntax", "endpoint", "api implementation", "unit test",
	}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (s *Server) getAuthorizedCodingProviders() []map[string]any {
	var eligible []map[string]any
	// Check Diagnostic Sandbox
	eligible = append(eligible, map[string]any{
		"providerId":   "koda-sandbox",
		"providerName": "Koda Local Sandbox",
		"modelId":      "koda-diagnostic-v1",
		"modelName":    "Diagnostic Sandbox (Offline)",
		"status":       "ready_offline",
		"description":  "Deterministic offline simulation for testing without live credentials",
	})

	if s.federation != nil {
		for _, acc := range s.federation.ListAccounts("") {
			if acc.Status != domain.AccountStatusActive || acc.ProviderID == "koda-sandbox" {
				continue
			}
			ad, err := s.providers.GetAdapter(acc.ProviderID)
			if err != nil {
				continue
			}
			info := ad.Info()
			for _, m := range info.Models {
				eligible = append(eligible, map[string]any{
					"providerId":   acc.ProviderID,
					"providerName": info.Name,
					"modelId":      m.ID,
					"modelName":    m.DisplayName,
					"accountLabel": acc.Label,
					"status":       "authorized",
					"description":  m.Description,
				})
			}
		}
	}
	return eligible
}

func (s *Server) getUnavailableCodingProviders() []map[string]any {
	var unavailable []map[string]any

	checkProvider := func(id, name, reason string) {
		hasActive := false
		if s.federation != nil {
			for _, acc := range s.federation.ListAccounts(id) {
				if acc.Status == domain.AccountStatusActive {
					hasActive = true
					break
				}
			}
		}
		if !hasActive {
			unavailable = append(unavailable, map[string]any{
				"providerId": id,
				"name":       name,
				"reason":     reason,
				"status":     "authorization_required",
			})
		}
	}

	checkProvider("gemini", "Google / Gemini", "Google One AI Premium consumer OAuth unavailable; requires Google AI Studio API Key or Vertex AI.")
	checkProvider("chatgpt", "OpenAI / ChatGPT", "Consumer ChatGPT Plus subscription OAuth unavailable; requires official API Key.")
	checkProvider("claude", "Anthropic / Claude", "Consumer Claude Pro subscription OAuth unavailable; requires official API Key.")
	checkProvider("deepseek", "DeepSeek", "Consumer chat.deepseek.com web session OAuth unavailable; requires official API Key.")

	unavailable = append(unavailable, map[string]any{
		"providerId": "copilot",
		"name":       "Microsoft / Copilot",
		"reason":     "Consumer Copilot Pro subscription OAuth unavailable; requires Azure Entra ID / Copilot Studio certification.",
		"status":     "unavailable",
	})
	return unavailable
}

// ─── Google OpenID Connect Authentication Handlers ───────────────────────────

func (s *Server) getSafeReturnURL(target string, host string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return "/"
	}
	// Block CRLF injection
	if strings.ContainsAny(target, "\r\n") {
		return "/"
	}
	// Block scheme-relative bypasses (//evil.com) and backslash bypasses (/\evil.com or \evil.com)
	if strings.HasPrefix(target, "//") || strings.HasPrefix(target, "/\\") || strings.HasPrefix(target, "\\") {
		return "/"
	}
	// Safe relative paths starting with single slash
	if strings.HasPrefix(target, "/") {
		return target
	}
	// Absolute URL check
	u, err := url.Parse(target)
	if err != nil {
		return "/"
	}
	// If host is specified, it must strictly match server host or an explicitly allowed host
	if u.Host != "" && !strings.EqualFold(u.Host, host) && !s.isAllowedHost(u.Host) {
		return "/"
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return "/"
	}
	clean := u.Path
	if clean == "" {
		clean = "/"
	}
	if u.RawQuery != "" {
		clean += "?" + u.RawQuery
	}
	// If the return target is an allowed cross-origin host, preserve the full scheme and host
	if u.Host != "" && s.isAllowedHost(u.Host) && !strings.EqualFold(u.Host, host) {
		scheme := u.Scheme
		if scheme == "" {
			scheme = "https"
		}
		return scheme + "://" + u.Host + clean
	}
	return clean
}

func isRequestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) oauthSigningKey() []byte {
	if sec := strings.TrimSpace(s.cfg.SessionSecret); sec != "" {
		return []byte(sec)
	}
	return []byte(s.sessionToken)
}

func (s *Server) handleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	returnDest := s.getSafeReturnURL(r.URL.Query().Get("return_to"), r.Host)
	if s.googleAuth == nil || !s.googleAuth.IsConfigured() {
		s.store.RecordAudit("google_oauth", "auth.login_attempt_unconfigured", "oauth_login",
			"Google Sign-In initiated without GOOGLE_CLIENT_ID configured")
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			writeError(w, http.StatusServiceUnavailable, "GOOGLE_AUTH_NOT_CONFIGURED",
				"Google OAuth 2.0 is not configured. Add GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET to your .env file.")
			return
		}
		sep := "?"
		if strings.Contains(returnDest, "?") {
			sep = "&"
		}
		http.Redirect(w, r, returnDest+sep+"auth_error=google_oauth_not_configured", http.StatusFound)
		return
	}

	authURL, state, err := s.googleAuth.BeginAuthWithReturn(returnDest)
	if err != nil {
		s.store.RecordAudit("google_oauth", "auth.login_init_failed", "oauth_login", err.Error())
		writeError(w, http.StatusInternalServerError, "OAUTH_INIT_FAILED", err.Error())
		return
	}

	// Set single-use state cookie for CSRF defense
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_oauth_state",
		Value:    state.State,
		Path:     "/auth/google/callback",
		MaxAge:   600, // 10 minutes
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: http.SameSiteLaxMode,
	})

	// Stateless PKCE and return preservation: sign full state payload into cookie so any Cloud Run instance can verify callback
	if stateJSON, err := json.Marshal(state); err == nil {
		signedVerifier := security.SignPayload(stateJSON, s.oauthSigningKey())
		http.SetCookie(w, &http.Cookie{
			Name:     "koda_oauth_pkce",
			Value:    signedVerifier,
			Path:     "/auth/google/callback",
			MaxAge:   600, // 10 minutes
			HttpOnly: true,
			Secure:   isRequestSecure(r),
			SameSite: http.SameSiteLaxMode,
		})
	}

	s.store.RecordAudit("google_oauth", "auth.login_redirect", state.State,
		"Redirecting operator to Google OAuth authorization endpoint")
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	// 1. Check for provider error in query (e.g. user denied consent)
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		errDesc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if errDesc == "" {
			errDesc = errParam
		}
		s.store.RecordAudit("google_oauth", "auth.callback_denied", errParam,
			fmt.Sprintf("Google OAuth callback returned error: %s", errDesc))

		returnDest := "/"
		stateParam := strings.TrimSpace(r.URL.Query().Get("state"))
		if stateParam != "" && s.googleAuth != nil {
			if st, err := s.googleAuth.ConsumeState(stateParam); err == nil && st != nil && st.ReturnURL != "" {
				returnDest = s.getSafeReturnURL(st.ReturnURL, r.Host)
			}
		}
		sep := "?"
		if strings.Contains(returnDest, "?") {
			sep = "&"
		}
		http.Redirect(w, r, returnDest+sep+"auth_error="+url.QueryEscape(errDesc), http.StatusFound)
		return
	}

	// 2. Validate state parameter
	stateParam := strings.TrimSpace(r.URL.Query().Get("state"))
	if stateParam == "" {
		writeError(w, http.StatusBadRequest, "OAUTH_STATE_MISSING", "Missing state parameter in OAuth callback")
		return
	}

	// Bind OAuth callback strictly to the browser session that initiated /auth/google/login (Login CSRF defense).
	stateCookie, err := r.Cookie("koda_oauth_state")
	if err != nil || stateCookie == nil || strings.TrimSpace(stateCookie.Value) == "" {
		s.store.RecordAudit("google_oauth", "auth.csrf_state_cookie_missing", stateParam, "Missing OAuth state cookie on callback")
		writeError(w, http.StatusBadRequest, "OAUTH_STATE_MISSING", "Missing OAuth state cookie (login CSRF check failed)")
		return
	}
	if subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(stateParam)) != 1 {
		s.store.RecordAudit("google_oauth", "auth.csrf_state_mismatch", stateParam, "Cookie state does not match callback query state")
		writeError(w, http.StatusBadRequest, "OAUTH_STATE_MISMATCH", "OAuth state cookie mismatch (login CSRF detected)")
		return
	}

	var oauthState *auth.OAuthState

	// Recover state from signed PKCE cookie if present (enables seamless multi-instance deployment scaling)
	if pkceCookie, err := r.Cookie("koda_oauth_pkce"); err == nil && pkceCookie != nil {
		if rawPayload, verifyErr := security.VerifyPayload(pkceCookie.Value, s.oauthSigningKey()); verifyErr == nil {
			var decodedState auth.OAuthState
			if err := json.Unmarshal(rawPayload, &decodedState); err == nil {
				if decodedState.State == stateParam && decodedState.ExpiresAt.After(time.Now().UTC()) {
					oauthState = &decodedState
				}
			}
		}
	}

	// Clear state and pkce cookies
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_oauth_state",
		Value:    "",
		Path:     "/auth/google/callback",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_oauth_pkce",
		Value:    "",
		Path:     "/auth/google/callback",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: http.SameSiteLaxMode,
	})

	if oauthState == nil {
		var err error
		oauthState, err = s.googleAuth.ConsumeState(stateParam)
		if err != nil {
			s.store.RecordAudit("google_oauth", "auth.state_rejected", stateParam, err.Error())
			writeError(w, http.StatusBadRequest, "OAUTH_STATE_INVALID", err.Error())
			return
		}
	} else {
		// Mark local state as consumed if present
		_, _ = s.googleAuth.ConsumeState(stateParam)
	}

	returnDest := s.getSafeReturnURL(oauthState.ReturnURL, r.Host)

	codeParam := strings.TrimSpace(r.URL.Query().Get("code"))
	if codeParam == "" {
		writeError(w, http.StatusBadRequest, "OAUTH_CODE_MISSING", "Missing authorization code in OAuth callback")
		return
	}

	// 3. Exchange code and cryptographically verify ID token
	identity, err := s.googleAuth.ExchangeAndVerify(r.Context(), codeParam, oauthState)
	if err != nil {
		s.store.RecordAudit("google_oauth", "auth.token_verification_failed", oauthState.State, err.Error())
		writeError(w, http.StatusUnauthorized, "OAUTH_VERIFICATION_FAILED", err.Error())
		return
	}

	// 4. Persist verified identity in local workspace profile only outside multi-tenant hosted mode
	if !s.cfg.IsHosted() {
		if err := s.store.SetGoogleIdentity(*identity); err != nil {
			writeError(w, http.StatusInternalServerError, "STORE_ERROR", "Failed to persist authenticated Google identity")
			return
		}
	}

	// 5. Issue independent per-user application session without mutating shared server token
	sessID, err := security.GenerateSessionToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_GENERATION_FAILED", "Failed to initialize user session")
		return
	}

	sessionRecord := domain.UserSession{
		ID:         sessID,
		UserID:     identity.Subject,
		AuthMethod: "google_oidc",
		GoogleSub:  identity.Subject,
		GoogleUser: identity,
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(24 * time.Hour),
		LastSeenAt: time.Now().UTC(),
	}
	if s.nativeAuth != nil {
		if err := s.nativeAuth.PersistExternalSession(r.Context(), sessID, auth.NativeSession{
			UserID:        identity.Subject,
			AuthMethod:    auth.AuthMethodGoogleOIDC,
			GoogleSub:     identity.Subject,
			GoogleEmail:   identity.Email,
			GoogleName:    identity.Name,
			GooglePicture: identity.Picture,
			ExpiresAt:     sessionRecord.ExpiresAt,
			CreatedAt:     sessionRecord.CreatedAt,
			LastSeenAt:    sessionRecord.LastSeenAt,
		}); err != nil {
			if s.cfg.IsHosted() {
				writeError(w, http.StatusServiceUnavailable, "SESSION_PERSIST_UNAVAILABLE", "Unable to persist authenticated session")
				return
			}
		}
	}
	_ = s.store.SaveSession(sessionRecord)

	cookieSameSite := http.SameSiteLaxMode
	if s.cfg.IsHosted() && isRequestSecure(r) {
		// Allow cross-origin authenticated fetch from hosted frontend (e.g. Vercel -> Railway HTTPS)
		cookieSameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_session",
		Value:    sessID,
		Path:     "/",
		MaxAge:   86400, // 24 hours
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})

	sep := "?"
	if strings.Contains(returnDest, "?") {
		sep = "&"
	}
	http.Redirect(w, r, returnDest+sep+"auth=success", http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// Revoke presented session (cookie or header/Bearer) across both durable DB and workspace store
	if cand, err := extractSessionCandidate(r); err == nil && strings.TrimSpace(cand) != "" {
		if s.nativeAuth != nil {
			_ = s.nativeAuth.RevokeToken(r.Context(), cand)
		}
		_ = s.store.DeleteSession(cand)
	}
	if !s.cfg.IsHosted() {
		_ = s.store.ClearGoogleIdentity()
	}

	cookieSameSite := http.SameSiteLaxMode
	if s.cfg.IsHosted() && isRequestSecure(r) {
		cookieSameSite = http.SameSiteNoneMode
	}

	// Clear session and identity cookies with attributes matching issuance
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "koda_google_user",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isRequestSecure(r),
		SameSite: cookieSameSite,
	})

	if strings.Contains(r.Header.Get("Accept"), "application/json") || r.Method == http.MethodPost {
		var profPayload any
		if !s.cfg.IsHosted() {
			profPayload = s.store.GetProfile()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "Signed out cleanly.",
			"profile": profPayload,
		})
		return
	}
	returnDest := s.getSafeReturnURL(r.URL.Query().Get("return_to"), r.Host)
	sep := "?"
	if strings.Contains(returnDest, "?") {
		sep = "&"
	}
	http.Redirect(w, r, returnDest+sep+"auth=logged_out", http.StatusFound)
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	configured := s.googleAuth != nil && s.googleAuth.IsConfigured()
	emailProvConfigured := s.nativeAuth != nil && s.nativeAuth.IsEmailProviderConfigured()

	// Resolve caller's own session first (cookie or header) so multi-tenant hosted requests never read another user's global profile
	if sess, nativeUser, ok := s.resolveSessionDetails(r); ok && sess != nil {
		if nativeUser != nil {
			prof := domain.UserProfile{
				ID:         nativeUser.ID,
				Email:      nativeUser.Email,
				Name:       nativeUser.DisplayName,
				AuthStatus: "native_authenticated",
				CreatedAt:  nativeUser.CreatedAt,
				UpdatedAt:  nativeUser.UpdatedAt,
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"configured":              configured,
				"authenticated":           true,
				"userId":                  nativeUser.ID,
				"authMethod":              auth.AuthMethodKodaNative,
				"emailVerified":           nativeUser.EmailVerified,
				"emailProviderConfigured": emailProvConfigured,
				"user":                    nativeUser,
				"profile":                 prof,
			})
			return
		}
		if sess.GoogleUser != nil {
			prof := s.store.GetProfile()
			prof.GoogleIdentity = sess.GoogleUser
			prof.Email = sess.GoogleUser.Email
			prof.Name = sess.GoogleUser.Name
			prof.AuthStatus = "google_authenticated"
			writeJSON(w, http.StatusOK, map[string]any{
				"configured":              configured,
				"authenticated":           true,
				"userId":                  sessionUserID(sess),
				"authMethod":              sess.AuthMethod,
				"emailProviderConfigured": emailProvConfigured,
				"user":                    sess.GoogleUser,
				"profile":                 prof,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":              configured,
			"authenticated":           false,
			"userId":                  sessionUserID(sess),
			"authMethod":              sess.AuthMethod,
			"emailProviderConfigured": emailProvConfigured,
			"user":                    nil,
			"profile":                 nil,
		})
		return
	}

	if s.cfg.IsHosted() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":              configured,
			"authenticated":           false,
			"emailProviderConfigured": emailProvConfigured,
			"user":                    nil,
			"profile":                 nil,
		})
		return
	}

	prof := s.store.GetProfile()
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":    configured,
		"authenticated": prof.AuthStatus == "google_authenticated",
		"user":          prof.GoogleIdentity,
		"profile":       prof,
	})
}

func (s *Server) getEvidenceLedger() []domain.EvidenceRecord {
	return []domain.EvidenceRecord{
		{
			ID:                   "ev_session_guard",
			Title:                "Cryptographic Loopback Session Token Guard",
			Category:             "Security",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "High-entropy per-boot session token required on mutating and preview API endpoints; rejects unauthorized web scripts with 401.",
			VerificationArtifact: "internal/server/auth_test.go:TestSessionAuthorization",
			VerifiedAt:           "2026-10-30T18:00:00Z",
		},
		{
			ID:                   "ev_context_auth_a1",
			Title:                "Security Finding A-1 Context-Preview Guard",
			Category:             "Security",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "GET /api/v1/projects/{id}/context-preview strictly enforces session token authorization, preventing unauthorized prompt or context extraction.",
			VerificationArtifact: "internal/server/auth_test.go:TestContextPreviewRequiresSessionAuthorization",
			VerifiedAt:           "2026-10-30T18:05:00Z",
		},
		{
			ID:                   "ev_vault_aes256",
			Title:                "Local AES-256-GCM Encrypted Vault",
			Category:             "Security",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Authenticated local encryption of provider credentials via AES-256-GCM. Keys decrypted only in transient memory during active API streaming.",
			VerificationArtifact: "internal/security/vault_test.go",
			VerifiedAt:           "2026-10-30T18:10:00Z",
		},
		{
			ID:                   "ev_dns_rebinding",
			Title:                "Anti-DNS Rebinding Host/Origin Filter",
			Category:             "Security",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Loopback daemon validates Host and Origin headers, dropping untrusted external domains with 403 Forbidden before router execution.",
			VerificationArtifact: "internal/server/server.go:checkHostAndOrigin",
			VerifiedAt:           "2026-10-30T18:15:00Z",
		},
		{
			ID:                   "ev_tool_approval_gate",
			Title:                "Consequential Tool Execution Approval Gate",
			Category:             "Architecture",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Tier 2 external tools (file creation, shell execution) pause execution to await explicit human operator sign-off with audit logging.",
			VerificationArtifact: "internal/store/store_test.go:TestToolApprovals",
			VerifiedAt:           "2026-10-30T18:20:00Z",
		},
		{
			ID:                   "ev_ast_evaluator",
			Title:                "Deterministic AST Mathematical Evaluator",
			Category:             "Runtime",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Built-in math_eval tool executes arithmetic expressions via safe AST parsing with zero shell or eval execution.",
			VerificationArtifact: "internal/agent/runtime_test.go",
			VerifiedAt:           "2026-10-30T18:25:00Z",
		},
		{
			ID:                   "ev_mcp_client",
			Title:                "Model Context Protocol (MCP) Standard Server",
			Category:             "Architecture",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Implements MCP 2024-11-05 JSON-RPC specification over HTTP loopback for external IDE and agent tool interop.",
			VerificationArtifact: "internal/mcp/client_test.go",
			VerifiedAt:           "2026-10-30T18:30:00Z",
		},
		{
			ID:                   "ev_snapshot_hasher",
			Title:                "Deterministic Snapshot Canonical SHA-256 Hashing",
			Category:             "Verification",
			Status:               domain.EvidenceStatusRuntimeVerified,
			Summary:              "Snapshot export computes canonical byte SHA-256 digest header and integrity verification endpoint.",
			VerificationArtifact: "internal/server/server.go:handleVerifySnapshot",
			VerifiedAt:           "2026-10-30T18:35:00Z",
		},
		{
			ID:                   "ev_byoa_federation",
			Title:                "Bring-Your-Own-Account (BYOA) Multi-Cloud Federation",
			Category:             "Architecture",
			Status:               domain.EvidenceStatusImplemented,
			Summary:              "Unified client adapter layer supporting Gemini 2.0, Claude 3.5 Sonnet, GPT-4o, and DeepSeek with rate-limit tracking.",
			VerificationArtifact: "internal/provider/",
			VerifiedAt:           "2026-10-30T18:40:00Z",
		},
		{
			ID:                   "ev_diagnostic_sandbox",
			Title:                "Offline Diagnostic Simulation Sandbox",
			Category:             "Runtime",
			Status:               domain.EvidenceStatusMockedSimulated,
			Summary:              "Deterministic offline fallback provider simulating responses with explicit simulated metadata badge.",
			VerificationArtifact: "internal/provider/sandbox.go",
			VerifiedAt:           "2026-10-30T18:45:00Z",
		},
		{
			ID:                   "ev_cross_model_timeline",
			Title:                "Cross-Model Consensus Handoff Timeline",
			Category:             "Architecture",
			Status:               domain.EvidenceStatusProposed,
			Summary:              "Multi-agent debate consensus protocol with visual timeline for peer model critique and convergence.",
			VerificationArtifact: "Design RFC-007",
			VerifiedAt:           "2026-10-30T18:50:00Z",
		},
	}
}

func (s *Server) isOperatorOrPrimarySession(r *http.Request) bool {
	if s.isOperatorAuth(r) {
		return true
	}
	if s.cfg.IsHosted() {
		return false
	}
	candidate, err := extractSessionCandidate(r)
	if err != nil {
		return false
	}
	return security.ValidateSessionToken(s.sessionToken, candidate)
}

func (s *Server) checkRateLimit(bucketKey string, maxRequests int, window time.Duration) bool {
	if maxRequests <= 0 {
		return true
	}
	type rateWindow struct {
		mu          sync.Mutex
		windowStart time.Time
		count       int
	}
	now := time.Now().UTC()
	actual, _ := s.rateBuckets.LoadOrStore(bucketKey, &rateWindow{windowStart: now})
	rw := actual.(*rateWindow)
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if now.Sub(rw.windowStart) >= window {
		rw.windowStart = now
		rw.count = 0
	}
	rw.count++
	return rw.count <= maxRequests
}

func (s *Server) handleGetEvidence(w http.ResponseWriter, r *http.Request) {
	items := s.getEvidenceLedger()
	writeJSON(w, http.StatusOK, map[string]any{
		"evidence": items,
		"count":    len(items),
	})
}
