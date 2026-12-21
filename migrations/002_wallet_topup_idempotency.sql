-- Koda Genesis 001.2 — Wallet Top-Up Idempotency
-- Migration: 002_wallet_topup_idempotency.sql

BEGIN;

-- Enforce global uniqueness of reference_id for TOPUP transactions
CREATE UNIQUE INDEX IF NOT EXISTS uq_wallet_transactions_topup_ref
ON wallet_transactions(reference_id)
WHERE transaction_type = 'TOPUP' AND reference_id IS NOT NULL AND reference_id != '';

COMMIT;
