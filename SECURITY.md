# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in Koda, please do **not** open a public issue.

Instead, report it privately via GitHub Security Advisories on this repository with:
- A clear description of the issue and its impact.
- Steps to reproduce.
- Affected files or endpoints, if known.

## Security Practices

- Provider API keys are handled strictly server-side and must never be exposed to client-side JavaScript or committed to Git.
- Never commit `.env` files or database credentials.
- Use `KODA_SESSION_SECRET` (>= 32 characters) and explicit `ALLOWED_HOSTS` in production.
