-- Koda Genesis 001.3 — Payment Provider Order ID Uniqueness
-- Migration: 003_payments_provider_order_id_unique.sql

BEGIN;

DO $$
BEGIN
    -- 1. Check for NULL, empty, or whitespace-only provider_order_id
    -- Uses POSIX regex '^\s*$' to reject empty strings, spaces, tabs, newlines, CR, FF, and VT.
    IF EXISTS (
        SELECT 1 FROM payments
        WHERE provider_order_id IS NULL OR provider_order_id ~ '^\s*$'
    ) THEN
        RAISE EXCEPTION 'Migration 003 aborted: payments table contains NULL, empty, or whitespace-only provider_order_id records';
    END IF;

    -- 2. Check for duplicate provider_order_id records
    IF EXISTS (
        SELECT provider_order_id
        FROM payments
        GROUP BY provider_order_id
        HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION 'Migration 003 aborted: payments table contains duplicate provider_order_id records';
    END IF;

    -- 3. Add check constraint to guarantee provider_order_id cannot be whitespace-only or empty
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_payments_provider_order_id_non_empty'
    ) THEN
        ALTER TABLE payments ADD CONSTRAINT chk_payments_provider_order_id_non_empty CHECK (provider_order_id !~ '^\s*$');
    END IF;
END $$;

-- 4. Replace non-unique index with a strict unique index
DROP INDEX IF EXISTS idx_payments_order_id;
CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_provider_order_id ON payments(provider_order_id);

COMMIT;
