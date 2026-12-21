package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// PostgresNativeAuthRepository implements durable ACID PostgreSQL storage for native accounts and hashed sessions.
type PostgresNativeAuthRepository struct {
	db *sql.DB
}

func NewPostgresNativeAuthRepository(db *sql.DB) *PostgresNativeAuthRepository {
	return &PostgresNativeAuthRepository{db: db}
}

func isPGUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && string(pqErr.Code) == "23505"
}

func (p *PostgresNativeAuthRepository) CreateNativeUser(ctx context.Context, user NativeUser, passwordHash string) (*NativeUser, error) {
	if p.db == nil {
		return nil, ErrPostgresAuthUnconfigured
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO native_users (id, email, normalized_email, email_verified, display_name, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, user.ID, user.Email, user.NormalizedEmail, user.EmailVerified, user.DisplayName, user.Status, user.CreatedAt, user.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return nil, ErrDuplicateAccount
		}
		return nil, fmt.Errorf("insert native user: %w", err)
	}

	rnd := make([]byte, 10)
	_, _ = rand.Read(rnd)
	acctID := "acct_" + hex.EncodeToString(rnd)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO native_auth_accounts (id, user_id, provider, provider_account_id, password_hash, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, acctID, user.ID, AuthProviderNativePassword, user.NormalizedEmail, passwordHash, user.CreatedAt, user.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return nil, ErrDuplicateAccount
		}
		return nil, fmt.Errorf("insert native auth account: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	cp := user
	return &cp, nil
}

func (p *PostgresNativeAuthRepository) GetNativeUserByEmail(ctx context.Context, normalizedEmail string) (*NativeUser, string, error) {
	if p.db == nil {
		return nil, "", ErrPostgresAuthUnconfigured
	}
	var u NativeUser
	var pwHash string
	err := p.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.normalized_email, u.email_verified, u.display_name, u.status, u.created_at, u.updated_at, a.password_hash
		FROM native_users u
		JOIN native_auth_accounts a ON a.user_id = u.id AND a.provider = $2
		WHERE u.normalized_email = $1
	`, normalizedEmail, AuthProviderNativePassword).Scan(
		&u.ID, &u.Email, &u.NormalizedEmail, &u.EmailVerified, &u.DisplayName, &u.Status, &u.CreatedAt, &u.UpdatedAt, &pwHash,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrAccountNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return &u, pwHash, nil
}

func (p *PostgresNativeAuthRepository) GetNativeUserByID(ctx context.Context, userID string) (*NativeUser, error) {
	if p.db == nil {
		return nil, ErrPostgresAuthUnconfigured
	}
	var u NativeUser
	err := p.db.QueryRowContext(ctx, `
		SELECT id, email, normalized_email, email_verified, display_name, status, created_at, updated_at
		FROM native_users
		WHERE id = $1
	`, userID).Scan(&u.ID, &u.Email, &u.NormalizedEmail, &u.EmailVerified, &u.DisplayName, &u.Status, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (p *PostgresNativeAuthRepository) CreateSession(ctx context.Context, sess NativeSession) error {
	if p.db == nil {
		return ErrPostgresAuthUnconfigured
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO native_sessions (token_hash, user_id, auth_method, google_sub, google_email, google_name, google_picture, expires_at, revoked_at, created_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL, $9, $10)
		ON CONFLICT (token_hash) DO UPDATE SET
			expires_at = EXCLUDED.expires_at,
			revoked_at = NULL,
			last_seen_at = EXCLUDED.last_seen_at
	`, sess.TokenHash, sess.UserID, sess.AuthMethod, sess.GoogleSub, sess.GoogleEmail, sess.GoogleName, sess.GooglePicture, sess.ExpiresAt, sess.CreatedAt, sess.LastSeenAt)
	return err
}

func (p *PostgresNativeAuthRepository) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*NativeSession, bool) {
	if p.db == nil {
		return nil, false
	}
	now := time.Now().UTC()
	var sess NativeSession
	var revokedAt sql.NullTime
	err := p.db.QueryRowContext(ctx, `
		UPDATE native_sessions
		SET last_seen_at = $2
		WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > $2
		RETURNING token_hash, user_id, auth_method, google_sub, google_email, google_name, google_picture, expires_at, revoked_at, created_at, last_seen_at
	`, tokenHash, now).Scan(
		&sess.TokenHash, &sess.UserID, &sess.AuthMethod, &sess.GoogleSub, &sess.GoogleEmail, &sess.GoogleName, &sess.GooglePicture,
		&sess.ExpiresAt, &revokedAt, &sess.CreatedAt, &sess.LastSeenAt,
	)
	if err != nil {
		return nil, false
	}
	if revokedAt.Valid {
		t := revokedAt.Time
		sess.RevokedAt = &t
		return nil, false
	}
	return &sess, true
}

func (p *PostgresNativeAuthRepository) RevokeSessionByTokenHash(ctx context.Context, tokenHash string) error {
	if p.db == nil {
		return ErrPostgresAuthUnconfigured
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE native_sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL
	`, tokenHash, time.Now().UTC())
	return err
}

func (p *PostgresNativeAuthRepository) RevokeAllUserSessions(ctx context.Context, userID string) error {
	if p.db == nil {
		return ErrPostgresAuthUnconfigured
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE native_sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL
	`, userID, time.Now().UTC())
	return err
}

func (p *PostgresNativeAuthRepository) CreateVerificationToken(ctx context.Context, tok NativeVerificationToken) error {
	if p.db == nil {
		return ErrPostgresAuthUnconfigured
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO native_verification_tokens (token_hash, user_id, purpose, expires_at, consumed_at, created_at)
		VALUES ($1, $2, $3, $4, NULL, $5)
	`, tok.TokenHash, tok.UserID, string(tok.Purpose), tok.ExpiresAt, tok.CreatedAt)
	return err
}

func (p *PostgresNativeAuthRepository) ConsumeVerificationToken(ctx context.Context, tokenHash string, purpose NativeTokenPurpose) (string, error) {
	if p.db == nil {
		return "", ErrPostgresAuthUnconfigured
	}
	now := time.Now().UTC()
	var userID string
	err := p.db.QueryRowContext(ctx, `
		UPDATE native_verification_tokens
		SET consumed_at = $3
		WHERE token_hash = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > $3
		RETURNING user_id
	`, tokenHash, string(purpose), now).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidOrExpiredToken
	}
	if err != nil {
		return "", err
	}
	return userID, nil
}

func (p *PostgresNativeAuthRepository) MarkEmailVerified(ctx context.Context, userID string) (*NativeUser, error) {
	if p.db == nil {
		return nil, ErrPostgresAuthUnconfigured
	}
	var u NativeUser
	err := p.db.QueryRowContext(ctx, `
		UPDATE native_users
		SET email_verified = TRUE, updated_at = $2
		WHERE id = $1
		RETURNING id, email, normalized_email, email_verified, display_name, status, created_at, updated_at
	`, userID, time.Now().UTC()).Scan(&u.ID, &u.Email, &u.NormalizedEmail, &u.EmailVerified, &u.DisplayName, &u.Status, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (p *PostgresNativeAuthRepository) UpdatePasswordAndRevokeSessions(ctx context.Context, tokenHash, newPasswordHash string) (string, error) {
	if p.db == nil {
		return "", ErrPostgresAuthUnconfigured
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	var userID string
	err = tx.QueryRowContext(ctx, `
		UPDATE native_verification_tokens
		SET consumed_at = $2
		WHERE token_hash = $1 AND purpose = $3 AND consumed_at IS NULL AND expires_at > $2
		RETURNING user_id
	`, tokenHash, now, string(PurposePasswordReset)).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidOrExpiredToken
	}
	if err != nil {
		return "", err
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE native_auth_accounts
		SET password_hash = $2, updated_at = $3
		WHERE user_id = $1 AND provider = $4
	`, userID, newPasswordHash, now, AuthProviderNativePassword)
	if err != nil {
		return "", err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return "", ErrAccountNotFound
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE native_users SET updated_at = $2 WHERE id = $1
	`, userID, now)
	if err != nil {
		return "", err
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE native_sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL
	`, userID, now)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}
	return userID, nil
}
