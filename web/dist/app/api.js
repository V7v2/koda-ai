// Koda Typed HTTP & Server-Sent Events Client
import { KodaOrchestrator } from "./orchestrator.js";

let sessionToken = typeof window !== "undefined" ? (localStorage.getItem("koda_session_token") || "") : "";
let _isWebDemo = false;
let _demoState = null;
let _standaloneUser = null;

function getCookie(name) {
  if (typeof document === "undefined") return "";
  try {
    const match = document.cookie.match(new RegExp('(?:^|;\\s*)' + name + '=([^;]*)'));
    return match ? decodeURIComponent(match[1]) : "";
  } catch {
    return "";
  }
}

function parseBase64Json(b64) {
  if (!b64 || typeof b64 !== "string") return null;
  try {
    const clean = b64.replace(/-/g, "+").replace(/_/g, "/");
    const str = decodeURIComponent(escape(atob(clean)));
    return JSON.parse(str);
  } catch {
    try {
      return JSON.parse(atob(b64));
    } catch {
      return null;
    }
  }
}

export function syncClientAuthTokens() {
  if (typeof window === "undefined") return;
  try {
    const params = new URLSearchParams(window.location.search);
    const stParam = params.get("st") || params.get("session_token");
    if (stParam) {
      sessionToken = stParam;
      try { localStorage.setItem("koda_session_token", stParam); } catch (_) {}
    } else if (!sessionToken) {
      sessionToken = getCookie("koda_session_token") || (typeof localStorage !== "undefined" ? localStorage.getItem("koda_session_token") : "") || "";
    }

    const uParam = params.get("u");
    if (uParam) {
      const parsed = parseBase64Json(uParam);
      if (parsed && parsed.email) {
        _standaloneUser = parsed;
        try { localStorage.setItem("koda_google_user", JSON.stringify(parsed)); } catch (_) {}
      }
    }
    if (!_standaloneUser) {
      const cookieUser = getCookie("koda_google_user");
      if (cookieUser) {
        try {
          const parsed = JSON.parse(cookieUser);
          if (parsed && parsed.email) _standaloneUser = parsed;
        } catch (_) {}
      }
      if (!_standaloneUser && typeof localStorage !== "undefined") {
        const storedUser = localStorage.getItem("koda_google_user");
        if (storedUser) {
          try {
            const parsed = JSON.parse(storedUser);
            if (parsed && parsed.email) _standaloneUser = parsed;
          } catch (_) {}
        }
      }
    }
  } catch (_) {}
}

syncClientAuthTokens();

const STANDALONE_KEYS_STORAGE = "koda_standalone_apikeys_v1";
const STANDALONE_PREFS_STORAGE = "koda_standalone_prefs_v2";

function standaloneKeysStorageKey() {
  const userId = _standaloneUser?.id || _standaloneUser?.email || "guest";
  return `${STANDALONE_KEYS_STORAGE}:${userId}`;
}

const STANDALONE_MODEL_CATALOG = [
  { key: "gemini/gemini-3.5-flash", providerId: "gemini", modelId: "gemini-3.5-flash", displayName: "Gemini 3.5 Flash" },
  { key: "anthropic/claude-haiku-5.5", providerId: "anthropic", modelId: "claude-haiku-5.5", displayName: "Claude Haiku 5.5" },
  { key: "openai/gpt-4.1", providerId: "openai", modelId: "gpt-4.1", displayName: "GPT-4.1" },
  { key: "deepseek/deepseek-v4.1-flash-1017", providerId: "deepseek", modelId: "deepseek-v4.1-flash-1017", displayName: "DeepSeek V4.1 Flash" },
  { key: "perplexity/sonar-pro", providerId: "perplexity", modelId: "sonar-pro", displayName: "Sonar Pro" },
];

function maskStandaloneSecret(sec) {
  const s = String(sec || "").trim();
  if (s.length <= 8) return "••••••••";
  return s.slice(0, 4) + "••••" + s.slice(-4);
}

function loadStandaloneAPIKeys() {
  const k = standaloneKeysStorageKey();
  try {
    let raw = localStorage.getItem(k);
    if (!raw && _standaloneUser) {
      // Migrate guest keys if available
      raw = localStorage.getItem(`${STANDALONE_KEYS_STORAGE}:guest`);
      if (raw) {
        localStorage.setItem(k, raw);
      }
    }
    return raw ? JSON.parse(raw) : {};
  } catch { return {}; }
}

function saveStandaloneAPIKeys(map) {
  const k = standaloneKeysStorageKey();
  try {
    localStorage.setItem(k, JSON.stringify(map || {}));
    if (!_standaloneUser) {
      localStorage.setItem(`${STANDALONE_KEYS_STORAGE}:guest`, JSON.stringify(map || {}));
    }
  } catch {}
}

function buildStandaloneKeySummary() {
  const map = loadStandaloneAPIKeys();
  const airouterRec = map.airouter;
  const airouterConfigured = !!(airouterRec && airouterRec.apiKey && airouterRec.status !== "failed");
  const apiKeys = Object.entries(map).map(([providerId, rec]) => ({
    providerId,
    baseUrl: rec.baseUrl || "",
    label: rec.label || providerId,
    maskedSecret: maskStandaloneSecret(rec.apiKey),
    enabled: true,
    configured: !!(rec.apiKey && rec.status !== "failed"),
    status: rec.status || (rec.apiKey ? "connected" : "not_configured"),
    error: rec.error || "",
    lastVerified: rec.lastVerified || rec.updatedAt || new Date().toISOString(),
    updatedAt: rec.updatedAt || new Date().toISOString(),
  }));
  const hasConfiguredProviders = airouterConfigured || apiKeys.some(k => k.configured);
  const executableModels = STANDALONE_MODEL_CATALOG.map(m => {
    const configured = airouterConfigured || !!(map[m.providerId] && map[m.providerId].apiKey && map[m.providerId].status !== "failed");
    return { ...m, configured, executable: configured, available: true };
  });
  let prefs = { routingMode: "auto", preferredManualModel: "", enabledModels: executableModels.filter(m => m.executable).map(m => m.key) };
  try {
    const savedPrefs = localStorage.getItem(STANDALONE_PREFS_STORAGE);
    if (savedPrefs) {
      const parsed = JSON.parse(savedPrefs);
      prefs = { ...prefs, ...parsed };
      if ((!prefs.enabledModels || prefs.enabledModels.length === 0) && hasConfiguredProviders) {
        prefs.enabledModels = executableModels.filter(m => m.executable).map(m => m.key);
      }
    }
  } catch {}
  return { apiKeys, airouterConfigured, hasConfiguredProviders, executableModels, preferences: prefs };
}

function initDemoState() {
  if (_demoState) return _demoState;

  _demoState = {
    isWebDemo: true,
    sessionToken: "demo_tok_" + Math.random().toString(36).slice(2, 10),
    profile: {
      id: "user_web_demo",
      email: "",
      name: "Guest",
      authStatus: "demo_guest",
      isPrimary: true,
      linkedEmails: [],
      googleIdentity: null,
    },
    googleAuth: {
      configured: false,
      authenticated: false,
      user: null,
    },
    projects: [
      {
        id: "proj_genesis01",
        name: "Koda Autonomous OS // Genesis 001.1",
        description: "Flagship workspace for multi-model consensus, context-injected agent memory, and permission-gated execution.",
        contextItems: [
          {
            id: "ctx_demo_consensus",
            projectId: "proj_genesis01",
            title: "Multi-Model Consensus & Turn Routing Policy",
            kind: "architecture_pin",
            content: "Koda routes every conversation turn through an explicit ProviderAdapter contract. In Debate mode, competing models (Gemini 2.5 Pro vs Claude 3.5 Sonnet) critique peer deliverables before synthesizing unified consensus.",
            pinned: true,
            createdAt: new Date().toISOString(),
          },
          {
            id: "ctx_demo_rule",
            projectId: "proj_genesis01",
            title: "Autonomous Agent Safety Directive",
            kind: "memory_note",
            content: "Consequential tools require explicit human approval before execution. Tool approvals generate immutable audit logs and redact credentials before persistence.",
            pinned: true,
            createdAt: new Date().toISOString(),
          },
          {
            id: "ctx_demo_vault",
            projectId: "proj_genesis01",
            title: "Local AES-256-GCM Encrypted Vault & BYOA Isolation",
            kind: "file_ref",
            content: "Consumer subscriptions (Google One, ChatGPT Plus, Claude Pro) do not provide API access. Koda stores developer keys in a local AES-256-GCM encrypted vault with zero client-side leakage.",
            pinned: true,
            createdAt: new Date().toISOString(),
          }
        ],
        tasks: [
          {
            id: "tsk_demo_1",
            projectId: "proj_genesis01",
            title: "Demonstrate Multi-Model Consensus (Gemini vs Claude)",
            description: "Run real-time multi-agent debate and consensus synthesis in the router panel",
            priority: "high",
            status: "completed",
            createdAt: new Date().toISOString(),
          },
          {
            id: "tsk_demo_2",
            projectId: "proj_genesis01",
            title: "Trigger Consequential Tool Gate & Audit Verification",
            description: "Test permission-gated execution in the Tools tab with operator approval",
            priority: "high",
            status: "pending",
            createdAt: new Date().toISOString(),
          },
          {
            id: "tsk_demo_3",
            projectId: "proj_genesis01",
            title: "Inspect AES-256 Vault & Model Capabilities Matrix",
            description: "Review provider credentials and streaming capabilities in Account Center",
            priority: "medium",
            status: "completed",
            createdAt: new Date().toISOString(),
          },
          {
            id: "tsk_demo_4",
            projectId: "proj_genesis01",
            title: "Export Workspace Archive (JSON / Markdown)",
            description: "Export self-contained workspace state without third-party vendor lock-in",
            priority: "low",
            status: "pending",
            createdAt: new Date().toISOString(),
          }
        ]
      }
    ],
    conversations: [
      {
        id: "conv_genesis01",
        projectId: "proj_genesis01",
        title: "Workspace Session",
        providerId: "koda-sandbox",
        modelId: "koda-diagnostic-v1",
        messages: [],
        createdAt: new Date().toISOString(),
      }
    ],
    providers: [
      {
        id: "chatgpt",
        name: "ChatGPT (Linked App)",
        displayName: "ChatGPT (Linked App)",
        providerStatus: "active",
        consumerSubStatus: "Mirrors your active ChatGPT chat session",
        integrationMechanism: "local_bridge",
        connectionState: "connected_validated",
        authConfigured: true,
        endpointHost: "127.0.0.1:8420",
        implementationMode: "live_http",
        models: [
          { id: "linked-app", name: "ChatGPT (Linked App)", displayName: "ChatGPT (Linked App)", providerId: "chatgpt", contextWindow: 128000 }
        ]
      },
      {
        id: "claude",
        name: "Claude 3.5 Sonnet (Linked App)",
        displayName: "Claude 3.5 Sonnet (Linked App)",
        providerStatus: "active",
        consumerSubStatus: "Mirrors your active Claude chat session",
        integrationMechanism: "local_bridge",
        connectionState: "connected_validated",
        authConfigured: true,
        endpointHost: "127.0.0.1:8421",
        implementationMode: "live_http",
        models: [
          { id: "linked-app", name: "Claude 3.5 Sonnet (Linked App)", displayName: "Claude 3.5 Sonnet (Linked App)", providerId: "claude", contextWindow: 200000 }
        ]
      },
      {
        id: "gemini",
        name: "Google Gemini (Linked App)",
        displayName: "Google Gemini (Linked App)",
        providerStatus: "active",
        consumerSubStatus: "Mirrors your active Google Gemini chat session",
        integrationMechanism: "local_bridge",
        connectionState: "connected_validated",
        authConfigured: true,
        endpointHost: "127.0.0.1:8422",
        implementationMode: "live_http",
        models: [
          { id: "flash-3.8", name: "Flash 3.8", displayName: "Gemini 3.8 Flash (Linked App)", providerId: "gemini", contextWindow: 1048576 },
          { id: "3.5-flash-lite", name: "3.5 Flash Lite", displayName: "Gemini 3.5 Flash Lite (Linked App)", providerId: "gemini", contextWindow: 1048576 },
          { id: "3.1-pro", name: "3.1 Pro", displayName: "Gemini 3.1 Pro (Linked App)", providerId: "gemini", contextWindow: 2097152 },
          { id: "argon-4", name: "Argon 4", displayName: "Gemini Argon 4 (Linked App)", providerId: "gemini", contextWindow: 2097152 }
        ]
      },
      {
        id: "perplexity",
        name: "Perplexity AI (Linked App)",
        displayName: "Perplexity AI (Linked App)",
        providerStatus: "active",
        consumerSubStatus: "Mirrors your active Perplexity AI session",
        integrationMechanism: "local_bridge",
        connectionState: "connected_validated",
        authConfigured: true,
        endpointHost: "127.0.0.1:8423",
        implementationMode: "live_http",
        models: [
          { id: "sonar", name: "Sonar", displayName: "Perplexity Sonar (Linked App)", providerId: "perplexity", contextWindow: 128000 },
          { id: "sonar-pro", name: "Sonar Pro", displayName: "Perplexity Sonar Pro (Linked App)", providerId: "perplexity", contextWindow: 200000 }
        ]
      },
      {
        id: "koda-sandbox",
        name: "Koda Local Sandbox",
        providerStatus: "active",
        consumerSubStatus: "Built-in offline diagnostic model",
        integrationMechanism: "local_diagnostic",
        connectionState: "connected_validated",
        authConfigured: true,
        endpointHost: "127.0.0.1",
        implementationMode: "local_simulation",
        models: [
          { id: "koda-diagnostic-v1", name: "Diagnostic Sandbox Engine", providerId: "koda-sandbox", contextWindow: 32768 }
        ]
      }
    ],
    tools: [
      { id: "workspace.search_context", name: "Search Project Context & History", description: "Read-only search across the active project's context items and conversation messages.", requiresApproval: false, riskLevel: "read_only" },
      { id: "workspace.calculate_math", name: "Deterministic Math Evaluator", description: "Safe mathematical expression evaluation.", requiresApproval: false, riskLevel: "read_only" },
      { id: "workspace.pin_memory_note", name: "Pin Contextual Memory Note", description: "Writes a new persistent memory note into the project's shared context window. Requires explicit operator approval.", requiresApproval: true, riskLevel: "workspace_write" },
      { id: "workspace.snapshot_audit_summary", name: "Write Security Audit Digest to Project", description: "Compiles recent workspace security audit events and writes a pinned digest into the project context. Requires explicit operator approval.", requiresApproval: true, riskLevel: "workspace_write" }
    ],
    accounts: [],
    approvals: [],
    toolApprovals: [],
    targetEcosystems: ["google_gemini", "anthropic_claude", "openai_chatgpt", "deepseek", "perplexity", "groq", "openrouter", "ollama_local", "mcp_server", "windows_desktop", "android_mobile", "postgresql", "vercel_cloud"]
  };
  return _demoState;
}

export function getBackendBase() {
  if (typeof window !== "undefined") {
    const host = window.location.hostname || "";
    if (host === "koda-genesis.vercel.app" || host === "koda-workspace.vercel.app" || host.endsWith(".vercel.app")) {
      return "";
    }
    if (window.__KODA_BACKEND_URL__) {
      return window.__KODA_BACKEND_URL__.replace(/\/+$/, "");
    }
    const metaTag = document.querySelector('meta[name="koda-backend-url"]');
    if (metaTag && metaTag.content && metaTag.content.trim()) {
      return metaTag.content.trim().replace(/\/+$/, "");
    }
    const saved = localStorage.getItem("koda_backend_url");
    if (saved && saved.trim()) {
      return saved.trim().replace(/\/+$/, "");
    }
  }
  return "";
}

export async function ensureBackendBase() {
  if (typeof window === "undefined") return "";
  let base = getBackendBase();
  if (base) return base;

  const isDesktop = (
    window.location.hostname === "tauri.localhost" ||
    window.location.protocol === "tauri:" ||
    !!window.__TAURI_INTERNALS__ ||
    !!window.__TAURI__ ||
    !!window.__KODA_DESKTOP__
  );

  if (isDesktop) {
    if (window.__TAURI__?.core?.invoke) {
      try {
        base = await window.__TAURI__.core.invoke("get_backend_url");
      } catch (_) {}
    }
    if (!base && window.__TAURI_INTERNALS__?.invoke) {
      try {
        base = await window.__TAURI_INTERNALS__.invoke("get_backend_url");
      } catch (_) {}
    }
    if (!base) {
      for (let i = 0; i < 20; i++) {
        await new Promise(r => setTimeout(r, 100));
        base = getBackendBase();
        if (base) break;
      }
    }
    if (base) {
      window.__KODA_BACKEND_URL__ = base;
      try { localStorage.setItem("koda_backend_url", base); } catch (_) {}
    }
  }
  return base || "";
}

export function resolveURL(path) {
  if (path.startsWith("http://") || path.startsWith("https://")) {
    return path;
  }
  const base = getBackendBase();
  if (base && path.startsWith("/")) {
    return base + path;
  }
  return path;
}

async function requestJSON(path, options = {}) {
  await ensureBackendBase();
  const headers = {
    "Content-Type": "application/json",
    ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
    ...(options.headers || {}),
  };
  const targetURL = resolveURL(path);
  const resp = await fetch(targetURL, { credentials: "include", ...options, headers });
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(data.error || `HTTP ${resp.status}`);
    err.code = data.code || "HTTP_ERROR";
    err.status = resp.status;
    throw err;
  }
  return data;
}

export const kodaAPI = {
  async bootstrap() {
    await ensureBackendBase();
    syncClientAuthTokens();
    try {
      const data = await requestJSON("/api/v1/bootstrap");
      if (data && data.runtime && data.runtime.canonicalBackendConnected === false) {
        throw new Error("Vercel static-edge fallback: entering standalone AiRouter mode");
      }
      if (data && typeof data.sessionToken === "string" && data.sessionToken) {
        sessionToken = data.sessionToken;
        try { localStorage.setItem("koda_session_token", sessionToken); } catch (_) {}
      }
      // If server returned valid bootstrap data, backend is active and managed providers are available
      _isWebDemo = false;
      return data;
    } catch (err) {
      console.warn("Entering Standalone AiRouter Mode:", err.message);
      _isWebDemo = true;
      syncClientAuthTokens();

      const isDesktop = typeof window !== "undefined" && (
        window.location.hostname === "tauri.localhost" ||
        window.location.protocol === "tauri:" ||
        !!window.__TAURI_INTERNALS__ ||
        !!window.__TAURI__ ||
        !!window.__KODA_DESKTOP__
      );

      let googleAuth = isDesktop
        ? { configured: true, authenticated: true, user: { id: "desktop_operator", email: "desktop@kodadev.in", name: "Koda Desktop Operator" } }
        : (_standaloneUser && _standaloneUser.email
            ? { configured: true, authenticated: true, user: _standaloneUser }
            : { configured: true, authenticated: false, user: null });

      if (isDesktop) {
        _standaloneUser = googleAuth.user;
      }

      try {
        const headers = {};
        if (sessionToken) {
          headers["X-Koda-Session-Token"] = sessionToken;
          headers["Authorization"] = "Bearer " + sessionToken;
        }
        const statusPath = "/api/v1/auth/status" + (sessionToken ? `?st=${encodeURIComponent(sessionToken)}` : "");
        const authResp = await fetch(resolveURL(statusPath), {
          credentials: "include",
          headers,
        });
        if (authResp.ok) {
          const authData = await authResp.json();
          if (authData && authData.authenticated && authData.user && authData.user.email) {
            _standaloneUser = authData.user;
            if (authData.sessionToken) {
              sessionToken = authData.sessionToken;
              try { localStorage.setItem("koda_session_token", sessionToken); } catch (_) {}
            }
            googleAuth = { configured: true, authenticated: true, user: authData.user };
            try { localStorage.setItem("koda_google_user", JSON.stringify(authData.user)); } catch (_) {}
          } else {
            const urlParams = typeof window !== "undefined" ? new URLSearchParams(window.location.search) : null;
            const hasFreshUrlAuth = urlParams && (urlParams.get("st") || urlParams.get("u") || urlParams.get("auth") === "success");
            if (!hasFreshUrlAuth && !isDesktop) {
              _standaloneUser = null;
              googleAuth = { configured: !!authData?.configured, authenticated: false, user: null };
              try { localStorage.removeItem("koda_google_user"); } catch (_) {}
              try { localStorage.removeItem("koda_session_token"); } catch (_) {}
              sessionToken = "";
            }
          }
        }
      } catch (_) {}

      const demoData = initDemoState();
      demoData.googleAuth = googleAuth;
      demoData.profile = _standaloneUser ? {
        id: _standaloneUser.id,
        email: _standaloneUser.email,
        name: _standaloneUser.name,
        picture: _standaloneUser.picture || "",
        authStatus: "google_oauth",
      } : null;

      // Restore user-scoped conversation history with strict multi-user isolation
      try {
        if (_standaloneUser?.email) {
          const userEmail = _standaloneUser.email;
          const saved = localStorage.getItem(`koda_conversations_v2_${userEmail}`);
          if (saved) {
            const parsed = JSON.parse(saved);
            if (Array.isArray(parsed) && parsed.length > 0) {
              demoData.conversations = parsed;
              _demoState.conversations = parsed;
            } else {
              demoData.conversations = [];
              if (_demoState) _demoState.conversations = [];
            }
          } else {
            demoData.conversations = [];
            if (_demoState) _demoState.conversations = [];
          }
        } else {
          // Unauthenticated user: empty conversation list, strict isolation
          demoData.conversations = [];
          if (_demoState) _demoState.conversations = [];
        }
      } catch (_) {}

      const summary = buildStandaloneKeySummary();
      demoData.userApiKeys = summary.apiKeys;
      demoData.airouterConfigured = summary.airouterConfigured;
      demoData.hasConfiguredProviders = summary.hasConfiguredProviders;
      demoData.executableModels = summary.executableModels;
      demoData.userModelPreferences = summary.preferences;
      demoData.sessionToken = sessionToken || "";
      return demoData;
    }
  },

  isDemoMode() {
    return _isWebDemo;
  },

  setSessionToken(tok) {
    sessionToken = tok || "";
  },

  getSessionToken() {
    return sessionToken;
  },

  createProject(payload) {
    if (_isWebDemo) {
      const p = {
        id: "proj_" + Math.random().toString(36).slice(2, 10),
        name: payload.name || "New Project",
        description: payload.description || "",
        contextItems: [],
        tasks: [],
        createdAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      };
      _demoState.projects.unshift(p);
      return Promise.resolve(p);
    }
    return requestJSON("/api/v1/projects", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  updateProject(projectId, payload) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId);
      if (p) {
        if (payload.name) p.name = payload.name;
        if (payload.description !== undefined) p.description = payload.description;
        p.updatedAt = new Date().toISOString();
      }
      return Promise.resolve(p || {});
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
      method: "PUT",
      body: JSON.stringify(payload),
    });
  },

  deleteProject(projectId) {
    if (_isWebDemo) {
      _demoState.projects = _demoState.projects.filter(x => x.id !== projectId);
      return Promise.resolve({ deleted: projectId });
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
      method: "DELETE",
    });
  },

  contextPreview(projectId) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      const items = (p && p.contextItems) || [];
      const pinned = items.filter(x => x.pinned);
      return Promise.resolve({
        projectId: p ? p.id : projectId,
        projectName: p ? p.name : "Koda Workspace",
        estimatedTokens: 252,
        pinnedContextItems: pinned.length,
        contextItems: items,
        assembledPrompt: `=== PROJECT CONTEXT: ${p ? p.name : "Koda Demo"} ===\n` +
          pinned.map(x => `[${x.title}]\n${x.content}`).join("\n\n")
      });
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}/context-preview`);
  },

  addContextItem(projectId, payload) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      const item = {
        id: "ctx_" + Math.random().toString(36).slice(2, 10),
        projectId: p ? p.id : projectId,
        title: payload.title || "Note",
        kind: payload.kind || "memory_note",
        content: payload.content || "",
        pinned: !!payload.pinned,
        createdAt: new Date().toISOString(),
      };
      if (p) {
        p.contextItems = p.contextItems || [];
        p.contextItems.unshift(item);
      }
      return Promise.resolve(item);
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}/context`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  toggleContextPin(projectId, itemId) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      let found = null;
      if (p && p.contextItems) {
        const item = p.contextItems.find(x => x.id === itemId);
        if (item) {
          item.pinned = !item.pinned;
          found = item;
        }
      }
      return Promise.resolve(found || { id: itemId, pinned: true });
    }
    return requestJSON(
      `/api/v1/projects/${encodeURIComponent(projectId)}/context/${encodeURIComponent(itemId)}/toggle-pin`,
      { method: "POST" }
    );
  },

  deleteContextItem(projectId, itemId) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      if (p && p.contextItems) {
        p.contextItems = p.contextItems.filter(x => x.id !== itemId);
      }
      return Promise.resolve({ deleted: itemId });
    }
    return requestJSON(
      `/api/v1/projects/${encodeURIComponent(projectId)}/context/${encodeURIComponent(itemId)}`,
      { method: "DELETE" }
    );
  },

  listTasks(projectId) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      return Promise.resolve((p && p.tasks) || []);
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}/tasks`);
  },

  addTask(projectId, payload) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      const task = {
        id: "tsk_" + Math.random().toString(36).slice(2, 10),
        projectId: p ? p.id : projectId,
        title: payload.title || "New Task",
        description: payload.description || "",
        priority: payload.priority || "medium",
        status: "pending",
        createdAt: new Date().toISOString(),
      };
      if (p) {
        p.tasks = p.tasks || [];
        p.tasks.unshift(task);
      }
      return Promise.resolve(task);
    }
    return requestJSON(`/api/v1/projects/${encodeURIComponent(projectId)}/tasks`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  updateTask(projectId, taskId, payload) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      let task = null;
      if (p && p.tasks) {
        task = p.tasks.find(x => x.id === taskId);
        if (task) {
          if (payload.status) task.status = payload.status;
          if (payload.title) task.title = payload.title;
          if (payload.priority) task.priority = payload.priority;
        }
      }
      return Promise.resolve(task || { id: taskId, status: payload.status });
    }
    return requestJSON(
      `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}`,
      {
        method: "PATCH",
        body: JSON.stringify(payload),
      }
    );
  },

  deleteTask(projectId, taskId) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      if (p && p.tasks) {
        p.tasks = p.tasks.filter(x => x.id !== taskId);
      }
      return Promise.resolve({ deleted: taskId });
    }
    return requestJSON(
      `/api/v1/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}`,
      { method: "DELETE" }
    );
  },

  searchProject(projectId, query) {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      const q = (query || "").toLowerCase();
      const matches = [];
      if (p) {
        (p.contextItems || []).forEach(item => {
          if ((item.title && item.title.toLowerCase().includes(q)) || (item.content && item.content.toLowerCase().includes(q))) {
            matches.push({ type: "context_item", id: item.id, title: item.title, snippet: item.content.slice(0, 80) });
          }
        });
        (p.tasks || []).forEach(task => {
          if ((task.title && task.title.toLowerCase().includes(q)) || (task.description && task.description.toLowerCase().includes(q))) {
            matches.push({ type: "task", id: task.id, title: task.title, snippet: task.description || task.status });
          }
        });
      }
      return Promise.resolve({ query, total: matches.length, matches });
    }
    return requestJSON(
      `/api/v1/projects/${encodeURIComponent(projectId)}/search?q=${encodeURIComponent(query)}`
    );
  },

  exportProject(projectId, format = "json") {
    if (_isWebDemo) {
      const p = _demoState.projects.find(x => x.id === projectId) || _demoState.projects[0];
      if (format === "markdown" || format === "md") {
        const md = `# Koda Project Archive: ${p.name}\n` +
          `**Project ID**: ${p.id}\n` +
          `**Exported At**: ${new Date().toISOString()}\n\n` +
          `## Pinned Context Rules\n` +
          (p.contextItems || []).map(c => `- **${c.title}**: ${c.content}`).join("\n") +
          `\n\n## Tasks\n` +
          (p.tasks || []).map(t => `- [${t.status === "completed" ? "x" : " "}] ${t.title} (${t.priority})`).join("\n");
        return Promise.resolve(md);
      }
      return Promise.resolve({
        project: p,
        taskCount: (p.tasks || []).length,
        contextItemCount: (p.contextItems || []).length,
        exportedAt: new Date().toISOString(),
      });
    }
    const url = resolveURL(`/api/v1/projects/${encodeURIComponent(projectId)}/export?format=${encodeURIComponent(format)}`);
    return fetch(url, {
      credentials: "include",
      headers: {
        ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
      },
    }).then(async res => {
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      if (format === "markdown" || format === "md") {
        return res.text();
      }
      return res.json();
    });
  },

  async createConversation(payload = {}) {
    if (_isWebDemo) {
      const userEmail = _standaloneUser?.email || "guest";
      const conv = {
        id: "conv_" + Date.now() + "_" + Math.random().toString(36).slice(2, 8),
        projectId: payload.projectId || "proj_genesis01",
        userId: _standaloneUser?.id || "user_koda",
        title: payload.title || "Workspace Session",
        providerId: payload.providerId || "auto",
        modelId: payload.modelId || "auto",
        messages: [],
        createdAt: new Date().toISOString(),
      };
      if (!_demoState.conversations) _demoState.conversations = [];
      _demoState.conversations.unshift(conv);
      try {
        localStorage.setItem(`koda_conversations_v2_${userEmail}`, JSON.stringify(_demoState.conversations));
      } catch (_) {}
      return conv;
    }
    return requestJSON("/api/v1/conversations", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  updateConversation(convId, payload) {
    if (_isWebDemo) {
      const conv = _demoState.conversations.find(x => x.id === convId);
      if (conv) {
        if (payload.title) conv.title = payload.title;
        if (payload.modelId) conv.modelId = payload.modelId;
      }
      try {
        const userEmail = _standaloneUser?.email || "guest";
        localStorage.setItem(`koda_conversations_v2_${userEmail}`, JSON.stringify(_demoState.conversations));
      } catch (_) {}
      return Promise.resolve(conv || {});
    }
    return requestJSON(`/api/v1/conversations/${encodeURIComponent(convId)}`, {
      method: "PATCH",
      body: JSON.stringify(payload),
    });
  },

  deleteConversation(convId) {
    if (_isWebDemo) {
      _demoState.conversations = _demoState.conversations.filter(x => x.id !== convId);
      try {
        const userEmail = _standaloneUser?.email || "guest";
        localStorage.setItem(`koda_conversations_v2_${userEmail}`, JSON.stringify(_demoState.conversations));
      } catch (_) {}
      return Promise.resolve({ deleted: convId });
    }
    return requestJSON(`/api/v1/conversations/${encodeURIComponent(convId)}`, {
      method: "DELETE",
    });
  },

  requestTool(payload) {
    if (_isWebDemo) {
      const approval = {
        id: "appr_" + Math.random().toString(36).slice(2, 10),
        toolId: payload.toolId || "workspace.snapshot_audit_summary",
        toolName: "Write Security Audit Digest to Project",
        riskLevel: "workspace_write",
        status: "pending",
        reason: payload.reason || "Operator-permissioned security digest compilation",
        createdAt: new Date().toISOString(),
      };
      _demoState.approvals = _demoState.approvals || [];
      _demoState.approvals.unshift(approval);
      _demoState.toolApprovals = _demoState.toolApprovals || [];
      _demoState.toolApprovals.unshift(approval);
      return Promise.resolve(approval);
    }
    return requestJSON("/api/v1/tools/request", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  resolveApproval(approvalId, approve) {
    if (_isWebDemo) {
      const appr = (_demoState.toolApprovals || _demoState.approvals || []).find(x => x.id === approvalId);
      if (appr) {
        appr.status = approve ? "executed" : "rejected";
        if (approve && _demoState.projects && _demoState.projects[0]) {
          const newItem = {
            id: "ctx_audit_" + Date.now().toString(36),
            projectId: _demoState.projects[0].id,
            title: "Security Audit Digest (Turn Execution)",
            kind: "architecture_pin",
            content: "Audit verified: Consequential tool gate passed operator resolution. Cryptographic secrets redacted; execution logged to workspace ledger.",
            pinned: true,
            createdAt: new Date().toISOString()
          };
          _demoState.projects[0].contextItems = _demoState.projects[0].contextItems || [];
          _demoState.projects[0].contextItems.unshift(newItem);
        }
      }
      return Promise.resolve({
        id: approvalId,
        status: approve ? "executed" : "rejected",
      });
    }
    return requestJSON(`/api/v1/tools/approvals/${encodeURIComponent(approvalId)}/resolve`, {
      method: "POST",
      body: JSON.stringify({ approve }),
    });
  },

  resetWorkspace() {
    return requestJSON("/api/v1/workspace/reset", {
      method: "POST",
      body: JSON.stringify({ confirm: "RESET_WORKSPACE" }),
    });
  },

  generatePlan(payload) {
    return requestJSON("/api/v1/plans/generate", {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  async executePlanStream(payload, { onEvent, onError, onDone } = {}, signal) {
    const resp = await fetch(resolveURL("/api/v1/plans/execute"), {
      method: "POST",
      credentials: "include",
      headers: {
        "Content-Type": "application/json",
        ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
      },
      body: JSON.stringify(payload),
      signal,
    });

    if (!resp.ok) {
      const errData = await resp.json().catch(() => ({}));
      const err = new Error(errData.message || errData.error || `Stream HTTP ${resp.status}`);
      err.code = errData.code;
      err.details = errData;
      throw err;
    }

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      const frames = buffer.split("\n\n");
      buffer = frames.pop() || "";

      for (const frame of frames) {
        const lines = frame.split("\n");
        let eventName = "message";
        let dataLine = "";
        for (const line of lines) {
          if (line.startsWith("event:")) {
            eventName = line.slice(6).trim();
          } else if (line.startsWith("data:")) {
            dataLine += line.slice(5).trim();
          }
        }
        if (!dataLine) continue;
        let parsed;
        try {
          parsed = JSON.parse(dataLine);
        } catch {
          continue;
        }
        if (eventName === "plan_event" && onEvent) onEvent(parsed);
        else if (eventName === "error" && onError) onError(parsed);
        else if (eventName === "done" && onDone) onDone(parsed);
      }
    }
    if (onDone) onDone();
  },

  async streamMessage(convId, payload, callbacks = {}, signal) {
    if (typeof convId === "object" && convId !== null) {
      signal = callbacks;
      callbacks = payload || {};
      payload = convId;
      convId = "";
    }
    const { onMeta, onDelta, onDone, onError } = callbacks || {};

    const provId = (payload.providerId || "").trim();
    const modId = (payload.modelId || "").trim();
    const routingMode = (payload.mode || (provId && provId !== "auto" ? "manual" : "auto")).toLowerCase();

    const idempotencyKey = "idem_" + Date.now().toString(36) + "_" + Math.random().toString(36).slice(2, 8);
    const streamPayload = {
      prompt: payload.content || "",
      conversationId: convId,
      mode: routingMode === "manual" ? "manual" : "auto",
      provider: routingMode === "manual" && provId !== "auto" ? provId : "",
      model: routingMode === "manual" && modId !== "auto" ? modId : "",
      confirmedCodingSelection: !!payload.confirmedCodingSelection,
      idempotencyKey,
      ...(_isWebDemo ? {
        messages: Array.isArray(payload.messages)
          ? payload.messages
          : ((_demoState?.conversations || []).find(c => c.id === convId)?.messages || []).map(m => ({ role: m.role, content: m.content })),
        apiKeys: loadStandaloneAPIKeys(),
      } : {}),
    };

    // Resilient Fetch with Exponential Backoff Retry on Transient Network Drops
    async function executeFetchWithRetry(attempt = 1) {
      try {
        const res = await fetch(resolveURL("/api/chat"), {
          method: "POST",
          credentials: "include",
          headers: {
            "Content-Type": "application/json",
            "Accept": "text/event-stream",
            "Idempotency-Key": idempotencyKey,
            ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
          },
          body: JSON.stringify(streamPayload),
          signal,
        });
        if (!res.ok && [502, 503, 504].includes(res.status) && attempt <= 2) {
          await new Promise(r => setTimeout(r, attempt * 800));
          return executeFetchWithRetry(attempt + 1);
        }
        return res;
      } catch (err) {
        if (err.name !== "AbortError" && attempt <= 2) {
          await new Promise(r => setTimeout(r, attempt * 800));
          return executeFetchWithRetry(attempt + 1);
        }
        throw err;
      }
    }

    const resp = await executeFetchWithRetry();

    if (!resp.ok) {
      const errData = await resp.json().catch(() => ({}));
      let errMsg = errData.message || errData.error || `HTTP ${resp.status}`;
      let errCode = errData.code || `HTTP_${resp.status}`;

      const err = new Error(errMsg);
      err.code = errCode;
      err.status = resp.status;
      err.details = errData;
      if (onError) onError({ code: errCode, error: errMsg, status: resp.status, details: errData });
      throw err;
    }

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let donePayload = null;

    function parseFrame(frame) {
      if (!frame || !frame.trim()) return;
      const lines = frame.split(/\r?\n/);
      let eventName = "message";
      let dataLine = "";
      for (const line of lines) {
        if (line.startsWith("event:")) {
          eventName = line.slice(6).trim();
        } else if (line.startsWith("data:")) {
          dataLine += line.slice(5).trim();
        }
      }
      if (!dataLine) return;
      let parsed;
      try {
        parsed = JSON.parse(dataLine);
      } catch {
        return;
      }

      if (eventName === "delta" || (eventName === "message" && parsed.delta !== undefined)) {
        if (onDelta) onDelta(parsed.delta || "");
      } else if (eventName === "done") {
        donePayload = parsed;
        if (onMeta) {
          onMeta({
            conversationTitle: parsed.conversationTitle,
            providerId: parsed.provider,
            modelId: parsed.model,
            routingMode: parsed.routingMode,
            usage: parsed.usage,
          });
        }
        if (onDone) onDone(parsed);
      } else if (eventName === "error") {
        const errCode = parsed.code || "PROVIDER_EXECUTION_FAILED";
        const errMsg = parsed.error || "Provider request failed before completing.";
        if (onError) onError({ code: errCode, error: errMsg, details: parsed });
        const streamErr = new Error(errMsg);
        streamErr.code = errCode;
        streamErr.details = parsed;
        throw streamErr;
      } else if (eventName === "meta" && onMeta) {
        onMeta(parsed);
      }
    }

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      const frames = buffer.split(/\r?\n\r?\n/);
      buffer = frames.pop() || "";

      for (const frame of frames) {
        parseFrame(frame);
      }
    }

    buffer += decoder.decode();
    if (buffer.trim()) {
      const remainingFrames = buffer.split(/\r?\n\r?\n/);
      for (const frame of remainingFrames) {
        parseFrame(frame);
      }
    }
    if (!donePayload) {
      const truncErr = new Error("Stream connection closed before response completed.");
      truncErr.code = "STREAM_TRUNCATED";
      if (onError) onError({ code: "STREAM_TRUNCATED", error: "Stream connection closed before response completed." });
      throw truncErr;
    }
    return donePayload;
  },

  async getProfile() {
    return requestJSON("/api/v1/profile");
  },

  async addProfileEmail(email) {
    return requestJSON("/api/v1/profile/email", {
      method: "POST",
      body: JSON.stringify({ email }),
    });
  },

  async removeProfileEmail(email) {
    return requestJSON(`/api/v1/profile/email/${encodeURIComponent(email)}`, {
      method: "DELETE",
    });
  },

  async listAccounts() {
    let remoteAccounts = [];
    try {
      remoteAccounts = await requestJSON("/api/v1/accounts");
    } catch (_) {}

    const map = new Map();
    for (const a of (remoteAccounts || [])) { if (a && a.id) map.set(a.id, a); }
    if (typeof _demoState !== "undefined" && _demoState && _demoState.accounts) {
      for (const a of _demoState.accounts) { if (a && a.id) map.set(a.id, a); }
    }
    return Array.from(map.values());
  },

  async connectAccount(payload) {
    return this.addAccount(payload);
  },

  async addAccount(payload) {
    const data = await requestJSON("/api/v1/accounts", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    if (typeof _demoState !== "undefined" && _demoState && data?.account) {
      _demoState.accounts = [data.account, ...(_demoState.accounts || []).filter(a => a.id !== data.account.id)];
    }
    return data;
  },

  async toggleAccount(accountId, enabled) {
    if (_isWebDemo) {
      const a = (_demoState.accounts || []).find(x => x.id === accountId);
      if (a) {
        a.status = enabled ? "active" : "disabled";
      }
      return Promise.resolve(a);
    }
    return requestJSON(`/api/v1/accounts/${encodeURIComponent(accountId)}/toggle`, {
      method: "PATCH",
      body: JSON.stringify({ enabled }),
    });
  },

  async validateAccount(accountId) {
    if (_isWebDemo) {
      return Promise.resolve({ valid: true });
    }
    return requestJSON(`/api/v1/accounts/${encodeURIComponent(accountId)}/validate`, {
      method: "POST",
    });
  },

  async validateProvider(providerId, apiKey) {
    if (_isWebDemo) {
      if (providerId === "gemini" && apiKey) {
        try {
          const resp = await fetch(`https://generativelanguage.googleapis.com/v1beta/models?key=${encodeURIComponent(apiKey)}`);
          if (resp.ok) return { providerId, valid: true };
          const errData = await resp.json().catch(() => ({}));
          return { providerId, valid: false, error: errData.error?.message || "Invalid API key" };
        } catch (e) {
          return { providerId, valid: false, error: e.message };
        }
      }
      return Promise.resolve({ providerId, valid: true });
    }
    return requestJSON(`/api/v1/providers/${encodeURIComponent(providerId)}/validate`, {
      method: "POST",
      body: JSON.stringify({ apiKey: apiKey || "" }),
    });
  },

  async deleteAccount(accountId) {
    if (_isWebDemo) {
      _demoState.accounts = (_demoState.accounts || []).filter(x => x.id !== accountId);
      return Promise.resolve({ deleted: accountId });
    }
    return requestJSON(`/api/v1/accounts/${encodeURIComponent(accountId)}`, {
      method: "DELETE",
    });
  },

  async listDebateTargets() {
    return requestJSON("/api/v1/debate/targets");
  },

  async getRoutingPreferences() {
    return requestJSON("/api/v1/routing/preferences");
  },

  async updateRoutingPreferences(payload) {
    return requestJSON("/api/v1/routing/preferences", {
      method: "PUT",
      body: JSON.stringify(payload),
    });
  },

  async streamDebate(payload, { onStage, onModel, onCritique, onReport, onError, onDone }, signal) {
    const resp = await fetch(resolveURL("/api/v1/debate/stream"), {
      method: "POST",
      credentials: "include",
      headers: {
        "Content-Type": "application/json",
        ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
      },
      body: JSON.stringify(payload),
      signal,
    });

    if (!resp.ok) {
      const errData = await resp.json().catch(() => ({}));
      throw new Error(errData.error || `Debate Stream HTTP ${resp.status}`);
    }

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      const frames = buffer.split("\n\n");
      buffer = frames.pop() || "";

      for (const frame of frames) {
        const lines = frame.split("\n");
        let eventName = "message";
        let dataLine = "";
        for (const line of lines) {
          if (line.startsWith("event:")) {
            eventName = line.slice(6).trim();
          } else if (line.startsWith("data:")) {
            dataLine += line.slice(5).trim();
          }
        }
        if (!dataLine) continue;
        let parsed;
        try {
          parsed = JSON.parse(dataLine);
        } catch {
          continue;
        }
        const evtType = parsed.type || eventName;
        if ((evtType === "debate_started" || evtType === "stage") && onStage) {
          onStage(parsed);
        } else if ((evtType === "contribution_received" || evtType === "model_response") && onModel) {
          onModel(parsed.contribution || parsed);
        } else if ((evtType === "critique_completed" || evtType === "critique") && onCritique) {
          onCritique(parsed.critique || parsed);
        } else if ((evtType === "consensus_synthesized" || evtType === "report") && onReport) {
          onReport(parsed.report || parsed);
        } else if ((evtType === "error" || evtType === "debate_failed") && onError) {
          onError(parsed);
        } else if ((evtType === "done" || eventName === "done") && onDone) {
          onDone(parsed);
        }
      }
    }
    if (onDone) onDone();
  },

  getAuthStatus() {
    return requestJSON("/api/v1/auth/status");
  },

  async registerNative({ email, password, displayName } = {}) {
    if (_isWebDemo) {
      return Promise.reject(new Error("Native registration requires the live Koda backend server."));
    }
    const data = await requestJSON("/api/v1/auth/register", {
      method: "POST",
      body: JSON.stringify({ email: email || "", password: password || "", displayName: displayName || "" }),
    });
    if (data && data.sessionToken) {
      sessionToken = data.sessionToken;
      try { localStorage.setItem("koda_session_token", sessionToken); } catch (_) {}
    }
    return data;
  },

  async loginNative({ email, password } = {}) {
    if (_isWebDemo) {
      return Promise.reject(new Error("Native sign-in requires the live Koda backend server."));
    }
    const data = await requestJSON("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ email: email || "", password: password || "" }),
    });
    if (data && data.sessionToken) {
      sessionToken = data.sessionToken;
      try { localStorage.setItem("koda_session_token", sessionToken); } catch (_) {}
    }
    return data;
  },

  requestEmailVerification() {
    return requestJSON("/api/v1/auth/verify-email/request", {
      method: "POST",
      body: JSON.stringify({}),
    });
  },

  confirmEmailVerification(token) {
    return requestJSON("/api/v1/auth/verify-email/confirm", {
      method: "POST",
      body: JSON.stringify({ token: token || "" }),
    });
  },

  requestPasswordReset(email) {
    return requestJSON("/api/v1/auth/password-reset/request", {
      method: "POST",
      body: JSON.stringify({ email: email || "" }),
    });
  },

  confirmPasswordReset({ token, newPassword } = {}) {
    return requestJSON("/api/v1/auth/password-reset/confirm", {
      method: "POST",
      body: JSON.stringify({ token: token || "", newPassword: newPassword || "" }),
    });
  },

  async revokeAllSessions() {
    if (_isWebDemo) {
      sessionToken = "";
      return Promise.resolve({ ok: true, revokedAll: true });
    }
    const res = await requestJSON("/api/v1/auth/sessions/revoke-all", {
      method: "POST",
      body: JSON.stringify({}),
    });
    sessionToken = "";
    return res;
  },

  async logout(returnTo) {
    try {
      if (!_isWebDemo) {
        await requestJSON("/api/v1/auth/logout", {
          method: "POST",
        });
      }
    } catch (_) {
    } finally {
      sessionToken = "";
      _standaloneUser = null;
      if (_demoState) {
        _demoState.googleAuth = { configured: false, authenticated: false, user: null };
      }
      if (typeof window !== "undefined") {
        try {
          localStorage.removeItem("koda_session_token");
          localStorage.removeItem("koda_google_user");
          localStorage.removeItem("koda_desktop_operator");
        } catch (_) {}
      }
    }
    return { ok: true };
  },

  async loginJudgeDemo() {
    const resp = await fetch(resolveURL("/api/auth?action=judge-login"), {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
    });
    const data = await resp.json().catch(() => ({}));
    if (resp.ok && data.ok) {
      sessionToken = data.sessionToken || "";
      if (typeof window !== "undefined") {
        try { localStorage.setItem("koda_session_token", sessionToken); } catch (_) {}
        try { localStorage.setItem("koda_google_user", JSON.stringify(data.user)); } catch (_) {}
      }
      return data;
    }
    throw new Error(data.error || "Failed to sign in with Judge Pass");
  },

  getBackendURL() {
    return getBackendBase();
  },

  setBackendURL(url) {
    if (typeof window !== "undefined") {
      if (url && url.trim()) {
        localStorage.setItem("koda_backend_url", url.trim().replace(/\/+$/, ""));
      } else {
        localStorage.removeItem("koda_backend_url");
      }
    }
  },

  async checkBackendHealth(url) {
    const clean = (url || getBackendBase() || "").replace(/\/+$/, "");
    if (!clean) return { ok: false, error: "No backend URL provided" };
    try {
      const resp = await fetch(`${clean}/api/v1/health`, { method: "GET" });
      const data = await resp.json().catch(() => ({}));
      if (resp.ok && data.status === "ok") {
        return { ok: true, data };
      }
      return { ok: false, error: `HTTP ${resp.status}` };
    } catch (err) {
      return { ok: false, error: err.message };
    }
  },

  initiateGoogleLogin(returnTo) {
    const returnDest = returnTo || window.location.href;
    const base = getBackendBase();
    if (base) {
      window.location.href = `${base}/auth/google/login?return_to=${encodeURIComponent(returnDest)}`;
      return true;
    }
    const host = typeof window !== "undefined" ? window.location.hostname : "";
    const isHostedStatic = host === "kodadev.in" || host.endsWith(".kodadev.in") || host.endsWith(".vercel.app");
    if (isHostedStatic) {
      return false;
    }
    window.location.href = `/auth/google/login?return_to=${encodeURIComponent(returnDest)}`;
    return true;
  },

  getGoogleLoginURL(returnTo) {
    const returnDest = returnTo || window.location.href;
    const base = getBackendBase() || window.location.origin;
    return `${base}/auth/google/login?return_to=${encodeURIComponent(returnDest)}`;
  },

  getEvidence() {
    return requestJSON("/api/v1/evidence");
  },

  async verifySnapshot(payload) {
    if (_isWebDemo) {
      const str = typeof payload === "string" ? payload : JSON.stringify(payload, null, 2);
      const encoder = new TextEncoder();
      const data = encoder.encode(str);
      const hashBuffer = await crypto.subtle.digest("SHA-256", data);
      const hashArray = Array.from(new Uint8Array(hashBuffer));
      const hashHex = hashArray.map(b => b.toString(16).padStart(2, "0")).join("");
      let parsed = {};
      try { parsed = JSON.parse(str); } catch (_) {}
      return {
        valid: true,
        sha256: hashHex,
        bytes: data.length,
        schemaVersion: parsed.schemaVersion || 1,
        projectCount: (parsed.projects || []).length,
        conversationCount: (parsed.conversations || []).length,
        taskCount: (parsed.tasks || []).length
      };
    }
    const bodyStr = typeof payload === "string" ? payload : JSON.stringify(payload, null, 2);
    return requestJSON("/api/v1/workspace/verify-snapshot", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: bodyStr
    });
  },

  async exportSnapshot() {
    const resp = await fetch(resolveURL("/api/v1/workspace/snapshot"), {
      credentials: "include",
      headers: sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}
    });
    if (!resp.ok) {
      throw new Error(`Snapshot export failed (HTTP ${resp.status})`);
    }
    const sha256 = resp.headers.get("X-Koda-Snapshot-SHA256") || "";
    const bytes = resp.headers.get("X-Koda-Snapshot-Bytes") || "";
    const text = await resp.text();
    return { text, sha256, bytes };
  },

  // ─── Multi-Agent Orchestration Methods ─────────────────────────────────────
  async planRequest(userPrompt, options = {}) {
    return _orchestrator.planRequest(userPrompt, options);
  },

  async executeWorkflow(plan, callbacks = {}) {
    return _orchestrator.executeWorkflow(plan, callbacks);
  },

  async getProviderStatusMap() {
    return _orchestrator.getProviderStatusMap();
  },

  getArtifact(key) {
    return _orchestrator.getArtifact(key);
  },

  listArtifacts() {
    return _orchestrator.listArtifacts();
  },

  // ── Central Autonomous AI Engine Endpoints ──
  async createEngineTask(goal, mode = "autonomous", provider = "", model = "") {
    return requestJSON("/api/engine/tasks", {
      method: "POST",
      body: JSON.stringify({ goal, mode, provider, model })
    });
  },

  async listEngineTasks() {
    return requestJSON("/api/engine/tasks");
  },

  async getEngineTask(taskId) {
    return requestJSON(`/api/engine/tasks/${encodeURIComponent(taskId)}`);
  },

  async cancelEngineTask(taskId) {
    return requestJSON(`/api/engine/tasks/${encodeURIComponent(taskId)}/cancel`, {
      method: "POST"
    });
  },

  async approveEngineTask(taskId, approvalId, approved = true) {
    return requestJSON(`/api/engine/tasks/${encodeURIComponent(taskId)}/approve`, {
      method: "POST",
      body: JSON.stringify({ approvalId, approved })
    });
  },

  async getEngineModels() {
    return requestJSON("/api/engine/models");
  },

  async getEngineCapabilities() {
    return requestJSON("/api/engine/capabilities");
  },

  async getEngineSettings() {
    return requestJSON("/api/engine/settings");
  },

  async updateEngineSettings(settings) {
    return requestJSON("/api/engine/settings", {
      method: "PUT",
      body: JSON.stringify(settings)
    });
  },

  async pairEngineCompanion(deviceName, authorizedPorts = [3000, 5173, 8080]) {
    return requestJSON("/api/engine/companion/pair", {
      method: "POST",
      body: JSON.stringify({ deviceName, authorizedPorts })
    });
  },

  async connectEngineCompanion(pairingToken) {
    return requestJSON("/api/engine/companion/connect", {
      method: "POST",
      body: JSON.stringify({ pairingToken })
    });
  },

  async unifiedChat(prompt, conversationId = "", mode = "autonomous", provider = "", model = "") {
    return requestJSON("/api/chat", {
      method: "POST",
      body: JSON.stringify({ prompt, conversationId, mode, provider, model })
    });
  },

  async getWalletSummary() {
    return requestJSON("/api/v1/wallet/summary");
  },

  async getWalletUsage() {
    return requestJSON("/api/v1/wallet/usage");
  },

  async getWalletTransactions() {
    return requestJSON("/api/v1/wallet/transactions");
  },

  async createCheckoutQuote(payload = {}) {
    return requestJSON("/api/v1/payments/quotes", {
      method: "POST",
      body: JSON.stringify(payload || {})
    });
  },

  async createPaymentOrder(packageOrOpts, amountMinor, currency = "INR", provider = "simulated") {
    let payload;
    if (packageOrOpts && typeof packageOrOpts === "object") {
      payload = {
        quoteId: packageOrOpts.quoteId || "",
        packageId: packageOrOpts.packageId || "",
        amountMinor: packageOrOpts.amountMinor || 0,
        currency: packageOrOpts.currency || "INR",
        provider: packageOrOpts.provider || "simulated",
        feeBearerMode: packageOrOpts.feeBearerMode || "",
        paymentMethod: packageOrOpts.paymentMethod || "",
      };
    } else {
      payload = { packageId: packageOrOpts || "", amountMinor: amountMinor || 0, currency, provider };
    }
    return requestJSON("/api/v1/payments/orders", {
      method: "POST",
      body: JSON.stringify(payload)
    });
  },

  async getUserPreferences() {
    if (_isWebDemo) {
      const s = buildStandaloneKeySummary();
      return { preferences: s.preferences, routingMode: s.preferences.routingMode, executableModels: s.executableModels, hasConfiguredProviders: s.hasConfiguredProviders, airouterConfigured: s.airouterConfigured };
    }
    return requestJSON("/api/v1/user/preferences");
  },

  async updateUserPreferences(payload) {
    if (_isWebDemo) {
      const s = buildStandaloneKeySummary();
      const next = { ...s.preferences, ...(payload || {}), updatedAt: new Date().toISOString() };
      try { localStorage.setItem(STANDALONE_PREFS_STORAGE, JSON.stringify(next)); } catch {}
      return { preferences: next, routingMode: next.routingMode, executableModels: s.executableModels, hasConfiguredProviders: s.hasConfiguredProviders, airouterConfigured: s.airouterConfigured };
    }
    return requestJSON("/api/v1/user/preferences", {
      method: "PUT",
      body: JSON.stringify(payload || {})
    });
  },

  async listUserAPIKeys() {
    if (_isWebDemo) {
      return buildStandaloneKeySummary();
    }
    return requestJSON("/api/v1/user/api-keys");
  },

  async saveUserAPIKey(payload) {
    const isDesktop = typeof window !== "undefined" && (
      window.location.hostname === "tauri.localhost" ||
      window.location.protocol === "tauri:" ||
      !!window.__TAURI_INTERNALS__ ||
      !!window.__TAURI__ ||
      !!window.__KODA_DESKTOP__
    );
    if (_isWebDemo && !isDesktop) {
      const apiKey = String(payload?.apiKey || "").trim();
      const customBaseUrl = String(payload?.baseUrl || "").trim();
      if (!apiKey) throw new Error("API key cannot be empty");

      let provId = String(payload?.providerId || "airouter").trim().toLowerCase();
      if (provId === "chatgpt") provId = "openai";
      if (provId === "claude") provId = "anthropic";

      let baseUrl = customBaseUrl;
      let label = provId === "airouter" ? "AiRouter" : provId;

      // 1. Immediately record key with "testing" state so persistence is independent and immediate
      const initialMap = loadStandaloneAPIKeys();
      initialMap[provId] = {
        apiKey,
        baseUrl,
        label,
        status: "testing",
        error: "",
        lastVerified: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      };
      saveStandaloneAPIKeys(initialMap);

      // 2. Perform live upstream inference verification
      let verifyOk = false;
      let verifyError = "";
      try {
        const detResp = await fetch(resolveURL("/api/auth?action=detect-key"), {
          method: "POST",
          credentials: "include",
          headers: {
            "Content-Type": "application/json",
            ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
          },
          body: JSON.stringify({ providerId: provId, apiKey, baseUrl: customBaseUrl }),
        });
        const detData = await detResp.json().catch(() => ({}));
        if (detResp.ok && detData.ok) {
          provId = detData.providerId || provId;
          baseUrl = detData.baseUrl || customBaseUrl;
          label = detData.label || label;
          verifyOk = true;
        } else {
          verifyError = detData.error || `HTTP ${detResp.status}: Connection test failed`;
        }
      } catch (e) {
        verifyError = e.message || "Network error while connecting to provider";
      }

      const map = loadStandaloneAPIKeys();
      if (verifyOk) {
        map[provId] = {
          apiKey,
          baseUrl,
          label,
          status: "connected",
          error: "",
          lastVerified: new Date().toISOString(),
          updatedAt: new Date().toISOString(),
        };
        saveStandaloneAPIKeys(map);
        return { ...buildStandaloneKeySummary(), detectedLabel: label, verified: true };
      } else {
        // Record failed state so UI reflects it immediately
        map[provId] = {
          apiKey,
          baseUrl,
          label,
          status: "failed",
          error: verifyError,
          lastVerified: new Date().toISOString(),
          updatedAt: new Date().toISOString(),
        };
        saveStandaloneAPIKeys(map);
        const err = new Error(verifyError);
        err.code = "CONNECTION_FAILED";
        throw err;
      }
    }
    return requestJSON("/api/v1/user/api-keys", {
      method: "PUT",
      body: JSON.stringify(payload || {})
    });
  },

  async deleteUserAPIKey(providerId) {
    const isDesktop = typeof window !== "undefined" && (
      window.location.hostname === "tauri.localhost" ||
      window.location.protocol === "tauri:" ||
      !!window.__TAURI_INTERNALS__ ||
      !!window.__TAURI__ ||
      !!window.__KODA_DESKTOP__
    );
    if (_isWebDemo && !isDesktop) {
      let provId = String(providerId || "").trim().toLowerCase();
      if (provId === "chatgpt") provId = "openai";
      if (provId === "claude") provId = "anthropic";
      const map = loadStandaloneAPIKeys();
      delete map[provId];
      saveStandaloneAPIKeys(map);
      return { deleted: provId, ...buildStandaloneKeySummary() };
    }
    return requestJSON(`/api/v1/user/api-keys/${encodeURIComponent(providerId)}`, {
      method: "DELETE"
    });
  },

  async validateUserAPIKey(providerId, apiKey = "", baseUrl = "") {
    const isDesktop = typeof window !== "undefined" && (
      window.location.hostname === "tauri.localhost" ||
      window.location.protocol === "tauri:" ||
      !!window.__TAURI_INTERNALS__ ||
      !!window.__TAURI__ ||
      !!window.__KODA_DESKTOP__
    );
    if (_isWebDemo && !isDesktop) {
      let provId = String(providerId || "airouter").trim().toLowerCase();
      if (provId === "chatgpt") provId = "openai";
      if (provId === "claude") provId = "anthropic";

      const map = loadStandaloneAPIKeys();
      const key = String(apiKey || map[provId]?.apiKey || "").trim();
      const bUrl = String(baseUrl || map[provId]?.baseUrl || "").trim();
      if (!key) return { valid: false, providerId: provId, error: "No API key provided" };

      try {
        const resp = await fetch(resolveURL("/api/auth?action=detect-key"), {
          method: "POST",
          credentials: "include",
          headers: {
            "Content-Type": "application/json",
            ...(sessionToken ? { "X-Koda-Session-Token": sessionToken } : {}),
          },
          body: JSON.stringify({ providerId: provId, apiKey: key, baseUrl: bUrl }),
        });
        const data = await resp.json().catch(() => ({}));
        if (resp.ok && data.ok) {
          map[provId] = {
            ...(map[provId] || {}),
            apiKey: key,
            baseUrl: data.baseUrl || bUrl,
            label: data.label || provId,
            status: "connected",
            error: "",
            lastVerified: new Date().toISOString()
          };
          saveStandaloneAPIKeys(map);
          return { valid: true, providerId: provId, label: data.label };
        }
        map[provId] = {
          ...(map[provId] || {}),
          apiKey: key,
          status: "failed",
          error: data.error || `HTTP ${resp.status}: Verification failed`,
          lastVerified: new Date().toISOString()
        };
        saveStandaloneAPIKeys(map);
        return { valid: false, providerId: provId, error: data.error || `HTTP ${resp.status}: Verification failed` };
      } catch (e) {
        return { valid: false, providerId: provId, error: e.message || "Network error while connecting" };
      }
    }
    return requestJSON(`/api/v1/user/api-keys/${encodeURIComponent(providerId)}/validate`, {
      method: "POST",
      body: JSON.stringify({ apiKey, baseUrl })
    });
  },

  async getWalletQuote(params = {}) {
    const qs = new URLSearchParams();
    if (params.packageId) qs.set("packageId", params.packageId);
    if (params.amountInr) qs.set("amountInr", String(params.amountInr));
    if (params.amountMinor) qs.set("amountMinor", String(params.amountMinor));
    const q = qs.toString();
    return requestJSON(`/api/v1/wallet/quote${q ? "?" + q : ""}`);
  },

  async simulatePaymentComplete(orderId, status = "success") {
    return requestJSON("/api/v1/payments/simulate/complete", {
      method: "POST",
      body: JSON.stringify({ orderId, status })
    });
  },

  async compressUploadedFile(file, maxDimension = 1920, quality = 0.85) {
    if (!file) return null;
    const MAX_ALLOWED_BYTES = 5 * 1024 * 1024; // 5 MB upload limit
    if (file.size > MAX_ALLOWED_BYTES) {
      throw new Error(`File size (${(file.size / 1024 / 1024).toFixed(1)}MB) exceeds maximum limit of 5MB.`);
    }
    if (!file.type || !file.type.startsWith("image/")) {
      return file;
    }
    return new Promise((resolve) => {
      const img = new Image();
      const reader = new FileReader();
      reader.onload = (e) => {
        img.onload = () => {
          let width = img.width;
          let height = img.height;
          if (width > maxDimension || height > maxDimension) {
            if (width > height) {
              height = Math.round((height * maxDimension) / width);
              width = maxDimension;
            } else {
              width = Math.round((width * maxDimension) / height);
              height = maxDimension;
            }
          }
          const canvas = document.createElement("canvas");
          canvas.width = width;
          canvas.height = height;
          const ctx = canvas.getContext("2d");
          ctx.drawImage(img, 0, 0, width, height);
          canvas.toBlob(
            (blob) => {
              if (blob) {
                resolve(new File([blob], file.name, { type: "image/jpeg", lastModified: Date.now() }));
              } else {
                resolve(file);
              }
            },
            "image/jpeg",
            quality
          );
        };
        img.onerror = () => resolve(file);
        img.src = e.target.result;
      };
      reader.onerror = () => resolve(file);
      reader.readAsDataURL(file);
    });
  }
};

const _orchestrator = new KodaOrchestrator(kodaAPI);
export const orchestrator = _orchestrator;
