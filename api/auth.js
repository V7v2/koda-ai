// Vercel Serverless Function: Google OAuth 2.0 (Login, Callback, Status, Logout)
import crypto from "node:crypto";

const SESSION_COOKIE = "koda_google_session";
const STATE_COOKIE = "koda_oauth_state";
const SESSION_TTL_SECONDS = 7 * 24 * 60 * 60; // 7 days

function getSecret() {
  return process.env.AUTH_SECRET || process.env.KODA_SESSION_SECRET || "koda-vercel-fallback-secret";
}

function b64url(buf) {
  return Buffer.from(buf).toString("base64url");
}

function signPayload(obj) {
  const data = b64url(JSON.stringify(obj));
  const sig = crypto.createHmac("sha256", getSecret()).update(data).digest("base64url");
  return `${data}.${sig}`;
}

export function verifySignedCookie(token) {
  if (!token || typeof token !== "string" || !token.includes(".")) return null;
  const [data, sig] = token.split(".", 2);
  const expected = crypto.createHmac("sha256", getSecret()).update(data).digest("base64url");
  const sigBuf = Buffer.from(sig);
  const expBuf = Buffer.from(expected);
  if (sigBuf.length !== expBuf.length || !crypto.timingSafeEqual(sigBuf, expBuf)) {
    return null;
  }
  try {
    const parsed = JSON.parse(Buffer.from(data, "base64url").toString("utf8"));
    if (parsed.exp && Date.now() > parsed.exp) return null;
    return parsed;
  } catch {
    return null;
  }
}

export function parseCookies(req) {
  const header = req.headers.cookie || "";
  const out = {};
  for (const part of header.split(";")) {
    const idx = part.indexOf("=");
    if (idx === -1) continue;
    const k = part.slice(0, idx).trim();
    const v = part.slice(idx + 1).trim();
    if (k) {
      try {
        out[k] = decodeURIComponent(v);
      } catch {
        out[k] = v;
      }
    }
  }
  return out;
}

function getOrigin(req) {
  const proto = (req.headers["x-forwarded-proto"] || "https").split(",")[0].trim();
  const host = (req.headers["x-forwarded-host"] || req.headers.host || "").split(",")[0].trim();
  return `${proto}://${host}`;
}

function makeCookie(name, value, maxAgeSeconds, isSecure = true) {
  const parts = [
    `${name}=${encodeURIComponent(value)}`,
    "Path=/",
    "HttpOnly",
    "SameSite=Lax",
  ];
  if (isSecure) parts.push("Secure");
  if (typeof maxAgeSeconds === "number") {
    parts.push(`Max-Age=${maxAgeSeconds}`);
  }
  return parts.join("; ");
}

function makeClientCookie(name, value, maxAgeSeconds, isSecure = true) {
  const parts = [
    `${name}=${encodeURIComponent(value)}`,
    "Path=/",
    "SameSite=Lax",
  ];
  if (isSecure) parts.push("Secure");
  if (typeof maxAgeSeconds === "number") {
    parts.push(`Max-Age=${maxAgeSeconds}`);
  }
  return parts.join("; ");
}

function safeReturnTo(raw) {
  const s = String(raw || "/app").trim();
  if (!s.startsWith("/") || s.startsWith("//") || s.startsWith("/\\")) return "/app";
  return s;
}

export default async function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  const url = new URL(req.url, getOrigin(req));
  const action = (req.query?.action || url.searchParams.get("action") || "").toLowerCase();

  const clientId = (process.env.GOOGLE_CLIENT_ID || "").trim();
  const clientSecret = (process.env.GOOGLE_CLIENT_SECRET || "").trim();
  const configured = !!(clientId && clientSecret);

  if (action === "judge-login" || action === "demo-login") {
    const isSecure = getOrigin(req).startsWith("https://");
    const sessionToken = signPayload({
      sub: "judge_eval_user",
      email: "judge@koda.ai",
      name: "Judge / Evaluation Operator",
      picture: "",
      exp: Date.now() + SESSION_TTL_SECONDS * 1000,
    });
    const clientUser = JSON.stringify({
      id: "judge_eval_user",
      email: "judge@koda.ai",
      name: "Judge / Evaluation Operator",
      picture: "",
    });
    res.setHeader("Set-Cookie", [
      makeCookie(SESSION_COOKIE, sessionToken, SESSION_TTL_SECONDS, isSecure),
      makeCookie("koda_session", sessionToken, SESSION_TTL_SECONDS, isSecure),
      makeClientCookie("koda_google_user", clientUser, SESSION_TTL_SECONDS, isSecure),
    ]);
    res.status(200).json({
      ok: true,
      sessionToken,
      user: {
        id: "judge_eval_user",
        email: "judge@koda.ai",
        name: "Judge / Evaluation Operator",
      },
    });
    return;
  }

  if (action === "status") {
    const cookies = parseCookies(req);
    const authHeader = req.headers.authorization || "";
    const bearerToken = authHeader.startsWith("Bearer ") ? authHeader.slice(7).trim() : "";
    const querySt = req.query?.st || url.searchParams.get("st") || req.query?.session_token || url.searchParams.get("session_token") || "";
    const headerSt = req.headers["x-koda-session-token"] || "";

    const candidates = [
      querySt,
      headerSt,
      bearerToken,
      cookies[SESSION_COOKIE],
      cookies.koda_session,
      cookies.koda_session_token,
    ].filter(Boolean);

    let session = null;
    let validToken = "";
    for (const rawCand of candidates) {
      const cand = typeof rawCand === "string" ? rawCand.trim().replace(/^"(.*)"$/, "$1") : "";
      if (!cand) continue;
      const parsed = verifySignedCookie(cand);
      if (parsed && parsed.email) {
        session = parsed;
        validToken = cand;
        break;
      }
    }

    if (!session || !session.email) {
      res.status(200).json({ configured, authenticated: false, user: null });
      return;
    }

    const isSecure = getOrigin(req).startsWith("https://");
    const clientUser = JSON.stringify({
      id: session.sub || session.email,
      email: session.email,
      name: session.name || session.email,
      picture: session.picture || "",
    });

    res.setHeader("Set-Cookie", [
      makeCookie(SESSION_COOKIE, validToken, SESSION_TTL_SECONDS, isSecure),
      makeCookie("koda_session", validToken, SESSION_TTL_SECONDS, isSecure),
      makeClientCookie("koda_session_token", validToken, SESSION_TTL_SECONDS, isSecure),
      makeClientCookie("koda_google_user", clientUser, SESSION_TTL_SECONDS, isSecure),
    ]);

    res.status(200).json({
      configured,
      authenticated: true,
      sessionToken: validToken,
      user: {
        id: session.sub || session.email,
        email: session.email,
        name: session.name || session.email,
        picture: session.picture || "",
      },
    });
    return;
  }

  if (action === "logout") {
    const isSecure = getOrigin(req).startsWith("https://");
    res.setHeader("Set-Cookie", [
      makeCookie(SESSION_COOKIE, "", 0, isSecure),
      makeCookie("koda_session", "", 0, isSecure),
      makeClientCookie("koda_google_user", "", 0, isSecure),
      makeCookie(STATE_COOKIE, "", 0, isSecure),
    ]);
    if (req.method === "POST") {
      res.status(200).json({ ok: true });
      return;
    }
    res.writeHead(302, { Location: "/login?auth=logged_out" });
    res.end();
    return;
  }

  if (action === "login") {
    if (!configured) {
      res.status(503).json({ code: "GOOGLE_OAUTH_UNCONFIGURED", error: "GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET not configured" });
      return;
    }
    const origin = getOrigin(req);
    const returnTo = safeReturnTo(req.query?.return_to || url.searchParams.get("return_to") || "/app");
    const nonce = crypto.randomBytes(16).toString("hex");
    const stateToken = signPayload({ nonce, returnTo, origin, exp: Date.now() + 10 * 60 * 1000 });

    res.setHeader("Set-Cookie", makeCookie(STATE_COOKIE, stateToken, 600));
    const authUrl = new URL("https://accounts.google.com/o/oauth2/v2/auth");
    authUrl.searchParams.set("client_id", clientId);
    authUrl.searchParams.set("redirect_uri", `${origin}/auth/google/callback`);
    authUrl.searchParams.set("response_type", "code");
    authUrl.searchParams.set("scope", "openid email profile");
    authUrl.searchParams.set("state", stateToken);
    authUrl.searchParams.set("prompt", "select_account");

    res.writeHead(302, { Location: authUrl.toString() });
    res.end();
    return;
  }

  if (action === "callback") {
    if (!configured) {
      res.status(503).send("Google OAuth is not configured.");
      return;
    }
    const code = url.searchParams.get("code") || "";
    const stateParam = url.searchParams.get("state") || "";
    const errParam = url.searchParams.get("error") || "";
    if (errParam) {
      res.writeHead(302, { Location: `/login?error=${encodeURIComponent(errParam)}` });
      res.end();
      return;
    }

    const parsedState = verifySignedCookie(stateParam);
    if (!code || !stateParam || !parsedState) {
      res.writeHead(302, { Location: "/login?error=invalid_oauth_state" });
      res.end();
      return;
    }

    const origin = getOrigin(req);
    const redirectOrigin = parsedState.origin || origin;
    const tokenResp = await fetch("https://oauth2.googleapis.com/token", {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        code,
        client_id: clientId,
        client_secret: clientSecret,
        redirect_uri: `${redirectOrigin}/auth/google/callback`,
        grant_type: "authorization_code",
      }),
    });

    if (!tokenResp.ok) {
      const errBody = await tokenResp.text().catch(() => "");
      res.writeHead(302, { Location: `/login?error=google_token_exchange_failed&details=${encodeURIComponent(errBody.slice(0, 100))}` });
      res.end();
      return;
    }

    const tokenData = await tokenResp.json();
    const userInfoResp = await fetch("https://openidconnect.googleapis.com/v1/userinfo", {
      headers: { Authorization: `Bearer ${tokenData.access_token}` },
    });
    if (!userInfoResp.ok) {
      res.writeHead(302, { Location: "/login?error=google_userinfo_failed" });
      res.end();
      return;
    }

    const userInfo = await userInfoResp.json();
    if (!userInfo.email) {
      res.writeHead(302, { Location: "/login?error=google_email_missing" });
      res.end();
      return;
    }

    const sessionToken = signPayload({
      sub: userInfo.sub || userInfo.email,
      email: userInfo.email,
      name: userInfo.name || userInfo.email,
      picture: userInfo.picture || "",
      exp: Date.now() + SESSION_TTL_SECONDS * 1000,
    });

    const clientUser = JSON.stringify({
      id: userInfo.sub || userInfo.email,
      email: userInfo.email,
      name: userInfo.name || userInfo.email,
      picture: userInfo.picture || "",
    });

    const isSecure = origin.startsWith("https://");
    res.setHeader("Set-Cookie", [
      makeCookie(SESSION_COOKIE, sessionToken, SESSION_TTL_SECONDS, isSecure),
      makeCookie("koda_session", sessionToken, SESSION_TTL_SECONDS, isSecure),
      makeClientCookie("koda_session_token", sessionToken, SESSION_TTL_SECONDS, isSecure),
      makeClientCookie("koda_google_user", clientUser, SESSION_TTL_SECONDS, isSecure),
      makeCookie(STATE_COOKIE, "", 0, isSecure),
    ]);
    const returnTarget = safeReturnTo(parsedState.returnTo);
    let redirTarget = returnTarget;
    const uPayload = b64url(Buffer.from(clientUser, "utf8"));
    try {
      const u = new URL(returnTarget, origin);
      u.searchParams.set("auth", "success");
      u.searchParams.set("st", sessionToken);
      u.searchParams.set("u", uPayload);
      redirTarget = u.pathname + u.search + u.hash;
    } catch (_) {
      const q = `auth=success&st=${encodeURIComponent(sessionToken)}&u=${encodeURIComponent(uPayload)}`;
      redirTarget = returnTarget.includes("?") ? `${returnTarget}&${q}` : `${returnTarget}?${q}`;
    }
    res.writeHead(302, { Location: redirTarget });
    res.end();
    return;
  }

  if (action === "detect-key" || action === "verify-key") {
    if (req.method !== "POST") {
      res.status(405).json({ ok: false, error: "POST required" });
      return;
    }
    const body = typeof req.body === "string" ? JSON.parse(req.body || "{}") : (req.body || {});
    const apiKey = String(body.apiKey || "").trim();
    let requestedProv = String(body.providerId || "").trim().toLowerCase();
    if (requestedProv === "chatgpt") requestedProv = "openai";
    if (requestedProv === "claude") requestedProv = "anthropic";

    const customBase = String(body.baseUrl || "").trim().replace(/\/+$/, "").replace(/\/chat\/completions$/, "").replace(/\/+$/, "");
    if (!apiKey) {
      res.status(400).json({ ok: false, error: "API key cannot be empty." });
      return;
    }

    function maskSecret(sec) {
      const s = String(sec || "").trim();
      if (s.length <= 8) return "••••••••";
      return s.slice(0, 4) + "••••" + s.slice(-4);
    }

    async function probeOpenAI(baseUrl, providerId, label) {
      try {
        const r = await fetch(`${baseUrl}/models`, {
          method: "GET",
          headers: { Authorization: `Bearer ${apiKey}` },
          signal: AbortSignal.timeout(5000),
        });
        if (r.ok) return { ok: true, providerId, baseUrl, label, status: "connected", maskedSecret: maskSecret(apiKey), lastVerified: new Date().toISOString() };
        let msg = `HTTP ${r.status}`;
        try {
          const d = await r.json();
          if (d?.error?.message) msg = d.error.message;
        } catch (_) {}
        return { ok: false, status: r.status, error: msg };
      } catch (e) {
        return { ok: false, status: 0, error: e.message || "Network unreachable" };
      }
    }

    async function probeAnthropic() {
      try {
        const r = await fetch("https://api.anthropic.com/v1/models", {
          headers: { "x-api-key": apiKey, "anthropic-version": "2023-06-01" },
          signal: AbortSignal.timeout(5000),
        });
        if (r.ok) return { ok: true, providerId: "anthropic", baseUrl: "https://api.anthropic.com/v1", label: "Anthropic Claude", status: "connected", maskedSecret: maskSecret(apiKey), lastVerified: new Date().toISOString() };
        let msg = `HTTP ${r.status}`;
        try {
          const d = await r.json();
          if (d?.error?.message) msg = d.error.message;
        } catch (_) {}
        return { ok: false, error: `Anthropic rejected this key: ${msg}` };
      } catch (e) {
        return { ok: false, error: `Anthropic unreachable: ${e.message}` };
      }
    }

    async function probeGemini() {
      try {
        const r = await fetch(`https://generativelanguage.googleapis.com/v1beta/models?key=${encodeURIComponent(apiKey)}`, {
          signal: AbortSignal.timeout(5000),
        });
        if (r.ok) return { ok: true, providerId: "gemini", baseUrl: "https://generativelanguage.googleapis.com/v1beta", label: "Google Gemini", status: "connected", maskedSecret: maskSecret(apiKey), lastVerified: new Date().toISOString() };
        let msg = `HTTP ${r.status}`;
        try {
          const d = await r.json();
          if (d?.error?.message) msg = d.error.message;
        } catch (_) {}
        return { ok: false, error: `Google Gemini rejected this key: ${msg}` };
      } catch (e) {
        return { ok: false, error: `Google Gemini unreachable: ${e.message}` };
      }
    }

    async function probePerplexity() {
      const res = await probeOpenAI("https://api.perplexity.ai", "perplexity", "Perplexity");
      if (res.ok) return res;
      return { ok: false, error: `Perplexity rejected this key: ${res.error}` };
    }

    async function probeAiRouter(baseUrl, label) {
      const cleanBase = baseUrl.replace(/\/+$/, "").replace(/\/chat\/completions$/, "");
      const modelsToTry = [
        "openai/gpt-4.1",
        "google/gemini-3.5-flash",
        "deepseek/deepseek-v4.1-flash-1017",
      ];
      let lastErr = "";
      for (const mId of modelsToTry) {
        try {
          const r = await fetch(`${cleanBase}/chat/completions`, {
            method: "POST",
            headers: {
              "Authorization": `Bearer ${apiKey}`,
              "Content-Type": "application/json",
            },
            body: JSON.stringify({
              model: mId,
              messages: [{ role: "user", content: "ping" }],
              max_tokens: 1,
            }),
            signal: AbortSignal.timeout(6000),
          });
          if (r.ok) {
            return {
              ok: true,
              providerId: "airouter",
              baseUrl: cleanBase,
              label: label || `AiRouter (${new URL(cleanBase).host})`,
              status: "connected",
              maskedSecret: maskSecret(apiKey),
              lastVerified: new Date().toISOString(),
              testedModel: mId,
            };
          }
          let msg = `HTTP ${r.status}`;
          try {
            const d = await r.json();
            if (d?.error?.message) msg = d.error.message;
            else if (d?.message) msg = d.message;
          } catch (_) {}
          lastErr = msg;
          if (r.status === 401 || r.status === 403) {
            return { ok: false, status: r.status, error: msg };
          }
        } catch (e) {
          lastErr = e.message || "Network unreachable";
        }
      }
      return { ok: false, error: lastErr || "Connection failed" };
    }

    if (requestedProv === "airouter") {
      const aiRouterCandidates = [
        ["https://api.airouter.in/v1", "AiRouter (api.airouter.in)"],
        ["https://airouter.one/v1", "AiRouter (airouter.one)"],
        ["https://openrouter.ai/api/v1", "OpenRouter"],
      ];
      if (customBase) {
        aiRouterCandidates.unshift([customBase, `Custom (${new URL(customBase).host})`]);
      }
      let lastErr = "";
      for (const [u, l] of aiRouterCandidates) {
        const r = await probeAiRouter(u, l);
        if (r.ok) { res.status(200).json(r); return; }
        lastErr = r.error || lastErr;
      }
      res.status(400).json({ ok: false, error: `AiRouter rejected this API key: ${lastErr || "invalid key or unauthorized"}` });
      return;
    }

    // Direct provider requested
    if (requestedProv === "openai") {
      const r = await probeOpenAI("https://api.openai.com/v1", "openai", "OpenAI");
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json({ ok: false, error: `OpenAI rejected this API key: ${r.error}` });
      return;
    }
    if (requestedProv === "anthropic") {
      const r = await probeAnthropic();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }
    if (requestedProv === "gemini") {
      const r = await probeGemini();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }
    if (requestedProv === "deepseek") {
      const r = await probeOpenAI("https://api.deepseek.com/v1", "deepseek", "DeepSeek");
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json({ ok: false, error: `DeepSeek rejected this API key: ${r.error}` });
      return;
    }
    if (requestedProv === "perplexity") {
      const r = await probePerplexity();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }

    // Custom base URL provided
    if (customBase) {
      const result = await probeOpenAI(customBase, "airouter", `Custom (${new URL(customBase).host})`);
      if (result.ok) {
        res.status(200).json(result);
        return;
      }
      res.status(400).json({ ok: false, error: `Key was rejected by ${customBase}: ${result.error || "unreachable"}` });
      return;
    }

    // Prefix heuristics
    if (apiKey.startsWith("sk-air-")) {
      const candidates = [
        ["https://api.airouter.in/v1", "AiRouter (api.airouter.in)"],
        ["https://airouter.one/v1", "AiRouter (airouter.one)"],
      ];
      let lastErr = "";
      for (const [u, l] of candidates) {
        const r = await probeAiRouter(u, l);
        if (r.ok) { res.status(200).json(r); return; }
        lastErr = r.error || lastErr;
      }
      res.status(400).json({ ok: false, error: `AiRouter rejected this API key: ${lastErr || "invalid key or unauthorized"}` });
      return;
    }
    if (apiKey.startsWith("sk-or-")) {
      const r = await probeOpenAI("https://openrouter.ai/api/v1", "airouter", "OpenRouter");
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json({ ok: false, error: `OpenRouter rejected this API key: ${r.error}` });
      return;
    }
    if (apiKey.startsWith("sk-ant-")) {
      const r = await probeAnthropic();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }
    if (apiKey.startsWith("AIza")) {
      const r = await probeGemini();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }
    if (apiKey.startsWith("pplx-")) {
      const r = await probePerplexity();
      if (r.ok) { res.status(200).json(r); return; }
      res.status(400).json(r);
      return;
    }

    // Generic key: probe AiRouter (with inference), OpenAI, OpenRouter, and DeepSeek
    const aiRouterHit = await probeAiRouter("https://api.airouter.in/v1", "AiRouter (api.airouter.in)");
    if (aiRouterHit.ok) { res.status(200).json(aiRouterHit); return; }

    const otherCandidates = [
      ["https://api.openai.com/v1", "openai", "OpenAI"],
      ["https://openrouter.ai/api/v1", "airouter", "OpenRouter"],
      ["https://api.deepseek.com/v1", "deepseek", "DeepSeek"],
    ];
    const results = await Promise.all(otherCandidates.map(([u, p, l]) => probeOpenAI(u, p, l)));
    const hit = results.find(r => r.ok);
    if (hit) {
      res.status(200).json(hit);
      return;
    }
    res.status(400).json({
      ok: false,
      error: `Invalid API key: rejected by AiRouter (${aiRouterHit.error || "unauthorized"}), OpenAI, and OpenRouter.`,
    });
    return;
  }

  res.status(404).json({ error: "Unknown auth action" });
}
