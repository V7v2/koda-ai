// koda-store.js — Minimal reactive store for Koda UI
// Replaces React/Zustand with a plain JS observable.

const _subs = new Set();
let _state = {
  // ── Connection ────────────────────────────────────────────────────────────
  conn: "closed",          // "live" | "reconnecting" | "closed"

  // ── Router ────────────────────────────────────────────────────────────────
  router: {
    state: "idle",          // "idle"|"analyzing"|"routed"|"overridden"|"fallback"|"failed"
    model: null,
    account_id: null,
    est_ms: null,
    est_cost: null,
    reason: null,
    signals: [],
    mode: "auto",           // "auto" | "pinned" | "debate"
    fallback_from: null,
    fallback_to: null,
    error_code: null,
    error_msg: null,
  },

  // ── Conversations & Multi-Provider Context ──────────────────────────────
  conversations: [],        // domain.Conversation[]
  activeConversationId: null, // string | null
  providers: [],            // domain.ProviderInfo[]
  projects: [],             // domain.Project[]
  selectedProviderId: "auto",
  selectedModelId: "auto",

  // ── Vault ─────────────────────────────────────────────────────────────────
  accounts: [],             // domain.Account[]
  vaultOpen: false,         // slide-over drawer
  vaultCollapsed: true,     // closed by default
  sidebarExpanded: typeof window !== "undefined" ? window.innerWidth > 900 : true,

  // ── Debate / Feed ─────────────────────────────────────────────────────────
  debateId: null,
  participants: [],         // { id, model, account_id }
  rounds: [],               // { round, kind, items: TurnCard[] }
  traceNodes: [],           // { id, state: "pending"|"live"|"done"|"failed"|"dissent" }
  traceProgress: 0,         // 0–1, drives --trace-p CSS var

  // ── Consensus ─────────────────────────────────────────────────────────────
  consensus: {
    state: "idle",          // "idle"|"forming"|"reached"|"split"|"failed"
    stances: [],            // { participant_id, stance: "agree"|"dissent"|"abstain" }
    answer: null,
    agree_count: 0,
    total: 0,
    dissents: [],           // { participant_id, reason }
    draft: null,
  },

  // ── Composer ──────────────────────────────────────────────────────────────
  composer: {
    draft: "",
    state: "empty",         // "empty"|"ready"|"sending"|"locked"|"error"
    queued: 0,
  },

  // ── UI ────────────────────────────────────────────────────────────────────
  routerOpen: false,        // mobile sheet
  activeTab: "feed",        // "feed"|"router"|"vault" (mobile)
  toast: null,              // { msg, kind: "ok"|"err" }
  scrollAtBottom: true,
  closeStream: null,        // cleanup fn from openKodaStream

  // ── Intelligent Routing & Account Center ──────────────────────────────────
  routingPreferences: {
    defaultCodingPolicy: "ask_each_time",
    multiModelCollaboration: false,
    providerAssignments: {
      general: "gemini",
      coding: "",
      research: "perplexity",
      design_uiux: "claude",
      analysis_synthesis: "gemini",
    },
  },
  targetEcosystems: [],     // domain.ProviderInfo[] for 12 ecosystems
  pendingCodingTask: null,  // { prompt, eligibleProviders, unavailableProviders }
  pendingCollaboration: null, // { prompt, targets }
  accountCenterModalOpen: false,
  googleAuthModalOpen: false,
  googleAuthDetailsOpen: false,

  // ── Bootstrap ─────────────────────────────────────────────────────────────
  bootstrapped: false,
  sessionToken: "",
  profile: null,
  googleAuth: {
    configured: false,
    authenticated: false,
    user: null,
  },
  nativeAuth: {
    enabled: true,
    authenticated: false,
    authMethod: "",
    user: null,
    emailProviderConfigured: false,
  },
  authModalOpen: false,
  authModalMode: "entry", // "entry" | "password" | "signup" | "verify" | "forgot" | "reset"
  authModalEmail: "",
  authModalLoading: false,
  authModalError: "",
  authModalNotice: "",

  // ── Inspector & Bounded Agent Runtime ───────────────────────────────────
  inspectorTab: "context",  // "context" | "tasks" | "tools" | "evidence" | "vault"
  evidenceLedger: [],
  evidenceFilter: "all",
  workflowStep: 1,
  snapshotVerifyModalOpen: false,
  snapshotVerifyResult: null,
  tools: [],
  toolApprovals: [],
  auditLog: [],
  activeProjectId: "proj_genesis01",
  contextPreviewModal: null, // { assembledPrompt, estimatedTokens } | null
  addContextModalOpen: false,

  // ── Cooldowns ─────────────────────────────────────────────────────────────
  cooldowns: {},            // accountId → seconds remaining

  // ── API Keys & AiRouter ───────────────────────────────────────────────────
  userApiKeys: [],          // [{ providerId, baseUrl, maskedSecret, configured, updatedAt }]
  airouterConfigured: false,
  apiKeysModalOpen: false,  // modal open flag
  modelMenuOpen: false,     // custom manual model picker popover
  routingMode: "auto",      // "auto" | "manual"
  executableModels: [],     // backend-known models with configured/executable flags
  userModelPreferences: { routingMode: "auto", preferredManualModel: "", enabledModels: [] },
  hasConfiguredProviders: false,
};

export function getState() { return _state; }

export function setState(patch) {
  _state = deepMerge(_state, patch);
  if (patch.conversations && typeof window !== "undefined") {
    try {
      const email = _state.googleAuth?.user?.email || _state.profile?.email || "guest";
      localStorage.setItem(`koda_conversations_v2_${email}`, JSON.stringify(_state.conversations));
    } catch (_) {}
  }
  _subs.forEach(fn => fn(_state));
}

export function subscribe(fn) {
  _subs.add(fn);
  return () => _subs.delete(fn);
}

// ─── Turn card management ─────────────────────────────────────────────────────
export function ensureRound(roundNum, kind) {
  const rounds = [..._state.rounds];
  if (!rounds.find(r => r.round === roundNum)) {
    rounds.push({ round: roundNum, kind: kind || "initial", items: [] });
    rounds.sort((a, b) => a.round - b.round);
    setState({ rounds });
  }
}

export function ensureTurn(participantId, roundNum) {
  const rounds = _state.rounds.map(r => {
    if (r.round !== roundNum) return r;
    const existing = r.items.find(i => i.participant_id === participantId);
    if (existing) return r;
    return {
      ...r,
      items: [
        ...r.items,
        {
          participant_id: participantId,
          round: roundNum,
          state: "queued",   // "queued"|"opening"|"streaming"|"complete"|"collapsed"|"interrupted"|"errored"|"superseded"
          text: "",
          tokens: 0,
          elapsed_ms: 0,
          collapsed: false,
          replies_to: null,
        }
      ]
    };
  });
  setState({ rounds });
}

export function updateTurn(participantId, roundNum, patch) {
  const rounds = _state.rounds.map(r => {
    if (r.round !== roundNum) return r;
    return {
      ...r,
      items: r.items.map(i =>
        i.participant_id === participantId ? { ...i, ...patch } : i
      )
    };
  });
  setState({ rounds });
}

export function appendTurnText(participantId, roundNum, text) {
  const rounds = _state.rounds.map(r => {
    if (r.round !== roundNum) return r;
    return {
      ...r,
      items: r.items.map(i =>
        i.participant_id === participantId
          ? { ...i, text: i.text + text }
          : i
      )
    };
  });
  setState({ rounds });
}

// ─── Trace ───────────────────────────────────────────────────────────────────
export function addTraceNode(id, initialState = "pending") {
  const nodes = [..._state.traceNodes];
  if (!nodes.find(n => n.id === id)) {
    nodes.push({ id, state: initialState });
    setState({ traceNodes: nodes });
  }
}

export function setTraceNode(id, nodeState) {
  const nodes = _state.traceNodes.map(n => n.id === id ? { ...n, state: nodeState } : n);
  const done = nodes.filter(n => n.state === "done" || n.state === "failed").length;
  const total = nodes.length;
  const progress = total > 0 ? done / total : 0;
  setState({ traceNodes: nodes, traceProgress: progress });
}

// ─── Cooldown ticker (1Hz shared, §6.3) ──────────────────────────────────────
let _cooldownInterval = null;

export function startCooldown(accountId, seconds) {
  const cooldowns = { ..._state.cooldowns, [accountId]: seconds };
  setState({ cooldowns });
  if (!_cooldownInterval) {
    _cooldownInterval = setInterval(() => {
      const next = { ..._state.cooldowns };
      let anyLeft = false;
      for (const [id, rem] of Object.entries(next)) {
        if (rem > 0) { next[id] = rem - 1; anyLeft = true; }
        else { delete next[id]; }
      }
      setState({ cooldowns: next });
      if (!anyLeft) { clearInterval(_cooldownInterval); _cooldownInterval = null; }
    }, 1000);
  }
}

// ─── Toast ────────────────────────────────────────────────────────────────────
let _toastTimer = null;
export function showToast(msg, kind = "ok", durationMs = 4000) {
  if (_toastTimer) clearTimeout(_toastTimer);
  setState({ toast: { msg, kind } });
  _toastTimer = setTimeout(() => setState({ toast: null }), durationMs);
}

// ─── Helpers ─────────────────────────────────────────────────────────────────
function deepMerge(base, patch) {
  if (typeof patch !== "object" || patch === null) return patch;
  const out = { ...base };
  for (const [k, v] of Object.entries(patch)) {
    if (typeof v === "object" && v !== null && !Array.isArray(v) && typeof base[k] === "object" && base[k] !== null && !Array.isArray(base[k])) {
      out[k] = deepMerge(base[k], v);
    } else {
      out[k] = v;
    }
  }
  return out;
}

export function participantLabel(id) {
  return _state.participants.find(p => p.id === id)?.model || id;
}

export function accountLabel(id) {
  return _state.accounts.find(a => a.id === id)?.label || id;
}

export function resetFeed() {
  setState({
    debateId: null,
    participants: [],
    rounds: [],
    traceNodes: [],
    traceProgress: 0,
    consensus: {
      state: "idle",
      stances: [],
      answer: null,
      agree_count: 0,
      total: 0,
      dissents: [],
      draft: null,
    },
    router: {
      ..._state.router,
      state: "idle",
      signals: [],
      fallback_from: null,
      fallback_to: null,
      error_code: null,
      error_msg: null,
    }
  });
}

// ── Conversation Helpers ────────────────────────────────────────────────────
export function getActiveConversation() {
  return _state.conversations.find(c => c.id === _state.activeConversationId) || null;
}

export function setActiveConversation(id) {
  const conv = _state.conversations.find(c => c.id === id);
  if (conv) {
    if ((_state.routingMode || "auto") === "auto") {
      setState({
        activeConversationId: id,
        selectedProviderId: "auto",
        selectedModelId: "auto",
      });
    } else {
      setState({
        activeConversationId: id,
      });
    }
  }
}

export function appendMessageToActive(msg) {
  const activeId = _state.activeConversationId;
  if (!activeId) return;
  const conversations = _state.conversations.map(c => {
    if (c.id !== activeId) return c;
    return { ...c, messages: [...(c.messages || []), msg] };
  });
  setState({ conversations });
}

export function updateActiveMessage(msgId, patch) {
  const activeId = _state.activeConversationId;
  if (!activeId) return;
  const conversations = _state.conversations.map(c => {
    if (c.id !== activeId) return c;
    const messages = (c.messages || []).map(m => m.id === msgId ? { ...m, ...patch } : m);
    return { ...c, messages };
  });
  setState({ conversations });
}

export function appendActiveAssistantDelta(msgId, chunk) {
  const activeId = _state.activeConversationId;
  if (!activeId) return;
  const conv = (_state.conversations || []).find(c => c.id === activeId);
  if (!conv || !conv.messages) return;
  const msg = conv.messages.find(m => m.id === msgId);
  if (msg) {
    msg.content = (msg.content || "") + chunk;
  }
}

export function updateConversationTitle(convId, title) {
  if (!convId || !title) return;
  const conversations = _state.conversations.map(c => {
    if (c.id !== convId) return c;
    return { ...c, title };
  });
  setState({ conversations });
}
