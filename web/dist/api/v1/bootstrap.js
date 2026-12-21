// Vercel static-edge fallback bootstrap.
// Canonical identity, sessions, wallets, and persistence live exclusively on the Go backend.

export default function handler(req, res) {
  res.setHeader("Cache-Control", "no-store");
  res.status(200).json({
    sessionToken: "",
    profile: null,
    nativeAuth: {
      enabled: true,
      authenticated: false,
      authMethod: "",
      user: null,
      emailProviderConfigured: false,
      canonicalBackendRequired: true
    },
    googleAuth: {
      configured: false,
      authenticated: false,
      canonicalBackendRequired: true,
      user: null
    },
    runtime: {
      productDomain: "kodadev.in",
      version: "0.1.0-genesis",
      bindAddress: "vercel-serverless",
      googleAuthConfigured: false,
      databaseConfigured: false,
      canonicalBackendConnected: false
    },
    projects: [],
    conversations: [],
    providers: [],
    accounts: [],
    executableModels: [],
    hasConfiguredProviders: false,
    tools: [],
    toolApprovals: []
  });
}
