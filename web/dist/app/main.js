// Koda Unified AI Workspace Controller (kodadev.in)
import { kodaAPI } from "./api.js";
import {
  escapeHTML,
  formatMessageContent,
  estimateTokens,
  formatTokensCount,
  renderCapPill,
  renderVerificationBadge,
  renderInspectorContent,
  renderModal,
  renderHeroCard,
  renderPlanCard,
  renderDeliverableCard,
  renderDebateCard,
  renderGatewayOverlay,
} from "./components.js";

const state = {
  runtime: null,
  profile: null,
  providers: [],
  accounts: [],
  connectProviderId: null,
  connectProviderName: null,
  debateTargets: [],
  projects: [],
  conversations: [],
  tools: [],
  toolApprovals: [],
  auditLog: [],
  activeProjectId: null,
  activeConversationId: null,
  selectedProviderId: "chatgpt",
  selectedModelId: "gpt-4o",
  threadSearchQuery: "",
  composerDraft: "",
  isStreaming: false,
  streamingText: "",
  streamError: null,
  abortController: null,
  sidebarOpen: false,
  inspectorOpen: typeof window !== "undefined" && window.innerWidth > 1360,
  inspectorTab: "context",
  activeModal: null,
  selectedToolId: null,
  contextPreviewData: null,
  isRecordingVoice: false,
  voiceStatusNote: "",
  activePlan: null,
  isExecutingPlan: false,
  isDeliverablePinned: false,
  planAbortController: null,
  activeDebate: null,
  isDebating: false,
  debateAbortController: null,
};

let recognitionInstance = null;

function getActiveProject() {
  return state.projects.find((p) => p.id === state.activeProjectId) || state.projects[0] || null;
}

function getProjectConversations(projectId) {
  return state.conversations.filter((c) => c.projectId === projectId);
}

function getActiveConversation() {
  return state.conversations.find((c) => c.id === state.activeConversationId) || null;
}

function getSelectedProvider() {
  return state.providers.find((p) => p.id === state.selectedProviderId) || state.providers[0] || null;
}

function getSelectedModelSpec() {
  const prov = getSelectedProvider();
  if (!prov || !prov.models) return null;
  return prov.models.find((m) => m.id === state.selectedModelId) || prov.models[0] || null;
}

async function refreshWorkspace(preserveSelection = true) {
  const data = await kodaAPI.bootstrap();
  state.runtime = data.runtime;
  state.profile = data.profile || {
    email: "",
    name: "Guest",
    isPrimary: false,
    linkedEmails: [],
  };
  state.providers = data.providers || [];
  state.projects = data.projects || [];
  state.conversations = data.conversations || [];
  state.tools = data.tools || [];
  state.toolApprovals = data.toolApprovals || [];
  state.auditLog = data.auditLog || [];
  state.accounts = data.accounts || [];
  state.debateTargets = data.debateTargets || [];

  if (!preserveSelection || !state.projects.some((p) => p.id === state.activeProjectId)) {
    state.activeProjectId = state.projects[0]?.id || null;
  }

  const projConvs = getProjectConversations(state.activeProjectId);
  if (!preserveSelection || !projConvs.some((c) => c.id === state.activeConversationId)) {
    state.activeConversationId = projConvs[0]?.id || null;
  }

  const activeConv = getActiveConversation();
  if (activeConv) {
    state.selectedProviderId = activeConv.providerId || "chatgpt";
    state.selectedModelId = activeConv.modelId || "gpt-4o";
  }

  renderApp();
}

function renderApp() {
  const root = document.getElementById("koda-app");
  if (!root) return;

  const activeProject = getActiveProject();
  const activeConv = getActiveConversation();
  const selectedProvider = getSelectedProvider();
  const selectedModel = getSelectedModelSpec();
  const caps = selectedModel?.capabilities || {};

  const projConvs = activeProject ? getProjectConversations(activeProject.id) : [];
  const filteredConvs = projConvs.filter((c) =>
    !state.threadSearchQuery
      ? true
      : c.title.toLowerCase().includes(state.threadSearchQuery.toLowerCase())
  );

  const pinnedItems = (activeProject?.contextItems || []).filter((i) => i.pinned);
  const pinnedTokens = pinnedItems.reduce((sum, i) => sum + (i.tokenEstimate || 0), 0);
  const draftTokens = estimateTokens(state.composerDraft);
  const pendingApprovalCount = (state.toolApprovals || []).filter(
    (a) => a.status === "pending" && (!activeProject || a.projectId === activeProject.id)
  ).length;

  const activeAccounts = (state.accounts || []).filter((a) => a.status === "active");
  const hasActiveAccount = activeAccounts.length > 0;

  root.innerHTML = `
    <div class="workspace-grid ${state.sidebarOpen ? "sidebar-open" : ""} ${state.inspectorOpen ? "inspector-open" : "right-collapsed"}">
      <div class="drawer-backdrop ${state.sidebarOpen || (state.inspectorOpen && typeof window !== "undefined" && window.innerWidth <= 1360) ? "active" : ""}" data-action="close-all-drawers"></div>

      <!-- Left Navigation Rail -->
      <aside class="nav-rail ${state.sidebarOpen ? "open" : ""}">
        <div class="brand-header">
          <div class="brand-identity">
            <div class="brand-glyph">K</div>
            <div class="brand-titles">
              <span class="brand-name">KODA</span>
              <span class="brand-domain">kodadev.in</span>
            </div>
          </div>
          <div style="display:flex;align-items:center;gap:6px;">
            <span class="daemon-pill" title="Go local daemon online">
              <span class="status-dot"></span>v0.1
            </span>
            <button class="drawer-close-btn" data-action="toggle-sidebar" title="Close sidebar" aria-label="Close sidebar">✕</button>
          </div>
        </div>

        <div class="rail-section">
          <div class="section-label-row">
            <span class="section-overline">Active Project</span>
            <div style="display:flex;gap:4px;">
              <button class="icon-btn" data-action="open-edit-project" title="Edit Project Settings & Instructions">Configure</button>
              <button class="icon-btn" data-action="open-new-project" title="Create New Project">+ New</button>
            </div>
          </div>
          <div class="project-select-card">
            <select class="project-dropdown" id="project-switcher" aria-label="Switch Project">
              ${state.projects
                .map(
                  (p) =>
                    `<option value="${escapeHTML(p.id)}" ${
                      p.id === activeProject?.id ? "selected" : ""
                    }>${escapeHTML(p.name)}</option>`
                )
                .join("")}
            </select>
            <div class="project-meta-line">
              <span>${pinnedItems.length} pinned ctx (~${pinnedTokens} tok)</span>
              <span>${projConvs.length} thread${projConvs.length === 1 ? "" : "s"}</span>
            </div>
          </div>
        </div>

        <div class="rail-section-grow">
          <div class="section-label-row">
            <span class="section-overline">Conversations</span>
            <button class="primary-btn" style="padding:4px 9px;font-size:11px;" data-action="new-conversation">+ Thread</button>
          </div>
          <input
            type="search"
            class="search-input"
            id="thread-search-input"
            placeholder="Filter threads..."
            value="${escapeHTML(state.threadSearchQuery)}"
          />
          <div class="thread-list">
            ${
              filteredConvs.length === 0
                ? `<p class="card-meta" style="padding:8px 4px;">No matching conversation threads.</p>`
                : filteredConvs
                    .map(
                      (c) => `
                <div class="thread-item ${c.id === activeConv?.id ? "active" : ""}" data-action="select-conversation" data-conv-id="${escapeHTML(c.id)}">
                  <div class="thread-title-row">
                    <span class="thread-title">${escapeHTML(c.title)}</span>
                    <button class="thread-delete-btn" data-action="delete-conversation" data-conv-id="${escapeHTML(c.id)}" title="Delete conversation">✕</button>
                  </div>
                  <div class="thread-submeta">
                    <span>${escapeHTML(c.providerId)}/${escapeHTML(c.modelId)}</span>
                    <span>•</span>
                    <span>${(c.messages || []).length} msg</span>
                  </div>
                </div>
              `
                    )
                    .join("")
            }
          </div>
        </div>

        <div class="rail-footer">
          <div class="rail-footer-row" style="margin-bottom:6px;">
            <button class="ghost-btn" data-action="open-accounts" style="width:100%;justify-content:center;" title="Connected Accounts Hub (Vibiz AI Style)">⚡ Connected Accounts (${state.accounts.length})</button>
          </div>
          <div class="rail-footer-row">
            <button class="ghost-btn" data-action="open-settings">⚙ Runtime & Providers</button>
            <a href="/api/v1/workspace/snapshot" class="ghost-btn" style="text-decoration:none;justify-content:center;">⇩ Snapshot</a>
          </div>
        </div>
      </aside>

      <!-- Center Conversation & Streaming Stage -->
      <main class="center-stage">
        <header class="stage-topbar">
          <div class="topbar-left">
            <button class="sidebar-toggle-btn" data-action="toggle-sidebar" title="Toggle Projects & Threads" aria-label="Toggle navigation">
              ☰
            </button>
            <div class="breadcrumb-box">
              <span class="breadcrumb-project">${escapeHTML(activeProject?.name || "Workspace")}</span>
              <span class="breadcrumb-thread">${escapeHTML(activeConv?.title || "No Active Thread")}</span>
            </div>
          </div>

          <div class="topbar-right">
            <button class="debate-launch-btn" data-action="open-debate-launcher" style="padding:5px 11px;font-size:11px;" title="Omni-Router Multi-AI Debate & Consensus">
              ⚡ Multi-AI Debate
            </button>

            <div class="model-selector-group" title="Select AI Provider and Model">
              <select class="provider-select" id="provider-select" aria-label="AI Provider">
                ${state.providers
                  .map(
                    (p) =>
                      `<option value="${escapeHTML(p.id)}" ${
                        p.id === selectedProvider?.id ? "selected" : ""
                      }>${escapeHTML(p.name)}</option>`
                  )
                  .join("")}
              </select>
              <span class="selector-divider">/</span>
              <select class="model-select" id="model-select" aria-label="AI Model">
                ${(selectedProvider?.models || [])
                  .map(
                    (m) =>
                      `<option value="${escapeHTML(m.id)}" ${
                        m.id === selectedModel?.id ? "selected" : ""
                      }>${escapeHTML(m.displayName)}</option>`
                  )
                  .join("")}
              </select>
            </div>

            <button class="ghost-btn" data-action="toggle-inspector">
              ${state.inspectorOpen ? "Hide Inspector ▸" : "◂ Open Inspector"}
              ${pendingApprovalCount > 0 ? `<span class="badge-count warn">${pendingApprovalCount}</span>` : ""}
            </button>
          </div>
        </header>

        <!-- Explicit Provider & Model Capability Strip -->
        <div class="capability-strip">
          <div class="cap-badges">
            ${renderVerificationBadge(selectedProvider)}
            ${renderCapPill("SSE Stream", caps.streaming)}
            ${renderCapPill("Tools", caps.toolCalling)}
            ${renderCapPill("Vision", caps.visionInput)}
            ${renderCapPill("Audio In", caps.audioInput)}
            <span class="cap-pill">Max Context: ${formatTokensCount(caps.maxContextTokens)} tok</span>
            <span class="cap-pill">Tier: ${escapeHTML(caps.reasoningTier || "standard")}</span>
          </div>
          <div style="color:var(--text-secondary);font-size:10.5px;">
            ${escapeHTML(selectedProvider?.statusNote || "")}
          </div>
        </div>

        <!-- Conversation Messages Viewport -->
        <section class="messages-viewport" id="messages-viewport">
          ${
            state.activeDebate
              ? renderDebateCard(state.activeDebate)
              : state.activePlan
              ? renderPlanCard(state.activePlan, state.isExecutingPlan) +
                (state.activePlan.deliverable
                  ? renderDeliverableCard(state.activePlan.deliverable, state.isDeliverablePinned)
                  : "")
              : renderHeroCard()
          }

          ${
            !activeConv
              ? `<div class="message-card"><p class="message-body">Create or select a conversation thread on the left to begin.</p></div>`
              : (activeConv.messages || [])
                  .map(
                    (m) => `
              <article class="message-card role-${escapeHTML(m.role)} ${m.simulated ? "simulated-turn" : ""}">
                <div class="message-header">
                  <div class="message-author">
                    <span class="role-tag ${escapeHTML(m.role)}">${escapeHTML(m.role)}</span>
                    <span>${m.role === "user" ? "Operator" : escapeHTML(`${m.providerId || "koda"} / ${m.modelId || "model"}`)}</span>
                    ${
                      m.role === "assistant"
                        ? m.simulated
                          ? `<span class="verification-badge sandbox">SIMULATED SANDBOX</span>`
                          : `<span class="verification-badge ready">LIVE PROVIDER</span>`
                        : ""
                    }
                  </div>
                  <div class="message-telemetry">
                    ${m.contextItemCount ? `<span>${m.contextItemCount} ctx items</span>•` : ""}
                    <span>~${m.tokenEstimate || estimateTokens(m.content)} tok</span>
                    ${m.latencyMs ? `• <span>${m.latencyMs}ms</span>` : ""}
                    ${
                      m.role === "assistant"
                        ? `<button class="icon-btn" data-action="speak-message" data-msg-id="${escapeHTML(m.id)}" title="Read aloud via browser speechSynthesis">🔊 Speak</button>`
                        : ""
                    }
                  </div>
                </div>
                <div class="message-body">${formatMessageContent(m.content)}</div>
              </article>
            `
                  )
                  .join("")
          }

          ${
            state.isStreaming
              ? `
            <article class="message-card role-assistant ${selectedProvider?.implementationMode === "simulated_sandbox" ? "simulated-turn" : ""}">
              <div class="message-header">
                <div class="message-author">
                  <span class="role-tag assistant">assistant</span>
                  <span>${escapeHTML(selectedProvider?.id || "")} / ${escapeHTML(selectedModel?.id || "")} (Streaming SSE...)</span>
                </div>
                <button class="danger-btn" data-action="abort-stream">■ Stop Stream</button>
              </div>
              <div class="message-body">${formatMessageContent(state.streamingText)}<span class="streaming-cursor"></span></div>
            </article>
          `
              : ""
          }

          ${
            state.streamError
              ? `
            <div class="stream-error-banner">
              <div class="stream-error-title">⚠ ${escapeHTML(state.streamError.code || "STREAM_ERROR")} (${escapeHTML(state.streamError.providerId || "")}/${escapeHTML(state.streamError.modelId || "")})</div>
              <div>${escapeHTML(state.streamError.error)}</div>
              <div style="display:flex;gap:8px;margin-top:4px;">
                ${
                  state.streamError.code === "PROVIDER_CREDENTIALS_MISSING"
                    ? `<button class="primary-btn" style="padding:5px 10px;font-size:11px;" data-action="switch-to-sandbox">Switch to Koda Local Sandbox (Simulated)</button>
                       <button class="ghost-btn" data-action="open-settings">View Credential Setup</button>`
                    : ""
                }
                <button class="ghost-btn" data-action="dismiss-error">Dismiss</button>
              </div>
            </div>
          `
              : ""
          }
        </section>

        <!-- Composer Dock -->
        <footer class="composer-dock">
          ${!hasActiveAccount ? `
          <div class="gateway-banner" style="margin-bottom:8px;">
            <div class="gateway-banner__content">
              <span class="gateway-banner__icon">🔒</span>
              <span class="gateway-banner__msg"><strong>Strict Account Gateway Active:</strong> Zero connected accounts in Vault. Connect your Google or provider account to unlock real-time generation.</span>
            </div>
            <button type="button" class="primary-btn" style="padding:4px 10px;font-size:11px;" data-action="open-accounts">+ Connect Account</button>
          </div>` : ""}
          <form class="composer-box" id="composer-form">
            <textarea
              class="composer-textarea ${!hasActiveAccount ? "is-locked" : ""}"
              id="composer-textarea"
              placeholder="${!hasActiveAccount ? "🔒 Strict Account Gateway: Connect an account to start collaborating..." : `Send a message to ${escapeHTML(selectedModel?.displayName || "Koda")}... (Enter to send, Shift+Enter for newline)`}"
              ${state.isStreaming || !activeConv || !hasActiveAccount ? "disabled" : ""}
            >${escapeHTML(state.composerDraft)}</textarea>
            <div class="composer-toolbar">
              <div class="composer-tools-left">
                <button type="button" class="ghost-btn" data-action="open-add-context" title="Attach file or snippet to project context" ${!hasActiveAccount ? "disabled" : ""}>
                  📎 Attach Context
                </button>
                <button type="button" class="ghost-btn" data-action="open-context-preview" title="Inspect active system prompt & pinned context" ${!hasActiveAccount ? "disabled" : ""}>
                  🧠 Context (${pinnedItems.length} pinned)
                </button>
                <button
                  type="button"
                  class="ghost-btn voice-btn ${state.isRecordingVoice ? "recording" : ""}"
                  data-action="toggle-voice-input"
                  title="Browser Web Speech dictation"
                  ${!hasActiveAccount ? "disabled" : ""}
                >
                  🎙 ${state.isRecordingVoice ? "Listening..." : "Voice Input"}
                </button>
                ${state.voiceStatusNote ? `<span class="token-counter">${escapeHTML(state.voiceStatusNote)}</span>` : ""}
              </div>
              <div class="composer-tools-right">
                <span class="token-counter" title="Estimated tokens for prompt + pinned project context">
                  Draft ~${draftTokens} tok + Ctx ~${pinnedTokens} tok
                </span>
                <button
                  type="submit"
                  class="primary-btn ${!hasActiveAccount ? "locked" : ""}"
                  ${state.isStreaming || !activeConv || !hasActiveAccount ? "disabled" : ""}
                  title="${!hasActiveAccount ? "Account Required — Connect a provider account to enable prompt generation" : "Send Turn"}"
                >
                  ${!hasActiveAccount ? "🔒 Account Required" : state.isStreaming ? "Streaming..." : "Send Turn ↵"}
                </button>
              </div>
            </div>
          </form>
        </footer>
      </main>

      <!-- Right Context, Tools & Audit Inspector Rail -->
      <aside class="inspector-rail ${state.inspectorOpen ? "open" : ""}">
        <div class="inspector-tabs">
          <button class="inspector-tab ${state.inspectorTab === "context" ? "active" : ""}" data-action="switch-inspector-tab" data-tab="context">
            Context <span class="badge-count">${(activeProject?.contextItems || []).length}</span>
          </button>
          <button class="inspector-tab ${state.inspectorTab === "tools" ? "active" : ""}" data-action="switch-inspector-tab" data-tab="tools">
            Tools ${pendingApprovalCount > 0 ? `<span class="badge-count warn">${pendingApprovalCount}</span>` : `<span class="badge-count">${(state.tools || []).length}</span>`}
          </button>
          <button class="inspector-tab ${state.inspectorTab === "audit" ? "active" : ""}" data-action="switch-inspector-tab" data-tab="audit">
            Audit <span class="badge-count">${(state.auditLog || []).length}</span>
          </button>
          <button class="drawer-close-btn" data-action="toggle-inspector" title="Close inspector" aria-label="Close inspector">✕</button>
        </div>
        <div class="inspector-body">
          ${renderInspectorContent(state, activeProject)}
        </div>
      </aside>

      <!-- Mobile Bottom Navigation Bar -->
      <nav class="mobile-bottom-nav">
        <button class="mobile-nav-btn ${state.sidebarOpen ? "active" : ""}" data-action="toggle-sidebar">
          <span class="mobile-nav-icon">📁</span>
          <span>Projects</span>
        </button>
        <button class="mobile-nav-btn ${!state.sidebarOpen && !state.inspectorOpen ? "active" : ""}" data-action="close-all-drawers">
          <span class="mobile-nav-icon">💬</span>
          <span>Chat</span>
        </button>
        <button class="mobile-nav-btn ${state.inspectorOpen ? "active" : ""}" data-action="toggle-inspector">
          <span class="mobile-nav-icon">🔍</span>
          <span>Inspector</span>
          ${pendingApprovalCount > 0 ? `<span class="badge-count warn" style="position:absolute;top:4px;right:calc(50% - 20px);">${pendingApprovalCount}</span>` : ""}
        </button>
      </nav>
    </div>

    ${renderModal(state, activeProject)}
    ${renderGatewayOverlay(state)}
  `;

  bindInteractiveElements();
}

function bindInteractiveElements() {
  const projSwitcher = document.getElementById("project-switcher");
  if (projSwitcher) {
    projSwitcher.onchange = (e) => {
      state.activeProjectId = e.target.value;
      const convs = getProjectConversations(state.activeProjectId);
      state.activeConversationId = convs[0]?.id || null;
      state.streamError = null;
      renderApp();
    };
  }

  const searchInput = document.getElementById("thread-search-input");
  if (searchInput) {
    searchInput.oninput = (e) => {
      state.threadSearchQuery = e.target.value;
      renderApp();
      const refocused = document.getElementById("thread-search-input");
      if (refocused) {
        refocused.focus();
        refocused.setSelectionRange(refocused.value.length, refocused.value.length);
      }
    };
  }

  const provSelect = document.getElementById("provider-select");
  if (provSelect) {
    provSelect.onchange = async (e) => {
      state.selectedProviderId = e.target.value;
      const prov = getSelectedProvider();
      state.selectedModelId = prov?.models?.[0]?.id || "";
      state.streamError = null;
      const activeConv = getActiveConversation();
      if (activeConv) {
        await kodaAPI.updateConversation(activeConv.id, {
          providerId: state.selectedProviderId,
          modelId: state.selectedModelId,
        });
        await refreshWorkspace(true);
      } else {
        renderApp();
      }
    };
  }

  const modelSelect = document.getElementById("model-select");
  if (modelSelect) {
    modelSelect.onchange = async (e) => {
      state.selectedModelId = e.target.value;
      state.streamError = null;
      const activeConv = getActiveConversation();
      if (activeConv) {
        await kodaAPI.updateConversation(activeConv.id, {
          providerId: state.selectedProviderId,
          modelId: state.selectedModelId,
        });
        await refreshWorkspace(true);
      } else {
        renderApp();
      }
    };
  }

  const textarea = document.getElementById("composer-textarea");
  if (textarea) {
    textarea.oninput = (e) => {
      state.composerDraft = e.target.value;
      const counter = document.querySelector(".composer-tools-right .token-counter");
      const activeProject = getActiveProject();
      const pinnedTokens = (activeProject?.contextItems || [])
        .filter((i) => i.pinned)
        .reduce((sum, i) => sum + (i.tokenEstimate || 0), 0);
      if (counter) {
        counter.textContent = `Draft ~${estimateTokens(state.composerDraft)} tok + Ctx ~${pinnedTokens} tok`;
      }
    };
    textarea.onkeydown = (e) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        handleSendPrompt();
      }
    };
  }

  const composerForm = document.getElementById("composer-form");
  if (composerForm) {
    composerForm.onsubmit = (e) => {
      e.preventDefault();
      handleSendPrompt();
    };
  }

  const projectModalForm = document.getElementById("project-modal-form");
  if (projectModalForm) {
    projectModalForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(projectModalForm);
      const payload = {
        name: fd.get("name"),
        description: fd.get("description"),
        systemInstructions: fd.get("systemInstructions"),
      };
      const isEdit = projectModalForm.dataset.mode === "edit";
      if (isEdit && state.activeProjectId) {
        await kodaAPI.updateProject(state.activeProjectId, payload);
      } else {
        const created = await kodaAPI.createProject(payload);
        state.activeProjectId = created.id;
        const conv = await kodaAPI.createConversation({
          projectId: created.id,
          title: "Architecture & Setup",
          providerId: state.selectedProviderId,
          modelId: state.selectedModelId,
        });
        state.activeConversationId = conv.id;
      }
      state.activeModal = null;
      await refreshWorkspace(true);
    };
  }

  const filePicker = document.getElementById("context-file-picker");
  if (filePicker) {
    filePicker.onchange = (e) => {
      const file = e.target.files?.[0];
      if (!file) return;
      const reader = new FileReader();
      reader.onload = () => {
        const titleInput = document.getElementById("ctx-title-input");
        const pathInput = document.getElementById("ctx-path-input");
        const contentInput = document.getElementById("ctx-content-input");
        if (titleInput && !titleInput.value) titleInput.value = file.name;
        if (pathInput && !pathInput.value) pathInput.value = file.name;
        if (contentInput) contentInput.value = String(reader.result || "");
      };
      reader.readAsText(file);
    };
  }

  const addContextForm = document.getElementById("add-context-form");
  if (addContextForm) {
    addContextForm.onsubmit = async (e) => {
      e.preventDefault();
      if (!state.activeProjectId) return;
      const fd = new FormData(addContextForm);
      try {
        await kodaAPI.addContextItem(state.activeProjectId, {
          title: fd.get("title"),
          kind: fd.get("kind"),
          pathOrRef: fd.get("pathOrRef"),
          content: fd.get("content"),
          pinned: fd.get("pinned") === "on",
        });
        state.activeModal = null;
        state.inspectorTab = "context";
        await refreshWorkspace(true);
      } catch (err) {
        alert(`Context validation error: ${err.message}`);
      }
    };
  }

  const invokeToolForm = document.getElementById("invoke-tool-form");
  if (invokeToolForm) {
    invokeToolForm.onsubmit = async (e) => {
      e.preventDefault();
      if (!state.activeProjectId) return;
      const toolId = invokeToolForm.dataset.toolId;
      const fd = new FormData(invokeToolForm);
      const args = {};
      for (const [k, v] of fd.entries()) {
        if (k !== "reason") args[k] = String(v);
      }
      await kodaAPI.requestTool({
        projectId: state.activeProjectId,
        conversationId: state.activeConversationId || "",
        toolId,
        arguments: args,
        reason: String(fd.get("reason") || ""),
      });
      state.activeModal = null;
      state.inspectorTab = "tools";
      await refreshWorkspace(true);
    };
  }

  const addProfileEmailForm = document.getElementById("add-profile-email-form");
  if (addProfileEmailForm) {
    addProfileEmailForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(addProfileEmailForm);
      const email = String(fd.get("email") || "").trim();
      if (!email) return;
      try {
        const updated = await kodaAPI.addProfileEmail(email);
        state.profile = updated;
        renderApp();
      } catch (err) {
        alert(`Failed to add email: ${err.message}`);
      }
    };
  }

  const connectSessionForm = document.getElementById("connect-account-session-form");
  if (connectSessionForm) {
    connectSessionForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(connectSessionForm);
      const providerId = String(fd.get("providerId") || "").trim();
      const email = String(fd.get("email") || "").trim();
      const accountTier = String(fd.get("accountTier") || "Pro").trim();
      const secret = String(fd.get("secret") || "").trim();
      try {
        await kodaAPI.connectAccount({
          providerId,
          label: `${providerId.toUpperCase()} (${email})`,
          email,
          accountTier,
          secret,
        });
        state.connectProviderId = null;
        state.connectProviderName = null;
        const updated = await kodaAPI.listAccounts();
        state.accounts = updated.accounts || [];
        renderApp();
      } catch (err) {
        alert(`Failed to connect account: ${err.message}`);
      }
    };
  }

  const addAccountForm = document.getElementById("add-account-form");
  if (addAccountForm) {
    addAccountForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(addAccountForm);
      try {
        await kodaAPI.addAccount({
          providerId: fd.get("provider"),
          label: fd.get("label"),
          secret: fd.get("secret"),
          priority: parseInt(fd.get("priority") || "1", 10),
          tpmLimit: parseInt(fd.get("tpmLimit") || "0", 10),
          rpmLimit: parseInt(fd.get("rpmLimit") || "0", 10),
        });
        const updated = await kodaAPI.listAccounts();
        state.accounts = updated.accounts || [];
        renderApp();
      } catch (err) {
        alert(`Failed to add account: ${err.message}`);
      }
    };
  }

  const debateLauncherForm = document.getElementById("debate-launcher-form");
  if (debateLauncherForm) {
    debateLauncherForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(debateLauncherForm);
      const prompt = String(fd.get("prompt") || "").trim();
      const rounds = parseInt(fd.get("rounds") || "1", 10);
      const includeContext = fd.get("includeContext") === "true";
      if (!prompt) return;
      await executeDebateStream(prompt, rounds, includeContext);
    };
  }
}

async function handleSendPrompt() {
  const activeAccounts = (state.accounts || []).filter((a) => a.status === "active");
  if (activeAccounts.length === 0) {
    state.streamError = {
      code: "ACCOUNT_REQUIRED",
      error: "Strict Account Gateway: An active connected account is required to generate responses. Please connect an account in the Connected Accounts Hub.",
    };
    state.activeModal = "accounts";
    renderApp();
    return;
  }

  const promptText = state.composerDraft.trim();
  const activeConv = getActiveConversation();
  if (!promptText || !activeConv || state.isStreaming) return;

  state.composerDraft = "";
  state.isStreaming = true;
  state.streamingText = "";
  state.streamError = null;
  state.abortController = new AbortController();
  renderApp();
  scrollToBottom();

  try {
    await kodaAPI.streamMessage(
      activeConv.id,
      {
        content: promptText,
        providerId: state.selectedProviderId,
        modelId: state.selectedModelId,
      },
      {
        onMeta(meta) {
          if (meta.userMessage) {
            activeConv.messages = [...(activeConv.messages || []), meta.userMessage];
            renderApp();
            scrollToBottom();
          }
        },
        onDelta(chunk) {
          state.streamingText += chunk;
          renderApp();
          scrollToBottom();
        },
        onDone() {
          state.isStreaming = false;
          state.streamingText = "";
        },
        onError(errPayload) {
          state.isStreaming = false;
          state.streamingText = "";
          state.streamError = errPayload;
        },
      },
      state.abortController.signal
    );
  } catch (err) {
    if (err.name !== "AbortError") {
      state.streamError = {
        code: "NETWORK_OR_STREAM_ERROR",
        error: err.message,
        providerId: state.selectedProviderId,
        modelId: state.selectedModelId,
      };
    }
  } finally {
    state.isStreaming = false;
    state.abortController = null;
    await refreshWorkspace(true);
    scrollToBottom();
  }
}

function scrollToBottom() {
  const vp = document.getElementById("messages-viewport");
  if (vp) {
    vp.scrollTop = vp.scrollHeight;
  }
}

function toggleVoiceDictation() {
  const SpeechRec = window.SpeechRecognition || window.webkitSpeechRecognition;
  if (!SpeechRec) {
    state.voiceStatusNote = "Browser SpeechRecognition API not available in this browser.";
    renderApp();
    return;
  }

  if (state.isRecordingVoice && recognitionInstance) {
    recognitionInstance.stop();
    state.isRecordingVoice = false;
    state.voiceStatusNote = "";
    renderApp();
    return;
  }

  recognitionInstance = new SpeechRec();
  recognitionInstance.lang = "en-US";
  recognitionInstance.interimResults = false;
  recognitionInstance.maxAlternatives = 1;

  recognitionInstance.onstart = () => {
    state.isRecordingVoice = true;
    state.voiceStatusNote = "Listening via browser Web Speech API...";
    renderApp();
  };

  recognitionInstance.onresult = (event) => {
    const transcript = event.results?.[0]?.[0]?.transcript || "";
    if (transcript) {
      state.composerDraft = (state.composerDraft ? state.composerDraft + " " : "") + transcript;
    }
  };

  recognitionInstance.onerror = (event) => {
    state.isRecordingVoice = false;
    state.voiceStatusNote = `Voice error: ${event.error}`;
    renderApp();
  };

  recognitionInstance.onend = () => {
    state.isRecordingVoice = false;
    renderApp();
  };

  recognitionInstance.start();
}

function speakMessageContent(msgId) {
  if (!window.speechSynthesis) {
    alert("Browser speechSynthesis API is not supported in this environment.");
    return;
  }
  const activeConv = getActiveConversation();
  const msg = (activeConv?.messages || []).find((m) => m.id === msgId);
  if (!msg) return;

  window.speechSynthesis.cancel();
  const utter = new SpeechSynthesisUtterance(msg.content.replace(/[#>*_`]/g, ""));
  window.speechSynthesis.speak(utter);
}

async function executeDebateStream(prompt, rounds = 1, includeContext = true) {
  state.activeDebate = {
    prompt,
    stage: "generation",
    contributions: [],
    critiques: [],
    report: null,
    isApproved: false,
    isPinned: false,
  };
  state.isDebating = true;
  state.activeModal = null;
  renderApp();
  scrollToBottom();

  state.debateAbortController = new AbortController();
  try {
    await kodaAPI.streamDebate(
      {
        prompt,
        rounds,
        projectId: includeContext ? (state.activeProjectId || "") : "",
        conversationId: state.activeConversationId || "",
      },
      {
        onStage(ev) {
          if (state.activeDebate) {
            state.activeDebate.stage = ev.stage;
            renderApp();
          }
        },
        onModel(contrib) {
          if (state.activeDebate) {
            state.activeDebate.contributions = [...state.activeDebate.contributions, contrib];
            renderApp();
          }
        },
        onCritique(crit) {
          if (state.activeDebate) {
            state.activeDebate.critiques = [...state.activeDebate.critiques, crit];
            renderApp();
          }
        },
        onReport(rep) {
          if (state.activeDebate) {
            state.activeDebate.report = rep;
            state.activeDebate.stage = "gate";
            renderApp();
          }
        },
        onError(err) {
          state.streamError = err;
          state.isDebating = false;
          renderApp();
        },
        onDone() {
          state.isDebating = false;
          if (state.activeDebate && state.activeDebate.stage !== "gate") {
            state.activeDebate.stage = "completed";
          }
          renderApp();
        },
      },
      state.debateAbortController.signal
    );
  } catch (err) {
    if (err.name !== "AbortError") {
      alert(`Debate stream error: ${err.message}`);
    }
  } finally {
    state.isDebating = false;
    state.debateAbortController = null;
    renderApp();
  }
}

// Global delegated click handler
document.addEventListener("click", async (e) => {
  const target = e.target.closest("[data-action]");
  if (!target) return;

  const action = target.dataset.action;

  if (action === "close-modal-backdrop" && e.target !== target) {
    return;
  }

  switch (action) {
    case "close-modal":
    case "close-modal-backdrop":
      state.activeModal = null;
      renderApp();
      break;

    case "quick-connect-primary":
      await kodaAPI.connectAccount({
        providerId: "chatgpt",
        label: "Primary Google Identity",
        email: state.profile?.email || "",
        accountTier: "Plus / Pro",
      });
      await refreshWorkspace(true);
      state.activeModal = null;
      renderApp();
      break;

    case "quick-connect-provider": {
      const prov = target.dataset.provider || "chatgpt";
      await kodaAPI.connectAccount({
        providerId: prov,
        label: `${prov.toUpperCase()} Session`,
        email: state.profile?.email || "",
        accountTier: "Active Session",
      });
      await refreshWorkspace(true);
      state.activeModal = null;
      renderApp();
      break;
    }

    case "open-new-project":
      state.activeModal = "new-project";
      renderApp();
      break;

    case "open-edit-project":
      state.activeModal = "edit-project";
      renderApp();
      break;

    case "delete-active-project":
      if (state.activeProjectId && confirm("Delete this project and all its conversations?")) {
        await kodaAPI.deleteProject(state.activeProjectId);
        state.activeModal = null;
        await refreshWorkspace(false);
      }
      break;

    case "open-add-context":
      state.activeModal = "add-context";
      renderApp();
      break;

    case "open-context-preview":
      if (!state.activeProjectId) break;
      state.contextPreviewData = await kodaAPI.contextPreview(state.activeProjectId);
      state.activeModal = "context-preview";
      renderApp();
      break;

    case "open-settings":
      state.activeModal = "settings";
      renderApp();
      break;

    case "toggle-sidebar":
      state.sidebarOpen = !state.sidebarOpen;
      if (state.sidebarOpen && typeof window !== "undefined" && window.innerWidth <= 1100) {
        state.inspectorOpen = false;
      }
      renderApp();
      break;

    case "toggle-inspector":
      state.inspectorOpen = !state.inspectorOpen;
      if (state.inspectorOpen && typeof window !== "undefined" && window.innerWidth <= 1100) {
        state.sidebarOpen = false;
      }
      renderApp();
      break;

    case "close-all-drawers":
      state.sidebarOpen = false;
      state.inspectorOpen = false;
      renderApp();
      break;

    case "switch-inspector-tab":
      state.inspectorTab = target.dataset.tab || "context";
      renderApp();
      break;

    case "new-conversation":
      if (!state.activeProjectId) break;
      {
        const created = await kodaAPI.createConversation({
          projectId: state.activeProjectId,
          title: "New Workspace Thread",
          providerId: state.selectedProviderId,
          modelId: state.selectedModelId,
        });
        state.activeConversationId = created.id;
        state.streamError = null;
        if (typeof window !== "undefined" && window.innerWidth <= 1100) {
          state.sidebarOpen = false;
        }
        await refreshWorkspace(true);
      }
      break;

    case "select-conversation":
      state.activeConversationId = target.dataset.convId;
      state.streamError = null;
      if (typeof window !== "undefined" && window.innerWidth <= 1100) {
        state.sidebarOpen = false;
      }
      {
        const conv = getActiveConversation();
        if (conv) {
          state.selectedProviderId = conv.providerId;
          state.selectedModelId = conv.modelId;
        }
      }
      renderApp();
      scrollToBottom();
      break;

    case "delete-conversation":
      e.stopPropagation();
      if (target.dataset.convId) {
        await kodaAPI.deleteConversation(target.dataset.convId);
        await refreshWorkspace(true);
      }
      break;

    case "toggle-pin":
      if (state.activeProjectId && target.dataset.itemId) {
        await kodaAPI.toggleContextPin(state.activeProjectId, target.dataset.itemId);
        await refreshWorkspace(true);
      }
      break;

    case "delete-context":
      if (state.activeProjectId && target.dataset.itemId) {
        await kodaAPI.deleteContextItem(state.activeProjectId, target.dataset.itemId);
        await refreshWorkspace(true);
      }
      break;

    case "open-invoke-tool":
      state.selectedToolId = target.dataset.toolId;
      state.activeModal = "invoke-tool";
      renderApp();
      break;

    case "resolve-approval":
      if (target.dataset.approvalId) {
        const approve = target.dataset.approve === "true";
        await kodaAPI.resolveApproval(target.dataset.approvalId, approve);
        await refreshWorkspace(true);
      }
      break;

    case "abort-stream":
      if (state.abortController) {
        state.abortController.abort();
      }
      break;

    case "switch-to-sandbox":
      state.selectedProviderId = "koda-sandbox";
      state.selectedModelId = "koda-diagnostic-v1";
      state.streamError = null;
      if (state.activeConversationId) {
        await kodaAPI.updateConversation(state.activeConversationId, {
          providerId: "koda-sandbox",
          modelId: "koda-diagnostic-v1",
        });
      }
      await refreshWorkspace(true);
      break;

    case "dismiss-error":
      state.streamError = null;
      renderApp();
      break;

    case "toggle-voice-input":
      toggleVoiceDictation();
      break;

    case "speak-message":
      speakMessageContent(target.dataset.msgId);
      break;

    case "launch-executive-assessment":
      {
        const proj = getActiveProject();
        if (!proj) break;
        state.isDeliverablePinned = false;
        try {
          const plan = await kodaAPI.generatePlan({
            projectId: proj.id,
            conversationId: state.activeConversationId || "",
            goal: "Prepare an executive launch assessment for Koda and kodadev.in",
          });
          state.activePlan = plan;
          state.isExecutingPlan = true;
          renderApp();

          state.planAbortController = new AbortController();
          await kodaAPI.executePlanStream(
            { plan: state.activePlan },
            {
              onEvent: (ev) => {
                if (ev.type === "step_started" && ev.step) {
                  if (state.activePlan && state.activePlan.steps[ev.stepIndex]) {
                    state.activePlan.steps[ev.stepIndex].status = "in_progress";
                    state.activePlan.currentStepIndex = ev.stepIndex;
                  }
                  renderApp();
                } else if (ev.type === "step_completed" && ev.step) {
                  if (state.activePlan && state.activePlan.steps[ev.stepIndex]) {
                    state.activePlan.steps[ev.stepIndex] = ev.step;
                  }
                  renderApp();
                } else if (ev.type === "plan_completed") {
                  if (state.activePlan) {
                    state.activePlan.status = "completed";
                    state.activePlan.deliverable = ev.deliverable;
                  }
                  state.isExecutingPlan = false;
                  renderApp();
                } else if (ev.type === "plan_failed") {
                  if (state.activePlan) {
                    state.activePlan.status = "failed";
                  }
                  state.isExecutingPlan = false;
                  renderApp();
                }
              },
              onError: (err) => {
                state.isExecutingPlan = false;
                renderApp();
              },
              onDone: () => {
                state.isExecutingPlan = false;
                renderApp();
              },
            },
            state.planAbortController.signal
          );
        } catch (err) {
          alert(`Plan execution error: ${err.message}`);
          state.isExecutingPlan = false;
          renderApp();
        }
      }
      break;

    case "pin-deliverable-to-context":
      if (state.activeProjectId && state.activePlan?.deliverable) {
        try {
          await kodaAPI.addContextItem(state.activeProjectId, {
            title: "Executive Launch Assessment // kodadev.in",
            kind: "architecture_pin",
            content: state.activePlan.deliverable,
            pinned: true,
          });
          state.isDeliverablePinned = true;
          state.inspectorTab = "context";
          await refreshWorkspace(true);
        } catch (err) {
          alert(`Failed to pin deliverable: ${err.message}`);
        }
      }
      break;

    case "dismiss-plan":
      state.activePlan = null;
      state.isExecutingPlan = false;
      renderApp();
      break;

    case "open-accounts":
      state.activeModal = "accounts";
      state.connectProviderId = null;
      state.connectProviderName = null;
      renderApp();
      break;

    case "open-connect-provider":
      state.connectProviderId = target.dataset.providerId;
      state.connectProviderName = target.dataset.providerName;
      renderApp();
      break;

    case "cancel-connect-provider":
      state.connectProviderId = null;
      state.connectProviderName = null;
      renderApp();
      break;

    case "remove-profile-email":
      if (target.dataset.email && confirm(`Remove linked email "${target.dataset.email}"?`)) {
        try {
          const updated = await kodaAPI.removeProfileEmail(target.dataset.email);
          state.profile = updated;
          renderApp();
        } catch (err) {
          alert(`Failed to remove email: ${err.message}`);
        }
      }
      break;

    case "toggle-account":
      if (target.dataset.accountId) {
        const enabled = target.dataset.enabled === "true";
        await kodaAPI.toggleAccount(target.dataset.accountId, enabled);
        const updated = await kodaAPI.listAccounts();
        state.accounts = updated.accounts || [];
        renderApp();
      }
      break;

    case "delete-account":
      if (target.dataset.accountId && confirm("Remove this federated account from local vault?")) {
        await kodaAPI.deleteAccount(target.dataset.accountId);
        const updated = await kodaAPI.listAccounts();
        state.accounts = updated.accounts || [];
        renderApp();
      }
      break;

    case "open-debate-launcher":
      state.activeModal = "debate-launcher";
      renderApp();
      break;

    case "approve-debate-consensus":
      if (state.activeDebate) {
        state.activeDebate.isApproved = true;
        renderApp();
      }
      break;

    case "pin-debate-to-context":
      if (state.activeProjectId && state.activeDebate?.report) {
        try {
          const body = state.activeDebate.report.synthesizedBody || state.activeDebate.report.synthesized_answer || "";
          await kodaAPI.addContextItem(state.activeProjectId, {
            title: "Consensus Synthesis // " + (state.activeDebate.prompt ? state.activeDebate.prompt.slice(0, 40) : "Debate"),
            kind: "architecture_pin",
            content: body,
            pinned: true,
          });
          state.activeDebate.isPinned = true;
          state.inspectorTab = "context";
          await refreshWorkspace(true);
        } catch (err) {
          alert(`Failed to pin debate report: ${err.message}`);
        }
      }
      break;

    case "dismiss-debate":
      state.activeDebate = null;
      state.isDebating = false;
      renderApp();
      break;

    case "reset-workspace":
      if (confirm("Reset all projects, conversations, and approvals back to initial Genesis state?")) {
        await kodaAPI.resetWorkspace();
        state.activeModal = null;
        await refreshWorkspace(false);
      }
      break;
  }
});

// Bootstrap application on load
refreshWorkspace(false).catch((err) => {
  const root = document.getElementById("koda-app");
  if (root) {
    root.innerHTML = `<div class="boot-screen"><p class="boot-label" style="color:var(--accent-rose);">FAILED TO CONNECT TO KODA DAEMON: ${escapeHTML(err.message)}</p></div>`;
  }
});
