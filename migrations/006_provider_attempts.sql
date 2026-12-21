-- Koda Genesis 001.6 — Durable Provider Attempts Schema
-- Migration: 006_provider_attempts.sql

BEGIN;

-- 1. Preflight assertion: verify no duplicate reservation_id exists if provider_attempts already exists
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.tables
        WHERE table_schema = CURRENT_SCHEMA
          AND table_name = 'provider_attempts'
    ) THEN
        IF EXISTS (
            SELECT reservation_id
            FROM provider_attempts
            WHERE reservation_id IS NOT NULL AND reservation_id <> ''
            GROUP BY reservation_id
            HAVING COUNT(*) > 1
        ) THEN
            RAISE EXCEPTION 'Migration 006 aborted: provider_attempts table contains duplicate reservation_id records';
        END IF;
    END IF;
END $$;

-- 2. Durable provider attempts table for crash-safe execution and billing
CREATE TABLE IF NOT EXISTS provider_attempts (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(128) NOT NULL,
    task_id VARCHAR(128) NOT NULL,
    provider VARCHAR(64) NOT NULL,
    model VARCHAR(128) NOT NULL,
    status VARCHAR(32) NOT NULL,
    reservation_id VARCHAR(64),
    provider_attempt_id VARCHAR(128),
    estimated_credits BIGINT NOT NULL DEFAULT 0,
    actual_credits BIGINT NOT NULL DEFAULT 0,
    settlement_tx_id VARCHAR(64),
    input_tokens BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    total_tokens BIGINT NOT NULL DEFAULT 0,
    cached_tokens BIGINT NOT NULL DEFAULT 0,
    usage_reconciled BOOLEAN NOT NULL DEFAULT FALSE,
    error_note TEXT,
    reconciliation_status VARCHAR(64),
    reconciliation_note TEXT,
    metadata JSONB,
    submitted_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    settled_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_provider_attempts_credits_non_negative CHECK (estimated_credits >= 0 AND actual_credits >= 0)
);

-- 3. Indexes for lookup, auditing, and status filtering
CREATE INDEX IF NOT EXISTS idx_provider_attempts_user_id ON provider_attempts(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_provider_attempts_task_id ON provider_attempts(task_id);
CREATE INDEX IF NOT EXISTS idx_provider_attempts_status ON provider_attempts(status);

-- 4. Unique partial index to ensure 1:1 reservation association
CREATE UNIQUE INDEX IF NOT EXISTS uq_provider_attempts_reservation_id
ON provider_attempts(reservation_id)
WHERE reservation_id IS NOT NULL AND reservation_id <> '';

COMMIT;
