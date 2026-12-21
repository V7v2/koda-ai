import { kodaAPI } from "/app/api.js";

const root = document.getElementById("koda-login-root");
const GOOGLE_SVG = `<svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>`;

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

function render(opts = {}) {
  if (!root) return;
  const errMsg = opts.error || new URLSearchParams(window.location.search).get("error") || "";
  const returnTo = getSafeReturnTo();
  const loginHref = `/auth/google/login?return_to=${encodeURIComponent(returnTo)}`;

  root.innerHTML = `
    <div style="display:flex;flex-direction:column;gap:18px;">
      <div>
        <h2 style="font-size:22px;font-weight:700;margin:0 0 6px;color:var(--auth-text,#fff);">Sign in to Koda</h2>
        <p style="font-size:13.5px;color:var(--auth-muted,#9ca3af);margin:0;line-height:1.5;">
          Sign in with your Google account to access Koda Chat, connect your AiRouter API key, and run task-based multi-model routing.
        </p>
      </div>
      ${errMsg ? `
        <div style="padding:10px 12px;border-radius:8px;background:rgba(239,68,68,0.12);border:1px solid rgba(239,68,68,0.35);color:#fca5a5;font-size:12.5px;">
          Sign-in error: ${esc(errMsg)}
        </div>
      ` : ""}
      <a href="${esc(loginHref)}" class="auth-btn-secondary" style="display:flex;align-items:center;justify-content:center;gap:10px;padding:12px 16px;text-decoration:none;font-weight:600;font-size:14px;border-radius:10px;">
        ${GOOGLE_SVG}
        <span>Continue with Google</span>
      </a>
      <div style="display:flex;align-items:center;gap:12px;margin:2px 0;">
        <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
        <span style="font-size:11px;color:var(--auth-muted,#9ca3af);font-family:var(--font-mono);">OR</span>
        <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
      </div>
      <button type="button" id="login-judge-btn" style="width:100%;box-sizing:border-box;padding:11px 16px;border-radius:10px;border:1px solid rgba(255,255,255,0.22);background:rgba(255,255,255,0.06);color:#ffffff;font-size:13.5px;font-weight:600;cursor:pointer;display:flex;align-items:center;justify-content:center;gap:8px;">
        <span>⚡ Enter with Judge Evaluation Pass</span>
      </button>
    </div>
  `;

  const judgeBtn = document.getElementById("login-judge-btn");
  if (judgeBtn) {
    judgeBtn.addEventListener("click", async () => {
      judgeBtn.disabled = true;
      judgeBtn.textContent = "Authenticating Judge Pass...";
      try {
        const res = await fetch("/api/auth?action=judge-login", { method: "POST", credentials: "include" });
        if (res.ok) {
          const data = await res.json();
          if (data && data.sessionToken) {
            try { localStorage.setItem("koda_session_token", data.sessionToken); } catch (_) {}
            try { localStorage.setItem("koda_google_user", JSON.stringify(data.user)); } catch (_) {}
          }
          window.location.replace(getSafeReturnTo());
        } else {
          render({ error: "Judge login could not be completed" });
        }
      } catch (e) {
        render({ error: e.message || "Network error" });
      }
    });
  }
}

async function init() {
  render();
  try {
    const resp = await fetch("/api/v1/auth/status", { credentials: "include" });
    if (resp.ok) {
      const data = await resp.json();
      if (data && data.authenticated) {
        window.location.replace(getSafeReturnTo());
        return;
      }
    }
  } catch (_) {}
  try {
    const boot = await kodaAPI.bootstrap();
    if (boot?.googleAuth?.authenticated) {
      window.location.replace(getSafeReturnTo());
    }
  } catch (_) {}
}

init();
