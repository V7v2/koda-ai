# Koda Production Readiness

**Status:** **GO WITH LIMITATIONS** (soft public prototype launch)  
**Production URL:** https://koda-ai-production.up.railway.app  
**Repository:** https://github.com/V7v2/koda-ai  
**Deployed Commit:** `b766027` (deployment `41eb8690-d602-4c7e-8cb1-5509b14c2bc9`, **`SUCCESS`**)

## Verified Baseline
- **Health & Performance:** `GET /healthz` → `200` (`316ms`), `GET /readyz` → `200` (`2086ms`), `GET /api/v1/health` → `200` (`320ms`).
- **Auth & Security:** Argon2id password hashing, `401` on all unauthenticated protected endpoints, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, non-root container (`koda:koda`), `0` `.env` files in repo.
- **Database:** Neon PostgreSQL (`neondb`, `aws-ap-southeast-1`, `10` migrations applied).
- **Responsive QA:** `/settings` **4/4 PASS**; `/app` **2/4 PASS** (`768x1024`, `1440x900`).

## Limitations & External Blockers
- **P2 hardening backlog:** Add `Strict-Transport-Security` and `Content-Security-Policy` headers.
- **P3 UX polish:** Compact mobile `/app` (`360x800`, `390x844`) `.topbar__actions` clipping.
- **External credentials:** Google OAuth (`GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL`), Resend email (`RESEND_API_KEY`), and user-owned AI provider API keys (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`).
