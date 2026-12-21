-- Koda Pay 007 — FX Snapshots, Versioned Fee Rules & Immutable Checkout Quotes
-- Migration: 007_fx_fee_quotes.sql

BEGIN;

-- 1. Exchange-rate snapshots (exact micro-paise per 1 USD, integer spread bps)
CREATE TABLE IF NOT EXISTS fx_snapshots (
    id VARCHAR(64) PRIMARY KEY,
    source_currency VARCHAR(16) NOT NULL DEFAULT 'USD',
    destination_currency VARCHAR(16) NOT NULL DEFAULT 'INR',
    base_rate_micro_paise_per_usd BIGINT NOT NULL,
    spread_bps BIGINT NOT NULL DEFAULT 0,
    effective_rate_micro_paise_usd BIGINT NOT NULL,
    rate_source VARCHAR(128) NOT NULL,
    is_live_quote BOOLEAN NOT NULL DEFAULT FALSE,
    rounding_method VARCHAR(64) NOT NULL DEFAULT 'CEIL_MICRO_PAISE',
    observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_fx_rate_positive CHECK (base_rate_micro_paise_per_usd > 0 AND effective_rate_micro_paise_usd > 0 AND spread_bps >= 0)
);

CREATE INDEX IF NOT EXISTS idx_fx_snapshots_observed_at ON fx_snapshots(observed_at DESC);

-- 2. Versioned fee schedules (integer bps and paise; zero hardcoded rates)
CREATE TABLE IF NOT EXISTS fee_rules (
    rule_version VARCHAR(64) PRIMARY KEY,
    provider VARCHAR(64) NOT NULL,
    payment_method VARCHAR(64) NOT NULL,
    pg_fee_bps BIGINT NOT NULL DEFAULT 0,
    pg_flat_paise BIGINT NOT NULL DEFAULT 0,
    tax_bps BIGINT NOT NULL DEFAULT 0,
    fx_surcharge_bps BIGINT NOT NULL DEFAULT 0,
    koda_service_fee_bps BIGINT NOT NULL DEFAULT 0,
    koda_service_fee_flat BIGINT NOT NULL DEFAULT 0,
    min_amount_paise BIGINT NOT NULL DEFAULT 100,
    max_amount_paise BIGINT NOT NULL DEFAULT 0,
    disclosed_label TEXT NOT NULL DEFAULT '',
    is_test_schedule BOOLEAN NOT NULL DEFAULT FALSE,
    verified_schedule BOOLEAN NOT NULL DEFAULT FALSE,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    effective_from TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_fee_rules_non_negative CHECK (
        pg_fee_bps >= 0 AND pg_flat_paise >= 0 AND tax_bps >= 0 AND
        fx_surcharge_bps >= 0 AND koda_service_fee_bps >= 0 AND koda_service_fee_flat >= 0 AND
        min_amount_paise >= 0 AND max_amount_paise >= 0
    )
);

CREATE INDEX IF NOT EXISTS idx_fee_rules_provider_method ON fee_rules(provider, payment_method, active);

-- 3. Immutable checkout quotes bound to user, fee rule version, FX snapshot, and expiry
CREATE TABLE IF NOT EXISTS checkout_quotes (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(128) NOT NULL,
    provider VARCHAR(64) NOT NULL,
    payment_method VARCHAR(64) NOT NULL DEFAULT '',
    fee_bearer_mode VARCHAR(32) NOT NULL,
    package_id VARCHAR(64) DEFAULT '',
    requested_amount_paise BIGINT NOT NULL,
    ai_allocation_paise BIGINT NOT NULL DEFAULT 0,
    ai_allocation_micro_paise BIGINT NOT NULL DEFAULT 0,
    pg_fee_paise BIGINT NOT NULL DEFAULT 0,
    pg_fee_tax_paise BIGINT NOT NULL DEFAULT 0,
    fx_conversion_cost_paise BIGINT NOT NULL DEFAULT 0,
    koda_service_fee_paise BIGINT NOT NULL DEFAULT 0,
    absorbed_fee_paise BIGINT NOT NULL DEFAULT 0,
    total_payable_paise BIGINT NOT NULL DEFAULT 0,
    currency VARCHAR(16) NOT NULL DEFAULT 'INR',
    fee_rule_version VARCHAR(64) DEFAULT '',
    fx_snapshot_id VARCHAR(64) REFERENCES fx_snapshots(id) ON DELETE RESTRICT,
    calculation_version VARCHAR(64) NOT NULL,
    disclosed_label TEXT DEFAULT '',
    is_test_schedule BOOLEAN NOT NULL DEFAULT FALSE,
    available BOOLEAN NOT NULL DEFAULT FALSE,
    unavailable_reason TEXT DEFAULT '',
    consumed_order_id VARCHAR(64) DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT chk_quotes_non_negative CHECK (
        requested_amount_paise > 0 AND ai_allocation_paise >= 0 AND
        ai_allocation_micro_paise >= 0 AND pg_fee_paise >= 0 AND pg_fee_tax_paise >= 0 AND
        fx_conversion_cost_paise >= 0 AND koda_service_fee_paise >= 0 AND
        absorbed_fee_paise >= 0 AND total_payable_paise >= 0
    )
);

CREATE INDEX IF NOT EXISTS idx_checkout_quotes_user_id ON checkout_quotes(user_id, created_at DESC);

-- 4. Extend payments table with itemized fee & snapshot audit columns
ALTER TABLE payments ADD COLUMN IF NOT EXISTS quote_id VARCHAR(64) REFERENCES checkout_quotes(id) ON DELETE RESTRICT;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS payment_method VARCHAR(64) DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS fee_bearer_mode VARCHAR(32) DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS ai_allocation_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS pg_fee_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS pg_tax_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS fx_cost_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS koda_service_fee_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS absorbed_fee_paise BIGINT NOT NULL DEFAULT 0;
ALTER TABLE payments ADD COLUMN IF NOT EXISTS fee_rule_version VARCHAR(64) DEFAULT '';
ALTER TABLE payments ADD COLUMN IF NOT EXISTS fx_snapshot_id VARCHAR(64) REFERENCES fx_snapshots(id) ON DELETE RESTRICT;

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_quote_id ON payments(quote_id) WHERE quote_id IS NOT NULL AND quote_id <> '';

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_payments_fee_breakdown_non_negative') THEN
        ALTER TABLE payments ADD CONSTRAINT chk_payments_fee_breakdown_non_negative CHECK (
            amount_minor >= 0 AND ai_allocation_paise >= 0 AND pg_fee_paise >= 0 AND
            pg_tax_paise >= 0 AND fx_cost_paise >= 0 AND koda_service_fee_paise >= 0 AND absorbed_fee_paise >= 0
        );
    END IF;
END $$;

COMMIT;
