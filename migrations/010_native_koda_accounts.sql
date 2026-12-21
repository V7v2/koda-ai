-- Koda Identity 010 — Native Koda Email/Password Accounts, Hashed Sessions & Single-Use Verification Tokens
-- Migration: 010_native_koda_accounts.sql

BEGIN;

-- 1. Canonical native Koda user records (isolated from external Google sub IDs via koda_usr_* prefix)
CREATE TABLE IF NOT EXISTS native_users (
    id VARCHAR(64) PRIMARY KEY,
    email VARCHAR(320) NOT NULL,
    normalized_email VARCHAR(320) NOT NULL UNIQUE,
    email_verified BOOLEAN NOT NULL DEFAULT FALSE,
    display_name VARCHAR(160) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_native_users_email_non_empty CHECK (length(trim(normalized_email)) > 0),
    CONSTRAINT chk_native_users_status CHECK (status IN ('active', 'suspended', 'disabled'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_native_users_normalized_email ON native_users(normalized_email);

-- 2. Authentication credentials / linked providers per user (no automatic cross-provider email merging)
CREATE TABLE IF NOT EXISTS native_auth_accounts (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES native_users(id) ON DELETE CASCADE,
    provider VARCHAR(32) NOT NULL,
    provider_account_id VARCHAR(320) NOT NULL,
    password_hash TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_native_auth_provider_subject UNIQUE (provider, provider_account_id),
    CONSTRAINT uq_native_auth_user_provider UNIQUE (user_id, provider)
);

CREATE INDEX IF NOT EXISTS idx_native_auth_accounts_user_id ON native_auth_accounts(user_id);

-- 3. Persistent server-side sessions storing ONLY SHA-256 hashes of opaque session tokens
CREATE TABLE IF NOT EXISTS native_sessions (
    token_hash VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(128) NOT NULL,
    auth_method VARCHAR(32) NOT NULL,
    google_sub VARCHAR(128) NOT NULL DEFAULT '',
    google_email VARCHAR(320) NOT NULL DEFAULT '',
    google_name VARCHAR(160) NOT NULL DEFAULT '',
    google_picture TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_native_sessions_user_active ON native_sessions(user_id, expires_at DESC) WHERE revoked_at IS NULL;

-- 4. Single-use expiring verification and password recovery tokens (SHA-256 hash stored at rest)
CREATE TABLE IF NOT EXISTS native_verification_tokens (
    token_hash VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES native_users(id) ON DELETE CASCADE,
    purpose VARCHAR(32) NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_native_token_purpose CHECK (purpose IN ('verify_email', 'password_reset'))
);

CREATE INDEX IF NOT EXISTS idx_native_verification_tokens_user_purpose ON native_verification_tokens(user_id, purpose, created_at DESC);

COMMIT;
