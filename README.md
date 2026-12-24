# Koda — Your AI providers. One intelligence workspace.

[![License: MIT](https://img.shields.io/badge/License-MIT-white.svg)](LICENSE)
[![Live Prototype](https://img.shields.io/badge/Live-koda--ai--production.up.railway.app-10b981)](https://koda-ai-production.up.railway.app)

Koda is an open-source, self-hostable, bring-your-own-key (**BYOK**) AI workspace built as a single Go binary with an embedded web frontend and PostgreSQL persistence.

Instead of switching between separate browser tabs and vendor silos, bring your own API keys for **OpenAI**, **Anthropic**, **Google Gemini** (and compatible providers) into one minimal workspace.

---

## Core Features

- **Bring Your Own Keys (BYOK):** Connect your own API keys server-side under **Settings → AiRouter & API Keys**. Usage is billed directly by your AI provider (separate from Koda).
- **Multi-Provider Support:** OpenAI, Anthropic, Google Gemini, DeepSeek, Grok, Mistral, Meta, Perplexity, AiRouter, Ollama, and an explicitly labeled offline Koda Sandbox diagnostic adapter.
- **Koda Council:** Run prompts across multiple connected models and compare responses (live multi-model calls require user-owned API keys).
- **Projects & Persistent Conversations:** Organize threads with owner-isolated access control (`403 Forbidden` cross-account enforcement verified in production).
- **Authentication & Security:** Native email/password auth (Argon2id), **Google OAuth (`PKCE S256`)**, HSTS, CSP, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Referrer-Policy: strict-origin-when-cross-origin`.
- **Single-Binary Architecture:** Multi-stage Alpine Docker container running as non-root `koda:koda` (UID `10001`).

---

## Quick Start (Local)

```bash
git clone https://github.com/V7v2/koda-ai.git
cd koda-ai
cp .env.example .env
# Add only the variables you need; never commit .env

go test ./...
go build -o koda ./cmd/koda
./koda
```

Open `http://localhost:8080`.

### Optional PostgreSQL Migrations

```bash
export DATABASE_URL="postgres://..."
./koda -migrate
```

---

## Self-Hosting (Docker / Railway / Cloud Run)

Koda ships with a ready-to-deploy `Dockerfile` and `railway.json`:
- **Pre-deploy migration:** `/app/koda -migrate`
- **Start command:** `/app/koda`
- **Health check:** `GET /healthz`
- **Required production env vars:** `ENV=production`, `KODA_HOST=0.0.0.0`, `ALLOWED_HOSTS=<your-domain>`, `KODA_SESSION_SECRET` (≥ 32 random chars), `DATABASE_URL`, `KODA_AUTO_MIGRATE=false`, `KODA_REQUIRE_POSTGRES=true`.

---

## Verification & Known Limitations

- **Verified live:** Landing (`/`), Login (`/login`), Google OAuth (`PKCE S256`), Native email/password auth, Workspace (`/app`), Settings (`/settings`), Neon PostgreSQL (`10` migrations), HSTS & CSP headers, cross-account project/conversation isolation (`SEC-00` closed).
- **BYOK required:** No free shared AI credits are bundled; connect your own API key in **Settings → AiRouter & API Keys**. Live provider API calls are untested in CI (see [`docs/REAL_PROVIDER_SMOKE_TEST.md`](docs/REAL_PROVIDER_SMOKE_TEST.md)).
- **Compact mobile `/app` (`360px`/`390px`):** Minor topbar clipping polish tracked as P3. Desktop, tablet, and all 4 `/settings` viewports pass cleanly.
- **Email delivery (optional):** Verification/reset emails require `RESEND_API_KEY`.

---

## Documentation

- [Release Notes (v0.1.0)](docs/RELEASE_NOTES_v0.1.0.md)
- [First 10 Testers Tracker](docs/FIRST_10_TESTERS.md)
- [Real-Provider Smoke Test](docs/REAL_PROVIDER_SMOKE_TEST.md)
- [Production QA Report](docs/PRODUCTION_QA_REPORT.md)
- [Security Audit](docs/SECURITY_AUDIT.md)
- [Security Response Plan](docs/SECURITY_RESPONSE_PLAN.md)
- [Contributing](CONTRIBUTING.md) · [Security Policy](SECURITY.md)

## License

[MIT License](LICENSE)
