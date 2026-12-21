-- Koda Pay 008 — Immutable Financial Ledger, Pass-Through Usage & Reversal Uniqueness
-- Migration: 008_financial_ledger_and_passthrough.sql

BEGIN;

-- 1. Wallet dispute freeze support and canonical unit default
ALTER TABLE wallets ADD COLUMN IF NOT EXISTS dispute_frozen BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE wallets ADD COLUMN IF NOT EXISTS dispute_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE wallets ALTER COLUMN currency SET DEFAULT 'MICRO_PAISE';

-- 2. Immutable append-only double-entry financial ledger
CREATE TABLE IF NOT EXISTS financial_ledger_entries (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(128) DEFAULT '',
    wallet_id VARCHAR(64) REFERENCES wallets(id) ON DELETE RESTRICT,
    payment_id VARCHAR(64) DEFAULT '',
    order_id VARCHAR(128) DEFAULT '',
    quote_id VARCHAR(64) DEFAULT '',
    attempt_id VARCHAR(64) DEFAULT '',
    event_type VARCHAR(64) NOT NULL,
    account_bucket VARCHAR(64) NOT NULL,
    amount BIGINT NOT NULL,
    unit VARCHAR(32) NOT NULL,
    currency VARCHAR(16) NOT NULL,
    reference_id VARCHAR(128) NOT NULL,
    idempotency_key VARCHAR(160) DEFAULT '',
    pricing_version VARCHAR(64) DEFAULT '',
    fx_snapshot_id VARCHAR(64) DEFAULT '',
    metadata JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fin_ledger_user_created ON financial_ledger_entries(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_fin_ledger_event_type ON financial_ledger_entries(event_type);
CREATE INDEX IF NOT EXISTS idx_fin_ledger_ref_id ON financial_ledger_entries(reference_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_fin_ledger_idempotency_key
ON financial_ledger_entries(idempotency_key)
WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';

-- 3. Additional wallet transaction idempotency constraints for goodwill, reversals, and refunds
CREATE UNIQUE INDEX IF NOT EXISTS uq_wallet_transactions_goodwill_ref
ON wallet_transactions(reference_id)
WHERE transaction_type = 'GOODWILL_CREDIT' AND reference_id IS NOT NULL AND reference_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_wallet_transactions_reversal_ref
ON wallet_transactions(reference_id)
WHERE transaction_type = 'REVERSAL' AND reference_id IS NOT NULL AND reference_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_wallet_transactions_refund_ref
ON wallet_transactions(reference_id)
WHERE transaction_type = 'REFUND' AND reference_id IS NOT NULL AND reference_id <> '';

-- 4. Pass-through AI usage audit columns (preserves historical rows; enforces zero markup on pass-through columns)
ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS provider_cost_nano_usd BIGINT NOT NULL DEFAULT 0;
ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS usage_cost_micro_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS koda_markup_micro_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS fx_snapshot_id VARCHAR(64) REFERENCES fx_snapshots(id) ON DELETE RESTRICT;
ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS usage_estimated BOOLEAN NOT NULL DEFAULT FALSE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_ai_usage_zero_markup_and_non_negative') THEN
        ALTER TABLE ai_usage ADD CONSTRAINT chk_ai_usage_zero_markup_and_non_negative CHECK (
            provider_cost_nano_usd >= 0 AND usage_cost_micro_paise >= 0 AND koda_markup_micro_paise = 0
        );
    END IF;
END $$;

-- 5. Align future model_pricing defaults with 0% pass-through policy (existing rows untouched)
ALTER TABLE model_pricing ALTER COLUMN markup_percent SET DEFAULT 0;

COMMIT;
