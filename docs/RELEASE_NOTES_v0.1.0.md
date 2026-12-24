# Koda v0.1.0 — Public Prototype Release

**"Your AI providers. One intelligence workspace."**

- **Live App:** https://koda-ai-production.up.railway.app
- **Repository:** https://github.com/V7v2/koda-ai
- **License:** MIT

## Highlights
- **Bring Your Own Keys (BYOK):** Connect your own OpenAI, Anthropic, Google Gemini, DeepSeek, Grok, Mistral, Meta, Perplexity, or AiRouter API key in **Settings → AiRouter & API Keys**. Usage is billed directly by your provider.
- **Authentication & Security:** Native email/password auth (Argon2id) + **Google OAuth (`PKCE S256`)**, owner-isolated projects & conversations (`SEC-00` closed & verified live), HSTS, CSP, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`.
- **Single Go Binary + Embedded Web UI:** Multi-stage Alpine Docker image running as non-root `koda:koda` (UID `10001`), backed by Neon PostgreSQL (`10` embedded migrations).

## Verification Summary
- **VERIFIED:** Live production health (`/healthz`, `/readyz`, `/api/v1/health` → `200 OK`), HSTS & CSP headers, native & Google OAuth auth flows, cross-account project/conversation isolation (`403` cross-account, `200` owner), `/settings` across all 4 viewports (`360x800`, `390x844`, `768x1024`, `1440x900`), `/app` on tablet & desktop (`768x1024`, `1440x900`), and all `internal/provider`, `internal/auth`, and `internal/security` unit tests.
- **UNTESTED / EXTERNAL PREREQUISITE:** Live AI provider inference (requires each tester's own API key — see `docs/REAL_PROVIDER_SMOKE_TEST.md`).
- **MOCKED:** Local Sandbox adapter (explicitly labeled offline diagnostic).

## Known Limitations
- Compact mobile `/app` (`360x800`, `390x844`) topbar polish tracked as P3.
- Optional email verification / password reset delivery requires `RESEND_API_KEY`.
- Recommended owner housekeeping: rotate `GOOGLE_CLIENT_SECRET` in Google Cloud Console (if previously shared in chat).
