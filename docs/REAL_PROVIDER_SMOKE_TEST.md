# Koda — First Real-Provider Smoke Test

**Production App:** https://koda-ai-production.up.railway.app  
**Repository:** https://github.com/V7v2/koda-ai

---

## 1. Complete Request Path (Verified in Code)

1. **Key Entry (UI):** `/settings/usage` → `PUT/POST /api/v1/user/api-keys`
2. **Storage:** Server-side per-user store (`internal/store/` / PostgreSQL), never returned in plain text to the browser.
3. **Model Selection:** `/app` model picker → `POST /api/chat` or `POST /api/v1/conversations/{id}/messages/stream`
4. **Adapter Resolution:** `resolveExecutionAdapter` (`internal/server/engine_handlers.go`) checks in order:
   1. User's direct API key for the selected provider
   2. Server `.env` key for that provider
   3. User's AiRouter API key
   4. Server `AIROUTER_API_KEY`
5. **Streaming Inference:** `internal/provider/` adapter streams tokens back over SSE.
6. **Key Removal:** `DELETE /api/v1/user/api-keys/{providerId}` removes the user's stored key.

---

## 2. Manual Real-Provider Smoke Test (Account Owner)

**Prerequisites:** Your own active API key for OpenAI, Anthropic, or Google Gemini. Never paste your key into chat, logs, screenshots, or Git.

1. Sign in at https://koda-ai-production.up.railway.app/login.
2. Open **Settings → AiRouter & API Keys** (`/settings/usage`).
3. Enter your API key under your chosen provider and click **Save & Verify**.
   - Confirm status updates to connected/verified (and the raw key is not echoed back).
4. Return to **`/app`**, select that provider/model, and send a harmless prompt:
   > `Reply with exactly: Koda live check OK`
5. **Expected success:** Streamed real response `Koda live check OK` appears in chat with no error banner.
6. **Error guide:**
   - `401` / invalid key → wrong or revoked API key.
   - `402` / `429` / quota → billing or rate limit on your provider account.
   - `404` / unknown model → selected model not enabled for your key.
   - Network timeout → retry or check provider status.
7. **Cleanup (optional):** Remove your key in **Settings → AiRouter & API Keys** (`DELETE`) and confirm subsequent chat requests return a clear missing-credential error (never silently faked).

---

## 3. Verification Status

| Provider | Unit Tests (`internal/provider`) | Live Real API Call |
| --- | --- | --- |
| OpenAI (`chatgpt`/`openai`) | **VERIFIED** | **BLOCKED (no authorized key)** |
| Anthropic (`claude`/`anthropic`) | **VERIFIED** | **BLOCKED (no authorized key)** |
| Google Gemini (`gemini`) | **VERIFIED** | **BLOCKED (no authorized key)** |
| DeepSeek / Grok / Mistral / Meta / Perplexity / AiRouter | **VERIFIED** | **BLOCKED (no authorized key)** |
| Ollama | **VERIFIED** | **UNTESTED (local daemon)** |
| Koda Sandbox | **VERIFIED** | **MOCKED (offline diagnostic)** |
