// Standalone Vercel Google OAuth callback is retired to eliminate unsigned
// identity cookies, open redirects, and query-string identity exposure.
export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Set-Cookie", [
    "koda_google_user=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly"
  ]);
  return res.status(503).json({
    ok: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Google OAuth callback requires the canonical Koda Go backend."
  });
}
