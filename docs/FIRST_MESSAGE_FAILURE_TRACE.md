# Koda — First Message Failure Trace (ROOT CAUSE CONFIRMED)

**Date:** 2026-12-26  
**Status:** **CONFIRMED ROOT CAUSE** — zero AI calls made, zero code changed, zero deploys.

---

## 1. Confirmed Root Cause (`web/dist/app/api.js:829-847`)

`kodaAPI.createConversation(payload)` is **missing the backend API call** (`if (_isWebDemo) { ... } return requestJSON("/api/v1/conversations", { method: "POST", body: JSON.stringify(payload) })`).

Compare `createConversation` vs `updateConversation` directly in `web/dist/app/api.js`:
- `updateConversation` (lines 849–865): Checks `if (_isWebDemo)` for local demo mode, otherwise calls `PATCH /api/v1/conversations/{id}`.
- `deleteConversation` (line 877): Calls `DELETE /api/v1/conversations/{id}`.
- **`createConversation` (lines 829–847):** **Always** executes the local demo/in-memory code path — generating a fake client-side ID (`"conv_" + Date.now() + "_" + Math.random().toString(36).slice(2, 8)`), saving it to `localStorage`, and **never** calling `POST /api/v1/conversations`.

---

## 2. Side-by-Side Comparison

| Field | Diagnostic `POST` (PowerShell) | Actual Frontend `kodaAPI.createConversation()` |
| --- | --- | --- |
| HTTP call made? | **YES** (`POST /api/v1/conversations`) | **NO** (local `_demoState` only) |
| Server-persisted ID? | **YES** (`conv_3f321e78652f`, `201 Created`) | **NO** (phantom client-side ID) |
| Provider auto-selected by server? | **YES** (`airouter` / `sonar-pro`) | **NO** (hardcoded `"auto"` / `"auto"`) |
| Matches `updateConversation` / `deleteConversation`? | N/A | **NO** (missing `if (!_isWebDemo)`) |

---

## 3. Smallest Justified Fix (Not Implemented Yet)

In `web/dist/app/api.js:829`, guard the local demo code with `if (_isWebDemo) { ... }` and otherwise call:
```js
return requestJSON("/api/v1/conversations", {
  method: "POST",
  body: JSON.stringify(payload),
});
```

## 4. Regression Tests Needed

- Verify `kodaAPI.createConversation()` calls `POST /api/v1/conversations` when `_isWebDemo === false` and returns the server-created conversation ID.
- Verify `_isWebDemo === true` continues to store in `_demoState.conversations`.
