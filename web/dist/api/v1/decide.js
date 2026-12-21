// Vercel Serverless Endpoint: /api/v1/decide
// Powered by Groq fast inference (targeting llama-3.1-8b-instant with resilient fallback)
// Returns structured routing decisions and explanations for Koda's Multi-Agent Engine.

import fs from "fs";
import path from "path";

function getGroqApiKey() {
  if (process.env.GROQ_API_KEY) {
    return process.env.GROQ_API_KEY.trim();
  }
  try {
    const envPath = path.resolve(process.cwd(), ".env");
    if (fs.existsSync(envPath)) {
      const content = fs.readFileSync(envPath, "utf-8");
      const match = content.match(/GROQ_API_KEY=(.*)/);
      if (match && match[1]) {
        return match[1].trim();
      }
    }
  } catch (_) {}
  return "";
}

export default async function handler(req, res) {
  res.setHeader("Access-Control-Allow-Origin", "*");
  res.setHeader("Access-Control-Allow-Methods", "POST, GET, OPTIONS");
  res.setHeader("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Koda-Session-Token");

  if (req.method === "OPTIONS") {
    return res.status(204).end();
  }

  if (req.method !== "POST") {
    return res.status(405).json({ ok: false, error: "Method not allowed. Use POST." });
  }

  const { prompt, mode = "routing" } = req.body || {};
  if (!prompt || typeof prompt !== "string" || !prompt.trim()) {
    return res.status(400).json({ ok: false, error: "Missing or invalid prompt in request body." });
  }

  const apiKey = getGroqApiKey();
  if (!apiKey) {
    return res.status(500).json({
      ok: false,
      error: "GROQ_API_KEY is not configured in server environment or .env file."
    });
  }

  const systemPrompt = `You are Koda's AI Orchestration and Decision Engine.
Your job is task understanding, intent classification, provider selection, and workflow planning.
You coordinate specialized frontier AI providers:
- "gemini": Specialist for promotional videos, cinematic scripts, 3D/video concepts, and image generation.
- "claude": Specialist for UI/UX design systems, visual direction, typography, palettes, and wireframes.
- "chatgpt": Specialist for code generation, software engineering, frontend/backend implementation, and debugging.
- "perplexity": Specialist for live web research, factual verification, source discovery, and citations.

For the given user request:
1. Determine if it requires a single specialist or a multi-agent sequence.
2. If multi-agent, break it down into sequential steps where each step produces a named artifact passed to the next.
3. Provide clear, enthusiastic reasoning for why each specialist was chosen.

Respond ONLY with valid, raw JSON (no markdown fences, no extra text):
{
  "summary": "Short 1-sentence summary of the execution plan",
  "isMultiStep": true or false,
  "specialist": "gemini" | "claude" | "chatgpt" | "perplexity",
  "reasoning": "Why this provider or workflow was selected",
  "steps": [
    {
      "stepId": "unique_string",
      "providerId": "gemini" | "claude" | "chatgpt" | "perplexity",
      "taskType": "video_generation" | "design_uiux" | "coding" | "research",
      "title": "Human readable title",
      "rationale": "Why this specialist was chosen for this step",
      "outputArtifactKey": "output_key_name"
    }
  ]
}`;

  // Candidate models: requested llama-3.1-8b-instant, with resilient fallbacks
  const candidateModels = ["llama-3.1-8b-instant", "openai/gpt-oss-20b", "qwen/qwen3.8-27b"];
  let lastError = null;

  for (const model of candidateModels) {
    try {
      const response = await fetch("https://api.groq.com/openai/v1/chat/completions", {
        method: "POST",
        headers: {
          "Authorization": `Bearer ${apiKey}`,
          "Content-Type": "application/json",
          "User-Agent": "Koda-Workspace/1.0"
        },
        body: JSON.stringify({
          model,
          messages: [
            { role: "system", content: systemPrompt },
            { role: "user", content: prompt }
          ],
          temperature: 0.1,
          response_format: { type: "json_object" }
        })
      });

      if (!response.ok) {
        const errBody = await response.text();
        lastError = `Groq API ${response.status} (${model}): ${errBody}`;
        continue; // Try next candidate model
      }

      const data = await response.json();
      const rawText = data.choices?.[0]?.message?.content || "{}";
      let decision = {};
      try {
        decision = JSON.parse(rawText);
      } catch (_) {
        decision = {
          summary: "Routing decision synthesized by Koda Groq Engine",
          raw: rawText
        };
      }

      return res.status(200).json({
        ok: true,
        modelUsed: model,
        decision,
        timestamp: Date.now()
      });
    } catch (err) {
      lastError = err.message;
    }
  }

  return res.status(502).json({
    ok: false,
    error: `Failed to query Groq models: ${lastError}`
  });
}
