# Koda Production QA Report

**Date:** 2026-12-23  
**Production URL:** https://koda-ai-production.up.railway.app  
**Public Repository:** https://github.com/V7v2/koda-ai  
**Final Commit:** `b7660277fbbcd2efd68d9793a3070ada52922619` (`b766027`)  
**Railway Deployment:** `41eb8690-d602-4c7e-8cb1-5509b14c2bc9` (**`SUCCESS`**)  
**QA Account (email only):** `qa-mobile-1798030426300@example.com`  
**Database:** Neon PostgreSQL (`neondb`, `aws-ap-southeast-1`, branch `production`, 10 migrations applied)

---

## 1. Launch Status

**READY WITH LIMITATIONS** — Production is live, healthy (`GET /healthz` → `200 OK`), database-backed, auth-verified, and passes **6/8** authenticated route/viewport checks with **0 JS console errors** across `/`, `/login`, `/app`, and `/settings`.

---

## 2. Final Measured Responsive QA Matrix (`41eb8690` / `b766027`)

| Viewport | Page | `htmlWidth` | `bodyWidth` | `horizScrollDelta` | Console Errors | HTTP ≥ 400 | Status | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `360x800` | `/app` | `360` | `360` | `0` | `0` | `1` (`401` `/api/v1/user/api-keys`) | **FAIL** | `.topbar__actions` (`w=408.5`, `right=418.5`) clips `Log Out` (`right=407.71`) and `Send` (`right=367.83`). |
| `390x844` | `/app` | `390` | `390` | `0` | `0` | `1` (`401` `/api/v1/user/api-keys`) | **FAIL** | `.topbar__actions` (`w=408.5`, `right=418.5`) clips `Log Out` (`x=346..407.71`). |
| `768x1024` | `/app` | `768` | `768` | `0` | `0` | `1` (`401` `/api/v1/user/api-keys`) | **PASS** | Zero overflow, zero clipped controls. |
| `1440x900` | `/app` | `1440` | `1440` | `0` | `0` | `1` (`401` `/api/v1/user/api-keys`) | **PASS** | Zero overflow, zero clipped controls. |
| `360x800` | `/settings` | `350` | `350` | `0` | `0` | `0` | **PASS** | Fixed by `b766027` (`search_input` `w=185.26`, `Log Out` `right=274.64`, `Done` `right=334`). |
| `390x844` | `/settings` | `380` | `380` | `0` | `0` | `0` | **PASS** | Fixed by `b766027` (`search_input` `w=199.26`, `Log Out` `right=296.64`, `Done` `right=364`). |
| `768x1024` | `/settings` | `758` | `758` | `0` | `0` | `0` | **PASS** | Zero overflow, zero clipped controls. |
| `1440x900` | `/settings` | `1440` | `1440` | `0` | `0` | `0` | **PASS** | Zero overflow, zero clipped controls. |

---

## 3. Functionality Audit

- **VERIFIED:**
  - Landing page (`/`), login (`/login`), workspace (`/app`), settings (`/settings`), health (`/healthz`, `/readyz`).
  - Neon PostgreSQL persistence (`10` migrations applied cleanly).
  - Native email/password registration, login, duplicate rejection, invalid rejection, logout, redirect to `/login?return_to=/app`, and session persistence across reload.
  - `/settings`, `/settings/usage`, and `/settings/ai` render cleanly with AiRouter and 5 direct provider API-key controls.
  - Zero JS console errors across all routes.
- **PARTIAL:**
  - Compact mobile `/app` (`360x800`, `390x844`): `.topbar__actions` child element forces `408.5px` width on narrow phones.
  - Initial `GET /api/v1/user/api-keys` logs a `401` during `/app` bootstrap before auth state settles.
- **BLOCKED (external credentials only):**
  - Google OAuth Sign-In (`GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL`).
  - Email verification / password reset delivery (`RESEND_API_KEY`).
  - Live OpenAI / Anthropic / Gemini inference & live Koda Council runs (require user-owned API keys).
- **MOCKED:**
  - Local Sandbox adapter (explicitly labeled as offline diagnostic sandbox).
