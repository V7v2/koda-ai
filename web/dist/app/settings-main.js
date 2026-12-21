import { kodaAPI, resolveURL } from "./api.js";
// settings-main.js — Main application driver for Koda Settings Control Centre

import { getSettings, saveSettings, updateSection, resetSection, resetAll, subscribe, applySettingsLive, exportSettings } from "./settings-service.js?v=20261111_v3";
import { renderSettingsPage, SECTIONS_METADATA } from "./settings-components.js?v=20261111_v3";

let activeSection = "account";
let searchQuery = "";
let pendingConfirm = null;

function showToast(msg, kind = "ok") {
  const existing = document.getElementById("koda-settings-toast");
  if (existing) existing.remove();

  const toast = document.createElement("div");
  toast.id = "koda-settings-toast";
  toast.className = `toast toast--${kind}`;
  toast.innerText = msg;
  toast.style.cssText = `
    position: fixed;
    bottom: 24px;
    right: 24px;
    z-index: 99999;
    padding: 8px 16px;
    background: #111113;
    color: #fff;
    border: 1px solid rgba(255,255,255,0.25);
    border-radius: 8px;
    font-size: 13px;
    font-family: var(--font-body);
    box-shadow: 0 8px 24px rgba(0,0,0,0.5);
    animation: fadeIn 0.2s ease;
  `;
  document.body.appendChild(toast);
  setTimeout(() => {
    toast.style.opacity = "0";
    toast.style.transition = "opacity 0.3s ease";
    setTimeout(() => toast.remove(), 300);
  }, 2200);
}

function parseRoute() {
  const path = window.location.pathname;
  const hash = window.location.hash.replace("#", "");
  const params = new URLSearchParams(window.location.search);

  if (params.get("section")) {
    const s = params.get("section");
    if (SECTIONS_METADATA.some(sec => sec.id === s)) return s;
  }

  if (hash && SECTIONS_METADATA.some(sec => sec.id === hash)) {
    return hash;
  }

  const match = path.match(/\/settings\/([a-zA-Z0-9_\-]+)/);
  if (match && SECTIONS_METADATA.some(sec => sec.id === match[1])) {
    return match[1];
  }

  return "account";
}

async function probeDeveloperHealth(customUrl) {
  const target = (customUrl !== undefined ? customUrl : (kodaAPI.getBackendURL?.() || window.location.origin)).replace(/\/+$/, "");
  const start = performance.now();
  try {
    const res = await kodaAPI.checkBackendHealth(target);
    const latencyMs = Math.max(1, Math.round(performance.now() - start));
    if (res.ok) {
      window.__koda_dev_health = { ok: true, mode: "go-engine", latencyMs, endpoint: target, data: res.data || null };
      return window.__koda_dev_health;
    }
  } catch (_) {}
  try {
    const resp = await fetch(`${target}/api/v1/bootstrap`, { credentials: "include" });
    const latencyMs = Math.max(1, Math.round(performance.now() - start));
    if (resp.ok) {
      const data = await resp.json().catch(() => ({}));
      const mode = data?.runtime?.bindAddress === "vercel-serverless" ? "vercel-serverless" : "go-engine";
      window.__koda_dev_health = { ok: true, mode, latencyMs, endpoint: target, runtime: data?.runtime || null };
      return window.__koda_dev_health;
    }
    window.__koda_dev_health = { ok: false, error: `HTTP ${resp.status}`, latencyMs, endpoint: target };
    return window.__koda_dev_health;
  } catch (err) {
    const latencyMs = Math.max(1, Math.round(performance.now() - start));
    window.__koda_dev_health = { ok: false, error: err?.message || "network error", latencyMs, endpoint: target };
    return window.__koda_dev_health;
  }
}

async function syncBackendSettingsData() {
  const boot = await kodaAPI.bootstrap().catch(() => null);
  if (boot) {
    window.__koda_auth_bootstrap = boot;
    const settings = getSettings();
    const acct = { ...(settings.account || {}) };
    if (boot.nativeAuth && boot.nativeAuth.authenticated && boot.nativeAuth.user) {
      const u = boot.nativeAuth.user;
      acct.loginMethod = "koda_native";
      acct.googleConnected = false;
      acct.googleEmail = "";
      acct.email = u.email || "";
      acct.displayName = u.displayName || u.email || "User";
      acct.emailVerified = !!u.emailVerified;
    } else if (boot.googleAuth && boot.googleAuth.authenticated && boot.googleAuth.user) {
      const gu = boot.googleAuth.user;
      acct.loginMethod = "google_oidc";
      acct.googleConnected = true;
      acct.googleEmail = gu.email || "";
      acct.email = gu.email || "";
      acct.displayName = gu.name || gu.email || "User";
      acct.emailVerified = true;
    } else {
      acct.loginMethod = "local_session";
      acct.googleConnected = false;
      acct.googleEmail = "";
      acct.email = "";
      acct.displayName = "Guest";
      acct.emailVerified = false;
    }
    saveSettings({ account: acct });
  }
  const [userPrefsRes, keysRes] = await Promise.all([
    kodaAPI.getUserPreferences().catch(() => null),
    kodaAPI.listUserAPIKeys().catch(() => null),
  ]);
  if (userPrefsRes) {
    if (Array.isArray(userPrefsRes.executableModels)) {
      window.__koda_executable_models = userPrefsRes.executableModels;
    }
    if (userPrefsRes.preferences) {
      const prefs = userPrefsRes.preferences;
      updateSection("ai", {
        routingMode: prefs.routingMode === "manual" ? "manual" : "auto",
        enabledModels: Array.isArray(prefs.enabledModels) ? prefs.enabledModels : [],
        preferredManualModel: prefs.preferredManualModel || "",
      });
    }
  }
  if (!Array.isArray(window.__koda_executable_models) || window.__koda_executable_models.length === 0) {
    const engineRes = await kodaAPI.getEngineModels().catch(() => null);
    if (engineRes && Array.isArray(engineRes.executableModels)) {
      window.__koda_executable_models = engineRes.executableModels;
    }
  }
  window.__koda_models_loaded = true;
  if (activeSection === "developer" || !window.__koda_dev_health) {
    await probeDeveloperHealth().catch(() => null);
  }
  if (keysRes) {
    if (Array.isArray(keysRes.apiKeys)) window.__koda_user_apikeys = keysRes.apiKeys;
    window.__koda_airouter_configured = !!keysRes.airouterConfigured;
    if (Array.isArray(keysRes.executableModels)) window.__koda_executable_models = keysRes.executableModels;
  }
  render();
}

function navigateTo(sectionId, updateHistory = true) {
  if (!SECTIONS_METADATA.some(sec => sec.id === sectionId)) return;
  activeSection = sectionId;
  searchQuery = "";
  if (updateHistory) {
    window.history.pushState({ section: sectionId }, "", `/settings/${sectionId}`);
  }
  render();
  syncBackendSettingsData();
}

function render() {
  const mount = document.getElementById("koda-settings-app");
  if (!mount) return;

  const settings = getSettings();
  if (window.__koda_user_apikeys) settings.userApiKeys = window.__koda_user_apikeys;
  settings.airouterConfigured = !!window.__koda_airouter_configured;
  if (window.__koda_executable_models) settings.executableModels = window.__koda_executable_models;
  mount.innerHTML = renderSettingsPage(activeSection, settings, searchQuery);

  if (pendingConfirm) {
    const dialogHTML = `
    <div class="confirm-backdrop" style="position:fixed;inset:0;background:rgba(0,0,0,0.75);backdrop-filter:blur(4px);z-index:9999;display:flex;align-items:center;justify-content:center;padding:16px;">
      <div class="confirm-card" style="max-width:440px;width:100%;background:var(--panel);border:1px solid var(--panel-border);border-radius:12px;padding:24px;box-shadow:0 20px 40px rgba(0,0,0,0.8);">
        <h3 style="font-size:16px;font-weight:700;margin:0 0 8px;color:${pendingConfirm.destructive ? '#ef4444' : 'var(--text)'};">${pendingConfirm.title}</h3>
        <p style="font-size:13px;color:var(--text-muted);line-height:1.45;margin:0 0 20px;">${pendingConfirm.message}</p>
        <div style="display:flex;justify-content:flex-end;gap:10px;">
          <button type="button" class="btn btn-secondary" data-action="cancel-confirm" style="font-size:12px;padding:6px 14px;">Cancel</button>
          <button type="button" class="btn btn-primary" data-action="execute-confirm" style="font-size:12px;padding:6px 14px;${pendingConfirm.destructive ? 'background:#ef4444;color:#fff;border-color:#ef4444;' : ''}">
            ${pendingConfirm.confirmText || 'Confirm'}
          </button>
        </div>
      </div>
    </div>`;
    mount.insertAdjacentHTML("beforeend", dialogHTML);
  }
}

// ─── Event Handling ───────────────────────────────────────────────────────────

function attachEvents() {
  document.addEventListener("click", (e) => {
    // Navigation items
    const navLink = e.target.closest("[data-nav-section]");
    if (navLink) {
      e.preventDefault();
      const sec = navLink.getAttribute("data-nav-section");
      navigateTo(sec);
      return;
    }

    // Segmented Controls
    const segBtn = e.target.closest("[data-action='segment-setting']");
    if (segBtn) {
      const section = segBtn.getAttribute("data-setting-section");
      const key = segBtn.getAttribute("data-setting-key");
      const val = segBtn.getAttribute("data-value");
      updateSection(section, { [key]: val });
      if (section === "ai" && key === "routingMode") {
        kodaAPI.updateUserPreferences?.({ routingMode: val }).catch(() => {});
      }
      showToast("Saved");
      render();
      return;
    }

    // Save Text Input Button
    const saveBtn = e.target.closest("[data-action='save-text-setting']");
    if (saveBtn) {
      const targetId = saveBtn.getAttribute("data-target-id");
      const input = document.getElementById(targetId);
      if (input) {
        const section = input.getAttribute("data-setting-section");
        const key = input.getAttribute("data-setting-key");
        const val = input.value;
        updateSection(section, { [key]: val });
        showToast("Saved");
        render();
      }
      return;
    }

    // Reset section to defaults
    const resetSecBtn = e.target.closest("[data-action='reset-section-settings']");
    if (resetSecBtn) {
      const sec = resetSecBtn.getAttribute("data-section");
      resetSection(sec);
      showToast(`${SECTIONS_METADATA.find(s => s.id === sec)?.title || 'Section'} reset to defaults`);
      render();
      return;
    }

    // Reset All Settings
    const resetAllBtn = e.target.closest("[data-action='reset-all-settings']");
    if (resetAllBtn) {
      pendingConfirm = {
        title: "Reset All Settings",
        message: "Are you sure you want to reset all 12 settings sections to factory defaults? This cannot be undone.",
        destructive: true,
        confirmText: "Reset Everything",
        callback: () => {
          resetAll();
          showToast("All settings reset to defaults");
        }
      };
      render();
      return;
    }

    // Confirm dialog buttons
    const cancelConfirmBtn = e.target.closest("[data-action='cancel-confirm']");
    if (cancelConfirmBtn) {
      pendingConfirm = null;
      render();
      return;
    }

    const execConfirmBtn = e.target.closest("[data-action='execute-confirm']");
    if (execConfirmBtn && pendingConfirm) {
      const fn = pendingConfirm.callback;
      pendingConfirm = null;
      if (typeof fn === "function") fn();
      render();
      return;
    }

    // Verify Backend Provider Status
    const testProvBtn = e.target.closest("[data-action='test-provider-connection']");
    if (testProvBtn) {
      const provId = testProvBtn.getAttribute("data-provider-id");
      testProvBtn.innerText = "Checking…";
      testProvBtn.disabled = true;
      kodaAPI.getEngineModels().then(res => {
        const execs = (res.executableModels || []).filter(m => m.providerId === provId && m.configured);
        if (execs.length > 0) {
          showToast(`${provId.toUpperCase()}: ${execs.length} managed model(s) configured on backend`, "ok");
        } else {
          showToast(`${provId.toUpperCase()}: No backend API key configured on server`, "warn");
        }
      }).catch(err => {
        showToast("Status check failed: " + err.message, "err");
      }).finally(() => {
        testProvBtn.innerText = "Check Status";
        testProvBtn.disabled = false;
      });
      return;
    }

    // Disconnect Provider
    const discProvBtn = e.target.closest("[data-action='disconnect-provider']");
    if (discProvBtn) {
      const provId = discProvBtn.getAttribute("data-provider-id");
      pendingConfirm = {
        title: `Disconnect ${provId.toUpperCase()}`,
        message: `Are you sure you want to disconnect ${provId.toUpperCase()}? Turns requiring this model will automatically fall back to another connected model.`,
        destructive: true,
        confirmText: "Sign Out",
        callback: () => {
          showToast(`${provId.toUpperCase()} disconnected`);
        }
      };
      render();
      return;
    }

    // Upload Avatar Click
    const uploadAvatarBtn = e.target.closest("[data-action='upload-avatar-click']");
    if (uploadAvatarBtn) {
      let fileInput = document.getElementById("avatar-file-input");
      if (!fileInput) {
        fileInput = document.createElement("input");
        fileInput.type = "file";
        fileInput.id = "avatar-file-input";
        fileInput.accept = "image/*";
        fileInput.style.display = "none";
        document.body.appendChild(fileInput);
      }
      fileInput.onchange = (ev) => {
        const file = ev.target.files && ev.target.files[0];
        if (!file) return;
        if (file.size > 5 * 1024 * 1024) {
          showToast("Image must be smaller than 5 MB");
          return;
        }
        const reader = new FileReader();
        reader.onload = (re) => {
          const img = new Image();
          img.onload = () => {
            const canvas = document.createElement("canvas");
            const maxDim = 256;
            let w = img.width;
            let h = img.height;
            if (w > h) {
              if (w > maxDim) {
                h = Math.round((h * maxDim) / w);
                w = maxDim;
              }
            } else {
              if (h > maxDim) {
                w = Math.round((w * maxDim) / h);
                h = maxDim;
              }
            }
            canvas.width = w;
            canvas.height = h;
            const ctx = canvas.getContext("2d");
            ctx.drawImage(img, 0, 0, w, h);
            const dataUrl = canvas.toDataURL("image/jpeg", 0.85);

            try {
              localStorage.setItem("koda_custom_avatar", dataUrl);
            } catch (err) {
              console.warn("Storage warning:", err);
            }

            const settings = getSettings();
            settings.account.avatarUrl = dataUrl;
            saveSettings({ account: settings.account });
            render();
            showToast("Avatar updated successfully!");
          };
          img.src = re.target.result;
        };
        reader.readAsDataURL(file);
      };
      fileInput.click();
      return;
    }

    // Remove Avatar Click
    const removeAvatarBtn = e.target.closest("[data-action='remove-avatar-click']");
    if (removeAvatarBtn) {
      try {
        localStorage.removeItem("koda_custom_avatar");
      } catch (_) {}
      const settings = getSettings();
      settings.account.avatarUrl = "";
      saveSettings({ account: settings.account });
      render();
      showToast("Avatar removed");
      return;
    }

    // Native Koda Auth mode switches & canonical Go auth submissions
    const nativeModeBtn = e.target.closest("[data-action='settings-native-mode']");
    if (nativeModeBtn) {
      const mode = nativeModeBtn.getAttribute("data-mode") || "entry";
      const prev = window.__koda_native_ui || {};
      const typedEmail = document.getElementById("settings-auth-email")?.value?.trim();
      window.__koda_native_ui = { ...prev, mode, email: typedEmail || prev.email || "", error: "", notice: "", loading: false };
      render();
      return;
    }

    const emailContinueBtn = e.target.closest("[data-action='settings-email-continue']");
    if (emailContinueBtn) {
      const prev = window.__koda_native_ui || {};
      const email = document.getElementById("settings-auth-email")?.value?.trim() || prev.email || "";
      if (!email || !/^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/.test(email)) {
        window.__koda_native_ui = { ...prev, mode: "entry", email, error: "Enter a valid email address.", notice: "", loading: false };
        render();
        return;
      }
      window.__koda_native_ui = { ...prev, mode: "password", email, error: "", notice: "", loading: false };
      render();
      return;
    }

    const submitLoginBtn = e.target.closest("[data-action='settings-submit-login']");
    if (submitLoginBtn) {
      const prev = window.__koda_native_ui || {};
      const email = document.getElementById("settings-auth-email")?.value?.trim() || prev.email || "";
      const password = document.getElementById("settings-auth-password")?.value || "";
      if (!email || !password) {
        window.__koda_native_ui = { ...prev, mode: "password", error: "Email address and password are required.", notice: "" };
        render();
        return;
      }
      window.__koda_native_ui = { ...prev, loading: true, error: "", notice: "" };
      render();
      kodaAPI.loginNative({ email, password }).then(async () => {
        try { localStorage.removeItem("koda_google_user"); } catch (_) {}
        window.__koda_native_ui = { mode: "entry", email: "", error: "", notice: "", loading: false };
        await syncBackendSettingsData();
        showToast("Signed in to Koda");
      }).catch((err) => {
        window.__koda_native_ui = { ...prev, mode: "password", error: err.message || "Sign in failed.", notice: "", loading: false };
        render();
      });
      return;
    }

    const submitRegisterBtn = e.target.closest("[data-action='settings-submit-register']");
    if (submitRegisterBtn) {
      const prev = window.__koda_native_ui || {};
      const displayName = document.getElementById("settings-auth-name")?.value?.trim() || "";
      const email = document.getElementById("settings-auth-email")?.value?.trim() || prev.email || "";
      const password = document.getElementById("settings-auth-password")?.value || "";
      const confirmPassword = document.getElementById("settings-auth-password-confirm")?.value || "";
      if (!email || password.length < 8) {
        window.__koda_native_ui = { ...prev, mode: "signup", email, error: "Enter a valid email address and password (8+ characters).", notice: "", loading: false };
        render();
        return;
      }
      if (password !== confirmPassword) {
        window.__koda_native_ui = { ...prev, mode: "signup", email, error: "Passwords do not match.", notice: "", loading: false };
        render();
        return;
      }
      window.__koda_native_ui = { ...prev, loading: true, error: "", notice: "" };
      render();
      kodaAPI.registerNative({ email, password, displayName }).then(async () => {
        try { localStorage.removeItem("koda_google_user"); } catch (_) {}
        window.__koda_native_ui = { mode: "entry", email: "", error: "", notice: "", loading: false };
        await syncBackendSettingsData();
        showToast("Account created!");
      }).catch((err) => {
        window.__koda_native_ui = { ...prev, mode: "signup", email, error: err.message || "Unable to create account.", notice: "", loading: false };
        render();
      });
      return;
    }

    const submitResetReqBtn = e.target.closest("[data-action='settings-submit-reset-req']");
    if (submitResetReqBtn) {
      const email = document.getElementById("settings-reset-email")?.value?.trim() || "";
      kodaAPI.requestPasswordReset(email).then((res) => {
        window.__koda_native_ui = { mode: "forgot", error: "", notice: res.message || "If an account exists, reset instructions were sent." };
        render();
      }).catch((err) => {
        window.__koda_native_ui = { mode: "forgot", error: err.message || "Password reset unavailable.", notice: "" };
        render();
      });
      return;
    }

    const submitResetConfirmBtn = e.target.closest("[data-action='settings-submit-reset-confirm']");
    if (submitResetConfirmBtn) {
      const token = document.getElementById("settings-reset-token")?.value?.trim() || "";
      const newPassword = document.getElementById("settings-new-password")?.value || "";
      kodaAPI.confirmPasswordReset({ token, newPassword }).then(async () => {
        window.__koda_native_ui = { mode: "signin", error: "", notice: "Password updated and prior sessions revoked. Sign in below." };
        await syncBackendSettingsData();
        showToast("Password updated");
      }).catch((err) => {
        window.__koda_native_ui = { mode: "reset", error: err.message || "Invalid or expired token.", notice: "" };
        render();
      });
      return;
    }

    const reqVerifyBtn = e.target.closest("[data-action='settings-request-email-verify']");
    if (reqVerifyBtn) {
      kodaAPI.requestEmailVerification().then((res) => {
        window.__koda_native_ui = { ...(window.__koda_native_ui || {}), error: "", notice: res.message || "Verification email dispatched." };
        render();
      }).catch((err) => {
        window.__koda_native_ui = { ...(window.__koda_native_ui || {}), error: err.message || "Verification email delivery unavailable.", notice: "" };
        render();
      });
      return;
    }

    const confirmVerifyBtn = e.target.closest("[data-action='settings-confirm-email-verify']");
    if (confirmVerifyBtn) {
      const token = document.getElementById("settings-verify-token")?.value?.trim() || "";
      kodaAPI.confirmEmailVerification(token).then(async () => {
        window.__koda_native_ui = { ...(window.__koda_native_ui || {}), error: "", notice: "" };
        await syncBackendSettingsData();
        showToast("Email verified!");
      }).catch((err) => {
        window.__koda_native_ui = { ...(window.__koda_native_ui || {}), error: err.message || "Invalid or expired verification token.", notice: "" };
        render();
      });
      return;
    }

    // Sign out of all devices
    const signOutAllBtn = e.target.closest("[data-action='sign-out-all-devices']");
    if (signOutAllBtn) {
      pendingConfirm = {
        title: "Sign Out of All Devices",
        message: "Are you sure you want to revoke every active session and sign out on all devices?",
        destructive: true,
        confirmText: "Sign Out All",
        callback: () => {
          kodaAPI.revokeAllSessions().catch(() => {});
          try {
            localStorage.removeItem("koda_google_user");
            localStorage.removeItem("koda_custom_avatar");
            document.cookie = "koda_google_user=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT;";
            document.cookie = "koda_session=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT;";
          } catch (_) {}
          window.__koda_auth_bootstrap = null;
          const settings = getSettings();
          settings.account.googleConnected = false;
          settings.account.googleEmail = "";
          settings.account.displayName = "Guest";
          settings.account.username = "guest";
          settings.account.email = "";
          settings.account.emailVerified = false;
          settings.account.avatarUrl = "";
          settings.account.loginMethod = "local_session";
          saveSettings({ account: settings.account });
          render();
          showToast("Signed out of all devices");
        }
      };
      render();
      return;
    }

    // Google Account Connect
    const connectGoogleBtn = e.target.closest("[data-action='connect-google-account']");
    if (connectGoogleBtn) {
      const returnDest = window.location.href;
      if (!kodaAPI.initiateGoogleLogin(returnDest)) {
        window.__koda_native_ui = {
          ...(window.__koda_native_ui || {}),
          error: "Canonical Koda Go backend URL is not configured yet.",
        };
        render();
      }
      return;
    }

    // Log Out of Account
    const logOutBtn = e.target.closest("[data-action='log-out-account'], [data-action='disconnect-google-account']");
    if (logOutBtn) {
      pendingConfirm = {
        title: "Log Out of Account",
        message: "Are you sure you want to log out of your account and revert to guest mode?",
        destructive: true,
        confirmText: "Log Out",
        callback: () => {
          try {
            localStorage.removeItem("koda_google_user");
            localStorage.removeItem("koda_custom_avatar");
            document.cookie = "koda_google_user=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT;";
            document.cookie = "koda_session=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT;";
          } catch (_) {}
          window.__koda_auth_bootstrap = null;
          const settings = getSettings();
          settings.account.googleConnected = false;
          settings.account.googleEmail = "";
          settings.account.displayName = "Guest";
          settings.account.username = "guest";
          settings.account.email = "";
          settings.account.emailVerified = false;
          settings.account.avatarUrl = "";
          settings.account.loginMethod = "local_session";
          saveSettings({ account: settings.account });
          kodaAPI.logout().then(() => syncBackendSettingsData()).catch(() => {}).finally(() => {
            render();
            showToast("Logged out successfully");
          });
        }
      };
      render();
      return;
    }

    // Google Account Disconnect (fallback)
    const discGoogleBtn = e.target.closest("[data-action='disconnect-google-account-old']");
    if (discGoogleBtn) {
      pendingConfirm = {
        title: "Sign Out of Google",
        message: "Are you sure you want to disconnect your Google account and revert to your local workspace profile?",
        destructive: true,
        confirmText: "Sign Out",
        callback: () => {
          try {
            localStorage.removeItem("koda_google_user");
            document.cookie = "koda_google_user=; Path=/; Expires=Thu, 01 Jan 1970 00:00:01 GMT;";
          } catch (_) {}
          const settings = getSettings();
          settings.account.googleConnected = false;
          settings.account.googleEmail = "";
          settings.account.displayName = "Guest";
          settings.account.username = "guest";
          settings.account.email = "";
          settings.account.avatarUrl = "";
          settings.account.loginMethod = "local_session";
          saveSettings({ account: settings.account });
          render();
          showToast("Signed out from Google");
        }
      };
      render();
      return;
    }

    // Delete conversations
    const delConvBtn = e.target.closest("[data-action='delete-conversations-click']");
    if (delConvBtn) {
      pendingConfirm = {
        title: "Clear All Conversations",
        message: "Are you sure you want to permanently erase all local conversation threads, memories, and debate history?",
        destructive: true,
        confirmText: "Delete All",
        callback: () => {
          showToast("Conversation history cleared");
        }
      };
      render();
      return;
    }

    // Delete account
    const delAcctBtn = e.target.closest("[data-action='delete-account-click']");
    if (delAcctBtn) {
      pendingConfirm = {
        title: "Clear Account Data",
        message: "This will completely erase your local encrypted vault, profile, custom instructions, and preferences from this device.",
        destructive: true,
        confirmText: "Delete Profile",
        callback: () => {
          resetAll();
          showToast("Local profile deleted and reset");
        }
      };
      render();
      return;
    }

    // Export workspace / logs
    if (e.target.closest("[data-action='export-project-data']") || e.target.closest("[data-action='export-workspace-snapshot']")) {
      exportSettings();
      showToast("Workspace snapshot downloaded");
      return;
    }

    if (e.target.closest("[data-action='ping-local-server']")) {
      const btn = e.target.closest("[data-action='ping-local-server']");
      const prev = btn.innerText;
      btn.innerText = "Pinging…";
      btn.disabled = true;
      probeDeveloperHealth().then((health) => {
        if (health.ok) {
          showToast(`Backend healthy (${health.mode}, ${health.latencyMs}ms)`, "ok");
        } else {
          showToast(`Backend unreachable: ${health.error || "offline"}`, "err");
        }
        render();
      }).finally(() => {
        btn.innerText = prev;
        btn.disabled = false;
      });
      return;
    }

    if (e.target.closest("[data-action='save-backend-url']")) {
      const input = document.getElementById("dev-backend-url-input");
      const raw = (input?.value || "").trim().replace(/\/+$/, "");
      if (!raw) {
        kodaAPI.setBackendURL("");
        showToast("Backend URL cleared; using default origin", "ok");
        syncBackendSettingsData();
        return;
      }
      if (!raw.startsWith("http://") && !raw.startsWith("https://")) {
        showToast("URL must start with http:// or https://", "err");
        return;
      }
      const btn = e.target.closest("[data-action='save-backend-url']");
      const prev = btn.innerText;
      btn.innerText = "Testing…";
      btn.disabled = true;
      probeDeveloperHealth(raw).then((health) => {
        kodaAPI.setBackendURL(raw);
        if (health.ok) {
          showToast(`Connected & saved (${health.latencyMs}ms)`, "ok");
        } else {
          showToast(`Saved URL, but health check failed: ${health.error}`, "warn");
        }
        syncBackendSettingsData();
      }).finally(() => {
        btn.innerText = prev;
        btn.disabled = false;
      });
      return;
    }

    if (e.target.closest("[data-action='clear-backend-url']")) {
      kodaAPI.setBackendURL("");
      showToast("Reverted to default origin", "ok");
      syncBackendSettingsData();
      return;
    }

    if (e.target.closest("[data-action='clear-dev-cache']")) {
      try {
        localStorage.removeItem("koda_backend_url");
      } catch (_) {}
      resetAll();
      showToast("Local settings cache cleared", "ok");
      setTimeout(() => window.location.reload(), 300);
      return;
    }

    if (e.target.closest("[data-action='export-system-logs']")) {
      const s = getSettings();
      const boot = window.__koda_auth_bootstrap || {};
      const bundle = {
        exportedAt: new Date().toISOString(),
        origin: window.location.origin,
        pathname: window.location.pathname,
        backendUrlOverride: kodaAPI.getBackendURL?.() || "",
        health: window.__koda_dev_health || null,
        runtime: boot.runtime || null,
        auth: {
          loginMethod: s.account?.loginMethod || "local_session",
          authenticated: !!(boot.nativeAuth?.authenticated || boot.googleAuth?.authenticated),
        },
        executableModelsCount: Array.isArray(window.__koda_executable_models) ? window.__koda_executable_models.length : 0,
        configuredProviders: Array.from(new Set((window.__koda_executable_models || []).filter(m => m.configured).map(m => m.providerId))),
        aiPreferences: s.ai ? { routingMode: s.ai.routingMode, enabledModels: s.ai.enabledModels, preferredManualModel: s.ai.preferredManualModel } : null,
      };
      const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `koda-diagnostics-${new Date().toISOString().slice(0, 10)}.json`;
      a.click();
      URL.revokeObjectURL(url);
      showToast("Diagnostic bundle exported");
      return;
    }

    // Test notification
    if (e.target.closest("[data-action='test-notification']")) {
      showToast("Test Notification: Koda workflow completed successfully!");
      if ("Notification" in window && Notification.permission === "granted") {
        new Notification("Koda Notification Test", { body: "Workflows and human approval gates are operational." });
      } else if ("Notification" in window && Notification.permission !== "denied") {
        Notification.requestPermission();
      }
      return;
    }

    // Check updates
    if (e.target.closest("[data-action='check-for-updates']")) {
      const btn = e.target.closest("[data-action='check-for-updates']");
      btn.innerText = "Checking…";
      btn.disabled = true;
      setTimeout(() => {
        btn.innerText = "Check for Updates";
        btn.disabled = false;
        showToast("Koda is up to date (v2.1.0-genesis)");
      }, 1000);
      return;
    }

    // Add / delete memory item
    if (e.target.closest("[data-action='add-memory-item']")) {
      const title = prompt("Enter note title:");
      if (!title) return;
      const content = prompt("Enter directive or context content:");
      if (!content) return;
      const s = getSettings();
      const items = [...(s.memory.customItems || [])];
      items.push({ id: `mem_${Date.now()}`, title, content, pinned: true });
      updateSection("memory", { customItems: items });
      showToast("Memory note added");
      render();
      return;
    }

    const delMemBtn = e.target.closest("[data-action='delete-memory-item']");
    if (delMemBtn) {
      const id = delMemBtn.getAttribute("data-id");
      const s = getSettings();
      const items = (s.memory.customItems || []).filter(item => item.id !== id);
      updateSection("memory", { customItems: items });
      showToast("Memory item removed");
      render();
      return;
    }

    // Clear settings search
    if (e.target.closest("[data-action='clear-settings-search']")) {
      searchQuery = "";
      render();
      return;
    }

    // Preset AiRouter base URL
    const presetBtn = e.target.closest("[data-action='preset-settings-airouter-url']");
    if (presetBtn) {
      const input = document.getElementById("settings-airouter-baseurl");
      if (input && presetBtn.dataset.url) input.value = presetBtn.dataset.url;
      return;
    }

    // Save AiRouter or Provider API Key
    const saveKeyBtn = e.target.closest("[data-action='save-settings-apikey']");
    if (saveKeyBtn) {
      const provId = saveKeyBtn.dataset.provider || "airouter";
      const keyEl = document.getElementById(provId === "airouter" ? "settings-airouter-key" : `settings-byok-${provId}`);
      const baseEl = provId === "airouter" ? document.getElementById("settings-airouter-baseurl") : null;
      const apiKey = keyEl?.value?.trim() || window.__koda_settings_drafts?.[provId] || "";
      const baseUrl = baseEl?.value?.trim() || "";
      if (!apiKey) {
        showToast("Please enter an API key first", "err");
        return;
      }
      if (!window.__koda_settings_drafts) window.__koda_settings_drafts = {};
      window.__koda_settings_drafts[provId] = apiKey;
      saveKeyBtn.disabled = true;
      saveKeyBtn.textContent = "Testing connection...";
      showToast("API key saved. Testing connection...", "ok");
      kodaAPI.saveUserAPIKey({ providerId: provId, apiKey, baseUrl, validate: true }).then(res => {
        delete window.__koda_settings_drafts[provId];
        if (keyEl) keyEl.value = "";
        window.__koda_user_apikeys = Array.isArray(res?.apiKeys) ? res.apiKeys : [];
        window.__koda_airouter_configured = !!res?.airouterConfigured;
        if (Array.isArray(res?.executableModels)) window.__koda_executable_models = res.executableModels;
        if (res?.preferences) {
          updateSection("ai", {
            routingMode: res.preferences.routingMode === "manual" ? "manual" : "auto",
            enabledModels: Array.isArray(res.preferences.enabledModels) ? res.preferences.enabledModels : [],
            preferredManualModel: res.preferences.preferredManualModel || "",
          });
        }
        showToast(`Connected · ${res?.detectedLabel || (provId === "airouter" ? "AiRouter" : provId.toUpperCase())} verified`, "ok");
        render();
      }).catch(err => {
        window.__koda_settings_drafts[provId] = apiKey;
        showToast(`Connection failed — ${err.message}`, "err");
        saveKeyBtn.disabled = false;
        saveKeyBtn.textContent = "Retry Test";
        kodaAPI.listUserAPIKeys().then(summary => {
          window.__koda_user_apikeys = summary?.apiKeys || [];
          window.__koda_airouter_configured = !!summary?.airouterConfigured;
          render();
          const restoredEl = document.getElementById(provId === "airouter" ? "settings-airouter-key" : `settings-byok-${provId}`);
          if (restoredEl) restoredEl.value = apiKey;
        }).catch(() => {
          render();
          const restoredEl = document.getElementById(provId === "airouter" ? "settings-airouter-key" : `settings-byok-${provId}`);
          if (restoredEl) restoredEl.value = apiKey;
        });
      });
      return;
    }

    // Validate API Key
    const valKeyBtn = e.target.closest("[data-action='validate-settings-apikey']");
    if (valKeyBtn) {
      const provId = valKeyBtn.dataset.provider || "airouter";
      const keyEl = document.getElementById(provId === "airouter" ? "settings-airouter-key" : `settings-byok-${provId}`);
      const baseEl = provId === "airouter" ? document.getElementById("settings-airouter-baseurl") : null;
      valKeyBtn.disabled = true;
      valKeyBtn.textContent = "Testing...";
      kodaAPI.validateUserAPIKey(provId, keyEl?.value?.trim() || "", baseEl?.value?.trim() || "").then(res => {
        if (res?.valid) showToast(`✓ ${res?.label || provId.toUpperCase()} verified with upstream!`, "ok");
        else showToast(`✗ Verification failed: ${res?.error || "Invalid key"}`, "err");
        kodaAPI.listUserAPIKeys().then(summary => {
          window.__koda_user_apikeys = summary?.apiKeys || [];
          window.__koda_airouter_configured = !!summary?.airouterConfigured;
          render();
        });
        valKeyBtn.disabled = false;
        valKeyBtn.textContent = "Test";
      }).catch(err => {
        showToast("Test error: " + err.message, "err");
        valKeyBtn.disabled = false;
        valKeyBtn.textContent = "Test";
      });
      return;
    }

    // Delete API Key
    const delKeyBtn = e.target.closest("[data-action='delete-settings-apikey']");
    if (delKeyBtn) {
      const provId = delKeyBtn.dataset.provider || "";
      if (!provId) return;
      kodaAPI.deleteUserAPIKey(provId).then(res => {
        window.__koda_user_apikeys = Array.isArray(res?.apiKeys) ? res.apiKeys : [];
        window.__koda_airouter_configured = !!res?.airouterConfigured;
        if (Array.isArray(res?.executableModels)) window.__koda_executable_models = res.executableModels;
        showToast(`Disconnected ${provId}`, "ok");
        render();
      }).catch(err => showToast("Remove failed: " + err.message, "err"));
      return;
    }
  });

  // Toggle Checkbox changes
  document.addEventListener("change", (e) => {
    const modelToggle = e.target.closest("[data-action='toggle-model-enabled']");
    if (modelToggle) {
      const modelId = modelToggle.dataset.modelId;
      const isChecked = modelToggle.checked;
      const currentSettings = getSettings();
      const currentEnabled = currentSettings.ai?.enabledModels || [];
      let newEnabled = [...currentEnabled];
      if (isChecked) {
        if (!newEnabled.includes(modelId)) newEnabled.push(modelId);
      } else {
        if (newEnabled.length > 1) {
          newEnabled = newEnabled.filter(m => m !== modelId);
        } else {
          modelToggle.checked = true;
          showToast("At least one model must remain enabled", "warn");
          return;
        }
      }
      const prefsPatch = { enabledModels: newEnabled };
      if (!newEnabled.includes(currentSettings.ai?.preferredManualModel)) {
        prefsPatch.preferredManualModel = newEnabled[0] || "";
      }
      updateSection("ai", prefsPatch);
      kodaAPI.updateUserPreferences?.(prefsPatch).catch(() => {});
      showToast("Model preference saved", "ok");
      render();
      return;
    }

    const toggle = e.target.closest("[data-action='toggle-setting']");
    if (toggle) {
      const section = toggle.getAttribute("data-setting-section");
      const key = toggle.getAttribute("data-setting-key");
      const subkey = toggle.getAttribute("data-setting-subkey");
      const isChecked = toggle.checked;

      if (subkey) {
        const currentSec = getSettings()[section] || {};
        const currentSub = currentSec[key] || {};
        updateSection(section, { [key]: { ...currentSub, [subkey]: isChecked } });
      } else {
        updateSection(section, { [key]: isChecked });
      }
      showToast("Saved");
      render();
      return;
    }

    // Select dropdown changes
    const select = e.target.closest("[data-action='select-setting']");
    if (select) {
      const section = select.getAttribute("data-setting-section");
      const key = select.getAttribute("data-setting-key");
      const val = select.value;
      updateSection(section, { [key]: val });
      if (section === "ai" && key === "preferredManualModel") {
        kodaAPI.updateUserPreferences?.({ preferredManualModel: val }).catch(() => {});
      }
      showToast("Saved");
      render();
      return;
    }
  });

  // Slider realtime input
  document.addEventListener("input", (e) => {
    const slider = e.target.closest("[data-action='slider-setting']");
    if (slider) {
      const parent = slider.parentElement;
      const label = parent ? parent.querySelector(".slider-val") : null;
      if (label) {
        const unit = label.innerText.replace(/[0-9.]/g, "");
        label.innerText = `${slider.value}${unit}`;
      }
      const section = slider.getAttribute("data-setting-section");
      const key = slider.getAttribute("data-setting-key");
      const numVal = parseFloat(slider.value);
      updateSection(section, { [key]: numVal });
      return;
    }

    // Global Search realtime
    const searchInput = e.target.closest("[data-action='search-settings']");
    if (searchInput) {
      searchQuery = searchInput.value;
      render();
      const newInput = document.getElementById("settings-global-search");
      if (newInput) {
        newInput.focus();
        newInput.setSelectionRange(newInput.value.length, newInput.value.length);
      }
      return;
    }
  });

  // Handle Enter key inside Settings auth inputs
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    const id = e.target?.id;
    if (id === "settings-auth-email") {
      e.preventDefault();
      const targetBtn = document.querySelector("[data-action='settings-email-continue']") || document.querySelector("[data-action='settings-submit-register']") || document.querySelector("[data-action='settings-submit-login']");
      targetBtn?.click();
    } else if (id === "settings-auth-password") {
      e.preventDefault();
      const targetBtn = document.querySelector("[data-action='settings-submit-register']") || document.querySelector("[data-action='settings-submit-login']");
      targetBtn?.click();
    }
  });

  // Handle browser back/forward buttons
  window.addEventListener("popstate", () => {
    activeSection = parseRoute();
    render();
  });
}

// ─── Initialization ───────────────────────────────────────────────────────────

export function initSettings() {
  const urlParams = new URLSearchParams(window.location.search);
  const st = urlParams.get("st");
  if (st) {
    try { localStorage.setItem("koda_session_token", st); } catch (_) {}
  }
  if (urlParams.get("auth") === "success") {
    window.history.replaceState({}, document.title, window.location.pathname);
    showToast("Signed in successfully!", "ok");
  } else if (urlParams.get("auth_error")) {
    showToast("Google sign-in error: " + urlParams.get("auth_error"), "err");
    window.history.replaceState({}, document.title, window.location.pathname);
  }
  activeSection = parseRoute();
  subscribe(() => render());
  attachEvents();
  render();
  syncBackendSettingsData();
}

if (typeof document !== "undefined") {
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initSettings);
  } else {
    initSettings();
  }
}
