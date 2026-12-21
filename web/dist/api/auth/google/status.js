export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  res.status(200).json({
    configured: false,
    authenticated: false,
    canonicalBackendRequired: true,
    user: null
  });
}
