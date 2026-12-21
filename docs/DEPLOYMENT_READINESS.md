# Koda Public Deployment Readiness

**Repository:** https://github.com/V7v2/koda-ai  
**Commit:** `4bc91024efe7d1a74fe134595adb11dcc02ebb1f`  
**Date:** 2026-12-21

---

## 1. Verified Architecture

Koda ships as a **single self-contained Go binary** (`cmd/koda/main.go`) that embeds the entire static web frontend (`web/dist` via `web/embed.go`) and serves both the UI and all `/api/*` REST/SSE routes.

- **`Dockerfile`**: Multi-stage build (`golang:1.24-alpine` → `alpine:3.20`), static Linux binary `/app/koda`, unprivileged `koda` user (UID `10001`), exposes `8080`, healthcheck on `/healthz`.
- **`railway.json`**: Docker builder, `preDeployCommand: ["/app/koda -migrate"]`, `startCommand: "/app/koda"`, healthcheck `/healthz` (timeout 100s), `ON_FAILURE` restart policy.
- **`vercel.json`**: Static hosting for `web/dist` with security headers and API rewrites. **Vercel cannot run the persistent Go server or SSE streams as a long-running daemon.**
- **`migrations/`**: 10 embedded PostgreSQL migrations (`001_wallet_and_billing.sql` through `010_native_koda_accounts.sql`), applied safely via `/app/koda -migrate`.

---

## 2. Recommended Smallest Viable Architecture

**Option A — Recommended (Simplest, 1 app service + 1 DB):**
- **App (Backend + Embedded Frontend):** **Railway** (or **Google Cloud Run**) using the existing `Dockerfile` and `railway.json`.
  - No separate Vercel project required because `/app/koda` already serves `web/dist` directly on the same origin (eliminates cross-origin CORS and cookie issues).
- **Database:** Managed PostgreSQL (**Neon** free tier, **Supabase** free tier, or **Railway Postgres**).

**Option B — Split Hosting (Optional):**
- **Frontend:** Vercel (`web/dist` via `vercel.json`).
- **Backend:** Railway / Cloud Run (`Dockerfile`).
- **Database:** Managed PostgreSQL.
- Adds cross-origin `ALLOWED_HOSTS`, CORS, and cookie domain configuration complexity.

---

## 3. Free vs Paid Limitations

| Service | Free Tier / Trial Notes | Limitations |
| --- | --- | --- |
| **Railway** | Free trial credits; hobby plan is paid afterward | Not permanently free for always-on containers. |
| **Google Cloud Run** | Generous free tier (requests/CPU/memory/month) | Scales to zero (cold starts); requires billing account attached. |
| **Neon / Supabase Postgres** | Free tier available | Storage limits; auto-pause on inactivity on free tier. |
| **Vercel (Option B only)** | Free Hobby tier for static `web/dist` | Cannot host the persistent Go daemon. |

---

## 4. Required External Accounts & Environment Variables

Set these in the hosting provider's secrets manager (never commit `.env`):

- `ENV=production`
- `PORT=8080` (or platform-injected)
- `ALLOWED_HOSTS=<your-production-domain>` (explicit host, never `*`)
- `KODA_SESSION_SECRET=<random >= 32 chars>`
- `DATABASE_URL=<postgres connection string>`
- `KODA_AUTO_MIGRATE=false` (run `/app/koda -migrate` as pre-deploy command)
- `KODA_REQUIRE_POSTGRES=true`
- **Optional server-side provider keys (BYO keys are entered by users in Settings):**
  - `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`
- **Optional Google OAuth:**
  - `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL=https://<domain>/auth/google/callback`

---

## 5. Production Readiness & Security Audit

- **No secrets in source or frontend bundles:** Verified (`0` `.env` files, `2` dummy/test-only hits in `*_test.go`).
- **Container hardening:** Non-root user (`koda:koda`, UID 10001), minimal Alpine runtime.
- **Health probes:** `/healthz` and `/readyz` implemented and wired in `Dockerfile` and `railway.json`.
- **Database migrations:** Explicit `-migrate` flag supports safe pre-deploy schema upgrades.
- **Secret redaction:** `security.RedactSecrets` used on DB/migration error paths.

---

## 6. Verification Status

| Area | Status | Notes |
| --- | --- | --- |
| Public GitHub push (`V7v2/koda-ai`) | **VERIFIED** | Commit `4bc91024efe7d1a74fe134595adb11dcc02ebb1f` on `origin/main`. |
| Independent `go build ./cmd/koda` | **VERIFIED** | Passed cleanly in `koda-ai`. |
| Independent `go test ./...` | **VERIFIED** | All packages passed (`internal/server` 42.993s). |
| GitHub browser visual check | **UNVERIFIED** | Not opened in browser from this session. |
| Live PostgreSQL migration run | **UNVERIFIED** | No `DATABASE_URL` configured locally. |
| Live OpenAI / Anthropic / Gemini chat | **UNVERIFIED** | No provider API keys configured locally. |
| Live Koda Council multi-model run | **UNVERIFIED** | Requires real provider API keys. |
| Production deployment | **BLOCKED** | Requires founder hosting account, PostgreSQL DB, and env secrets. |

---

## 7. Deployment Steps (When Founder Is Ready)

1. Provision a PostgreSQL database (Neon, Supabase, or Railway Postgres) and copy `DATABASE_URL`.
2. Create a service from `https://github.com/V7v2/koda-ai` on **Railway** (uses `railway.json` + `Dockerfile`) or **Google Cloud Run** (uses `Dockerfile`).
3. Set the environment variables from Section 4.
4. Confirm pre-deploy runs `/app/koda -migrate` and the service passes `GET /healthz`.
5. Open the deployed URL, register/login, connect a real provider API key in Settings, send a chat prompt, and test Koda Council.
