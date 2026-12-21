# Koda — Unified AI Workspace (`kodadev.in`)

**Milestone:** Genesis 001 (`v0.1.0-genesis`)

Koda is a unified AI workspace combining multi-provider AI integrations, shared project context and memory, streaming conversations, and a bounded, permission-gated agent tool runtime.

---

## 1. Quick Start & Local Execution

### Prerequisites
- **Go 1.24+** (Verified on `go1.27.0 windows/amd64`)
- Zero external third-party runtime dependencies required.

### Run Locally
```powershell
# Optional: copy .env.example to .env and add any provider API keys you wish to use
Copy-Item .env.example .env

# Build the standalone binary
go build -o koda.exe ./cmd/koda

# Start the Koda Workspace daemon (defaults to http://127.0.0.1:8420)
.\koda.exe
```

You can also customize the port and data directory via flags or environment variables:
```powershell
.\koda.exe -host 127.0.0.1 -port 8420 -data-dir .koda/data
```

### Run Tests & Static Verification
```powershell
go vet ./...
go test -v ./...
```

---

## 2. Provider Configuration & Honesty Policy

Koda keeps all provider API keys strictly on the backend server (`internal/config`, `internal/provider`). Secrets are never serialized to browser bundles or client API payloads.

| Provider ID | Adapter Implementation | Required Server Env Var | Behavior Without Credentials |
| :--- | :--- | :--- | :--- |
| `koda-sandbox` | `internal/provider/sandbox.go` | *(None — Offline Diagnostic)* | Synthesizes deterministic SSE streams inspecting active project context; explicitly tagged `[SIMULATED — KODA LOCAL DIAGNOSTIC SANDBOX]`. |
| `openai` | `internal/provider/openai.go` | `OPENAI_API_KEY` | Refuses to fabricate responses; emits structured `PROVIDER_CREDENTIALS_MISSING` SSE error event. |
| `anthropic` | `internal/provider/anthropic.go` | `ANTHROPIC_API_KEY` | Refuses to fabricate responses; emits structured `PROVIDER_CREDENTIALS_MISSING` SSE error event. |
| `gemini` | `internal/provider/gemini.go` | `GEMINI_API_KEY` | Refuses to fabricate responses; emits structured `PROVIDER_CREDENTIALS_MISSING` SSE error event. |

---

## 3. Repository Structure

```text
├── cmd/koda/main.go               # Standalone daemon entrypoint & CLI flags
├── internal/
│   ├── config/                    # Env & .env loader + secret redaction
│   ├── domain/                    # Core types (Project, ContextItem, Conversation, Capabilities, ToolApproval)
│   ├── security/                  # Input boundary validation, UTF-8 checks, path traversal prevention
│   ├── store/                     # Thread-safe atomic JSON store (.koda/data/workspace_state.json)
│   ├── provider/                  # ProviderAdapter contract + OpenAI, Anthropic, Gemini, and Sandbox adapters
│   ├── agent/                     # Bounded ToolRegistry, RiskLevel policy, and explicit operator ApprovalGate
│   └── server/                    # HTTP REST + SSE streaming endpoints & security middleware
└── web/
    ├── embed.go                   # Go embed.FS mounting web/dist into the binary
    └── dist/                      # Modular ES2024 web workspace (Orbital Precision UI)
```
