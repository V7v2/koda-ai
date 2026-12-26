# Koda — `createConversation()` Fix Implementation Report

**Date:** 2026-12-26  
**File Changed:** `web/dist/app/api.js` (lines `829-853`)  
**Scope:** Local fix & verification only. Zero AI inference requests sent. Not yet deployed to Railway.

---

## 1. Root Cause & Fix

`kodaAPI.createConversation(payload)` in `web/dist/app/api.js` omitted the `if (_isWebDemo)` guard and unconditionally created local-only phantom conversation IDs in `_demoState.conversations` instead of calling `POST /api/v1/conversations`.

**Fix:** Wrapped the local-only logic in `if (_isWebDemo) { ... }` and added:
```js
return requestJSON("/api/v1/conversations", {
  method: "POST",
  body: JSON.stringify(payload),
});
```
This matches `updateConversation()` (`PATCH /api/v1/conversations/{id}`) and `deleteConversation()` (`DELETE /api/v1/conversations/{id}`) in the exact same file.

---

## 2. Verification Status

- `node --check web/dist/app/api.js` — **verified** (`0` exit code).
- `go build ./cmd/koda` — **verified** (`0` exit code).
- Ready for push & `railway up` deployment once approved.
