# Koda Security Response & Recovery Plan

## 1. Incident Response
1. **Contain:** Revoke compromised credentials (`KODA_SESSION_SECRET`, `DATABASE_URL`, or provider API keys) in Railway Variables and Neon Console immediately.
2. **Rotate:** Generate a fresh 32-byte `KODA_SESSION_SECRET` locally and pipe via `railway variable set --stdin` (forces all active sessions to invalidate).
3. **Investigate:** Inspect `railway logs` (never print secret values) and Neon PostgreSQL connection/audit logs.
4. **Remediate & Verify:** Patch, add regression test, run `go test ./...` and `go build ./cmd/koda`, push to `main`, deploy via `railway up`, and verify `/healthz` and affected endpoints.

## 2. Backup & Rollback Procedure
- **Database backups:** Use Neon's branching / point-in-time restore on project `aged-poetry-72159029` (`neondb`). Never run destructive tests against `production`.
- **Deployment rollback:** In Railway → `koda-ai` → **Deployments**, click **Rollback** on the previous `SUCCESS` deployment ID.
- **Pre-deployment checklist:**
  1. `go test ./...` passes
  2. `go build ./cmd/koda` passes
  3. `node --check` passes on modified JS files
  4. `migrations/*.sql` use LF (`\n`) line endings
  5. No `.env` files or secrets in `git status` / `git diff`
