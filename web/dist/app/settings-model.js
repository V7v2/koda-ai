// settings-model.js — Canonical data model, defaults, and validation for Koda Settings

export const DEFAULT_SETTINGS = {
  // ── 1. Account & Profile ───────────────────────────────────────────────────
  account: {
    avatarUrl: "",
    displayName: "Guest",
    username: "guest",
    email: "",
    createdAt: "2026-10-15T00:00:00.000Z",
    loginMethod: "local_session", // "local_session" | "google_oidc" | "email"
    googleConnected: false,
    googleEmail: "",
    language: "en-US",
    region: "US",
    timezone: "UTC",
    twoFactorEnabled: false,
  },

  // ── 2. Appearance & Personalization ───────────────────────────────────────
  appearance: {
    theme: "dark", // "dark" | "light" | "system"
    accentColor: "silver", // "silver" | "kiln" | "moss" | "ochre" | "cyan"
    density: "comfortable", // "comfortable" | "compact"
    fontSize: 14, // 13, 14, 16
    fontFamily: "Bricolage Grotesque", // "Bricolage Grotesque" | "Inter" | "IBM Plex Mono"
    sidebarState: "expanded", // "expanded" | "collapsed"
    sidebarPosition: "left", // "left" | "right"
    animations: "on", // "on" | "reduced" | "off"
    backgroundStyle: "ambient", // "pure_black" | "ambient" | "video" | "grid"
    chatBubbleStyle: "cards", // "cards" | "minimal" | "bubbles"
    messageWidth: "standard", // "narrow" | "standard" | "wide" | "full"
    codeTheme: "koda-dark", // "koda-dark" | "dracula" | "github-dark" | "one-dark"
    uiLanguage: "en",
    dateFormat: "YYYY-MM-DD", // "YYYY-MM-DD" | "MM/DD/YYYY" | "DD/MM/YYYY"
    timeFormat: "12h", // "12h" | "24h"
  },

  // ── 3. AI & Model Settings ────────────────────────────────────────────────
  ai: {
    routingMode: "auto", // "auto" | "manual"
    enabledModels: [],
    preferredManualModel: "",
    defaultProvider: "auto",
    defaultModel: "Auto (Koda chooses)",
    taskRouting: {
      coding: "claude",
      research: "perplexity",
      creative: "chatgpt",
      analysis: "gemini",
      quick: "chatgpt",
    },
    providerPriority: ["chatgpt", "claude", "gemini", "perplexity", "deepseek"],
    fallbackProvider: "gemini",
    maxWorkflowComplexity: 10,
    explainModelChoice: true,
    responseLength: "balanced", // "short" | "balanced" | "detailed"
    reasoningEffort: "medium", // "low" | "medium" | "high"
    creativity: 0.7, // 0.0 - 1.0
    responseLanguage: "auto", // "auto" | "en" | "es" | "fr" | "de" | "ja" | "zh"
    customInstructions: "You are Koda, an autonomous AI workspace assistant. Be concise, precise, and helpful.",
    injectMemory: true,
    allowMultipleProvidersPerRequest: true,
    allowAutoWorkflows: true,
    autoOrchestrate: true,
    providerTransparency: true,
    fallbackIntelligence: true,
    costAwareRouting: true,
    privacyFirstRouting: true,
  },

  // ── 4. Automation & Workflows ─────────────────────────────────────────────
  automation: {
    masterControl: "ask_first", // "ask_first" | "auto_permitted"
    enableAutoWorkflows: true,
    autoTaskDecomposition: true,
    maxSteps: 8,
    maxParallelTasks: 3,
    autoRetries: true,
    retryLimit: 2,
    timeoutSeconds: 120,
    approvalGates: {
      fileChanges: true,
      toolExecution: true,
      deployment: true,
      externalComms: true,
    },
    failedWorkflowHandling: "pause", // "pause" | "rollback" | "continue"
    autoRecovery: true,
  },

  // ── 5. Integrations & Connected Apps ──────────────────────────────────────
  integrations: {
    googleDrive: { connected: false, account: "", lastSync: null },
    googleCalendar: { connected: false, account: "", lastSync: null },
    gmail: { connected: false, account: "", lastSync: null },
    github: { connected: false, account: "", lastSync: null },
    localFs: { connected: true, path: "workspace://default", permissions: "read_write" },
    ollama: { connected: false, host: "http://127.0.0.1:11434", models: [] },
  },

  // ── 6. Privacy & Security ─────────────────────────────────────────────────
  privacy: {
    twoFactorEnabled: false,
    sessionExpiration: "7d", // "1h" | "12h" | "24h" | "7d" | "30d" | "never"
    dataRetentionDays: 90, // 7, 30, 90, 365, -1 (forever)
    providerDataSharing: "minimal", // "minimal" | "anonymized" | "standard"
    toolApprovalPolicy: "prompt_category", // "strict" | "prompt_category" | "permissive"
    storageEngine: "localStorage", // "localStorage" | "indexedDB" | "memory"
    providerDisclosurePreflight: true,
    requireApprovalSensitivePrompts: true,
  },

  // ── 7. Notifications ──────────────────────────────────────────────────────
  notifications: {
    desktopEnabled: false,
    emailEnabled: false,
    soundEnabled: true,
    volume: 75, // 0 - 100
    frequency: "instant", // "instant" | "hourly" | "daily"
    triggers: {
      workflowCompleted: true,
      workflowFailed: true,
      approvalRequired: true,
      providerDisconnected: true,
      projectUpdates: false,
      taskReminders: true,
      backgroundTaskDone: true,
    },
  },

  // ── 8. Projects & Workspace ───────────────────────────────────────────────
  workspace: {
    defaultProject: "proj_genesis01",
    projectNamePrefix: "Project_",
    defaultTaskPriority: "normal", // "low" | "normal" | "high" | "urgent"
    defaultTemplate: "coding", // "coding" | "research" | "debate"
    defaultDirectory: "~/Koda/Workspace",
    storagePreference: "local_dir", // "local_dir" | "sandbox"
    contextRetentionWindow: "100_turns",
    memberRole: "operator", // "operator" | "contributor" | "readonly"
  },

  // ── 9. Memory & Context ───────────────────────────────────────────────────
  memory: {
    enabled: true,
    maxContextTokens: 8000,
    retentionPolicy: "project_lifetime", // "session" | "project_lifetime" | "indefinite"
    shareWithProviders: "relevant_only", // "relevant_only" | "full" | "none"
    isolateProjectMemory: true,
    customItems: [
      { id: "mem_1", title: "Project Architectural Directive", content: "Use strict TypeScript/ES2024 with zero API keys required for local users.", pinned: true },
      { id: "mem_2", title: "Monochrome UI Standard", content: "Always follow Koda dark monochrome theme with high contrast borders and clean typography.", pinned: true }
    ],
  },

  // ── 10. Developer Settings ────────────────────────────────────────────────
  developer: {
    backendUrl: "",
  },

  // ── 11. Usage, Limits & Billing ───────────────────────────────────────────
  usage: {
    budgetAlertThreshold: 0, // $0 limit for free tier
    notifyAt80Percent: true,
  },

  // ── 12. Help, About & Support ─────────────────────────────────────────────
  help: {
    autoCheckUpdates: true,
    telemetryOptIn: false,
  },
};

export function validateSettings(settings) {
  if (!settings || typeof settings !== "object") return { ...DEFAULT_SETTINGS };
  const merged = {};
  for (const [key, sectionDefaults] of Object.entries(DEFAULT_SETTINGS)) {
    merged[key] = { ...sectionDefaults, ...(settings[key] || {}) };
  }
  if (merged.account) {
    if (merged.account.email && (merged.account.email.includes("koda.local") || merged.account.email === "operator@koda.local")) {
      merged.account.email = "";
    }
    if (!merged.account.googleConnected) {
      if (!merged.account.displayName || merged.account.displayName === "Workspace Operator") {
        merged.account.displayName = "Guest";
      }
      if (!merged.account.username || merged.account.username === "operator") {
        merged.account.username = "guest";
      }
      merged.account.email = "";
      merged.account.googleEmail = "";
      merged.account.avatarUrl = "";
    }
  }
  return merged;
}
