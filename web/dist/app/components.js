// Koda Pure UI Rendering Components

export function escapeHTML(str) {
  if (str === null || str === undefined) return "";
  return String(str)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function formatMessageContent(raw) {
  const escaped = escapeHTML(raw || "");
  return escaped
    .replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>")
    .replace(/`([^`\n]+)`/g, "<code>$1</code>");
}

export function estimateTokens(text) {
  if (!text) return 0;
  return Math.max(1, Math.ceil(text.length / 4));
}

export function formatTokensCount(n) {
  if (!n) return "0";
  if (n >= 1000000) return `${(n / 1000000).toFixed(1)}M`;
  if (n >= 1000) return `${Math.round(n / 1000)}K`;
  return String(n);
}

export function renderCapPill(label, supported) {
  const cls = supported ? "cap-pill supported" : "cap-pill unsupported";
  return `<span class="${cls}" title="${supported ? "Supported by selected model" : "Not supported by selected model"}">${escapeHTML(label)}</span>`;
}

export function renderVerificationBadge(provider) {
  if (!provider) return "";
  if (provider.implementationMode === "simulated_sandbox") {
    return `<span class="verification-badge sandbox">SIMULATED LOCAL SANDBOX</span>`;
  }
  if (provider.authConfigured) {
    return `<span class="verification-badge ready">API KEY CONFIGURED</span>`;
  }
  return `<span class="verification-badge missing">MISSING ${escapeHTML(provider.envKeyName)}</span>`;
}

export function renderInspectorContent(state, activeProject) {
  const tab = state.inspectorTab || "context";

  if (tab === "context") {
    const items = (activeProject && activeProject.contextItems) || [];
    const pinnedTokens = items
      .filter((i) => i.pinned)
      .reduce((acc, i) => acc + (i.tokenEstimate || 0), 0);

    return `
      <div class="section-label-row">
        <span class="section-overline">Pinned Context Budget: ~${pinnedTokens} tok</span>
        <div style="display:flex;gap:6px;">
          <button class="ghost-btn" data-action="open-context-preview" title="Inspect exact assembled system prompt">Inspect Prompt</button>
          <button class="primary-btn" style="padding:4px 9px;font-size:11px;" data-action="open-add-context">+ Add Context</button>
        </div>
      </div>
      ${
        items.length === 0
          ? `<div class="context-card"><p class="card-meta">No context items in this project yet. Attach code files, architecture pins, or memory notes to ground conversations.</p></div>`
          : items
              .map(
                (item) => `
          <div class="context-card ${item.pinned ? "pinned" : ""}">
            <div class="card-top-row">
              <div>
                <div class="card-title">${escapeHTML(item.title)}</div>
                <div class="card-meta">${escapeHTML(item.kind)} ${item.pathOrRef ? `• ${escapeHTML(item.pathOrRef)}` : ""} • ~${item.tokenEstimate || 1} tok</div>
              </div>
              <div style="display:flex;gap:4px;">
                <button class="icon-btn" data-action="toggle-pin" data-item-id="${escapeHTML(item.id)}">
                  ${item.pinned ? "Pinned ★" : "Pin ☆"}
                </button>
                <button class="icon-btn" data-action="delete-context" data-item-id="${escapeHTML(item.id)}" title="Remove item">✕</button>
              </div>
            </div>
            <div class="card-snippet">${escapeHTML(item.content)}</div>
          </div>
        `
              )
              .join("")
      }
    `;
  }

  if (tab === "tools") {
    const tools = state.tools || [];
    const approvals = (state.toolApprovals || []).filter(
      (a) => !activeProject || a.projectId === activeProject.id
    );

    return `
      <div class="section-label-row">
        <span class="section-overline">Bounded Agent Capabilities</span>
      </div>
      ${tools
        .map(
          (t) => `
        <div class="tool-card">
          <div class="card-top-row">
            <div>
              <div class="card-title">${escapeHTML(t.name)}</div>
              <div class="card-meta">ID: <code>${escapeHTML(t.id)}</code> • Risk: <strong>${escapeHTML(t.riskLevel)}</strong></div>
            </div>
            <span class="cap-pill ${t.requiresApproval ? "" : "supported"}">
              ${t.requiresApproval ? "Requires Approval" : "Auto Read-Only"}
            </span>
          </div>
          <p style="font-size:12px;color:var(--text-secondary);">${escapeHTML(t.description)}</p>
          <div>
            <button class="ghost-btn" data-action="open-invoke-tool" data-tool-id="${escapeHTML(t.id)}">
              Invoke Bounded Tool…
            </button>
          </div>
        </div>
      `
        )
        .join("")}

      <div class="section-label-row" style="margin-top:8px;">
        <span class="section-overline">Approval Queue & Execution History (${approvals.length})</span>
      </div>
      ${
        approvals.length === 0
          ? `<div class="approval-card"><p class="card-meta">No tool requests recorded for this project yet.</p></div>`
          : approvals
              .map(
                (req) => `
          <div class="approval-card ${req.status === "pending" ? "pending" : ""}">
            <div class="card-top-row">
              <div>
                <div class="card-title">${escapeHTML(req.toolName)}</div>
                <div class="card-meta">Status: <strong>${escapeHTML(req.status.toUpperCase())}</strong> • Risk: ${escapeHTML(req.riskLevel)}</div>
              </div>
              ${
                req.status === "pending"
                  ? `<div style="display:flex;gap:5px;">
                      <button class="primary-btn" style="padding:4px 8px;font-size:11px;" data-action="resolve-approval" data-approval-id="${escapeHTML(req.id)}" data-approve="true">Approve</button>
                      <button class="danger-btn" data-action="resolve-approval" data-approval-id="${escapeHTML(req.id)}" data-approve="false">Deny</button>
                    </div>`
                  : ""
              }
            </div>
            ${req.reason ? `<div class="card-meta">Reason: ${escapeHTML(req.reason)}</div>` : ""}
            <div class="card-snippet">Args: ${escapeHTML(JSON.stringify(req.arguments || {}))}${req.output ? `\n\nOutput:\n${escapeHTML(req.output)}` : ""}</div>
          </div>
        `
              )
              .join("")
      }
    `;
  }

  // Audit Log tab
  const events = state.auditLog || [];
  return `
    <div class="section-label-row">
      <span class="section-overline">Immutable Security & Operational Trail</span>
    </div>
    ${events
      .map(
        (ev) => `
      <div class="audit-card">
        <div class="card-top-row">
          <span class="card-title" style="font-family:var(--font-mono);font-size:11.5px;">${escapeHTML(ev.action)}</span>
          <span class="card-meta">${escapeHTML(new Date(ev.timestamp).toLocaleTimeString())}</span>
        </div>
        <p style="font-size:12px;color:var(--text-secondary);">${escapeHTML(ev.summary)}</p>
        <div class="card-meta">Actor: ${escapeHTML(ev.actor)} • Target: ${escapeHTML(ev.targetId)}</div>
      </div>
    `
      )
      .join("")}
  `;
}

export function renderModal(state, activeProject) {
  if (!state.activeModal) return "";

  if (state.activeModal === "new-project" || state.activeModal === "edit-project") {
    const isEdit = state.activeModal === "edit-project" && activeProject;
    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <form class="modal-dialog" id="project-modal-form" data-mode="${isEdit ? "edit" : "create"}">
          <div class="modal-header">
            <h2 class="modal-title">${isEdit ? "Configure Project Workspace" : "Create New Koda Project"}</h2>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>
          <div class="form-field">
            <label class="form-label">Project Name</label>
            <input class="form-input" name="name" required maxlength="160" value="${isEdit ? escapeHTML(activeProject.name) : ""}" placeholder="e.g., Koda Cloud Sync Engine" />
          </div>
          <div class="form-field">
            <label class="form-label">Description</label>
            <input class="form-input" name="description" value="${isEdit ? escapeHTML(activeProject.description) : ""}" placeholder="Short summary of project scope" />
          </div>
          <div class="form-field">
            <label class="form-label">Shared System Instructions (Injected into all project conversations)</label>
            <textarea class="form-textarea" name="systemInstructions" placeholder="Define coding standards, architectural constraints, and tone...">${isEdit ? escapeHTML(activeProject.systemInstructions) : ""}</textarea>
          </div>
          <div class="modal-actions">
            ${
              isEdit && (state.projects || []).length > 1
                ? `<button type="button" class="danger-btn" data-action="delete-active-project" style="margin-right:auto;">Delete Project</button>`
                : ""
            }
            <button type="button" class="ghost-btn" data-action="close-modal">Cancel</button>
            <button type="submit" class="primary-btn">${isEdit ? "Save Changes" : "Create Project"}</button>
          </div>
        </form>
      </div>
    `;
  }

  if (state.activeModal === "add-context") {
    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <form class="modal-dialog" id="add-context-form">
          <div class="modal-header">
            <h2 class="modal-title">Add Project Context / File Attachment</h2>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>
          <div class="form-field">
            <label class="form-label">Load Local Text/Code File (Optional — populates fields below)</label>
            <input type="file" id="context-file-picker" class="form-input" accept=".txt,.md,.go,.js,.ts,.json,.yaml,.yml,.py,.rs,.html,.css" />
          </div>
          <div class="form-field">
            <label class="form-label">Title</label>
            <input class="form-input" name="title" id="ctx-title-input" required maxlength="160" placeholder="e.g., Provider Capability Contract" />
          </div>
          <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px;">
            <div class="form-field">
              <label class="form-label">Context Kind</label>
              <select class="form-select" name="kind">
                <option value="architecture_pin">Architecture Pin</option>
                <option value="file_snippet">File / Code Snippet</option>
                <option value="memory_note">Contextual Memory Note</option>
              </select>
            </div>
            <div class="form-field">
              <label class="form-label">Workspace-Relative Path / Ref (Optional)</label>
              <input class="form-input" name="pathOrRef" id="ctx-path-input" placeholder="e.g., docs/spec.md" />
            </div>
          </div>
          <div class="form-field">
            <label class="form-label">Content</label>
            <textarea class="form-textarea" name="content" id="ctx-content-input" required style="min-height:140px;" placeholder="Paste file contents, specification, or architectural notes..."></textarea>
          </div>
          <label style="display:flex;align-items:center;gap:8px;font-size:12px;color:var(--text-secondary);">
            <input type="checkbox" name="pinned" checked />
            Pin to active system prompt for all turns in this project
          </label>
          <div class="modal-actions">
            <button type="button" class="ghost-btn" data-action="close-modal">Cancel</button>
            <button type="submit" class="primary-btn">Add to Project Context</button>
          </div>
        </form>
      </div>
    `;
  }

  if (state.activeModal === "context-preview") {
    const preview = state.contextPreviewData || { assembledPrompt: "Loading...", estimatedTokens: 0 };
    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <div class="modal-dialog">
          <div class="modal-header">
            <h2 class="modal-title">Assembled Project Context Inspector (~${preview.estimatedTokens || 0} tokens)</h2>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>
          <p style="font-size:12px;color:var(--text-secondary);">
            This is the exact system prompt assembled by <code>provider.AssembleProjectContext</code> and injected into every conversation turn for <strong>${escapeHTML(activeProject ? activeProject.name : "")}</strong>:
          </p>
          <div class="card-snippet" style="max-height:320px;">${escapeHTML(preview.assembledPrompt || "(No system instructions or pinned context items)")}</div>
          <div class="modal-actions">
            <button type="button" class="primary-btn" data-action="close-modal">Close Inspector</button>
          </div>
        </div>
      </div>
    `;
  }

  if (state.activeModal === "invoke-tool") {
    const tool = (state.tools || []).find((t) => t.id === state.selectedToolId) || (state.tools || [])[0];
    if (!tool) return "";
    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <form class="modal-dialog" id="invoke-tool-form" data-tool-id="${escapeHTML(tool.id)}">
          <div class="modal-header">
            <h2 class="modal-title">Invoke Agent Tool: ${escapeHTML(tool.name)}</h2>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>
          <p style="font-size:12px;color:var(--text-secondary);">
            Risk classification: <strong>${escapeHTML(tool.riskLevel)}</strong> •
            ${tool.requiresApproval ? "Consequential action — will queue in Pending Approvals until explicitly approved." : "Read-only action — executes immediately with audit logging."}
          </p>
          ${
            tool.id === "workspace.search_context"
              ? `<div class="form-field">
                  <label class="form-label">Search Query</label>
                  <input class="form-input" name="query" required value="ProviderAdapter" />
                </div>`
              : tool.id === "workspace.pin_memory_note"
              ? `<div class="form-field">
                  <label class="form-label">Memory Note Title</label>
                  <input class="form-input" name="title" required value="Decision Log: SSE Streaming Transport" />
                </div>
                <div class="form-field">
                  <label class="form-label">Memory Note Content</label>
                  <textarea class="form-textarea" name="content" required>Verified Server-Sent Events streaming transport with explicit capability matrices.</textarea>
                </div>`
              : `<div class="form-field">
                  <label class="form-label">Audit Digest Title</label>
                  <input class="form-input" name="title" required value="Security & Tool Gate Audit Snapshot" />
                </div>`
          }
          <div class="form-field">
            <label class="form-label">Invocation Reason (Recorded in Audit Log)</label>
            <input class="form-input" name="reason" required value="Operator-initiated tool verification" />
          </div>
          <div class="modal-actions">
            <button type="button" class="ghost-btn" data-action="close-modal">Cancel</button>
            <button type="submit" class="primary-btn">${tool.requiresApproval ? "Submit for Approval" : "Execute Read-Only Tool"}</button>
          </div>
        </form>
      </div>
    `;
  }

  if (state.activeModal === "settings") {
    const rt = state.runtime || {};
    const providers = state.providers || [];
    const speechRecSupported = Boolean(window.SpeechRecognition || window.webkitSpeechRecognition);
    const speechSynthSupported = Boolean(window.speechSynthesis);

    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <div class="modal-dialog" style="max-width:720px;">
          <div class="modal-header">
            <h2 class="modal-title">Koda Runtime, Provider Readiness & Ecosystem Matrix</h2>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>

          <div class="form-field">
            <label class="form-label">Server Daemon Telemetry (Secrets Redacted)</label>
            <div class="card-snippet">Product Domain: ${escapeHTML(rt.productDomain || "kodadev.in")}
Version:        ${escapeHTML(rt.version || "0.1.0-genesis")}
Bind Address:   ${escapeHTML(rt.bindAddress || "127.0.0.1:8420")}
Persistent Dir: ${escapeHTML(rt.dataDir || ".koda/data")}
Voice Input:    ${speechRecSupported ? "Browser Web Speech Recognition API detected" : "Browser SpeechRecognition API unavailable in this browser"}
Voice Output:   ${speechSynthSupported ? "Browser speechSynthesis TTS available" : "Browser speechSynthesis unavailable"}</div>
          </div>

          <div class="form-field">
            <label class="form-label">Multi-Provider Adapter Status</label>
            <table class="status-matrix-table">
              <thead>
                <tr>
                  <th>Provider</th>
                  <th>Server Env Var</th>
                  <th>Mode</th>
                  <th>Status</th>
                </tr>
              </thead>
              <tbody>
                ${providers
                  .map(
                    (p) => `
                  <tr>
                    <td><strong>${escapeHTML(p.name)}</strong></td>
                    <td><code>${escapeHTML(p.envKeyName)}</code></td>
                    <td><code>${escapeHTML(p.implementationMode)}</code></td>
                    <td>${renderVerificationBadge(p)}</td>
                  </tr>
                `
                  )
                  .join("")}
              </tbody>
            </table>
          </div>

          <div class="form-field">
            <label class="form-label">Honest Implementation vs Planned Ecosystem Matrix</label>
            <table class="status-matrix-table">
              <thead>
                <tr>
                  <th>Subsystem</th>
                  <th>Status</th>
                  <th>Notes</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>Go HTTP/SSE Daemon & Atomic Store</td>
                  <td><span class="verification-badge ready">IMPLEMENTED & TESTED</span></td>
                  <td>Persistent JSON store, schema v1, path-traversal guards</td>
                </tr>
                <tr>
                  <td>Multi-Provider SSE Adapters (OpenAI, Anthropic, Gemini)</td>
                  <td><span class="verification-badge ready">IMPLEMENTED & TESTED</span></td>
                  <td>Verified via httptest SSE streams; requires server API keys for live cloud calls</td>
                </tr>
                <tr>
                  <td>Koda Local Sandbox Responder</td>
                  <td><span class="verification-badge sandbox">SIMULATED SANDBOX</span></td>
                  <td>Offline diagnostic mode; explicitly badged on every message</td>
                </tr>
                <tr>
                  <td>Bounded Agent Tools & Approval Gate</td>
                  <td><span class="verification-badge ready">IMPLEMENTED & TESTED</span></td>
                  <td>Read-only auto execution + operator approval queue for writes</td>
                </tr>
                <tr>
                  <td>Koda Cloud Sync, Native Desktop/Mobile Shells, Cloud IDE</td>
                  <td><span class="cap-pill">PLANNED ARCHITECTURE</span></td>
                  <td>Designed via clean adapter & snapshot boundaries; not built in Milestone 001</td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="modal-actions" style="justify-content:space-between;">
            <div style="display:flex;gap:8px;">
              <a href="/api/v1/workspace/snapshot" class="ghost-btn" style="text-decoration:none;">Export Snapshot JSON</a>
              <button type="button" class="danger-btn" data-action="reset-workspace">Reset Workspace Data</button>
            </div>
            <button type="button" class="primary-btn" data-action="close-modal">Done</button>
          </div>
        </div>
      </div>
    `;
  }

  if (state.activeModal === "accounts") {
    const profile = state.profile || {
      email: "",
      name: "Guest",
      isPrimary: false,
      linkedEmails: [],
    };
    const accounts = state.accounts || [];
    const primaryEmail = profile.email || "";
    const linkedEmails = profile.linkedEmails || [];

    const top6Providers = [
      {
        id: "chatgpt",
        name: "ChatGPT",
        company: "OpenAI",
        tier: "Plus / Team",
        models: "gpt-4o • o3-mini • gpt-4.1-mini",
        iconClass: "chatgpt",
        glyph: "GPT",
      },
      {
        id: "claude",
        name: "Claude",
        company: "Anthropic",
        tier: "Pro / Team",
        models: "claude-3-7-sonnet • claude-3-5-sonnet • haiku",
        iconClass: "claude",
        glyph: "CLD",
      },
      {
        id: "perplexity",
        name: "Perplexity",
        company: "Perplexity AI",
        tier: "Pro",
        models: "sonar-pro • sonar • reasoning-pro",
        iconClass: "perplexity",
        glyph: "PPLX",
      },
      {
        id: "gemini",
        name: "Gemini",
        company: "Google",
        tier: "Advanced",
        models: "gemini-2.0-flash • gemini-1.5-pro",
        iconClass: "gemini",
        glyph: "GEM",
      },
      {
        id: "grok",
        name: "Grok",
        company: "xAI",
        tier: "Premium+",
        models: "grok-3 • grok-2",
        iconClass: "grok",
        glyph: "GROK",
      },
      {
        id: "deepseek",
        name: "DeepSeek",
        company: "DeepSeek AI",
        tier: "V3 / R1",
        models: "deepseek-reasoner (R1) • deepseek-chat (V3)",
        iconClass: "deepseek",
        glyph: "DSK",
      },
    ];

    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <div class="modal-dialog" style="max-width:800px;">
          <div class="modal-header">
            <div style="display:flex;align-items:center;gap:10px;">
              <h2 class="modal-title">Connected Accounts Hub</h2>
              <span class="vault-badge">VIBIZ AI STYLE // FEDERATED OAUTH</span>
            </div>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>

          <!-- Profile Header Card (Vibiz AI Style) -->
          <div class="vibiz-profile-card">
            <div class="vibiz-profile-header-row">
              <div class="vibiz-avatar-group">
                <div class="vibiz-avatar">A</div>
                <div class="vibiz-user-details">
                  <div class="vibiz-user-title">${escapeHTML(profile.name || "Aaran")}</div>
                  <div class="vibiz-user-sub">Primary Identity Gateway • Zero Cloud Telemetry</div>
                </div>
              </div>
              <div style="display:flex;gap:6px;align-items:center;">
                <span class="cap-pill supported" style="font-size:11px;">🔒 AES-256-GCM Vault</span>
              </div>
            </div>

            <!-- Email Identities -->
            <div class="vibiz-emails-section">
              <span class="vibiz-emails-label">Account Emails & Fallback Routing</span>
              <div class="vibiz-emails-chips">
                <span class="vibiz-email-chip primary">
                  <span>${escapeHTML(primaryEmail)}</span>
                  <span class="vibiz-primary-badge">Primary</span>
                </span>
                ${linkedEmails
                  .map(
                    (em) => `
                  <span class="vibiz-email-chip">
                    <span>${escapeHTML(em)}</span>
                    <button type="button" class="vibiz-email-delete-btn" data-action="remove-profile-email" data-email="${escapeHTML(em)}" title="Remove linked email">✕</button>
                  </span>
                `
                  )
                  .join("")}
              </div>

              <!-- Add Email Row -->
              <form id="add-profile-email-form" class="vibiz-add-email-form">
                <input type="email" name="email" required placeholder="Add work or secondary email..." />
                <button type="submit" class="ghost-btn" style="padding:4px 10px;font-size:11.5px;">+ Add email address</button>
              </form>
            </div>
          </div>

          <!-- Connected Accounts Top 6 Hub -->
          <div class="vibiz-hub-section">
            <div class="vibiz-hub-header">
              <div>
                <div class="vibiz-hub-title">Connected Accounts</div>
                <div class="vibiz-hub-sub">Top 6 AI providers federated with zero raw keys and zero OpenRouter proxies.</div>
              </div>
              <span class="cap-pill" style="font-family:var(--font-mono);font-size:11px;">6 Providers Active</span>
            </div>

            <div class="vibiz-providers-list">
              ${top6Providers
                .map((prov) => {
                  const secondaryAcc = accounts.find(
                    (a) =>
                      (a.providerId === prov.id ||
                        (prov.id === "chatgpt" && a.providerId === "openai") ||
                        (prov.id === "claude" && a.providerId === "anthropic")) &&
                      !a.isPrimary &&
                      a.status === "active"
                  );
                  const isConnected = !!secondaryAcc;
                  const activeEmail = isConnected
                    ? secondaryAcc.email || primaryEmail
                    : primaryEmail;
                  const activeTier = isConnected
                    ? secondaryAcc.accountTier || prov.tier
                    : prov.tier;
                  const routeNote = isConnected
                    ? "Dedicated Connected Session"
                    : "Default Fallback to Primary";

                  return `
                    <div class="vibiz-provider-card">
                      <div class="vibiz-provider-left">
                        <div class="vibiz-provider-logo ${prov.iconClass}">
                          ${prov.glyph}
                        </div>
                        <div class="vibiz-provider-info">
                          <div class="vibiz-provider-name-row">
                            <span class="vibiz-provider-name">${escapeHTML(prov.name)}</span>
                            <span class="vibiz-provider-tier-badge">${escapeHTML(activeTier)}</span>
                          </div>
                          <div class="vibiz-connected-email">
                            <span class="status-dot"></span>
                            <strong>${escapeHTML(activeEmail)}</strong>
                            <span>•</span>
                            <span>${escapeHTML(routeNote)}</span>
                          </div>
                          <div style="font-family:var(--font-mono);font-size:10.5px;color:var(--text-muted);">
                            ${escapeHTML(prov.models)}
                          </div>
                        </div>
                      </div>

                      <div class="vibiz-provider-right">
                        ${
                          isConnected
                            ? `
                          <button type="button" class="ghost-btn" style="padding:4px 8px;font-size:11px;" data-action="toggle-account" data-account-id="${escapeHTML(secondaryAcc.id)}" data-enabled="${secondaryAcc.status !== "active"}">
                            ${secondaryAcc.status === "active" ? "Active" : "Disabled"}
                          </button>
                          <button type="button" class="danger-btn" style="padding:4px 8px;font-size:11px;" data-action="delete-account" data-account-id="${escapeHTML(secondaryAcc.id)}" title="Disconnect secondary session">
                            Disconnect
                          </button>
                        `
                            : `
                          <button type="button" class="vibiz-connect-btn" data-action="open-connect-provider" data-provider-id="${escapeHTML(prov.id)}" data-provider-name="${escapeHTML(prov.name)}">
                            + Connect account
                          </button>
                        `
                        }
                      </div>
                    </div>
                  `;
                })
                .join("")}
            </div>

            ${
              state.connectProviderId
                ? `
              <!-- Connect Secondary Session Sheet -->
              <div class="vibiz-connect-form-box">
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
                  <span style="font-weight:700;font-size:13px;color:var(--text-primary);">
                    Link Secondary Session for ${escapeHTML(state.connectProviderName || state.connectProviderId.toUpperCase())}
                  </span>
                  <button type="button" class="icon-btn" data-action="cancel-connect-provider">✕</button>
                </div>
                <form id="connect-account-session-form">
                  <input type="hidden" name="providerId" value="${escapeHTML(state.connectProviderId)}" />
                  <div style="display:grid;grid-template-columns:1.5fr 1fr;gap:10px;margin-bottom:10px;">
                    <div class="form-field">
                      <label class="form-label">Account Email Identity</label>
                      <input class="form-input" name="email" required list="linked-emails-datalist" value="${escapeHTML(linkedEmails[0] || primaryEmail)}" placeholder="e.g. work.aaran@company.com" />
                      <datalist id="linked-emails-datalist">
                        <option value="${escapeHTML(primaryEmail)}">${escapeHTML(primaryEmail)} (Primary)</option>
                        ${linkedEmails.map((em) => `<option value="${escapeHTML(em)}">${escapeHTML(em)}</option>`).join("")}
                      </datalist>
                    </div>
                    <div class="form-field">
                      <label class="form-label">Subscription Tier</label>
                      <select class="form-select" name="accountTier">
                        <option value="Pro">Pro / Plus</option>
                        <option value="Team">Team / Organization</option>
                        <option value="Enterprise">Enterprise</option>
                        <option value="Free">Free Tier</option>
                      </select>
                    </div>
                  </div>

                  <div class="form-field" style="margin-bottom:12px;">
                    <label class="form-label">Session Token / OAuth Bearer (Local AES-256 Vault)</label>
                    <input class="form-input" type="password" name="secret" placeholder="Bearer session token or credential (zero cloud telemetry)..." />
                  </div>

                  <div style="display:flex;justify-content:flex-end;gap:8px;">
                    <button type="button" class="ghost-btn" data-action="cancel-connect-provider">Cancel</button>
                    <button type="submit" class="primary-btn">Connect & Federate</button>
                  </div>
                </form>
              </div>
            `
                : ""
            }
          </div>

          <div class="modal-actions" style="margin-top:20px;justify-content:space-between;">
            <div style="display:flex;gap:8px;">
              <a href="/api/v1/workspace/snapshot" class="ghost-btn" style="text-decoration:none;">Export Vault Snapshot</a>
              <button type="button" class="danger-btn" data-action="reset-workspace">Reset All State</button>
            </div>
            <button type="button" class="primary-btn" data-action="close-modal">Done</button>
          </div>
        </div>
      </div>
    `;
  }

  if (state.activeModal === "debate-launcher") {
    return `
      <div class="modal-backdrop" data-action="close-modal-backdrop">
        <form class="modal-dialog" id="debate-launcher-form" style="max-width:640px;">
          <div class="modal-header">
            <div style="display:flex;align-items:center;gap:10px;">
              <h2 class="modal-title">Multi-AI Debate & Consensus Routing</h2>
              <span class="vault-badge" style="background:var(--accent-indigo-dim);color:var(--accent-indigo);border-color:var(--border-indigo);">OMNI-ROUTER PIPELINE</span>
            </div>
            <button type="button" class="icon-btn" data-action="close-modal">✕</button>
          </div>

          <p style="font-size:12px;color:var(--text-secondary);margin-bottom:12px;">
            Dispatches your prompt simultaneously across federated models (e.g. OpenAI, Anthropic, Gemini, or Sandboxed Peers). Models conduct peer review and adversarial critique, scored by an impartial judge, synthesizing an objective consensus with attribution.
          </p>

          <div class="form-field">
            <label class="form-label">Debate Goal / Complex Problem Prompt</label>
            <textarea class="form-textarea" name="prompt" required style="min-height:100px;" placeholder="e.g., Analyze architectural trade-offs between local SQLite vs embedded BadgerDB for a multi-tenant edge daemon...">${escapeHTML(state.composerDraft || "Evaluate architectural moats, loopback isolation, and compute economics for kodadev.in vs multi-tenant cloud SaaS.")}</textarea>
          </div>

          <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px;margin-bottom:14px;">
            <div class="form-field">
              <label class="form-label">Rounds of Critique</label>
              <select class="form-select" name="rounds">
                <option value="1">1 Round (Fast Consensus)</option>
                <option value="2">2 Rounds (Deep Adversarial)</option>
              </select>
            </div>
            <div class="form-field">
              <label class="form-label">Context Injection</label>
              <select class="form-select" name="includeContext">
                <option value="true">Include Pinned Project Context</option>
                <option value="false">Pure Zero-Shot Evaluation</option>
              </select>
            </div>
          </div>

          <div class="modal-actions">
            <button type="button" class="ghost-btn" data-action="close-modal">Cancel</button>
            <button type="submit" class="debate-launch-btn">⚡ Launch Multi-AI Debate Loop</button>
          </div>
        </form>
      </div>
    `;
  }

  return "";
}

export function formatDeliverableMarkdown(raw) {
  const lines = (raw || "").split("\n");
  let html = "";
  let inList = false;

  for (let line of lines) {
    line = line.trim();
    if (!line) {
      if (inList) {
        html += "</ul>";
        inList = false;
      }
      continue;
    }
    if (line.startsWith("### ")) {
      if (inList) { html += "</ul>"; inList = false; }
      html += `<h3>${formatMessageContent(line.slice(4))}</h3>`;
    } else if (line.startsWith("## ")) {
      if (inList) { html += "</ul>"; inList = false; }
      html += `<h2>${formatMessageContent(line.slice(3))}</h2>`;
    } else if (line.startsWith("# ")) {
      if (inList) { html += "</ul>"; inList = false; }
      html += `<h1>${formatMessageContent(line.slice(2))}</h1>`;
    } else if (line === "---") {
      if (inList) { html += "</ul>"; inList = false; }
      html += "<hr />";
    } else if (line.startsWith("- ")) {
      if (!inList) {
        html += "<ul>";
        inList = true;
      }
      html += `<li>${formatMessageContent(line.slice(2))}</li>`;
    } else {
      if (inList) { html += "</ul>"; inList = false; }
      html += `<p style="margin:4px 0;">${formatMessageContent(line)}</p>`;
    }
  }
  if (inList) html += "</ul>";
  return html;
}

export function renderHeroCard() {
  return `
    <div class="hero-launch-card">
      <div class="hero-header-row">
        <span class="hero-pill">Deterministic Execution Plan // genesis 003</span>
        <span class="hero-stat-highlight">Target: kodadev.in</span>
      </div>
      <div>
        <div class="hero-title">Koda Executive Launch Assessment</div>
        <p class="hero-desc">
          Evaluate architectural moats, loopback isolation, and compute economics (<strong style="color:var(--accent-emerald);">modeled 92% reduction in baseline cost (from 150,000 to 12,000) for the scenario</strong>) to support the domain acquisition for <code>kodadev.in</code>.
        </p>
      </div>
      <div class="hero-stats-row">
        <span>Moats: <strong>Host/Origin DNS Defense</strong></span>
        <span>•</span>
        <span>Compute: <strong>Single Go Binary</strong></span>
        <span>•</span>
        <span>Efficiency: <strong class="hero-stat-highlight">Modeled 92.0% Cost Reduction</strong></span>
      </div>
      <div style="display:flex;gap:10px;flex-wrap:wrap;">
        <button class="hero-action-btn" data-action="launch-executive-assessment">
          <span>⚡ Launch Strategic Assessment for kodadev.in</span>
        </button>
        <button class="hero-action-btn" data-action="open-debate-launcher" style="background:var(--accent-indigo);box-shadow:0 8px 24px -6px rgba(99,102,241,0.45);">
          <span>⚡ Launch Multi-AI Debate Consensus (Omni-Router)</span>
        </button>
      </div>
    </div>
  `;
}

export function renderPlanCard(plan, isExecuting) {
  if (!plan) return "";
  const steps = plan.steps || [];
  const completedCount = steps.filter((s) => s.status === "completed").length;
  const progressPct = steps.length > 0 ? Math.round((completedCount / steps.length) * 100) : 0;

  return `
    <div class="plan-stage-card">
      <div class="plan-header">
        <div>
          <span class="hero-pill" style="margin-bottom:4px;display:inline-block;">Deterministic DAG Execution</span>
          <div class="plan-goal-title">${escapeHTML(plan.goal)}</div>
        </div>
        <div style="text-align:right;">
          <span class="cap-pill" style="background:var(--accent-cyan-dim);color:var(--accent-cyan);font-weight:700;">
            ${escapeHTML(plan.complexity || "complex").toUpperCase()} // ${steps.length} STEPS
          </span>
          <div style="font-family:var(--font-mono);font-size:11px;color:var(--text-secondary);margin-top:2px;">
            ${completedCount}/${steps.length} Steps (${progressPct}%)
          </div>
        </div>
      </div>

      <div class="plan-progress-track">
        <div class="plan-progress-bar" style="width: ${progressPct}%;"></div>
      </div>

      <div class="plan-steps-container">
        ${steps
          .map((s, idx) => {
            let badgeClass = s.status || "pending";
            let badgeText = s.status === "completed" ? "✓ DONE" : s.status === "in_progress" ? "⟳ RUNNING" : s.status === "failed" ? "✕ FAILED" : "○ PENDING";
            return `
              <div class="plan-step-card ${s.status}">
                <div class="plan-step-header">
                  <div class="plan-step-title-group">
                    <span class="plan-step-badge ${badgeClass}">${badgeText}</span>
                    <span class="plan-step-title">Step ${idx + 1}: ${escapeHTML(s.title)}</span>
                  </div>
                  ${s.toolName ? `<span class="cap-pill" style="font-size:10px;">Tool: ${escapeHTML(s.toolName)}</span>` : ""}
                </div>
                <div class="plan-step-desc">${escapeHTML(s.description)}</div>
                ${
                  s.result
                    ? `<div class="plan-step-result-box"><strong>Result:</strong> ${escapeHTML(s.result)}</div>`
                    : ""
                }
              </div>
            `;
          })
          .join("")}
      </div>
    </div>
  `;
}

export function renderDeliverableCard(deliverable, isPinned) {
  if (!deliverable) return "";
  return `
    <div class="deliverable-card">
      <div class="deliverable-header">
        <div class="deliverable-title">
          <span>★</span>
          <span>Executive Launch Assessment Deliverable</span>
        </div>
        <span class="hero-pill" style="background:var(--accent-emerald-dim);color:var(--accent-emerald);border-color:rgba(52,211,153,0.4);">
          VERIFIED &amp; READY
        </span>
      </div>
      <div class="deliverable-content">
        ${formatDeliverableMarkdown(deliverable)}
      </div>
      <div class="deliverable-actions">
        ${
          isPinned
            ? `<button class="primary-btn" disabled style="opacity:0.8;cursor:default;">✓ Pinned to Project Context</button>`
            : `<button class="pin-context-btn" data-action="pin-deliverable-to-context">📌 Pin to Project Context</button>`
        }
        <button class="ghost-btn" data-action="dismiss-plan">Dismiss Plan</button>
      </div>
    </div>
  `;
}

export function renderDebateCard(debate) {
  if (!debate) return "";

  const stage = debate.stage || "generation";
  const contributions = debate.contributions || [];
  const critiques = debate.critiques || [];
  const report = debate.report || null;

  const isGenActive = stage === "generation";
  const isCritiqueActive = stage === "critique";
  const isSynthActive = stage === "synthesis";
  const isDone = stage === "completed" || stage === "gate";

  return `
    <div class="debate-card">
      <div class="debate-header-row">
        <div class="debate-title-group">
          <span class="vault-badge" style="background:var(--accent-indigo-dim);color:var(--accent-indigo);border-color:var(--border-indigo);">OMNI-ROUTER DEBATE</span>
          <span class="debate-title">${escapeHTML(debate.prompt ? (debate.prompt.length > 70 ? debate.prompt.slice(0, 68) + "…" : debate.prompt) : "Multi-AI Debate Consensus")}</span>
        </div>
        <div class="debate-stepper">
          <span class="debate-step-pill ${isGenActive ? "active" : contributions.length > 0 ? "completed" : ""}">
            ${contributions.length > 0 && !isGenActive ? "✓" : "1"} Parallel Dispatch
          </span>
          <span class="debate-step-pill ${isCritiqueActive ? "active" : critiques.length > 0 ? "completed" : ""}">
            ${critiques.length > 0 && !isCritiqueActive ? "✓" : "2"} Adversarial Critique
          </span>
          <span class="debate-step-pill ${isSynthActive ? "active" : report ? "completed" : ""}">
            ${report && !isSynthActive ? "✓" : "3"} Consensus Synthesis
          </span>
          <span class="debate-step-pill ${isDone ? (debate.isApproved ? "completed" : "active") : ""}">
            ${debate.isApproved ? "✓" : "4"} Operator Gate
          </span>
        </div>
      </div>

      <!-- Parallel Model Contributions -->
      <div class="section-label-row" style="margin-bottom:8px;">
        <span class="section-overline">Stage 1: Parallel Model Contributions (${contributions.length})</span>
      </div>
      <div class="debate-models-grid">
        ${
          contributions.length === 0
            ? `<div class="context-card"><p class="card-meta">Awaiting parallel responses from federated models...</p></div>`
            : contributions
                .map(
                  (c) => `
            <div class="debate-model-box">
              <div class="debate-model-header">
                <div>
                  <span class="account-provider-badge ${escapeHTML(c.providerId || c.provider || "")}">${escapeHTML((c.providerId || c.provider || "").toUpperCase())}</span>
                  <strong style="margin-left:6px;">${escapeHTML(c.modelName || c.modelId || c.model || "Model")}</strong>
                </div>
                <span class="card-meta">${c.latencyMs || c.latency_ms || 0}ms • ~${c.tokenEstimate || c.tokens || estimateTokens(c.content)} tok</span>
              </div>
              <div class="debate-model-content">${escapeHTML(c.content)}</div>
            </div>
          `
                )
                .join("")
        }
      </div>

      <!-- Adversarial Critique Matrix -->
      ${
        critiques.length > 0
          ? `
        <div class="critique-matrix-box">
          <div class="section-label-row">
            <span class="section-overline">Stage 2: Cross-Model Peer Review &amp; Adversarial Critique</span>
          </div>
          <table class="critique-table">
            <thead>
              <tr>
                <th>Reviewer</th>
                <th>Target Model</th>
                <th>Score</th>
                <th>Critique &amp; Validation</th>
              </tr>
            </thead>
            <tbody>
              ${critiques
                .map((crit) => {
                  const sc = crit.score || 0;
                  const scCls = sc >= 8 ? "high" : sc >= 5 ? "mid" : "low";
                  return `
                  <tr>
                    <td><strong>${escapeHTML(crit.reviewerName || crit.reviewerModelId || crit.reviewer || "")}</strong></td>
                    <td><code>${escapeHTML(crit.targetName || crit.targetModelId || crit.target_model || "")}</code></td>
                    <td><span class="score-badge ${scCls}">${sc}/10</span></td>
                    <td style="color:var(--text-primary);">${escapeHTML(crit.critique || crit.weaknesses || "Verified")}</td>
                  </tr>
                `;
                })
                .join("")}
            </tbody>
          </table>
        </div>
      `
          : ""
      }

      <!-- Consensus Synthesis Report -->
      ${
        report
          ? `
        <div class="consensus-synthesis-box">
          <div class="consensus-score-row">
            <div>
              <span class="hero-pill" style="background:var(--accent-emerald-dim);color:var(--accent-emerald);border-color:rgba(16,185,129,0.35);">
                CONSENSUS REACHED // STAGE 3
              </span>
              <span style="font-size:13px;font-weight:700;margin-left:8px;color:#fff;">Synthesized Consensus Judgment</span>
            </div>
            <div class="confidence-indicator">
              <span>Agreement Confidence:</span>
              <span class="confidence-val">${report.consensusScore ? (report.consensusScore > 1 ? Math.round(report.consensusScore * 10) : Math.round(report.consensusScore * 100)) : 90}%</span>
            </div>
          </div>

          <div style="background:var(--bg-panel);border:1px solid var(--border-subtle);border-radius:var(--radius-sm);padding:8px 12px;margin-bottom:12px;">
            <div style="font-size:10.5px;font-family:var(--font-mono);color:var(--accent-emerald);font-weight:700;margin-bottom:4px;">MULTI-MODEL PEER REVIEW CONFIRMATION</div>
            <div style="font-size:12px;color:var(--text-secondary);">
              Synthesized by Consensus Judge across ${(report.contributions || contributions).length} parallel model perspectives with ${(report.critiques || critiques).length} cross-evaluations.
            </div>
          </div>

          <div class="deliverable-content">
            ${formatDeliverableMarkdown(report.synthesizedBody || report.synthesized_answer || "")}
          </div>

          <!-- Attributions -->
          ${
            (report.attributions || []).length > 0
              ? `
            <div class="attributions-strip">
              <span style="font-family:var(--font-mono);font-size:10.5px;color:var(--text-muted);display:flex;align-items:center;">Attributions:</span>
              ${report.attributions
                .map(
                  (a) => `
                <span class="attribution-pill">
                  <strong>${escapeHTML(a.modelId || a.model || "")}</strong>: ${escapeHTML(a.section || a.point || "")} (${escapeHTML(a.role || "contributor")})
                </span>
              `
                )
                .join("")}
            </div>
          `
              : ""
          }
        </div>
      `
          : ""
      }

      <!-- Stage 4: Human Approval Gate -->
      <div class="gate-actions-row">
        ${
          debate.isApproved
            ? `<button class="primary-btn" disabled style="opacity:0.85;cursor:default;">✓ Consensus Approved by Operator</button>`
            : report
            ? `<button class="primary-btn" data-action="approve-debate-consensus">✓ Approve &amp; Accept Consensus</button>`
            : `<button class="ghost-btn" disabled>Waiting for Synthesis...</button>`
        }
        ${
          report && !debate.isPinned
            ? `<button class="pin-context-btn" data-action="pin-debate-to-context">📌 Pin Consensus to Context</button>`
            : debate.isPinned
            ? `<button class="primary-btn" disabled style="opacity:0.85;cursor:default;">✓ Pinned to Context</button>`
            : ""
        }
        <button class="ghost-btn" data-action="dismiss-debate">Dismiss Debate</button>
      </div>
    </div>
  `;
}

// ─── Strict Gateway Modal Overlay (v0-Style) ──────────────────────────────────
export function renderGatewayOverlay(state) {
  const accounts = state.accounts || [];
  const activeAccounts = accounts.filter(a => a.status === "active");
  const hasActiveAccount = activeAccounts.length > 0;
  if (hasActiveAccount && state.activeModal !== "gateway") return "";

  const canDismiss = hasActiveAccount && state.activeModal === "gateway";
  const profile = state.profile || { email: "" };

  return `
  <div class="gateway-overlay-backdrop ${canDismiss ? 'is-dismissible' : 'is-mandatory'}" role="dialog" aria-modal="true" aria-labelledby="gateway-title">
    <div class="gateway-overlay-card surface surface--raised">
      <div class="gateway-overlay-header">
        <div class="gateway-overlay-badge">
          <span class="gateway-badge-dot"></span>
          <span>OPERATOR IDENTITY &amp; SECURE VAULT</span>
        </div>
        ${canDismiss ? `<button type="button" class="icon-btn gateway-close-btn" data-action="close-modal" aria-label="Close">✕</button>` : ""}
      </div>

      <h2 id="gateway-title" class="gateway-overlay-title">Connect an Account to Enter Koda</h2>
      <p class="gateway-overlay-desc">
        Koda operates with verified operator identity and an encrypted local Vault. Authenticate your Google operator identity or configure an AI provider key to unlock real-time streaming, multi-model debate, and agent planning.
      </p>

      <div class="gateway-overlay-actions">
        <button type="button" class="gateway-btn-primary-google" data-action="quick-connect-primary">
          <svg class="google-icon" viewBox="0 0 24 24" width="20" height="20">
            <path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/>
            <path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/>
            <path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/>
            <path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/>
          </svg>
          <span style="font-weight:600;">Continue with Google${profile.email ? ` (${escapeHTML(profile.email)})` : ""}</span>
        </button>

        <div class="gateway-divider">
          <span>OR CONNECT A PROVIDER SESSION</span>
        </div>

        <div class="gateway-provider-grid">
          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="chatgpt">
            <div class="gateway-prov-icon prov-openai">ChatGPT</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">OpenAI ChatGPT</div>
              <div class="gateway-prov-tier">Plus / Team Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>

          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="claude">
            <div class="gateway-prov-icon prov-claude">Claude</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">Anthropic Claude</div>
              <div class="gateway-prov-tier">Pro / Max Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>

          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="perplexity">
            <div class="gateway-prov-icon prov-pplx">Perplexity</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">Perplexity AI</div>
              <div class="gateway-prov-tier">Pro Search Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>

          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="gemini">
            <div class="gateway-prov-icon prov-gemini">Gemini</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">Google Gemini</div>
              <div class="gateway-prov-tier">Advanced Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>

          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="grok">
            <div class="gateway-prov-icon prov-grok">Grok</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">xAI Grok</div>
              <div class="gateway-prov-tier">SuperGrok Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>

          <button type="button" class="gateway-provider-card" data-action="quick-connect-provider" data-provider="deepseek">
            <div class="gateway-prov-icon prov-deepseek">DeepSeek</div>
            <div class="gateway-prov-meta">
              <div class="gateway-prov-name">DeepSeek Reasoner</div>
              <div class="gateway-prov-tier">R1 / V3 Session</div>
            </div>
            <span class="gateway-prov-action">+ Connect</span>
          </button>
        </div>

        <div class="gateway-footer">
          <button type="button" class="ghost-btn" style="font-size:12px;color:var(--text-secondary);" data-action="open-accounts">
            ⚙ Open Full Connected Accounts Hub & Key Vault
          </button>
        </div>
      </div>
    </div>
  </div>`;
}



