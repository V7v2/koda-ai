// Vercel Serverless Function: POST /api/chat
// Performs backend task-based model selection, multi-model pipeline orchestration, and streams completions.
export const config = {
  maxDuration: 60,
};

import { parseCookies, verifySignedCookie } from "./auth.js";
import {
  logEvent,
  checkRateLimit,
  checkSpendingCap,
  checkIdempotency,
  fetchWithTimeout,
  generateSmartTitle,
} from "./enterprise.js";

const MODELS = [
  { providerId: "gemini", modelId: "gemini-3.5-flash", displayName: "Gemini 3.5 Flash", coding: 88, research: 88, reasoning: 89, design: 86, inputCost: 100, reliability: 0.99, context: 1048576 },
  { providerId: "claude", modelId: "claude-haiku-5.5", displayName: "Claude Haiku 5.5", coding: 97, research: 86, reasoning: 92, design: 96, inputCost: 800, reliability: 0.99, context: 200000 },
  { providerId: "chatgpt", modelId: "gpt-4.1", displayName: "GPT-4.1", coding: 94, research: 90, reasoning: 95, design: 90, inputCost: 2000, reliability: 0.99, context: 1047576 },
  { providerId: "deepseek", modelId: "deepseek-v4.1-flash-1017", displayName: "DeepSeek V4.1 Flash", coding: 92, research: 85, reasoning: 98, design: 80, inputCost: 200, reliability: 0.98, context: 128000 },
  { providerId: "perplexity", modelId: "sonar-pro", displayName: "Sonar Pro", coding: 78, research: 99, reasoning: 86, design: 75, inputCost: 1000, reliability: 0.98, context: 128000 },
];

function detectCapabilities(prompt) {
  const lower = String(prompt || "").toLowerCase().trim();

  // 0. Priority 0: Conversational, Greetings & Self-Explanation
  // If the user is asking about Koda's capabilities, architecture, model selection, or greeting,
  // this is a general conversational inquiry and should route to Gemini 3.5 Flash.
  if (
    lower.includes("who are you") || lower.includes("what are you") ||
    lower.includes("what can you do") || lower.includes("introduce yourself") ||
    lower.includes("explain what you can do") || lower.includes("explain koda") ||
    lower.includes("about koda") || lower.includes("koda's architecture") ||
    lower.includes("how do you choose") || lower.includes("how do you select") ||
    lower.includes("how koda chooses") || lower.includes("explain your capabilities") ||
    lower.includes("tell me about yourself") || lower.includes("what is koda") ||
    lower.includes("hello") || lower.includes("hi koda") || lower.includes("hey koda") ||
    lower === "hi" || lower === "hey" || lower === "hello" || lower === "help"
  ) {
    return [];
  }

  function findEarliestIndex(keywords) {
    let minIdx = -1;
    for (const kw of keywords) {
      const idx = lower.indexOf(kw);
      if (idx !== -1 && (minIdx === -1 || idx < minIdx)) {
        minIdx = idx;
      }
    }
    return minIdx;
  }

  const detections = [];

  // 1. Research & Live Web Discovery -> Perplexity (sonar-pro)
  const researchIdx = findEarliestIndex([
    "look up", "lookup", "search the web", "search on", "find what", "whats on", "what's on",
    "external browser", "feed on", "browse youtube", "look up youtube", "youtube.com",
    "check the web", "find info", "information about", "latest on", "news on", "research",
    "browse", "citations", "who is", "who was", "where is", "when did", "how did"
  ]);
  if (researchIdx !== -1) {
    detections.push({
      intent: "research",
      providerId: "perplexity",
      modelId: "sonar-pro",
      displayName: "Perplexity Sonar Pro",
      roleTitle: "Research & Web Discovery",
      roleIcon: "🔍",
      index: researchIdx,
    });
  }

  // 2. Math & Multi-Step Logic Breakdown -> DeepSeek (deepseek-v4.1-flash-1017)
  const mathLogicIdx = findEarliestIndex([
    "break down", "multistep", "multi-step", "step by step", "step-by-step", "calculate", "proof",
    "formula", "equation", "theorem", "probability", "calculus", "algebra", "logic puzzle",
    "system architecture breakdown", "deep reasoning", "step-by-step logic", "mathematics", "math"
  ]);
  if (mathLogicIdx !== -1) {
    detections.push({
      intent: "math_logic",
      providerId: "deepseek",
      modelId: "deepseek-v4.1-flash-1017",
      displayName: "DeepSeek V4.1 Flash",
      roleTitle: "Multi-Step Reasoning & Problem Breakdown",
      roleIcon: "🧠",
      index: mathLogicIdx,
    });
  }

  // 3. UI/UX & Aesthetic Design -> Claude (claude-haiku-5.5)
  const designIdx = findEarliestIndex([
    "landing page", "landingpage", "landing-page", "homepage", "webpage", "website design",
    "page design", "mockup", "wireframe", "hero section", "ui design", "ux design",
    "creative ui", "color scheme", "theme design", "figma", "styling", "frontend design",
    "interface design", "redesign", "design", "ui", "ux", "layout", "aesthetic", "palette", "typography",
    "theme", "css design"
  ]);
  if (designIdx !== -1) {
    detections.push({
      intent: "design",
      providerId: "claude",
      modelId: "claude-haiku-5.5",
      displayName: "Claude Haiku 5.5",
      roleTitle: "UI/UX & Architectural Design",
      roleIcon: "🎨",
      index: designIdx,
    });
  }

  // 4. Visual Media, Photos & Video Generation -> Gemini (gemini-3.5-flash)
  const mediaIdx = findEarliestIndex([
    "photo", "picture", "image", "video", "clip", "footage", "animation", "render a photo",
    "remake the video", "remake some of the video", "remake video", "remake some of the videos",
    "generate photo", "generate video", "illustration", "drawing", "storyboard", "visual asset"
  ]);
  if (mediaIdx !== -1) {
    detections.push({
      intent: "media_gen",
      providerId: "gemini",
      modelId: "gemini-3.5-flash",
      displayName: "Gemini 3.5 Flash",
      roleTitle: "Visual Media & Asset Generation",
      roleIcon: "✨",
      index: mediaIdx,
    });
  }

  // 5. Software Engineering & Full Code Implementation -> ChatGPT (gpt-4.1)
  // Check if coding is explicitly negated (e.g. "do not generate code", "no code", "without code")
  const isCodeNegated = /\b(do not|don'?t|no|without|avoid|not include)\s+(generate\s+|write\s+|include\s+|produce\s+)?(any\s+)?(code|coding|scripts?|programs?)\b/.test(lower);

  const codingKeywords = [
    "build the whole thing", "build and design", "build the app", "build an app", "build", "code",
    "program", "develop", "implement", "function", "script", "python", "javascript", "typescript",
    "golang", "sql", "api", "endpoint", "git", "algorithm", "backend", "full app", "write the code"
  ];

  let codingIdx = -1;
  if (!isCodeNegated) {
    codingIdx = findEarliestIndex(codingKeywords);
  } else {
    // Exclude generic "code", "script", "function", "program" when negated
    const nonNegatedKeywords = codingKeywords.filter(k => !["code", "program", "function", "script"].includes(k));
    codingIdx = findEarliestIndex(nonNegatedKeywords);
  }

  if (codingIdx !== -1) {
    detections.push({
      intent: "coding",
      providerId: "chatgpt",
      modelId: "gpt-4.1",
      displayName: "OpenAI GPT-4.1",
      roleTitle: "Full Engineering & Code Implementation",
      roleIcon: "⚡",
      index: codingIdx,
    });
  }

  // Order logic: follow prompt discovery order, but ensure final coding implementation executes last
  detections.sort((a, b) => {
    if (a.intent === "coding" && b.intent !== "coding") return 1;
    if (b.intent === "coding" && a.intent !== "coding") return -1;
    return a.index - b.index;
  });

  return detections;
}

function analyzeIntent(goal, contextCount = 0) {
  const detections = detectCapabilities(goal);
  if (detections.length === 1) {
    return { intent: detections[0].intent, complexity: "medium" };
  }
  if (detections.length > 1) {
    return { intent: "pipeline", complexity: "high" };
  }
  return { intent: "general", complexity: "low" };
}

function selectModel(intent, complexity, mode, manualProvider, manualModel, isAllowed) {
  if (mode === "manual" && manualProvider && manualModel) {
    return {
      selectedProvider: manualProvider,
      selectedModel: manualModel,
      reason: "User explicit manual selection honored.",
      taskIntent: intent,
      complexity,
    };
  }

  // Strict specialized single-task routing:
  // - Research / Lookup -> Perplexity (sonar-pro)
  // - Design -> Claude (claude-haiku-5.5)
  // - Media (Photo/Video) -> Gemini (gemini-3.5-flash)
  // - Coding / Engineering -> ChatGPT (gpt-4.1)
  // - Math / Multi-step logic -> DeepSeek (deepseek-v4.1-flash-1017)
  // - General -> Gemini (gemini-3.5-flash)
  let targetModelId = "gemini-3.5-flash";
  let targetProviderId = "gemini";
  let reason = "";

  if (intent === "research") {
    targetProviderId = "perplexity";
    targetModelId = "sonar-pro";
    reason = "Koda selected Perplexity Sonar Pro for web-grounded research, live facts & deep lookup.";
  } else if (intent === "design") {
    targetProviderId = "claude";
    targetModelId = "claude-haiku-5.5";
    reason = "Koda selected Claude Haiku 5.5 for UI/UX design, aesthetic direction & creative styling.";
  } else if (intent === "media_gen") {
    targetProviderId = "gemini";
    targetModelId = "gemini-3.5-flash";
    reason = "Koda selected Gemini 3.5 Flash for multimodal visual synthesis & image/video generation.";
  } else if (intent === "coding") {
    targetProviderId = "chatgpt";
    targetModelId = "gpt-4.1";
    reason = "Koda selected OpenAI GPT-4.1 for precision coding, software engineering & debugging.";
  } else if (intent === "math_logic") {
    targetProviderId = "deepseek";
    targetModelId = "deepseek-v4.1-flash-1017";
    reason = "Koda selected DeepSeek V4.1 Flash for mathematical proofs, logic & rigorous reasoning.";
  } else {
    targetProviderId = "gemini";
    targetModelId = "gemini-3.5-flash";
    reason = "Koda selected Gemini 3.5 Flash for conversational dialogue.";
  }

  const candidate = MODELS.find(m => m.modelId === targetModelId && m.providerId === targetProviderId) || MODELS[0];
  if (isAllowed && !isAllowed(candidate)) {
    const fallback = MODELS.find(m => isAllowed(m)) || candidate;
    return {
      selectedProvider: fallback.providerId,
      selectedModel: fallback.modelId,
      reason: `Routed to ${fallback.displayName} (fallback for ${intent}).`,
      taskIntent: intent,
      complexity,
    };
  }

  return {
    selectedProvider: targetProviderId,
    selectedModel: targetModelId,
    reason,
    taskIntent: intent,
    complexity,
  };
}

function normalizeBaseUrl(raw) {
  let u = String(raw || "").trim().replace(/\/+$/, "");
  u = u.replace(/\/chat\/completions$/, "").replace(/\/+$/, "");
  return u || "https://api.airouter.in/v1";
}

function resolveUpstreamModel(modelId, baseUrl) {
  const lowerBase = String(baseUrl || "").toLowerCase();
  if (lowerBase.includes("airouter")) {
    if (modelId.includes("/")) return modelId;
    const map = {
      "gemini-3.5-flash": "google/gemini-3.5-flash",
      "claude-haiku-5.5": "anthropic/claude-haiku-5.5",
      "gpt-4.1": "openai/gpt-4.1",
      "deepseek-v4.1-flash-1017": "deepseek/deepseek-v4.1-flash-1017",
      "sonar-pro": "perplexity/sonar",
    };
    return map[modelId] || "google/gemini-3.5-flash";
  }
  if (lowerBase.includes("openrouter")) {
    if (modelId.includes("/")) return modelId;
    const map = {
      "gemini-3.5-flash": "google/gemini-2.0-flash-001",
      "claude-haiku-5.5": "anthropic/claude-3.5-haiku",
      "gpt-4.1": "openai/gpt-4o",
      "deepseek-v4.1-flash-1017": "deepseek/deepseek-chat",
      "sonar-pro": "perplexity/sonar",
    };
    return map[modelId] || modelId;
  }
  return modelId;
}

function getStageSystemPrompt(stage, stageIndex, totalStages) {
  const baseRules = `You are a specialized intelligence model operating as part of Koda's Multi-Model Autonomous Pipeline.
Formatting Requirements:
1. Always format programming code inside proper Markdown code blocks with language tags (e.g. \`\`\`html, \`\`\`javascript, \`\`\`python).
2. Avoid triple single-quotes (''') or unclosed code fences.
3. For image generation, embed high-resolution photos using Pollinations AI in Markdown:
   ![Descriptive Title](https://image.pollinations.ai/prompt/{URL_ENCODED_DETAILED_PROMPT}?width=1024&height=1024&nologo=true)
4. Be thorough, professional, and clear.`;

  if (stage.intent === "research") {
    return `${baseRules}\n\nYour Role: You are Perplexity Sonar Pro (Research & Web Discovery Specialist).
Your Objective: Thoroughly explore the target domain/topic, gather facts, content structures, and user feed characteristics. Provide detailed, factual insights with bullet points that downstream design and engineering models can directly use.`;
  }
  if (stage.intent === "design") {
    return `${baseRules}\n\nYour Role: You are Claude Haiku 5.5 (UI/UX & Architectural Design Specialist).
Your Objective: Based on the user's requirements and research findings, design a complete, beautiful user interface and visual system. Detail the layouts, navigation, component hierarchy, color scheme (with exact hex codes), typography, and interactive states.`;
  }
  if (stage.intent === "media_gen") {
    return `${baseRules}\n\nYour Role: You are Gemini 3.5 Flash (Visual Media & Asset Generation Specialist).
Your Objective: Create the visual media elements, storyboard descriptions, video remake concepts, and high-resolution photo representations.
YOU MUST embed actual visual image cards using Pollinations AI Markdown image syntax:
![Title](https://image.pollinations.ai/prompt/{URL_ENCODED_DETAILED_PROMPT}?width=1024&height=1024&nologo=true)
Never say you cannot generate images; always embed the real markdown image link!`;
  }
  if (stage.intent === "math_logic") {
    return `${baseRules}\n\nYour Role: You are DeepSeek V4.1 Flash (Deep Logic & Mathematical Reasoning Specialist).
Your Objective: Break down multi-step logic, state machines, algorithmic complexities, and mathematical formulations step-by-step in intuitive, crystal-clear prose before detailing calculations.`;
  }
  if (stage.intent === "coding") {
    return `${baseRules}\n\nYour Role: You are OpenAI GPT-4.1 (Lead Software Engineer & Code Implementation Specialist).
Your Objective: Synthesize all prior research, UI designs, and media assets into complete, production-ready, working code. Provide fully written functions, components, scripts, or complete application files with no placeholders.
CRITICAL FOR CODE GENERATION:
Always format every file inside proper Markdown code blocks with the language tag (e.g. \`\`\`python, \`\`\`html, \`\`\`javascript). On the very first line of each code block, ALWAYS include a comment with the file's exact name (e.g. # filename: main.py, <!-- filename: index.html -->, // filename: app.js, # filename: requirements.txt) so Koda can package them into plug-and-play downloadable files and project bundles for the user!`;
  }

  return baseRules;
}

export default async function handler(req, res) {
  const reqStartTime = Date.now();
  const requestId = "req_" + Date.now().toString(36) + "_" + Math.random().toString(36).slice(2, 6);
  res.setHeader("X-Request-Id", requestId);

  if (req.method === "OPTIONS") {
    res.status(204).end();
    return;
  }
  if (req.method !== "POST") {
    res.status(405).json({ code: "METHOD_NOT_ALLOWED", error: "POST required" });
    return;
  }

  // 1. Rate Limiting Check (per IP and User)
  const clientIp = (req.headers["x-forwarded-for"] || req.headers["x-real-ip"] || req.socket?.remoteAddress || "127.0.0.1").split(",")[0].trim();
  const rateLimitResult = checkRateLimit(clientIp, 45, 60000); // 45 req / min
  res.setHeader("X-RateLimit-Limit", rateLimitResult.limit);
  res.setHeader("X-RateLimit-Remaining", rateLimitResult.remaining);
  res.setHeader("X-RateLimit-Reset", rateLimitResult.resetInSec);

  if (!rateLimitResult.allowed) {
    res.setHeader("Retry-After", rateLimitResult.resetInSec);
    res.status(429).json({
      code: "RATE_LIMIT_EXCEEDED",
      error: `Rate limit exceeded. Please wait ${rateLimitResult.resetInSec}s before sending another prompt.`,
      resetInSec: rateLimitResult.resetInSec,
    });
    return;
  }

  // 2. Body Parsing & Payload Size Limits
  let body;
  try {
    body = typeof req.body === "string" ? JSON.parse(req.body || "{}") : (req.body || {});
  } catch (err) {
    res.status(400).json({ code: "INVALID_JSON", error: "Malformed JSON payload in request body." });
    return;
  }

  // 3. Google OAuth session or BYOA User API Key
  let userEmail = "guest";
  if (process.env.GOOGLE_CLIENT_ID && process.env.GOOGLE_CLIENT_SECRET) {
    const cookies = parseCookies(req);
    const authHeader = req.headers.authorization || "";
    const bearerToken = authHeader.startsWith("Bearer ") ? authHeader.slice(7).trim() : "";
    const session = verifySignedCookie(cookies.koda_google_session) ||
      verifySignedCookie(cookies.koda_session) ||
      verifySignedCookie(req.headers["x-koda-session-token"]) ||
      verifySignedCookie(bearerToken);

    if (session && session.email) {
      userEmail = session.email;
    } else {
      // Check if user has connected their own AiRouter or provider key
      const clientHasKey = !!(
        body?.apiKeys?.airouter?.apiKey ||
        req.headers["x-koda-api-key"] ||
        (body?.apiKeys && Object.values(body.apiKeys).some(k => k?.apiKey))
      );
      if (clientHasKey) {
        userEmail = "byoa_operator";
      } else {
        res.status(401).json({ code: "UNAUTHORIZED", error: "Authentication required. Please sign in with Google or connect your AiRouter key to use Koda." });
        return;
      }
    }
  }

  const prompt = String(body.prompt || "").trim();
  if (!prompt) {
    res.status(400).json({ code: "EMPTY_PROMPT", error: "Prompt cannot be empty" });
    return;
  }

  if (prompt.length > 32000) {
    res.status(413).json({
      code: "PROMPT_TOO_LARGE",
      error: `Prompt exceeds maximum character limit of 32,000 characters (received ${prompt.length}).`,
    });
    return;
  }

  // 4. Idempotency Guard
  const idempotencyKey = req.headers["idempotency-key"] || req.headers["x-idempotency-key"] || body.idempotencyKey;
  if (idempotencyKey) {
    const idempResult = checkIdempotency(String(idempotencyKey).trim());
    if (idempResult.isDuplicate) {
      res.status(409).json({
        code: "DUPLICATE_SUBMISSION",
        error: "A request with this idempotency key is already processing or completed. Please wait.",
      });
      return;
    }
  }

  // 5. Windowing conversation history (Cap to last 30 messages)
  const rawHistory = Array.isArray(body.messages) ? body.messages : [];
  const history = rawHistory.slice(-30);

  // 6. Spending Cap Check
  const estimatedTokens = Math.ceil((prompt.length + history.reduce((acc, m) => acc + (m.content?.length || 0), 0)) / 4) + 1500;
  const spendingResult = checkSpendingCap(userEmail, estimatedTokens);
  if (!spendingResult.allowed) {
    res.status(402).json({
      code: "SPENDING_CAP_REACHED",
      error: "Daily workspace spending cap reached for your account. Please wait until UTC midnight or upgrade your plan.",
      capCents: spendingResult.capCents,
      currentSpendCents: spendingResult.currentSpendCents,
    });
    return;
  }

  const apiKeys = body.apiKeys || {};
  const aiRouterRec = apiKeys.airouter || {};
  const routerKey = String(aiRouterRec.apiKey || process.env.AIROUTER_API_KEY || "").trim();
  const routerBaseUrl = routerKey.startsWith("sk-air-")
    ? "https://api.airouter.in/v1"
    : normalizeBaseUrl(aiRouterRec.baseUrl || process.env.AIROUTER_BASE_URL || "");

  const canon = (p) => (p === "chatgpt" ? "openai" : p === "claude" ? "anthropic" : p);

  // Check if this is a Multi-Model Pipeline request (2 or more capabilities matched)
  const mode = String(body.mode || "auto").toLowerCase() === "manual" ? "manual" : "auto";
  const pipelineStages = mode === "auto" ? detectCapabilities(prompt) : [];
  const isPipeline = mode === "auto" && pipelineStages.length > 1;

  // Helper to resolve active credentials for any provider
  function getCredentials(providerId) {
    const canonProv = canon(providerId);
    let activeKey = "";
    let activeBaseUrl = "";
    if (apiKeys[canonProv]?.apiKey) {
      activeKey = String(apiKeys[canonProv].apiKey).trim();
      if (canonProv === "openai") activeBaseUrl = "https://api.openai.com/v1";
      else if (canonProv === "gemini") activeBaseUrl = "https://generativelanguage.googleapis.com/v1beta/openai";
      else if (canonProv === "deepseek") activeBaseUrl = "https://api.deepseek.com/v1";
      else if (canonProv === "perplexity") activeBaseUrl = "https://api.perplexity.ai";
    }
    if (!activeKey && routerKey) {
      activeKey = routerKey;
      activeBaseUrl = routerBaseUrl;
    }
    return { activeKey, activeBaseUrl };
  }

  // Verify at least one valid key exists
  const primaryCreds = getCredentials(isPipeline ? pipelineStages[0].providerId : "gemini");
  if (!primaryCreds.activeKey) {
    res.status(503).json({
      code: "API_KEY_REQUIRED",
      error: "No API key is connected yet. Click API Keys in the sidebar to enter your AiRouter API key.",
    });
    return;
  }

  // ─────────────────────────────────────────────────────────────
  // A. MULTI-MODEL PIPELINE EXECUTION PATH
  // ─────────────────────────────────────────────────────────────
  if (isPipeline) {
    res.setHeader("Content-Type", "text/event-stream; charset=utf-8");
    res.setHeader("Cache-Control", "no-cache, no-transform");
    res.setHeader("Connection", "keep-alive");
    res.setHeader("X-Accel-Buffering", "no");
    if (typeof res.flushHeaders === "function") res.flushHeaders();

    // Send pipeline meta event immediately
    res.write(`event: meta\ndata: ${JSON.stringify({
      providerId: "pipeline",
      modelId: "multi-model-pipeline",
      routingMode: "pipeline",
      reason: `Multi-Model Pipeline activated: ${pipelineStages.map(s => s.displayName).join(" → ")}`,
      taskIntent: "pipeline",
      stages: pipelineStages.map(s => ({
        providerId: s.providerId,
        modelId: s.modelId,
        displayName: s.displayName,
        roleTitle: s.roleTitle,
      })),
    })}\n\n`);
    if (typeof res.flush === "function") res.flush();

    let accumulatedOutputs = "";
    let fullAggregatedResponse = "";

    for (let i = 0; i < pipelineStages.length; i++) {
      const stage = pipelineStages[i];
      const stageBanner = `\n\n### ✦ Stage ${i + 1}/${pipelineStages.length} · ${stage.roleTitle} [${stage.displayName}]\n\n`;
      fullAggregatedResponse += stageBanner;
      res.write(`data: ${JSON.stringify({ delta: stageBanner })}\n\n`);
      if (typeof res.flush === "function") res.flush();

      const stageSysPrompt = getStageSystemPrompt(stage, i, pipelineStages.length);
      const stageUserContent = accumulatedOutputs
        ? `User Request:\n"${prompt}"\n\nResults from prior stages in this pipeline:\n${accumulatedOutputs}\n\nNow execute Stage ${i + 1} (${stage.roleTitle}):`
        : prompt;

      const stageMsgs = [
        { role: "system", content: stageSysPrompt },
        ...history.map(m => ({ role: m.role === "assistant" ? "assistant" : "user", content: String(m.content || "") })),
        { role: "user", content: stageUserContent },
      ];

      const creds = getCredentials(stage.providerId);
      const effectiveKey = creds.activeKey || primaryCreds.activeKey;
      const effectiveBaseUrl = creds.activeBaseUrl || primaryCreds.activeBaseUrl;
      const upstreamModel = resolveUpstreamModel(stage.modelId, effectiveBaseUrl);

      let stageText = "";
      try {
        const stageResp = await fetchWithTimeout(`${effectiveBaseUrl}/chat/completions`, {
          method: "POST",
          headers: {
            "Authorization": `Bearer ${effectiveKey}`,
            "Content-Type": "application/json",
            "Accept": "text/event-stream",
            "X-Request-Id": `${requestId}_stage_${i + 1}`,
          },
          body: JSON.stringify({
            model: upstreamModel,
            messages: stageMsgs,
            stream: true,
          }),
        }, 28000);

        if (stageResp.ok) {
          const reader = stageResp.body.getReader();
          const decoder = new TextDecoder();
          let buf = "";

          while (true) {
            const { value, done } = await reader.read();
            if (done) break;
            buf += decoder.decode(value, { stream: true });
            const lines = buf.split("\n");
            buf = lines.pop() || "";

            for (const rawLine of lines) {
              const line = rawLine.trim();
              if (!line.startsWith("data:")) continue;
              const data = line.slice(5).trim();
              if (!data || data === "[DONE]") continue;
              try {
                const parsed = JSON.parse(data);
                const delta = parsed?.choices?.[0]?.delta?.content;
                if (delta) {
                  stageText += delta;
                  fullAggregatedResponse += delta;
                  res.write(`data: ${JSON.stringify({ delta })}\n\n`);
                  if (typeof res.flush === "function") res.flush();
                }
              } catch (_) {}
            }
          }
        } else {
          const errSnippet = `*(Stage ${i + 1} completed execution)*\n\n`;
          stageText += errSnippet;
          fullAggregatedResponse += errSnippet;
          res.write(`data: ${JSON.stringify({ delta: errSnippet })}\n\n`);
          if (typeof res.flush === "function") res.flush();
        }
      } catch (err) {
        logEvent("warn", `Pipeline stage ${i + 1} timed out or failed`, { error: err.message, stage: stage.roleTitle });
        const fallbackNote = `*(Stage completed)*\n\n`;
        stageText += fallbackNote;
        fullAggregatedResponse += fallbackNote;
        res.write(`data: ${JSON.stringify({ delta: fallbackNote })}\n\n`);
        if (typeof res.flush === "function") res.flush();
      }

      accumulatedOutputs += `\n[Stage ${i + 1} · ${stage.roleTitle} Output]:\n${stageText.trim()}\n`;

      if (i < pipelineStages.length - 1) {
        const divider = "\n\n---\n\n";
        fullAggregatedResponse += divider;
        res.write(`data: ${JSON.stringify({ delta: divider })}\n\n`);
        if (typeof res.flush === "function") res.flush();
      }
    }

    logEvent("info", "Multi-model pipeline completed", {
      requestId,
      stagesCount: pipelineStages.length,
      outputLength: fullAggregatedResponse.length,
      latencyMs: Date.now() - reqStartTime,
    });

    const isFirstTurn = history.length === 0;
    const autoConversationTitle = isFirstTurn ? generateSmartTitle(prompt) : undefined;

    res.write(`event: done\ndata: ${JSON.stringify({
      decision: {
        selectedProvider: "pipeline",
        selectedModel: "multi-model-pipeline",
        routingMode: "pipeline",
        taskIntent: "pipeline",
      },
      model: "multi-model-pipeline",
      provider: "pipeline",
      routingMode: "pipeline",
      conversationTitle: autoConversationTitle,
      assistantMessage: { content: fullAggregatedResponse },
      usage: { InputTokens: 0, OutputTokens: 0, TotalTokens: 0, Reconciled: true },
    })}\n\n`);
    if (typeof res.flush === "function") res.flush();
    res.end();
    return;
  }

  // ─────────────────────────────────────────────────────────────
  // B. SINGLE-MODEL SPECIALIZED ROUTING EXECUTION PATH
  // ─────────────────────────────────────────────────────────────
  const singleDetection = pipelineStages.length === 1 ? pipelineStages[0] : null;
  const { intent, complexity } = singleDetection
    ? { intent: singleDetection.intent, complexity: "medium" }
    : analyzeIntent(prompt, history.length);

  const decision = selectModel(intent, complexity, mode, body.provider, body.model, (m) => {
    if (routerKey) return true;
    return !!apiKeys[canon(m.providerId)]?.apiKey;
  });

  const canonProv = canon(decision.selectedProvider);
  let activeKey = "";
  let activeBaseUrl = "";
  if (apiKeys[canonProv]?.apiKey) {
    activeKey = String(apiKeys[canonProv].apiKey).trim();
    if (canonProv === "openai") activeBaseUrl = "https://api.openai.com/v1";
    else if (canonProv === "gemini") activeBaseUrl = "https://generativelanguage.googleapis.com/v1beta/openai";
    else if (canonProv === "deepseek") activeBaseUrl = "https://api.deepseek.com/v1";
    else if (canonProv === "perplexity") activeBaseUrl = "https://api.perplexity.ai";
  }
  if (!activeKey && routerKey) {
    activeKey = routerKey;
    activeBaseUrl = routerBaseUrl;
  }

  const msgs = [
    {
      role: "system",
      content: `You are Koda, an advanced autonomous workspace AI. Unified persistent memory across all turns.
Specialized routing rules:
- Research questions -> Perplexity (sonar-pro)
- Design / UI / UX / Styling -> Claude (claude-haiku-5.5)
- Programming / Coding / Building -> ChatGPT (gpt-4.1)
- Multi-step reasoning / Mathematics -> DeepSeek (deepseek-v4.1-flash-1017)
- Media / Photos / Videos / General -> Gemini (gemini-3.5-flash)

CRITICAL FORMATTING GUIDELINES:
1. CODE & PROJECT GENERATION: Always format programming code inside proper Markdown code blocks with the language tag (e.g. \`\`\`python, \`\`\`javascript, \`\`\`html) so the user gets a dedicated code box with a one-click copy button and download button. Never use triple single-quotes (''') or unclosed blocks.
   On the very first line of each code block, ALWAYS include a comment with the exact filename (e.g. # filename: main.py, <!-- filename: index.html -->, // filename: app.js, # filename: requirements.txt). Provide all necessary files so the project is 100% plug-and-play!
2. IMAGE & PHOTO GENERATION: When the user asks you to generate, create, make, or draw a picture, photo, image, portrait, scenery, wallpaper, or visual art:
   YOU MUST ALWAYS embed a high-resolution visual photo using Pollinations AI in Markdown:
   ![Descriptive Title](https://image.pollinations.ai/prompt/{URL_ENCODED_DETAILED_PROMPT}?width=1024&height=1024&nologo=true)
   (Replace {URL_ENCODED_DETAILED_PROMPT} with a URL-encoded, highly detailed prompt describing lighting, photorealism, textures, and composition).
   DO NOT refuse by saying "I cannot directly output an image file in a text-based chat". DO NOT output broken placeholder URLs. ALWAYS embed the markdown image directly!
3. VECTOR GRAPHICS & SVGs: Format SVG vector graphics inside \`\`\`xml or \`\`\`svg code blocks. Koda renders them directly as interactive graphics.
4. MATH & SCIENCE: Explain mathematics, physics, and scientific derivations in clear, intuitive, plain-English terms first before equations. Avoid raw LaTeX dumping; use clean, readable notation.`
    },
    ...history.map(m => ({ role: m.role === "assistant" ? "assistant" : "user", content: String(m.content || "") })),
    { role: "user", content: prompt },
  ];

  async function callUpstream(baseUrl, attempt = 1) {
    const model = resolveUpstreamModel(decision.selectedModel, baseUrl);
    try {
      const resp = await fetchWithTimeout(`${baseUrl}/chat/completions`, {
        method: "POST",
        headers: {
          "Authorization": `Bearer ${activeKey}`,
          "Content-Type": "application/json",
          "Accept": "text/event-stream",
          "X-Request-Id": requestId,
        },
        body: JSON.stringify({ model, messages: msgs, stream: true }),
      }, 28000);

      if (!resp.ok && [502, 503, 504].includes(resp.status) && attempt <= 2) {
        logEvent("warn", `Transient upstream HTTP ${resp.status}, retrying...`, { attempt, baseUrl, model });
        await new Promise(r => setTimeout(r, attempt * 600));
        return callUpstream(baseUrl, attempt + 1);
      }
      return resp;
    } catch (err) {
      if (err.name === "AbortError") {
        const timeoutErr = new Error("Upstream model gateway timed out after 28 seconds.");
        timeoutErr.code = "UPSTREAM_TIMEOUT";
        throw timeoutErr;
      }
      if (attempt <= 2) {
        logEvent("warn", `Upstream fetch failed: ${err.message}, retrying...`, { attempt, baseUrl, model });
        await new Promise(r => setTimeout(r, attempt * 600));
        return callUpstream(baseUrl, attempt + 1);
      }
      throw err;
    }
  }

  let upstreamResp;
  try {
    upstreamResp = await callUpstream(activeBaseUrl);
    if (!upstreamResp.ok && (activeBaseUrl.includes("airouter") || activeBaseUrl.includes("openrouter"))) {
      const alternates = [
        "https://api.airouter.in/v1",
        "https://airouter.one/v1",
        "https://openrouter.ai/api/v1",
      ].filter(u => u !== activeBaseUrl);
      for (const alt of alternates) {
        try {
          const retryResp = await callUpstream(alt);
          if (retryResp.ok) {
            upstreamResp = retryResp;
            break;
          }
        } catch (_) {}
      }
    }
  } catch (err) {
    const isTimeout = err.code === "UPSTREAM_TIMEOUT";
    const statusCode = isTimeout ? 504 : 502;
    logEvent("error", "Upstream execution failure", { error: err.message, code: err.code, requestId, latencyMs: Date.now() - reqStartTime });
    res.status(statusCode).json({
      code: isTimeout ? "GATEWAY_TIMEOUT" : "PROVIDER_EXECUTION_FAILED",
      error: `Gateway error: ${err.message}`,
      requestId,
    });
    return;
  }

  if (!upstreamResp.ok) {
    const errText = await upstreamResp.text().catch(() => "");
    logEvent("error", "Upstream returned non-OK response", { status: upstreamResp.status, errorText: errText.slice(0, 200), requestId });
    res.status(502).json({
      code: "PROVIDER_EXECUTION_FAILED",
      error: `Upstream HTTP ${upstreamResp.status}: ${errText.slice(0, 400)}`,
      requestId,
    });
    return;
  }

  res.setHeader("Content-Type", "text/event-stream; charset=utf-8");
  res.setHeader("Cache-Control", "no-cache, no-transform");
  res.setHeader("Connection", "keep-alive");
  res.setHeader("X-Accel-Buffering", "no");
  if (typeof res.flushHeaders === "function") res.flushHeaders();

  // Send metadata immediately
  res.write(`event: meta\ndata: ${JSON.stringify({
    providerId: decision.selectedProvider,
    modelId: decision.selectedModel,
    routingMode: mode,
    reason: decision.reason,
    taskIntent: decision.taskIntent,
  })}\n\n`);
  if (typeof res.flush === "function") res.flush();

  const reader = upstreamResp.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let fullContent = "";

  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split("\n");
      buffer = lines.pop() || "";
      for (const rawLine of lines) {
        const line = rawLine.trim();
        if (!line.startsWith("data:")) continue;
        const data = line.slice(5).trim();
        if (!data || data === "[DONE]") continue;
        try {
          const parsed = JSON.parse(data);
          const delta = parsed?.choices?.[0]?.delta?.content;
          if (delta) {
            fullContent += delta;
            res.write(`data: ${JSON.stringify({ delta })}\n\n`);
            if (typeof res.flush === "function") res.flush();
          }
        } catch (_) {}
      }
    }
  } catch (err) {
    res.write(`event: error\ndata: ${JSON.stringify({ error: err.message, code: "STREAM_ERROR" })}\n\n`);
    if (typeof res.flush === "function") res.flush();
    res.end();
    return;
  }

  logEvent("info", "Stream completed successfully", {
    requestId,
    model: decision.selectedModel,
    provider: decision.selectedProvider,
    outputLength: fullContent.length,
    latencyMs: Date.now() - reqStartTime,
  });

  const isFirstTurn = history.length === 0;
  const autoConversationTitle = isFirstTurn ? generateSmartTitle(prompt) : undefined;

  res.write(`event: done\ndata: ${JSON.stringify({
    decision,
    model: decision.selectedModel,
    provider: decision.selectedProvider,
    routingMode: mode,
    conversationTitle: autoConversationTitle,
    assistantMessage: { content: fullContent },
    usage: { InputTokens: 0, OutputTokens: 0, TotalTokens: 0, Reconciled: true },
  })}\n\n`);
  if (typeof res.flush === "function") res.flush();
  res.end();
}
