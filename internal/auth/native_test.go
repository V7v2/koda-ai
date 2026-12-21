package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"kodadev.in/koda/internal/billing"
)

type spyEmailSender struct {
	mu            sync.Mutex
	verifyTokens  map[string][]string
	resetTokens   map[string][]string
	configured    bool
	providerName  string
}

func newSpyEmailSender() *spyEmailSender {
	return &spyEmailSender{
		verifyTokens: make(map[string][]string),
		resetTokens:  make(map[string][]string),
		configured:   true,
		providerName: "test_spy_mailer",
	}
}

func (s *spyEmailSender) ProviderName() string { return s.providerName }
func (s *spyEmailSender) IsConfigured() bool   { return s.configured }
func (s *spyEmailSender) SendVerificationEmail(_ context.Context, toEmail, rawToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifyTokens[strings.ToLower(toEmail)] = append(s.verifyTokens[strings.ToLower(toEmail)], rawToken)
	return nil
}
func (s *spyEmailSender) SendPasswordResetEmail(_ context.Context, toEmail, rawToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetTokens[strings.ToLower(toEmail)] = append(s.resetTokens[strings.ToLower(toEmail)], rawToken)
	return nil
}
func (s *spyEmailSender) latestVerifyToken(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	arr := s.verifyTokens[strings.ToLower(email)]
	if len(arr) == 0 {
		return ""
	}
	return arr[len(arr)-1]
}
func (s *spyEmailSender) latestResetToken(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	arr := s.resetTokens[strings.ToLower(email)]
	if len(arr) == 0 {
		return ""
	}
	return arr[len(arr)-1]
}

func TestNormalizeAndValidateEmail(t *testing.T) {
	valid := []struct {
		in   string
		disp string
		norm string
	}{
		{" Alice@Example.COM ", "Alice@Example.COM", "alice@example.com"},
		{"operator+koda@sub.domain.org", "operator+koda@sub.domain.org", "operator+koda@sub.domain.org"},
	}
	for _, tc := range valid {
		d, n, err := NormalizeAndValidateEmail(tc.in)
		if err != nil {
			t.Fatalf("expected valid email for %q, got %v", tc.in, err)
		}
		if d != tc.disp || n != tc.norm {
			t.Fatalf("for %q got (%q, %q), want (%q, %q)", tc.in, d, n, tc.disp, tc.norm)
		}
	}

	invalid := []string{"", "   ", "not-an-email", "a@b", "alice@example..com", "alice@.example.com", "alice@example.com.", "a b@example.com", "a\r\n@example.com", "Name <a@example.com>"}
	for _, bad := range invalid {
		if _, _, err := NormalizeAndValidateEmail(bad); err == nil {
			t.Fatalf("expected invalid email error for %q", bad)
		}
	}
}

func TestPasswordHashingArgon2idAndValidation(t *testing.T) {
	if err := ValidatePassword("short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword for short password, got %v", err)
	}
	if err := ValidatePassword(strings.Repeat("a", 129)); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword for overlong password, got %v", err)
	}
	if err := ValidatePassword("        "); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword for whitespace-only password, got %v", err)
	}

	h1, err := HashPassword("correct-horse-battery-staple-99!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	h2, err := HashPassword("correct-horse-battery-staple-99!")
	if err != nil {
		t.Fatalf("HashPassword 2: %v", err)
	}
	if h1 == h2 {
		t.Fatalf("salts must produce distinct Argon2id hashes")
	}
	if !strings.HasPrefix(h1, "$argon2id$v=19$") {
		t.Fatalf("unexpected PHC format: %s", h1)
	}
	if !VerifyPassword(h1, "correct-horse-battery-staple-99!") {
		t.Fatalf("VerifyPassword should succeed for matching password")
	}
	if VerifyPassword(h1, "wrong-password-123") {
		t.Fatalf("VerifyPassword must fail for mismatched password")
	}
}

func TestNativeAuthRegisterDuplicateConcurrentAndLogin(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryNativeAuthRepository()
	svc := NewNativeAuthService(repo, nil)

	// 1. Register succeeds
	res, err := svc.Register(ctx, "Alice@Example.com", "S3curePass!23", "Alice")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if !strings.HasPrefix(res.User.ID, "koda_usr_") {
		t.Fatalf("expected koda_usr_ ID prefix, got %q", res.User.ID)
	}
	if res.User.NormalizedEmail != "alice@example.com" {
		t.Fatalf("unexpected normalized email: %q", res.User.NormalizedEmail)
	}
	if res.SessionToken == "" || len(res.SessionToken) < 32 {
		t.Fatalf("expected opaque session token")
	}

	// 2. Duplicate registration (mixed case + whitespace) rejected
	if _, err := svc.Register(ctx, "  alice@example.com  ", "AnotherPass!99", "Dup"); !errors.Is(err, ErrDuplicateAccount) {
		t.Fatalf("expected ErrDuplicateAccount, got %v", err)
	}

	// 3. Concurrent registration race: 20 goroutines racing with same email
	var winners atomic.Int32
	var dups atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, regErr := svc.Register(ctx, fmt.Sprintf("RaceUser@Example.COM"), "ConcurrentPass!9", fmt.Sprintf("Racer-%d", idx))
			if regErr == nil {
				winners.Add(1)
			} else if errors.Is(regErr, ErrDuplicateAccount) {
				dups.Add(1)
			} else {
				t.Errorf("unexpected error during concurrent registration: %v", regErr)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if winners.Load() != 1 || dups.Load() != 19 {
		t.Fatalf("concurrent race expected 1 winner & 19 duplicate rejections, got winners=%d dups=%d", winners.Load(), dups.Load())
	}

	// 4. Login valid vs wrong password
	user, tok, _, err := svc.Login(ctx, "ALICE@example.com", "S3curePass!23")
	if err != nil || user == nil || tok == "" {
		t.Fatalf("Login should succeed: user=%v err=%v", user, err)
	}
	if _, _, _, err := svc.Login(ctx, "alice@example.com", "WrongPassword123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password, got %v", err)
	}
	if _, _, _, err := svc.Login(ctx, "nobody@example.com", "WrongPassword123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown email, got %v", err)
	}

	// 5. Session validation & Logout revocation
	sess, gotUser, ok := svc.AuthenticateToken(ctx, tok)
	if !ok || sess == nil || gotUser == nil || gotUser.ID != res.User.ID {
		t.Fatalf("expected AuthenticateToken to succeed for live token")
	}
	if err := svc.RevokeToken(ctx, tok); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, _, ok := svc.AuthenticateToken(ctx, tok); ok {
		t.Fatalf("revoked session token must fail authentication")
	}
}

func TestNativeAuthVerificationAndPasswordResetTokens(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryNativeAuthRepository()
	svc := NewNativeAuthService(repo, nil) // unconfigured initially

	reg, err := svc.Register(ctx, "bob@example.com", "InitialPass!123", "Bob")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if reg.EmailVerificationSent {
		t.Fatalf("expected EmailVerificationSent=false when EmailSender is unconfigured")
	}

	// Explicit failure when email provider unconfigured
	if _, err := svc.RequestEmailVerification(ctx, reg.User.ID); !errors.Is(err, ErrEmailProviderUnconfigured) {
		t.Fatalf("expected ErrEmailProviderUnconfigured on RequestEmailVerification, got %v", err)
	}
	if err := svc.RequestPasswordReset(ctx, "bob@example.com"); !errors.Is(err, ErrEmailProviderUnconfigured) {
		t.Fatalf("expected ErrEmailProviderUnconfigured on RequestPasswordReset, got %v", err)
	}
	if err := svc.RequestPasswordReset(ctx, "nonexistent@example.com"); !errors.Is(err, ErrEmailProviderUnconfigured) {
		t.Fatalf("expected consistent ErrEmailProviderUnconfigured for unknown account when unconfigured, got %v", err)
	}

	// Attach configured spy email sender
	mailer := newSpyEmailSender()
	svc.SetEmailSender(mailer)

	// Verify email flow
	sent, err := svc.RequestEmailVerification(ctx, reg.User.ID)
	if err != nil || !sent {
		t.Fatalf("RequestEmailVerification failed: sent=%v err=%v", sent, err)
	}
	verifyTok := mailer.latestVerifyToken("bob@example.com")
	if verifyTok == "" {
		t.Fatalf("expected spy mailer to receive verification token")
	}
	verifiedUser, err := svc.ConfirmEmailVerification(ctx, verifyTok)
	if err != nil || !verifiedUser.EmailVerified {
		t.Fatalf("ConfirmEmailVerification failed: user=%v err=%v", verifiedUser, err)
	}
	// Reuse of verification token must be rejected
	if _, err := svc.ConfirmEmailVerification(ctx, verifyTok); !errors.Is(err, ErrInvalidOrExpiredToken) {
		t.Fatalf("reused verification token must be rejected, got %v", err)
	}

	// Expired verification token rejection
	expRaw, expHash, _ := GenerateOpaqueToken()
	_ = repo.CreateVerificationToken(ctx, NativeVerificationToken{
		TokenHash: expHash,
		UserID:    reg.User.ID,
		Purpose:   PurposeVerifyEmail,
		ExpiresAt: time.Now().UTC().Add(-1 * time.Minute),
		CreatedAt: time.Now().UTC().Add(-2 * time.Minute),
	})
	if _, err := svc.ConfirmEmailVerification(ctx, expRaw); !errors.Is(err, ErrInvalidOrExpiredToken) {
		t.Fatalf("expired verification token must be rejected, got %v", err)
	}

	// Issue 2 active sessions before password reset
	_, sess2, _, err := svc.Login(ctx, "bob@example.com", "InitialPass!123")
	if err != nil {
		t.Fatalf("second login failed: %v", err)
	}

	// Unknown account reset returns nil cleanly (anti-enumeration)
	if err := svc.RequestPasswordReset(ctx, "ghost@example.com"); err != nil {
		t.Fatalf("non-existing account reset request should return non-revealing nil, got %v", err)
	}
	if mailer.latestResetToken("ghost@example.com") != "" {
		t.Fatalf("ghost account must never trigger an email send")
	}

	// Known account reset
	if err := svc.RequestPasswordReset(ctx, "bob@example.com"); err != nil {
		t.Fatalf("RequestPasswordReset for Bob: %v", err)
	}
	resetTok := mailer.latestResetToken("bob@example.com")
	if resetTok == "" {
		t.Fatalf("expected spy mailer to capture reset token")
	}

	// Wrong-purpose token (verify token used as reset) must fail
	if _, err := svc.ConfirmPasswordReset(ctx, verifyTok, "NewSecurePass!789"); !errors.Is(err, ErrInvalidOrExpiredToken) {
		t.Fatalf("verify token used for password reset must fail, got %v", err)
	}

	// Confirm reset succeeds and returns userID
	uid, err := svc.ConfirmPasswordReset(ctx, resetTok, "NewSecurePass!789")
	if err != nil || uid != reg.User.ID {
		t.Fatalf("ConfirmPasswordReset failed: uid=%q err=%v", uid, err)
	}
	// Reused reset token must fail
	if _, err := svc.ConfirmPasswordReset(ctx, resetTok, "AnotherPass!999"); !errors.Is(err, ErrInvalidOrExpiredToken) {
		t.Fatalf("reused reset token must fail, got %v", err)
	}

	// Old sessions must all be revoked
	if _, _, ok := svc.AuthenticateToken(ctx, reg.SessionToken); ok {
		t.Fatalf("session 1 must be revoked after password reset")
	}
	if _, _, ok := svc.AuthenticateToken(ctx, sess2); ok {
		t.Fatalf("session 2 must be revoked after password reset")
	}

	// Old password fails, new password succeeds
	if _, _, _, err := svc.Login(ctx, "bob@example.com", "InitialPass!123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password must no longer work")
	}
	_, sessNew, _, err := svc.Login(ctx, "bob@example.com", "NewSecurePass!789")
	if err != nil || sessNew == "" {
		t.Fatalf("new password login failed: %v", err)
	}
}

func openIsolatedAuthPG(t *testing.T) (*sql.DB, string) {
	t.Helper()
	baseURL := strings.TrimSpace(os.Getenv("KODA_TEST_POSTGRES_URL"))
	if baseURL == "" {
		t.Skip("KODA_TEST_POSTGRES_URL not set; skipping PostgreSQL native auth test")
	}
	adminDB, err := sql.Open("postgres", baseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping postgres: %v", err)
	}
	rb := make([]byte, 4)
	_, _ = rand.Read(rb)
	dbName := fmt.Sprintf("koda_auth_test_%s", hex.EncodeToString(rb))
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
		t.Fatalf("parse KODA_TEST_POSTGRES_URL: %v", err)
	}
	u.Path = "/" + dbName
	isoURL := u.String()
	db, err := sql.Open("postgres", isoURL)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
		t.Fatalf("open isolated DB %s: %v", dbName, err)
	}
	db.SetMaxOpenConns(30)
	t.Cleanup(func() {
		_ = db.Close()
		dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dcancel()
		_, _ = adminDB.ExecContext(dctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		_ = adminDB.Close()
	})
	if _, err := billing.ApplyMigrations(ctx, db); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	return db, isoURL
}

func TestPG_NativeAuthPostgresLifecycleRestartAndReset(t *testing.T) {
	db1, isoURL := openIsolatedAuthPG(t)
	ctx := context.Background()
	mailer := newSpyEmailSender()
	svc1 := NewNativeAuthService(NewPostgresNativeAuthRepository(db1), mailer)

	// Concurrent PG registrations with identical normalized email -> 1 winner, rest ErrDuplicateAccount
	var winners atomic.Int32
	var dups atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, regErr := svc1.Register(ctx, "PG-User@Example.COM", "PostgresPass!123", fmt.Sprintf("User%d", idx))
			if regErr == nil {
				winners.Add(1)
			} else if errors.Is(regErr, ErrDuplicateAccount) {
				dups.Add(1)
			} else {
				t.Errorf("PG concurrent register unexpected err: %v", regErr)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if winners.Load() != 1 || dups.Load() != 11 {
		t.Fatalf("PG race expected 1 winner & 11 duplicates, got winners=%d dups=%d", winners.Load(), dups.Load())
	}

	// Check raw secrets/tokens are NEVER stored plaintext in PostgreSQL
	user, sessTok, _, err := svc1.Login(ctx, "pg-user@example.com", "PostgresPass!123")
	if err != nil {
		t.Fatalf("PG Login failed: %v", err)
	}
	var storedHash string
	if err := db1.QueryRowContext(ctx, `SELECT password_hash FROM native_auth_accounts WHERE user_id = $1`, user.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query password_hash: %v", err)
	}
	if !strings.HasPrefix(storedHash, "$argon2id$v=19$") || storedHash == "PostgresPass!123" {
		t.Fatalf("expected Argon2id hash in PG, got %q", storedHash)
	}
	var sessCount int
	if err := db1.QueryRowContext(ctx, `SELECT COUNT(*) FROM native_sessions WHERE token_hash = $1`, HashOpaqueToken(sessTok)).Scan(&sessCount); err != nil || sessCount != 1 {
		t.Fatalf("expected session hashed in PG, count=%d err=%v", sessCount, err)
	}
	// Verify raw token itself does not appear anywhere as token_hash
	var rawMatch int
	_ = db1.QueryRowContext(ctx, `SELECT COUNT(*) FROM native_sessions WHERE token_hash = $1`, sessTok).Scan(&rawMatch)
	if rawMatch != 0 {
		t.Fatalf("raw session token must never be stored directly")
	}

	// Verify email token persisted & single-use
	verifyTok := mailer.latestVerifyToken("pg-user@example.com")
	if verifyTok == "" {
		t.Fatalf("expected PG registration to trigger verification email when EmailSender configured")
	}
	if _, err := svc1.ConfirmEmailVerification(ctx, verifyTok); err != nil {
		t.Fatalf("PG ConfirmEmailVerification: %v", err)
	}
	if _, err := svc1.ConfirmEmailVerification(ctx, verifyTok); !errors.Is(err, ErrInvalidOrExpiredToken) {
		t.Fatalf("PG reused verify token must fail, got %v", err)
	}

	// Simulate full service/database connection restart
	_ = db1.Close()
	db2, err := sql.Open("postgres", isoURL)
	if err != nil {
		t.Fatalf("reopen PG DB: %v", err)
	}
	defer func() { _ = db2.Close() }()
	mailer2 := newSpyEmailSender()
	svc2 := NewNativeAuthService(NewPostgresNativeAuthRepository(db2), mailer2)

	// Existing session + verified status survive restart!
	_, gotUser, ok := svc2.AuthenticateToken(ctx, sessTok)
	if !ok || gotUser == nil || !gotUser.EmailVerified || gotUser.ID != user.ID {
		t.Fatalf("expected PG session and verified status to survive restart: ok=%v user=%+v", ok, gotUser)
	}

	// Password reset after restart revokes sessTok & rejects reuse
	if err := svc2.RequestPasswordReset(ctx, "pg-user@example.com"); err != nil {
		t.Fatalf("PG RequestPasswordReset: %v", err)
	}
	resetTok := mailer2.latestResetToken("pg-user@example.com")
	if _, err := svc2.ConfirmPasswordReset(ctx, resetTok, "PostgresNewPass!456"); err != nil {
		t.Fatalf("PG ConfirmPasswordReset: %v", err)
	}
	if _, _, ok := svc2.AuthenticateToken(ctx, sessTok); ok {
		t.Fatalf("PG prior session must be revoked after password reset")
	}
	if _, _, _, err := svc2.Login(ctx, "pg-user@example.com", "PostgresPass!123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("PG old password must fail after reset")
	}
	if _, newTok, _, err := svc2.Login(ctx, "pg-user@example.com", "PostgresNewPass!456"); err != nil || newTok == "" {
		t.Fatalf("PG new password login failed: %v", err)
	}
}
