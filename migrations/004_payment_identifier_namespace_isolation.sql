-- Koda Genesis 001.4 — Payment Identifier Namespace Isolation
-- Migration: 004_payment_identifier_namespace_isolation.sql

BEGIN;

DO $$
BEGIN
    -- 1. Check existing internal payment IDs: all must begin with literal prefix 'pay_'
    IF EXISTS (
        SELECT 1 FROM payments
        WHERE LEFT(id, 4) <> 'pay_'
    ) THEN
        RAISE EXCEPTION 'Migration 004 aborted: payments table contains id records that do not begin with reserved prefix pay_';
    END IF;

    -- 2. Check existing provider order IDs: none may begin with literal prefix 'pay_'
    IF EXISTS (
        SELECT 1 FROM payments
        WHERE LEFT(provider_order_id, 4) = 'pay_'
    ) THEN
        RAISE EXCEPTION 'Migration 004 aborted: payments table contains provider_order_id records that begin with reserved prefix pay_';
    END IF;

    -- 3. Check for any cross-column collisions between id and provider_order_id
    IF EXISTS (
        SELECT 1 FROM payments p1
        JOIN payments p2 ON p1.id = p2.provider_order_id
    ) THEN
        RAISE EXCEPTION 'Migration 004 aborted: payments table contains cross-column collision between id and provider_order_id';
    END IF;

    -- 4. Add CHECK constraint enforcing internal ID prefix 'pay_'
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_payments_id_internal_prefix'
    ) THEN
        ALTER TABLE payments ADD CONSTRAINT chk_payments_id_internal_prefix CHECK (LEFT(id, 4) = 'pay_');
    END IF;

    -- 5. Add CHECK constraint forbidding provider_order_id from using reserved prefix 'pay_'
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_payments_provider_order_id_no_internal_prefix'
    ) THEN
        ALTER TABLE payments ADD CONSTRAINT chk_payments_provider_order_id_no_internal_prefix CHECK (LEFT(provider_order_id, 4) <> 'pay_');
    END IF;
END $$;

COMMIT;
