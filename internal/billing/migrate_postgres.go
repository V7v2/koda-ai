package billing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"kodadev.in/koda/migrations"
)

const migrationAdvisoryLockID int64 = 704202611

var (
	ErrPendingMigrations         = errors.New("pending PostgreSQL schema migrations detected; run migrations before starting server")
	ErrMigrationChecksumMismatch = errors.New("applied PostgreSQL migration checksum mismatch")
)

// AppliedMigration records one tracked PostgreSQL schema migration.
type AppliedMigration struct {
	Version   string
	Filename  string
	Checksum  string
	AppliedAt time.Time
}

// ApplyMigrations discovers embedded *.sql files in migrations.FS and applies all pending
// migrations in ascending filename order. Each migration runs atomically inside a single
// transaction alongside its schema_migrations insert so failures never leave partial changes.
func ApplyMigrations(ctx context.Context, db *sql.DB) ([]AppliedMigration, error) {
	if db == nil {
		return nil, ErrPostgresUnconfigured
	}
	return ApplyMigrationsFromFS(ctx, db, migrations.FS)
}

// ApplyMigrationsFromFS applies ordered *.sql migrations from an arbitrary fs.FS inside
// transaction-safe per-migration units under a PostgreSQL advisory lock.
func ApplyMigrationsFromFS(ctx context.Context, db *sql.DB, fsys fs.FS) ([]AppliedMigration, error) {
	if db == nil {
		return nil, ErrPostgresUnconfigured
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationAdvisoryLockID); err != nil {
		return nil, fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockID)
	}()

	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version VARCHAR(128) PRIMARY KEY,
			filename TEXT NOT NULL,
			checksum VARCHAR(64) NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`); err != nil {
		return nil, fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations directory: %w", err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".sql") {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)

	var newlyApplied []AppliedMigration
	for _, name := range files {
		rawBytes, err := fs.ReadFile(fsys, name)
		if err != nil {
			return newlyApplied, fmt.Errorf("read migration %s: %w", name, err)
		}
		version := strings.TrimSuffix(name, ".sql")
		sum := sha256.Sum256(rawBytes)
		checksum := hex.EncodeToString(sum[:])

		var existingChecksum string
		err = conn.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE version = $1`, version).Scan(&existingChecksum)
		if err == nil {
			if existingChecksum != checksum {
				return newlyApplied, fmt.Errorf("migration checksum mismatch for %s: applied=%s, current=%s", name, existingChecksum, checksum)
			}
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return newlyApplied, fmt.Errorf("check schema_migrations for %s: %w", name, err)
		}

		bodySQL := stripOuterTransactionBlock(string(rawBytes))

		tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return newlyApplied, fmt.Errorf("begin migration tx for %s: %w", name, err)
		}

		if _, err := tx.ExecContext(ctx, bodySQL); err != nil {
			_ = tx.Rollback()
			return newlyApplied, fmt.Errorf("execute migration %s: %w", name, err)
		}

		appliedAt := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO schema_migrations (version, filename, checksum, applied_at)
			VALUES ($1, $2, $3, $4)
		`, version, name, checksum, appliedAt); err != nil {
			_ = tx.Rollback()
			return newlyApplied, fmt.Errorf("record schema_migrations for %s: %w", name, err)
		}

		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			return newlyApplied, fmt.Errorf("commit migration %s: %w", name, err)
		}

		newlyApplied = append(newlyApplied, AppliedMigration{
			Version:   version,
			Filename:  name,
			Checksum:  checksum,
			AppliedAt: appliedAt,
		})
	}

	return newlyApplied, nil
}

// ListAppliedMigrations returns all recorded migrations ordered by version.
func ListAppliedMigrations(ctx context.Context, db *sql.DB) ([]AppliedMigration, error) {
	if db == nil {
		return nil, ErrPostgresUnconfigured
	}
	rows, err := db.QueryContext(ctx, `
		SELECT version, filename, checksum, applied_at
		FROM schema_migrations
		ORDER BY version ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AppliedMigration
	for rows.Next() {
		var m AppliedMigration
		if err := rows.Scan(&m.Version, &m.Filename, &m.Checksum, &m.AppliedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// VerifyEmbeddedSchemaApplied verifies read-only that schema_migrations exists, all embedded
// migrations have been applied, and all checksums match without mutating the database.
func VerifyEmbeddedSchemaApplied(ctx context.Context, db *sql.DB) error {
	return VerifySchemaApplied(ctx, db, migrations.FS)
}

// VerifySchemaApplied checks read-only that all *.sql files in fsys are recorded in schema_migrations
// with matching SHA-256 checksums. Returns ErrPendingMigrations or ErrMigrationChecksumMismatch on mismatch.
func VerifySchemaApplied(ctx context.Context, db *sql.DB, fsys fs.FS) error {
	if db == nil {
		return ErrPostgresUnconfigured
	}
	var tableExists bool
	if err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = CURRENT_SCHEMA AND table_name = 'schema_migrations'
		)
	`).Scan(&tableExists); err != nil {
		return fmt.Errorf("check schema_migrations presence: %w", err)
	}
	if !tableExists {
		return fmt.Errorf("%w: schema_migrations table does not exist", ErrPendingMigrations)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("read migrations directory: %w", err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".sql") {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)

	for _, name := range files {
		rawBytes, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		version := strings.TrimSuffix(name, ".sql")
		sum := sha256.Sum256(rawBytes)
		checksum := hex.EncodeToString(sum[:])

		var existingChecksum string
		err = db.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE version = $1`, version).Scan(&existingChecksum)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: migration %s is not applied", ErrPendingMigrations, name)
		}
		if err != nil {
			return fmt.Errorf("verify migration %s: %w", name, err)
		}
		if existingChecksum != checksum {
			return fmt.Errorf("%w: %s applied=%s current=%s", ErrMigrationChecksumMismatch, name, existingChecksum, checksum)
		}
	}
	return nil
}

// stripOuterTransactionBlock removes a top-level BEGIN; and trailing COMMIT; line so the SQL
// executes inside the Go transaction alongside the schema_migrations insert.
func stripOuterTransactionBlock(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	strippedBegin := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.EqualFold(trimmed, "BEGIN;") {
			lines[i] = ""
			strippedBegin = true
		}
		break
	}
	if strippedBegin {
		for i := len(lines) - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "" || strings.HasPrefix(trimmed, "--") {
				continue
			}
			if strings.EqualFold(trimmed, "COMMIT;") {
				lines[i] = ""
			}
			break
		}
	}
	return strings.Join(lines, "\n")
}
