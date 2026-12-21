# Koda Public Launch Audit

**Date:** 2026-12-21  
**Workspace:** `public_prototype_launch` worktree (`kodadev.in/koda`)  
**Scope:** Canonical Go backend, embedded web frontend, PostgreSQL migrations, deployment configuration, and public repository extraction plan.

---

## 1. Architecture Overview

Koda already has a clean, self-contained Go backend (`kodadev.in/koda`, Go 1.24 module with minimal dependencies: `github.com/lib/pq` and `golang.org/x/crypto`) and a static web frontend embedded via `web/embed.go` (`web/dist`).

| Component | Canonical Location | Status | Notes |
| --- | --- | --- | --- |
| Go HTTP Server / Daemon | `cmd/koda/main.go`, `internal/server/` | IMPLEMENTED | Supports `-migrate`, `-mcp`, `-host`, `-port`, `-data-dir`, `-allowed-hosts`, `-operator-token`. Clean graceful shutdown and `KODA_SIDECAR_PORT` emission. |
| Provider Registry & Adapters | `internal/provider/` | IMPLEMENTED | OpenAI (`chatgpt`/`openai`), Anthropic (`claude`/`anthropic`), Gemini, Perplexity, Grok, DeepSeek, Mistral, Meta, AiRouter, Ollama, Sandbox. Uses streaming HTTP client with context cancellation. |
| User API Key Management | `internal/server/server.go` (`/api/v1/user/api-keys`) | IMPLEMENTED | List, upsert, delete, and validate user-supplied API keys server-side. |
| Conversations & Streaming | `internal/server/server.go` (`/api/v1/conversations`) | IMPLEMENTED | Full CRUD + SSE streaming (`POST /api/v1/conversations/{id}/messages/stream`). |
| Koda Council (Parallel / Debate) | `internal/agent/consensus.go`, `internal/server/server.go` | IMPLEMENTED | `GET /api/v1/debate/targets` and `POST /api/v1/debate/stream`. |
| Projects & Shared Context | `internal/server/server.go` (`/api/v1/projects`) | IMPLEMENTED | CRUD, context items, pin/unpin, context preview, tasks, search, and export. |
| Auth (Native + Google OIDC) | `internal/auth/`, `internal/server/auth_native_handlers.go` | IMPLEMENTED | Register, login, email verification, password reset, revoke-all sessions, Google OAuth2 login/callback/logout/status. |
| PostgreSQL Persistence | `migrations/001`–`010`, `internal/billing/`, `internal/auth/native_postgres.go` | IMPLEMENTED | 10 numbered SQL migrations embedded via `migrations/embed.go`. Local file store (`internal/store/`) also supported for single-node/dev mode. |
| Web Frontend | `web/dist/`, `web/embed.go` | IMPLEMENTED | Static HTML/CSS/JS bundle (`index.html`, `app.html`, `login.html`, `settings.html`, `docs.html`, etc.). |
| Deployment Configs | `Dockerfile`, `railway.json`, `vercel.json` | IMPLEMENTED | Multi-stage Alpine Go Dockerfile for Railway/Cloud Run; `vercel.json` for `web/dist` static hosting and API rewrites. |
| Existing Go Tests | `internal/**/*_test.go` | UNVERIFIED (running) | Comprehensive unit and integration tests across `agent`, `auth`, `billing`, `config`, `engine`, `mcp`, `payment`, `provider`, `security`, `server`, `store`. |

---

## 2. Reusable Components

All core Koda V1 components are already built and should be reused without creating a competing runtime:
- `cmd/koda/` — canonical server entrypoint.
- `internal/` — complete backend packages (`agent`, `auth`, `billing`, `config`, `domain`, `engine`, `mcp`, `payment`, `provider`, `security`, `store`, `server`).
- `migrations/` — PostgreSQL schema migrations (`001_wallet_and_billing.sql` through `010_native_koda_accounts.sql`).
- `web/dist/` and `web/embed.go` — embedded web frontend.
- `Dockerfile`, `railway.json`, `vercel.json`, `.env.example` — deployment manifests.

---

## 3. Excluded Private / Non-Essential Workspace Artifacts

The following items in the development workspace MUST NOT be included in the public `koda-ai` repository:
- Private HQ tooling: `Koda HQ/`, `KodaHQ-App/`, `KodaHQ-Blender/`, `KodaHQ-Desktop/`, `launch_koda_hq.*`, `run_jarvis.bat`
- Automation / bridge scripts: `inspect_appubot.py`, `call_bridge.py`, `scratch_*.py`, `test_ws.*`
- Media / video / audio renders & assets: `*.mp4`, `*.wav`, `*.blend`, `*.png` (lineups/crops/frames), `card_crops/`, `detailed_crops/`, `detailed_events/`, `full_fps_frames/`, `video_analysis_frames/`, `video_crops/`, `sfx_library/`, `remotion/`, `motion-design/`, `software_ad/`, `interior design/`
- Internal phase evidence reports: `KODA_PHASE_*_EVIDENCE/`, `KODA_PHASE_*.md`, `LOCALVANGUARD_*.md`, `MISSION_*.md`, `PHASE4_*.md`
- Local/internal skills and caches: `.agents/`, `agent-skills-pack/`, `scratch/`, `out/`, `references/`

---

## 4. Critical Blockers & Security Findings

1. **No Live Provider API Keys in Local Environment:** Live end-to-end provider verification (OpenAI, Anthropic, Gemini) requires real API keys to be configured server-side at runtime. Unit tests verify adapter behavior without claiming live calls succeeded.
2. **Public Repository Not Yet Extracted:** The workspace contains gigabytes of private media, Blender scenes, and internal tooling alongside the clean Go codebase. Extracting a clean `koda-ai` repository is required before publishing.
3. **Production Deployment Credentials Required:** Vercel (frontend), Railway/Cloud Run (Go backend), and managed PostgreSQL (e.g., Neon/Supabase/Railway) require founder-owned accounts and environment variables (`DATABASE_URL`, `KODA_SESSION_SECRET`, `ALLOWED_HOSTS`, provider keys).
4. **Secret Hygiene:** `.env` files must never be committed. `security.RedactSecrets` is already used in `cmd/koda/main.go` error logging.

---

## 5. Minimal Implementation Plan

1. **Verify Backend:** Run `go test ./...` and `go build ./cmd/koda` to confirm the canonical Go backend compiles and passes tests.
2. **Write Test Report:** Document exact test results with `VERIFIED` / `IMPLEMENTED` / `UNVERIFIED` / `MOCKED` / `BLOCKED` labels in `docs/PUBLIC_LAUNCH_TEST_REPORT.md`.
3. **Write Launch Plan:** Create `docs/LAUNCH_PLAN.md` with positioning, target audience, announcement drafts, and acquisition strategy.
4. **Prepare Clean Public Repo Extraction Script:** Ensure a reproducible extraction script/manifest exists so only public-safe files (`cmd/`, `internal/`, `migrations/`, `web/`, `Dockerfile`, `railway.json`, `vercel.json`, `go.mod`, `go.sum`, `.env.example`, docs) are copied into `koda-ai` without touching the private canonical repository.
