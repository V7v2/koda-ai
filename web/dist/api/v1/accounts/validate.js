// Standalone Vercel provider key validation is retired.
// Upstream credential validation runs exclusively on the canonical Go backend.
export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  return res.status(503).json({
    valid: false,
    code: "CANONICAL_BACKEND_REQUIRED",
    error: "Credential validation requires the canonical Koda Go backend."
  });
}
