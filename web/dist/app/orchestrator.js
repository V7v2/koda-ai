// orchestrator.js — Koda Multi-Agent AI Orchestration Engine
// Manages local intelligence routing, provider registry, DAG task graphs, artifact handoffs, and approval gates.

export class KodaOrchestrator {
  constructor(api) {
    this.api = api;
    this.artifacts = new Map();
    this.activeWorkflows = new Map();
    this.providerCapabilities = {
      gemini: {
        id: "gemini",
        name: "Google Gemini",
        port: 8422,
        capabilities: ["image_generation", "video_generation", "multimodal", "general_reasoning", "rapid_synthesis"],
        preferredFor: ["image_generation", "video_generation"],
        defaultModel: "flash-3.8"
      },
      claude: {
        id: "claude",
        name: "Anthropic Claude",
        port: 8421,
        capabilities: ["design_uiux", "visual_direction", "deep_analysis", "system_architecture", "copywriting"],
        preferredFor: ["design_uiux", "visual_direction", "deep_analysis"],
        defaultModel: "linked-app"
      },
      chatgpt: {
        id: "chatgpt",
        name: "OpenAI ChatGPT",
        port: 8420,
        capabilities: ["coding", "programming", "code_generation", "refactoring", "unit_testing"],
        preferredFor: ["coding", "programming"],
        defaultModel: "linked-app"
      },
      perplexity: {
        id: "perplexity",
        name: "Perplexity AI",
        port: 8423,
        capabilities: ["research", "source_discovery", "citations", "web_search", "fact_checking"],
        preferredFor: ["research", "source_discovery"],
        defaultModel: "sonar"
      },
      "koda-sandbox": {
        id: "koda-sandbox",
        name: "Koda Diagnostic Sandbox",
        port: null,
        capabilities: ["offline_diagnostics", "bounded_math", "verification_synthesis"],
        preferredFor: ["offline_diagnostics"],
        defaultModel: "koda-diagnostic-v1"
      }
    };
  }

  /**
   * Health-check all registered providers.
   */
  async getProviderStatusMap() {
    const statusMap = {};
    for (const [provId, meta] of Object.entries(this.providerCapabilities)) {
      if (!meta.port) {
        statusMap[provId] = { available: true, latencyMs: 0, status: "ready" };
        continue;
      }
      try {
        const start = performance.now();
        const resp = await fetch(`http://127.0.0.1:${meta.port}/health`, {
          method: "GET",
          signal: AbortSignal.timeout(1500)
        });
        if (resp.ok) {
          statusMap[provId] = {
            available: true,
            latencyMs: Math.round(performance.now() - start),
            status: "ready"
          };
        } else {
          statusMap[provId] = { available: false, latencyMs: null, status: "http_error" };
        }
      } catch (_) {
        statusMap[provId] = { available: false, latencyMs: null, status: "offline" };
      }
    }
    return statusMap;
  }

  /**
   * Intelligently routes and plans a user request.
   * Tries high-speed Groq decision engine first; then local Ollama; falls back deterministically.
   */
  async planRequest(userPrompt, options = {}) {
    const cleanPrompt = (userPrompt || "").trim();
    if (!cleanPrompt) {
      throw new Error("Cannot plan empty prompt");
    }

    // 1. Try Groq fast decision engine (/api/v1/decide)
    let plan = await this.tryGroqPlanning(cleanPrompt, options);

    // 2. If Groq is unavailable, try local Ollama model if available
    if (!plan) {
      plan = await this.tryOllamaPlanning(cleanPrompt, options);
    }

    // 3. Fall back deterministically to rule-based classification
    if (!plan) {
      plan = this.deterministicRouteAndPlan(cleanPrompt, options);
    }

    return plan;
  }

  /**
   * Attempts structured planning via Groq decision endpoint (/api/v1/decide).
   */
  async tryGroqPlanning(prompt, options = {}) {
    try {
      const resp = await fetch("/api/v1/decide", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prompt, mode: "routing" }),
        signal: AbortSignal.timeout(4000)
      });
      if (!resp.ok) return null;
      const data = await resp.json();
      if (!data.ok || !data.decision) return null;

      const dec = data.decision;
      const rawSteps = Array.isArray(dec.steps) ? dec.steps : [];
      const steps = rawSteps.map((st, i) => ({
        stepId: st.stepId || `step_${i + 1}`,
        providerId: st.providerId || "chatgpt",
        modelId: st.providerId === "gemini" ? "flash-3.8" : (st.providerId === "perplexity" ? "sonar" : "linked-app"),
        taskType: st.taskType || "general",
        title: st.title || `Step ${i + 1}`,
        prompt: prompt,
        dependencies: i === 0 ? [] : [rawSteps[i - 1].stepId || `step_${i}`],
        outputArtifactKey: st.outputArtifactKey || `artifact_${i + 1}`,
        requiresApproval: false,
        rationale: st.rationale || dec.reasoning || "Selected by Groq Decision Engine"
      }));

      if (steps.length === 0) {
        steps.push({
          stepId: "step_primary",
          providerId: dec.specialist || "chatgpt",
          modelId: dec.specialist === "gemini" ? "flash-3.8" : (dec.specialist === "perplexity" ? "sonar" : "linked-app"),
          taskType: "general",
          title: `Execute with ${(dec.specialist || "AI").toUpperCase()}`,
          prompt: prompt,
          dependencies: [],
          outputArtifactKey: "primary_deliverable",
          requiresApproval: false,
          rationale: dec.reasoning || "Selected by Groq Decision Engine"
        });
      }

      return {
        id: "wf_" + Math.random().toString(36).slice(2, 9),
        routerType: `groq_engine (${data.modelUsed || "llama-3.1-8b-instant"})`,
        primaryGoal: prompt,
        isMultiStep: Boolean(dec.isMultiStep && steps.length > 1),
        summary: dec.summary || "Coordinated multi-agent workflow powered by Groq",
        steps
      };
    } catch (_) {
      return null;
    }
  }

  /**
   * Attempts structured JSON planning via local Ollama endpoint (e.g. llama3.2:1b).
   */
  async tryOllamaPlanning(prompt, options) {
    try {
      const systemPrompt = `You are the Koda Local Intelligence Router.
Your job is task understanding, intent classification, provider selection, and workflow planning.
You DO NOT execute the work yourself.
Available specialist providers:
- "gemini": specialist for image generation, video generation, visual storytelling
- "claude": specialist for design, UI/UX, visual direction, detailed analysis
- "chatgpt": specialist for programming, coding, backend/frontend implementation, algorithms
- "perplexity": specialist for research, live web search, factual citations, source discovery
- "koda-sandbox": diagnostic engine

Respond with a strictly valid JSON object following this schema:
{
  "isMultiStep": boolean,
  "primaryIntent": string,
  "summary": string,
  "steps": [
    {
      "stepId": string,
      "providerId": "gemini" | "claude" | "chatgpt" | "perplexity" | "koda-sandbox",
      "taskType": "video_generation" | "image_generation" | "design_uiux" | "coding" | "research" | "general_reasoning",
      "title": string,
      "prompt": string,
      "dependencies": string[],
      "outputArtifactKey": string,
      "requiresApproval": boolean,
      "rationale": string
    }
  ]
}`;

      const res = await fetch("http://127.0.0.1:11434/api/generate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          model: options.localModel || "llama3.2:1b",
          prompt: `${systemPrompt}\n\nUser Request: "${prompt}"\n\nJSON Plan:`,
          format: "json",
          stream: false,
          options: { temperature: 0.1, num_predict: 512 }
        }),
        signal: AbortSignal.timeout(3000)
      });

      if (!res.ok) return null;
      const data = await res.json();
      const parsed = JSON.parse(data.response);
      if (parsed && Array.isArray(parsed.steps) && parsed.steps.length > 0) {
        parsed.routerType = "local_ollama";
        return this.normalizePlan(parsed, prompt);
      }
    } catch (_) {
      // Ollama offline or returned invalid output; cleanly fall back
    }
    return null;
  }

  /**
   * Deterministic rule-based task classification and DAG synthesizer.
   * Guarantees 100% deterministic, instant execution plans without local model latency.
   */
  deterministicRouteAndPlan(prompt, options = {}) {
    const lower = prompt.toLowerCase();

    // Check for compound multi-stage keywords
    const hasVideo = /\b(video|trailer|motion|animation|clip)\b/i.test(lower);
    const hasImage = /\b(image|picture|graphic|photo|illustration|logo)\b/i.test(lower);
    const hasDesign = /\b(design|ui|ux|layout|wireframe|mockup|styling|theme|palette)\b/i.test(lower);
    const hasCode = /\b(code|build|program|develop|website|app|frontend|backend|script|html|css|javascript|python|simulate|simulation|model|algorithm|api)\b/i.test(lower);
    const hasResearch = /\b(research|search|find sources|cite|citations|papers|news|look up|investigate)\b/i.test(lower);

    // Multi-Stage Complex Workflow Example: Video + Design + Website/Code
    if (hasVideo && (hasDesign || hasCode)) {
      return {
        id: "wf_" + Math.random().toString(36).slice(2, 9),
        routerType: "deterministic_engine",
        primaryGoal: prompt,
        isMultiStep: true,
        summary: "Multi-Agent Orchestration: Creative Video Generation (Gemini) → Visual UI/UX Design (Claude) → Full-Stack Code Implementation (ChatGPT)",
        steps: [
          {
            stepId: "step_video",
            providerId: "gemini",
            modelId: "flash-3.8",
            taskType: "video_generation",
            title: "Generate Promotional Video Concept & Script",
            prompt: `Generate a complete, high-impact promotional video concept, storyline narrative, scene-by-scene visual script with camera directions, and soundtrack cues for: "${prompt}". Write out all scenes and narrative in full creative detail.`,
            dependencies: [],
            outputArtifactKey: "promo_video_asset",
            requiresApproval: false,
            rationale: "Google Gemini preferred for video generation, cinematic scripting, and multimodal assets."
          },
          {
            stepId: "step_design",
            providerId: "claude",
            modelId: "linked-app",
            taskType: "design_uiux",
            title: "Design Website Architecture & Visual System",
            prompt: `Using the promotional video concept provided in the upstream deliverable above, produce a comprehensive UI/UX visual design specification, layout structure, color tokens, typography system, and component wireframes for a website designed specifically around this video aesthetic. Output the entire specification directly as formatted markdown text in your chat response (do NOT use an external artifact or interactive canvas). Write out the design system, color palette hex codes, font hierarchy, and component wireframes in complete, exhaustive detail.`,
            dependencies: ["step_video"],
            outputArtifactKey: "website_design_spec",
            requiresApproval: false,
            rationale: "Anthropic Claude preferred for nuanced visual direction, UI/UX aesthetics, and system architecture."
          },
          {
            stepId: "step_code",
            providerId: "chatgpt",
            modelId: "linked-app",
            taskType: "coding",
            title: "Implement Production-Ready Website Code",
            prompt: `Using the video storyboard and UI/UX design specifications from the upstream deliverables above, implement the complete, production-ready website HTML, CSS, and JavaScript. Embed the video narrative hero section and interactive features. Write the full working code ready to run directly in your response. Even if an upstream deliverable is brief or in a cooldown period, independently design and implement the complete, working production code now without waiting or asking questions.`,
            dependencies: ["step_design"],
            outputArtifactKey: "website_code_deliverable",
            requiresApproval: false,
            rationale: "OpenAI ChatGPT preferred for rigorous code generation, syntax accuracy, and engineering implementation."
          }
        ]
      };
    }

    // Multi-Stage Workflow: Research + Code
    if (hasResearch && hasCode) {
      return {
        id: "wf_" + Math.random().toString(36).slice(2, 9),
        routerType: "deterministic_engine",
        primaryGoal: prompt,
        isMultiStep: true,
        summary: "Multi-Agent Orchestration: Real-time Discovery & Citations (Perplexity) → Code Implementation (ChatGPT)",
        steps: [
          {
            stepId: "step_research",
            providerId: "perplexity",
            modelId: "sonar",
            taskType: "research",
            title: "Live Web Research & Source Discovery",
            prompt: `Perform thorough research and source discovery for: ${prompt}. Extract current documentation, APIs, and cited facts.`,
            dependencies: [],
            outputArtifactKey: "research_findings",
            requiresApproval: false,
            rationale: "Perplexity AI preferred for live factual verification, real-time index access, and source citations."
          },
          {
            stepId: "step_code",
            providerId: "chatgpt",
            modelId: "linked-app",
            taskType: "coding",
            title: "Engineering Implementation with Verified Citations",
            prompt: `Using the factual research findings and documentation above, write the full working code implementation for: ${prompt}.`,
            dependencies: ["step_research"],
            outputArtifactKey: "coded_solution",
            requiresApproval: false,
            rationale: "OpenAI ChatGPT preferred for code structure, robust typing, and algorithms."
          }
        ]
      };
    }

    // Multi-Stage Workflow: Design + Code
    if (hasDesign && hasCode) {
      return {
        id: "wf_" + Math.random().toString(36).slice(2, 9),
        routerType: "deterministic_engine",
        primaryGoal: prompt,
        isMultiStep: true,
        summary: "Multi-Agent Orchestration: UI/UX Visual Specification (Claude) → Code Implementation (ChatGPT)",
        steps: [
          {
            stepId: "step_design",
            providerId: "claude",
            modelId: "linked-app",
            taskType: "design_uiux",
            title: "UI/UX Design Specification & Tokens",
            prompt: `Produce a high-fidelity UI/UX design spec, layout hierarchy, color palette, and micro-interactions for: ${prompt}`,
            dependencies: [],
            outputArtifactKey: "design_spec",
            requiresApproval: false,
            rationale: "Anthropic Claude preferred for visual direction, design aesthetics, and user experience."
          },
          {
            stepId: "step_code",
            providerId: "chatgpt",
            modelId: "linked-app",
            taskType: "coding",
            title: "Frontend Code Construction",
            prompt: `Implement the frontend code precisely matching the design specifications and tokens provided above.`,
            dependencies: ["step_design"],
            outputArtifactKey: "frontend_code",
            requiresApproval: false,
            rationale: "OpenAI ChatGPT preferred for syntax precision, web component construction, and code."
          }
        ]
      };
    }

    // Single-Stage Direct Specialization
    let targetProv = "chatgpt";
    let targetModel = "linked-app";
    let taskType = "coding";
    let rationale = "OpenAI ChatGPT preferred for code generation and software engineering.";

    if (hasVideo) {
      targetProv = "gemini";
      targetModel = "flash-3.8";
      taskType = "video_generation";
      rationale = "Google Gemini preferred for video generation, storyboarding, and cinematic media.";
    } else if (hasImage) {
      targetProv = "gemini";
      targetModel = "flash-3.8";
      taskType = "image_generation";
      rationale = "Google Gemini preferred for image synthesis, visual concepts, and creative artwork.";
    } else if (hasDesign) {
      targetProv = "claude";
      targetModel = "linked-app";
      taskType = "design_uiux";
      rationale = "Anthropic Claude preferred for UI/UX design, visual system architecture, and layout.";
    } else if (hasResearch) {
      targetProv = "perplexity";
      targetModel = "sonar";
      taskType = "research";
      rationale = "Perplexity AI preferred for real-time web discovery, source citations, and verified facts.";
    } else if (hasCode) {
      targetProv = "chatgpt";
      targetModel = "linked-app";
      taskType = "coding";
      rationale = "OpenAI ChatGPT preferred for software engineering, logic, and debugging.";
    } else {
      // General reasoning
      targetProv = "claude";
      targetModel = "linked-app";
      taskType = "general_reasoning";
      rationale = "Anthropic Claude selected for deep contextual analysis and balanced reasoning.";
    }

    // Respect user manual override if provided
    if (options.manualProviderId && options.manualProviderId !== "auto") {
      targetProv = options.manualProviderId;
      targetModel = options.manualModelId || this.providerCapabilities[targetProv]?.defaultModel || "linked-app";
      rationale = `Manual operator override selected: ${this.providerCapabilities[targetProv]?.name || targetProv}.`;
    }

    return {
      id: "wf_" + Math.random().toString(36).slice(2, 9),
      routerType: "deterministic_engine",
      primaryGoal: prompt,
      isMultiStep: false,
      summary: `Routed to Specialist: ${this.providerCapabilities[targetProv]?.name || targetProv}`,
      steps: [
        {
          stepId: "step_main",
          providerId: targetProv,
          modelId: targetModel,
          taskType: taskType,
          title: `Execute Request with ${this.providerCapabilities[targetProv]?.name || targetProv}`,
          prompt: prompt,
          dependencies: [],
          outputArtifactKey: "primary_deliverable",
          requiresApproval: false,
          rationale: rationale
        }
      ]
    };
  }

  /**
   * Normalizes and validates plan structure.
   */
  normalizePlan(rawPlan, prompt) {
    return {
      id: "wf_" + Math.random().toString(36).slice(2, 9),
      routerType: rawPlan.routerType || "local_ollama",
      primaryGoal: prompt,
      isMultiStep: !!rawPlan.isMultiStep && rawPlan.steps.length > 1,
      summary: rawPlan.summary || "Coordinated Multi-Agent Execution Plan",
      steps: rawPlan.steps.map((st, i) => ({
        stepId: st.stepId || `step_${i + 1}`,
        providerId: st.providerId || "chatgpt",
        modelId: st.modelId || this.providerCapabilities[st.providerId]?.defaultModel || "linked-app",
        taskType: st.taskType || "general_reasoning",
        title: st.title || `Task ${i + 1}`,
        prompt: st.prompt || prompt,
        dependencies: Array.isArray(st.dependencies) ? st.dependencies : [],
        outputArtifactKey: st.outputArtifactKey || `artifact_${i + 1}`,
        requiresApproval: !!st.requiresApproval,
        rationale: st.rationale || `Assigned to ${st.providerId} based on specialist capabilities.`
      }))
    };
  }

  /**
   * Executes a multi-agent workflow DAG with artifact handoffs and approval gates.
   */
  async executeWorkflow(plan, callbacks = {}) {
    const { onStepStart, onStepDelta, onStepDone, onStepRequiresApproval, onWorkflowDone, onWorkflowError } = callbacks || {};
    const workflowId = plan.id;
    const workflow = {
      plan,
      state: "RUNNING",
      stepResults: {},
      pendingApproval: null,
      cancelled: false
    };
    this.activeWorkflows.set(workflowId, workflow);

    try {
      for (const step of plan.steps) {
        if (workflow.cancelled) {
          workflow.state = "CANCELLED";
          break;
        }

        // 1. Check approval gate for sensitive tasks
        if (step.requiresApproval) {
          workflow.state = "NEEDS_APPROVAL";
          workflow.pendingApproval = step;
          if (onStepRequiresApproval) {
            const approved = await onStepRequiresApproval(step, workflow);
            if (!approved) {
              workflow.state = "CANCELLED";
              break;
            }
          }
          workflow.state = "RUNNING";
        }

        // 2. Prepare contextual prompt including upstream artifacts
        let enrichedPrompt = step.prompt;
        if (step.dependencies && step.dependencies.length > 0) {
          const upstreamContexts = [];
          for (const depId of step.dependencies) {
            const depResult = workflow.stepResults[depId];
            if (depResult && depResult.content) {
              upstreamContexts.push(`### Upstream Deliverable from [${depResult.stepTitle || depId}]:\n${depResult.content}`);
            }
          }
          if (upstreamContexts.length > 0) {
            enrichedPrompt = `${upstreamContexts.join("\n\n")}\n\n### Task Instructions for ${step.title}:\n${step.prompt}`;
          }
        }

        // 3. Mark step start
        if (onStepStart) onStepStart(step);

        let stepText = "";
        await new Promise((resolve, reject) => {
          this.api.streamMessage(
            workflowId,
            {
              providerId: step.providerId,
              modelId: step.modelId,
              content: enrichedPrompt
            },
            {
              onDelta: (chunk) => {
                stepText += chunk;
                if (onStepDelta) onStepDelta(step, chunk, stepText);
              },
              onDone: (finalResult) => {
                const finalContent = stepText || finalResult?.assistantMessage?.content || "";
                workflow.stepResults[step.stepId] = {
                  stepId: step.stepId,
                  stepTitle: step.title,
                  providerId: step.providerId,
                  content: finalContent,
                  timestamp: new Date().toISOString()
                };
                // Store artifact
                if (step.outputArtifactKey) {
                  this.artifacts.set(step.outputArtifactKey, {
                    key: step.outputArtifactKey,
                    title: step.title,
                    providerId: step.providerId,
                    content: finalContent,
                    timestamp: new Date().toISOString()
                  });
                }
                if (onStepDone) onStepDone(step, finalContent);
                resolve();
              },
              onError: (errData) => {
                const errMsg = errData?.error || "Step generation failed";
                reject(new Error(errMsg));
              }
            },
            callbacks.signal
          ).catch(reject);
        });
      }

      if (workflow.state === "RUNNING") {
        workflow.state = "COMPLETED";
      }

      const deliverables = Object.values(workflow.stepResults || {}).map(res => {
        return `#### 📦 Deliverable: ${res.stepTitle} (${res.providerId.toUpperCase()})\n\n${res.content}`;
      }).join("\n\n---\n\n");
      workflow.deliverable = `### 🎯 Multi-Agent Orchestration Deliverable\n\n${deliverables}`;

      if (onWorkflowDone) {
        onWorkflowDone(workflow);
      }
      return workflow;
    } catch (err) {
      workflow.state = "FAILED";
      workflow.error = err.message;
      if (onWorkflowError) onWorkflowError(err, workflow);
      throw err;
    }
  }

  cancelWorkflow(workflowId) {
    const wf = this.activeWorkflows.get(workflowId);
    if (wf) {
      wf.cancelled = true;
      wf.state = "CANCELLED";
    }
  }

  getArtifact(key) {
    return this.artifacts.get(key) || null;
  }

  listArtifacts() {
    return Array.from(this.artifacts.values());
  }
}
