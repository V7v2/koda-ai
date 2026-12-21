// Standalone Vercel Google OAuth login is retired; canonical Google OIDC
// runs on the Koda Go backend with PKCE, single-use state, and JWKS verification.
export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  return res.status(503).json({
    ok: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Google OAuth login requires the canonical Koda Go backend."
  });
}
