# Koda Security Audit

**Date:** 2026-12-23  
**Scope:** https://koda-ai-production.up.railway.app & https://github.com/V7v2/koda-ai (`b766027`, deployment `41eb8690`)  
**Methodology:** Authorized non-destructive security testing, unit test verification (`internal/security`, `internal/auth`), live HTTP header inspection, unauthenticated endpoint probing, and synthetic cross-account isolation testing.

---

## 1. Threat Model

- **Assets:** User accounts, Argon2id password hashes, session tokens, user-supplied BYO AI provider API keys, projects, conversations, and PostgreSQL state.
- **Trust Boundaries:** Public internet → Railway HTTPS reverse proxy → Go HTTP server (`ALLOWED_HOSTS` enforced) → Neon PostgreSQL (`sslmode=require`).
- **Key Threats:** Cross-account data exposure, session hijacking, credential leakage in logs/JS bundles, brute-force auth, missing security headers.

---

## 2. Verified Controls

| Control | Evidence | Status |
| --- | --- | --- |
| Password hashing | Argon2id (`TestPasswordHashingArgon2idAndValidation` PASS) | **VERIFIED** |
| Session & auth enforcement | Unauthenticated `/api/v1/user/api-keys`, `/api/v1/user/preferences`, `/api/v1/profile`, `/api/v1/accounts`, `/api/v1/wallet/summary` all return **`401 Unauthorized`** | **VERIFIED** |
| Duplicate registration & state validation | `TestNativeAuthRegisterDuplicateConcurrentAndLogin`, `TestGoogleOAuth_BeginAuthAndStateValidation`, `TestGoogleOAuth_StateExpiration` PASS | **VERIFIED** |
| Secret redaction | `security.RedactSecrets` used on DB/migration error paths; `0` `.env` files committed in `V7v2/koda-ai` | **VERIFIED** |
| Container hardening | Multi-stage Alpine runtime running as non-root `koda:koda` (UID `10001`) | **VERIFIED** |
| HTTP security headers | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin` verified live | **VERIFIED** |
| No wildcard CORS | `Access-Control-Allow-Origin` not set to `*` | **VERIFIED** |
| Cross-account conversation isolation | Tested live with two synthetic QA accounts (`task-447`): `CROSS_READ_CONV -> 403`, `CROSS_DEL_CONV -> 403` | **VERIFIED** |
| Cross-account project isolation | Tested live with two synthetic QA accounts (`task-447`): **`CROSS_DEL_PROJ -> 200` (BREACH)** — `handleCreateProject`, `handleUpdateProject`, and `handleDeleteProject` in `internal/server/server.go:1228-1306` do not bind or enforce `UserID` ownership | **FAILED (P0)** |

---

## 3. Severity-Ranked Vulnerability Register

| ID | Severity | Finding | Remediation |
| --- | --- | --- | --- |
| `SEC-00` | **P0** | Cross-account project modification/deletion: `handleDeleteProject` (`internal/server/server.go:1291`) and `handleUpdateProject` (`1257`) lack `UserID` ownership checks; live test confirmed Account B deleted Account A's project (`HTTP 200`). | Add `UserID` field to `domain.Project`, store `userID` on `handleCreateProject`, and enforce `existing.UserID == userID` (`403 Forbidden`) in `handleUpdateProject` and `handleDeleteProject` plus regression test. |
| `SEC-01` | **P2** | `Strict-Transport-Security` (HSTS) header not set on Go responses | Add `Strict-Transport-Security: max-age=31536000; includeSubDomains` when serving production HTTPS traffic. |
| `SEC-02` | **P2** | `Content-Security-Policy` (CSP) header not set on Go responses | Add a compatible CSP header allowing `'self'` scripts/styles/fonts and required API origins. |
| `SEC-03` | **P3** | `GET /api/v1/user/api-keys` logs a `401` during initial `/app` bootstrap before auth state settles | Defer protected fetches until `/api/v1/auth/status` confirms `authenticated: true`. |
| `SEC-04` | **P3** | Compact mobile `/app` (`360x800`, `390x844`) topbar clips `Log Out` | Refactor `.topbar__actions` child flex sizing on narrow phones. |

**Unresolved P0 vulnerability (`SEC-00`) blocks public multi-user launch until fixed and re-verified.**
