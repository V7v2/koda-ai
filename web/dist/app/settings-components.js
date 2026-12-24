// settings-components.js — Complete UI Component Suite for Koda Settings Control Centre

function esc(str) {
  if (str == null) return "";
  return String(str)
    .replace(/&/g, "&amp;").replace(/</g, "&lt;")
    .replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
}

// ─── 1. Shared UI Primitives ──────────────────────────────────────────────────

export function renderSettingRow({ label, helper, control, badge = "", danger = false }) {
  return `
  <div class="settings-row ${danger ? 'settings-row--danger' : ''}" style="display:flex;align-items:flex-start;justify-content:space-between;padding:16px 0;border-bottom:1px solid var(--line);gap:24px;">
    <div style="flex:1;min-width:0;">
      <div style="display:flex;align-items:center;gap:8px;margin-bottom:4px;">
        <span style="font-weight:600;font-size:14px;color:var(--text);">${esc(label)}</span>
        ${badge ? `<span class="badge" style="font-size:10px;padding:2px 6px;border-radius:4px;background:rgba(255,255,255,0.08);color:var(--text-muted);font-family:var(--font-mono);">${esc(badge)}</span>` : ''}
      </div>
      ${helper ? `<p style="font-size:12px;color:var(--text-muted);line-height:1.45;margin:0;">${esc(helper)}</p>` : ''}
    </div>
    <div style="flex-shrink:0;display:flex;align-items:center;justify-content:flex-end;">
      ${control}
    </div>
  </div>`;
}

export function renderToggle({ id, section, key, checked, disabled = false, subkey = null }) {
  const dataAttr = subkey 
    ? `data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" data-setting-subkey="${esc(subkey)}"`
    : `data-setting-section="${esc(section)}" data-setting-key="${esc(key)}"`;
  
  return `
  <label class="koda-toggle-label" style="display:inline-flex;align-items:center;cursor:${disabled ? 'not-allowed' : 'pointer'};opacity:${disabled ? '0.5' : '1'};">
    <input type="checkbox" id="${esc(id)}" class="koda-toggle-input" ${checked ? 'checked' : ''} ${disabled ? 'disabled' : ''} ${dataAttr} data-action="toggle-setting" style="position:absolute;opacity:0;pointer-events:none;" />
    <span class="koda-toggle-slider" style="display:inline-block;width:38px;height:22px;background:${checked ? 'var(--text, #fff)' : 'rgba(255,255,255,0.15)'};border-radius:999px;position:relative;transition:background 0.2s ease;">
      <span style="position:absolute;top:3px;left:${checked ? '19px' : '3px'};width:16px;height:16px;border-radius:50%;background:${checked ? '#000' : '#fff'};transition:left 0.2s ease;"></span>
    </span>
  </label>`;
}

export function renderSelect({ id, section, key, value, options, disabled = false, subkey = null }) {
  const dataAttr = subkey 
    ? `data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" data-setting-subkey="${esc(subkey)}"`
    : `data-setting-section="${esc(section)}" data-setting-key="${esc(key)}"`;

  return `
  <select id="${esc(id)}" class="koda-select" ${disabled ? 'disabled' : ''} ${dataAttr} data-action="select-setting" style="height:34px;line-height:34px;padding:0 12px;vertical-align:middle;background:rgba(255,255,255,0.06);border:1px solid var(--panel-border);color:var(--text);border-radius:6px;font-size:12.5px;font-family:inherit;cursor:pointer;box-sizing:border-box;">
    ${options.map(opt => `
      <option value="${esc(opt.value)}" ${opt.value === value ? 'selected' : ''}>${esc(opt.label)}</option>
    `).join('')}
  </select>`;
}

export function renderSegmentedControl({ id, section, key, value, options }) {
  return `
  <div class="segmented-control" style="display:inline-flex;background:rgba(255,255,255,0.06);border:1px solid var(--panel-border);border-radius:6px;padding:2px;gap:2px;">
    ${options.map(opt => `
      <button type="button" class="segmented-btn ${opt.value === value ? 'is-active' : ''}" data-action="segment-setting" data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" data-value="${esc(opt.value)}" style="padding:4px 10px;font-size:12px;font-weight:600;border:none;background:${opt.value === value ? 'var(--text)' : 'transparent'};color:${opt.value === value ? 'var(--bg)' : 'var(--text-muted)'};border-radius:4px;cursor:pointer;transition:all 0.15s ease;">
        ${esc(opt.label)}
      </button>
    `).join('')}
  </div>`;
}

export function renderSlider({ id, section, key, value, min, max, step = 1, unit = "" }) {
  return `
  <div style="display:flex;align-items:center;gap:12px;width:180px;">
    <input type="range" id="${esc(id)}" min="${min}" max="${max}" step="${step}" value="${value}" data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" data-action="slider-setting" style="flex:1;accent-color:var(--text);cursor:pointer;" />
    <span class="slider-val" style="font-family:var(--font-mono);font-size:12px;color:var(--text);min-width:36px;text-align:right;">${value}${unit}</span>
  </div>`;
}

export function renderTextInput({ id, section, key, value, placeholder = "", type = "text", masked = false, isTextarea = false }) {
  if (isTextarea) {
    return `
    <div style="width:100%;">
      <textarea id="${esc(id)}" class="koda-textarea" placeholder="${esc(placeholder)}" data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" style="width:100%;min-height:80px;background:rgba(255,255,255,0.04);border:1px solid var(--panel-border);color:var(--text);border-radius:6px;padding:8px 10px;font-size:13px;font-family:inherit;resize:vertical;">${esc(value)}</textarea>
      <div style="display:flex;justify-content:flex-end;margin-top:6px;">
        <button type="button" class="btn btn-secondary" data-action="save-text-setting" data-target-id="${esc(id)}" style="font-size:11.5px;padding:4px 12px;">Save</button>
      </div>
    </div>`;
  }

  return `
  <div style="display:flex;align-items:center;gap:8px;">
    <input type="${esc(type)}" id="${esc(id)}" class="koda-input" value="${esc(value)}" placeholder="${esc(placeholder)}" data-setting-section="${esc(section)}" data-setting-key="${esc(key)}" style="height:32px;padding:0 10px;background:rgba(255,255,255,0.05);border:1px solid var(--panel-border);color:var(--text);border-radius:6px;font-size:12.5px;width:200px;" />
    <button type="button" class="btn btn-secondary" data-action="save-text-setting" data-target-id="${esc(id)}" style="font-size:11.5px;padding:4px 12px;height:32px;">Save</button>
  </div>`;
}

export function renderStatusBadge({ status, text }) {
  const colors = {
    connected: "#10b981",
    available: "#3b82f6",
    coming_soon: "#8b929e",
    disconnected: "#ef4444",
    built_in: "#a855f7",
  };
  const dotColor = colors[status] || "#8b929e";
  return `
  <span style="display:inline-flex;align-items:center;gap:6px;font-size:11.5px;font-family:var(--font-mono);color:var(--text-muted);background:rgba(255,255,255,0.04);padding:2px 8px;border-radius:4px;border:1px solid var(--panel-border);">
    <span style="width:6px;height:6px;border-radius:50%;background:${dotColor};"></span>
    <span>${esc(text)}</span>
  </span>`;
}

export function renderProviderCard({ id, name, category, status, badgeText, models = [], enabledModels = [], defaultModel, onTest = true }) {
  const isProvConfigured = status === "connected";
  const modelItemsHTML = models.map(m => {
    const modelObj = typeof m === "string" ? { id: `${id}/${m}`, name: m, configured: isProvConfigured } : m;
    const isConfigured = modelObj.configured !== false && isProvConfigured;
    const isEnabled = isConfigured && enabledModels.includes(modelObj.id);
    return `
      <div style="display:flex;align-items:center;justify-content:space-between;padding:6px 0;border-bottom:1px solid rgba(255,255,255,0.03);opacity:${isConfigured ? '1' : '0.55'};">
        <div style="font-size:12.5px;color:var(--text);display:flex;align-items:center;gap:6px;">
          <span style="width:5px;height:5px;border-radius:50%;background:${isEnabled ? '#10b981' : '#6b7280'};display:inline-block;"></span>
          <span>${esc(modelObj.name)}</span>
          ${!isConfigured ? `<span style="font-size:10px;color:var(--text-muted);">(no backend key)</span>` : ""}
        </div>
        <label class="koda-toggle-label" style="display:inline-flex;align-items:center;cursor:${isConfigured ? 'pointer' : 'not-allowed'};opacity:${isConfigured ? '1' : '0.5'};margin:0;" title="${isConfigured ? 'Enable or disable model' : 'Server API key not configured'}">
          <input type="checkbox" data-action="toggle-model-enabled" data-model-id="${esc(modelObj.id)}" ${isEnabled ? "checked" : ""} ${isConfigured ? "" : "disabled"} style="position:absolute;opacity:0;pointer-events:none;" />
          <span class="koda-toggle-slider" style="display:inline-block;width:34px;height:20px;background:${isEnabled ? 'var(--text, #fff)' : 'rgba(255,255,255,0.15)'};border-radius:999px;position:relative;transition:background 0.2s ease;">
            <span style="position:absolute;top:2px;left:${isEnabled ? '16px' : '2px'};width:16px;height:16px;border-radius:50%;background:${isEnabled ? '#000' : '#fff'};transition:left 0.2s ease;"></span>
          </span>
        </label>
      </div>`;
  }).join("");

  return `
  <div class="provider-card" style="background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;padding:16px;margin-bottom:12px;">
    <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
      <div style="display:flex;align-items:center;gap:10px;">
        <div style="width:32px;height:32px;border-radius:8px;background:rgba(255,255,255,0.08);display:flex;align-items:center;justify-content:center;font-weight:700;font-size:14px;color:var(--text);">
          ${name.charAt(0)}
        </div>
        <div>
          <strong style="font-size:14px;color:var(--text);display:block;">${esc(name)}</strong>
          <span style="font-size:11px;color:var(--text-muted);">${esc(category)}</span>
        </div>
      </div>
      <div>
        ${renderStatusBadge({ status, text: badgeText })}
      </div>
    </div>

    <!-- Models List with Enable/Disable -->
    <div style="margin:10px 0;background:rgba(0,0,0,0.2);border-radius:8px;padding:8px 12px;">
      <div style="font-size:11px;color:var(--text-muted);text-transform:uppercase;letter-spacing:0.5px;margin-bottom:4px;font-family:var(--font-mono);">
        Available Models (${models.length})
      </div>
      ${modelItemsHTML}
    </div>

    <div style="display:flex;align-items:center;justify-content:space-between;border-top:1px solid rgba(255,255,255,0.06);padding-top:10px;margin-top:10px;flex-wrap:wrap;gap:10px;">
      <div style="font-size:12px;color:var(--text-muted);">
        Default Model: <strong style="color:var(--text);">${esc(defaultModel || (typeof models[0] === 'string' ? models[0] : models[0]?.name) || "Default")}</strong>
      </div>
      <div style="display:flex;gap:8px;">
        ${onTest ? `<button type="button" class="btn btn-secondary" data-action="test-provider-connection" data-provider-id="${esc(id)}" style="font-size:11.5px;padding:4px 10px;">Check Status</button>` : ''}
      </div>
    </div>
  </div>`;
}

export function renderIntegrationCard({ id, name, category, status, badgeText, account, lastSync, permissions = [] }) {
  const isComingSoon = status === "coming_soon";
  return `
  <div class="integration-card" style="background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;padding:16px;margin-bottom:12px;opacity:${isComingSoon ? '0.7' : '1'};">
    <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
      <div style="display:flex;align-items:center;gap:10px;">
        <div style="width:32px;height:32px;border-radius:8px;background:rgba(255,255,255,0.06);display:flex;align-items:center;justify-content:center;font-weight:700;font-size:13px;color:var(--text);">
          ${name.slice(0, 2).toUpperCase()}
        </div>
        <div>
          <strong style="font-size:14px;color:var(--text);display:block;">${esc(name)}</strong>
          <span style="font-size:11px;color:var(--text-muted);">${esc(category)}</span>
        </div>
      </div>
      <div>
        ${renderStatusBadge({ status, text: badgeText })}
      </div>
    </div>

    <div style="font-size:12px;color:var(--text-muted);line-height:1.45;margin-bottom:10px;">
      ${account ? `<div>Identity: <strong style="color:var(--text);">${esc(account)}</strong></div>` : ''}
      ${lastSync ? `<div>Last Sync: <span>${esc(new Date(lastSync).toLocaleString())}</span></div>` : ''}
      ${permissions.length ? `<div>Scope: <span>${esc(permissions.join(", "))}</span></div>` : ''}
    </div>

    <div style="display:flex;justify-content:flex-end;border-top:1px solid rgba(255,255,255,0.06);padding-top:10px;">
      ${isComingSoon 
        ? `<span style="font-size:11.5px;color:var(--text-muted);font-style:italic;">Coming soon in next release</span>`
        : status === 'connected'
          ? `<div style="display:flex;gap:8px;">
               <button type="button" class="btn btn-secondary" data-action="reconnect-integration" data-integration-id="${esc(id)}" style="font-size:11.5px;padding:4px 10px;">Reconnect</button>
               <button type="button" class="btn btn-secondary" data-action="disconnect-integration" data-integration-id="${esc(id)}" style="font-size:11.5px;padding:4px 10px;color:#ef4444;">Disconnect</button>
             </div>`
          : `<button type="button" class="btn btn-secondary" data-action="connect-integration" data-integration-id="${esc(id)}" style="font-size:11.5px;padding:4px 10px;">Connect</button>`}
    </div>
  </div>`;
}

// ─── 2. Section Component Definitions ─────────────────────────────────────────

export const SECTIONS_METADATA = [
  { id: "account", title: "Account & Profile", desc: "Manage your operator credentials, regional preferences, and session identity.", icon: "user" },
  { id: "appearance", title: "Appearance & Personalization", desc: "Themes, typography, accent colors, layout density, and real-time canvas styling.", icon: "palette" },
  { id: "ai", title: "AI & Model Settings", desc: "Intelligent dispatch, fallback hierarchy, reasoning effort, and provider governance.", icon: "cpu" },
  { id: "automation", title: "Automation & Workflows", desc: "Task decomposition rules, approval gates, concurrency limits, and retry policies.", icon: "workflow" },
  { id: "integrations", title: "Integrations & Connected Apps", desc: "Workspace connectors, local file system boundaries, and local Ollama nodes.", icon: "link" },
  { id: "privacy", title: "Privacy & Security", desc: "Two-factor authentication, provider disclosure pre-flight, and data retention policies.", icon: "shield" },
  { id: "notifications", title: "Notifications", desc: "Alert thresholds, digest frequency, desktop notifications, and event triggers.", icon: "bell" },
  { id: "workspace", title: "Projects & Workspace", desc: "Default directories, task templates, context snapshots, and team roles.", icon: "folder" },
  { id: "memory", title: "Memory & Context", desc: "Persistent project memory ledger, context token bounds, and isolation policies.", icon: "brain" },
  { id: "developer", title: "Developer Settings", desc: "Backend runtime connection, live health probes, server provider status, and diagnostics.", icon: "code" },
  { id: "usage", title: "AiRouter & API Keys", desc: "Connect your AiRouter API key or direct provider keys for task-based model routing.", icon: "chart" },
  { id: "help", title: "Help, About & Support", desc: "Version ledger, open-source licenses, system diagnostic audits, and updates.", icon: "help" },
];

export function renderSectionContent(sectionId, s) {
  switch (sectionId) {
    case "account": return renderAccountSection(s);
    case "appearance": return renderAppearanceSection(s);
    case "ai": return renderAISection(s);
    case "automation": return renderAutomationSection(s);
    case "integrations": return renderIntegrationsSection(s);
    case "privacy": return renderPrivacySection(s);
    case "notifications": return renderNotificationsSection(s);
    case "workspace": return renderWorkspaceSection(s);
    case "memory": return renderMemorySection(s);
    case "developer": return renderDeveloperSection(s);
    case "usage": return renderUsageSection(s);
    case "help": return renderHelpSection(s);
    default: return `<p>Section not found.</p>`;
  }
}

// ── Section 1: Account & Profile
function renderAccountSection(s) {
  const acct = s.account || {};
  const nativeUi = (typeof window !== "undefined" && window.__koda_native_ui) || { mode: "entry", email: "", error: "", notice: "", loading: false };
  const authBoot = (typeof window !== "undefined" && window.__koda_auth_bootstrap) || {};
  const nAuth = authBoot.nativeAuth || {};
  const gAuth = authBoot.googleAuth || {};

  const isNative = !!(nAuth.authenticated && nAuth.user) || acct.loginMethod === "koda_native";
  const isGoogle = !isNative && (!!(gAuth.authenticated && gAuth.user) || !!acct.googleConnected);
  const isConnected = isNative || isGoogle;
  const emailVerified = isNative ? !!(nAuth.user ? nAuth.user.emailVerified : acct.emailVerified) : true;
  const canonicalRequired = !!nAuth.canonicalBackendRequired;
  const googleConfigured = !!gAuth.configured;
  const emailConfigured = !!nAuth.emailProviderConfigured;

  const inputStyle = "width:100%;box-sizing:border-box;padding:10px 14px;border-radius:10px;border:1px solid var(--panel-border);background:var(--bg, #000);color:var(--text);font-family:var(--font-mono);font-size:13px;";
  const labelStyle = "display:block;font-size:11px;font-family:var(--font-mono);color:var(--text-muted);text-transform:uppercase;letter-spacing:0.04em;margin-bottom:4px;";
  const pillInputStyle = "width:100%;box-sizing:border-box;height:44px;padding:0 18px;border-radius:9999px;border:1px solid var(--panel-border);background:rgba(0,0,0,0.35);color:var(--text);font-family:inherit;font-size:14px;outline:none;";
  const primaryPillBtn = "width:100%;height:44px;border-radius:9999px;border:none;background:#ffffff;color:#000000;font-size:14px;font-weight:600;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;";
  const outlinePillBtn = "width:100%;height:44px;border-radius:9999px;border:1px solid var(--panel-border);background:transparent;color:var(--text);font-size:14px;font-weight:500;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:10px;";
  const googleSvg = `<svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>`;
  const backendNotice = canonicalRequired ? `
    <div style="padding:10px 12px;border-radius:10px;border:1px solid rgba(245,158,11,0.35);background:rgba(245,158,11,0.08);color:#fbbf24;font-size:12px;line-height:1.45;">
      Canonical Koda Go backend is not connected yet. <a href="/settings/developer" data-nav-section="developer" style="color:#fff;text-decoration:underline;">Configure backend URL</a> to sign in or register.
    </div>` : "";

  return `
  <div class="settings-group">
    ${isConnected ? `
      <!-- Signed In Profile Card -->
      <div class="settings-avatar-card" style="display:flex;align-items:center;gap:18px;margin-bottom:24px;padding:18px 20px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:12px;">
        ${acct.avatarUrl ? `
          <img src="${esc(acct.avatarUrl)}" alt="Avatar" id="profile-avatar-img" style="width:58px;height:58px;border-radius:50%;object-fit:cover;border:2px solid var(--line);flex-shrink:0;">
        ` : `
          <div id="profile-avatar-fallback" style="width:58px;height:58px;border-radius:50%;background:rgba(255,255,255,0.1);display:flex;align-items:center;justify-content:center;font-size:22px;font-weight:700;color:var(--text);border:2px solid var(--line);flex-shrink:0;">
            ${esc((acct.displayName || acct.email || "U").charAt(0).toUpperCase())}
          </div>
        `}
        <div style="flex:1;min-width:0;">
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <div style="font-weight:700;font-size:16px;color:var(--text);">${esc(acct.displayName || nAuth.user?.displayName || nAuth.user?.email || "User")}</div>
            ${isNative ? `
              <span style="display:inline-flex;align-items:center;gap:5px;font-size:11px;padding:2px 8px;border-radius:12px;background:rgba(255,255,255,0.08);color:var(--text);border:1px solid var(--panel-border);font-weight:600;font-family:var(--font-mono);">
                Koda Account
              </span>
              <span style="display:inline-flex;align-items:center;gap:5px;font-size:11px;padding:2px 8px;border-radius:12px;border:1px solid ${emailVerified ? "rgba(34,197,94,0.35)" : "var(--panel-border)"};color:${emailVerified ? "#22c55e" : "var(--text-muted)"};font-family:var(--font-mono);">
                ${emailVerified ? "Verified" : "Unverified"}
              </span>
            ` : `
              <span style="display:inline-flex;align-items:center;gap:5px;font-size:11px;padding:2px 8px;border-radius:12px;background:rgba(34,197,94,0.12);color:#22c55e;border:1px solid rgba(34,197,94,0.3);font-weight:500;">
                <span style="width:6px;height:6px;border-radius:50%;background:#22c55e;"></span>
                Google Account Connected
              </span>
            `}
          </div>
          <div style="font-size:12px;color:var(--text-muted);font-family:var(--font-mono);margin-top:2px;">${esc(acct.email || nAuth.user?.email || acct.googleEmail)}</div>
          <div class="settings-avatar-card-actions" style="display:flex;gap:8px;margin-top:10px;flex-wrap:wrap;">
            <input type="file" id="avatar-file-input" accept="image/*" style="display:none;" />
            <button type="button" class="btn btn-secondary" data-action="upload-avatar-click" style="font-size:11px;padding:4px 12px;cursor:pointer;">Upload Avatar</button>
            <button type="button" class="btn btn-secondary" data-action="remove-avatar-click" style="font-size:11px;padding:4px 10px;cursor:pointer;color:var(--text-muted);">Remove</button>
            <button type="button" class="btn btn-secondary" data-action="log-out-account" style="font-size:11px;padding:4px 12px;cursor:pointer;color:#ef4444;border-color:rgba(239,68,68,0.35);font-weight:600;">Log Out</button>
          </div>
        </div>
      </div>

      ${isNative && !emailVerified ? `
        <div style="margin-bottom:24px;padding:16px 18px;border:1px solid var(--panel-border);border-radius:10px;background:rgba(255,255,255,0.02);display:flex;flex-direction:column;gap:10px;">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;">
            <div>
              <div style="font-size:13.5px;font-weight:700;color:var(--text);">Email Verification</div>
              <div style="font-size:12px;color:var(--text-muted);">Verify your email ownership or paste a verification token below.</div>
            </div>
            <button type="button" class="btn btn-secondary" data-action="settings-request-email-verify" style="font-size:12px;padding:6px 12px;">Resend Verification Email</button>
          </div>
          ${nativeUi.error ? `<div style="font-size:12px;color:#f87171;">${esc(nativeUi.error)}</div>` : ""}
          ${nativeUi.notice ? `<div style="font-size:12px;color:var(--text);">${esc(nativeUi.notice)}</div>` : ""}
          <div style="display:flex;gap:8px;flex-wrap:wrap;">
            <input id="settings-verify-token" type="text" placeholder="Paste single-use verification token" style="${inputStyle}flex:1;min-width:200px;" />
            <button type="button" class="btn btn-primary" data-action="settings-confirm-email-verify" style="font-size:12px;padding:8px 14px;font-weight:600;">Verify Email</button>
          </div>
        </div>
      ` : ""}
    ` : `
      <!-- Logged Out: Canonical Go ChatGPT-Style Log in or sign up Card -->
      <div class="settings-auth-hero-card" style="max-width:420px;margin:0 auto 28px;padding:28px 26px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:18px;display:flex;flex-direction:column;gap:14px;">
        ${nativeUi.mode === "password" ? `
          <div style="text-align:center;">
            <img src="/icon.png" alt="Koda" width="36" height="36" style="width:36px;height:36px;border-radius:9px;display:block;margin:0 auto 12px;object-fit:cover;" />
            <h3 style="font-size:20px;font-weight:700;color:var(--text);margin:0 0 4px;">Enter your password</h3>
            <p style="font-size:12.5px;color:var(--text-muted);margin:0;">${esc(nativeUi.email || "Sign in to your Koda account")}</p>
          </div>
          ${backendNotice}
          ${nativeUi.error ? `<div role="alert" style="padding:9px 12px;border-radius:10px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(nativeUi.error)}</div>` : ""}
          ${!nativeUi.email ? `<input id="settings-auth-email" type="email" placeholder="Email address" style="${pillInputStyle}" />` : ""}
          <input id="settings-auth-password" type="password" placeholder="Password" style="${pillInputStyle}" />
          <button type="button" data-action="settings-submit-login" ${nativeUi.loading ? "disabled" : ""} style="${primaryPillBtn}">${nativeUi.loading ? "Signing in…" : "Continue"}</button>
          <div style="display:flex;justify-content:space-between;">
            <button type="button" data-action="settings-native-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="settings-native-mode" data-mode="forgot" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Forgot password?</button>
          </div>
          <button type="button" data-action="settings-native-mode" data-mode="signup" style="background:none;border:none;color:var(--text-muted);font-size:12.5px;cursor:pointer;">
            Don’t have an account? <span style="color:var(--text);text-decoration:underline;">Sign up</span>
          </button>
        ` : nativeUi.mode === "signup" ? `
          <div style="text-align:center;">
            <img src="/icon.png" alt="Koda" width="36" height="36" style="width:36px;height:36px;border-radius:9px;display:block;margin:0 auto 12px;object-fit:cover;" />
            <h3 style="font-size:21px;font-weight:700;color:var(--text);margin:0 0 6px;">Create your account</h3>
            <p style="font-size:13px;color:var(--text-muted);margin:0;">Set your Koda email and password.</p>
          </div>
          ${backendNotice}
          ${nativeUi.error ? `<div role="alert" style="padding:9px 12px;border-radius:10px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(nativeUi.error)}</div>` : ""}
          <input id="settings-auth-name" type="text" placeholder="Full name (optional)" style="${pillInputStyle}" />
          <input id="settings-auth-email" type="email" value="${esc(nativeUi.email || "")}" placeholder="Email address" style="${pillInputStyle}" />
          <input id="settings-auth-password" type="password" autocomplete="new-password" placeholder="Password (8+ characters)" style="${pillInputStyle}" />
          <input id="settings-auth-password-confirm" type="password" autocomplete="new-password" placeholder="Confirm password" style="${pillInputStyle}" />
          <button type="button" data-action="settings-submit-register" ${nativeUi.loading ? "disabled" : ""} style="${primaryPillBtn}">${nativeUi.loading ? "Creating account…" : "Create Koda Account"}</button>
          <div style="display:flex;justify-content:space-between;">
            <button type="button" data-action="settings-native-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="settings-native-mode" data-mode="password" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Sign in instead</button>
          </div>
        ` : nativeUi.mode === "forgot" ? `
          <h3 style="font-size:18px;font-weight:700;color:var(--text);margin:0;">Reset your password</h3>
          ${!emailConfigured ? `<div style="padding:8px 10px;border-radius:8px;border:1px solid var(--panel-border);background:rgba(255,255,255,0.03);font-size:11.5px;color:var(--text-muted);">Email delivery is not configured on this backend.</div>` : ""}
          ${nativeUi.error ? `<div role="alert" style="padding:8px 10px;border-radius:8px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(nativeUi.error)}</div>` : ""}
          ${nativeUi.notice ? `<div role="status" style="padding:8px 10px;border-radius:8px;border:1px solid var(--panel-border);background:rgba(255,255,255,0.04);color:var(--text);font-size:12px;">${esc(nativeUi.notice)}</div>` : ""}
          <input id="settings-reset-email" type="email" value="${esc(nativeUi.email || "")}" placeholder="Email address" style="${pillInputStyle}" />
          <button type="button" data-action="settings-submit-reset-req" style="${primaryPillBtn}">Send Reset Instructions</button>
          <div style="display:flex;justify-content:space-between;">
            <button type="button" data-action="settings-native-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="settings-native-mode" data-mode="reset" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Have a token?</button>
          </div>
        ` : nativeUi.mode === "reset" ? `
          <h3 style="font-size:18px;font-weight:700;color:var(--text);margin:0;">Set new password</h3>
          ${nativeUi.error ? `<div role="alert" style="padding:8px 10px;border-radius:8px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(nativeUi.error)}</div>` : ""}
          <input id="settings-reset-token" type="text" placeholder="Paste single-use reset token" style="${inputStyle}" />
          <input id="settings-new-password" type="password" placeholder="New password (8+ chars)" style="${inputStyle}" />
          <button type="button" data-action="settings-submit-reset-confirm" style="${primaryPillBtn}">Confirm Password Reset</button>
          <button type="button" data-action="settings-native-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;">Back</button>
        ` : `
          <div style="text-align:center;margin-bottom:4px;">
            <img src="/icon.png" alt="Koda" width="36" height="36" style="width:36px;height:36px;border-radius:9px;display:block;margin:0 auto 12px;object-fit:cover;" />
            <h3 style="font-size:22px;font-weight:700;color:var(--text);margin:0 0 6px;">Log in or sign up</h3>
            <p style="font-size:13px;color:var(--text-muted);margin:0;line-height:1.45;">You’ll get smarter responses and can upload files, images, and more.</p>
          </div>
          ${backendNotice}
          ${nativeUi.error ? `<div role="alert" style="padding:9px 12px;border-radius:10px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(nativeUi.error)}</div>` : ""}
          ${nativeUi.notice ? `<div role="status" style="padding:9px 12px;border-radius:10px;border:1px solid var(--panel-border);background:rgba(255,255,255,0.04);color:var(--text);font-size:12px;">${esc(nativeUi.notice)}</div>` : ""}
          ${googleConfigured ? `
            <button type="button" data-action="connect-google-account" style="${outlinePillBtn}">
              ${googleSvg}
              <span>Continue with Google</span>
            </button>
            <div style="display:flex;align-items:center;gap:12px;margin:2px 0;">
              <div style="flex:1;height:1px;background:var(--panel-border);"></div>
              <span style="font-size:11px;font-weight:600;color:var(--text-muted);letter-spacing:0.06em;">OR</span>
              <div style="flex:1;height:1px;background:var(--panel-border);"></div>
            </div>
          ` : ""}
          <input id="settings-auth-email" type="email" value="${esc(nativeUi.email || "")}" placeholder="Email address" style="${pillInputStyle}" />
          <button type="button" data-action="settings-email-continue" style="${primaryPillBtn}">Continue</button>
          <button type="button" data-action="settings-native-mode" data-mode="signup" style="background:none;border:none;color:var(--text-muted);font-size:12.5px;cursor:pointer;padding:2px;">
            New to Koda? <span style="color:var(--text);text-decoration:underline;">Create an account</span>
          </button>
        `}
        <div style="text-align:center;font-size:11.5px;color:var(--text-muted);margin-top:4px;">
          <a href="/terms" target="_blank" style="color:var(--text-muted);text-decoration:underline;">Terms of Use</a>
          <span style="margin:0 8px;">|</span>
          <a href="/privacy" target="_blank" style="color:var(--text-muted);text-decoration:underline;">Privacy Policy</a>
        </div>
      </div>
    `}

    ${isConnected ? `
      ${renderSettingRow({
        label: "Display Name",
        helper: "Your public handle displayed on multi-agent debate turns and workspace snapshots.",
        control: renderTextInput({ id: "acct-disp-name", section: "account", key: "displayName", value: acct.displayName || "", placeholder: "Your name" })
      })}

      ${renderSettingRow({
        label: "Email Address",
        helper: isNative ? "Primary Koda account email address." : "Verified Google identity email.",
        control: `<span style="font-family:var(--font-mono);font-size:13px;color:var(--text);">${esc(acct.email || nAuth.user?.email || acct.googleEmail)}</span>`
      })}

      ${renderSettingRow({
        label: "Account Creation Date",
        helper: "Genesis timestamp when your profile was registered.",
        control: `<span style="font-family:var(--font-mono);font-size:12px;color:var(--text-muted);">${esc(new Date(nAuth.user?.createdAt || acct.createdAt).toLocaleDateString())}</span>`
      })}
    ` : ''}

    ${renderSettingRow({
      label: "Language",
      helper: "Preferred language for workspace UI and default assistant replies.",
      control: renderSelect({
        id: "acct-lang",
        section: "account",
        key: "language",
        value: acct.language,
        options: [
          { value: "en-US", label: "English (United States)" },
          { value: "en-GB", label: "English (United Kingdom)" },
          { value: "es-ES", label: "Spanish (Español)" },
          { value: "fr-FR", label: "French (Français)" },
          { value: "de-DE", label: "German (Deutsch)" },
          { value: "ja-JP", label: "Japanese (日本語)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Region & Timezone",
      helper: "Used for formatting timestamps and scheduling periodic workflow automation.",
      control: renderSelect({
        id: "acct-tz",
        section: "account",
        key: "timezone",
        value: acct.timezone,
        options: [
          { value: "UTC", label: "UTC (Coordinated Universal Time)" },
          { value: "America/New_York", label: "Eastern Time (US / Canada)" },
          { value: "America/Los_Angeles", label: "Pacific Time (US / Canada)" },
          { value: "Europe/London", label: "London / GMT" },
          { value: "Asia/Kolkata", label: "India Standard Time (IST)" },
          { value: "Asia/Tokyo", label: "Japan Standard Time (JST)" }
        ]
      })
    })}

    ${isConnected ? `
      <div style="margin-top:28px;padding-top:20px;border-top:1px solid rgba(255,255,255,0.1);">
        <h4 style="font-size:14px;color:#ef4444;margin:0 0 8px;">Danger Zone</h4>
        <div style="display:flex;gap:12px;flex-wrap:wrap;">
          <button type="button" class="btn btn-secondary" data-action="sign-out-all-devices" style="font-size:12px;padding:6px 14px;">Sign Out of All Devices</button>
        </div>
      </div>
    ` : ''}
  </div>`;
}
// ── Section 2: Appearance & Personalization
function renderAppearanceSection(s) {
  const app = s.appearance || {};
  return `
  <div class="settings-group">
    <!-- Live Preview Canvas -->
    <div style="margin-bottom:24px;padding:16px;background:var(--panel);border:1.5px solid var(--panel-border);border-radius:12px;">
      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
        <span style="font-size:11px;font-family:var(--font-mono);color:var(--text-muted);text-transform:uppercase;letter-spacing:0.04em;">Live Preview Canvas</span>
        <span class="badge" style="font-size:10px;padding:2px 6px;border-radius:4px;background:rgba(255,255,255,0.08);">Real-time</span>
      </div>
      <div style="padding:14px;background:var(--user-msg-bg);border:1px solid var(--user-msg-border);border-radius:8px;margin-bottom:10px;">
        <div style="font-size:11px;color:var(--text-muted);margin-bottom:4px;font-family:var(--font-mono);">Operator &middot; Just now</div>
        <div style="font-size:13.5px;color:var(--text);line-height:1.4;">Refactor the multi-provider consensus loop to support streaming diffs.</div>
      </div>
      <div style="padding:14px;background:var(--assistant-msg-bg);border:1px solid var(--assistant-msg-border);border-radius:8px;">
        <div style="display:flex;align-items:center;gap:6px;margin-bottom:4px;">
          <span style="width:6px;height:6px;border-radius:50%;background:var(--accent-primary, #fff);"></span>
          <span style="font-size:11px;font-weight:600;color:var(--text);font-family:var(--font-mono);">Koda AI</span>
        </div>
        <div style="font-size:13.5px;color:var(--text);line-height:1.4;">Changes applied live across the workspace. Typography, accents, and density update instantly.</div>
      </div>
    </div>

    ${renderSettingRow({
      label: "Interface Theme",
      helper: "Select your preferred contrast scheme. Pure black dark mode or crisp paper light mode.",
      control: renderSegmentedControl({
        id: "app-theme",
        section: "appearance",
        key: "theme",
        value: app.theme,
        options: [
          { value: "dark", label: "Dark" },
          { value: "light", label: "Light" },
          { value: "system", label: "System" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Accent Color",
      helper: "Primary highlight hue used for active tabs, status indicators, and key stamps.",
      control: renderSelect({
        id: "app-accent",
        section: "appearance",
        key: "accentColor",
        value: app.accentColor,
        options: [
          { value: "silver", label: "Monochrome Silver (#e7e9ee)" },
          { value: "kiln", label: "Burnt Kiln Vermilion (#D9411E)" },
          { value: "moss", label: "Forest Moss Green (#3F5B3A)" },
          { value: "ochre", label: "Warm Ochre Gold (#C9962B)" },
          { value: "cyan", label: "Electric Cyan (#00d2ff)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Interface Density",
      helper: "Compact mode packs more context on screen; comfortable mode increases breathing room.",
      control: renderSegmentedControl({
        id: "app-density",
        section: "appearance",
        key: "density",
        value: app.density,
        options: [
          { value: "comfortable", label: "Comfortable" },
          { value: "compact", label: "Compact" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Font Size",
      helper: "Base scaling for chat feed, code blocks, and workspace inspector.",
      control: renderSelect({
        id: "app-font-size",
        section: "appearance",
        key: "fontSize",
        value: String(app.fontSize),
        options: [
          { value: "13", label: "Small (13px)" },
          { value: "14", label: "Medium (14px - Default)" },
          { value: "16", label: "Large (16px)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Font Family",
      helper: "Display and body typeface engine.",
      control: renderSelect({
        id: "app-font-family",
        section: "appearance",
        key: "fontFamily",
        value: app.fontFamily,
        options: [
          { value: "Bricolage Grotesque", label: "Bricolage Grotesque (Geometric Display)" },
          { value: "Inter", label: "Inter / System Sans" },
          { value: "IBM Plex Mono", label: "IBM Plex Mono (Monospace Engine)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Sidebar Position & State",
      helper: "Controls navigation rail layout on desktop displays.",
      control: renderSelect({
        id: "app-sidebar-pos",
        section: "appearance",
        key: "sidebarPosition",
        value: app.sidebarPosition,
        options: [
          { value: "left", label: "Left Dock (Standard)" },
          { value: "right", label: "Right Dock" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Animations & Motion",
      helper: "Smooth transitions or instant snaps. Reduced motion honors accessibility preferences.",
      control: renderSegmentedControl({
        id: "app-animations",
        section: "appearance",
        key: "animations",
        value: app.animations,
        options: [
          { value: "on", label: "On" },
          { value: "reduced", label: "Reduced" },
          { value: "off", label: "Off" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Background Customization",
      helper: "Workspace backdrop treatment behind the conversation feed.",
      control: renderSelect({
        id: "app-bg-style",
        section: "appearance",
        key: "backgroundStyle",
        value: app.backgroundStyle,
        options: [
          { value: "pure_black", label: "Pure Pitch Black (#000000)" },
          { value: "ambient", label: "Subtle Ambient Glow" },
          { value: "video", label: "Kinetic Video Shader" },
          { value: "grid", label: "Architectural Grid Lines" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Chat Bubble Style",
      helper: "Visual border treatment for turns in the ledger.",
      control: renderSegmentedControl({
        id: "app-bubble-style",
        section: "appearance",
        key: "chatBubbleStyle",
        value: app.chatBubbleStyle,
        options: [
          { value: "cards", label: "Cards" },
          { value: "minimal", label: "Minimal" },
          { value: "bubbles", label: "Bubbles" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Conversation Width",
      helper: "Maximum container width for the central reading column.",
      control: renderSelect({
        id: "app-msg-width",
        section: "appearance",
        key: "messageWidth",
        value: app.messageWidth,
        options: [
          { value: "narrow", label: "Narrow (680px)" },
          { value: "standard", label: "Standard (820px)" },
          { value: "wide", label: "Wide (1040px)" },
          { value: "full", label: "Full Fluid Width" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Code Syntax Theme",
      helper: "Syntax coloring for code blocks, terminal diffs, and JSON logs.",
      control: renderSelect({
        id: "app-code-theme",
        section: "appearance",
        key: "codeTheme",
        value: app.codeTheme,
        options: [
          { value: "koda-dark", label: "Koda High Contrast Monochrome" },
          { value: "dracula", label: "Dracula Purple" },
          { value: "github-dark", label: "GitHub Dark Dimmed" },
          { value: "one-dark", label: "One Dark Pro" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Date & Time Format",
      helper: "Timestamp display style in turn headers and session evidence cards.",
      control: renderSelect({
        id: "app-time-format",
        section: "appearance",
        key: "timeFormat",
        value: app.timeFormat,
        options: [
          { value: "12h", label: "12-hour AM/PM (e.g. 02:45 PM)" },
          { value: "24h", label: "24-hour Military (e.g. 14:45)" }
        ]
      })
    })}
  </div>`;
}

// ── Section 3: AI & Model Settings
function renderAISettings(s) {
  const ai = s.ai || {};
  const enabledModels = Array.isArray(ai.enabledModels) ? ai.enabledModels : [];
  const isManual = ai.routingMode === "manual";
  const execModels = Array.isArray(s.executableModels) ? s.executableModels : [];

  const metaCatalog = {
    meta: { name: "Meta AI (Llama)", category: "High-Speed Reasoning & General Intelligence", defaultModel: "Llama 3.3 70B Versatile" },
    openai: { name: "OpenAI", category: "Frontier Reasoning & Code Synthesis", defaultModel: "GPT-4o" },
    anthropic: { name: "Anthropic", category: "Complex Code Synthesis & Architecture", defaultModel: "Claude 3.7 Sonnet" },
    gemini: { name: "Google Gemini", category: "Multimodal Analysis & Long Context", defaultModel: "Gemini 2.0 Flash" },
    perplexity: { name: "Perplexity AI", category: "Real-Time Web Search & Citation", defaultModel: "Sonar Pro" },
    deepseek: { name: "DeepSeek", category: "Open Weights & Deep Logic", defaultModel: "DeepSeek R1" },
  };

  const grouped = {};
  for (const m of execModels) {
    const pid = (m.providerId || "").toLowerCase();
    if (!grouped[pid]) grouped[pid] = [];
    grouped[pid].push({
      id: m.key,
      name: m.displayName || m.modelId,
      configured: !!m.configured,
    });
  }

  const order = ["meta", "openai", "anthropic", "gemini", "perplexity", "deepseek"];
  const providerCards = order
    .filter(pid => grouped[pid] && grouped[pid].length > 0)
    .sort((a, b) => {
      const aConf = grouped[a].some(m => m.configured) ? 0 : 1;
      const bConf = grouped[b].some(m => m.configured) ? 0 : 1;
      return aConf - bConf;
    })
    .map(pid => {
      const info = metaCatalog[pid] || { name: pid.toUpperCase(), category: "Managed Backend Provider", defaultModel: grouped[pid][0]?.name || "" };
      const models = grouped[pid];
      const anyConfigured = models.some(m => m.configured);
      return {
        id: pid,
        name: info.name,
        category: info.category,
        status: anyConfigured ? "connected" : "disconnected",
        badgeText: anyConfigured ? "Configured on Server" : "Unavailable (No Server Key)",
        models,
        defaultModel: (models.find(m => m.configured) || models[0])?.name || info.defaultModel,
      };
    });

  const enabledManualOptions = execModels
    .filter(m => m.executable && enabledModels.includes(m.key))
    .map(m => ({
      value: m.key,
      label: `${(metaCatalog[m.providerId]?.name || m.providerId)} — ${m.displayName || m.modelId}`,
    }));

  const modelsLoaded = typeof window !== "undefined" && !!window.__koda_models_loaded;
  const bootProviders = (typeof window !== "undefined" && Array.isArray(window.__koda_auth_bootstrap?.providers)) ? window.__koda_auth_bootstrap.providers : [];

  return `
  <div class="settings-group">
    <div style="margin-bottom:16px;">
      <h3 style="font-size:14px;font-weight:700;color:var(--text);margin:0 0 4px;">Managed Provider Fleet &amp; Model Preferences</h3>
      <p style="font-size:12px;color:var(--text-muted);margin:0;">Preferences are saved per authenticated account. Enable or disable backend-configured models for Auto routing and Manual selection.</p>
    </div>

    <div style="display:flex;flex-direction:column;gap:10px;margin-bottom:20px;">
      ${providerCards.length > 0 ? providerCards.map(p => renderProviderCard({
        ...p,
        enabledModels,
        onTest: true,
      })).join("") : (!modelsLoaded ? `
        <div style="padding:16px;background:rgba(255,255,255,0.02);border:1px solid var(--panel-border);border-radius:10px;font-size:12.5px;color:var(--text-muted);">
          Loading backend executable models…
        </div>
      ` : `
        <div style="padding:16px;background:rgba(255,255,255,0.02);border:1px solid var(--panel-border);border-radius:10px;">
          <div style="font-size:13px;font-weight:600;color:var(--text);margin-bottom:6px;">Backend Model Catalog Unavailable</div>
          <p style="font-size:12px;color:var(--text-muted);margin:0 0 12px;line-height:1.5;">
            No Go AI engine backend is currently connected (or you are browsing in standalone mode). Connect your Koda backend URL in Developer Settings to manage live server-side models.
          </p>
          ${bootProviders.length > 0 ? `
            <div style="display:flex;flex-wrap:wrap;gap:6px;margin-bottom:12px;">
              ${bootProviders.map(bp => `
                <span style="font-size:11px;font-family:var(--font-mono);padding:3px 8px;border-radius:5px;border:1px solid var(--panel-border);background:rgba(255,255,255,0.03);color:${bp.authConfigured ? '#10b981' : 'var(--text-muted)'};">
                  ${esc(bp.name || bp.id)} · ${bp.authConfigured ? 'Ready' : 'Unconfigured'}
                </span>
              `).join("")}
            </div>
          ` : ""}
          <a href="/settings/developer" data-nav-section="developer" class="btn btn-secondary" style="font-size:12px;padding:6px 12px;text-decoration:none;display:inline-flex;align-items:center;">Open Developer Settings</a>
        </div>
      `)}
    </div>

    ${renderSettingRow({
      label: "Model Routing Mode",
      helper: "Auto chooses the best enabled, affordable configured model automatically. Manual lets you pin an exact enabled model in the composer.",
      control: renderSegmentedControl({
        id: "ai-routing-mode",
        section: "ai",
        key: "routingMode",
        value: ai.routingMode || "auto",
        options: [
          { value: "auto", label: "Auto (Recommended)" },
          { value: "manual", label: "Manual" }
        ]
      })
    })}

    ${isManual ? renderSettingRow({
      label: "Preferred Manual Model",
      helper: "Select your default manual model. Only enabled models from configured backend providers appear here.",
      control: renderSelect({
        id: "ai-preferred-manual-model",
        section: "ai",
        key: "preferredManualModel",
        value: ai.preferredManualModel || enabledManualOptions[0]?.value || "",
        options: enabledManualOptions.length > 0 ? enabledManualOptions : [{ value: "", label: "No enabled configured models" }]
      })
    }) : ""}

    ${renderSettingRow({
      label: "Provider Transparency",
      helper: "Displays the exact provider and model chosen by Koda on every assistant turn.",
      control: renderToggle({
        id: "ai-provider-transparency",
        section: "ai",
        key: "providerTransparency",
        checked: ai.providerTransparency
      })
    })}

    ${renderSettingRow({
      label: "Pre-Dispatch Affordability Fallback (Auto Mode)",
      helper: "In Auto mode, selects a lower-cost enabled configured model if the primary choice exceeds remaining credits.",
      control: renderToggle({
        id: "ai-fallback-intel",
        section: "ai",
        key: "fallbackIntelligence",
        checked: ai.fallbackIntelligence
      })
    })}

    ${renderSettingRow({
      label: "Privacy-First Routing",
      helper: "Avoids unnecessary data exposure when prompts reference sensitive local credentials.",
      control: renderToggle({
        id: "ai-privacy-routing",
        section: "ai",
        key: "privacyFirstRouting",
        checked: ai.privacyFirstRouting
      })
    })}
  </div>`;
}

// ── Section 4: Automation & Workflows
function renderAISection(s) { return renderAISettings(s); }
function renderAutomationSection(s) {
  const auto = s.automation || {};
  const gates = auto.approvalGates || {};
  return `
  <div class="settings-group">
    ${renderSettingRow({
      label: "Master Execution Control",
      helper: "Global policy governing autonomous agent execution.",
      control: renderSelect({
        id: "auto-master",
        section: "automation",
        key: "masterControl",
        value: auto.masterControl,
        options: [
          { value: "ask_first", label: "Ask before executing (Recommended)" },
          { value: "auto_permitted", label: "Execute automatically when permitted" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Enable Automatic Workflows",
      helper: "Allows Koda to assemble and trigger multi-step plans for complex requests.",
      control: renderToggle({
        id: "auto-enable",
        section: "automation",
        key: "enableAutoWorkflows",
        checked: auto.enableAutoWorkflows
      })
    })}

    ${renderSettingRow({
      label: "Automatic Task Decomposition",
      helper: "Deconstructs high-level objectives into granular atomic actions.",
      control: renderToggle({
        id: "auto-decomp",
        section: "automation",
        key: "autoTaskDecomposition",
        checked: auto.autoTaskDecomposition
      })
    })}

    ${renderSettingRow({
      label: "Max Workflow Steps",
      helper: "Ceiling on sequential actions an agent can take before requiring checkpoint review.",
      control: renderSlider({
        id: "auto-max-steps",
        section: "automation",
        key: "maxSteps",
        value: auto.maxSteps,
        min: 1,
        max: 20,
        unit: " steps"
      })
    })}

    ${renderSettingRow({
      label: "Max Parallel Tasks",
      helper: "Concurrency limit for simultaneous background worker subagents.",
      control: renderSlider({
        id: "auto-parallel",
        section: "automation",
        key: "maxParallelTasks",
        value: auto.maxParallelTasks,
        min: 1,
        max: 8,
        unit: " tasks"
      })
    })}

    ${renderSettingRow({
      label: "Workflow Timeout",
      helper: "Maximum execution window before an unverified workflow is paused.",
      control: renderSlider({
        id: "auto-timeout",
        section: "automation",
        key: "timeoutSeconds",
        value: auto.timeoutSeconds,
        min: 30,
        max: 300,
        step: 10,
        unit: "s"
      })
    })}

    <div style="margin-top:20px;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;">
      <h4 style="font-size:14px;color:var(--text);margin:0 0 4px;">Human Approval Gates</h4>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 16px;">Actions that require explicit operator approval before execution.</p>

      ${renderSettingRow({
        label: "Approval Required Before File Changes",
        helper: "Intercepts file writes, deletions, and workspace edits.",
        control: renderToggle({
          id: "gate-files",
          section: "automation",
          key: "approvalGates",
          subkey: "fileChanges",
          checked: gates.fileChanges
        })
      })}

      ${renderSettingRow({
        label: "Approval Required Before Tool Execution",
        helper: "Intercepts shell command runs, network requests, and external APIs.",
        control: renderToggle({
          id: "gate-tools",
          section: "automation",
          key: "approvalGates",
          subkey: "toolExecution",
          checked: gates.toolExecution
        })
      })}

      ${renderSettingRow({
        label: "Approval Required Before Deployment",
        helper: "Requires confirmation before triggering production or preview builds.",
        control: renderToggle({
          id: "gate-deploy",
          section: "automation",
          key: "approvalGates",
          subkey: "deployment",
          checked: gates.deployment
        })
      })}

      ${renderSettingRow({
        label: "Approval Required Before External Communications",
        helper: "Requires approval before dispatching emails, webhooks, or chat notifications.",
        control: renderToggle({
          id: "gate-comms",
          section: "automation",
          key: "approvalGates",
          subkey: "externalComms",
          checked: gates.externalComms
        })
      })}
    </div>

    ${renderSettingRow({
      label: "Failed-Workflow Handling",
      helper: "Protocol when an action fails or assertions cannot be validated.",
      control: renderSelect({
        id: "auto-fail-handle",
        section: "automation",
        key: "failedWorkflowHandling",
        value: auto.failedWorkflowHandling,
        options: [
          { value: "pause", label: "Pause for Operator Review" },
          { value: "rollback", label: "Rollback Changes Automatically" },
          { value: "continue", label: "Continue with Warning" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Automatic Recovery & Self-Healing",
      helper: "Attempts automated diagnostic recovery before notifying operator.",
      control: renderToggle({
        id: "auto-recovery",
        section: "automation",
        key: "autoRecovery",
        checked: auto.autoRecovery
      })
    })}
  </div>`;
}

// ── Section 5: Integrations & Connected Apps
function renderIntegrationsSection(s) {
  const integ = s.integrations || {};
  return `
  <div class="settings-group">
    <p style="font-size:12.5px;color:var(--text-muted);margin:0 0 20px;line-height:1.45;">
      Connect your development tools, cloud drives, and local model servers. Integrations not yet supported by your installation are accurately labeled as "Coming soon".
    </p>

    <!-- Supported integrations -->
    ${renderIntegrationCard({
      id: "local_fs",
      name: "Local File System",
      category: "Workspace Storage & Sandbox",
      status: "connected",
      badgeText: "Connected",
      account: "workspace://default",
      permissions: ["read", "write", "list", "bounded-audit"]
    })}

    ${renderIntegrationCard({
      id: "ollama",
      name: "Ollama / Local Inference Node",
      category: "Self-Hosted Open Weights (Llama, DeepSeek, Qwen)",
      status: integ.ollama?.connected ? "connected" : "disconnected",
      badgeText: integ.ollama?.connected ? "Connected" : "Disconnected",
      account: integ.ollama?.host || "http://127.0.0.1:11434"
    })}

    ${renderIntegrationCard({
      id: "github",
      name: "GitHub",
      category: "Version Control & Pull Requests",
      status: integ.github?.connected ? "connected" : "disconnected",
      badgeText: integ.github?.connected ? "Connected" : "Not connected",
      account: integ.github?.account || ""
    })}

    ${renderIntegrationCard({
      id: "gdrive",
      name: "Google Drive",
      category: "Cloud Document Access",
      status: integ.googleDrive?.connected ? "connected" : "disconnected",
      badgeText: integ.googleDrive?.connected ? "Connected" : "Not connected",
      account: integ.googleDrive?.account || ""
    })}

    <!-- Coming Soon Integrations (Strictly honest, no fake connection) -->
    ${renderIntegrationCard({
      id: "notion",
      name: "Notion",
      category: "Knowledge Base & Docs",
      status: "coming_soon",
      badgeText: "Coming soon"
    })}

    ${renderIntegrationCard({
      id: "slack",
      name: "Slack",
      category: "Team Chat & Notifications",
      status: "coming_soon",
      badgeText: "Coming soon"
    })}

    ${renderIntegrationCard({
      id: "discord",
      name: "Discord",
      category: "Community & Webhooks",
      status: "coming_soon",
      badgeText: "Coming soon"
    })}

    ${renderIntegrationCard({
      id: "gitlab",
      name: "GitLab",
      category: "CI/CD & Repository",
      status: "coming_soon",
      badgeText: "Coming soon"
    })}

    ${renderIntegrationCard({
      id: "msft",
      name: "Microsoft 365 / Graph",
      category: "Outlook & Office Sync",
      status: "coming_soon",
      badgeText: "Coming soon"
    })}
  </div>`;
}

// ── Section 6: Privacy & Security
function renderPrivacySection(s) {
  const priv = s.privacy || {};
  return `
  <div class="settings-group">
    ${renderSettingRow({
      label: "Two-Factor Authentication (2FA)",
      helper: "Require hardware key or authenticator code for workspace profile access.",
      control: renderToggle({
        id: "priv-2fa",
        section: "privacy",
        key: "twoFactorEnabled",
        checked: priv.twoFactorEnabled
      })
    })}

    ${renderSettingRow({
      label: "Session Expiration",
      helper: "Duration before inactive operator sessions are automatically locked.",
      control: renderSelect({
        id: "priv-session-exp",
        section: "privacy",
        key: "sessionExpiration",
        value: priv.sessionExpiration,
        options: [
          { value: "1h", label: "1 hour" },
          { value: "12h", label: "12 hours" },
          { value: "24h", label: "24 hours" },
          { value: "7d", label: "7 days (Recommended)" },
          { value: "30d", label: "30 days" },
          { value: "never", label: "Never expire" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Data Retention Policy",
      helper: "Automatic cleanup window for past conversation turns and trace history.",
      control: renderSelect({
        id: "priv-retention",
        section: "privacy",
        key: "dataRetentionDays",
        value: String(priv.dataRetentionDays),
        options: [
          { value: "7", label: "7 days" },
          { value: "30", label: "30 days" },
          { value: "90", label: "90 days (Default)" },
          { value: "365", label: "1 year" },
          { value: "-1", label: "Keep indefinitely" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Provider Disclosure Pre-Flight",
      helper: "Shows which AI provider will receive your prompt before transmission.",
      control: renderToggle({
        id: "priv-preflight",
        section: "privacy",
        key: "providerDisclosurePreflight",
        checked: priv.providerDisclosurePreflight
      })
    })}

    ${renderSettingRow({
      label: "Require Approval for Sensitive Prompts",
      helper: "Intercepts prompts containing keys, credentials, or PII before sending.",
      control: renderToggle({
        id: "priv-sensitive-prompt",
        section: "privacy",
        key: "requireApprovalSensitivePrompts",
        checked: priv.requireApprovalSensitivePrompts
      })
    })}

    ${renderSettingRow({
      label: "Tool Execution Approval Policy",
      helper: "Standard for security checks on tool execution requests.",
      control: renderSelect({
        id: "priv-tool-policy",
        section: "privacy",
        key: "toolApprovalPolicy",
        value: priv.toolApprovalPolicy,
        options: [
          { value: "strict", label: "Strict — Prompt for every execution" },
          { value: "prompt_category", label: "Category — Prompt for dangerous tools" },
          { value: "permissive", label: "Permissive — Auto-approve known safe tools" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Local Storage Engine",
      helper: "Underlying storage driver for encrypted settings and notes on your machine.",
      control: renderSelect({
        id: "priv-storage-engine",
        section: "privacy",
        key: "storageEngine",
        value: priv.storageEngine,
        options: [
          { value: "localStorage", label: "Browser LocalStorage (Fast & Standard)" },
          { value: "indexedDB", label: "IndexedDB (High Capacity)" },
          { value: "memory", label: "Ephemeral Memory Only (Zero Disk Trace)" }
        ]
      })
    })}

    <div style="margin-top:24px;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;">
      <h4 style="font-size:14px;color:var(--text);margin:0 0 6px;">Data Portability &amp; Cleanup</h4>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 14px;">Export or permanently purge your local workspace data.</p>
      <div style="display:flex;gap:12px;flex-wrap:wrap;">
        <button type="button" class="btn btn-secondary" data-action="export-project-data" style="font-size:12px;padding:6px 14px;">Export Workspace JSON</button>
        <button type="button" class="btn btn-secondary" data-action="delete-conversations-click" style="font-size:12px;padding:6px 14px;color:#ef4444;">Clear All Conversation History</button>
      </div>
    </div>
  </div>`;
}

// ── Section 7: Notifications
function renderNotificationsSection(s) {
  const notif = s.notifications || {};
  const trig = notif.triggers || {};
  return `
  <div class="settings-group">
    ${renderSettingRow({
      label: "Desktop Browser Notifications",
      helper: "Display system toasts when background agent tasks or workflows complete.",
      control: renderToggle({
        id: "notif-desktop",
        section: "notifications",
        key: "desktopEnabled",
        checked: notif.desktopEnabled
      })
    })}

    ${renderSettingRow({
      label: "Audio Sound Alerts",
      helper: "Play subtle acoustic feedback upon task completion or approval requests.",
      control: renderToggle({
        id: "notif-sound",
        section: "notifications",
        key: "soundEnabled",
        checked: notif.soundEnabled
      })
    })}

    ${renderSettingRow({
      label: "Sound Alert Volume",
      helper: "Volume level for task completion audio cues.",
      control: renderSlider({
        id: "notif-vol",
        section: "notifications",
        key: "volume",
        value: notif.volume,
        min: 0,
        max: 100,
        unit: "%"
      })
    })}

    ${renderSettingRow({
      label: "Notification Frequency / Digest",
      helper: "Frequency of batch summary reports.",
      control: renderSelect({
        id: "notif-freq",
        section: "notifications",
        key: "frequency",
        value: notif.frequency,
        options: [
          { value: "instant", label: "Instant (Real-time as events occur)" },
          { value: "hourly", label: "Hourly Digest" },
          { value: "daily", label: "Daily Summary" }
        ]
      })
    })}

    <div style="margin-top:20px;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;">
      <h4 style="font-size:14px;color:var(--text);margin:0 0 6px;">Event Triggers</h4>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 16px;">Select which events fire notifications.</p>

      ${renderSettingRow({
        label: "Workflow Completed",
        helper: "Triggered when an autonomous multi-step plan reaches success.",
        control: renderToggle({ id: "trig-wf-done", section: "notifications", key: "triggers", subkey: "workflowCompleted", checked: trig.workflowCompleted })
      })}

      ${renderSettingRow({
        label: "Workflow Failed",
        helper: "Triggered when an action halts or encounters an unhandled exception.",
        control: renderToggle({ id: "trig-wf-fail", section: "notifications", key: "triggers", subkey: "workflowFailed", checked: trig.workflowFailed })
      })}

      ${renderSettingRow({
        label: "Human Approval Required",
        helper: "Urgent notification when an agent pauses at a security checkpoint.",
        control: renderToggle({ id: "trig-approval", section: "notifications", key: "triggers", subkey: "approvalRequired", checked: trig.approvalRequired })
      })}

      ${renderSettingRow({
        label: "Provider Disconnected",
        helper: "Notifies if a cloud provider session expires or network fails.",
        control: renderToggle({ id: "trig-prov-disc", section: "notifications", key: "triggers", subkey: "providerDisconnected", checked: trig.providerDisconnected })
      })}
    </div>

    <div style="margin-top:16px;display:flex;justify-content:flex-end;">
      <button type="button" class="btn btn-secondary" data-action="test-notification" style="font-size:12px;padding:6px 14px;">Send Test Notification</button>
    </div>
  </div>`;
}

// ── Section 8: Projects & Workspace
function renderWorkspaceSection(s) {
  const ws = s.workspace || {};
  return `
  <div class="settings-group">
    ${renderSettingRow({
      label: "Default Active Project",
      helper: "Workspace folder loaded automatically upon starting Koda.",
      control: renderSelect({
        id: "ws-default-proj",
        section: "workspace",
        key: "defaultProject",
        value: ws.defaultProject,
        options: [
          { value: "proj_genesis01", label: "Genesis Core (proj_genesis01)" },
          { value: "proj_science", label: "Science Spectrum (proj_science)" },
          { value: "proj_scratch", label: "Scratch Playground (proj_scratch)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Default Task Priority",
      helper: "Initial scheduling priority assigned to newly created background tasks.",
      control: renderSelect({
        id: "ws-task-prio",
        section: "workspace",
        key: "defaultTaskPriority",
        value: ws.defaultTaskPriority,
        options: [
          { value: "low", label: "Low (Background Idle)" },
          { value: "normal", label: "Normal (Standard)" },
          { value: "high", label: "High (Foreground)" },
          { value: "urgent", label: "Urgent (Preemptive)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Project Starter Template",
      helper: "Initial prompt architecture and system rules applied to new project threads.",
      control: renderSelect({
        id: "ws-template",
        section: "workspace",
        key: "defaultTemplate",
        value: ws.defaultTemplate,
        options: [
          { value: "coding", label: "Software Engineering & Architecture" },
          { value: "research", label: "Deep Research & Evidence Synthesis" },
          { value: "debate", label: "Multi-Agent Consensus Debate" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Default Workspace Directory",
      helper: "Local path for reading and writing files.",
      control: renderTextInput({
        id: "ws-default-dir",
        section: "workspace",
        key: "defaultDirectory",
        value: ws.defaultDirectory
      })
    })}

    ${renderSettingRow({
      label: "Storage Preference",
      helper: "Local files on host disk vs sandboxed browser virtual memory.",
      control: renderSelect({
        id: "ws-storage-pref",
        section: "workspace",
        key: "storagePreference",
        value: ws.storagePreference,
        options: [
          { value: "local_dir", label: "Local Filesystem (Real Files)" },
          { value: "sandbox", label: "Browser Sandbox (Virtual)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Operator Role & Permissions",
      helper: "Current workspace access level.",
      control: renderSelect({
        id: "ws-role",
        section: "workspace",
        key: "memberRole",
        value: ws.memberRole,
        options: [
          { value: "operator", label: "Lead Operator (Full Control)" },
          { value: "contributor", label: "Contributor (Prompt & Edit)" },
          { value: "readonly", label: "Observer (Read-Only)" }
        ]
      })
    })}

    <div style="margin-top:20px;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;">
      <h4 style="font-size:14px;color:var(--text);margin:0 0 6px;">Workspace Snapshots &amp; Export</h4>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 14px;">Package all conversations, memories, and audit logs into a single bundle.</p>
      <button type="button" class="btn btn-secondary" data-action="export-workspace-snapshot" style="font-size:12px;padding:6px 14px;">Download Full Workspace Snapshot</button>
    </div>
  </div>`;
}

// ── Section 9: Memory & Context
function renderMemorySection(s) {
  const mem = s.memory || {};
  const items = mem.customItems || [];
  return `
  <div class="settings-group">
    ${renderSettingRow({
      label: "Enable Persistent Memory",
      helper: "Allows Koda to remember project directives and conventions across all threads.",
      control: renderToggle({
        id: "mem-enable",
        section: "memory",
        key: "enabled",
        checked: mem.enabled
      })
    })}

    ${renderSettingRow({
      label: "Context Size Limit",
      helper: "Maximum token allowance injected from memory into assistant prompts.",
      control: renderSlider({
        id: "mem-max-tokens",
        section: "memory",
        key: "maxContextTokens",
        value: mem.maxContextTokens,
        min: 2000,
        max: 32000,
        step: 1000,
        unit: " tok"
      })
    })}

    ${renderSettingRow({
      label: "Context Retention Policy",
      helper: "Controls how long learned directives and project notes persist.",
      control: renderSelect({
        id: "mem-retention",
        section: "memory",
        key: "retentionPolicy",
        value: mem.retentionPolicy,
        options: [
          { value: "session", label: "Session Only (Clears on reload)" },
          { value: "project_lifetime", label: "Project Lifetime (Persists with project)" },
          { value: "indefinite", label: "Indefinite (Global permanent)" }
        ]
      })
    })}

    ${renderSettingRow({
      label: "Provider Memory Sharing",
      helper: "Governs which memory items are transmitted to external AI providers.",
      control: renderSelect({
        id: "mem-share",
        section: "memory",
        key: "shareWithProviders",
        value: mem.shareWithProviders,
        options: [
          { value: "relevant_only", label: "Relevant Only (Vector Matched)" },
          { value: "full", label: "Full System Memory" },
          { value: "none", label: "None (Zero Memory Transmitted)" }
        ]
      })
    })}

    <!-- Stored Memories Ledger -->
    <div style="margin-top:24px;">
      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
        <h4 style="font-size:14px;color:var(--text);margin:0;">Stored Project Memories (${items.length})</h4>
        <button type="button" class="btn btn-secondary" data-action="add-memory-item" style="font-size:11.5px;padding:4px 10px;">+ Add Note</button>
      </div>

      ${items.length === 0 ? `
        <div style="padding:24px;text-align:center;border:1px dashed var(--panel-border);border-radius:8px;color:var(--text-muted);font-size:13px;">
          No custom memories stored. Pinned notes and architectural directives will appear here.
        </div>
      ` : `
        <div style="display:flex;flex-direction:column;gap:10px;">
          ${items.map(item => `
            <div style="padding:12px 14px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:8px;display:flex;align-items:flex-start;justify-content:space-between;gap:14px;">
              <div>
                <strong style="font-size:13px;color:var(--text);display:block;margin-bottom:3px;">${esc(item.title)}</strong>
                <p style="font-size:12px;color:var(--text-muted);margin:0;line-height:1.4;">${esc(item.content)}</p>
              </div>
              <button type="button" class="btn btn-secondary" data-action="delete-memory-item" data-id="${esc(item.id)}" style="font-size:11px;padding:3px 8px;color:#ef4444;flex-shrink:0;">Delete</button>
            </div>
          `).join('')}
        </div>
      `}
    </div>

    <div style="margin-top:20px;display:flex;justify-content:flex-end;">
      <button type="button" class="btn btn-secondary" data-action="clear-project-context" style="font-size:12px;padding:6px 14px;color:#ef4444;">Clear Pinned Project Context</button>
    </div>
  </div>`;
}

// ── Section 10: Developer Settings
function renderDeveloperSection(s) {
  const health = (typeof window !== "undefined" && window.__koda_dev_health) || null;
  const boot = (typeof window !== "undefined" && window.__koda_auth_bootstrap) || {};
  const runtime = boot.runtime || {};
  const savedBackendUrl = (typeof localStorage !== "undefined" && localStorage.getItem("koda_backend_url")) || "";
  const activeEndpoint = savedBackendUrl || (typeof window !== "undefined" ? window.location.origin : "");

  const statusColor = !health ? "#f59e0b" : (health.ok ? "#10b981" : "#ef4444");
  const statusLabel = !health
    ? "Checking…"
    : (health.ok
        ? (health.mode === "vercel-serverless" ? `Edge Serverless (${health.latencyMs}ms)` : `Go Engine Healthy (${health.latencyMs}ms)`)
        : `Unreachable (${health.error || "offline"})`);

  const execModels = Array.isArray(s.executableModels) ? s.executableModels : [];
  const configuredProviders = Array.from(new Set(execModels.filter(m => m.configured).map(m => m.providerId)));
  const bootProviders = Array.isArray(boot.providers) ? boot.providers : [];

  return `
  <div class="settings-group">
    <!-- Live Backend Runtime Status -->
    <div style="margin-bottom:20px;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:8px;flex-wrap:wrap;">
        <div style="display:flex;align-items:center;gap:8px;">
          <span style="width:8px;height:8px;border-radius:50%;background:${statusColor};display:inline-block;"></span>
          <strong style="font-size:14px;color:var(--text);">Backend Runtime Status</strong>
        </div>
        <span style="font-family:var(--font-mono);font-size:11.5px;color:${statusColor};">${esc(statusLabel)}</span>
      </div>
      <div style="font-size:12px;color:var(--text-muted);margin:0 0 12px;line-height:1.5;font-family:var(--font-mono);">
        <div>Endpoint: <span style="color:var(--text);">${esc(activeEndpoint)}</span>${savedBackendUrl ? " (custom override)" : " (default origin)"}</div>
        <div>Runtime: <span style="color:var(--text);">${esc(runtime.bindAddress || (health?.mode || "unknown"))}</span>${runtime.version ? ` · v${esc(runtime.version)}` : ""}</div>
      </div>
      <div style="display:flex;gap:8px;flex-wrap:wrap;">
        <button type="button" class="btn btn-secondary" data-action="ping-local-server" style="font-size:11.5px;padding:5px 12px;">Ping Backend Health</button>
        <button type="button" class="btn btn-secondary" data-action="export-system-logs" style="font-size:11.5px;padding:5px 12px;">Export Diagnostic Bundle</button>
      </div>
    </div>

    <!-- Custom Backend URL Override (used by api.js getBackendBase) -->
    <div style="margin-bottom:20px;padding:16px;background:rgba(255,255,255,0.02);border:1px solid var(--panel-border);border-radius:10px;">
      <div style="font-weight:600;font-size:14px;color:var(--text);margin-bottom:4px;">Backend API URL Override</div>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 12px;line-height:1.45;">
        Point this frontend to a hosted Koda Go API server (e.g. Railway) or your local daemon (<code style="font-family:var(--font-mono);">http://127.0.0.1:8420</code>). Leave blank to use the current origin.
      </p>
      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;">
        <input type="text" id="dev-backend-url-input" class="koda-input" value="${esc(savedBackendUrl)}" placeholder="https://api.example.com or http://127.0.0.1:8420" style="flex:1;min-width:220px;height:34px;padding:0 10px;background:rgba(255,255,255,0.05);border:1px solid var(--panel-border);color:var(--text);border-radius:6px;font-size:12.5px;font-family:var(--font-mono);" />
        <button type="button" class="btn btn-primary" data-action="save-backend-url" style="font-size:12px;padding:6px 14px;height:34px;">Test &amp; Save</button>
        ${savedBackendUrl ? `<button type="button" class="btn btn-secondary" data-action="clear-backend-url" style="font-size:12px;padding:6px 12px;height:34px;">Reset</button>` : ""}
      </div>
    </div>

    <!-- Server-Managed Provider Status (Truthful read-only summary) -->
    <div style="margin-bottom:20px;padding:16px;background:rgba(255,255,255,0.02);border:1px solid var(--panel-border);border-radius:10px;">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:8px;flex-wrap:wrap;">
        <strong style="font-size:14px;color:var(--text);">Server-Side Provider Keys</strong>
        <a href="/settings/ai" data-nav-section="ai" class="btn btn-secondary" style="font-size:11.5px;padding:4px 10px;text-decoration:none;">Manage Models</a>
      </div>
      <p style="font-size:12px;color:var(--text-muted);margin:0 0 12px;line-height:1.45;">
        Provider API keys are configured on the backend server via environment variables and are never stored or exposed in browser storage.
      </p>
      ${execModels.length > 0 ? `
        <div style="display:flex;flex-wrap:wrap;gap:6px;">
          ${configuredProviders.length > 0 ? configuredProviders.map(pid => `
            <span style="font-size:11.5px;font-family:var(--font-mono);padding:4px 10px;border-radius:6px;background:rgba(16,185,129,0.1);border:1px solid rgba(16,185,129,0.3);color:#10b981;">
              ${esc(pid.toUpperCase())} · Configured
            </span>
          `).join("") : `<span style="font-size:12px;color:var(--text-muted);">No cloud provider API keys configured on the connected backend.</span>`}
        </div>
      ` : (bootProviders.length > 0 ? `
        <div style="display:flex;flex-wrap:wrap;gap:6px;">
          ${bootProviders.map(p => `
            <span style="font-size:11.5px;font-family:var(--font-mono);padding:4px 10px;border-radius:6px;background:rgba(255,255,255,0.04);border:1px solid var(--panel-border);color:${p.authConfigured ? '#10b981' : 'var(--text-muted)'};">
              ${esc(p.name || p.id)} · ${p.authConfigured ? "Ready" : "Not configured"}
            </span>
          `).join("")}
        </div>
      ` : `<div style="font-size:12px;color:var(--text-muted);">Connect a backend server above to inspect live provider key status.</div>`)}
    </div>

    <!-- Local Browser Cache Utilities -->
    ${renderSettingRow({
      label: "Local Browser Settings Cache",
      helper: "Clears cached settings & backend URL override from localStorage on this browser and reloads.",
      control: `<button type="button" class="btn btn-secondary" data-action="clear-dev-cache" style="font-size:12px;padding:6px 12px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Clear Cache &amp; Reload</button>`
    })}
  </div>`;
}

// ── Section 11: AiRouter & Provider API Keys
function renderUsageSection(s) {
  const keys = Array.isArray(s.userApiKeys) ? s.userApiKeys : [];
  const keyMap = new Map(keys.map(k => [k.providerId, k]));
  const aiRouterRec = keyMap.get("airouter");
  const aiRouterFailed = aiRouterRec?.status === "failed";
  const aiRouterReady = (!!s.airouterConfigured || !!aiRouterRec?.configured) && !aiRouterFailed;

  const directProviders = [
    { id: "gemini", name: "Google Gemini", role: "General Conversation", placeholder: "AIza..." },
    { id: "anthropic", name: "Anthropic Claude", role: "Design & UI/UX", placeholder: "sk-ant-..." },
    { id: "openai", name: "OpenAI ChatGPT", role: "Programming", placeholder: "sk-proj-..." },
    { id: "deepseek", name: "DeepSeek", role: "Mathematics & Reasoning", placeholder: "sk-..." },
    { id: "perplexity", name: "Perplexity", role: "Research & Web Search", placeholder: "pplx-..." },
  ];

  return `
  <div class="settings-group">
    <div style="padding:20px;background:rgba(16,185,129,0.05);border:1px solid ${aiRouterReady ? 'rgba(16,185,129,0.45)' : (aiRouterFailed ? 'rgba(239,68,68,0.45)' : 'var(--panel-border)')};border-radius:12px;margin-bottom:22px;">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px;flex-wrap:wrap;">
        <div>
          <div style="display:flex;align-items:center;gap:8px;">
            <strong style="font-size:15px;color:var(--text);">AiRouter Unified API Key</strong>
            <span style="font-size:11px;font-family:var(--font-mono);padding:2px 8px;border-radius:999px;background:${aiRouterReady ? 'rgba(16,185,129,0.18)' : (aiRouterFailed ? 'rgba(239,68,68,0.18)' : 'rgba(245,158,11,0.15)')};color:${aiRouterReady ? '#10b981' : (aiRouterFailed ? '#ef4444' : '#f59e0b')};font-weight:700;">
              ${aiRouterReady ? '✓ CONNECTED · VERIFIED' : (aiRouterFailed ? '✗ CONNECTION FAILED' : 'NOT CONFIGURED')}
            </span>
          </div>
          <p style="font-size:12px;color:var(--text-muted);margin:4px 0 0;">
            Enter your AiRouter API key once to unlock all 5 required models (Claude, GPT-4.1, Gemini, DeepSeek, Sonar Pro) with automatic task-based routing.
          </p>
          ${aiRouterFailed && aiRouterRec?.error ? `
            <div style="margin-top:6px;font-size:11.5px;color:#ef4444;font-family:var(--font-mono);">
              Error: ${esc(aiRouterRec.error)}
            </div>
          ` : ""}
        </div>
        ${aiRouterRec ? `
          <div style="display:flex;align-items:center;gap:8px;">
            <span style="font-size:11.5px;font-family:var(--font-mono);color:var(--text-muted);">${esc(aiRouterRec.maskedSecret)}</span>
            <button type="button" class="btn btn-secondary" data-action="validate-settings-apikey" data-provider="airouter" style="font-size:11.5px;padding:5px 10px;">${aiRouterFailed ? 'Retry Test' : 'Test'}</button>
            <button type="button" class="btn btn-secondary" data-action="delete-settings-apikey" data-provider="airouter" style="font-size:11.5px;padding:5px 10px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Disconnect</button>
          </div>
        ` : ""}
      </div>

      <div style="display:grid;gap:10px;margin-top:12px;">
        <div>
          <label for="settings-airouter-key" style="display:block;font-size:11.5px;color:var(--text-muted);margin-bottom:4px;">AiRouter API Key</label>
          <div style="display:flex;gap:8px;flex-wrap:wrap;">
            <input type="password" id="settings-airouter-key" value="${esc(window.__koda_settings_drafts?.['airouter'] || '')}" placeholder="${aiRouterRec ? 'Enter new key to replace (' + esc(aiRouterRec.maskedSecret) + ')' : 'sk-...'}" style="flex:1;min-width:220px;padding:8px 12px;background:rgba(0,0,0,0.45);border:1px solid var(--panel-border);border-radius:8px;color:var(--text);font-size:13px;font-family:var(--font-mono);" />
            <button type="button" class="btn btn-primary" data-action="save-settings-apikey" data-provider="airouter" style="font-size:12.5px;padding:8px 16px;">Connect &amp; Verify</button>
          </div>
        </div>
        <div>
          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:4px;flex-wrap:gap;gap:6px;">
            <label for="settings-airouter-baseurl" style="font-size:11.5px;color:var(--text-muted);">Router Endpoint Base URL</label>
            <div style="display:flex;gap:6px;">
              <button type="button" class="btn btn-secondary" data-action="preset-settings-airouter-url" data-url="https://api.airouter.in/v1" style="font-size:10.5px;padding:2px 8px;">api.airouter.in</button>
              <button type="button" class="btn btn-secondary" data-action="preset-settings-airouter-url" data-url="https://airouter.one/v1" style="font-size:10.5px;padding:2px 8px;">airouter.one</button>
              <button type="button" class="btn btn-secondary" data-action="preset-settings-airouter-url" data-url="https://openrouter.ai/api/v1" style="font-size:10.5px;padding:2px 8px;">openrouter.ai</button>
            </div>
          </div>
          <input type="text" id="settings-airouter-baseurl" value="${esc(aiRouterRec?.baseUrl || 'https://api.airouter.in/v1')}" placeholder="https://api.airouter.in/v1" style="width:100%;padding:7px 12px;background:rgba(0,0,0,0.45);border:1px solid var(--panel-border);border-radius:8px;color:var(--text);font-size:12px;font-family:var(--font-mono);" />
        </div>
      </div>
    </div>

    <div style="padding:18px;background:rgba(255,255,255,0.02);border:1px solid var(--panel-border);border-radius:12px;">
      <h4 style="font-size:14px;color:var(--text);margin:0 0 12px;">Direct Specialist Provider Keys</h4>
      <div style="display:grid;gap:8px;">
        ${directProviders.map(p => {
          let rec = keyMap.get(p.id);
          if (!rec) {
            if (p.id === "openai") rec = keyMap.get("chatgpt");
            else if (p.id === "chatgpt") rec = keyMap.get("openai");
            else if (p.id === "anthropic") rec = keyMap.get("claude");
            else if (p.id === "claude") rec = keyMap.get("anthropic");
          }
          const isFailed = rec?.status === "failed";
          const isUserConn = (rec?.configured || rec?.maskedSecret || rec?.status === "connected") && !isFailed;
          const isServerConn = !isUserConn && Array.isArray(s.executableModels) && s.executableModels.some(m => (m.providerId === p.id || (p.id === "openai" && m.providerId === "chatgpt") || (p.id === "anthropic" && m.providerId === "claude")) && m.configured);
          const isConn = isUserConn || isServerConn;

          let statusLabel = "Not configured";
          let statusColor = "var(--text-muted)";
          let badgeBg = "rgba(255,255,255,0.06)";
          let badgeText = "NOT CONFIGURED";

          if (isUserConn) {
            statusLabel = "Connected · " + esc(rec.maskedSecret || "Active API key");
            statusColor = "#10b981";
            badgeBg = "rgba(16,185,129,0.18)";
            badgeText = "✓ CONNECTED";
          } else if (isServerConn) {
            statusLabel = "Connected via server / environment";
            statusColor = "#10b981";
            badgeBg = "rgba(16,185,129,0.18)";
            badgeText = "✓ SERVER CONNECTED";
          } else if (isFailed) {
            statusLabel = "Connection failed: " + esc(rec.error || "Rejected upstream");
            statusColor = "#ef4444";
            badgeBg = "rgba(239,68,68,0.18)";
            badgeText = "✗ FAILED";
          }

          return `
          <div style="padding:12px;background:rgba(255,255,255,0.025);border:1px solid ${isConn ? 'rgba(16,185,129,0.35)' : (isFailed ? 'rgba(239,68,68,0.35)' : 'var(--panel-border)')};border-radius:10px;">
            <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:8px;">
              <div>
                <div style="display:flex;align-items:center;gap:8px;">
                  <div style="font-size:13px;font-weight:600;">${esc(p.name)}</div>
                  <span style="font-size:10px;font-family:var(--font-mono);padding:1px 6px;border-radius:4px;background:rgba(255,255,255,0.06);color:var(--text-muted);">${esc(p.role)}</span>
                  <span style="font-size:10px;font-family:var(--font-mono);padding:2px 7px;border-radius:999px;background:${badgeBg};color:${statusColor};font-weight:700;">${badgeText}</span>
                </div>
                <div style="font-size:11px;font-family:var(--font-mono);color:${statusColor};margin-top:2px;">
                  ${statusLabel}
                </div>
              </div>
              ${(rec?.configured || rec?.maskedSecret || isFailed) ? `
                <div style="display:flex;gap:6px;">
                  <button type="button" class="btn btn-secondary" data-action="validate-settings-apikey" data-provider="${esc(p.id)}" style="font-size:11px;padding:4px 10px;">${isFailed ? 'Retry' : 'Test'}</button>
                  <button type="button" class="btn btn-secondary" data-action="delete-settings-apikey" data-provider="${esc(p.id)}" style="font-size:11px;padding:4px 10px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Disconnect</button>
                </div>
              ` : ""}
            </div>
            <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;">
              <input type="password" id="settings-byok-${esc(p.id)}" value="${esc(window.__koda_settings_drafts?.[p.id] || '')}" placeholder="${rec ? 'Enter new key to replace' : esc(p.placeholder)}" style="flex:1;min-width:200px;padding:7px 10px;background:rgba(0,0,0,0.45);border:1px solid var(--panel-border);border-radius:7px;color:var(--text);font-size:12px;font-family:var(--font-mono);" />
              <button type="button" class="btn btn-secondary" data-action="save-settings-apikey" data-provider="${esc(p.id)}" style="font-size:11.5px;padding:7px 14px;">Save &amp; Verify</button>
            </div>
          </div>`;
        }).join("")}
      </div>
    </div>
  </div>`;
}

// ── Section 12: Help, About & Support
function renderHelpSection(s) {
  return `
  <div class="settings-group">
    <div style="padding:20px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:12px;margin-bottom:20px;text-align:center;">
      <div style="display:inline-flex;align-items:center;justify-content:center;width:48px;height:48px;border-radius:12px;background:rgba(255,255,255,0.08);margin-bottom:12px;">
        <svg width="24" height="24" viewBox="0 0 512 512" fill="none" stroke="currentColor" stroke-width="48" stroke-linecap="round" stroke-linejoin="round">
          <path d="M160 120 v272 M160 256 l192 -136 M208 224 l144 168"/>
        </svg>
      </div>
      <h3 style="font-size:18px;font-weight:800;color:var(--text);margin:0 0 4px;">Koda Autonomous Workspace</h3>
      <div style="font-family:var(--font-mono);font-size:12px;color:var(--text-muted);">Version 2.1.0 (Genesis Release)</div>
      <p style="font-size:12.5px;color:var(--text-muted);max-width:480px;margin:10px auto 16px;line-height:1.5;">
        Managed multi-model AI workspace with automatic routing, persistent memory, and transparent credit billing.
      </p>
      <div style="display:flex;justify-content:center;gap:10px;">
        <button type="button" class="btn btn-secondary" data-action="check-for-updates" style="font-size:12px;padding:6px 14px;">Check for Updates</button>
        <a href="/docs.html" target="_blank" class="btn btn-secondary" style="font-size:12px;padding:6px 14px;text-decoration:none;">Documentation</a>
      </div>
    </div>

    ${renderSettingRow({
      label: "Release Notes & Changelog",
      helper: "Inspect recent updates, mirror enhancements, and security patches.",
      control: `<button type="button" class="btn btn-secondary" data-action="view-release-notes" style="font-size:12px;padding:4px 12px;">View Notes</button>`
    })}

    ${renderSettingRow({
      label: "Report a Bug",
      helper: "Submit issue logs or reproduction steps directly to the core engineering team.",
      control: `<a href="https://github.com/V7v2/Koda/issues/new" target="_blank" class="btn btn-secondary" style="font-size:12px;padding:4px 12px;text-decoration:none;">Open Issue</a>`
    })}

    ${renderSettingRow({
      label: "Legal & Open-Source Licenses",
      helper: "Review Apache 2.0 and MIT dependencies powering Koda's runtime.",
      control: `<div style="display:flex;gap:8px;"><a href="/licenses.html" target="_blank" class="btn btn-secondary" style="font-size:11.5px;padding:4px 10px;text-decoration:none;">Licenses</a><a href="/privacy.html" target="_blank" class="btn btn-secondary" style="font-size:11.5px;padding:4px 10px;text-decoration:none;">Privacy</a></div>`
    })}
  </div>`;
}

// ─── 3. Full Settings Page Layout & Global Search ─────────────────────────────

export function renderSettingsPage(activeSectionId, settings, searchQuery = "") {
  const s = settings || {};
  const currentSection = SECTIONS_METADATA.find(sec => sec.id === activeSectionId) || SECTIONS_METADATA[0];

  return `
  <div class="settings-page" style="display:flex;min-height:100vh;background:var(--bg);color:var(--text);font-family:var(--font-body);">
    <!-- Settings Sidebar -->
    <aside class="settings-sidebar" style="width:280px;background:var(--panel);border-right:1px solid var(--panel-border);display:flex;flex-direction:column;flex-shrink:0;">
      <!-- Sidebar Header / Back to Workspace -->
      <div style="padding:16px;border-bottom:1px solid var(--panel-border);display:flex;align-items:center;justify-content:space-between;">
        <a href="/app" style="display:inline-flex;align-items:center;gap:8px;color:var(--text);text-decoration:none;font-weight:700;font-size:14px;">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m15 18-6-6 6-6"/></svg>
          <span>Workspace</span>
        </a>
        <span class="badge" style="font-size:10px;padding:2px 6px;border-radius:4px;background:rgba(255,255,255,0.08);font-family:var(--font-mono);">v2.1</span>
      </div>

      <!-- User Card -->
      <div class="settings-sidebar-usercard" style="padding:16px;border-bottom:1px solid var(--panel-border);display:flex;align-items:center;gap:12px;">
        ${s.account?.avatarUrl ? `
          <img src="${esc(s.account.avatarUrl)}" alt="Avatar" style="width:38px;height:38px;border-radius:50%;object-fit:cover;border:1.5px solid var(--line);flex-shrink:0;">
        ` : `
          <div style="width:38px;height:38px;border-radius:50%;background:rgba(255,255,255,0.1);display:flex;align-items:center;justify-content:center;font-weight:700;font-size:14px;color:var(--text);border:1.5px solid var(--line);flex-shrink:0;">
            ${esc(((s.account?.displayName || s.account?.email || "G") || "G").charAt(0).toUpperCase())}
          </div>
        `}
        <div style="flex:1;min-width:0;">
          <div style="font-weight:600;font-size:13px;color:var(--text);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">
            ${esc(s.account?.googleConnected || s.account?.loginMethod === "koda_native" ? (s.account?.displayName || s.account?.email || "Koda User") : (s.account?.displayName && s.account.displayName !== "Workspace Operator" ? s.account.displayName : "Guest Profile"))}
          </div>
          <div style="font-size:11px;color:var(--text-muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;">
            ${esc(s.account?.email || s.account?.googleEmail || "Not signed in")}
          </div>
        </div>
      </div>

      <!-- 12 Sections Nav -->
      <nav class="settings-nav" style="flex:1;overflow-y:auto;padding:8px;" aria-label="Settings navigation">
        ${SECTIONS_METADATA.map(sec => {
          const isActive = sec.id === currentSection.id;
          return `
          <a href="/settings/${sec.id}" class="settings-nav-item ${isActive ? 'is-active' : ''}" data-nav-section="${sec.id}" style="display:flex;align-items:center;gap:10px;padding:9px 12px;border-radius:6px;font-size:13px;font-weight:${isActive ? '600' : '400'};text-decoration:none;color:${isActive ? 'var(--text)' : 'var(--text-muted)'};background:${isActive ? 'rgba(255,255,255,0.08)' : 'transparent'};margin-bottom:2px;transition:all 0.12s ease;">
            <span>${getSectionIcon(sec.icon)}</span>
            <span>${esc(sec.title)}</span>
          </a>`;
        }).join('')}
      </nav>

      <!-- Sidebar Footer -->
      <div class="settings-sidebar-footer" style="padding:12px 16px;border-top:1px solid var(--panel-border);display:flex;justify-content:flex-end;align-items:center;font-size:11px;color:var(--text-muted);">
        <button type="button" class="btn-text" data-action="reset-all-settings" style="font-size:11px;color:var(--text-muted);background:none;border:none;cursor:pointer;">Reset to Defaults</button>
      </div>
    </aside>

    <!-- Main Settings Content Area -->
    <main class="settings-main" style="flex:1;display:flex;flex-direction:column;height:100vh;overflow-y:auto;">
      <!-- Sticky Top Header with Global Search -->
      <header class="settings-header" style="position:sticky;top:0;z-index:10;background:var(--bg);border-bottom:1px solid var(--panel-border);padding:14px 32px;display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:12px;max-width:100%;box-sizing:border-box;">
        <div>
          <h1 style="font-size:18px;font-weight:700;margin:0;color:var(--text);font-family:var(--font-display);">Settings</h1>
          <span style="font-size:12px;color:var(--text-muted);">Manage your Koda experience</span>
        </div>

        <div style="display:flex;align-items:center;flex-wrap:wrap;gap:8px;max-width:100%;min-width:0;">
          <!-- Global Search Input -->
          <div style="position:relative;flex:1 1 150px;min-width:130px;max-width:240px;">
            <input type="text" id="settings-global-search" class="koda-input" placeholder="Search settings..." value="${esc(searchQuery)}" data-action="search-settings" style="width:100%;height:32px;padding:0 28px 0 30px;background:rgba(255,255,255,0.05);border:1px solid var(--panel-border);border-radius:6px;font-size:12px;color:var(--text);" />
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" style="position:absolute;left:9px;top:9px;color:var(--text-muted);pointer-events:none;"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
            ${searchQuery ? `<button type="button" class="btn-icon" data-action="clear-settings-search" style="position:absolute;right:4px;top:4px;width:24px;height:24px;padding:0;background:none;border:none;color:var(--text-muted);cursor:pointer;">✕</button>` : ''}
          </div>

          ${(s.account?.googleConnected || s.account?.loginMethod === "koda_native") ? `
            <button type="button" class="btn btn-secondary" data-action="log-out-account" style="font-size:12px;padding:6px 14px;color:#ef4444;border-color:rgba(239,68,68,0.35);font-weight:600;cursor:pointer;">Log Out</button>
          ` : ''}
          <a href="/app" class="btn btn-secondary" style="font-size:12px;padding:6px 14px;text-decoration:none;">Done</a>
        </div>
      </header>

      <!-- Section Body Area -->
      <div class="settings-content-body" style="padding:32px;max-width:860px;width:100%;margin:0 auto;">
        ${searchQuery ? renderSearchResults(searchQuery, settings) : `
          <div style="display:flex;align-items:flex-start;justify-content:space-between;margin-bottom:24px;padding-bottom:16px;border-bottom:1px solid var(--panel-border);">
            <div>
              <h2 style="font-size:22px;font-weight:800;margin:0 0 6px;color:var(--text);font-family:var(--font-display);">${esc(currentSection.title)}</h2>
              <p style="font-size:13px;color:var(--text-muted);margin:0;line-height:1.45;">${esc(currentSection.desc)}</p>
            </div>
            <button type="button" class="btn btn-secondary" data-action="reset-section-settings" data-section="${esc(currentSection.id)}" style="font-size:11.5px;padding:5px 12px;flex-shrink:0;">Reset to Defaults</button>
          </div>

          ${renderSectionContent(currentSection.id, settings)}
        `}
      </div>
    </main>
  </div>`;
}

// ─── Global Search Filtering ──────────────────────────────────────────────────
function renderSearchResults(query, settings) {
  const q = query.toLowerCase().trim();
  const matched = [];

  const EXTRA_KEYWORDS = {
    account: "language region timezone locale avatar profile email password"
  };
  for (const sec of SECTIONS_METADATA) {
    const kw = (EXTRA_KEYWORDS[sec.id] || "").toLowerCase();
    if (sec.title.toLowerCase().includes(q) || sec.desc.toLowerCase().includes(q) || kw.includes(q)) {
      matched.push(sec);
    }
  }

  if (matched.length === 0) {
    return `
    <div style="padding:60px 20px;text-align:center;color:var(--text-muted);">
      <svg width="36" height="36" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" style="margin-bottom:12px;"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
      <h3 style="font-size:16px;font-weight:600;color:var(--text);margin:0 0 4px;">No settings found</h3>
      <p style="font-size:13px;margin:0;">No settings matched "${esc(query)}". Try searching for theme, model, privacy, or tokens.</p>
    </div>`;
  }

  return `
  <div style="margin-bottom:20px;">
    <div style="font-size:13px;color:var(--text-muted);margin-bottom:16px;">
      Found <strong>${matched.length}</strong> matching sections for "${esc(query)}":
    </div>
    <div style="display:flex;flex-direction:column;gap:12px;">
      ${matched.map(m => `
        <a href="/settings/${m.id}" data-nav-section="${m.id}" style="display:block;padding:16px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;text-decoration:none;color:inherit;transition:all 0.15s ease;">
          <div style="display:flex;align-items:center;gap:8px;margin-bottom:4px;">
            <span style="color:var(--text);">${getSectionIcon(m.icon)}</span>
            <strong style="font-size:15px;color:var(--text);">${esc(m.title)}</strong>
          </div>
          <p style="font-size:12.5px;color:var(--text-muted);margin:0;">${esc(m.desc)}</p>
        </a>
      `).join('')}
    </div>
  </div>`;
}

function getSectionIcon(iconName) {
  const icons = {
    user: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/></svg>`,
    palette: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.563-2.512 5.563-5.563C22 6.5 17.5 2 12 2Z"/></svg>`,
    cpu: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="16" height="16" x="4" y="4" rx="2"/><rect width="6" height="6" x="9" y="9" rx="1"/><path d="M15 2v2M15 20v2M2 15h2M2 9h2M20 15h2M20 9h2M9 2v2M9 20v2"/></svg>`,
    workflow: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="8" height="8" x="3" y="3" rx="2"/><path d="M7 11v4a2 2 0 0 0 2 2h4"/><rect width="8" height="8" x="13" y="13" rx="2"/></svg>`,
    link: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>`,
    shield: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/></svg>`,
    bell: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/></svg>`,
    folder: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>`,
    brain: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M9.5 2A2.5 2.5 0 0 1 12 4.5v15a2.5 2.5 0 0 1-4.96.44 2.5 2.5 0 0 1-2.96-3.08 3 3 0 0 1-.34-5.58 2.5 2.5 0 0 1 1.32-4.24 2.5 2.5 0 0 1 4.44-2.04Z"/><path d="M14.5 2A2.5 2.5 0 0 0 12 4.5v15a2.5 2.5 0 0 0 4.96.44 2.5 2.5 0 0 0 2.96-3.08 3 3 0 0 0 .34-5.58 2.5 2.5 0 0 0-1.32-4.24 2.5 2.5 0 0 0-4.44-2.04Z"/></svg>`,
    code: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>`,
    chart: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="12" x2="12" y1="20" y2="10"/><line x1="18" x2="18" y1="20" y2="4"/><line x1="6" x2="6" y1="20" y2="16"/></svg>`,
    help: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="10"/><path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3"/><line x1="12" x2="12.01" y1="17" y2="17"/></svg>`,
  };
  return icons[iconName] || icons.user;
}
