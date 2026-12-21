// Retired standalone Vercel authentication prototype.
// Canonical authentication is handled exclusively by the Koda Go backend
// (internal/auth + internal/server) backed by PostgreSQL.

function clearLegacyCookies(res) {
  res.setHeader("Set-Cookie", [
    "koda_google_user=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_native_session=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_byoa_accounts=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_session=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly"
  ]);
}

export default async function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  if (req.method !== "POST") {
    return res.status(405).json({ error: "Method not allowed" });
  }

  const action = String(req.query?.action || "");
  if (action === "logout") {
    clearLegacyCookies(res);
    return res.status(200).json({ ok: true, authenticated: false });
  }

  clearLegacyCookies(res);
  return res.status(503).json({
    ok: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Standalone Vercel authentication is disabled. Connect the canonical Koda Go backend to authenticate."
  });
}
