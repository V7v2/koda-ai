-- Koda Genesis 001.5 — Wallet Reservation Reference Uniqueness
-- Migration: 005_wallet_reservation_reference_unique.sql

BEGIN;

DO $$
BEGIN
    -- 1. Check for existing duplicate reservation references
    IF EXISTS (
        SELECT reference_id
        FROM wallet_transactions
        WHERE transaction_type = 'RESERVE'
          AND reference_id IS NOT NULL
          AND reference_id <> ''
        GROUP BY reference_id
        HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION 'Migration 005 aborted: wallet_transactions table contains duplicate reference_id records for RESERVE transactions';
    END IF;
END $$;

-- 2. Enforce global uniqueness of reference_id for RESERVE transactions
CREATE UNIQUE INDEX IF NOT EXISTS uq_wallet_transactions_reserve_ref
ON wallet_transactions(reference_id)
WHERE transaction_type = 'RESERVE' AND reference_id IS NOT NULL AND reference_id <> '';

COMMIT;
