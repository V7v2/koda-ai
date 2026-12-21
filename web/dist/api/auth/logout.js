function safeReturnPath(raw) {
  const s = String(raw || "").trim();
  if (s.startsWith("/") && !s.startsWith("//") && !s.includes("\\") && !/[\r\n]/.test(s)) {
    return s;
  }
  return "/app";
}

export default function handler(req, res) {
  const returnTo = safeReturnPath(req.query?.return_to);

  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Set-Cookie", [
    "koda_google_user=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_native_session=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_byoa_accounts=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly",
    "koda_session=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:01 GMT; SameSite=Lax; Secure; HttpOnly"
  ]);

  if (req.method === "POST") {
    return res.status(200).json({ ok: true, authenticated: false });
  }

  const sep = returnTo.includes("?") ? "&" : "?";
  res.writeHead(302, { Location: `${returnTo}${sep}auth=logged_out` });
  res.end();
}
