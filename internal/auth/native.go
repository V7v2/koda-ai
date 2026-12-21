package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/argon2"
)

const (
	argon2Time    uint32 = 3
	argon2Memory  uint32 = 64 * 1024 // 64 MiB
	argon2Threads uint8  = 2
	argon2KeyLen  uint32 = 32
	argon2SaltLen int    = 16

	NativeSessionTTL           = 24 * time.Hour
	EmailVerificationTokenTTL  = 24 * time.Hour
	PasswordResetTokenTTL      = 30 * time.Minute
	AuthMethodKodaNative       = "koda_native"
	AuthMethodGoogleOIDC       = "google_oidc"
	AuthProviderNativePassword = "native_password"
)

type NativeTokenPurpose string

const (
	PurposeVerifyEmail   NativeTokenPurpose = "verify_email"
	PurposePasswordReset NativeTokenPurpose = "password_reset"
)

var (
	ErrInvalidEmail              = errors.New("valid email address is required")
	ErrWeakPassword              = errors.New("password must be between 8 and 128 characters")
	ErrDuplicateAccount          = errors.New("account cannot be registered")
	ErrInvalidCredentials        = errors.New("invalid email or password")
	ErrInvalidOrExpiredToken     = errors.New("verification or reset token is invalid or has expired")
	ErrEmailProviderUnconfigured = errors.New("email delivery provider is not configured on this server")
	ErrPostgresAuthUnconfigured  = errors.New("postgresql connection is nil")
)

// NativeUser represents a canonical Koda-owned user account.
// Password hashes are strictly excluded from JSON serialization.
type NativeUser struct {
	ID              string    `json:"id"`
	Email           string    `json:"email"`
	NormalizedEmail string    `json:"-"`
	EmailVerified   bool      `json:"emailVerified"`
	DisplayName     string    `json:"displayName,omitempty"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// NativeSession persists a revocable server-side session keyed by SHA-256 token hash.
type NativeSession struct {
	TokenHash     string     `json:"-"`
	UserID        string     `json:"userId"`
	AuthMethod    string     `json:"authMethod"`
	GoogleSub     string     `json:"googleSub,omitempty"`
	GoogleEmail   string     `json:"googleEmail,omitempty"`
	GoogleName    string     `json:"googleName,omitempty"`
	GooglePicture string     `json:"googlePicture,omitempty"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	RevokedAt     *time.Time `json:"revokedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	LastSeenAt    time.Time  `json:"lastSeenAt"`
}

// NativeVerificationToken stores only the SHA-256 digest of a single-use opaque token.
type NativeVerificationToken struct {
	TokenHash  string
	UserID     string
	Purpose    NativeTokenPurpose
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

// EmailSender defines the pluggable transport interface for authentication emails.
// Real implementations must never log raw verification or reset tokens.
type EmailSender interface {
	ProviderName() string
	IsConfigured() bool
	SendVerificationEmail(ctx context.Context, toEmail, rawToken string) error
	SendPasswordResetEmail(ctx context.Context, toEmail, rawToken string) error
}

// UnconfiguredEmailSender explicitly reports missing email provider configuration without sending mail.
type UnconfiguredEmailSender struct{}

func (u *UnconfiguredEmailSender) ProviderName() string { return "unconfigured" }
func (u *UnconfiguredEmailSender) IsConfigured() bool   { return false }
func (u *UnconfiguredEmailSender) SendVerificationEmail(ctx context.Context, toEmail, rawToken string) error {
	return ErrEmailProviderUnconfigured
}
func (u *UnconfiguredEmailSender) SendPasswordResetEmail(ctx context.Context, toEmail, rawToken string) error {
	return ErrEmailProviderUnconfigured
}

// NativeAuthRepository abstracts durable persistence for native users, hashed sessions, and tokens.
type NativeAuthRepository interface {
	CreateNativeUser(ctx context.Context, user NativeUser, passwordHash string) (*NativeUser, error)
	GetNativeUserByEmail(ctx context.Context, normalizedEmail string) (*NativeUser, string, error)
	GetNativeUserByID(ctx context.Context, userID string) (*NativeUser, error)
	CreateSession(ctx context.Context, sess NativeSession) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*NativeSession, bool)
	RevokeSessionByTokenHash(ctx context.Context, tokenHash string) error
	RevokeAllUserSessions(ctx context.Context, userID string) error
	CreateVerificationToken(ctx context.Context, tok NativeVerificationToken) error
	ConsumeVerificationToken(ctx context.Context, tokenHash string, purpose NativeTokenPurpose) (string, error)
	MarkEmailVerified(ctx context.Context, userID string) (*NativeUser, error)
	UpdatePasswordAndRevokeSessions(ctx context.Context, tokenHash, newPasswordHash string) (string, error)
}

// NormalizeAndValidateEmail validates and canonicalizes a user email address.
func NormalizeAndValidateEmail(raw string) (displayEmail string, normalized string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 320 || strings.ContainsAny(trimmed, "\r\n\t<>\"' ") {
		return "", "", ErrInvalidEmail
	}
	parsed, parseErr := mail.ParseAddress(trimmed)
	if parseErr != nil || parsed.Address != trimmed {
		return "", "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-3 {
		return "", "", ErrInvalidEmail
	}
	domainPart := trimmed[at+1:]
	if !strings.Contains(domainPart, ".") || strings.HasPrefix(domainPart, ".") || strings.HasSuffix(domainPart, ".") {
		return "", "", ErrInvalidEmail
	}
	return trimmed, strings.ToLower(trimmed), nil
}

// ValidatePassword enforces baseline length and control-character safety without rejecting complex passphrases.
func ValidatePassword(password string) error {
	if len(password) < 8 || len(password) > 128 {
		return ErrWeakPassword
	}
	hasVisible := false
	for _, r := range password {
		if unicode.IsControl(r) {
			return errors.New("password cannot contain control characters")
		}
		if !unicode.IsSpace(r) {
			hasVisible = true
		}
	}
	if !hasVisible {
		return ErrWeakPassword
	}
	return nil
}

// HashPassword hashes a plaintext password with vetted Argon2id and a CSPRNG salt.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	sum := argon2.IDKey([]byte(password), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2Memory,
		argon2Time,
		argon2Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	), nil
}

// VerifyPassword compares a candidate password against an Argon2id PHC string in constant time.
func VerifyPassword(encodedHash, password string) bool {
	if encodedHash == "" || password == "" || len(password) > 128 {
		return false
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	if !strings.HasPrefix(parts[2], "v=") {
		return false
	}
	ver, err := strconv.Atoi(strings.TrimPrefix(parts[2], "v="))
	if err != nil || ver != argon2.Version {
		return false
	}
	var mem, t uint64
	var p uint64
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false
		}
		val, convErr := strconv.ParseUint(pair[1], 10, 32)
		if convErr != nil {
			return false
		}
		switch pair[0] {
		case "m":
			mem = val
		case "t":
			t = val
		case "p":
			p = val
		}
	}
	if mem == 0 || t == 0 || p == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) == 0 {
		return false
	}
	computed := argon2.IDKey([]byte(password), salt, uint32(t), uint32(mem), uint8(p), uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(expectedHash, computed) == 1
}

// GenerateOpaqueToken creates a 256-bit random bearer/verification token and its SHA-256 hex digest.
func GenerateOpaqueToken() (rawToken string, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate random token: %w", err)
	}
	rawToken = hex.EncodeToString(buf)
	return rawToken, HashOpaqueToken(rawToken), nil
}

// HashOpaqueToken hashes raw opaque tokens with SHA-256 before persistence or lookup.
func HashOpaqueToken(rawToken string) string {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// NativeAuthService coordinates Koda-native registration, login, sessions, verification, and password recovery.
type NativeAuthService struct {
	repo        NativeAuthRepository
	mu          sync.RWMutex
	emailSender EmailSender
	dummyHash   string
}

// NewNativeAuthService creates a NativeAuthService backed by repo and optional emailSender.
func NewNativeAuthService(repo NativeAuthRepository, emailSender EmailSender) *NativeAuthService {
	if repo == nil {
		repo = NewMemoryNativeAuthRepository()
	}
	if emailSender == nil {
		emailSender = &UnconfiguredEmailSender{}
	}
	dummy, _ := HashPassword("koda-timing-dummy-password-placeholder")
	return &NativeAuthService{
		repo:        repo,
		emailSender: emailSender,
		dummyHash:   dummy,
	}
}

// SetEmailSender swaps the configured verification/recovery EmailSender adapter.
func (s *NativeAuthService) SetEmailSender(sender EmailSender) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sender == nil {
		s.emailSender = &UnconfiguredEmailSender{}
		return
	}
	s.emailSender = sender
}

// IsEmailProviderConfigured returns whether a real/active email transport adapter is configured.
func (s *NativeAuthService) IsEmailProviderConfigured() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	sender := s.emailSender
	s.mu.RUnlock()
	return sender != nil && sender.IsConfigured()
}

// EmailProviderName returns the active email transport provider name.
func (s *NativeAuthService) EmailProviderName() string {
	if s == nil {
		return "unconfigured"
	}
	s.mu.RLock()
	sender := s.emailSender
	s.mu.RUnlock()
	if sender == nil {
		return "unconfigured"
	}
	return sender.ProviderName()
}

// RegisterResult conveys safe registration outcome without leaking existing account presence.
type RegisterResult struct {
	User                  *NativeUser
	SessionToken          string
	Session               *NativeSession
	EmailVerificationSent bool
}

// Register creates a native Koda account with an Argon2id password hash and issues an active session.
func (s *NativeAuthService) Register(ctx context.Context, email, password, displayName string) (*RegisterResult, error) {
	cleanEmail, normEmail, err := NormalizeAndValidateEmail(email)
	if err != nil {
		return nil, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	pwHash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}

	disp := strings.TrimSpace(displayName)
	if disp == "" {
		if at := strings.IndexByte(cleanEmail, '@'); at > 0 {
			disp = cleanEmail[:at]
		}
	}
	if len(disp) > 120 {
		disp = disp[:120]
	}

	idBytes := make([]byte, 12)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	user := NativeUser{
		ID:              "koda_usr_" + hex.EncodeToString(idBytes),
		Email:           cleanEmail,
		NormalizedEmail: normEmail,
		EmailVerified:   false,
		DisplayName:     disp,
		Status:          "active",
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	createdUser, err := s.repo.CreateNativeUser(ctx, user, pwHash)
	if err != nil {
		return nil, err
	}

	rawSess, sessHash, err := GenerateOpaqueToken()
	if err != nil {
		return nil, err
	}
	sess := NativeSession{
		TokenHash:  sessHash,
		UserID:     createdUser.ID,
		AuthMethod: AuthMethodKodaNative,
		ExpiresAt:  now.Add(NativeSessionTTL),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := s.repo.CreateSession(ctx, sess); err != nil {
		return nil, err
	}

	sent := false
	if s.IsEmailProviderConfigured() {
		sent, _ = s.RequestEmailVerification(ctx, createdUser.ID)
	}

	return &RegisterResult{
		User:                  createdUser,
		SessionToken:          rawSess,
		Session:               &sess,
		EmailVerificationSent: sent,
	}, nil
}

// Login authenticates a native Koda user and issues a fresh revocable session token.
func (s *NativeAuthService) Login(ctx context.Context, email, password string) (*NativeUser, string, *NativeSession, error) {
	_, normEmail, err := NormalizeAndValidateEmail(email)
	if err != nil || password == "" {
		return nil, "", nil, ErrInvalidCredentials
	}
	user, pwHash, err := s.repo.GetNativeUserByEmail(ctx, normEmail)
	if err != nil || user == nil || pwHash == "" {
		_ = VerifyPassword(s.dummyHash, password)
		return nil, "", nil, ErrInvalidCredentials
	}
	if user.Status != "" && user.Status != "active" {
		_ = VerifyPassword(s.dummyHash, password)
		return nil, "", nil, ErrInvalidCredentials
	}
	if !VerifyPassword(pwHash, password) {
		return nil, "", nil, ErrInvalidCredentials
	}

	rawSess, sessHash, err := GenerateOpaqueToken()
	if err != nil {
		return nil, "", nil, err
	}
	now := time.Now().UTC()
	sess := NativeSession{
		TokenHash:  sessHash,
		UserID:     user.ID,
		AuthMethod: AuthMethodKodaNative,
		ExpiresAt:  now.Add(NativeSessionTTL),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := s.repo.CreateSession(ctx, sess); err != nil {
		return nil, "", nil, err
	}
	return user, rawSess, &sess, nil
}

// PersistExternalSession stores a federated (e.g. Google OIDC) session in the durable session repository.
func (s *NativeAuthService) PersistExternalSession(ctx context.Context, rawToken string, sess NativeSession) error {
	if s == nil || s.repo == nil {
		return nil
	}
	tokHash := HashOpaqueToken(rawToken)
	if tokHash == "" {
		return errors.New("empty session token")
	}
	sess.TokenHash = tokHash
	return s.repo.CreateSession(ctx, sess)
}

// AuthenticateToken validates a raw opaque session token by SHA-256 hash lookup.
func (s *NativeAuthService) AuthenticateToken(ctx context.Context, rawToken string) (*NativeSession, *NativeUser, bool) {
	if s == nil || s.repo == nil {
		return nil, nil, false
	}
	tokHash := HashOpaqueToken(rawToken)
	if tokHash == "" {
		return nil, nil, false
	}
	sess, ok := s.repo.GetSessionByTokenHash(ctx, tokHash)
	if !ok || sess == nil {
		return nil, nil, false
	}
	if sess.RevokedAt != nil || !sess.ExpiresAt.After(time.Now().UTC()) {
		return nil, nil, false
	}
	var user *NativeUser
	if sess.AuthMethod == AuthMethodKodaNative || strings.HasPrefix(sess.UserID, "koda_usr_") {
		u, err := s.repo.GetNativeUserByID(ctx, sess.UserID)
		if err != nil || u == nil || (u.Status != "" && u.Status != "active") {
			return nil, nil, false
		}
		user = u
	}
	return sess, user, true
}

// GetUser retrieves canonical native user metadata by userID.
func (s *NativeAuthService) GetUser(ctx context.Context, userID string) (*NativeUser, error) {
	return s.repo.GetNativeUserByID(ctx, userID)
}

// RevokeToken invalidates one session token server-side.
func (s *NativeAuthService) RevokeToken(ctx context.Context, rawToken string) error {
	if s == nil || s.repo == nil {
		return nil
	}
	tokHash := HashOpaqueToken(rawToken)
	if tokHash == "" {
		return nil
	}
	return s.repo.RevokeSessionByTokenHash(ctx, tokHash)
}

// RevokeAllSessions revokes every active session belonging to userID.
func (s *NativeAuthService) RevokeAllSessions(ctx context.Context, userID string) error {
	if s == nil || s.repo == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	return s.repo.RevokeAllUserSessions(ctx, strings.TrimSpace(userID))
}

// RequestEmailVerification issues a single-use hashed verification token and sends it through EmailSender.
func (s *NativeAuthService) RequestEmailVerification(ctx context.Context, userID string) (bool, error) {
	s.mu.RLock()
	sender := s.emailSender
	s.mu.RUnlock()
	if sender == nil || !sender.IsConfigured() {
		return false, ErrEmailProviderUnconfigured
	}
	user, err := s.repo.GetNativeUserByID(ctx, userID)
	if err != nil || user == nil {
		return false, ErrAccountNotFound
	}
	if user.EmailVerified {
		return false, nil
	}
	rawTok, tokHash, err := GenerateOpaqueToken()
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if err := s.repo.CreateVerificationToken(ctx, NativeVerificationToken{
		TokenHash: tokHash,
		UserID:    user.ID,
		Purpose:   PurposeVerifyEmail,
		ExpiresAt: now.Add(EmailVerificationTokenTTL),
		CreatedAt: now,
	}); err != nil {
		return false, err
	}
	if err := sender.SendVerificationEmail(ctx, user.Email, rawTok); err != nil {
		return false, err
	}
	return true, nil
}

// ConfirmEmailVerification validates a single-use non-expired verification token and marks the user email verified.
func (s *NativeAuthService) ConfirmEmailVerification(ctx context.Context, rawToken string) (*NativeUser, error) {
	tokHash := HashOpaqueToken(rawToken)
	if tokHash == "" {
		return nil, ErrInvalidOrExpiredToken
	}
	userID, err := s.repo.ConsumeVerificationToken(ctx, tokHash, PurposeVerifyEmail)
	if err != nil {
		return nil, ErrInvalidOrExpiredToken
	}
	return s.repo.MarkEmailVerified(ctx, userID)
}

// RequestPasswordReset checks EmailSender configuration first (preventing enumeration),
// then dispatches a single-use reset token only if a matching native account exists.
func (s *NativeAuthService) RequestPasswordReset(ctx context.Context, email string) error {
	s.mu.RLock()
	sender := s.emailSender
	s.mu.RUnlock()
	if sender == nil || !sender.IsConfigured() {
		return ErrEmailProviderUnconfigured
	}
	_, normEmail, err := NormalizeAndValidateEmail(email)
	if err != nil {
		return ErrInvalidEmail
	}
	user, _, lookupErr := s.repo.GetNativeUserByEmail(ctx, normEmail)
	if lookupErr != nil || user == nil {
		// Silent success to prevent account enumeration
		return nil
	}
	rawTok, tokHash, err := GenerateOpaqueToken()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := s.repo.CreateVerificationToken(ctx, NativeVerificationToken{
		TokenHash: tokHash,
		UserID:    user.ID,
		Purpose:   PurposePasswordReset,
		ExpiresAt: now.Add(PasswordResetTokenTTL),
		CreatedAt: now,
	}); err != nil {
		return err
	}
	return sender.SendPasswordResetEmail(ctx, user.Email, rawTok)
}

// ConfirmPasswordReset validates newPassword, consumes the single-use reset token, updates the hash,
// and revokes all active sessions for the account. Returns affected userID on success.
func (s *NativeAuthService) ConfirmPasswordReset(ctx context.Context, rawToken, newPassword string) (string, error) {
	if err := ValidatePassword(newPassword); err != nil {
		return "", err
	}
	tokHash := HashOpaqueToken(rawToken)
	if tokHash == "" {
		return "", ErrInvalidOrExpiredToken
	}
	pwHash, err := HashPassword(newPassword)
	if err != nil {
		return "", err
	}
	userID, err := s.repo.UpdatePasswordAndRevokeSessions(ctx, tokHash, pwHash)
	if err != nil {
		return "", ErrInvalidOrExpiredToken
	}
	return userID, nil
}

// MemoryNativeAuthRepository provides a thread-safe in-memory implementation for development/unit tests.
type MemoryNativeAuthRepository struct {
	mu           sync.RWMutex
	users        map[string]NativeUser
	emailIndex   map[string]string // normalizedEmail -> userID
	pwHashes     map[string]string // userID -> Argon2id hash
	sessions     map[string]NativeSession
	tokens       map[string]NativeVerificationToken
}

func NewMemoryNativeAuthRepository() *MemoryNativeAuthRepository {
	return &MemoryNativeAuthRepository{
		users:      make(map[string]NativeUser),
		emailIndex: make(map[string]string),
		pwHashes:   make(map[string]string),
		sessions:   make(map[string]NativeSession),
		tokens:     make(map[string]NativeVerificationToken),
	}
}

func (m *MemoryNativeAuthRepository) CreateNativeUser(ctx context.Context, user NativeUser, passwordHash string) (*NativeUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.emailIndex[user.NormalizedEmail]; exists {
		return nil, ErrDuplicateAccount
	}
	m.users[user.ID] = user
	m.emailIndex[user.NormalizedEmail] = user.ID
	m.pwHashes[user.ID] = passwordHash
	cp := user
	return &cp, nil
}

func (m *MemoryNativeAuthRepository) GetNativeUserByEmail(ctx context.Context, normalizedEmail string) (*NativeUser, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	uid, ok := m.emailIndex[normalizedEmail]
	if !ok {
		return nil, "", ErrAccountNotFound
	}
	u := m.users[uid]
	return &u, m.pwHashes[uid], nil
}

func (m *MemoryNativeAuthRepository) GetNativeUserByID(ctx context.Context, userID string) (*NativeUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[userID]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := u
	return &cp, nil
}

func (m *MemoryNativeAuthRepository) CreateSession(ctx context.Context, sess NativeSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[sess.TokenHash] = sess
	return nil
}

func (m *MemoryNativeAuthRepository) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*NativeSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[tokenHash]
	if !ok || sess.RevokedAt != nil || !sess.ExpiresAt.After(time.Now().UTC()) {
		return nil, false
	}
	sess.LastSeenAt = time.Now().UTC()
	m.sessions[tokenHash] = sess
	cp := sess
	return &cp, true
}

func (m *MemoryNativeAuthRepository) RevokeSessionByTokenHash(ctx context.Context, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess, ok := m.sessions[tokenHash]; ok {
		now := time.Now().UTC()
		sess.RevokedAt = &now
		m.sessions[tokenHash] = sess
	}
	return nil
}

func (m *MemoryNativeAuthRepository) RevokeAllUserSessions(ctx context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for k, sess := range m.sessions {
		if sess.UserID == userID && sess.RevokedAt == nil {
			sess.RevokedAt = &now
			m.sessions[k] = sess
		}
	}
	return nil
}

func (m *MemoryNativeAuthRepository) CreateVerificationToken(ctx context.Context, tok NativeVerificationToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[tok.TokenHash] = tok
	return nil
}

func (m *MemoryNativeAuthRepository) ConsumeVerificationToken(ctx context.Context, tokenHash string, purpose NativeTokenPurpose) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, ok := m.tokens[tokenHash]
	if !ok || tok.Purpose != purpose || tok.ConsumedAt != nil || !tok.ExpiresAt.After(time.Now().UTC()) {
		return "", ErrInvalidOrExpiredToken
	}
	now := time.Now().UTC()
	tok.ConsumedAt = &now
	m.tokens[tokenHash] = tok
	return tok.UserID, nil
}

func (m *MemoryNativeAuthRepository) MarkEmailVerified(ctx context.Context, userID string) (*NativeUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return nil, ErrAccountNotFound
	}
	u.EmailVerified = true
	u.UpdatedAt = time.Now().UTC()
	m.users[userID] = u
	cp := u
	return &cp, nil
}

func (m *MemoryNativeAuthRepository) UpdatePasswordAndRevokeSessions(ctx context.Context, tokenHash, newPasswordHash string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, ok := m.tokens[tokenHash]
	if !ok || tok.Purpose != PurposePasswordReset || tok.ConsumedAt != nil || !tok.ExpiresAt.After(time.Now().UTC()) {
		return "", ErrInvalidOrExpiredToken
	}
	u, exists := m.users[tok.UserID]
	if !exists {
		return "", ErrAccountNotFound
	}
	now := time.Now().UTC()
	tok.ConsumedAt = &now
	m.tokens[tokenHash] = tok
	m.pwHashes[tok.UserID] = newPasswordHash
	u.UpdatedAt = now
	m.users[tok.UserID] = u
	for k, sess := range m.sessions {
		if sess.UserID == tok.UserID && sess.RevokedAt == nil {
			sess.RevokedAt = &now
			m.sessions[k] = sess
		}
	}
	return tok.UserID, nil
}
