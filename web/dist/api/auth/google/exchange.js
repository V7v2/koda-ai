// Standalone Vercel OAuth token exchange is retired; canonical Google OIDC
// runs on the Koda Go backend with PKCE, state cookies, and JWKS verification.
export default async function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  return res.status(503).json({
    ok: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Standalone Google OAuth exchange is disabled. Configure and connect the canonical Koda Go backend."
  });
}
