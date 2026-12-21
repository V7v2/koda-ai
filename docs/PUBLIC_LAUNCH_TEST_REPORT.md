# Koda Public Launch Test Report

**Date:** 2026-12-21  
**Go Version:** `go1.27.0 windows/amd64`  
**Node Version:** `v24.16.0`  
**Commands:** `go test ./...` & `go build ./cmd/koda`

---

## 1. Summary Table

| Check / Package | Status | Duration | Notes |
| --- | --- | --- | --- |
| `go build ./cmd/koda` | **VERIFIED** | < 10s | Compiled cleanly (`BUILD_EXIT=0`). |
| `internal/agent` | **VERIFIED** | cached (4.79s) | Consensus / Koda Council, planner, math, runtime tests passed. |
| `internal/auth` | **VERIFIED** | cached (4.55s) | Native auth, Google OAuth, federation, email resend tests passed. |
| `internal/billing` | **VERIFIED** | cached (1.19s) | Financial core, wallet, fee engine, attempt tracker tests passed. |
| `internal/config` | **VERIFIED** | cached (0.79s) | Config validation and staging config tests passed. |
| `internal/engine` | **VERIFIED** | cached (7.60s) | Engine, KIO, reservation recovery tests passed. |
| `internal/mcp` | **VERIFIED** | cached (3.41s) | MCP server tests passed. |
| `internal/payment` | **VERIFIED** | cached (1.11s) | Payment gateway & flow tests passed. |
| `internal/provider` | **VERIFIED** | cached (1.87s) | Provider adapter & registry unit tests passed. |
| `internal/security` | **VERIFIED** | cached (0.59s) | Security guard & secret redaction tests passed. |
| `internal/server` | **VERIFIED** | 35.996s | All server tests passed after fixing `ollama` exclusion (`TEST_EXIT=0`). |
| `internal/store` | **VERIFIED** | cached (0.85s) | Persistent store & locking tests passed. |
| Live OpenAI API call | **UNVERIFIED** | — | No `OPENAI_API_KEY` present in local environment. |
| Live Anthropic API call | **UNVERIFIED** | — | No `ANTHROPIC_API_KEY` present in local environment. |
| Live Google Gemini API call | **UNVERIFIED** | — | No `GEMINI_API_KEY` present in local environment. |
| Live PostgreSQL integration | **UNVERIFIED** | — | No `DATABASE_URL` configured in local environment. |
| Public GitHub repo (`koda-ai`) | **IMPLEMENTED (script ready)** | — | `scripts/extract_public_repo.ps1` copies only `cmd/`, `internal/`, `migrations/`, `web/`, `api/`, manifests, and launch docs. |
| Vercel + Go Backend Deployment | **BLOCKED (credentials required)** | — | `vercel.json`, `Dockerfile`, and `railway.json` are ready; live deployment requires founder accounts and env secrets. |

---

## 2. Original Failures, Root Causes & Exact Fixes

Both original failures in `internal/server` shared the **same root cause**: local-only `ollama` reports `AuthConfigured: true` (no API key required), and the cloud-provider detection helpers in `internal/server/engine_handlers.go` excluded `sandbox` and `koda-sandbox` but did **not** exclude `ollama`.

1. **`TestEngineAPI_EndToEndWorkflow`** (`internal/server/engine_integration_test.go:152`)
   - **Original failure:** `POST /api/chat expected 200, got 503: {"code":"NO_ENABLED_MODELS",...}`
   - **Root cause:** `hasAnyConfiguredCloudProvider()` returned `true` solely because `ollama` had `AuthConfigured: true`, bypassing the diagnostic autonomous path and hitting `NO_ENABLED_MODELS`.
   - **Fix:** Added `canon != "ollama"` to `hasAnyConfiguredCloudProvider()` at `internal/server/engine_handlers.go:353`.

2. **`TestFreshWorkspace_DefaultsToCloudModelNotSandbox`** (`internal/server/honest_chat_test.go:72`)
   - **Original failure:** `expected new conversation default provider to be 'gemini', got "ollama"`
   - **Root cause:** `firstConfiguredProvider()` returned `"ollama"` when no cloud API keys were configured instead of returning `""` (which falls back to `"gemini"` in `handleCreateConversation`).
   - **Fix:** Added `canon != "ollama"` to `firstConfiguredProvider()` at `internal/server/engine_handlers.go:438`.

Explicit user configuration and full Ollama support are preserved; only the *default cloud provider* detection excludes `ollama`.

---

## 3. Council & Provider Flow Verification

- **Request flow:** Frontend (`web/dist`) → Go HTTP handlers (`internal/server/`) → `provider.Registry` (`internal/provider/registry.go`) → provider adapter (`openai`, `anthropic`, `gemini`, etc.) with `resolveExecutionAdapter` precedence (user's decrypted key → server `.env` key → user's AiRouter key → server AiRouter key).
- **Koda Council:** `internal/agent/consensus.go` and `/api/v1/debate/targets` + `/api/v1/debate/stream` pass unit tests. Live multi-provider calls remain **UNVERIFIED** without API keys.
- **Deployment architecture:**
  - **Frontend:** Vercel (`vercel.json` serves `web/dist` with API rewrites and security headers).
  - **Backend:** Railway / Cloud Run via multi-stage Alpine `Dockerfile` (`railway.json` runs `preDeployCommand: ["/app/koda -migrate"]`, starts `/app/koda`, healthcheck `/healthz`).
  - **Database:** Managed PostgreSQL via `DATABASE_URL` (migrations `001`–`010` embedded).
