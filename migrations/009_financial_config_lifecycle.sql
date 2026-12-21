-- Koda Pay 009 — FX Snapshot Lifecycle & Fee Rule Validity Bounds
-- Migration: 009_financial_config_lifecycle.sql

BEGIN;

-- 1. FX snapshot lifecycle columns: version, effective window, active state, and env-override separation
ALTER TABLE fx_snapshots ADD COLUMN IF NOT EXISTS snapshot_version VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE fx_snapshots ADD COLUMN IF NOT EXISTS effective_at TIMESTAMPTZ NOT NULL DEFAULT NOW();
ALTER TABLE fx_snapshots ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;
ALTER TABLE fx_snapshots ADD COLUMN IF NOT EXISTS active BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE fx_snapshots ADD COLUMN IF NOT EXISTS is_env_override BOOLEAN NOT NULL DEFAULT FALSE;

-- Preserve historical observation timestamps as initial effective_at for pre-009 rows
UPDATE fx_snapshots
SET effective_at = observed_at,
    snapshot_version = CASE
        WHEN snapshot_version = '' THEN id
        ELSE snapshot_version
    END
WHERE snapshot_version = '';

CREATE INDEX IF NOT EXISTS idx_fx_snapshots_active_effective
ON fx_snapshots(active, is_env_override, effective_at DESC, observed_at DESC);

-- 2. Fee-rule validity window and integer basis-point upper bounds
ALTER TABLE fee_rules ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_fee_rules_bps_upper_bound') THEN
        ALTER TABLE fee_rules ADD CONSTRAINT chk_fee_rules_bps_upper_bound CHECK (
            pg_fee_bps <= 10000 AND tax_bps <= 10000 AND fx_surcharge_bps <= 10000 AND koda_service_fee_bps <= 10000
        );
    END IF;
END $$;

COMMIT;
