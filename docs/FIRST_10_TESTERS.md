# Koda — First 10 Testers Launch & Feedback Tracker

**Production URL:** https://koda-ai-production.up.railway.app  
**Repository:** https://github.com/V7v2/koda-ai (`ceb2237`, deployment `745cbfe6-e2fe-4436-a2a5-3585952f59b4`)

---

## 1. First-Time Developer Onboarding Guide

1. **Open Koda:** Visit https://koda-ai-production.up.railway.app and click **Sign In**.
2. **Create an account:** Sign in with **Google** or choose **Create account** with email & password.
3. **Connect your own API key (BYOK):** Open **Settings → AiRouter & API Keys** and paste your own API key for OpenAI, Anthropic, or Google Gemini.
   - *Billing note:* Koda is free and open-source. **You bring your own API keys**, and inference usage is billed directly by your AI provider (separate from Koda).
4. **Start working:** Return to **`/app`**, create a project or conversation, and send your first prompt.

---

## 2. Provider Integration Status (Honest Verification)

| Provider | Unit Tests (`internal/provider`) | Live Real API Call Verified | Notes |
| --- | --- | --- | --- |
| OpenAI (`chatgpt`/`openai`) | **VERIFIED** | **UNTESTED (no key locally)** | Ready for BYOK in Settings. |
| Anthropic (`claude`/`anthropic`) | **VERIFIED** | **UNTESTED (no key locally)** | Ready for BYOK in Settings. |
| Google Gemini (`gemini`) | **VERIFIED** | **UNTESTED (no key locally)** | Ready for BYOK in Settings. |
| DeepSeek / Grok / Mistral / Meta / Perplexity / AiRouter | **VERIFIED** | **UNTESTED (no key locally)** | Ready for BYOK in Settings. |
| Ollama | **VERIFIED** | **UNTESTED (local daemon)** | Explicit selection only; excluded from cloud defaults. |
| Koda Sandbox | **VERIFIED** | **MOCKED (offline diagnostic)** | Explicitly labeled offline sandbox; not real AI inference. |

---

## 3. First 10 Testers Feedback Tracker

| # | Tester / Source | Account Created? | Provider Connected? | First Real AI Response? | Setup Difficulties | Bugs / Feature Requests | Returned? |
| --- | --- | :---: | :---: | :---: | --- | --- | :---: |
| 1 | | ☐ | ☐ | ☐ | | | ☐ |
| 2 | | ☐ | ☐ | ☐ | | | ☐ |
| 3 | | ☐ | ☐ | ☐ | | | ☐ |
| 4 | | ☐ | ☐ | ☐ | | | ☐ |
| 5 | | ☐ | ☐ | ☐ | | | ☐ |
| 6 | | ☐ | ☐ | ☐ | | | ☐ |
| 7 | | ☐ | ☐ | ☐ | | | ☐ |
| 8 | | ☐ | ☐ | ☐ | | | ☐ |
| 9 | | ☐ | ☐ | ☐ | | | ☐ |
| 10 | | ☐ | ☐ | ☐ | | | ☐ |

---

## 4. Known Onboarding Limitations (Disclose Upfront)

- **BYOK required:** No free shared AI credits are bundled on production; testers need their own provider API key.
- **Google OAuth secret rotation:** Recommended follow-up in Google Cloud Console since the secret was previously pasted in chat.
- **Email verification / password reset:** Not configured yet (`RESEND_API_KEY` unset).
- **Compact mobile `/app` (`360px`/`390px`):** Minor topbar clipping tracked as P3 (desktop, tablet, and `/settings` at all 4 viewports pass cleanly).
