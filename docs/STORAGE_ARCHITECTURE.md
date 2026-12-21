# Koda Genesis 001.1 — Storage Architecture, Persistence & Durability Analysis

This document provides a comprehensive audit of all persisted data structures in Koda (`kodadev.in/koda`), evaluates single-node vs multi-instance concurrency semantics, details key management across cold starts, and specifies the migration path from local file storage to a managed database.

---

## 1. Inventory of Persisted Data

Koda workspace data is divided into structured domains:

| Entity Domain | Model Struct | Storage Fields & Properties | Durability & Concurrency Requirements |
| :--- | :--- | :--- | :--- |
| **User Identity & Profile** | `domain.UserProfile` | ID, Name, Email, LinkedEmails, AuthStatus, GoogleIdentity (Subject, Email, Name, Picture, HostedDomain). | Critical. Must survive restarts. Read frequently; written on login/link. |
| **User Sessions** | `domain.UserSession` | ID (SessionToken), GoogleSub, GoogleUser, CreatedAt, ExpiresAt, LastSeenAt. | Stateful. Required for authorized workspace mutations and OAuth cookie validation. |
| **Projects** | `domain.Project` | ID, Slug, Name, Description, SystemInstructions, ContextItems, Tasks, CreatedAt, UpdatedAt. | High volume, nested collections. Read on bootstrap; mutated on project edits. |
| **Project Context** | `domain.ProjectContextItem` | ID, ProjectID, Title, Kind (memory note, pinned arch, file snippet), PathOrRef, Content, Pinned, TokenEstimate. | Embedded in turn assembly. Scrubbed with `RedactSecrets` before persistence. |
| **Conversations & Messages**| `domain.Conversation`, `domain.Message` | Conversation ID, ProjectID, Title, ProviderID, ModelID, Messages array (ID, Role, Content, TokenCount, LatencyMs). | Append-heavy. Messages stream in real-time and append to parent conversation. |
| **Tool Approvals** | `domain.ToolApprovalRequest` | ID, ToolName, Arguments, RiskLevel, Status (Pending, Executed, Denied, Failed), ResultOutput, Actor. | Concurrency-sensitive. Blocks agent tool execution until operator resolution. |
| **Provider Accounts** | `domain.ProviderAccount` | ID, ProviderID, Label, Email, AuthType, EncryptedSecret (`json:"-"`), MaskedSecret, AccountTier, Priority, Status. | Security-critical. AES-256-GCM encrypted. Secret must never leak to JSON. |
| **Routing Preferences** | `domain.RoutingPreferences` | DefaultCodingPolicy, MultiModelCollaboration, AutoFallback, ProviderAssignments map. | Settings. Read on turn assembly. |
| **Audit Log** | `domain.AuditEvent` | ID, Timestamp, Actor, Action, TargetID, Summary. Capped at 500 events in memory. | Append-only security log for compliance and tamper detection. |

---

## 2. Concurrency & Multi-Instance Analysis

### A. Current File-Backed Storage (`workspace_state.json`)
- **Single Process / Local Machine**:
  - `Store.mu sync.RWMutex` serializes memory reads and writes.
  - Cross-process OS locking via `AcquireDirLock`:
    - On Windows: `CreateFile` with `FILE_SHARE=0` (exclusive kernel lock).
    - On POSIX (Linux/macOS): `flock(fd, LOCK_EX|LOCK_NB)`.
  - Atomicity: State is encoded to `workspace_state.json.tmp`, flushed, and atomically renamed to `workspace_state.json`.
  - Recovery: Synchronous `.bak` backup maintained; corrupted files automatically quarantined to `workspace_state.corrupt.<nanos>.json` with clean re-seed.
- **Cloud Run / Multi-Instance Limitations**:
  - **Ephemeral Disk**: Cloud Run container instances run with an in-memory ephemeral writable filesystem. Any files written to disk are destroyed when the instance scales to zero or terminates.
  - **Instance Isolation**: If two requests hit two different Cloud Run instances, each instance sees only its own local filesystem. Edits made on Instance 1 are invisible to Instance 2.
  - **Directory Locking Conflicts**: If multiple containers mount a shared filesystem (or Cloud Storage bucket), `AcquireDirLock` intentionally prevents a second process from starting (`ErrDataDirLocked`).
  - **Cloud Storage FUSE Is NOT a Transactional Database**: Google Cloud Storage FUSE does not provide POSIX advisory file locking, ACID transactions, or atomic rename semantics. Using local JSON files on GCS FUSE for multi-instance concurrency causes silent write conflicts, data truncation, and stale reads.

---

## 3. Cryptographic Key Management Across Cold Starts

Credential encryption uses AES-256-GCM (`internal/auth/federation.go`):
- **Local Fallback**: Generates a cryptographically random 32-byte key at `.koda_vault.key` if no key exists.
- **Production Determinism**: Enhanced to read `KODA_VAULT_KEY` (or `KODA_ENCRYPTION_KEY`) from environment variables or Google Cloud Secret Manager (supporting 64-char hex, 44-char base64, or 32 raw bytes).
- **Result**: Every Cloud Run container instance and every revision uses the exact same master AES key, ensuring encrypted credentials can be decrypted across container restarts and scale-to-zero cycles.

---

## 4. Recommended Production Database Architecture

For true multi-instance production readiness on Google Cloud, Koda should use a managed database:

### Recommended Option: Google Cloud Firestore (Datastore / Native Mode)
- **Why**: Fully serverless, document-oriented matching Koda's JSON entity models, zero connection pool configuration, zero VPC connectors, scales to zero with $0 baseline cost.
- **Free Tier**: 1 GiB storage, 50,000 reads/day, 20,000 writes/day, 20,000 deletes/day free forever.
- **Authentication**: Natively authenticated via Cloud Run runtime Service Account IAM (no database passwords or connection strings required).
- **Transactions**: Supports ACID document transactions for tool approvals and project updates.

### Alternative Option: Managed PostgreSQL (Cloud SQL or Serverless Postgres)
- **Why**: Relational schema, standard SQL, ecosystem portability.
- **Considerations**: Cloud SQL costs ~$10–$25/month minimum even when idle; serverless options (Supabase, Neon) provide free tiers but require managing database connection strings and pooling.

---

## 5. Non-Destructive Data Migration Path

To migrate from the current file-based store to any managed database without data loss:

1. **Snapshot Export**:
   - Call `GET /api/v1/workspace/snapshot` (authenticated with session token) or `st.ExportSnapshot()`.
   - Produces a valid, sanitized JSON dump of all projects, conversations, tasks, approvals, audit logs, and provider account configurations.
2. **Snapshot Import**:
   - The newly implemented `st.ImportSnapshot(data)` method and `POST /api/v1/workspace/import` endpoint atomically ingest and validate the snapshot, recording an audit event.
3. **Zero Data Loss Guarantee**:
   - Existing local data in `.koda/data/workspace_state.json` is preserved on disk as a permanent cold backup.
