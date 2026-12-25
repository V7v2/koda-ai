// Koda — main entry point (ES2024, native modules)
// Replaces the old monolithic main.js.
// Imports: store, dispatch, render, stream adapter, legacy API client.

import { kodaAPI } from "./api.js?v=20261114_auth_v12";
import { setStreamToken, openKodaStream, openMockStream, openSplitConsensusMock } from "./koda-stream.js?v=20261114_auth_v12";
import {
  getState, setState, resetFeed, showToast, subscribe,
  getActiveConversation, setActiveConversation,
  appendMessageToActive, updateActiveMessage, appendActiveAssistantDelta, updateConversationTitle,
} from "./koda-store.js?v=20261114_auth_v12";
import { dispatch } from "./koda-dispatch.js?v=20261114_auth_v12";
import { render, autoScroll, fastPatchStreamingCard } from "./koda-render.js?v=20261114_auth_v12";

function initVideoBackground() {
  if (typeof window === "undefined") return;
  if (window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
  if ((navigator.connection && navigator.connection.saveData) || window.innerWidth <= 480) return;
  const videoLayer = document.querySelector(".video-layer");
  if (!videoLayer) return;
}

export async function reloadBootstrap(silent = true) {
  if (typeof window !== "undefined" && window.location.search.includes("auth=success")) {
    try { localStorage.removeItem("koda_session_token"); } catch (_) {}
    try { kodaAPI.setSessionToken(""); } catch (_) {}
  }
  let data;
  try {
    data = await kodaAPI.bootstrap();
  } catch (e) {
    if (!silent) throw e;
    return false;
  }

  const tok = data.sessionToken || "";
  setStreamToken(tok);
  kodaAPI.setSessionToken(tok);

  const isDesktop = typeof window !== "undefined" && (
    window.location.hostname === "tauri.localhost" ||
    window.location.protocol === "tauri:" ||
    !!window.__TAURI_INTERNALS__ ||
    !!window.__TAURI__ ||
    !!window.__KODA_DESKTOP__
  );

  const isNativeAuthed = !!(data.nativeAuth && data.nativeAuth.authenticated && data.nativeAuth.user && data.nativeAuth.user.email);
  const isGoogleServerAuthed = !!(data.googleAuth && data.googleAuth.authenticated && data.googleAuth.user && data.googleAuth.user.email);
  const isOperatorOptedIn = isDesktop && (typeof localStorage !== "undefined" && localStorage.getItem("koda_desktop_operator") === "true");

  let activeProfile = null;
  if (isNativeAuthed) {
    activeProfile = {
      id: data.nativeAuth.user.id,
      name: data.nativeAuth.user.displayName || data.nativeAuth.user.email,
      email: data.nativeAuth.user.email,
      authStatus: "native_authenticated"
    };
  } else if (isGoogleServerAuthed) {
    activeProfile = {
      id: data.googleAuth.user.id,
      name: data.googleAuth.user.name,
      email: data.googleAuth.user.email,
      picture: data.googleAuth.user.picture || "",
      authStatus: "google_authenticated"
    };
  } else if (isOperatorOptedIn) {
    activeProfile = {
      id: "desktop_operator",
      name: "Local Operator",
      email: "operator@local",
      authStatus: "desktop_local"
    };
  } else if (data.profile && data.profile.email && data.profile.authStatus !== "unauthenticated") {
    activeProfile = data.profile;
  }

  const isAuthed = !!(activeProfile && activeProfile.email);

  if (activeProfile && activeProfile.email && typeof localStorage !== "undefined") {
    try { localStorage.setItem("koda_google_user", JSON.stringify(activeProfile)); } catch (_) {}
  } else if (!isAuthed && typeof localStorage !== "undefined") {
    try { localStorage.removeItem("koda_google_user"); } catch (_) {}
  }

  const mergedMap = new Map();
  for (const a of (data.accounts || [])) { if (a && a.id) mergedMap.set(a.id, a); }

  const accounts = Array.from(mergedMap.values()).map(a => ({
    ...a,
    _uiState: a.status === "active" ? "ready" : "expired",
    masked_key: a.maskedSecret || "••••••••",
    quota_used: 0,
    quota_total: 10000,
  }));

  const activeProviderIds = new Set(accounts.filter(a => a.status === "active").map(a => a.providerId || a.provider));

  const providers = (data.providers || []).map(p => {
    if (activeProviderIds.has(p.id)) {
      return {
        ...p,
        authConfigured: true,
        connectionState: "connected_validated",
        providerStatus: "ready",
        statusNote: "Active BYOA Account Connected"
      };
    }
    return p;
  });

  const conversations = data.conversations || [];
  const projects = data.projects || [];
  // Opening Koda or refreshing a tab defaults directly to a fresh new chat unless explicitly deep-linked with ?thread=id
  const urlParams = typeof window !== "undefined" ? new URLSearchParams(window.location.search) : null;
  const requestedThread = urlParams?.get("thread");
  const initialConv = requestedThread ? (conversations.find(c => c.id === requestedThread) || null) : null;

  setState({
    bootstrapped: true,
    isWebDemo: !!data.isWebDemo,
    sessionToken: tok,
    profile: activeProfile,
    googleAuth: {
      configured: true,
      authenticated: isAuthed,
      canonicalBackendRequired: false,
      user: activeProfile ? {
        id: activeProfile.id,
        name: activeProfile.name || "Operator",
        email: activeProfile.email || "",
        picture: activeProfile.picture || "",
      } : null,
    },
    nativeAuth: data.nativeAuth || {
      enabled: true,
      authenticated: isNativeAuthed,
      authMethod: isNativeAuthed ? "koda_native" : "",
      user: isNativeAuthed ? data.nativeAuth.user : null,
      emailProviderConfigured: !!data.nativeAuth?.emailProviderConfigured,
      canonicalBackendRequired: false,
    },
    accounts,
    conversations,
    providers,
    targetEcosystems: data.targetEcosystems || [],
    routingPreferences: data.routingPreferences || {
      defaultCodingPolicy: "ask_each_time",
      multiModelCollaboration: false,
    },
    projects,
    tools: data.tools || [],
    toolApprovals: data.toolApprovals || [],
    auditLog: data.auditLog || [],
    evidenceLedger: data.evidenceLedger || [],
    activeProjectId: (projects && projects[0]?.id) || "proj_genesis01",
    activeConversationId: initialConv ? initialConv.id : null,
    routingMode: (data.userModelPreferences?.routingMode === "manual") ? "manual" : "auto",
    router: { ...getState().router, mode: (data.userModelPreferences?.routingMode === "manual") ? "manual" : "auto" },
    executableModels: Array.isArray(data.executableModels) ? data.executableModels : [],
    userModelPreferences: data.userModelPreferences || { routingMode: "auto", preferredManualModel: "", enabledModels: [] },
    hasConfiguredProviders: !!data.hasConfiguredProviders,
    airouterConfigured: !!data.airouterConfigured,
    userApiKeys: Array.isArray(data.userApiKeys) ? data.userApiKeys : [],
    selectedProviderId: (() => {
      const prefs = data.userModelPreferences || {};
      if (prefs.routingMode !== "manual") return "auto";
      const execs = (data.executableModels || []).filter(m => m.executable && (prefs.enabledModels || []).includes(m.key));
      if (prefs.preferredManualModel && execs.some(m => m.key === prefs.preferredManualModel)) {
        return prefs.preferredManualModel.split("/")[0];
      }
      return execs[0]?.providerId || "";
    })(),
    selectedModelId: (() => {
      const prefs = data.userModelPreferences || {};
      if (prefs.routingMode !== "manual") return "auto";
      const execs = (data.executableModels || []).filter(m => m.executable && (prefs.enabledModels || []).includes(m.key));
      if (prefs.preferredManualModel && execs.some(m => m.key === prefs.preferredManualModel)) {
        return prefs.preferredManualModel.split("/")[1];
      }
      return execs[0]?.modelId || "";
    })(),
    composer: { draft: "", state: "empty", queued: 0 },
    conn: "closed",
  });

  // Hydrate user API keys & model preferences asynchronously
  await Promise.all([
    kodaAPI.listUserAPIKeys().catch(() => null),
    kodaAPI.getUserPreferences().catch(() => null),
  ]).then(([keysRes, userPrefsRes]) => {
    const patch = {};
    if (keysRes) {
      if (Array.isArray(keysRes.apiKeys)) patch.userApiKeys = keysRes.apiKeys;
      if (typeof keysRes.airouterConfigured === "boolean") patch.airouterConfigured = keysRes.airouterConfigured;
      if (Array.isArray(keysRes.executableModels)) patch.executableModels = keysRes.executableModels;
      if (typeof keysRes.hasConfiguredProviders === "boolean") patch.hasConfiguredProviders = keysRes.hasConfiguredProviders;
    }
    if (userPrefsRes && userPrefsRes.preferences) {
      const prefs = userPrefsRes.preferences;
      patch.userModelPreferences = prefs;
      patch.routingMode = prefs.routingMode === "manual" ? "manual" : "auto";
      if (Array.isArray(userPrefsRes.executableModels)) {
        patch.executableModels = userPrefsRes.executableModels;
      }
      if (typeof userPrefsRes.hasConfiguredProviders === "boolean") {
        patch.hasConfiguredProviders = userPrefsRes.hasConfiguredProviders;
      }
    }
    if (Object.keys(patch).length > 0) {
      setState(patch);
    }
  });
  return true;
}

if (typeof window !== "undefined") {
  window.__kodaReloadBootstrap = reloadBootstrap;
}

// ─── Bootstrap ────────────────────────────────────────────────────────────────
async function bootstrap() {
  // Mount boot screen immediately
  const root = document.getElementById("koda-app");
  if (!root) return;
  root.innerHTML = `
    <div class="boot-screen">
      <div class="boot-spinner"></div>
      <p class="boot-label">KODA · INITIALIZING</p>
    </div>`;

  try {
    await reloadBootstrap(false);
  } catch (e) {
    root.innerHTML = `
      <div class="boot-screen">
        <p class="boot-label" style="color:var(--err);">BOOT FAILED: ${e.message || "Network error"}</p>
        <button class="btn btn--primary" onclick="location.reload()">Retry</button>
      </div>`;
    return;
  }

  const currentProfile = getState().profile;
  const isAuthed = !!(currentProfile && currentProfile.email);
  const urlParams = new URLSearchParams(window.location.search);
  const isAuthSuccess = urlParams.get("auth") === "success";

  const isDesktop = typeof window !== "undefined" && (
    window.location.hostname === "tauri.localhost" ||
    window.location.protocol === "tauri:" ||
    !!window.__TAURI_INTERNALS__ ||
    !!window.__TAURI__ ||
    !!window.__KODA_DESKTOP__
  );

  // Enforce authentication gate on web: unauthenticated visitors must sign in
  if (!isAuthed && !isDesktop && !isAuthSuccess) {
    const authErr = urlParams.get("error") || urlParams.get("auth_error");
    if (authErr) {
      window.location.replace(`/login?error=${encodeURIComponent(authErr)}`);
      return;
    }
    window.location.replace("/login?return_to=/app");
    return;
  }

  // Handle OAuth redirect notifications in URL query params (no tokens or PII in URL)
  if (isAuthSuccess) {
    const gUser = getState().googleAuth?.user || currentProfile;
    if (gUser?.email) {
      showToast(`Signed in with Google as ${gUser.email}`, "ok", 4500);
    } else {
      showToast("Signed in successfully", "ok", 3500);
    }
    window.history.replaceState(null, "", window.location.pathname);
  } else if (urlParams.get("auth") === "signup" || urlParams.get("auth") === "signin") {
    const requestedMode = urlParams.get("auth") === "signup" ? "signup" : "entry";
    setState({ authModalOpen: true, authModalMode: requestedMode, authModalError: "", authModalNotice: "" });
    window.history.replaceState(null, "", window.location.pathname);
  } else if (urlParams.get("auth") === "logged_out") {
    setState({
      googleAuth: {
        configured: !!getState().googleAuth?.configured,
        authenticated: false,
        user: null
      }
    });
    showToast("Signed out", "ok", 3000);
    window.history.replaceState(null, "", window.location.pathname);
  } else if (urlParams.get("auth_error")) {
    const errCode = urlParams.get("auth_error");
    if (errCode === "google_oauth_not_configured") {
      showToast("Google OAuth 2.0 is not configured in backend .env", "warn", 6000);
      setState({ googleAuthModalOpen: true });
    } else {
      showToast("Google authentication notice: " + errCode, "err", 6000);
    }
    window.history.replaceState(null, "", window.location.pathname);
  }

  // Initial render
  render();
  try { initVideoBackground(); } catch (_) {}

  // Wire re-render on every state change
  subscribe(() => {
    render();
  });

  // Dev: check if we're on the mock stream path
  if (location.search.includes("mock=split")) {
    startMockStream("split");
  } else if (location.search.includes("mock=1") || location.pathname.includes("/dev/")) {
    startMockStream("full");
  }

  // Attach global event handlers
  attachGlobalHandlers();
}

// ─── Smart Conversation Title Generator ─────────────────────────────────────
export function generateSmartTitle(rawPrompt) {
  if (!rawPrompt || typeof rawPrompt !== "string") return "Workspace Session";
  const cleaned = rawPrompt.trim().replace(/\s+/g, " ");
  const lower = cleaned.toLowerCase();

  // 1. Common greetings & conversational openers
  if (/^(yo|wsp|wassup|what'?s up|sup|hello|hi|hey|hai|heya|howdy|good morning|good evening|good afternoon)(\s+(koda|bro|twin|dude|there|man))?[!?.]*$/i.test(lower)) {
    return "Casual Chat";
  }
  if (/^(how are you|how'?s life|how is it going|how are things|what are you doing)[!?.]*$/i.test(lower)) {
    return "Catching Up";
  }
  if (lower.startsWith("wait so how much do you know") || lower.startsWith("what do you know about me")) {
    return "Memory & Preferences";
  }

  // 2. Remove filler prompt prefixes
  let core = cleaned
    .replace(/^(can you (please )?|could you (please )?|please |i want (you )?to |help me (with )?|i need (you )?to |write (me )?a |create a |generate a |give me a |tell me about |what (is|are) |how (do i|to|can i) |look up |search for )/i, "")
    .trim();

  // Strip trailing punctuation
  core = core.replace(/[?.!,:;]+$/, "").trim();

  if (!core) return "Workspace Session";

  // Split into words & capitalize
  const words = core.split(" ");
  const titleWords = words.slice(0, 5);
  const lowerWords = new Set(["a", "an", "the", "and", "but", "or", "for", "nor", "on", "at", "to", "from", "by", "with", "in", "of"]);
  const capitalized = titleWords.map((w, idx) => {
    const wLower = w.toLowerCase();
    if (idx > 0 && lowerWords.has(wLower)) return wLower;
    return w.charAt(0).toUpperCase() + w.slice(1);
  }).join(" ");

  if (capitalized.length > 36) {
    return capitalized.slice(0, 33).trim() + "…";
  }
  return capitalized;
}

// ─── Handlers ─────────────────────────────────────────────────────────────────
function attachGlobalHandlers() {
  let _isSendingMessage = false;

  const resetComposerUI = () => {
    _isSendingMessage = false;
    const ta = document.getElementById("koda-textarea");
    if (ta) {
      ta.disabled = false;
      ta.placeholder = "Ask Koda";
      ta.style.opacity = "1";
      ta.style.cursor = "text";
    }
    const sendBtn = document.getElementById("koda-send");
    if (sendBtn) {
      sendBtn.dataset.action = "send";
      sendBtn.title = "Send message (Enter)";
      sendBtn.setAttribute("aria-label", "Send message");
      sendBtn.disabled = !ta?.value?.trim();
      sendBtn.innerHTML = `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12h14M12 5l7 7-7 7"/></svg>`;
    }
  };

  // Global helper for prompt dispatch (used by retry-message action)
  window.kodaDispatchUserPrompt = (promptText) => {
    if (!promptText || !promptText.trim()) return;
    document.dispatchEvent(new CustomEvent("koda:send", { detail: { prompt: promptText.trim() } }));
  };

  // Composer send
  document.addEventListener("koda:send", async (e) => {
    const { prompt } = e.detail;
    if (!prompt?.trim()) return;

    const s = getState();
    // Guard: strictly single active stream at any time
    if (s.conn === "live" || _isSendingMessage) {
      console.warn("[Koda] Blocked concurrent message send while stream is active");
      return;
    }
    _isSendingMessage = true;

    const activeAccounts = (s.accounts || []).filter(a => a._uiState === "ready" || a._uiState === "active" || a.status === "active");
    const requestedProv = e.detail?.providerId || s.selectedProviderId || "auto";

    // Clear draft from textarea & keep it fully open and editable for the next message
    const ta = document.getElementById("koda-textarea");
    if (ta) {
      ta.value = "";
      ta.style.height = "auto";
      ta.disabled = false;
      ta.placeholder = "Ask Koda";
      ta.style.opacity = "1";
      ta.style.cursor = "text";
    }
    const sendBtn = document.getElementById("koda-send");
    if (sendBtn) {
      sendBtn.dataset.action = "stop-stream";
      sendBtn.title = "Stop stream";
      sendBtn.setAttribute("aria-label", "Stop stream");
      sendBtn.disabled = false;
      sendBtn.innerHTML = `<svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>`;
    }

    setState({ composer: { ...getState().composer, draft: "", state: "sending" } });

    // Multi-Agent Debate mode
    if (s.router.mode === "debate") {
      const prefs = s.routingPreferences || {};
      const targets = (s.debateTargets && s.debateTargets.length > 0)
        ? s.debateTargets
        : (activeAccounts.length > 0
            ? activeAccounts.slice(0, 3).map(a => ({
                accountId: a.id,
                providerId: a.provider || a.providerId || "koda-sandbox",
                modelId: a.defaultModel || "gemini-2.0-flash",
              }))
            : [
                { providerId: "koda-sandbox", modelId: "koda-diagnostic-v1", modelName: "Diagnostic v1 (Simulated)" },
                { providerId: "koda-sandbox", modelId: "koda-critic-v1", modelName: "Critic v1 (Simulated)" },
              ]
          );

      if (!prefs.multiModelCollaboration && !e.detail?.optInCollaboration) {
        setState({
          pendingCollaboration: { prompt, targets },
          composer: { ...getState().composer, state: "ready" },
        });
        render();
        return;
      }

      resetFeed();
      render();

      let closeStream = null;
      if (s.isWebDemo) {
        showToast("Initiating Multi-Model Debate & Consensus Engine...", "ok", 3000);
        closeStream = openMockStream(dispatch);
        setState({ closeStream, composer: { ...getState().composer, state: "locked" } });
        return;
      }

      try {
        closeStream = openKodaStream(
          "session-" + Date.now(),
          dispatch,
          {
            endpoint: "/api/v1/debate/stream",
            payload: { prompt, targets, mode: "debate", optInCollaboration: true },
          }
        );
        setState({ closeStream, composer: { ...getState().composer, state: "locked" } });
      } catch (err) {
        showToast("Failed to start debate: " + err.message, "err");
        setState({ composer: { ...getState().composer, state: "error" } });
      }
      return;
    }

    // Standard Managed Conversation Flow (Zero local bridges, zero client fake fallbacks)
    const activeMode = (s.routingMode === "manual") ? "manual" : "auto";
    let provId = "auto";
    let modId = "auto";

    if (activeMode === "manual") {
      provId = e.detail?.providerId || s.selectedProviderId || "";
      modId = e.detail?.modelId || s.selectedModelId || "";
      if (!provId || provId === "auto" || !modId || modId === "auto") {
        showToast("Select an enabled model in Manual mode or switch to Auto.", "warn", 3500);
        setState({ composer: { ...getState().composer, state: "ready" } });
        return;
      }
    }

    let activeConv = getActiveConversation();
    const smartTitle = generateSmartTitle(prompt);

    // Ownerless legacy seed conversations cannot be billed/executed on /api/chat -> create a user-owned conversation automatically
    if (!activeConv || (!activeConv.userId && !kodaAPI.isDemoMode())) {
      const projId = (s.projects && s.projects[0]?.id) || "proj_genesis01";
      try {
        activeConv = await kodaAPI.createConversation({
          projectId: projId,
          title: smartTitle,
          providerId: activeMode === "manual" ? provId : "",
          modelId: activeMode === "manual" ? modId : "",
        });
        setState({
          conversations: [activeConv, ...(getState().conversations || []).filter(c => c.id !== activeConv.id)],
          activeConversationId: activeConv.id,
        });
      } catch (err) {
        showToast("Failed to start conversation: " + err.message, "err");
        resetComposerUI();
        setState({ composer: { ...getState().composer, state: "error" } });
        return;
      }
    } else if (!activeConv.title || ["Workspace Session", "New Workspace", "New Conversation", "New Thread"].includes(activeConv.title)) {
      updateConversationTitle(activeConv.id, smartTitle);
    }

    const userMsgId = "msg_user_" + Date.now();
    const assistantMsgId = "msg_asst_" + Date.now();

    const userMsg = {
      id: userMsgId,
      conversationId: activeConv.id,
      role: "user",
      content: prompt,
      providerId: provId,
      modelId: modId,
      createdAt: new Date().toISOString(),
    };

    const assistantMsg = {
      id: assistantMsgId,
      conversationId: activeConv.id,
      role: "assistant",
      content: "",
      providerId: provId,
      modelId: modId,
      simulated: provId === "koda-sandbox",
      isStreaming: true,
      createdAt: new Date().toISOString(),
    };

    const priorMessages = (activeConv.messages || [])
      .filter(m => !m.isError && m.content)
      .map(m => ({ role: m.role, content: m.content }));

    appendMessageToActive(userMsg);
    appendMessageToActive(assistantMsg);
    setState({
      conn: "live",
      scrollAtBottom: true,
      composer: { ...getState().composer, state: "sending" }
    });
    render();
    const feed = document.getElementById("koda-feed");
    if (feed) feed.scrollTop = feed.scrollHeight;

    const abortCtrl = new AbortController();
    let streamRafPending = false;
    setState({
      closeStream: () => abortCtrl.abort()
    });

    try {
      await kodaAPI.streamMessage(
        activeConv.id,
        {
          content: prompt,
          mode: activeMode,
          providerId: provId,
          modelId: modId,
          confirmedCodingSelection: !!e.detail?.confirmedCodingSelection,
          messages: priorMessages,
        },
        {
          onMeta: (meta) => {
            updateActiveMessage(assistantMsgId, {
              providerId: meta.providerId || provId,
              modelId: meta.modelId || modId,
              routingMode: meta.routingMode || undefined,
            });
            if (meta.conversationTitle) {
              updateConversationTitle(activeConv.id, meta.conversationTitle);
            }
            render();
          },
          onDelta: (text) => {
            appendActiveAssistantDelta(assistantMsgId, text);
            if (!streamRafPending) {
              streamRafPending = true;
              requestAnimationFrame(() => {
                streamRafPending = false;
                const patched = fastPatchStreamingCard(assistantMsgId);
                if (!patched) {
                  render();
                }
                autoScroll();
              });
            }
          },
          onDone: (doneData = {}) => {
            streamRafPending = false;
            const finalMsg = doneData.assistantMessage || {};
            if (doneData.conversationTitle) {
              updateConversationTitle(activeConv.id, doneData.conversationTitle);
            }
            updateActiveMessage(assistantMsgId, {
              isStreaming: false,
              providerId: doneData.provider || undefined,
              modelId: doneData.model || undefined,
              routingMode: doneData.routingMode || undefined,
              ...(finalMsg.content ? { content: finalMsg.content } : {}),
              tokens: doneData.usage?.TotalTokens || finalMsg.tokenEstimate || doneData.tokens,
              latencyMs: doneData.latencyMs,
              simulated: finalMsg.simulated ?? false,
            });
            resetComposerUI();
            setState({
              conn: "closed",
              closeStream: null,
              composer: { ...getState().composer, state: "ready" }
            });
            render();
            const ta = document.getElementById("koda-textarea");
            if (ta) {
              ta.focus();
            }

            // Refresh sidebar conversation titles (including async AI title updates)
            if (!kodaAPI.isDemoMode()) {
              setTimeout(() => {
                kodaAPI.bootstrap().then(b => {
                  if (b && Array.isArray(b.conversations)) {
                    const updated = b.conversations.find(c => c.id === activeConv.id);
                    if (updated && updated.title && !["Workspace Session", "New Workspace", "New Conversation"].includes(updated.title)) {
                      updateConversationTitle(activeConv.id, updated.title);
                      render();
                    }
                  }
                }).catch(() => {});
              }, 2500);
            }
          },
          onError: (errData) => {
            const isInsufficientBalance = errData.code === "INSUFFICIENT_BALANCE" || (errData.error && errData.error.toLowerCase().includes("insufficient"));
            const errorMsg = isInsufficientBalance
              ? "You're running low on Koda credits. Your current balance isn't sufficient for this request. Add credits to continue."
              : (errData.error || "Generation error");
            updateActiveMessage(assistantMsgId, {
              isStreaming: false,
              isError: true,
              error_code: errData.code || "STREAM_ERROR",
              error_msg: errorMsg,
              insufficientBalance: isInsufficientBalance,
            });
            showToast(errorMsg, isInsufficientBalance ? "warn" : "err", 4000);
            resetComposerUI();
            setState({
              conn: "closed",
              closeStream: null,
              composer: { ...getState().composer, state: "ready" }
            });
            render();
            const ta = document.getElementById("koda-textarea");
            if (ta) {
              ta.focus();
            }
          }
        },
        abortCtrl.signal
      );
    } catch (err) {
      if (err.code === "CODING_SELECTION_REQUIRED") {
        const curConv = getActiveConversation();
        if (curConv && curConv.messages) {
          curConv.messages = curConv.messages.filter(m => m.id !== assistantMsgId);
        }
        setState({
          pendingCodingTask: {
            conversationId: activeConv.id,
            prompt,
            details: err.details || {},
            eligibleProviders: err.details?.eligibleProviders || [],
            unavailableProviders: err.details?.unavailableProviders || [],
          },
          conn: "closed",
          closeStream: null,
          composer: { ...getState().composer, state: "ready" },
        });
        render();
        return;
      }
      if (err.name === "AbortError") {
        updateActiveMessage(assistantMsgId, { isStreaming: false, isInterrupted: true });
      } else {
        const curMsg = (getActiveConversation()?.messages || []).find(m => m.id === assistantMsgId);
        // Only populate if not already populated by onError with specific provider code
        if (!curMsg || !curMsg.isError) {
          const isInsufficientBalance = err.code === "INSUFFICIENT_BALANCE" || (err.message && err.message.toLowerCase().includes("insufficient"));
          let rawMsg = err.message || "Failed to stream message";
          if (rawMsg.includes("Error in input stream") || rawMsg.includes("network error") || rawMsg.includes("Stream connection closed")) {
            rawMsg = "Stream connection interrupted before the response finished.";
          }
          const errorMsg = isInsufficientBalance
            ? "You're running low on Koda credits. Your current balance isn't sufficient for this request. Add credits to continue."
            : rawMsg;
          updateActiveMessage(assistantMsgId, {
            isStreaming: false,
            isError: true,
            error_code: err.code || "STREAM_INTERRUPTED",
            error_msg: errorMsg,
            insufficientBalance: isInsufficientBalance,
          });
          showToast(errorMsg, isInsufficientBalance ? "warn" : "err", 4000);
        }
      }
      resetComposerUI();
      setState({
        conn: "closed",
        closeStream: null,
        composer: { ...getState().composer, state: "ready" }
      });
      render();
    }
  });

  // Stop stream
  document.addEventListener("koda:stop-stream", () => {
    resetComposerUI();
    const s = getState();
    if (typeof s.closeStream === "function") {
      try { s.closeStream(); } catch (_) {}
    }
    const conv = getActiveConversation();
    if (conv && conv.messages) {
      const lastMsg = conv.messages[conv.messages.length - 1];
      if (lastMsg && lastMsg.role === "assistant" && lastMsg.isStreaming) {
        updateActiveMessage(lastMsg.id, { isStreaming: false, isInterrupted: true });
      }
    }
    setState({ closeStream: null, composer: { ...s.composer, state: "ready" }, conn: "closed" });
    render();
    showToast("Generation stopped", "ok", 2500);
  });
}

// ─── Mock stream launcher ─────────────────────────────────────────────────────
function startMockStream(kind = "full") {
  resetFeed();

  // Seed mock accounts if none
  if (getState().accounts.length === 0) {
    setState({
      accounts: [
        { id: "acct-a", label: "kai@work", provider: "anthropic", masked_key: "••••3f9a", _uiState: "ready", quota_used: 7600, quota_total: 10000 },
        { id: "acct-b", label: "kai@personal", provider: "openai",    masked_key: "••••9c2d", _uiState: "cooling", quota_used: 10000, quota_total: 10000, resets_at: "14:00 UTC" },
        { id: "acct-c", label: "work-gemini",  provider: "google",    masked_key: "••••8e1b", _uiState: "exhausted", quota_used: 10000, quota_total: 10000, resets_at: "00:00 UTC" },
      ],
      cooldowns: { "acct-b": 42 },
    });
  }

  render();

  let close;
  if (kind === "split") {
    close = openSplitConsensusMock(dispatch);
  } else {
    close = openMockStream(dispatch);
  }
  setState({ closeStream: close });
}

// ─── Application Bootstrap Initialization ─────────────────────────────────────
// Safe against late-loading modules where DOMContentLoaded already fired
function launchApp() {
  if (location.pathname.startsWith("/dev")) {
    bootstrap().then(() => {
      const kind = location.search.includes("split") ? "split" : "full";
      setTimeout(() => startMockStream(kind), 500);
    }).catch(err => {
      console.error("Koda bootstrap error:", err);
    });
  } else {
    bootstrap().catch(err => {
      console.error("Koda bootstrap error:", err);
      const root = document.getElementById("koda-app");
      if (root) {
        root.className = "";
        delete root.dataset.rendered;
        root.innerHTML = `
          <div style="display:flex;flex-direction:column;align-items:center;justify-content:center;width:100vw;min-height:100vh;background:#09090b;color:#f4f4f5;font-family:sans-serif;text-align:center;padding:24px;box-sizing:border-box;">
            <h2 style="margin-bottom:8px;font-size:20px;">Koda Workspace Initialization Notice</h2>
            <p style="color:#a1a1aa;max-width:500px;margin-bottom:16px;font-size:14px;">${err?.message || "An unexpected error occurred while starting the workspace interface."}</p>
            <button onclick="location.reload()" style="padding:10px 18px;background:#ffffff;color:#000000;border:none;border-radius:9999px;cursor:pointer;font-weight:600;">Reload Workspace</button>
          </div>`;
      }
    });
  }
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", launchApp);
} else {
  launchApp();
}
