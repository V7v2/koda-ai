# Koda Public Launch Plan

## 1. Product Positioning

**Product Name:** Koda  
**Tagline:** *"Your AI providers. One intelligence workspace."*

Koda is an open-source, multi-provider AI workspace built on a fast, minimal Go backend. Users bring their own API credentials for OpenAI, Anthropic, Google Gemini (and compatible providers) and collaborate across models in a single workspace—with **Koda Council** for parallel multi-model responses and cross-model critique, plus persistent projects and shared context.

Koda does not own or train models. Providers run inference; Koda provides the workspace, routing, comparison, and project context.

---

## 2. Target Audiences (First 10–20 Genuine Users)

1. **Developers** who already pay for OpenAI, Anthropic, and/or Gemini API keys and want one fast workspace instead of 3 browser tabs.
2. **Indie hackers** comparing model outputs side by side for prompts, architecture, and copywriting.
3. **AI enthusiasts** who enjoy running parallel prompts and cross-model critique (Koda Council).
4. **Students & researchers** needing persistent projects with shared context across models.
5. **Open-source contributors** looking for a clean, self-hostable Go + web AI workspace.

---

## 3. Launch Description (Short)

Koda is an open-source, multi-provider AI workspace: bring your own API keys for OpenAI, Anthropic, and Gemini, run prompts in parallel with **Koda Council**, critique one model's answer with another, and keep persistent project context across providers. Fast single-binary Go backend, embedded web UI, PostgreSQL-ready.

---

## 4. Announcement Drafts (DO NOT PUBLISH WITHOUT FOUNDER APPROVAL)

### GitHub Release / README Announcement
> **Koda v0.1.0 Public Prototype — Your AI providers. One intelligence workspace.**
>
> Koda is an open-source, self-hostable workspace for people who use multiple AI models.
> - Bring your own API keys (OpenAI, Anthropic, Gemini, and more)
> - **Koda Council**: send one prompt to multiple models in parallel and compare responses side by side
> - **Cross-model critique**: ask one model to evaluate another's answer
> - **Persistent projects & shared context**: switch providers without losing your project instructions
> - Single Go binary with embedded web UI + optional PostgreSQL persistence
>
> Feedback and issues welcome!

### X (Twitter) Draft
> Built **Koda**: an open-source AI workspace where you bring your own API keys.
>
> One prompt -> multiple models in parallel (**Koda Council**), side-by-side comparison, cross-model critique, and shared project context across OpenAI, Anthropic, and Gemini.
>
> Single Go binary. Self-hostable. No lock-in.
>
> Repo: [PUBLIC_REPO_URL]
> Live demo: [DEPLOYMENT_URL]

### LinkedIn Draft
> Today I'm sharing the first public prototype of **Koda** — an open-source, multi-provider AI workspace.
>
> Most of us bounce between different tabs and chats depending on which model we need. Koda puts your own API keys (OpenAI, Anthropic, Gemini) in one minimal workspace:
> - Parallel responses & side-by-side comparison with **Koda Council**
> - Cross-model critique to double-check important answers
> - Persistent projects with shared context across providers
>
> Built with a lightweight Go backend and ready for local or cloud deployment. Would love feedback from the first 10–20 developers who try it: [PUBLIC_REPO_URL]

### Reddit Draft (e.g., r/LocalLLaMA / r/opensource / r/webdev)
> **Title:** Koda — Open-source multi-provider AI workspace in Go (BYO API keys, parallel model comparison)
>
> I've been building **Koda**, a lightweight open-source workspace for using OpenAI, Anthropic, and Gemini side by side with your own API keys.
>
> **What it does:**
> - Streaming multi-provider chat
> - **Koda Council**: run the same prompt across multiple models in parallel and compare outputs side by side
> - Cross-model critique
> - Persistent projects & shared context across providers
> - Single Go binary (embedded frontend) + optional PostgreSQL
>
> It's still an early public prototype—I'd really appreciate honest feedback on UX, self-hosting setup, and what you'd want next.
> Repo: [PUBLIC_REPO_URL]

---

## 5. Initial User Acquisition & Feedback Strategy

1. Publish the clean `koda-ai` repository and deploy the public prototype.
2. Share directly with 5–10 developer friends / Discord communities who already use BYO API keys.
3. Post one concise demo thread on X and one feedback post on Reddit.
4. Collect feedback via GitHub Issues with three simple labels: `bug`, `ux`, `provider-request`.
5. Measure success on first 10–20 users:
   - Connected at least 1 real provider key
   - Ran at least 1 Koda Council session
   - Returned for a second conversation in a persistent project
