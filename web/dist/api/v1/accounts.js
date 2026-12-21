// Standalone cookie-based account & credential storage is retired.
// Provider credentials and accounts are managed exclusively by the canonical Go backend.
export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Set-Cookie", [
    "koda_byoa_accounts=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly"
  ]);
  return res.status(503).json({
    ok: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Provider account management requires the canonical Koda Go backend."
  });
}
