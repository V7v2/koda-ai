import { kodaAPI } from "/app/api.js";

const root = document.getElementById("koda-login-root");
const GOOGLE_SVG = `<svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>`;

let state = {
  mode: "login", // "login" | "register"
  googleConfigured: false,
  loading: false,
  error: "",
  info: ""
};

function esc(value) {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function getSafeReturnTo() {
  const params = new URLSearchParams(window.location.search);
  const raw = (params.get("return_to") || "").trim();
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "/app";
  try {
    const parsed = new URL(raw, window.location.origin);
    if (parsed.origin !== window.location.origin) return "/app";
    if (parsed.pathname === "/login" || parsed.pathname === "/login.html" || parsed.pathname === "/signup") return "/app";
    return (parsed.pathname + parsed.search + parsed.hash) || "/app";
  } catch {
    return "/app";
  }
}

function render() {
  if (!root) return;
  const isRegister = state.mode === "register";
  const urlErr = new URLSearchParams(window.location.search).get("error") || new URLSearchParams(window.location.search).get("auth_error") || "";
  const errMsg = state.error || (urlErr === "google_oauth_not_configured" ? "Google sign-in is not configured on this server. Please use email and password below." : urlErr);
  const returnTo = getSafeReturnTo();
  const loginHref = `/auth/google/login?return_to=${encodeURIComponent(returnTo)}`;

  root.innerHTML = `
    <div style="display:flex;flex-direction:column;gap:16px;">
      <div>
        <h2 style="font-size:22px;font-weight:700;margin:0 0 6px;color:var(--auth-text,#fff);">
          ${isRegister ? "Create your Koda account" : "Sign in to Koda"}
        </h2>
        <p style="font-size:13.5px;color:var(--auth-muted,#9ca3af);margin:0;line-height:1.5;">
          ${isRegister
            ? "Create an account to access your multi-provider AI workspace and persistent projects."
            : "Sign in with your email and password to access Koda Chat, Koda Council, and your projects."}
        </p>
      </div>

      <div style="display:flex;gap:8px;padding:4px;border-radius:10px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.08);">
        <button type="button" id="tab-login" style="flex:1;padding:8px 12px;border-radius:7px;border:none;cursor:pointer;font-size:13px;font-weight:600;background:${!isRegister ? "rgba(255,255,255,0.16)" : "transparent"};color:${!isRegister ? "#fff" : "#9ca3af"};">
          Sign in
        </button>
        <button type="button" id="tab-register" style="flex:1;padding:8px 12px;border-radius:7px;border:none;cursor:pointer;font-size:13px;font-weight:600;background:${isRegister ? "rgba(255,255,255,0.16)" : "transparent"};color:${isRegister ? "#fff" : "#9ca3af"};">
          Create account
        </button>
      </div>

      ${errMsg ? `
        <div role="alert" style="padding:10px 12px;border-radius:8px;background:rgba(239,68,68,0.12);border:1px solid rgba(239,68,68,0.35);color:#fca5a5;font-size:12.5px;">
          ${esc(errMsg)}
        </div>
      ` : ""}

      <form id="koda-native-auth-form" style="display:flex;flex-direction:column;gap:12px;">
        <label style="display:flex;flex-direction:column;gap:6px;font-size:12.5px;color:#d1d5db;">
          <span>Email</span>
          <input id="auth-email" name="email" type="email" required autocomplete="email" placeholder="you@example.com"
            style="width:100%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid rgba(255,255,255,0.16);background:rgba(0,0,0,0.35);color:#fff;font-size:14px;outline:none;" />
        </label>
        <label style="display:flex;flex-direction:column;gap:6px;font-size:12.5px;color:#d1d5db;">
          <span>Password</span>
          <input id="auth-password" name="password" type="password" required minlength="${isRegister ? "8" : "1"}" autocomplete="${isRegister ? "new-password" : "current-password"}" placeholder="${isRegister ? "Minimum 8 characters" : "Enter your password"}"
            style="width:100%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid rgba(255,255,255,0.16);background:rgba(0,0,0,0.35);color:#fff;font-size:14px;outline:none;" />
        </label>
        <button type="submit" id="auth-submit-btn" ${state.loading ? "disabled" : ""}
          style="width:100%;box-sizing:border-box;padding:11px 16px;border-radius:10px;border:none;background:#fff;color:#0a0a0a;font-size:14px;font-weight:700;cursor:${state.loading ? "not-allowed" : "pointer"};opacity:${state.loading ? "0.7" : "1"};margin-top:4px;">
          ${state.loading ? (isRegister ? "Creating account..." : "Signing in...") : (isRegister ? "Create account" : "Sign in")}
        </button>
      </form>

      <div style="display:flex;align-items:center;gap:12px;margin:2px 0;">
        <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
        <span style="font-size:11px;color:var(--auth-muted,#9ca3af);font-family:var(--font-mono);">OR</span>
        <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
      </div>

      ${state.googleConfigured ? `
        <a href="${esc(loginHref)}" class="auth-btn-secondary" style="display:flex;align-items:center;justify-content:center;gap:10px;padding:12px 16px;text-decoration:none;font-weight:600;font-size:14px;border-radius:10px;">
          ${GOOGLE_SVG}
          <span>Continue with Google</span>
        </a>
      ` : `
        <button type="button" disabled aria-disabled="true" title="Google OAuth is not configured on this server"
          style="width:100%;box-sizing:border-box;display:flex;align-items:center;justify-content:center;gap:10px;padding:11px 16px;border-radius:10px;border:1px solid rgba(255,255,255,0.12);background:rgba(255,255,255,0.03);color:#6b7280;font-size:13.5px;font-weight:600;cursor:not-allowed;">
          ${GOOGLE_SVG}
          <span>Google sign-in unavailable</span>
        </button>
        <p style="font-size:11.5px;color:#6b7280;margin:-8px 0 0;text-align:center;">
          Google OAuth is not configured on this server. Use email and password above.
        </p>
      `}
    </div>
  `;

  document.getElementById("tab-login")?.addEventListener("click", () => {
    state.mode = "login";
    state.error = "";
    render();
  });
  document.getElementById("tab-register")?.addEventListener("click", () => {
    state.mode = "register";
    state.error = "";
    render();
  });

  const form = document.getElementById("koda-native-auth-form");
  form?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const email = (document.getElementById("auth-email")?.value || "").trim();
    const password = document.getElementById("auth-password")?.value || "";
    if (!email || !password) {
      state.error = "Please enter both email and password.";
      render();
      return;
    }
    state.loading = true;
    state.error = "";
    render();

    const endpoint = state.mode === "register" ? "/api/v1/auth/register" : "/api/v1/auth/login";
    try {
      const resp = await fetch(endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ email, password })
      });
      let data = null;
      try { data = await resp.json(); } catch (_) {}

      if (resp.ok && data && data.authenticated) {
        if (data.sessionToken) {
          try { localStorage.setItem("koda_session_token", data.sessionToken); } catch (_) {}
        }
        if (data.user) {
          try { localStorage.setItem("koda_google_user", JSON.stringify(data.user)); } catch (_) {}
        }
        window.location.replace(getSafeReturnTo());
        return;
      }

      const msg = (data && (data.error || data.message)) ||
        (resp.status === 401 ? "Invalid email or password." :
         resp.status === 400 ? (state.mode === "register" ? "Account already exists or invalid details." : "Invalid request.") :
         `Sign-in failed (HTTP ${resp.status}).`);
      state.loading = false;
      state.error = msg;
      render();
    } catch (err) {
      state.loading = false;
      state.error = err?.message || "Network error. Please try again.";
      render();
    }
  });
}

async function init() {
  render();
  const hasReturnTo = new URLSearchParams(window.location.search).has("return_to");
  try {
    const resp = await fetch("/api/v1/auth/status", { credentials: "include" });
    if (resp.ok) {
      const data = await resp.json();
      if (data && data.authenticated && !hasReturnTo) {
        window.location.replace(getSafeReturnTo());
        return;
      }
      if (data && typeof data.configured === "boolean") {
        state.googleConfigured = data.configured;
        render();
      }
    }
  } catch (_) {}
  if (hasReturnTo) return;
  try {
    const boot = await kodaAPI.bootstrap();
    if (boot?.googleAuth?.authenticated) {
      window.location.replace(getSafeReturnTo());
    }
  } catch (_) {}
}

init();
