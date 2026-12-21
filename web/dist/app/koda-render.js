// koda-render.js — Pure DOM renderer for Koda
// All UI is rendered here. Each section is a function that writes innerHTML.
// Call render() after any state change to reconcile.

import { getState, setState, updateTurn, participantLabel, accountLabel, showToast } from "./koda-store.js?v=20261114_auth_v12";
import { kodaAPI, resolveURL } from "./api.js?v=20261114_auth_v12";

// ─── Escape ───────────────────────────────────────────────────────────────────
function esc(str) {
  if (str == null) return "";
  return String(str)
    .replace(/&/g, "&amp;").replace(/</g, "&lt;")
    .replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
}

function fmt(n) {
  if (n == null) return "—";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

function fmtMicroPaiseINR(microPaise, preformatted) {
  if (preformatted) return `₹${preformatted}`;
  if (microPaise == null) return "—";
  const sign = microPaise < 0 ? "-" : "";
  const abs = Math.abs(Math.trunc(Number(microPaise) || 0));
  const paise = Math.floor(abs / 1000);
  const rupees = Math.floor(paise / 100);
  const rem = paise % 100;
  return `${sign}₹${rupees.toLocaleString("en-IN")}.${String(rem).padStart(2, "0")}`;
}

function inrInputToPaise(raw) {
  const s = String(raw || "").trim();
  if (!/^\d+(\.\d{1,2})?$/.test(s)) return 0;
  const parts = s.split(".");
  const rupees = parseInt(parts[0], 10) || 0;
  const paise = parts[1] ? parseInt(parts[1].padEnd(2, "0"), 10) : 0;
  return rupees * 100 + paise;
}

const _apiKeyDrafts = {};

// ─── Pure Vanilla JS ZIP Archive Creator (Method 0: Store, UTF-8 flag) ─────────
export function createZipBlob(files) {
  const textEncoder = new TextEncoder();
  const fileRecords = [];
  let offset = 0;

  const crcTable = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = (c & 1) ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1);
    crcTable[i] = c;
  }
  function crc32(buf) {
    let crc = 0xffffffff;
    for (let i = 0; i < buf.length; i++) crc = (crc >>> 8) ^ crcTable[(crc ^ buf[i]) & 0xff];
    return (crc ^ 0xffffffff) >>> 0;
  }

  const parts = [];

  for (const f of files) {
    const data = typeof f.content === "string" ? textEncoder.encode(f.content) : f.content;
    const nameBytes = textEncoder.encode(f.name);
    const crc = crc32(data);
    const size = data.length;

    const header = new Uint8Array(30 + nameBytes.length);
    const view = new DataView(header.buffer);
    view.setUint32(0, 0x04034b50, true);
    view.setUint16(4, 20, true);
    view.setUint16(6, 0x0800, true); // UTF-8 filename flag
    view.setUint16(8, 0, true);      // Method: Store (0)
    view.setUint16(10, 0, true);
    view.setUint16(12, 0, true);
    view.setUint32(14, crc, true);
    view.setUint32(18, size, true);
    view.setUint32(22, size, true);
    view.setUint16(26, nameBytes.length, true);
    view.setUint16(28, 0, true);
    header.set(nameBytes, 30);

    parts.push(header, data);
    fileRecords.push({ nameBytes, crc, size, offset });
    offset += header.length + data.length;
  }

  const centralDirStart = offset;
  let centralDirSize = 0;

  for (const r of fileRecords) {
    const cdHeader = new Uint8Array(46 + r.nameBytes.length);
    const view = new DataView(cdHeader.buffer);
    view.setUint32(0, 0x02014b50, true);
    view.setUint16(4, 20, true);
    view.setUint16(6, 20, true);
    view.setUint16(8, 0x0800, true); // UTF-8 filename flag
    view.setUint16(10, 0, true);
    view.setUint16(12, 0, true);
    view.setUint16(14, 0, true);
    view.setUint32(16, r.crc, true);
    view.setUint32(20, r.size, true);
    view.setUint32(24, r.size, true);
    view.setUint16(28, r.nameBytes.length, true);
    view.setUint16(30, 0, true);
    view.setUint16(32, 0, true);
    view.setUint16(34, 0, true);
    view.setUint16(36, 0, true);
    view.setUint32(38, 0, true);
    view.setUint32(42, r.offset, true);
    cdHeader.set(r.nameBytes, 46);

    parts.push(cdHeader);
    centralDirSize += cdHeader.length;
  }

  const eocd = new Uint8Array(22);
  const eocdView = new DataView(eocd.buffer);
  eocdView.setUint32(0, 0x06054b50, true);
  eocdView.setUint16(4, 0, true);
  eocdView.setUint16(6, 0, true);
  eocdView.setUint16(8, fileRecords.length, true);
  eocdView.setUint16(10, fileRecords.length, true);
  eocdView.setUint32(12, centralDirSize, true);
  eocdView.setUint32(16, centralDirStart, true);
  eocdView.setUint16(20, 0, true);
  parts.push(eocd);

  return new Blob(parts, { type: "application/zip" });
}

// ─── Intelligent Filename Inferencer ─────────────────────────────────────────
export function inferFilename(code, lang, index = 0) {
  const rawCode = String(code || "").trim();
  const lowerLang = String(lang || "").toLowerCase();

  // 1. Look for explicit filename in first 4 lines
  const firstLines = rawCode.split("\n").slice(0, 4).join("\n");
  const commentMatch = firstLines.match(/(?:#|\/\/|\/\*|<!--)\s*(?:filename:?|file:?)?\s*([a-zA-Z0-9_\-\.\/]+\.[a-zA-Z0-9]+)/i);
  if (commentMatch && commentMatch[1]) {
    const candidate = commentMatch[1].trim().split("/").pop();
    if (candidate && candidate.includes(".")) return candidate;
  }

  // 2. Language-specific intelligent defaults
  if (lowerLang === "python" || lowerLang === "py") {
    if (rawCode.includes("import pygame") || rawCode.includes("pygame.")) return index === 0 ? "main.py" : `game_${index + 1}.py`;
    if (rawCode.includes("FastAPI") || rawCode.includes("Flask")) return "app.py";
    return index === 0 ? "main.py" : `script_${index + 1}.py`;
  }
  if (lowerLang === "html") return index === 0 ? "index.html" : `page_${index + 1}.html`;
  if (lowerLang === "css") return index === 0 ? "styles.css" : `theme_${index + 1}.css`;
  if (lowerLang === "javascript" || lowerLang === "js") return index === 0 ? "app.js" : `script_${index + 1}.js`;
  if (lowerLang === "typescript" || lowerLang === "ts") return index === 0 ? "index.ts" : `module_${index + 1}.ts`;
  if (lowerLang === "jsx") return index === 0 ? "App.jsx" : `Component_${index + 1}.jsx`;
  if (lowerLang === "tsx") return index === 0 ? "App.tsx" : `Component_${index + 1}.tsx`;
  if (lowerLang === "json") {
    if (rawCode.includes('"name":') && rawCode.includes('"version":')) return "package.json";
    return index === 0 ? "data.json" : `config_${index + 1}.json`;
  }
  if (lowerLang === "bash" || lowerLang === "sh" || lowerLang === "shell") {
    if (rawCode.includes("pip install") || rawCode.includes("npm install")) return "setup.sh";
    return index === 0 ? "run.sh" : `script_${index + 1}.sh`;
  }
  if (lowerLang === "sql") return "schema.sql";
  if (lowerLang === "go" || lowerLang === "golang") return "main.go";
  if (lowerLang === "rust" || lowerLang === "rs") return "main.rs";
  if (lowerLang === "c") return "main.c";
  if (lowerLang === "cpp" || lowerLang === "c++") return "main.cpp";
  if (lowerLang === "java") return "Main.java";
  if (lowerLang === "svg" || lowerLang === "xml") return index === 0 ? "graphic.svg" : `asset_${index + 1}.svg`;
  if (lowerLang === "markdown" || lowerLang === "md") return "README.md";
  if (lowerLang === "yaml" || lowerLang === "yml") return "config.yaml";
  if (lowerLang === "dockerfile") return "Dockerfile";

  return `file_${index + 1}.txt`;
}

// ─── Math Formula Typography Formatter ───────────────────────────────────────
export function formatMathFormula(raw, isDisplay) {
  if (!raw) return "";
  let s = String(raw).trim();

  // Strip bounding delimiters
  s = s.replace(/^\\\(([\s\S]*)\\\)$/, "$1")
       .replace(/^\\\[([\s\S]*)\\\]$/, "$1")
       .replace(/^\$\$([\s\S]*)\$\$$/, "$1")
       .replace(/^\$([^$]*)\$$/, "$1").trim();

  // Decode standard HTML entities inside math formula
  s = s.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&").replace(/&#39;/g, "'").replace(/&quot;/g, '"');

  // Greek letters
  const greek = {
    alpha: "α", beta: "β", gamma: "γ", delta: "δ", epsilon: "ε", varepsilon: "ε",
    zeta: "ζ", eta: "η", theta: "θ", vartheta: "ϑ", iota: "ι", kappa: "κ",
    lambda: "λ", mu: "μ", nu: "ν", xi: "ξ", pi: "π", rho: "ρ", sigma: "σ",
    tau: "τ", upsilon: "υ", phi: "φ", varphi: "ϕ", chi: "χ", psi: "ψ", omega: "ω",
    Gamma: "Γ", Delta: "Δ", Theta: "Θ", Lambda: "Λ", Xi: "Ξ", Pi: "Π",
    Sigma: "Σ", Upsilon: "Υ", Phi: "Φ", Psi: "Ψ", Omega: "Ω"
  };
  for (const [k, v] of Object.entries(greek)) {
    s = s.replace(new RegExp(`\\\\${k}\\b`, "g"), v);
  }

  // Operators & relational symbols
  s = s.replace(/\\approx/g, "≈")
       .replace(/\\times/g, "×")
       .replace(/\\cdot/g, "·")
       .replace(/\\pm/g, "±")
       .replace(/\\mp/g, "∓")
       .replace(/\\div/g, "÷")
       .replace(/\\le(?:q)?\b/g, "≤")
       .replace(/\\ge(?:q)?\b/g, "≥")
       .replace(/\\neq\b/g, "≠")
       .replace(/\\equiv\b/g, "≡")
       .replace(/\\sim\b/g, "∼")
       .replace(/\\infty\b/g, "∞")
       .replace(/\\partial\b/g, "∂")
       .replace(/\\nabla\b/g, "∇")
       .replace(/\\(?:to|rightarrow)\b/g, "→")
       .replace(/\\leftarrow\b/g, "←")
       .replace(/\\implies\b/g, "⟹")
       .replace(/\\iff\b/g, "⟺")
       .replace(/\\in\b/g, "∈")
       .replace(/\\notin\b/g, "∉")
       .replace(/\\subset\b/g, "⊂")
       .replace(/\\subseteq\b/g, "⊆")
       .replace(/\\cup\b/g, "∪")
       .replace(/\\cap\b/g, "∩")
       .replace(/\\emptyset\b/g, "∅")
       .replace(/\\forall\b/g, "∀")
       .replace(/\\exists\b/g, "∃")
       .replace(/\\quad\b/g, "&nbsp;&nbsp;")
       .replace(/\\qquad\b/g, "&nbsp;&nbsp;&nbsp;&nbsp;")
       .replace(/\\,/g, "&nbsp;")
       .replace(/\\;/g, "&nbsp;")
       .replace(/\\!/g, "");

  // Fonts / wrappers
  s = s.replace(/\\(?:text|mathrm|mathbf|mathit|textbf)\{([^{}]+)\}/g, "$1");
  s = s.replace(/\\left\(/g, "(").replace(/\\right\)/g, ")")
       .replace(/\\left\[/g, "[").replace(/\\right\]/g, "]")
       .replace(/\\left\\\{/g, "{").replace(/\\right\\\}/g, "}")
       .replace(/\\\{/g, "{").replace(/\\\}/g, "}");

  // Integrals & sums
  s = s.replace(/\\int(?:_\{([^{}]+)\})?(?:\^\{([^{}]+)\})?/g, (_, sub, sup) => {
    let out = "∫";
    if (sub) out += `<sub>${sub}</sub>`;
    if (sup) out += `<sup>${sup}</sup>`;
    return out + " ";
  });
  s = s.replace(/\\sum(?:_\{([^{}]+)\})?(?:\^\{([^{}]+)\})?/g, (_, sub, sup) => {
    let out = "∑";
    if (sub) out += `<sub>${sub}</sub>`;
    if (sup) out += `<sup>${sup}</sup>`;
    return out + " ";
  });
  s = s.replace(/\\prod(?:_\{([^{}]+)\})?(?:\^\{([^{}]+)\})?/g, (_, sub, sup) => {
    let out = "∏";
    if (sub) out += `<sub>${sub}</sub>`;
    if (sup) out += `<sup>${sup}</sup>`;
    return out + " ";
  });
  s = s.replace(/\\lim(?:_\{([^{}]+)\})?/g, (_, sub) => {
    return sub ? `lim<sub>${sub}</sub> ` : "lim ";
  });

  // Vertical stacked fractions (nested pass)
  for (let p = 0; p < 3; p++) {
    s = s.replace(/\\frac\{([^{}]+)\}\{([^{}]+)\}/g, (_, num, den) => {
      return `<span class="math-fraction" style="display:inline-flex;flex-direction:column;vertical-align:middle;text-align:center;padding:0 3px;font-size:0.92em;line-height:1.05;"><span class="num" style="border-bottom:1px solid currentColor;padding-bottom:1px;">${num.trim()}</span><span class="den" style="padding-top:1px;">${den.trim()}</span></span>`;
    });
  }

  // Square roots
  s = s.replace(/\\sqrt\[([^\]]+)\]\{([^{}]+)\}/g, '<span style="white-space:nowrap;"><sup style="font-size:0.7em;">$1</sup>√( <span style="border-top:1px solid currentColor;padding-top:1px;">$2</span> )</span>');
  s = s.replace(/\\sqrt\{([^{}]+)\}/g, '<span style="white-space:nowrap;">√( <span style="border-top:1px solid currentColor;padding-top:1px;">$1</span> )</span>');

  // Exponents & Subscripts
  s = s.replace(/\^\{([^{}]+)\}/g, "<sup>$1</sup>");
  s = s.replace(/\^([0-9a-zA-Z\+\-]+)/g, "<sup>$1</sup>");
  s = s.replace(/_\{([^{}]+)\}/g, "<sub>$1</sub>");
  s = s.replace(/_([0-9a-zA-Z])/g, "<sub>$1</sub>");

  // Boxed final result with nested markup support
  s = s.replace(/\\boxed\{((?:[^{}]|<[^>]+>|\{[^{}]*\})*)\}/g, (_, inner) => {
    return `<div class="math-final-answer" style="display:inline-block;margin:10px 0;padding:8px 16px;background:rgba(96,165,250,0.12);border:1.5px solid rgba(96,165,250,0.5);border-radius:6px;box-shadow:0 2px 10px rgba(0,0,0,0.25);"><div style="font-size:10px;font-weight:700;color:#60a5fa;letter-spacing:0.06em;text-transform:uppercase;margin-bottom:3px;">Final Result</div><strong style="color:#f8fafc;font-family:var(--font-mono);font-size:14.5px;">${inner.trim()}</strong></div>`;
  });

  if (isDisplay) {
    return `<div class="math-block" style="margin:14px 0;padding:12px 18px;background:rgba(255,255,255,0.035);border:1px solid rgba(255,255,255,0.1);border-left:3px solid #60a5fa;border-radius:8px;font-family:var(--font-mono);font-size:14px;color:#f1f5f9;overflow-x:auto;-webkit-overflow-scrolling:touch;line-height:1.75;display:block;">${s}</div>`;
  } else {
    return `<span class="math-inline" style="font-family:var(--font-mono);font-size:0.95em;color:#93c5fd;background:rgba(96,165,250,0.08);padding:1px 6px;border-radius:4px;border:1px solid rgba(96,165,250,0.18);white-space:nowrap;">${s}</span>`;
  }
}

// ─── Safe Markdown Renderer ───────────────────────────────────────────────────
export function renderMarkdownSafe(text) {
  if (!text) return "";

  // 1. Delimiter normalization on raw text
  let raw = String(text);
  // Normalize triple single quotes (''') and triple double quotes (""") into standard markdown backtick fences
  raw = raw.replace(/'''/g, "```").replace(/"""/g, "```");

  // 2. Extract and protect Markdown images BEFORE any escaping or formatting: ![alt](url)
  // This prevents URL query parameters (&) or titles from getting mangled by escaping, newlines, or italics
  const imageCards = [];
  raw = raw.replace(/!\[([^\]]*)\]\((https?:\/\/[^\s\)\"\']+)(?:\s+["']([^"']*)["'])?\)/gi, (_, alt, url, title) => {
    const idx = imageCards.length;
    imageCards.push({
      alt: (alt || "Image").trim(),
      url: url.trim(),
      title: (title || alt || "Image").trim()
    });
    return `@@KODA_IMAGE_CARD_${idx}@@`;
  });

  // 3. Safe HTML escape first to prevent any script or arbitrary tag injection
  let s = esc(raw);

  // Catch escaped quotes if text came in pre-escaped
  s = s.replace(/&#39;&#39;&#39;/g, "```").replace(/&quot;&quot;&quot;/g, "```");

  // Auto-close unclosed code block if truncated or streaming (odd number of ```)
  const fenceMatches = s.match(/```/g);
  if (fenceMatches && fenceMatches.length % 2 !== 0) {
    s += "\n```";
  }

  // 4. Extract and protect code blocks
  const codeBlocks = [];
  s = s.replace(/```([a-zA-Z0-9_\-\+]*)\n?([\s\S]*?)```/g, (_, lang, code) => {
    const idx = codeBlocks.length;
    const cleanCode = code.replace(/^\n+|\n+$/g, "");
    const filename = inferFilename(cleanCode, lang, idx);
    codeBlocks.push({
      lang: (lang || "").trim(),
      code: cleanCode,
      filename: filename
    });
    return `@@KODA_CODE_BLOCK_${idx}@@`;
  });

  // 5. Extract and protect inline code
  const inlineCodes = [];
  s = s.replace(/`([^`\n]+)`/g, (_, code) => {
    const idx = inlineCodes.length;
    inlineCodes.push(code);
    return `@@KODA_INLINE_CODE_${idx}@@`;
  });

  // 5b. Extract and protect LaTeX math expressions before markdown parsing
  const mathTokens = [];
  // Display math: $$...$$ and \[...\]
  s = s.replace(/(\$\$[\s\S]*?\$\$|\\\[[\s\S]*?\\\])/g, (match) => {
    const idx = mathTokens.length;
    mathTokens.push({ raw: match, isDisplay: true });
    return `@@KODA_MATH_BLOCK_${idx}@@`;
  });
  // Inline math: $...$ and \(...\) (must have at least one non-$ character)
  s = s.replace(/(\$[^$\n]+\$|\\\([\s\S]*?\\\))/g, (match) => {
    const idx = mathTokens.length;
    mathTokens.push({ raw: match, isDisplay: false });
    return `@@KODA_MATH_INLINE_${idx}@@`;
  });

  // 6. Standard Markdown links: [text](url) - parsed after images to avoid conflicts
  s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s\)]+)\)/gi, (_, label, url) => {
    return `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer" style="color:#60a5fa;text-decoration:underline;text-underline-offset:3px;">${label}</a>`;
  });

  // 7. Headings (###, ##, #)
  s = s.replace(/^### (.*$)/gim, '<h4 style="font-size:13px;font-weight:700;margin:10px 0 4px 0;color:var(--tx-1);letter-spacing:0.02em;">$1</h4>');
  s = s.replace(/^## (.*$)/gim, '<h3 style="font-size:14px;font-weight:700;margin:12px 0 6px 0;color:var(--tx-1);letter-spacing:0.02em;">$1</h3>');
  s = s.replace(/^# (.*$)/gim, '<h2 style="font-size:15px;font-weight:700;margin:14px 0 6px 0;color:var(--tx-1);letter-spacing:0.02em;">$1</h2>');

  // 8. Blockquotes (> ...)
  s = s.replace(/^\&gt; (.*$)/gim, '<blockquote style="border-left:2px solid var(--panel-border);padding-left:12px;margin:8px 0;color:var(--text-muted);font-style:italic;">$1</blockquote>');

  // 9. Strong / bold (**text** or __text__)
  s = s.replace(/\*\*([^*]+)\*\*/g, '<strong style="color:var(--text);font-weight:600;">$1</strong>');
  s = s.replace(/__([^_]+)__/g, '<strong style="color:var(--text);font-weight:600;">$1</strong>');

  // 10. Emphasis / italic (*text* or _text_)
  s = s.replace(/\*([^*]+)\*/g, '<em style="color:var(--text-muted);">$1</em>');
  s = s.replace(/\b_([^_]+)_\b/g, '<em style="color:var(--text-muted);">$1</em>');

  // 11. Parse Markdown Tables (| col1 | col2 | \n | --- | --- | \n | val1 | val2 |)
  // Protected with responsive wrapper and min-width to prevent squishing on side pane expansion
  s = s.replace(/((?:^|\n)\|[^\n]+\|\r?\n\|[-:\s|]+\|\r?\n(?:\|[^\n]+\|\r?\n?)+)/g, (tableText) => {
    const rawLines = tableText.trim().split("\n").map(l => l.trim()).filter(Boolean);
    if (rawLines.length < 2) return tableText;

    const headerLine = rawLines[0];
    const headerCells = headerLine.split("|").slice(1, -1).map(c => c.trim());

    const sepLine = rawLines[1];
    if (!sepLine.includes("-")) return tableText;

    const bodyLines = rawLines.slice(2);
    const theadHTML = `<thead><tr style="border-bottom:1px solid rgba(255,255,255,0.14);background:rgba(255,255,255,0.06);">${headerCells.map(c => `<th style="text-align:left;padding:10px 14px;font-weight:600;font-size:12.5px;color:var(--text);letter-spacing:0.02em;white-space:nowrap;">${c}</th>`).join("")}</tr></thead>`;

    const tbodyHTML = `<tbody>${bodyLines.map(rowLine => {
      const cells = rowLine.split("|").slice(1, -1).map(c => c.trim());
      return `<tr style="border-bottom:1px solid rgba(255,255,255,0.06);transition:background 0.15s ease;">${cells.map(c => `<td style="padding:10px 14px;font-size:13px;line-height:1.55;color:var(--text);min-width:120px;">${c}</td>`).join("")}</tr>`;
    }).join("")}</tbody>`;

    return `
    <div class="table-wrapper" style="margin:16px 0;overflow-x:auto;-webkit-overflow-scrolling:touch;border:1px solid rgba(255,255,255,0.1);border-radius:8px;background:rgba(255,255,255,0.02);box-shadow:0 2px 10px rgba(0,0,0,0.2);">
      <table style="width:100%;min-width:620px;border-collapse:collapse;font-size:13px;text-align:left;">
        ${theadHTML}
        ${tbodyHTML}
      </table>
    </div>`;
  });

  // 12. Numbered lists (1. item) & Bullet points (- item or * item)
  s = s.replace(/^\s*(\d+)\.\s+(.*)$/gim, '<div style="display:flex;gap:8px;margin:5px 0;padding-left:4px;line-height:1.6;"><span style="color:var(--text-muted);font-weight:600;flex-shrink:0;min-width:18px;">$1.</span><span>$2</span></div>');
  s = s.replace(/^\s*[\*\-]\s+(.*)$/gim, '<div style="display:flex;gap:8px;margin:5px 0;padding-left:4px;line-height:1.6;"><span style="color:var(--text-muted);flex-shrink:0;">•</span><span>$1</span></div>');

  // 9b. Photo Prompt AI Render Button Enhancer: detect text prompts for photo generation and offer instant rendering
  s = s.replace(/(?:<strong[^>]*>Prompt:?<\/strong>|<em[^>]*>Prompt:?<\/em>|Prompt:)\s*(?:<br>|\n)?\s*(?:<em[^>]*>)?([A-Za-z0-9\s,\-\.]{25,})(?:<\/em>)?/gi, (match, promptText) => {
    const cleanPrompt = promptText.replace(/<[^>]+>/g, "").trim();
    if (!cleanPrompt || cleanPrompt.length < 20) return match;
    return `${match}<div style="margin:10px 0;"><button type="button" class="btn-quick-photo" data-action="quick-generate-photo" data-prompt="${esc(cleanPrompt)}" style="display:inline-flex;align-items:center;gap:6px;padding:6px 14px;background:rgba(255,85,0,0.12);border:1px solid rgba(255,85,0,0.4);color:#ff8844;font-size:11.5px;font-weight:600;border-radius:6px;cursor:pointer;transition:all 0.15s ease;"><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/></svg><span>Render Photo with AI</span></button></div>`;
  });

  // 10. Preserve paragraph breaks and line breaks outside block elements
  s = s.replace(/\n{2,}/g, '<div style="height:10px;"></div>');
  s = s.replace(/\n/g, '<br>');
  s = s.replace(/(<\/(?:div|h[2-4]|blockquote)>)\s*<br>/gi, '$1');
  s = s.replace(/<br>\s*(<(?:div|h[2-4]|blockquote)\b)/gi, '$1');

  // 11. Restore inline code (plain mono text, NOT boxed or orange)
  s = s.replace(/@@KODA_INLINE_CODE_(\d+)@@/g, (_, idx) => {
    return `<code style="font-family:var(--font-mono);font-size:13px;color:inherit;background:transparent;padding:0 2px;">${inlineCodes[idx]}</code>`;
  });

  // 12. Restore code blocks with HTML live preview, SVG detection, filename labeling, and direct download buttons
  s = s.replace(/@@KODA_CODE_BLOCK_(\d+)@@/g, (_, idx) => {
    const item = codeBlocks[idx];
    const lang = (item.lang || "code").toLowerCase();
    const filename = item.filename || "file.txt";
    const rawCode = item.code
      .replace(/&lt;/g, "<")
      .replace(/&gt;/g, ">")
      .replace(/&quot;/g, '"')
      .replace(/&#39;/g, "'")
      .replace(/&amp;/g, "&");

    const isSvg = (lang === "svg" || lang === "xml" || lang === "html") && (item.code.includes("&lt;svg") || item.code.includes("<svg"));
    const isHtml = (lang === "html" || filename.endsWith(".html") || rawCode.includes("<!DOCTYPE") || rawCode.includes("<html") || (rawCode.includes("<body") && rawCode.includes("</div>")));

    // Interactive Live Visual Preview for HTML Landing Pages / UI Designs
    if (!isSvg && isHtml) {
      const safeSrcdoc = rawCode.replace(/&/g, '&amp;').replace(/"/g, '&quot;');
      return `
      <div class="code-wrapper is-preview-card" data-filename="${esc(filename)}" data-code-index="${idx}" style="margin:18px 0;background:rgba(20,20,26,0.95);border:1px solid rgba(255,255,255,0.14);border-radius:10px;overflow:hidden;box-shadow:0 8px 32px rgba(0,0,0,0.45);">
        <div class="code-header" style="display:flex;align-items:center;justify-content:space-between;padding:9px 14px;background:rgba(255,255,255,0.06);border-bottom:1px solid rgba(255,255,255,0.1);flex-wrap:wrap;gap:8px;">
          <div style="display:inline-flex;align-items:center;gap:6px;">
            <button type="button" class="btn-view-tab is-active" data-action="toggle-code-view" data-view="preview" style="padding:4px 10px;font-size:11px;font-weight:600;border-radius:4px;border:none;background:rgba(255,255,255,0.14);color:#fff;cursor:pointer;display:inline-flex;align-items:center;gap:5px;">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/></svg>
              <span>Visual Preview</span>
            </button>
            <button type="button" class="btn-view-tab" data-action="toggle-code-view" data-view="code" style="padding:4px 10px;font-size:11px;font-weight:600;border-radius:4px;border:none;background:transparent;color:var(--text-muted);cursor:pointer;display:inline-flex;align-items:center;gap:5px;">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>
              <span>Code (${esc(lang)})</span>
            </button>
          </div>
          <div style="display:inline-flex;align-items:center;gap:6px;">
            <button type="button" class="btn-zoom-graphic" data-action="toggle-preview-zoom" title="Expand / contract preview" style="display:inline-flex;align-items:center;gap:4px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;cursor:pointer;padding:4px 9px;border-radius:5px;transition:all 0.15s ease;">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg>
              <span>Expand</span>
            </button>
            <button type="button" class="btn-download-file" data-action="download-code-file" data-filename="${esc(filename)}" data-code-index="${idx}" title="Download ${esc(filename)}" style="display:inline-flex;align-items:center;gap:5px;background:rgba(255,85,0,0.14);border:1px solid rgba(255,85,0,0.38);color:#ff8844;font-size:11px;font-weight:600;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
              <span>Download ${esc(filename)}</span>
            </button>
            <button type="button" class="btn-copy-code" data-action="copy-code" style="display:inline-flex;align-items:center;gap:6px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>
              <span>Copy code</span>
            </button>
          </div>
        </div>
        <div class="code-preview-pane" style="background:#fff;border-radius:0;overflow:hidden;position:relative;height:520px;transition:height 0.25s ease;">
          <iframe class="preview-iframe" sandbox="allow-scripts allow-modals" style="width:100%;height:100%;border:none;display:block;" srcdoc="${safeSrcdoc}"></iframe>
        </div>
        <div class="code-text-pane" style="display:none;">
          <pre style="margin:0;padding:16px;font-family:var(--font-mono);font-size:13px;color:#f1f5f9;line-height:1.6;overflow-x:auto;max-height:540px;overflow-y:auto;"><code>${item.code}</code></pre>
        </div>
      </div>`;
    }

    if (isSvg) {
      const svgMatch = rawCode.match(/<svg[\s\S]*?<\/svg>/i);
      if (svgMatch) {
        let cleanSvg = svgMatch[0]
          .replace(/<script[\s\S]*?<\/script>/gi, "")
          .replace(/\bon\w+\s*=\s*(['"]).*?\1/gi, "");

        if (!cleanSvg.includes("viewBox") && cleanSvg.includes("width=") && cleanSvg.includes("height=")) {
          const wMatch = cleanSvg.match(/width=["']?(\d+)["']?/i);
          const hMatch = cleanSvg.match(/height=["']?(\d+)["']?/i);
          if (wMatch && hMatch) {
            cleanSvg = cleanSvg.replace(/<svg\b/i, `<svg viewBox="0 0 ${wMatch[1]} ${hMatch[1]}" `);
          }
        }
        cleanSvg = cleanSvg.replace(/<svg\b([^>]*?)>/i, (match, attrs) => {
          if (attrs.includes("style=")) {
            return match.replace(/style=["']([^"']*)["']/i, 'style="$1;width:100%;height:auto;min-height:260px;max-height:560px;display:block;"');
          } else {
            return `<svg ${attrs} style="width:100%;height:auto;min-height:260px;max-height:560px;display:block;">`;
          }
        });

        return `
        <div class="code-wrapper is-graphic-card" data-filename="${esc(filename)}" data-code-index="${idx}" style="margin:16px 0;background:rgba(255,255,255,0.035);border:1px solid rgba(255,255,255,0.12);border-radius:8px;overflow:hidden;box-shadow:0 4px 16px rgba(0,0,0,0.35);">
          <div class="code-header" style="display:flex;align-items:center;justify-content:space-between;padding:8px 14px;background:rgba(255,255,255,0.05);border-bottom:1px solid rgba(255,255,255,0.08);flex-wrap:wrap;gap:8px;">
            <div style="display:inline-flex;align-items:center;gap:6px;">
              <button type="button" class="btn-view-tab is-active" data-action="toggle-code-view" data-view="preview" style="padding:4px 10px;font-size:11px;font-weight:600;border-radius:4px;border:none;background:rgba(255,255,255,0.14);color:#fff;cursor:pointer;display:inline-flex;align-items:center;gap:5px;">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/></svg>
                <span>Visual Graphic</span>
              </button>
              <button type="button" class="btn-view-tab" data-action="toggle-code-view" data-view="code" style="padding:4px 10px;font-size:11px;font-weight:600;border-radius:4px;border:none;background:transparent;color:var(--text-muted);cursor:pointer;display:inline-flex;align-items:center;gap:5px;">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>
                <span>Code (${esc(lang)})</span>
              </button>
            </div>
            <div style="display:inline-flex;align-items:center;gap:6px;">
              <button type="button" class="btn-zoom-graphic" data-action="toggle-graphic-zoom" title="Toggle graphic size" style="display:inline-flex;align-items:center;gap:4px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;cursor:pointer;padding:4px 9px;border-radius:5px;transition:all 0.15s ease;">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg>
                <span>Expand</span>
              </button>
              <button type="button" class="btn-download-file" data-action="download-code-file" data-filename="${esc(filename)}" data-code-index="${idx}" title="Download ${esc(filename)}" style="display:inline-flex;align-items:center;gap:5px;background:rgba(255,85,0,0.14);border:1px solid rgba(255,85,0,0.38);color:#ff8844;font-size:11px;font-weight:600;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
                <span>Download ${esc(filename)}</span>
              </button>
              <button type="button" class="btn-copy-code" data-action="copy-code" style="display:inline-flex;align-items:center;gap:6px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>
                <span>Copy code</span>
              </button>
            </div>
          </div>
          <div class="code-preview-pane" style="display:flex;justify-content:center;align-items:center;padding:24px;background:radial-gradient(circle at center, rgba(255,255,255,0.05) 0%, rgba(13,13,17,0.98) 100%);min-height:260px;max-height:540px;overflow:auto;transition:max-height 0.25s ease;">
            <div style="width:100%;max-width:100%;display:flex;align-items:center;justify-content:center;">
              ${cleanSvg}
            </div>
          </div>
          <div class="code-text-pane" style="display:none;">
            <pre style="margin:0;padding:16px;font-family:var(--font-mono);font-size:13px;color:#f1f5f9;line-height:1.6;overflow-x:auto;max-height:540px;overflow-y:auto;"><code>${item.code}</code></pre>
          </div>
        </div>`;
      }
    }

    return `
    <div class="code-wrapper" data-filename="${esc(filename)}" data-code-index="${idx}" style="margin:16px 0;background:rgba(255,255,255,0.035);border:1px solid rgba(255,255,255,0.1);border-radius:8px;overflow:hidden;box-shadow:0 4px 16px rgba(0,0,0,0.3);">
      <div class="code-header" style="display:flex;align-items:center;justify-content:space-between;padding:8px 14px;background:rgba(255,255,255,0.05);border-bottom:1px solid rgba(255,255,255,0.08);flex-wrap:wrap;gap:8px;">
        <div style="display:inline-flex;align-items:center;gap:8px;">
          <span style="font-size:11px;font-family:var(--font-mono);font-weight:600;color:var(--text-muted);text-transform:uppercase;letter-spacing:0.04em;">${esc(lang)}</span>
          <span style="font-size:11.5px;font-weight:600;color:#f1f5f9;display:inline-flex;align-items:center;gap:4px;background:rgba(255,255,255,0.06);padding:2px 7px;border-radius:4px;border:1px solid rgba(255,255,255,0.1);">
            <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="#60a5fa" stroke-width="2"><path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z"/><polyline points="14 2 14 8 20 8"/></svg>
            <span>${esc(filename)}</span>
          </span>
        </div>
        <div style="display:inline-flex;align-items:center;gap:6px;">
          <button type="button" class="btn-download-file" data-action="download-code-file" data-filename="${esc(filename)}" data-code-index="${idx}" title="Download ${esc(filename)}" style="display:inline-flex;align-items:center;gap:5px;background:rgba(255,85,0,0.14);border:1px solid rgba(255,85,0,0.38);color:#ff8844;font-size:11px;font-weight:600;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
            <span>Download ${esc(filename)}</span>
          </button>
          <button type="button" class="btn-copy-code" data-action="copy-code" style="display:inline-flex;align-items:center;gap:6px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;cursor:pointer;padding:4px 10px;border-radius:5px;transition:all 0.15s ease;">
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>
            <span>Copy code</span>
          </button>
        </div>
      </div>
      <pre style="margin:0;padding:16px;font-family:var(--font-mono);font-size:13px;color:#f1f5f9;line-height:1.6;overflow-x:auto;max-height:540px;overflow-y:auto;"><code>${item.code}</code></pre>
    </div>`;
  });

  // 13. Restore Markdown image cards with smart Pollinations fallback
  s = s.replace(/@@KODA_IMAGE_CARD_(\d+)@@/g, (_, idx) => {
    const card = imageCards[idx];
    if (!card) return "";
    const safeAlt = esc(card.alt);
    const safeUrl = esc(card.url);
    const fallbackUrl = `https://image.pollinations.ai/prompt/${encodeURIComponent(card.alt)}?width=1024&height=1024&nologo=true`;
    return `
    <div class="koda-media-card" style="margin:16px 0;max-width:620px;border-radius:10px;overflow:hidden;border:1px solid rgba(255,255,255,0.12);background:rgba(255,255,255,0.03);box-shadow:0 6px 24px rgba(0,0,0,0.4);">
      <div style="position:relative;background:#0d0d11;display:flex;align-items:center;justify-content:center;min-height:240px;max-height:540px;overflow:hidden;">
        <img src="${safeUrl}" alt="${safeAlt}" loading="lazy" style="width:100%;height:auto;max-height:540px;object-fit:contain;display:block;" onerror="if(!this.dataset.triedFallback){this.dataset.triedFallback='1';this.src='${fallbackUrl}';}else{this.onerror=null;this.parentElement.innerHTML='<div style=\\'padding:24px;text-align:center;color:var(--text-muted);font-size:12px;\\'>Image could not be loaded</div>';}" />
      </div>
      <div style="display:flex;align-items:center;justify-content:space-between;padding:8px 14px;background:rgba(255,255,255,0.04);border-top:1px solid rgba(255,255,255,0.08);font-size:11.5px;color:var(--text-muted);">
        <span style="display:flex;align-items:center;gap:6px;font-weight:500;color:var(--text);">
          <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="#ff5500" stroke-width="2"><rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/></svg>
          ${safeAlt}
        </span>
        <a href="${safeUrl}" target="_blank" rel="noopener noreferrer" style="color:var(--tx-3);text-decoration:none;font-size:11px;display:inline-flex;align-items:center;gap:4px;">
          <span>Open Full Res</span>
          <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/></svg>
        </a>
      </div>
    </div>`;
  });

  // 14. If multiple code files were produced, prepend the Plug & Play Project Files Hub
  if (codeBlocks.length >= 2) {
    const bundleBanner = `
    <div class="koda-project-bundle-card" style="margin:8px 0 16px 0;padding:12px 16px;background:linear-gradient(135deg, rgba(255,85,0,0.09) 0%, rgba(20,20,26,0.96) 100%);border:1px solid rgba(255,85,0,0.32);border-radius:10px;box-shadow:0 8px 24px rgba(0,0,0,0.4);">
      <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px;">
        <div style="display:flex;align-items:center;gap:10px;">
          <div style="width:34px;height:34px;border-radius:8px;background:rgba(255,85,0,0.15);border:1px solid rgba(255,85,0,0.4);display:flex;align-items:center;justify-content:center;color:#ff5500;flex-shrink:0;">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>
          </div>
          <div>
            <div style="font-weight:700;font-size:13px;color:var(--text);display:flex;align-items:center;gap:6px;">
              <span>Plug & Play Project Files</span>
              <span style="font-size:9.5px;padding:2px 6px;border-radius:4px;background:#ff550024;color:#ff8844;font-weight:600;border:1px solid #ff550040;">Ready to Run</span>
            </div>
            <div style="font-size:11px;color:var(--text-muted);margin-top:2px;">
              ${codeBlocks.length} generated file${codeBlocks.length > 1 ? 's' : ''} · Download individual files or the complete project folder (.zip)
            </div>
          </div>
        </div>
        <div style="display:flex;align-items:center;gap:8px;">
          <button type="button" class="btn-download-bundle" data-action="download-all-zip" style="display:inline-flex;align-items:center;gap:7px;background:#ff5500;color:#fff;border:none;font-size:11.5px;font-weight:600;cursor:pointer;padding:6px 14px;border-radius:6px;box-shadow:0 2px 10px rgba(255,85,0,0.35);transition:all 0.15s ease;">
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
            <span>Download Project (.zip)</span>
          </button>
        </div>
      </div>
      <div style="display:flex;flex-wrap:wrap;gap:6px;margin-top:10px;padding-top:10px;border-top:1px solid rgba(255,255,255,0.08);">
        ${codeBlocks.map((b, i) => `
          <button type="button" class="bundle-file-pill" data-action="download-code-file" data-file-index="${i}" data-filename="${esc(b.filename)}" title="Click to download ${esc(b.filename)}" style="display:inline-flex;align-items:center;gap:6px;background:rgba(255,255,255,0.05);border:1px solid rgba(255,255,255,0.12);color:var(--text);font-size:11px;font-weight:500;padding:4px 9px;border-radius:5px;cursor:pointer;transition:all 0.15s ease;">
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="#60a5fa" stroke-width="2"><path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z"/><polyline points="14 2 14 8 20 8"/></svg>
            <span>${esc(b.filename)}</span>
            <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" style="opacity:0.6;"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
          </button>
        `).join('')}
      </div>
    </div>`;
    s = bundleBanner + s;
  }

  // 15. Restore LaTeX math blocks and inline formulas
  s = s.replace(/@@KODA_MATH_BLOCK_(\d+)@@/g, (_, idx) => {
    const item = mathTokens[idx];
    return item ? formatMathFormula(item.raw, true) : "";
  });
  s = s.replace(/@@KODA_MATH_INLINE_(\d+)@@/g, (_, idx) => {
    const item = mathTokens[idx];
    return item ? formatMathFormula(item.raw, false) : "";
  });

  return s;
}

// ─── Connection indicator ─────────────────────────────────────────────────────
function renderConn(conn) {
  const cls = conn === "live" ? "live" : conn === "reconnecting" ? "reconnecting" : "closed";
  const label = conn === "live" ? "" : conn === "reconnecting" ? "reconnecting…" : "";
  return `<span class="conn-dot conn-dot--${cls}"></span>${label ? `<span class="num" style="font-size:var(--fs-meta);color:var(--tx-3);margin-left:var(--s-1);">${esc(label)}</span>` : ""}`;
}

// ─── Topbar ───────────────────────────────────────────────────────────────────
function renderTopbar(s) {
  const gAuth = s.googleAuth || {};
  const nAuth = s.nativeAuth || {};
  const isNativeAuthed = !!(nAuth.authenticated && nAuth.user);
  const isGoogleAuthed = !isNativeAuthed && !!(gAuth.authenticated && gAuth.user);
  const isAuthed = isNativeAuthed || isGoogleAuthed;
  const activeEmail = isNativeAuthed ? (nAuth.user.email || "") : (isGoogleAuthed ? (gAuth.user.email || "") : "");
  const isEmailVerified = isNativeAuthed ? !!nAuth.user.emailVerified : true;
  const customAvatar = typeof window !== "undefined" ? localStorage.getItem("koda_custom_avatar") : null;
  const effectiveAvatar = customAvatar || (isGoogleAuthed && gAuth.user?.picture);
  const rawToken = s.sessionToken || "genesis-session";
  const sessToken = s.sessionToken ? `#SESS_${s.sessionToken.slice(0, 6).toUpperCase()}` : "#SESSION";
  const isDark = typeof document !== "undefined" && document.documentElement.getAttribute("data-theme") === "dark";

  return `
  <header class="topbar">
    <div class="topbar__left" style="display:flex;align-items:center;gap:12px;">
      <a href="/" class="topbar__brand" title="Koda Home">koda</a>
      <button type="button" class="chip topbar__sess type-data" data-action="copy-session-id" data-session-id="${esc(rawToken)}" title="Session ID (click to copy)" aria-label="Session ID: ${esc(sessToken)}. Click to copy" style="cursor:pointer;background:transparent;border:1px solid var(--line);padding:2px 8px;font-family:var(--font-mono);font-size:11px;color:var(--text-muted);border-radius:4px;">
        ${esc(sessToken)}
      </button>
    </div>

    <div class="topbar__actions">
      <a href="/" class="btn-icon" title="Website" aria-label="Website">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m3 9 9-7 9 7v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/><polyline points="9 22 9 12 15 12 15 22"/></svg>
      </a>
      <button type="button" class="btn-icon" data-action="open-search-modal" title="Search" aria-label="Search">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
      </button>
      <button type="button" class="btn-icon" data-action="toggle-inspector" title="Inspector" aria-label="Inspector">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/></svg>
      </button>
      <button type="button" class="btn-icon" data-action="toggle-theme" id="app-theme-toggle" title="Theme" aria-label="Theme">
        ${isDark
          ? `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg>`
          : `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/></svg>`}
      </button>
      ${!isAuthed ? `
        <a href="/auth/google/login?return_to=/app" class="btn btn-primary" style="font-size:12.5px;font-weight:600;padding:6px 14px;border-radius:9999px;text-decoration:none;display:inline-flex;align-items:center;gap:6px;" title="Sign in with Google">
          Sign in with Google
        </a>
      ` : `
        <span style="font-size:11.5px;font-weight:600;padding:4px 10px;border-radius:9999px;border:1px solid var(--panel-border);max-width:180px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;" title="${esc(activeEmail || 'Workspace Operator')}">
          ${esc(activeEmail || "Workspace Operator")}
        </span>
        <button type="button" data-action="user-logout" class="btn btn-secondary" style="font-size:11px;font-weight:600;padding:4px 10px;border-radius:9999px;color:#ef4444;border-color:rgba(239,68,68,0.3);background:transparent;cursor:pointer;" title="Sign out">
          Log Out
        </button>
      `}
      <a href="/settings" class="btn-icon" title="${isAuthed ? 'Account: ' + esc(activeEmail) : 'Settings'}" aria-label="Settings">
        ${effectiveAvatar ? `<img src="${esc(effectiveAvatar)}" alt="Avatar" style="width:24px;height:24px;border-radius:50%;object-fit:cover;border:1px solid rgba(255,255,255,0.25);">` : (activeEmail ? `<div style="width:24px;height:24px;border-radius:50%;background:#2563eb;color:#fff;display:flex;align-items:center;justify-content:center;font-weight:700;font-size:12px;text-transform:uppercase;">${esc(activeEmail[0])}</div>` : `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/></svg>`)}
      </a>
    </div>
  </header>`;
}

// ─── Rail (Icon-Only) ─────────────────────────────────────────────────────────
function renderRail(s) {
  const isExpanded = !!s.sidebarExpanded;
  const isDark = typeof document !== "undefined" && document.documentElement.getAttribute("data-theme") === "dark";
  const convs = s.conversations || [];
  const activeConvId = s.activeConversationId || "";

  return `
  <nav class="rail ${isExpanded ? 'is-expanded' : ''}" aria-label="Navigation">
    <div class="rail__header">
      <a href="/" class="rail__brand" title="Koda Home" aria-label="Koda Home">
        <svg width="22" height="22" viewBox="0 0 512 512" fill="none" stroke="currentColor" stroke-width="48" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M160 120 v272 M160 256 l192 -136 M208 224 l144 168"/>
        </svg>
        <span class="rail__brand-text">koda</span>
      </a>
      <button type="button" class="rail__collapse-toggle" data-action="toggle-sidebar" title="${isExpanded ? 'Collapse sidebar' : 'Expand sidebar'}" aria-label="${isExpanded ? 'Collapse sidebar' : 'Expand sidebar'}">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
          ${isExpanded
            ? `<path d="m15 18-6-6 6-6"/>`
            : `<path d="m9 18 6-6-6-6"/>`}
        </svg>
      </button>
    </div>

    <div class="rail__items">
      <button class="rail__btn" type="button" data-action="new-conversation" title="New Thread" aria-label="New Thread">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>
        <span class="rail__btn-label">New Thread</span>
      </button>
      <button class="rail__btn" type="button" data-action="open-search-modal" title="Search" aria-label="Search">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
        <span class="rail__btn-label">Search</span>
      </button>
      <button class="rail__btn" type="button" data-action="open-apikeys-modal" title="AiRouter &amp; API Keys" aria-label="AiRouter &amp; API Keys">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m21 2-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0 3 3L22 7l-3-3m-3.5 3.5L19 4"/></svg>
        <span class="rail__btn-label">API Keys</span>
      </button>
      <button class="rail__btn ${s.vaultOpen ? 'is-active' : ''}" type="button" data-action="toggle-inspector" title="Inspector" aria-label="Inspector">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/></svg>
        <span class="rail__btn-label">Inspector</span>
      </button>
    </div>

    <div class="rail__section-title">Conversations</div>
    <div class="rail__threads">
      ${convs.length === 0 ? `<div style="padding:8px 10px;font-size:11px;color:var(--text-muted);">No conversations yet</div>` : convs.map(c => `
        <div class="rail__thread-row" style="display:flex;align-items:center;gap:2px;">
          <button type="button" class="rail__thread-item ${c.id === activeConvId ? 'is-active' : ''}" data-action="select-conversation" data-id="${esc(c.id)}" title="${esc(c.title || 'Workspace Session')}" style="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">
            ${esc(c.title || 'Workspace Session')}
          </button>
          <button type="button" class="btn-icon" data-action="rename-conversation" data-id="${esc(c.id)}" data-title="${esc(c.title || '')}" title="Rename conversation" aria-label="Rename conversation" style="width:22px;height:22px;font-size:11px;opacity:0.65;flex-shrink:0;">✎</button>
          <button type="button" class="btn-icon" data-action="delete-conversation" data-id="${esc(c.id)}" title="Delete conversation" aria-label="Delete conversation" style="width:22px;height:22px;font-size:12px;opacity:0.55;flex-shrink:0;">×</button>
        </div>
      `).join("")}
    </div>

    <div class="rail__wallet-pill" data-action="open-apikeys-modal" title="Connect AiRouter or Provider API Keys" style="margin: 0 10px 8px; padding: 7px 10px; background: rgba(255,255,255,0.04); border: 1px solid var(--panel-border); border-radius: 8px; cursor: pointer; align-items: center; justify-content: space-between; font-size: 11px;">
      <span style="color: var(--text-muted); font-weight: 500;">AiRouter</span>
      <span class="num" style="color: ${s.airouterConfigured || s.hasConfiguredProviders ? '#10b981' : '#f59e0b'}; font-weight: 700;">${s.airouterConfigured ? "Connected" : (s.hasConfiguredProviders ? "Key Ready" : "Add Key")}</span>
    </div>
    <div class="rail__footer">
      <button class="rail__btn" type="button" data-action="toggle-theme" title="Toggle Theme" aria-label="Toggle Theme">
        ${isDark
          ? `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg>`
          : `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/></svg>`}
        <span class="rail__btn-label">${isDark ? 'Light Mode' : 'Dark Mode'}</span>
      </button>
      <a href="/settings" class="rail__btn" title="Settings" aria-label="Settings">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/></svg>
        <span class="rail__btn-label">Settings</span>
      </a>
    </div>
  </nav>`;
}

// ─── Model options helper ───────────────────────────────────────────────────
function getModelOptionsHTML(s) {
  const activeProv = (s.selectedProviderId || "").toLowerCase();
  const activeMod = s.selectedModelId || "";
  const execModels = Array.isArray(s.executableModels) ? s.executableModels : [];
  const enabledKeys = new Set(s.userModelPreferences?.enabledModels || []);

  const enabledExec = execModels.filter(m => m.executable && (enabledKeys.size === 0 ? false : enabledKeys.has(m.key)));

  if (enabledExec.length === 0) {
    return `<option value="" disabled selected>No enabled configured models — check Settings</option>`;
  }

  const labelMap = {
    meta: "Meta AI (Llama)",
    openai: "OpenAI",
    chatgpt: "OpenAI",
    anthropic: "Anthropic",
    claude: "Anthropic",
    gemini: "Google Gemini",
    perplexity: "Perplexity AI",
    deepseek: "DeepSeek",
  };

  const groups = {};
  for (const m of enabledExec) {
    const provName = labelMap[(m.providerId || "").toLowerCase()] || m.providerId;
    if (!groups[provName]) groups[provName] = [];
    groups[provName].push(m);
  }

  let html = "";
  let matched = false;
  for (const [groupName, items] of Object.entries(groups)) {
    html += `<optgroup label="${esc(groupName)}">`;
    for (const m of items) {
      const val = m.key || `${m.providerId}/${m.modelId}`;
      const isSel = (m.providerId === activeProv && m.modelId === activeMod) || (`${activeProv}/${activeMod}` === val);
      if (isSel) matched = true;
      html += `<option value="${esc(val)}" ${isSel ? "selected" : ""}>${esc(m.displayName || m.modelId)}</option>`;
    }
    html += `</optgroup>`;
  }
  if (!matched && enabledExec[0]) {
    const firstVal = enabledExec[0].key;
    html = html.replace(`value="${esc(firstVal)}"`, `value="${esc(firstVal)}" selected`);
  }
  return html;
}
function renderRouterPanel(s) {
  return "";
}

// ─── Trace node helper ────────────────────────────────────────────────────────
function renderTraceNode(nodeState, top) {
  return `<div class="trace__node trace__node--${esc(nodeState)}" style="top:${top}px;" aria-hidden="true"></div>`;
}

// ─── Turn card ────────────────────────────────────────────────────────────────
function renderTurnCard(item, participants) {
  const p = (participants || []).find(p => p.id === item.participant_id);
  const modelName = p?.model || item.participant_id;
  const acctName  = p?.account_id || "";
  const metrics   = (item.tokens || item.elapsed_ms)
    ? `<span class="turn-card__metrics num">${fmt(item.tokens)} tok · ${item.elapsed_ms ? (item.elapsed_ms/1000).toFixed(1) + "s" : "—"}</span>`
    : "";

  let stateClass = "";
  if (item.state === "streaming")    stateClass = "turn-card--streaming";
  else if (item.state === "errored") stateClass = "turn-card--errored";
  else if (item.state === "interrupted") stateClass = "turn-card--interrupted";
  else if (item.state === "superseded")  stateClass = "turn-card--superseded";
  else if (item.state === "queued")  stateClass = "turn-card--queued";
  const isComplete = item.state === "complete" || item.state === "collapsed";

  // Queued skeleton
  if (item.state === "queued") {
    return `
    <article class="turn-card surface turn-card--queued" data-participant="${esc(item.participant_id)}" data-round="${item.round}" aria-label="Queued: ${esc(modelName)}">
      <div class="turn-card__header">
        <span class="turn-card__model">${esc(modelName)}</span>
        <span class="turn-card__acct">${esc(acctName)}</span>
        <span class="chip chip--idle" style="margin-left:auto;">Waiting</span>
      </div>
      <div class="turn-skeleton" aria-hidden="true">
        <div class="skel-line"></div>
        <div class="skel-line"></div>
        <div class="skel-line"></div>
      </div>
    </article>`;
  }

  // Rebuttal quote strip
  let quoteHTML = "";
  if (item.replies_to) {
    const replyModel = (participants || []).find(p => p.id === item.replies_to.participant_id)?.model || item.replies_to.participant_id;
    quoteHTML = `<div class="rebuttal-quote">
      <span class="rebuttal-quote__ref">↳ responding to ${esc(replyModel)}${item.replies_to.point ? ", " + esc(item.replies_to.point) : ""}</span>
    </div>`;
  }

  // Interruption banner
  let bannerHTML = "";
  if (item.state === "interrupted") {
    bannerHTML = `<div style="background:var(--idle-a12);border:1px solid var(--idle);border-radius:var(--r-1);padding:var(--s-2) var(--s-3);font-size:var(--fs-meta);color:var(--idle);margin-bottom:var(--s-3);" role="alert">Stream interrupted · reconnecting</div>`;
  }
  if (item.state === "errored") {
    bannerHTML = `<div style="background:var(--err-a12);border:1px solid var(--err);border-radius:var(--r-1);padding:var(--s-2) var(--s-3);font-size:var(--fs-meta);color:var(--err);margin-bottom:var(--s-3);" role="alert">
      <span class="num">${esc(item.error_code || "ERR")}</span>: ${esc(item.error_msg || "Stream error")}
      <button class="btn btn-secondary" style="height:24px;font-size:var(--fs-meta);margin-left:var(--s-2);" data-action="retry-turn" data-participant="${esc(item.participant_id)}" data-round="${item.round}">Retry turn</button>
    </div>`;
  }
  if (item.state === "superseded") {
    bannerHTML = `<div style="margin-bottom:var(--s-2);"><span class="chip chip--idle">SUPERSEDED</span></div>`;
  }

  // Body
  const displayText = item.collapsed ? (item.text.slice(0, 140) + (item.text.length > 140 ? "…" : "")) : item.text;
  const caret = item.state === "streaming" ? `<span class="caret" aria-hidden="true"></span>` : "";
  const bodyHTML = `<div class="turn-card__body"${item.collapsed ? ' style="white-space:nowrap;overflow:hidden;text-overflow:ellipsis;"' : ' style="font-size:var(--fs-body);line-height:1.6;word-break:break-word;white-space:pre-wrap;"'}>${renderMarkdownSafe(displayText)}${caret}</div>`;

  // Footer
  const footerHTML = isComplete ? `
    <div class="turn-card__footer">
      <button class="btn btn-secondary" style="height:32px;font-size:var(--fs-meta);" data-action="copy-turn" data-participant="${esc(item.participant_id)}" data-round="${item.round}">Copy</button>
      <button class="btn btn-secondary" style="height:32px;font-size:var(--fs-meta);" data-action="collapse-turn" data-participant="${esc(item.participant_id)}" data-round="${item.round}">${item.collapsed ? "Expand" : "Collapse"}</button>
      <button class="btn btn-secondary" style="height:32px;font-size:var(--fs-meta);" data-action="pin-turn" data-participant="${esc(item.participant_id)}" data-round="${item.round}">Pin as answer</button>
    </div>` : "";

  return `
  <article class="turn-card surface ${stateClass} ${isComplete ? "is-complete" : ""}"
           data-participant="${esc(item.participant_id)}" data-round="${item.round}"
           aria-label="${esc(modelName)} — ${esc(item.state)}"
           aria-live="${item.state === 'streaming' ? 'polite' : 'off'}"
           aria-busy="${item.state === 'streaming' ? 'true' : 'false'}">
    <div class="turn-card__header">
      <span class="turn-card__model">${esc(modelName)}</span>
      <span class="turn-card__acct num">${esc(acctName)}</span>
      ${metrics}
    </div>
    ${bannerHTML}
    ${quoteHTML}
    ${bodyHTML}
    ${footerHTML}
  </article>`;
}

// ─── Consensus block ──────────────────────────────────────────────────────────
function renderConsensus(c, participants) {
  if (c.state === "idle") return "";

  const isReached = c.state === "reached";
  const isSplit   = c.state === "split";
  const isFailed  = c.state === "failed";

  // Agreement meter
  const meterHTML = (participants || []).map(p => {
    const stance = (c.stances || []).find(s => s.participant_id === p.id)?.stance || "abstain";
    const cls = stance === "agree" ? "agreement-tick--agree" : stance === "dissent" ? "agreement-tick--dissent" : "agreement-tick--abstain";
    return `<div class="agreement-tick ${cls}" title="${esc(p.model || p.id)}: ${esc(stance)}"></div>`;
  }).join("");

  const headerLabel = isSplit ? "NO CONSENSUS" : isFailed ? "FAILED" : "CONSENSUS";
  const agreeLabel = `<span class="num" style="font-family:var(--font-mono);font-size:var(--fs-meta);color:var(--tx-2);">${c.agree_count} / ${c.total} agree</span>`;

  // Body
  let bodyHTML = "";
  if (c.state === "forming") {
    bodyHTML = `<div class="consensus-block__body" style="color:var(--tx-3);">Comparing positions…</div>`;
  } else if (c.answer) {
    bodyHTML = `<div class="consensus-block__body">${esc(c.answer)}</div>`;
  }

  // Dissent notes (never hidden)
  const dissentHTML = (c.dissents || []).length > 0 ? `
    <div class="dissent-notes" aria-label="Dissenting positions">
      ${(c.dissents || []).map(d => {
        const dModel = (participants || []).find(p => p.id === d.participant_id)?.model || d.participant_id;
        return `
        <div class="dissent-row">
          <div class="dissent-node" aria-hidden="true"></div>
          <div>
            <span class="label" style="color:var(--amber-500);">${esc(dModel)}</span>
            <div class="dissent-reason">${esc(d.reason)}</div>
          </div>
        </div>`;
      }).join("")}
    </div>` : "";

  const actions = `
    <div class="consensus-block__actions">
      <button class="btn btn--primary" data-action="use-consensus" style="height:32px;font-size:var(--fs-meta);">Use this</button>
      <button class="btn" data-action="run-round" style="height:32px;font-size:var(--fs-meta);">Run another round</button>
      ${(c.dissents || []).length > 0 ? `<button class="btn btn-secondary" data-action="show-disagreement" style="height:32px;font-size:var(--fs-meta);">Show disagreement</button>` : ""}
    </div>`;

  return `
  <div class="consensus consensus-block surface surface--raised ${isReached ? "is-reached" : ""} ${isSplit ? "consensus-block--split" : ""}"
       aria-label="${headerLabel}" aria-live="polite">
    <div class="consensus-block__amber-edge" aria-hidden="true"></div>
    <div class="consensus-block__header">
      <span class="label" style="${isSplit || isFailed ? "color:var(--err);" : ""}">${esc(headerLabel)}</span>
      <div class="agreement-meter" aria-hidden="true">${meterHTML}</div>
      ${agreeLabel}
    </div>
    ${bodyHTML}
    ${dissentHTML}
    ${c.state !== "forming" && c.state !== "idle" ? actions : ""}
  </div>`;
}

// ─── Feed ─────────────────────────────────────────────────────────────────────
function renderExecutionBadge(m) {
  const isWelcome = m.providerId === "koda" || m.modelId === "koda-system" || m.id === "msg_welcome01" || m.id === "msg_demo_1";
  if (isWelcome) {
    return ""; // Seeded welcome message is NOT from a live model; show no LIVE badge
  }
  if (m.simulated || m.providerId === "koda-sandbox" || m.executionMode === "simulated") {
    return `<span class="chip type-data" style="font-size:10px;display:inline-flex;align-items:center;gap:4px;" title="Executed locally via offline Diagnostic Sandbox"><span class="status-indicator status-indicator--pending" style="display:inline-block;width:6px;height:6px;border-radius:50%;"></span>SIMULATED</span>`;
  }
  if (m.isMocked || m.executionMode === "mocked") {
    return `<span class="chip type-data" style="font-size:10px;display:inline-flex;align-items:center;gap:4px;" title="Deterministic Mock stream"><span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#8b929e;"></span>MOCKED</span>`;
  }
  if (m.executionMode === "local" || m.providerId === "local") {
    return `<span class="chip type-data" style="font-size:10px;display:inline-flex;align-items:center;gap:4px;" title="Executed directly on local host daemon"><span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#ffffff;"></span>LOCAL</span>`;
  }
  if (m.providerId && m.providerId !== "koda-sandbox" && (m.providerStatus === "ready" || !m.simulated)) {
    return `<span class="chip type-data" style="font-size:10px;display:inline-flex;align-items:center;gap:4px;" title="Live streaming from cloud provider"><span class="status-indicator status-indicator--approved" style="display:inline-block;width:6px;height:6px;border-radius:50%;"></span>LIVE</span>`;
  }
  return "";
}

function renderAssistantHeader(m) {
  const timeStr = m.createdAt ? new Date(m.createdAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : "";
  const prov = (m.providerId || "").toLowerCase();
  const mod = (m.modelId || "").toLowerCase();
  const isPipeline = (m.routingMode || "").toLowerCase() === "pipeline" || prov === "pipeline" || mod.includes("pipeline");

  let badgeColor = "#3b82f6";
  let badgeLabel = "Koda";

  if (isPipeline) {
    badgeColor = "#ec4899";
    badgeLabel = "Multi-Model Pipeline";
  } else if (prov === "perplexity" || mod.includes("sonar")) {
    badgeColor = "#22d3ee";
    badgeLabel = "Perplexity · Sonar Pro";
  } else if (prov === "claude" || mod.includes("claude") || mod.includes("haiku")) {
    badgeColor = "#f97316";
    badgeLabel = "Claude · Haiku 5.5";
  } else if (prov === "chatgpt" || prov === "openai" || mod.includes("gpt")) {
    badgeColor = "#10b981";
    badgeLabel = "ChatGPT · GPT-4.1";
  } else if (prov === "gemini" || mod.includes("gemini")) {
    badgeColor = "#60a5fa";
    badgeLabel = "Gemini · 3.5 Flash";
  } else if (prov === "deepseek" || mod.includes("deepseek")) {
    badgeColor = "#a855f7";
    badgeLabel = "DeepSeek · V4.1 Flash";
  } else if (m.providerId) {
    badgeLabel = m.providerId.toUpperCase();
  }

  const isAuto = !isPipeline && ((m.routingMode || "").toLowerCase() === "auto" || !m.routingMode);

  return `
  <div class="message-card__head" style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
    <div style="display:flex;align-items:center;gap:8px;">
      <span style="font-weight:700;font-size:13px;color:var(--text);letter-spacing:0.01em;">Koda</span>
      <span class="chip type-data" style="font-size:11px;font-weight:600;color:${badgeColor};border:1px solid ${badgeColor}40;background:${badgeColor}18;padding:2px 8px;border-radius:4px;display:inline-flex;align-items:center;gap:5px;">
        <span style="width:6px;height:6px;border-radius:50%;background:${badgeColor};box-shadow:0 0 6px ${badgeColor};display:inline-block;"></span>
        ${esc(badgeLabel)}
      </span>
      ${isPipeline ? `<span style="font-size:10px;color:#f472b6;font-weight:600;opacity:0.9;text-transform:uppercase;letter-spacing:0.04em;">Full Pipeline</span>` : (isAuto ? `<span style="font-size:10px;color:var(--text-muted);opacity:0.8;text-transform:uppercase;letter-spacing:0.04em;">Auto Routed</span>` : "")}
    </div>
    ${timeStr ? `<span class="type-data" style="font-size:11px;color:var(--text-muted);">${esc(timeStr)}</span>` : ""}
  </div>`;
}

function renderConversationMessage(m) {
  if (m.role === "user") {
    const timeStr = m.createdAt ? new Date(m.createdAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : "";
    return `
    <article class="message-card message-card--user" data-msg-id="${esc(m.id)}" data-rendered-ver="${esc(`user_done_${(m.content || '').length}`)}">
      <div class="message-card__head">
        <span style="font-weight:600;color:var(--text);">You</span>
        ${timeStr ? `<span class="type-data">${esc(timeStr)}</span>` : ""}
      </div>
      <div class="message-card__body">${renderMarkdownSafe(m.content)}</div>
    </article>`;
  }

  // Assistant turn
  const isComplete = !m.isStreaming;
  const isErrored = !!m.isError;

  let orchestrationHTML = "";
  if (m.orchestrationWorkflow) {
    const wf = m.orchestrationWorkflow;
    const isWfComplete = wf.state === "COMPLETED";

    const stepsHTML = (wf.steps || []).map((step, idx) => {
      const isCurrent = idx === wf.currentStepIndex;
      const isDone = step.status === "COMPLETED";
      const isNeedsApproval = step.status === "NEEDS_APPROVAL";

      let badgeClass = "workflow-badge";
      if (step.providerId === "gemini") badgeClass += " workflow-badge--gemini";
      else if (step.providerId === "claude") badgeClass += " workflow-badge--claude";
      else if (step.providerId === "chatgpt") badgeClass += " workflow-badge--chatgpt";
      else if (step.providerId === "perplexity") badgeClass += " workflow-badge--perplexity";
      else badgeClass += " workflow-badge--sandbox";

      let statusDot = `<span style="width:8px;height:8px;border-radius:50%;background:#8b929e;display:inline-block;"></span>`;
      if (isDone) {
        statusDot = `<span style="color:#48c78e;font-size:13px;font-weight:bold;">✓</span>`;
      } else if (isCurrent && wf.state === "RUNNING") {
        statusDot = `<span style="width:8px;height:8px;border-radius:50%;background:#3b82f6;box-shadow:0 0 8px #3b82f6;display:inline-block;"></span>`;
      } else if (isNeedsApproval) {
        statusDot = `<span style="color:#f59e0b;font-size:13px;font-weight:bold;">⚠️</span>`;
      }

      let artifactHTML = "";
      if (step.content) {
        if (isDone) {
          const preview = step.content.length > 250 ? step.content.slice(0, 250) + "…" : step.content;
          artifactHTML = `
            <div style="margin-top:8px;padding:8px 10px;border-radius:6px;background:rgba(255,255,255,0.03);border:1px solid rgba(255,255,255,0.06);font-size:12px;color:var(--text-muted);">
              <div style="font-size:10px;text-transform:uppercase;letter-spacing:0.04em;color:#94a3b8;margin-bottom:4px;font-weight:600;">
                📦 Artifact: ${esc(step.outputArtifactKey || "deliverable")}
              </div>
              <div style="font-family:monospace;white-space:pre-wrap;font-size:11px;color:#cbd5e1;">${esc(preview)}</div>
            </div>
          `;
        } else if (isCurrent && wf.state === "RUNNING") {
          const preview = step.content.length > 200 ? "…" + step.content.slice(-200) : step.content;
          artifactHTML = `
            <div style="margin-top:8px;padding:8px 10px;border-radius:6px;background:rgba(59,130,246,0.06);border:1px solid rgba(59,130,246,0.2);font-size:12px;">
              <div style="font-size:10px;text-transform:uppercase;letter-spacing:0.04em;color:#60a5fa;margin-bottom:4px;font-weight:600;display:flex;align-items:center;gap:6px;">
                <span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#60a5fa;"></span> Streaming Deliverable...
              </div>
              <div style="font-family:monospace;white-space:pre-wrap;font-size:11px;color:#cbd5e1;">${esc(preview)}<span class="caret" style="display:inline-block;width:2px;height:1em;background:#60a5fa;margin-left:2px;vertical-align:text-bottom;"></span></div>
            </div>
          `;
        }
      }

      return `
        <div class="workflow-step-card ${isCurrent ? 'is-active' : ''} ${isDone ? 'is-completed' : ''} ${isNeedsApproval ? 'needs-approval' : ''}">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:4px;">
            <div style="display:flex;align-items:center;gap:8px;">
              ${statusDot}
              <span style="font-weight:600;font-size:13px;color:var(--text);">${esc(step.title)}</span>
            </div>
            <span class="${badgeClass}">${esc(step.providerId.toUpperCase())}</span>
          </div>
          <div style="font-size:11px;color:var(--text-muted);margin-left:16px;">
            💡 ${esc(step.rationale || "Specialist provider assigned for optimal execution")}
          </div>
          ${artifactHTML}
        </div>
      `;
    }).join("");

    orchestrationHTML = `
      <div class="orchestration-box">
        <div class="orchestration-header">
          <div style="display:flex;align-items:center;gap:8px;">
            <span style="font-size:14px;">⚡</span>
            <span style="font-weight:600;font-size:13px;letter-spacing:0.02em;color:var(--text);">Multi-Agent Orchestration Engine</span>
          </div>
          <span class="workflow-badge" style="background:${isWfComplete ? 'rgba(72,199,142,0.15)' : 'rgba(59,130,246,0.15)'};color:${isWfComplete ? '#48c78e' : '#60a5fa'};">
            ${esc(wf.state)}
          </span>
        </div>
        <p style="font-size:12px;color:var(--text-muted);margin-bottom:12px;line-height:1.4;">
          ${esc(wf.summary || "")}
        </p>
        <div class="workflow-step-list">
          ${stepsHTML}
        </div>
      </div>
    `;
  }

  let errHTML = "";
  if (isErrored) {
    const isInsufficient = m.error_code === "API_KEY_REQUIRED" || m.error_code === "CREDENTIAL_REQUIRED";
    const isConnRequired = m.error_code === "ACCOUNT_REQUIRED" ||
                           m.error_code === "NO_ACTIVE_PROVIDER_ACCOUNT" ||
                           m.error_code === "MANUAL_PROVIDER_UNAVAILABLE" ||
                           m.error_code === "MODEL_DISABLED" ||
                           m.error_code === "NO_ENABLED_MODELS" ||
                           m.error_code === "PROVIDER_CREDENTIALS_MISSING";
    if (isInsufficient) {
      errHTML = `
      <div style="margin-bottom:12px;background:rgba(245,158,11,0.06);border:1px solid rgba(245,158,11,0.35);border-radius:10px;padding:14px;" role="alert">
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:6px;">
          <div style="display:flex;align-items:center;gap:8px;">
            <span class="status-indicator status-indicator--rejected"></span>
            <strong style="color:#f59e0b;">API Key Required</strong>
          </div>
          <span class="type-data" style="font-size:11px;color:var(--text-muted);">AIROUTER / BYOK</span>
        </div>
        <p style="font-size:13px;color:var(--text-muted);line-height:1.5;margin-bottom:12px;">
          ${esc(m.error_msg || "Connect your AiRouter API key (or a provider API key) to enable task-based model routing and live AI responses.")}
        </p>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <button type="button" class="btn btn--primary" style="font-size:12px;padding:6px 14px;" data-action="open-apikeys-modal">Connect AiRouter / API Key</button>
          <a href="/settings/usage" class="btn btn-secondary" style="font-size:12px;padding:6px 12px;text-decoration:none;">API Key Settings</a>
        </div>
      </div>`;
    } else if (isConnRequired) {
      errHTML = `
      <div style="margin-bottom:12px;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:10px;padding:14px;" role="alert">
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:6px;">
          <div style="display:flex;align-items:center;gap:8px;">
            <span class="status-indicator status-indicator--rejected"></span>
            <strong>Model Unavailable</strong>
          </div>
          <span class="type-data" style="font-size:11px;color:var(--text-muted);">${esc(m.error_code || "UNAVAILABLE")}</span>
        </div>
        <p style="font-size:13px;color:var(--text-muted);line-height:1.5;margin-bottom:12px;">
          ${esc(m.error_msg || "The selected model is unavailable or disabled in your Settings.")}
        </p>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <button type="button" class="btn btn-secondary" style="font-size:12px;padding:6px 12px;" data-action="switch-to-auto-mode">Switch to Auto Mode</button>
          <a href="/settings/ai" class="btn btn-secondary" style="font-size:12px;padding:6px 12px;text-decoration:none;">Manage Models</a>
        </div>
      </div>`;
    } else {
      errHTML = `
      <div style="margin-bottom:14px;background:rgba(239,68,68,0.08);border:1px solid rgba(239,68,68,0.32);border-radius:10px;padding:14px;" role="alert">
        <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px;margin-bottom:6px;">
          <div style="display:flex;align-items:center;gap:8px;">
            <span class="status-indicator status-indicator--rejected"></span>
            <strong style="color:#ef4444;font-size:13px;">Generation Interrupted</strong>
            <span class="type-data" style="font-size:11px;color:var(--text-muted);background:rgba(239,68,68,0.12);padding:2px 6px;border-radius:4px;">${esc(m.error_code || "REQUEST_FAILED")}</span>
          </div>
          <button type="button" class="btn btn-secondary" style="font-size:12px;padding:4px 12px;display:inline-flex;align-items:center;gap:5px;cursor:pointer;" data-action="retry-message" data-msg-id="${esc(m.id)}">
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 2v6h-6"/><path d="M3 12a9 9 0 0 1 15-6.7L21 8"/><path d="M3 22v-6h6"/><path d="M21 12a9 9 0 0 1-15 6.7L3 16"/></svg>
            <span>Retry</span>
          </button>
        </div>
        <div style="font-size:12.5px;color:var(--text-muted);line-height:1.5;">
          ${esc(m.error_msg || "Stream connection closed before completion.")}
        </div>
      </div>`;
    }
  }

  let interruptedHTML = "";
  if (m.isInterrupted) {
    interruptedHTML = `
    <div style="margin:8px 0;display:inline-flex;align-items:center;gap:6px;padding:3px 10px;background:rgba(255,255,255,0.06);border:1px solid rgba(255,255,255,0.12);border-radius:6px;font-size:11.5px;color:var(--text-muted);">
      <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>
      <span>Generation stopped by user</span>
    </div>`;
  }

  const caret = m.isStreaming ? `<span class="caret" aria-hidden="true" style="display:inline-block;width:2px;height:1em;background:#ffffff;margin-left:2px;vertical-align:text-bottom;"></span>` : "";
  let bodyHTML = "";
  if (m.content) {
    if (isErrored) {
      bodyHTML = `
      <div style="margin-top:8px;padding-top:10px;border-top:1px dashed rgba(255,255,255,0.12);">
        <div style="font-size:11px;font-weight:600;color:var(--text-muted);text-transform:uppercase;letter-spacing:0.04em;margin-bottom:8px;display:flex;align-items:center;gap:6px;">
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/></svg>
          <span>Partial response preserved before stream error:</span>
        </div>
        <div class="message-card__body">${renderMarkdownSafe(m.content || "")}</div>
      </div>`;
    } else {
      bodyHTML = `<div class="message-card__body">${renderMarkdownSafe(m.content || "")}${caret}</div>`;
    }
  }

  const footerHTML = (isComplete && m.content) ? `
    <div class="message-card__footer" style="display:flex;align-items:center;justify-content:flex-end;margin-top:8px;">
      <button type="button" class="btn-icon btn-copy-msg" style="width:26px;height:26px;padding:0;border-radius:6px;" title="Copy message" aria-label="Copy message" data-action="copy-msg" data-msg-id="${esc(m.id)}">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>
      </button>
    </div>` : "";

  const headHTML = renderAssistantHeader(m);

  const renderedVer = `${m.role}_${m.isStreaming ? 'stream' : 'done'}_${(m.content || '').length}_${m.modelId || ''}_${m.error_code || ''}_${m.isInterrupted ? 'interrupted' : ''}`;
  return `
  <article class="message-card ${m.isStreaming ? 'is-streaming' : ''}" data-msg-id="${esc(m.id)}" data-rendered-ver="${esc(renderedVer)}" aria-live="${m.isStreaming ? 'polite' : 'off'}">
    ${headHTML}
    ${errHTML}
    ${interruptedHTML}
    ${orchestrationHTML}
    ${bodyHTML}
    ${footerHTML}
  </article>`;
}

function renderFeed(s) {
  // If in debate mode with active rounds, render debate feed
  if (s.router && s.router.mode === "debate" && (s.rounds || []).length > 0) {
    const roundsHTML = s.rounds.map(r => {
      const kindLabel = r.kind === "rebuttal" ? "Rebuttal" : "Initial";
      return `
      <div>
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;padding-bottom:6px;border-bottom:1px solid var(--line);">
          <span style="font-weight:700;font-size:13px;">Round ${r.round} · ${kindLabel}</span>
        </div>
        <div class="lanes" style="--lane-count:${(s.participants || []).length}">
          ${(r.items || []).map(item => renderTurnCard(item, s.participants)).join("")}
        </div>
      </div>`;
    }).join("");

    const consensusHTML = renderConsensus(s.consensus, s.participants);

    return `
    <main class="feed" id="koda-feed" role="main" aria-label="Debate feed">
      <div class="feed__inner">
        ${roundsHTML}
        ${consensusHTML}
      </div>
    </main>`;
  }

  // Standard Conversation Thread Feed
  const conv = s.activeConversationId ? ((s.conversations || []).find(c => c.id === s.activeConversationId) || null) : null;
  const messages = conv?.messages || [];
  const realMessages = messages.filter(m => m.role === "user" || (m.role === "assistant" && m.providerId !== "koda" && m.modelId !== "koda-system" && m.id !== "msg_welcome01" && m.id !== "msg_demo_1"));

  let contentHTML = "";
  if (realMessages.length === 0) {
    let greetingName = "";
    if (s.googleAuth && s.googleAuth.authenticated && s.googleAuth.user && s.googleAuth.user.name) {
      const name = s.googleAuth.user.name.trim();
      if (name && !name.includes("@")) {
        greetingName = name;
      }
    } else if (s.profile && s.profile.displayName && !s.profile.displayName.includes("@")) {
      greetingName = s.profile.displayName.trim();
    }
    const greeting = greetingName ? `What are we working on, ${esc(greetingName)}?` : "What are we working on?";

    contentHTML = `
    <div class="home-hero">
      <h1 class="home-hero__title">Where should we begin?</h1>
      <p class="home-hero__sub">Automatic Task-Based Model Routing · AiRouter &amp; Multi-Model Workspace</p>
      <div class="home-suggestions">
        <button type="button" class="home-suggestion-card" data-action="quick-prompt" data-prompt="What can you do?">
          <div class="home-suggestion-card__title">
            <span>What can you do?</span>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 12h14M12 5l7 7-7 7"/></svg>
          </div>
          <div class="home-suggestion-card__desc">Explore Koda's automatic model routing, persistent memory, and workspace tools.</div>
        </button>
        <button type="button" class="home-suggestion-card" data-action="quick-prompt" data-prompt="Write a clean Python script with error handling and type hints.">
          <div class="home-suggestion-card__title">
            <span>Write clean code</span>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 12h14M12 5l7 7-7 7"/></svg>
          </div>
          <div class="home-suggestion-card__desc">Generate production-ready functions, algorithms, or API endpoints.</div>
        </button>
        <button type="button" class="home-suggestion-card" data-action="quick-prompt" data-prompt="Brainstorm system architecture for an autonomous AI application.">
          <div class="home-suggestion-card__title">
            <span>Brainstorm architecture</span>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 12h14M12 5l7 7-7 7"/></svg>
          </div>
          <div class="home-suggestion-card__desc">Compare multi-agent debate, memory tokens, and tool security gates.</div>
        </button>
        <button type="button" class="home-suggestion-card" data-action="quick-prompt" data-prompt="Explain a complex technical concept in simple, intuitive terms.">
          <div class="home-suggestion-card__title">
            <span>Explain a concept</span>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 12h14M12 5l7 7-7 7"/></svg>
          </div>
          <div class="home-suggestion-card__desc">Break down distributed systems, cryptography, or algorithms simply.</div>
        </button>
      </div>
    </div>`;
  } else {
    contentHTML = realMessages.map(renderConversationMessage).join("");
  }

  return `
  <main class="feed" id="koda-feed" data-conv-id="${esc(conv?.id || '')}" role="main" aria-label="Conversation feed">
    <div class="feed__inner">
      ${renderCodingSelectionPrompt(s)}
      ${renderCollaborationOptInPrompt(s)}
      ${contentHTML}
    </div>
  </main>`;
}

// ─── Vault panel ──────────────────────────────────────────────────────────────
function renderAccountRow(acct, cooldowns) {
  const uiState = acct._uiState || "ready";
  const cooldownSec = cooldowns[acct.id] || 0;

  // Status dot
  let dotCls = "status-dot--ready";
  if (uiState === "active")    dotCls = "status-dot--active";
  else if (uiState === "cooling")   dotCls = "status-dot--cooling";
  else if (uiState === "exhausted") dotCls = "status-dot--exhausted";
  else if (uiState === "expired" || uiState === "revoked") dotCls = "status-dot--expired";
  else if (uiState === "error") dotCls = "status-dot--error";

  // Row state class
  let rowCls = "";
  if (uiState === "active")  rowCls = "account-row--active";
  else if (uiState === "cooling") rowCls = "account-row--cooling";

  // Quota meter (6 ticks)
  const quotaUsed  = acct.quota_used  || 0;
  const quotaTotal = acct.quota_total || 0;
  const ratio = Math.min(1, quotaUsed / Math.max(1, quotaTotal));
  const TICKS = 6;
  const filledTicks = Math.round(ratio * TICKS);
  const remainingRatio = 1 - ratio;
  const quotaHTML = Array.from({ length: TICKS }, (_, i) => {
    let cls = "quota-tick";
    if (i < filledTicks) {
      // last 2 filled ticks are warn if <20% remaining, all err if 0
      if (remainingRatio === 0) cls += " quota-tick--err";
      else if (remainingRatio < 0.2 && i >= filledTicks - 2) cls += " quota-tick--warn";
    } else {
      cls += " quota-tick--empty";
    }
    return `<div class="${cls}"></div>`;
  }).join("");

  const quotaLabel = `<span class="num" style="font-size:var(--fs-meta);color:var(--tx-3);">${fmt(quotaUsed)}/${fmt(quotaTotal)}</span>`;

  // Tags
  let tag = "";
  if (uiState === "active")   tag = `<span class="chip chip--amber">IN USE</span>`;
  else if (uiState === "cooling")  tag = `<span class="chip chip--idle num">${cooldownSec > 0 ? Math.floor(cooldownSec/60) + ":" + String(cooldownSec%60).padStart(2,"0") : "0:00"}</span>`;
  else if (uiState === "exhausted") tag = `<span class="chip chip--err">EXHAUSTED</span>`;
  else if (uiState === "expired" || uiState === "revoked") tag = `<button class="btn btn--danger" style="height:28px;font-size:var(--fs-meta);" data-action="reconnect-account" data-account-id="${esc(acct.id)}">Reconnect</button>`;

  // Masked key
  const maskedKey = acct.masked_key || (acct.label ? "••••" + acct.label.slice(-4) : "••••????");

  return `
  <div class="account-row ${rowCls}" data-account-id="${esc(acct.id)}" role="row">
    <div class="status-dot ${dotCls}" role="img" aria-label="${esc(uiState)}"></div>
    <div class="account-row__body">
      <div class="account-row__label">${esc(acct.label || acct.id)}</div>
      <div class="account-row__meta">${esc(acct.provider || "")} · <span class="num">${esc(maskedKey)}</span>${acct.resets_at ? ` · resets ${esc(acct.resets_at)}` : ""}</div>
    </div>
    <div class="account-row__right">
      ${tag}
      <div class="quota-meter" title="${quotaUsed} / ${quotaTotal} tokens used" aria-label="Quota: ${Math.round(ratio * 100)}%">${quotaHTML}</div>
      ${quotaLabel}
    </div>
    <button class="reveal-btn" data-action="reveal-key" data-account-id="${esc(acct.id)}" aria-label="Hold to reveal key">
      <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <ellipse cx="8" cy="8" rx="7" ry="4.5" stroke="currentColor" stroke-width="1.5"/>
        <circle cx="8" cy="8" r="2" fill="currentColor"/>
      </svg>
      <div class="reveal-ring" aria-hidden="true"></div>
    </button>
  </div>`;
}

function renderInspector(s) {
  const currentTab = (s.inspectorTab && s.inspectorTab !== "vault") ? s.inspectorTab : "context";
  const open = s.vaultOpen;
  const accounts = s.accounts || [];
  const projects = s.projects || [];
  const activeProjectId = s.activeProjectId || (projects[0] ? projects[0].id : "proj_genesis01");
  const activeProject = projects.find(p => p.id === activeProjectId) || projects[0] || {
    id: "proj_genesis01",
    name: "Genesis Workspace",
    context: [],
  };
  const contextItems = activeProject.context || activeProject.contextItems || [];
  const pinnedItems = contextItems.filter(c => c.pinned);
  const tasks = activeProject.tasks || s.tasks || [];
  const completedTasks = tasks.filter(t => t.status === "completed");

  let pinnedChars = 0;
  for (const item of pinnedItems) {
    pinnedChars += (item.title || "").length + (item.content || "").length;
  }
  const estPinnedTokens = Math.max(1, Math.round(pinnedChars / 4));
  const approvals = s.toolApprovals || [];
  const pendingApprovals = approvals.filter(a => a.status === "pending");

  // Evidence Ledger items (from bootstrap or default verified records)
  const evidenceItems = (s.evidenceLedger && s.evidenceLedger.length > 0) ? s.evidenceLedger : [
    {
      id: "ev_session_guard",
      title: "Cryptographic Loopback Session Token Guard",
      category: "Security",
      status: "Runtime-verified",
      summary: "High-entropy per-boot session token required on mutating and preview API endpoints; rejects unauthorized web scripts with 401.",
      verificationArtifact: "internal/server/auth_test.go:TestSessionAuthorization",
      verifiedAt: "2026-10-30T18:00:00Z"
    },
    {
      id: "ev_context_auth_a1",
      title: "Security Finding A-1 Context-Preview Guard",
      category: "Security",
      status: "Runtime-verified",
      summary: "GET /api/v1/projects/{id}/context-preview strictly enforces session token authorization, preventing unauthorized prompt or context extraction.",
      verificationArtifact: "internal/server/auth_test.go:TestContextPreviewRequiresSessionAuthorization",
      verifiedAt: "2026-10-30T18:05:00Z"
    },
    {
      id: "ev_vault_aes256",
      title: "Local AES-256-GCM Encrypted Vault",
      category: "Security",
      status: "Runtime-verified",
      summary: "Authenticated local encryption of provider credentials via AES-256-GCM. Keys decrypted only in transient memory during active API streaming.",
      verificationArtifact: "internal/security/vault_test.go",
      verifiedAt: "2026-10-30T18:10:00Z"
    },
    {
      id: "ev_dns_rebinding",
      title: "Anti-DNS Rebinding Host/Origin Filter",
      category: "Security",
      status: "Runtime-verified",
      summary: "Loopback daemon validates Host and Origin headers, dropping untrusted external domains with 403 Forbidden before router execution.",
      verificationArtifact: "internal/server/server.go:checkHostAndOrigin",
      verifiedAt: "2026-10-30T18:15:00Z"
    },
    {
      id: "ev_tool_approval_gate",
      title: "Consequential Tool Execution Approval Gate",
      category: "Architecture",
      status: "Runtime-verified",
      summary: "Tier 2 external tools (file creation, shell execution) pause execution to await explicit human operator sign-off with audit logging.",
      verificationArtifact: "internal/store/store_test.go:TestToolApprovals",
      verifiedAt: "2026-10-30T18:20:00Z"
    },
    {
      id: "ev_ast_evaluator",
      title: "Deterministic AST Mathematical Evaluator",
      category: "Runtime",
      status: "Runtime-verified",
      summary: "Built-in math_eval tool executes arithmetic expressions via safe AST parsing with zero shell or eval execution.",
      verificationArtifact: "internal/agent/runtime_test.go",
      verifiedAt: "2026-10-30T18:25:00Z"
    },
    {
      id: "ev_mcp_client",
      title: "Model Context Protocol (MCP) Standard Server",
      category: "Architecture",
      status: "Runtime-verified",
      summary: "Implements MCP 2024-11-05 JSON-RPC specification over HTTP loopback for external IDE and agent tool interop.",
      verificationArtifact: "internal/mcp/client_test.go",
      verifiedAt: "2026-10-30T18:30:00Z"
    },
    {
      id: "ev_snapshot_hasher",
      title: "Deterministic Snapshot Canonical SHA-256 Hashing",
      category: "Verification",
      status: "Runtime-verified",
      summary: "Snapshot export computes canonical byte SHA-256 digest header and integrity verification endpoint.",
      verificationArtifact: "internal/server/server.go:handleVerifySnapshot",
      verifiedAt: "2026-10-30T18:35:00Z"
    },
    {
      id: "ev_byoa_federation",
      title: "Bring-Your-Own-Account (BYOA) Multi-Cloud Federation",
      category: "Architecture",
      status: "Implemented",
      summary: "Unified client adapter layer supporting Gemini 2.0, Claude 3.5 Sonnet, GPT-4o, and DeepSeek with rate-limit tracking.",
      verificationArtifact: "internal/provider/",
      verifiedAt: "2026-10-30T18:40:00Z"
    },
    {
      id: "ev_diagnostic_sandbox",
      title: "Offline Diagnostic Simulation Sandbox",
      category: "Runtime",
      status: "Mocked/Simulated",
      summary: "Deterministic offline fallback provider simulating responses with explicit simulated metadata badge.",
      verificationArtifact: "internal/provider/sandbox.go",
      verifiedAt: "2026-10-30T18:45:00Z"
    },
    {
      id: "ev_cross_model_timeline",
      title: "Cross-Model Consensus Handoff Timeline",
      category: "Architecture",
      status: "Proposed",
      summary: "Multi-agent debate consensus protocol with visual timeline for peer model critique and convergence.",
      verificationArtifact: "Design RFC-007",
      verifiedAt: "2026-10-30T18:50:00Z"
    }
  ];

  const evidenceFilter = s.evidenceFilter || "all";
  const filteredEvidence = evidenceItems.filter(item => {
    if (evidenceFilter === "all") return true;
    if (evidenceFilter === "verified") return item.status === "Runtime-verified";
    if (evidenceFilter === "implemented") return item.status === "Implemented";
    if (evidenceFilter === "simulated") return item.status === "Mocked/Simulated";
    if (evidenceFilter === "proposed") return item.status === "Proposed";
    return true;
  });

  let tabContentHTML = "";

  if (currentTab === "context") {
    const fillPct = Math.min(100, Math.round((estPinnedTokens / 8000) * 100));
    tabContentHTML = `
      <div class="token-bar">
        <div style="display:flex;justify-content:space-between;align-items:center;font-size:12px;">
          <span style="color:var(--text-muted);">Pinned context</span>
          <span class="type-data">~${estPinnedTokens} tok / 8,000</span>
        </div>
        <div class="token-bar__track">
          <div class="token-bar__fill" style="width:${fillPct}%;"></div>
        </div>
        <div style="display:grid;grid-template-columns:1fr 1fr;gap:6px;margin-top:8px;">
          <button type="button" class="btn btn-secondary" style="font-size:11.5px;padding:5px 8px;" data-action="open-add-context">+ Add Note</button>
          <button type="button" class="btn btn-secondary" style="font-size:11.5px;padding:5px 8px;" data-action="open-context-preview">Inspect Prompt</button>
          <button type="button" class="btn btn-secondary" style="font-size:11.5px;padding:5px 8px;" data-action="export-project-json">Export JSON</button>
          <button type="button" class="btn btn-secondary" style="font-size:11.5px;padding:5px 8px;" data-action="open-verify-snapshot">Verify SHA-256</button>
        </div>
      </div>

      <div style="display:flex;flex-direction:column;gap:8px;">
        ${contextItems.length === 0 ? `
          <div class="empty-dry">No pinned project memory.</div>
        ` : contextItems.map(item => {
          const itemChars = (item.title || "").length + (item.content || "").length;
          const itemTokens = Math.max(1, Math.round(itemChars / 4));
          return `
          <details class="memory-item">
            <summary class="memory-item__header">
              <span class="memory-item__title">${esc(item.title)}</span>
              <span class="type-data" style="font-size:11px;color:var(--text-muted);">~${itemTokens} tok</span>
            </summary>
            <div class="memory-item__body">
              <div>${esc(item.content)}</div>
              <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:8px;">
                <button type="button" class="btn btn-secondary" style="font-size:11px;padding:2px 8px;" data-action="toggle-context-pin" data-item-id="${esc(item.id)}">${item.pinned ? "Unpin" : "Pin"}</button>
                <button type="button" class="btn btn-secondary" style="font-size:11px;padding:2px 8px;" data-action="delete-context-item" data-item-id="${esc(item.id)}">Delete</button>
              </div>
            </div>
          </details>`;
        }).join("")}
      </div>
    `;
  } else if (currentTab === "tasks") {
    const curStep = s.workflowStep || 1;
    const stageNames = ['Inspect', 'Plan', 'Implement', 'Test', 'Review', 'Verify', 'Report'];
    const stageTitles = [
      'Repository & Environment Inspection',
      'Structured Task Planning',
      'Surgical Implementation',
      'Automated Test Verification',
      'Security & Policy Review',
      'Chrome DevTools Runtime Audit',
      'Exhibition Runbook & Release Freeze'
    ];
    const stageDescs = [
      'Deep AST analysis, git status check, and environment readiness probe.',
      'Deconstructing high-level objectives into risk-rated, verifiable milestones.',
      'Applying minimal surgical code edits, preserving existing releases and data.',
      'Executing Go unit and integration test suites with zero regression tolerance.',
      'Auditing session authorization, AES-256 vault encryption, and host boundary filters.',
      'Verifying live DOM rendering, execution pill badges, and interactive controls via Chrome MCP.',
      'Generating verified exhibition runbook and computing deterministic SHA-256 release hashes.'
    ];

    tabContentHTML = `
      <!-- Guided Repo-Inspector Workflow Stepper (Feature 6) -->
      <div class="guided-workflow" style="margin-bottom:14px;background:var(--panel);border:1px solid var(--panel-border);border-radius:10px;padding:12px;">
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
          <span style="font-size:11px;font-weight:700;letter-spacing:0.04em;text-transform:uppercase;color:var(--text);">Engineering Workflow</span>
          <span class="type-data" style="font-size:11px;color:var(--text-muted);">${curStep}/7 STAGES</span>
        </div>
        <div class="stepper" style="display:flex;gap:4px;margin-bottom:10px;">
          ${stageNames.map((step, idx) => {
            const num = idx + 1;
            const isDone = num < curStep;
            const isCur = num === curStep;
            return `<div style="flex:1;height:4px;border-radius:2px;background:${isDone ? '#ffffff' : isCur ? 'rgba(255,255,255,0.7)' : 'rgba(255,255,255,0.15)'};" title="Stage ${num}: ${step}"></div>`;
          }).join('')}
        </div>
        <div style="font-size:12.5px;font-weight:600;margin-bottom:2px;color:var(--text);">
          Stage ${curStep}: ${stageTitles[curStep - 1]}
        </div>
        <div style="font-size:11.5px;color:var(--text-muted);line-height:1.4;margin-bottom:10px;">
          ${stageDescs[curStep - 1]}
        </div>
        <div style="display:flex;gap:6px;">
          <button type="button" class="btn btn-secondary" style="font-size:11px;padding:3px 8px;" data-action="prev-workflow-step" ${curStep <= 1 ? 'disabled' : ''}>← Back</button>
          <button type="button" class="btn btn-secondary" style="font-size:11px;padding:3px 8px;" data-action="next-workflow-step" ${curStep >= 7 ? 'disabled' : ''}>Advance Stage →</button>
          <button type="button" class="btn btn-secondary" style="font-size:11px;padding:3px 8px;margin-left:auto;" data-action="reset-workflow-step">Reset</button>
        </div>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
        <span style="font-size:12px;color:var(--text-muted);">${completedTasks.length}/${tasks.length} done</span>
        <button type="button" class="btn btn-secondary" style="font-size:11.5px;padding:4px 8px;" data-action="open-add-task">+ New Task</button>
      </div>

      <div style="display:flex;flex-direction:column;gap:6px;">
        ${tasks.length === 0 ? `
          <div class="empty-dry">No tasks in active project.</div>
        ` : tasks.map(t => `
          <div class="task-item" style="display:flex;align-items:center;justify-content:space-between;padding:8px 12px;background:var(--panel);border:1px solid var(--panel-border);border-radius:10px;gap:8px;">
            <label style="display:flex;align-items:center;gap:8px;cursor:pointer;flex:1;min-width:0;">
              <input type="checkbox" ${t.status === 'completed' ? 'checked' : ''} data-action="toggle-task-status" data-task-id="${esc(t.id)}" style="accent-color:#ffffff;">
              <span style="font-size:13px;${t.status === 'completed' ? 'text-decoration:line-through;color:var(--text-muted);' : ''}">${esc(t.title)}</span>
            </label>
            <button type="button" class="btn-icon" data-action="delete-task" data-task-id="${esc(t.id)}" title="Delete task" style="width:24px;height:24px;font-size:12px;">✕</button>
          </div>
        `).join("")}
      </div>
    `;
  } else if (currentTab === "tools") {
    tabContentHTML = `
      <!-- Permission-Tier Explainer (Feature 4) -->
      <details class="permission-explainer" style="margin-bottom:12px;background:var(--panel);border:1px solid var(--panel-border);border-radius:10px;padding:10px;">
        <summary style="font-size:12px;font-weight:700;cursor:pointer;display:flex;align-items:center;justify-content:space-between;">
          <span>Permission Policy (Tiers 0, 1, 2)</span>
          <span class="type-data" style="font-size:11px;color:var(--text-muted);">View Policies ▾</span>
        </summary>
        <div style="display:flex;flex-direction:column;gap:8px;margin-top:10px;font-size:12px;line-height:1.4;">
          <div style="border-left:2px solid #ffffff;padding-left:8px;">
            <strong style="color:#ffffff;">Tier 0 — Autonomous Read-Only</strong>
            <div style="color:var(--text-muted);font-size:11.5px;">Context queries, prompt previews, token metrics. Non-mutating; guarded by loopback session token to prevent external web probing.</div>
          </div>
          <div style="border-left:2px solid #8b929e;padding-left:8px;">
            <strong style="color:#ffffff;">Tier 1 — Workspace Mutation</strong>
            <div style="color:var(--text-muted);font-size:11.5px;">Project notes, pinned architecture memory, task state, snapshot export. Requires operator session token and records an audit log event.</div>
          </div>
          <div style="border-left:2px solid #e7e9ee;padding-left:8px;">
            <strong style="color:#ffffff;">Tier 2 — Restricted External Execution</strong>
            <div style="color:var(--text-muted);font-size:11.5px;">Shell commands, file modifications, outbound networking. Requires explicit operator cryptographic sign-off via the approval queue below.</div>
          </div>
        </div>
      </details>

      <div style="margin-bottom:12px;">
        <button type="button" class="btn btn-secondary" style="width:100%;font-size:12px;padding:8px;" data-action="request-demo-tool">
          Trigger Tool Gate
        </button>
      </div>

      <div style="display:flex;flex-direction:column;gap:8px;">
        ${approvals.length === 0 ? `
          <div class="empty-dry">No pending tool approvals.</div>
        ` : approvals.map(a => {
          const isPending = a.status === "pending";
          const isApproved = a.status === "approved" || a.status === "executed";
          const statusDot = isPending ? `<span class="status-indicator status-indicator--pending"></span>` : isApproved ? `<span class="status-indicator status-indicator--approved"></span>` : `<span class="status-indicator status-indicator--rejected"></span>`;
          const statusText = isPending ? "Pending approval" : isApproved ? "Approved" : "Rejected";

          return `
          <div class="approval-card" style="padding:12px;background:var(--panel);border:1px solid var(--panel-border);border-radius:10px;display:flex;flex-direction:column;gap:8px;">
            <div style="display:flex;align-items:center;justify-content:space-between;">
              <span class="type-data" style="font-weight:600;font-size:12px;">${esc(a.toolId)}</span>
              <span style="display:inline-flex;align-items:center;gap:6px;font-size:11px;color:var(--text-muted);">${statusDot}${esc(statusText)}</span>
            </div>
            <div style="font-size:12.5px;color:var(--text-muted);line-height:1.4;">${esc(a.reason || 'Consequential tool execution requested')}</div>
            ${isPending ? `
            <div style="display:flex;gap:8px;margin-top:4px;">
              <button type="button" class="btn btn-secondary" style="flex:1;padding:6px;font-size:12px;font-weight:600;" data-action="resolve-approval" data-approval-id="${esc(a.id)}" data-decision="approve">Approve</button>
              <button type="button" class="btn btn-secondary" style="flex:1;padding:6px;font-size:12px;font-weight:600;" data-action="resolve-approval" data-approval-id="${esc(a.id)}" data-decision="deny">Reject</button>
            </div>
            ` : ""}
          </div>`;
        }).join("")}
      </div>
    `;
  } else if (currentTab === "evidence") {
    // Evidence Ledger Tab (Feature 1)
    tabContentHTML = `
      <div style="display:flex;gap:6px;overflow-x:auto;white-space:nowrap;scrollbar-width:none;-webkit-overflow-scrolling:touch;padding-bottom:4px;margin-bottom:12px;">
        <button type="button" class="btn btn-secondary ${evidenceFilter === 'all' ? 'is-active' : ''}" style="font-size:11px;padding:3px 8px;flex-shrink:0;${evidenceFilter === 'all' ? 'background:#fff;color:#000;' : ''}" data-action="set-evidence-filter" data-filter="all">All (${evidenceItems.length})</button>
        <button type="button" class="btn btn-secondary ${evidenceFilter === 'verified' ? 'is-active' : ''}" style="font-size:11px;padding:3px 8px;flex-shrink:0;${evidenceFilter === 'verified' ? 'background:#fff;color:#000;' : ''}" data-action="set-evidence-filter" data-filter="verified">Verified</button>
        <button type="button" class="btn btn-secondary ${evidenceFilter === 'implemented' ? 'is-active' : ''}" style="font-size:11px;padding:3px 8px;flex-shrink:0;${evidenceFilter === 'implemented' ? 'background:#fff;color:#000;' : ''}" data-action="set-evidence-filter" data-filter="implemented">Implemented</button>
        <button type="button" class="btn btn-secondary ${evidenceFilter === 'simulated' ? 'is-active' : ''}" style="font-size:11px;padding:3px 8px;flex-shrink:0;${evidenceFilter === 'simulated' ? 'background:#fff;color:#000;' : ''}" data-action="set-evidence-filter" data-filter="simulated">Simulated</button>
        <button type="button" class="btn btn-secondary ${evidenceFilter === 'proposed' ? 'is-active' : ''}" style="font-size:11px;padding:3px 8px;flex-shrink:0;${evidenceFilter === 'proposed' ? 'background:#fff;color:#000;' : ''}" data-action="set-evidence-filter" data-filter="proposed">Proposed</button>
      </div>

      <div style="display:flex;flex-direction:column;gap:8px;">
        ${filteredEvidence.length === 0 ? `
          <div class="empty-dry">No evidence items match filter.</div>
        ` : filteredEvidence.map(item => {
          let badgeHTML = "";
          if (item.status === "Runtime-verified") {
            badgeHTML = `<span class="chip type-data" style="font-size:10px;border-color:rgba(255,255,255,0.4);"><span class="status-indicator status-indicator--approved" style="display:inline-block;width:6px;height:6px;border-radius:50%;margin-right:4px;"></span>Verified</span>`;
          } else if (item.status === "Implemented") {
            badgeHTML = `<span class="chip type-data" style="font-size:10px;border-color:rgba(255,255,255,0.25);"><span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#ffffff;margin-right:4px;"></span>Implemented</span>`;
          } else if (item.status === "Mocked/Simulated") {
            badgeHTML = `<span class="chip type-data" style="font-size:10px;border-color:rgba(255,255,255,0.2);"><span class="status-indicator status-indicator--pending" style="display:inline-block;width:6px;height:6px;border-radius:50%;margin-right:4px;"></span>Simulated</span>`;
          } else {
            badgeHTML = `<span class="chip type-data" style="font-size:10px;border-style:dashed;color:var(--text-muted);"><span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#666666;margin-right:4px;"></span>Proposed</span>`;
          }

          const isExpanded = !!(s.expandedEvidence && s.expandedEvidence[item.id]);

          return `
          <div class="evidence-card" style="padding:10px 12px;background:var(--panel);border:1px solid var(--panel-border);border-radius:10px;display:flex;flex-direction:column;gap:6px;">
            <div style="display:flex;align-items:flex-start;justify-content:space-between;gap:6px;">
              <div>
                <span class="type-data" style="font-size:9.5px;color:var(--text-muted);text-transform:uppercase;letter-spacing:0.04em;">${esc(item.category)}</span>
                <div style="font-size:12.5px;font-weight:700;color:var(--text);margin-top:2px;">${esc(item.title)}</div>
              </div>
              ${badgeHTML}
            </div>
            <div class="evidence-summary" style="${isExpanded ? '' : 'display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;'}font-size:11.5px;color:var(--text-muted);line-height:1.4;">
              ${esc(item.summary)}
            </div>
            <button type="button" class="btn-text" style="align-self:flex-start;padding:0;background:none;border:none;color:var(--text-muted);font-size:11px;cursor:pointer;text-decoration:underline;margin-top:2px;" data-action="toggle-evidence-expand" data-id="${esc(item.id)}">
              ${isExpanded ? 'Show less' : 'Show more'}
            </button>
            ${item.verificationArtifact ? `
              <div class="type-data" style="font-size:10.5px;color:var(--text-muted);background:rgba(255,255,255,0.03);padding:3px 6px;border-radius:4px;word-break:break-all;">
                Ref: ${esc(item.verificationArtifact)}
              </div>
            ` : ''}
          </div>`;
        }).join("")}
      </div>
    `;
  }

  return `
  <aside class="vault ${open ? 'is-open' : ''}" data-open="${open}" role="complementary" aria-label="Project Inspector">
    <div class="vault__header" style="display:flex;align-items:center;justify-content:space-between;padding:12px 14px;border-bottom:1px solid var(--panel-border);">
      <div style="display:flex;align-items:center;gap:8px;">
        <span style="font-size:13.5px;font-weight:700;flex-shrink:0;">Inspector</span>
        <span class="vault__badge" style="font-size:10px;">RUNTIME</span>
      </div>
      <div style="display:flex;align-items:center;gap:8px;">
        <span class="type-data" style="font-size:11px;color:var(--text-muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:140px;display:inline-block;text-align:right;" title="${esc(activeProject.name || "Workspace")}">${esc(activeProject.name || "Workspace")}</span>
        <button type="button" class="btn-icon" data-action="toggle-inspector" title="Close Inspector" aria-label="Close Inspector" style="width:26px;height:26px;padding:0;border-radius:6px;">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M18 6 6 18M6 6l12 12"/></svg>
        </button>
      </div>
    </div>

    <div class="vault__tabs" role="tablist">
      <button class="vault__tab ${currentTab === 'context' ? 'is-active' : ''}" role="tab" aria-selected="${currentTab === 'context'}" data-action="set-inspector-tab" data-tab="context">
        Memory <span class="vault__badge">${pinnedItems.length}</span>
      </button>
      <button class="vault__tab ${currentTab === 'tasks' ? 'is-active' : ''}" role="tab" aria-selected="${currentTab === 'tasks'}" data-action="set-inspector-tab" data-tab="tasks">
        Tasks <span class="vault__badge">${tasks.length}</span>
      </button>
      <button class="vault__tab ${currentTab === 'tools' ? 'is-active' : ''}" role="tab" aria-selected="${currentTab === 'tools'}" data-action="set-inspector-tab" data-tab="tools">
        Approvals <span class="vault__badge">${pendingApprovals.length || approvals.length}</span>
      </button>
      <button class="vault__tab ${currentTab === 'evidence' ? 'is-active' : ''}" role="tab" aria-selected="${currentTab === 'evidence'}" data-action="set-inspector-tab" data-tab="evidence">
        Evidence <span class="vault__badge">${evidenceItems.length}</span>
      </button>
    </div>

    <div class="vault__content">
      ${tabContentHTML}
    </div>
  </aside>`;
}

function renderVault(s) {
  return renderInspector(s);
}

// ─── Composer ─────────────────────────────────────────────────────────────────
function renderComposer(s) {
  const c = s.composer || {};
  const isSending = c.state === "sending";
  const isLocked  = c.state === "locked";
  const isEmpty   = !c.draft || !c.draft.trim();
  const sendDisabled = isEmpty || isSending || isLocked;
  const isAuto = (s.routingMode === "auto") || (s.router && s.router.mode === "auto") || (!s.routingMode && (!s.router || s.router.mode !== "manual"));

  return `
  <section class="comp" id="koda-composer" aria-label="Composer">
    <div class="composer-bar">
      ${isAuto ? `
        <button type="button" class="composer-mode-badge" data-action="switch-to-manual-mode" title="Routing: Auto (Koda chooses). Click to switch to Manual mode." aria-label="Auto: Koda chooses" style="background:rgba(255,255,255,0.06);border:1px solid var(--panel-border);color:var(--text);font-size:12px;font-weight:600;padding:6px 12px;border-radius:8px;cursor:pointer;display:inline-flex;align-items:center;gap:6px;flex-shrink:0;">
          <span style="width:7px;height:7px;border-radius:50%;background:#10b981;display:inline-block;"></span>
          Auto: Koda chooses
        </button>
      ` : (() => {
        const execs = (s.executableModels || []).filter(m => m.executable);
        const activeProv = (s.selectedProviderId || "").toLowerCase();
        const activeMod = (s.selectedModelId || "").trim();
        const current = execs.find(m => m.providerId === activeProv && m.modelId === activeMod) || execs[0];
        const provLabels = { gemini: "Gemini", anthropic: "Claude", claude: "Claude", openai: "ChatGPT", chatgpt: "ChatGPT", deepseek: "DeepSeek", perplexity: "Perplexity" };
        const currentLabel = current ? `${provLabels[current.providerId] || current.providerId} · ${current.displayName || current.modelId}` : "Select Model";
        return `
        <div class="composer-manual-wrap" style="position:relative;display:inline-flex;align-items:center;gap:6px;flex-shrink:0;">
          <button type="button" data-action="toggle-model-menu" style="display:inline-flex;align-items:center;gap:7px;font-size:12px;font-weight:600;padding:6px 11px;background:rgba(255,255,255,0.06);border:1px solid var(--panel-border);border-radius:8px;color:var(--text);cursor:pointer;">
            <span style="width:6px;height:6px;border-radius:50%;background:#3b82f6;display:inline-block;"></span>
            <span>${esc(currentLabel)}</span>
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" style="opacity:0.7;"><path d="m6 9 6 6 6-6"/></svg>
          </button>
          <button type="button" class="btn-icon" data-action="switch-to-auto-mode" title="Switch back to Auto Mode" aria-label="Switch back to Auto Mode" style="font-size:11px;padding:4px 8px;background:rgba(255,255,255,0.04);border:1px solid var(--panel-border);color:var(--text-muted);border-radius:6px;cursor:pointer;">
            Auto ↺
          </button>
          ${s.modelMenuOpen ? `
            <div style="position:absolute;bottom:calc(100% + 8px);left:0;min-width:260px;background:#0a0c10;border:1px solid rgba(255,255,255,0.14);border-radius:12px;padding:6px;box-shadow:0 16px 40px rgba(0,0,0,0.88);z-index:5000;display:flex;flex-direction:column;gap:2px;">
              <div style="padding:5px 9px;font-size:10px;font-family:var(--font-mono);text-transform:uppercase;letter-spacing:0.06em;color:var(--text-muted);">Select Cloud Model</div>
              ${execs.length > 0 ? execs.map(m => {
                const isSel = current && m.key === current.key;
                const pName = provLabels[(m.providerId || "").toLowerCase()] || m.providerId;
                return `
                <button type="button" data-action="pick-manual-model" data-provider="${esc(m.providerId)}" data-model="${esc(m.modelId)}" style="display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;padding:8px 10px;border-radius:8px;border:none;background:${isSel ? 'rgba(255,255,255,0.09)' : 'transparent'};color:var(--text);font-size:12.5px;text-align:left;cursor:pointer;">
                  <span style="display:flex;align-items:center;gap:8px;">
                    <span style="font-size:10.5px;font-family:var(--font-mono);padding:2px 6px;border-radius:5px;background:rgba(255,255,255,0.06);color:var(--text-muted);min-width:68px;text-align:center;">${esc(pName)}</span>
                    <span style="font-weight:${isSel ? '700' : '500'};">${esc(m.displayName || m.modelId)}</span>
                  </span>
                  ${isSel ? `<span style="color:#10b981;font-size:12px;">✓</span>` : ""}
                </button>`;
              }).join("") : `<div style="padding:10px;font-size:12px;color:var(--text-muted);">Connect an API key first.</div>`}
            </div>
          ` : ""}
        </div>`;
      })()}

      <textarea
        id="koda-textarea"
        name="koda-textarea"
        class="composer-textarea"
        placeholder="Ask Koda"
        rows="1"
        aria-label="Message input"
        style="outline:none!important;outline-width:0!important;border:none!important;box-shadow:none!important;-webkit-tap-highlight-color:transparent;opacity:1;cursor:text;"
      >${esc(c.draft || "")}</textarea>

      <button
        class="btn-icon composer-send-btn"
        type="button"
        id="koda-send"
        data-action="${isSending ? 'stop-stream' : 'send'}"
        ${sendDisabled && !isSending ? 'disabled' : ''}
        title="${isSending ? 'Stop stream' : 'Send message (Enter)'}"
        aria-label="${isSending ? 'Stop stream' : 'Send message'}"
        style="border-radius:10px;width:34px;height:34px;flex-shrink:0;"
      >
        ${isSending
          ? `<svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>`
          : `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12 14-7-7 14-2-5-5-2z"/></svg>`}
      </button>
    </div>
  </section>`;
}

// ─── Coding Task Selection Gate ───────────────────────────────────────────────
function renderCodingSelectionPrompt(s) {
  const task = s.pendingCodingTask;
  if (!task) return "";

  const eligible = task.eligibleProviders || (task.details && task.details.eligibleProviders) || [];
  const unavailable = task.unavailableProviders || (task.details && task.details.unavailableProviders) || [];

  return `
  <div class="message-card" style="margin-bottom:16px;" role="region" aria-label="Coding selection gate">
    <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
      <div style="display:flex;align-items:center;gap:8px;">
        <span class="status-indicator status-indicator--pending"></span>
        <span style="font-weight:700;font-size:13px;">Coding task detected</span>
      </div>
      <span class="chip type-data" style="font-size:11px;">Policy: Ask each time</span>
    </div>
    <p style="font-size:14px;color:var(--text-muted);margin:0 0 12px;line-height:1.5;">
      In accordance with your routing policy, select which provider executes this coding turn:
    </p>
    <div style="display:flex;flex-wrap:wrap;gap:8px;margin-bottom:12px;">
      ${eligible.map(p => `
        <button type="button" class="btn btn-secondary" data-action="confirm-coding-provider" data-provider="${esc(p.providerId)}" data-model="${esc(p.modelId)}" style="font-size:12px;padding:6px 12px;display:inline-flex;align-items:center;gap:6px;">
          <span>${esc(p.modelName || p.modelId)}</span>
          <span class="type-data" style="color:var(--text-muted);font-size:11px;">(${esc(p.providerName)})</span>
        </button>
      `).join("")}
    </div>
    ${unavailable.length > 0 ? `
    <div style="padding-top:8px;border-top:1px solid var(--line);font-size:12px;color:var(--text-muted);">
      Unavailable: ${unavailable.map(u => `${esc(u.name)} (${esc(u.reason)})`).join(" · ")}
    </div>` : ""}
  </div>`;
}

// ─── Multi-Model Collaboration Opt-In Gate ────────────────────────────────────
function renderCollaborationOptInPrompt(s) {
  const c = s.pendingCollaboration;
  if (!c) return "";

  return `
  <div class="message-card" style="margin-bottom:16px;" role="region" aria-label="Collaboration gate">
    <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
      <div style="display:flex;align-items:center;gap:8px;">
        <span class="status-indicator status-indicator--pending"></span>
        <span style="font-weight:700;font-size:13px;">Multi-model collaboration opt-in</span>
      </div>
      <span class="chip type-data" style="font-size:11px;">Off by default</span>
    </div>
    <p style="font-size:14px;color:var(--text-muted);margin:0 0 12px;line-height:1.5;">
      Collaboration queries ${(c.targets || []).length} models concurrently. Do you wish to opt in for this request?
    </p>
    <div style="display:flex;gap:8px;">
      <button type="button" class="btn btn-primary" data-action="confirm-collaboration-opt-in" style="font-size:12px;padding:6px 14px;">Opt in &amp; collaborate</button>
      <button type="button" class="btn btn-secondary" data-action="cancel-collaboration" style="font-size:12px;padding:6px 14px;">Cancel (single model)</button>
    </div>
  </div>`;
}

// --- Settings & Workspace Modal (Removed - ready to be rebuilt from scratch) ---
function renderAccountCenterOverlay(s) {
  // Legacy settings & providers modal removed per user instruction.
  // Ready to be built from scratch.
  return "";
}
function renderToast(s) {
  if (!s.toast) return "";
  return `<div class="toast toast--${esc(s.toast.kind)}" role="alert">${esc(s.toast.msg)}</div>`;
}

// ─── Scroll pill ──────────────────────────────────────────────────────────────
export function updateScrollPill(atBottom, isStreaming) {
  const wrap = document.getElementById("koda-scroll-pill-wrap");
  if (!wrap) return;
  if (atBottom) {
    wrap.innerHTML = "";
    return;
  }
  if (isStreaming) {
    wrap.innerHTML = `<button class="scroll-pill is-streaming" data-action="scroll-to-bottom" aria-label="New output"><span class="pill-dot"></span><span>↓ New output</span></button>`;
  } else {
    wrap.innerHTML = `<button class="scroll-pill is-idle" data-action="scroll-to-bottom" title="Scroll to bottom" aria-label="Scroll to bottom"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg></button>`;
  }
}

function renderScrollPill(s) {
  let inner = "";
  if (!s.scrollAtBottom) {
    if (s.conn === "live") {
      inner = `<button class="scroll-pill is-streaming" data-action="scroll-to-bottom" aria-label="New output"><span class="pill-dot"></span><span>↓ New output</span></button>`;
    } else {
      inner = `<button class="scroll-pill is-idle" data-action="scroll-to-bottom" title="Scroll to bottom" aria-label="Scroll to bottom"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg></button>`;
    }
  }
  return `<div id="koda-scroll-pill-wrap">${inner}</div>`;
}

// ─── Scrim ────────────────────────────────────────────────────────────────────
function renderScrim(s) {
  if (!s.vaultOpen && !s.routerOpen) return "";
  return `<div class="scrim" data-action="close-sheets" aria-hidden="true"></div>`;
}

// ─── Context Preview Modal ────────────────────────────────────────────────────
function renderContextPreviewModal(s) {
  if (!s.contextPreviewModal) return "";
  const preview = s.contextPreviewModal;
  const promptText = preview.assembledPrompt || preview.prompt || JSON.stringify(preview, null, 2);
  const tokenEst = preview.estimatedTokens || Math.max(1, Math.round(promptText.length / 4));

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="context-preview-title">
    <div class="gateway-overlay-card" style="max-width:700px;max-height:85vh;overflow-y:auto;padding:var(--s-5);">
      <div class="gateway-overlay-header" style="margin-bottom:var(--s-3);display:flex;align-items:center;justify-content:space-between;">
        <div class="gateway-overlay-badge">
          <span class="gateway-badge-dot"></span>
          <span>SYSTEM PROMPT &amp; ASSEMBLED CONTEXT</span>
        </div>
        <button type="button" class="gateway-close-btn" data-action="close-context-preview" aria-label="Close">✕</button>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:var(--s-3);">
        <h2 id="context-preview-title" style="margin:0;font-family:var(--font-display);font-size:20px;font-weight:900;color:var(--line);">Injected Project Context</h2>
        <span class="mono token-badge">~${tokenEst} Tokens</span>
      </div>

      <p style="font-size:12.5px;color:var(--text-muted);margin-bottom:var(--s-3);line-height:1.45;">
        This ledger preview shows the exact system prompt prefix assembled from pinned workspace instructions and notes before passing to the model.
      </p>

      <pre style="font-family:var(--font-mono);font-size:11px;line-height:1.45;color:var(--line);background:rgba(255, 255, 255, 0.06);border:1.5px solid var(--line);border-radius:0;padding:var(--s-3);max-height:50vh;overflow-y:auto;white-space:pre-wrap;word-break:break-word;box-shadow:inset 1px 1px 0 var(--line);">${esc(promptText)}</pre>

      <div style="display:flex;justify-content:flex-end;margin-top:var(--s-4);">
        <button type="button" class="btn btn-secondary" style="height:32px;padding:0 14px;font-weight:700;" data-action="close-context-preview">Close</button>
      </div>
    </div>
  </div>`;
}

// ─── Add Context Modal ────────────────────────────────────────────────────────
function renderAddContextModal(s) {
  if (!s.addContextModalOpen) return "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="add-context-title">
    <div class="gateway-overlay-card" style="max-width:540px;max-height:85vh;overflow-y:auto;padding:var(--s-5);">
      <div class="gateway-overlay-header" style="margin-bottom:var(--s-3);display:flex;align-items:center;justify-content:space-between;">
        <div class="gateway-overlay-badge">
          <span class="gateway-badge-dot"></span>
          <span>WORKSPACE CONTEXT</span>
        </div>
        <button type="button" class="gateway-close-btn" data-action="close-add-context" aria-label="Close">✕</button>
      </div>

      <h2 id="add-context-title" style="margin:0 0 var(--s-2) 0;font-family:var(--font-display);font-size:20px;font-weight:900;color:var(--line);">Add Project Note or Rule</h2>
      <p style="font-size:12.5px;color:var(--text-muted);margin-bottom:var(--s-4);line-height:1.45;">
        Pin project objectives, architecture rules, or domain constraints to anchor the model across conversation threads.
      </p>

      <div style="display:flex;flex-direction:column;gap:var(--s-3);">
        <div>
          <label class="mono" style="display:block;font-size:11px;font-weight:700;color:var(--line);margin-bottom:4px;text-transform:uppercase;">Title</label>
          <input id="context-item-title" type="text" class="input" style="width:100%;height:34px;padding:0 var(--s-2);border-radius:0;font-size:13px;color:var(--line);background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);" placeholder="e.g. Architecture Guideline or System Rule" />
        </div>

        <div>
          <label class="mono" style="display:block;font-size:11px;font-weight:700;color:var(--line);margin-bottom:4px;text-transform:uppercase;">Kind</label>
          <select id="context-item-kind" class="input" style="width:100%;height:34px;padding:0 var(--s-2);border-radius:0;font-size:13px;color:var(--line);background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);">
            <option value="memory_note">Note (Project Fact / Memory)</option>
            <option value="architecture_pin">Instruction (Persistent Rule / Guardrail)</option>
            <option value="file_snippet">Reference (Specification / Outline)</option>
          </select>
        </div>

        <div>
          <label class="mono" style="display:block;font-size:11px;font-weight:700;color:var(--line);margin-bottom:4px;text-transform:uppercase;">Content</label>
          <textarea id="context-item-content" rows="4" style="width:100%;padding:var(--s-2);border-radius:0;font-size:13px;color:var(--line);background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);font-family:var(--font-body);resize:vertical;" placeholder="Enter context text that should be injected into the prompt..."></textarea>
        </div>

        <div style="display:flex;align-items:center;gap:var(--s-2);margin-top:var(--s-1);">
          <input type="checkbox" id="context-item-pinned" checked style="accent-color:#ffffff;cursor:pointer;" />
          <label for="context-item-pinned" style="font-size:12.5px;color:var(--line);cursor:pointer;font-weight:600;">Pin to system prompt immediately</label>
        </div>

        <div style="display:flex;justify-content:flex-end;gap:var(--s-2);margin-top:var(--s-3);">
          <button type="button" class="btn btn-secondary" style="height:32px;padding:0 14px;font-weight:700;" data-action="close-add-context">Cancel</button>
          <button type="button" class="btn btn-primary" style="height:32px;padding:0 16px;font-weight:700;" data-action="submit-add-context">Save Context Item</button>
        </div>
      </div>
    </div>
  </div>`;
}

// ─── Add Task Modal ───────────────────────────────────────────────────────────
function renderAddTaskModal(s) {
  if (!s.addTaskModalOpen) return "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="add-task-title">
    <div class="gateway-overlay-card" style="max-width:480px;padding:var(--s-5);">
      <div class="gateway-overlay-header" style="margin-bottom:var(--s-3);display:flex;align-items:center;justify-content:space-between;">
        <span class="mono" id="add-task-title" style="font-weight:800;font-size:13px;color:var(--line);text-transform:uppercase;letter-spacing:0.04em;">New Action Item</span>
        <button type="button" class="gateway-close-btn" data-action="close-add-task" aria-label="Close">✕</button>
      </div>
      <form id="add-task-form" onsubmit="return false;" style="display:flex;flex-direction:column;gap:var(--s-3);">
        <div>
          <label class="mono" style="display:block;margin-bottom:4px;font-size:10.5px;font-weight:700;color:var(--text-muted);text-transform:uppercase;">TASK TITLE</label>
          <input type="text" id="task-title-input" class="input" placeholder="e.g., Audit session token entropy generation" style="width:100%;height:34px;padding:0 8px;background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);border-radius:0;color:var(--line);font-size:13px;" required autofocus>
        </div>
        <div>
          <label class="mono" style="display:block;margin-bottom:4px;font-size:10.5px;font-weight:700;color:var(--text-muted);text-transform:uppercase;">DESCRIPTION (OPTIONAL)</label>
          <textarea id="task-desc-input" placeholder="Detailed requirements, criteria, or context..." style="width:100%;height:64px;padding:6px 8px;background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);border-radius:0;color:var(--line);font-size:12px;font-family:var(--font-body);resize:vertical;"></textarea>
        </div>
        <div>
          <label class="mono" style="display:block;margin-bottom:4px;font-size:10.5px;font-weight:700;color:var(--text-muted);text-transform:uppercase;">PRIORITY</label>
          <select id="task-priority-input" class="input" style="width:100%;height:34px;padding:0 8px;background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);border-radius:0;color:var(--line);font-size:12px;">
            <option value="medium" selected>Medium</option>
            <option value="high">High</option>
            <option value="low">Low</option>
          </select>
        </div>
        <div style="display:flex;gap:var(--s-2);justify-content:flex-end;margin-top:var(--s-2);">
          <button type="button" class="btn btn-secondary" data-action="close-add-task" style="height:32px;font-size:12px;padding:0 12px;font-weight:700;">Cancel</button>
          <button type="button" class="btn btn-primary" data-action="submit-add-task" style="height:32px;font-size:12px;padding:0 14px;font-weight:700;">Save Task</button>
        </div>
      </form>
    </div>
  </div>`;
}
// ─── Workspace Search Modal ───────────────────────────────────────────────────
function renderSearchModal(s) {
  if (!s.searchModalOpen) return "";
  const results = s.searchResults || [];
  const query = s.searchQuery || "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="search-modal-title">
    <div class="gateway-overlay-card" style="max-width:640px;max-height:85vh;overflow-y:auto;padding:var(--s-5);">
      <div class="gateway-overlay-header" style="margin-bottom:var(--s-3);display:flex;align-items:center;justify-content:space-between;">
        <span class="mono" id="search-modal-title" style="font-weight:800;font-size:13px;color:var(--line);text-transform:uppercase;letter-spacing:0.04em;">Local Workspace Search</span>
        <button type="button" class="gateway-close-btn" data-action="close-search-modal" aria-label="Close">✕</button>
      </div>
      <div style="margin-bottom:var(--s-3);">
        <input type="text" id="workspace-search-input" value="${esc(query)}" placeholder="Search notes, tasks, and conversations..." style="width:100%;height:36px;padding:0 10px;background:rgba(255, 255, 255, 0.04);border:1.5px solid var(--line);border-radius:0;color:var(--line);font-size:13px;" autofocus>
      </div>
      <div style="display:flex;flex-direction:column;gap:var(--s-2);">
        ${query && results.length === 0 ? `
          <div class="empty-state" style="padding:var(--s-4);text-align:center;color:var(--text-muted);font-size:12px;border:1.5px dashed var(--line);border-radius:var(--radius-btn);background:rgba(255, 255, 255, 0.04);">
            No matching items found for <strong>"${esc(query)}"</strong>.
          </div>
        ` : results.map(r => `
          <div class="well surface" style="padding:var(--s-2) var(--s-3);border-radius:var(--radius-btn);border:1.5px solid var(--line);background:rgba(255, 255, 255, 0.04);box-shadow:2px 2px 0 var(--line);">
            <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:2px;">
              <div style="display:flex;align-items:center;gap:6px;">
                <span class="mono" style="font-size:9px;padding:1px 5px;text-transform:uppercase;background:rgba(255, 255, 255, 0.06);border:1px solid var(--line);border-radius:2px;font-weight:700;">${esc(r.type)}</span>
                <span style="font-size:12px;font-weight:700;color:var(--line);">${esc(r.title)}</span>
              </div>
              <span class="mono" style="font-size:9px;font-weight:700;color:var(--text-muted);">Score ${r.score}</span>
            </div>
            ${r.details ? `<div style="font-size:10.5px;color:var(--text-muted);margin-bottom:2px;">${esc(r.details)}</div>` : ''}
            <div style="font-size:11px;color:var(--line);line-height:1.35;font-family:var(--font-mono);background:rgba(255, 255, 255, 0.06);padding:4px 6px;border:1px solid var(--line);border-radius:2px;">
              ${esc(r.snippet)}
            </div>
          </div>
        `).join('')}
      </div>
    </div>
  </div>`;
}

// ─── Google OAuth Info & Setup Modal ─────────────────────────────────────────
function renderGoogleAuthModal(s) {
  if (!s.googleAuthModalOpen) return "";

  const isDemo = !!s.isWebDemo;
  const isConfigured = !!s.googleAuth?.configured;

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="google-auth-modal-title">
    <div class="gateway-overlay-card" style="max-width:560px;text-align:left;">
      <div style="display:flex;align-items:center;justify-content:space-between;border-bottom:1.5px solid var(--line);padding-bottom:var(--s-3);margin-bottom:var(--s-3);">
        <div style="display:flex;align-items:center;gap:8px;">
          <svg width="20" height="20" viewBox="0 0 24 24"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>
          <span class="mono" id="google-auth-modal-title" style="font-weight:800;font-size:13px;color:var(--line);text-transform:uppercase;">Google OpenID Connect Authentication</span>
        </div>
        <button type="button" class="gateway-close-btn" data-action="close-google-auth-info" aria-label="Close">✕</button>
      </div>

      <div style="font-size:var(--fs-meta);color:var(--text-muted);line-height:1.5;margin-bottom:var(--s-3);">
        <div style="padding:var(--s-3);background:rgba(255, 255, 255, 0.04);border:1px solid var(--line);border-radius:var(--radius-btn);margin-bottom:var(--s-3);">
          <div style="font-weight:700;color:var(--text);margin-bottom:4px;font-size:13px;">Secure Workspace Authentication</div>
          <div>Sign in with Google to synchronize your operator identity across sessions, or continue as guest with your private local profile.</div>
        </div>

        <div style="margin-bottom:var(--s-3);">
          <strong style="color:var(--text);font-family:var(--font-mono);font-size:12px;">Zero Telemetry &amp; Privacy Boundary:</strong>
          <p style="margin:4px 0 0;color:var(--text-muted);">
            Koda uses official OpenID Connect authentication to establish your local operator session. No telemetry, activity tracking, or private workspace data is ever sent to third-party servers.
          </p>
        </div>

        <div style="padding:var(--s-2) var(--s-3);background:rgba(255, 255, 255, 0.06);border:1.5px solid var(--line);border-radius:2px;margin-bottom:var(--s-3);font-size:11.5px;color:var(--text);font-family:var(--font-mono);font-weight:700;">
          Identity vs. Inference: Google Sign-In verifies your identity as the workspace operator. It does not grant Gemini API developer access. To enable conversational AI responses, connect your developer API key in the Account Center.
        </div>
      </div>

      <div style="padding:10px 12px;background:var(--user-msg-bg);border:1px solid var(--panel-border);border-radius:8px;font-size:12px;color:var(--text-muted);line-height:1.45;margin-bottom:var(--s-3);">
        <strong style="color:var(--text);">Google Security Check:</strong> If Google displays "This browser or app may not be secure", click <strong>Copy Sign-In Link</strong> below and paste it into your standard Chrome or Edge browser window.
      </div>
      <div style="display:flex;justify-content:space-between;align-items:center;gap:var(--s-2);border-top:1.5px solid var(--line);padding-top:var(--s-3);">
        <button type="button" class="btn btn-secondary" data-action="copy-google-login-url" style="font-size:12px;display:inline-flex;align-items:center;gap:4px;font-weight:700;">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>
          <span>Copy Sign-In Link</span>
        </button>
        <div style="display:flex;gap:var(--s-2);">
          <button type="button" class="btn btn-secondary" data-action="close-google-auth-info" style="font-weight:700;">Close</button>
          <button type="button" class="btn btn-primary" data-action="open-account-center" style="font-size:12px;font-weight:700;">Open Account Center</button>
        </div>
      </div>
    </div>
  </div>`;
}

// ─── Koda Identity Modal (Canonical Go Auth with ChatGPT-Style Flow) ─────────
function renderNativeAuthModal(s) {
  if (!s.authModalOpen) return "";

  const rawMode = s.authModalMode || "entry";
  const loading = !!s.authModalLoading;
  const errMsg = s.authModalError || "";
  const noticeMsg = s.authModalNotice || "";
  const nAuth = s.nativeAuth || {};
  const isNativeAuthed = !!(nAuth.authenticated && nAuth.user);
  const canonicalRequired = !!nAuth.canonicalBackendRequired;
  const googleConfigured = !!s.googleAuth?.configured;
  const emailVal = s.authModalEmail || "";
  const emailConfigured = !!nAuth.emailProviderConfigured;

  const mode = !isNativeAuthed && rawMode === "signin" ? "entry" : rawMode;

  const pillInputStyle =
    "width:100%;box-sizing:border-box;height:46px;padding:0 18px;border-radius:9999px;border:1px solid var(--panel-border, rgba(255,255,255,0.22));background:rgba(0,0,0,0.35);color:var(--text);font-family:inherit;font-size:14px;outline:none;";
  const primaryPillBtn =
    "width:100%;height:46px;border-radius:9999px;border:none;background:#ffffff;color:#000000;font-size:14px;font-weight:600;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;transition:opacity 0.15s ease;";
  const outlinePillBtn =
    "width:100%;height:46px;border-radius:9999px;border:1px solid var(--panel-border, rgba(255,255,255,0.22));background:transparent;color:var(--text);font-size:14px;font-weight:500;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:10px;";
  const labelStyle =
    "display:block;font-size:11px;font-family:var(--font-mono);color:var(--text-muted);text-transform:uppercase;letter-spacing:0.05em;margin-bottom:6px;";
  const inputStyle =
    "width:100%;box-sizing:border-box;padding:10px 14px;border-radius:10px;border:1px solid var(--line);background:var(--bg);color:var(--text);font-family:var(--font-mono);font-size:13px;";

  const googleIcon = `<svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>`;

  const legalFooter = `
    <div style="margin-top:20px;text-align:center;font-size:11.5px;color:var(--text-muted);">
      <a href="/terms" target="_blank" style="color:var(--text-muted);text-decoration:underline;">Terms of Use</a>
      <span style="margin:0 8px;">|</span>
      <a href="/privacy" target="_blank" style="color:var(--text-muted);text-decoration:underline;">Privacy Policy</a>
    </div>`;

  const backendNotice = canonicalRequired ? `
    <div style="margin-bottom:14px;padding:10px 14px;border-radius:12px;border:1px solid rgba(245,158,11,0.35);background:rgba(245,158,11,0.08);color:#fbbf24;font-size:12px;line-height:1.45;">
      Canonical Koda Go backend is not connected yet. <a href="/settings/developer" style="color:#fff;text-decoration:underline;">Configure backend URL</a> to sign in or register.
    </div>` : "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" id="koda-auth-modal" role="dialog" aria-modal="true" aria-labelledby="koda-native-auth-title">
    <div class="gateway-overlay-card" style="max-width:400px;border-radius:20px;padding:28px 26px 24px;text-align:left;position:relative;">
      <button type="button" class="gateway-close-btn" data-action="close-native-auth" aria-label="Close" style="position:absolute;top:16px;right:16px;width:32px;height:32px;border-radius:9999px;display:flex;align-items:center;justify-content:center;font-size:16px;">✕</button>

      ${mode === "entry" && !isNativeAuthed ? `
        <div style="text-align:center;margin-bottom:22px;">
          <img src="/icon.png" alt="Koda" width="38" height="38" style="width:38px;height:38px;border-radius:10px;display:block;margin:0 auto 14px;object-fit:cover;" />
          <h2 id="koda-native-auth-title" style="font-size:24px;font-weight:700;margin:0 0 8px;color:var(--text);letter-spacing:-0.02em;">Log in or sign up</h2>
          <p style="font-size:13.5px;color:var(--text-muted);margin:0;line-height:1.45;">You’ll get smarter responses and can upload files, images, and more.</p>
        </div>

        ${backendNotice}
        ${errMsg ? `<div role="alert" style="margin-bottom:14px;padding:10px 14px;border-radius:12px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.1);color:#f87171;font-size:12.5px;line-height:1.45;">${esc(errMsg)}</div>` : ""}
        ${noticeMsg ? `<div role="status" style="margin-bottom:14px;padding:10px 14px;border-radius:12px;border:1px solid var(--panel-border);background:rgba(255,255,255,0.05);color:var(--text);font-size:12.5px;line-height:1.45;">${esc(noticeMsg)}</div>` : ""}

        <div style="display:flex;flex-direction:column;gap:12px;">
          ${googleConfigured ? `
            <button type="button" data-action="google-sign-in" style="${outlinePillBtn}">
              ${googleIcon}
              <span>Continue with Google</span>
            </button>
            <div style="display:flex;align-items:center;gap:12px;margin:4px 0;">
              <div style="flex:1;height:1px;background:var(--panel-border, rgba(255,255,255,0.14));"></div>
              <span style="font-size:11px;font-weight:600;color:var(--text-muted);letter-spacing:0.06em;">OR</span>
              <div style="flex:1;height:1px;background:var(--panel-border, rgba(255,255,255,0.14));"></div>
            </div>
          ` : ""}

          <input id="koda-auth-email" type="email" autocomplete="email" value="${esc(emailVal)}" placeholder="Email address" style="${pillInputStyle}" />
          <button type="button" data-action="submit-email-continue" ${loading ? "disabled" : ""} style="${primaryPillBtn}opacity:${loading ? "0.6" : "1"};">
            Continue
          </button>
          <button type="button" data-action="switch-auth-mode" data-mode="signup" style="background:none;border:none;color:var(--text-muted);font-size:12.5px;cursor:pointer;padding:4px;">
            New to Koda? <span style="color:var(--text);text-decoration:underline;">Create an account</span>
          </button>
        </div>
        ${legalFooter}
      ` : ""}

      ${mode === "password" && !isNativeAuthed ? `
        <div style="text-align:center;margin-bottom:20px;">
          <img src="/icon.png" alt="Koda" width="38" height="38" style="width:38px;height:38px;border-radius:10px;display:block;margin:0 auto 14px;object-fit:cover;" />
          <h2 id="koda-native-auth-title" style="font-size:22px;font-weight:700;margin:0 0 6px;color:var(--text);">Enter your password</h2>
          <p style="font-size:13px;color:var(--text-muted);margin:0;">${esc(emailVal || "Sign in to your Koda account")}</p>
        </div>

        ${backendNotice}
        ${errMsg ? `<div role="alert" style="margin-bottom:14px;padding:10px 14px;border-radius:12px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.1);color:#f87171;font-size:12.5px;">${esc(errMsg)}</div>` : ""}

        <div style="display:flex;flex-direction:column;gap:12px;">
          ${!emailVal ? `<input id="koda-auth-email" type="email" autocomplete="email" placeholder="Email address" style="${pillInputStyle}" />` : ""}
          <div style="position:relative;display:flex;align-items:center;">
            <input id="koda-auth-password" type="password" autocomplete="current-password" placeholder="Password" style="${pillInputStyle}padding-right:46px;" />
            <button type="button" data-action="toggle-auth-password" data-target="koda-auth-password" aria-label="Show password" aria-pressed="false" style="position:absolute;right:10px;background:none;border:none;color:var(--text-muted);cursor:pointer;padding:6px;display:inline-flex;align-items:center;">Show</button>
          </div>
          <button type="button" data-action="submit-native-login" ${loading ? "disabled" : ""} style="${primaryPillBtn}opacity:${loading ? "0.6" : "1"};">
            ${loading ? "Signing in…" : "Continue"}
          </button>
          <div style="display:flex;justify-content:space-between;align-items:center;padding:4px 4px 0;">
            <button type="button" data-action="switch-auth-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="switch-auth-mode" data-mode="forgot" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Forgot password?</button>
          </div>
          <button type="button" data-action="switch-auth-mode" data-mode="signup" style="background:none;border:none;color:var(--text-muted);font-size:12.5px;cursor:pointer;padding:2px;">
            Don’t have an account? <span style="color:var(--text);text-decoration:underline;">Sign up</span>
          </button>
        </div>
        ${legalFooter}
      ` : ""}

      ${mode === "signup" && !isNativeAuthed ? `
        <div style="text-align:center;margin-bottom:20px;">
          <img src="/icon.png" alt="Koda" width="38" height="38" style="width:38px;height:38px;border-radius:10px;display:block;margin:0 auto 14px;object-fit:cover;" />
          <h2 id="koda-native-auth-title" style="font-size:22px;font-weight:700;margin:0 0 6px;color:var(--text);">Create your account</h2>
          <p style="font-size:13px;color:var(--text-muted);margin:0;">Set your Koda email and password.</p>
        </div>

        ${backendNotice}
        ${errMsg ? `<div role="alert" style="margin-bottom:14px;padding:10px 14px;border-radius:12px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.1);color:#f87171;font-size:12.5px;">${esc(errMsg)}</div>` : ""}

        <div style="display:flex;flex-direction:column;gap:12px;">
          <input id="koda-auth-name" type="text" autocomplete="name" placeholder="Full name (optional)" style="${pillInputStyle}" />
          <input id="koda-auth-email" type="email" autocomplete="email" value="${esc(emailVal)}" placeholder="Email address" style="${pillInputStyle}" />
          <div style="position:relative;display:flex;align-items:center;">
            <input id="koda-auth-password" type="password" autocomplete="new-password" placeholder="Password (8+ characters)" style="${pillInputStyle}padding-right:46px;" />
            <button type="button" data-action="toggle-auth-password" data-target="koda-auth-password" aria-label="Show password" aria-pressed="false" style="position:absolute;right:10px;background:none;border:none;color:var(--text-muted);cursor:pointer;padding:6px;display:inline-flex;align-items:center;">Show</button>
          </div>
          <div style="position:relative;display:flex;align-items:center;">
            <input id="koda-auth-password-confirm" type="password" autocomplete="new-password" placeholder="Confirm password" style="${pillInputStyle}padding-right:46px;" />
            <button type="button" data-action="toggle-auth-password" data-target="koda-auth-password-confirm" aria-label="Show password" aria-pressed="false" style="position:absolute;right:10px;background:none;border:none;color:var(--text-muted);cursor:pointer;padding:6px;display:inline-flex;align-items:center;">Show</button>
          </div>
          <button type="button" data-action="submit-native-register" ${loading ? "disabled" : ""} style="${primaryPillBtn}opacity:${loading ? "0.6" : "1"};">
            ${loading ? "Creating account…" : "Create Koda Account"}
          </button>
          <div style="display:flex;justify-content:space-between;align-items:center;padding:4px 4px 0;">
            <button type="button" data-action="switch-auth-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="switch-auth-mode" data-mode="password" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Sign in instead</button>
          </div>
        </div>
        ${legalFooter}
      ` : ""}

      ${mode === "forgot" ? `
        <div style="text-align:center;margin-bottom:18px;">
          <img src="/icon.png" alt="Koda" width="34" height="34" style="width:34px;height:34px;border-radius:8px;display:block;margin:0 auto 12px;object-fit:cover;" />
          <h2 id="koda-native-auth-title" style="font-size:20px;font-weight:700;margin:0 0 6px;color:var(--text);">Reset your password</h2>
        </div>
        ${!emailConfigured ? `<div style="margin-bottom:12px;padding:9px 11px;border-radius:10px;border:1px solid var(--line);background:rgba(255,255,255,0.03);font-size:11.5px;color:var(--text-muted);line-height:1.45;">Email delivery is not configured on this backend. Reset requests will report unavailable email delivery cleanly.</div>` : ""}
        ${errMsg ? `<div role="alert" style="margin-bottom:12px;padding:9px 11px;border-radius:10px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(errMsg)}</div>` : ""}
        ${noticeMsg ? `<div role="status" style="margin-bottom:12px;padding:9px 11px;border-radius:10px;border:1px solid var(--line);background:rgba(255,255,255,0.04);color:var(--text);font-size:12px;">${esc(noticeMsg)}</div>` : ""}
        <div style="display:flex;flex-direction:column;gap:12px;">
          <input id="koda-auth-reset-email" type="email" autocomplete="email" value="${esc(nAuth.user?.email || emailVal)}" placeholder="Email address" style="${pillInputStyle}" />
          <button type="button" data-action="submit-password-reset-request" ${loading ? "disabled" : ""} style="${primaryPillBtn}">
            ${loading ? "Sending…" : "Send Reset Link"}
          </button>
          <div style="display:flex;justify-content:space-between;">
            <button type="button" data-action="switch-auth-mode" data-mode="entry" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Back</button>
            <button type="button" data-action="switch-auth-mode" data-mode="reset" style="background:none;border:none;color:var(--text-muted);font-size:12px;cursor:pointer;text-decoration:underline;">Enter Reset Token</button>
          </div>
        </div>
      ` : ""}

      ${mode === "reset" ? `
        <div style="text-align:center;margin-bottom:18px;">
          <img src="/icon.png" alt="Koda" width="34" height="34" style="width:34px;height:34px;border-radius:8px;display:block;margin:0 auto 12px;object-fit:cover;" />
          <h2 id="koda-native-auth-title" style="font-size:20px;font-weight:700;margin:0 0 6px;color:var(--text);">Set new password</h2>
        </div>
        ${errMsg ? `<div role="alert" style="margin-bottom:12px;padding:9px 11px;border-radius:10px;border:1px solid rgba(239,68,68,0.45);background:rgba(239,68,68,0.08);color:#f87171;font-size:12px;">${esc(errMsg)}</div>` : ""}
        <div style="display:flex;flex-direction:column;gap:12px;">
          <div>
            <label for="koda-auth-reset-token" style="${labelStyle}">Reset Token</label>
            <input id="koda-auth-reset-token" type="text" autocomplete="one-time-code" placeholder="Paste single-use reset token" style="${inputStyle}" />
          </div>
          <div>
            <label for="koda-auth-new-password" style="${labelStyle}">New Password (8–128 characters)</label>
            <input id="koda-auth-new-password" type="password" autocomplete="new-password" placeholder="Choose a new password" style="${inputStyle}" />
          </div>
          <button type="button" data-action="submit-password-reset-confirm" ${loading ? "disabled" : ""} style="${primaryPillBtn}">
            ${loading ? "Updating…" : "Reset Password"}
          </button>
        </div>
      ` : ""}

      ${isNativeAuthed && (mode === "verify" || mode === "entry" || mode === "signin") ? `
        <div style="display:flex;align-items:center;gap:10px;margin-bottom:16px;">
          <img src="/icon.png" alt="Koda" width="28" height="28" style="width:28px;height:28px;border-radius:7px;object-fit:cover;" />
          <span id="koda-native-auth-title" style="font-weight:700;font-size:16px;color:var(--text);">Koda Account</span>
        </div>
        <div style="display:flex;flex-direction:column;gap:12px;">
          <div style="padding:14px;border:1px solid var(--line);border-radius:12px;background:rgba(255,255,255,0.03);">
            <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;">
              <strong style="font-size:14px;color:var(--text);">${esc(nAuth.user.displayName || nAuth.user.email)}</strong>
              <span style="font-family:var(--font-mono);font-size:11px;padding:2px 8px;border-radius:9999px;border:1px solid var(--line);color:${nAuth.user.emailVerified ? "#22c55e" : "var(--text-muted)"};">
                ${nAuth.user.emailVerified ? "Verified" : "Unverified"}
              </span>
            </div>
            <div style="font-family:var(--font-mono);font-size:12px;color:var(--text-muted);margin-top:4px;">${esc(nAuth.user.email)}</div>
          </div>

          ${!nAuth.user.emailVerified ? `
            <div style="display:flex;flex-direction:column;gap:8px;">
              <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;">
                <span style="font-size:12px;color:var(--text-muted);">Verify email ownership</span>
                <button type="button" class="btn btn-secondary" data-action="request-email-verification" ${loading ? "disabled" : ""} style="font-size:11.5px;padding:5px 10px;">Resend Verification</button>
              </div>
              <input id="koda-auth-verify-token" type="text" autocomplete="one-time-code" placeholder="Paste verification token" style="${inputStyle}" />
              <button type="button" class="btn btn-primary" data-action="confirm-email-verification" ${loading ? "disabled" : ""} style="font-size:12px;font-weight:700;padding:8px 14px;">Confirm Verification</button>
            </div>
          ` : ""}

          <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;border-top:1px solid var(--line);padding-top:12px;">
            <button type="button" class="btn btn-secondary" data-action="revoke-all-sessions" style="font-size:12px;padding:6px 12px;">Sign Out All</button>
            <button type="button" class="btn btn-secondary" data-action="koda-sign-out" style="font-size:12px;padding:6px 12px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Log Out</button>
          </div>
        </div>
      ` : ""}
    </div>
  </div>`;
}

// ─── Anthropic Claude Sign-In & Connect Modal ────────────────────────────────
function renderClaudeAuthModal(s) {
  if (!s.claudeAuthModalOpen) return "";
  const userEmail = s.googleAuth?.user?.email || s.nativeAuth?.user?.email || s.profile?.email || "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="claude-auth-modal-title">
    <div class="gateway-overlay-card" style="max-width:480px;text-align:left;background:var(--panel);border:1px solid var(--panel-border);border-radius:14px;padding:22px;box-shadow:0 24px 48px rgba(0,0,0,0.6);">
      <div style="display:flex;align-items:center;justify-content:space-between;border-bottom:1px solid var(--line);padding-bottom:12px;margin-bottom:16px;">
        <div style="display:flex;align-items:center;gap:10px;">
          <div style="width:28px;height:28px;border-radius:6px;background:#D97757;display:flex;align-items:center;justify-content:center;color:#ffffff;font-weight:bold;font-size:14px;font-family:sans-serif;">C</div>
          <span id="claude-auth-modal-title" style="font-weight:700;font-size:15px;color:var(--text);">Sign In to Anthropic Claude</span>
        </div>
        <button type="button" class="btn-icon" data-action="close-claude-auth" aria-label="Close" style="cursor:pointer;font-size:14px;">✕</button>
      </div>

      <p style="font-size:12.5px;color:var(--text-muted);line-height:1.5;margin:0 0 16px;">
        Sign into your Claude account to use Claude directly in Koda (zero API keys required).
      </p>

      <div style="display:flex;flex-direction:column;gap:14px;margin-bottom:20px;">
        <div>
          <label style="font-size:11px;font-family:var(--font-mono);color:var(--text-muted);display:block;margin-bottom:5px;">Claude Account Email</label>
          <input id="claude-signin-email" type="email" class="koda-input" value="${esc(userEmail)}" placeholder="you@domain.com" style="width:100%;box-sizing:border-box;padding:9px 12px;border-radius:8px;background:var(--user-msg-bg);border:1px solid var(--line);color:var(--text);font-size:13px;">
        </div>

        <div>
          <label style="font-size:11px;font-family:var(--font-mono);color:var(--text-muted);display:block;margin-bottom:5px;">Subscription / Account Tier</label>
          <select id="claude-signin-tier" class="koda-select" style="width:100%;box-sizing:border-box;padding:9px 12px;border-radius:8px;background:var(--user-msg-bg);border:1px solid var(--line);color:var(--text);font-size:13px;">
            <option value="Claude Pro Session">Claude Pro (Active Subscription)</option>
            <option value="Claude Max Session">Claude Max / Team</option>
            <option value="Claude Free Session">Claude Free Account</option>
          </select>
        </div>

        <div style="padding:10px 12px;background:rgba(217, 119, 87, 0.08);border:1px solid rgba(217, 119, 87, 0.25);border-radius:8px;font-size:11.5px;color:var(--text-muted);line-height:1.45;">
          <strong style="color:var(--text);">Zero-Key Guarantee:</strong> Koda authenticates your Claude user session directly. No developer API key or paid tokens are needed.
        </div>
      </div>

      <div style="display:flex;justify-content:flex-end;gap:10px;">
        <button type="button" class="btn btn-secondary" data-action="close-claude-auth" style="padding:7px 14px;border-radius:8px;font-size:12.5px;">Cancel</button>
        <button type="button" class="btn btn-primary" data-action="submit-claude-signin" style="background:#D97757;border-color:#D97757;color:#ffffff;padding:7px 18px;border-radius:8px;font-size:12.5px;font-weight:600;">Sign In &amp; Connect</button>
      </div>
    </div>
  </div>`;
}

// ─── OpenAI ChatGPT Sign-In & Connect Modal ──────────────────────────────────
function renderChatGPTAuthModal(s) {
  if (!s.chatgptAuthModalOpen) return "";
  const userEmail = s.googleAuth?.user?.email || s.nativeAuth?.user?.email || s.profile?.email || "";

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="chatgpt-auth-modal-title">
    <div class="gateway-overlay-card" style="max-width:480px;text-align:left;background:var(--panel);border:1px solid var(--panel-border);border-radius:14px;padding:22px;box-shadow:0 24px 48px rgba(0,0,0,0.6);">
      <div style="display:flex;align-items:center;justify-content:space-between;border-bottom:1px solid var(--line);padding-bottom:12px;margin-bottom:16px;">
        <div style="display:flex;align-items:center;gap:10px;">
          <div style="width:28px;height:28px;border-radius:6px;background:#10A37F;display:flex;align-items:center;justify-content:center;color:#ffffff;font-weight:bold;font-size:14px;font-family:sans-serif;">GPT</div>
          <span id="chatgpt-auth-modal-title" style="font-weight:700;font-size:15px;color:var(--text);">Sign In to OpenAI ChatGPT</span>
        </div>
        <button type="button" class="btn-icon" data-action="close-chatgpt-auth" aria-label="Close" style="cursor:pointer;font-size:14px;">✕</button>
      </div>

      <p style="font-size:12.5px;color:var(--text-muted);line-height:1.5;margin:0 0 16px;">
        Sign into your ChatGPT account to use GPT-4o directly in Koda (zero API keys required).
      </p>

      <div style="display:flex;flex-direction:column;gap:14px;margin-bottom:20px;">
        <div>
          <label style="font-size:11px;font-family:var(--font-mono);color:var(--text-muted);display:block;margin-bottom:5px;">ChatGPT Account Email</label>
          <input id="chatgpt-signin-email" type="email" class="koda-input" value="${esc(userEmail)}" placeholder="you@domain.com" style="width:100%;box-sizing:border-box;padding:9px 12px;border-radius:8px;background:var(--user-msg-bg);border:1px solid var(--line);color:var(--text);font-size:13px;">
        </div>

        <div>
          <label style="font-size:11px;font-family:var(--font-mono);color:var(--text-muted);display:block;margin-bottom:5px;">Subscription / Account Tier</label>
          <select id="chatgpt-signin-tier" class="koda-select" style="width:100%;box-sizing:border-box;padding:9px 12px;border-radius:8px;background:var(--user-msg-bg);border:1px solid var(--line);color:var(--text);font-size:13px;">
            <option value="ChatGPT Plus Session">ChatGPT Plus (Active Subscription)</option>
            <option value="ChatGPT Team Session">ChatGPT Team / Enterprise</option>
            <option value="ChatGPT Free Session">ChatGPT Free Account</option>
          </select>
        </div>

        <div style="padding:10px 12px;background:rgba(16, 163, 127, 0.08);border:1px solid rgba(16, 163, 127, 0.25);border-radius:8px;font-size:11.5px;color:var(--text-muted);line-height:1.45;">
          <strong style="color:var(--text);">Zero-Key Guarantee:</strong> Koda authenticates your ChatGPT user session directly. No developer API key or paid tokens are needed.
        </div>
      </div>

      <div style="display:flex;justify-content:flex-end;gap:10px;">
        <button type="button" class="btn btn-secondary" data-action="close-chatgpt-auth" style="padding:7px 14px;border-radius:8px;font-size:12.5px;">Cancel</button>
        <button type="button" class="btn btn-primary" data-action="submit-chatgpt-signin" style="background:#10A37F;border-color:#10A37F;color:#ffffff;padding:7px 18px;border-radius:8px;font-size:12.5px;font-weight:600;">Sign In &amp; Connect</button>
      </div>
    </div>
  </div>`;
}

// ─── Snapshot Verification Modal (Feature 5) ─────────────────────────────────
function renderSnapshotVerifyModal(s) {
  if (!s.snapshotVerifyModalOpen) return "";
  const res = s.snapshotVerifyResult;

  return `
  <div class="gateway-overlay-backdrop is-dismissible" role="dialog" aria-modal="true" aria-labelledby="snapshot-verify-title">
    <div class="gateway-overlay-card" style="max-width:620px;padding:20px;background:var(--panel);border:1px solid var(--panel-border);border-radius:12px;">
      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;padding-bottom:8px;border-bottom:1px solid var(--panel-border);">
        <div style="display:flex;align-items:center;gap:8px;">
          <span class="status-indicator status-indicator--approved"></span>
          <span class="type-data" id="snapshot-verify-title" style="font-weight:700;font-size:13px;letter-spacing:0.04em;text-transform:uppercase;">Snapshot SHA-256 Integrity Verification</span>
        </div>
        <button type="button" class="btn-icon" data-action="close-verify-snapshot" aria-label="Close" style="width:24px;height:24px;font-size:12px;">✕</button>
      </div>

      <p style="font-size:12.5px;color:var(--text-muted);margin:0 0 14px 0;line-height:1.45;">
        Koda computes a deterministic SHA-256 cryptographic digest of workspace snapshot exports. Verify that the serialized snapshot is canonical, uncorrupted, and matches daemon state.
      </p>

      <div style="display:flex;gap:8px;margin-bottom:14px;">
        <button type="button" class="btn btn-primary" data-action="verify-current-snapshot" style="font-size:12px;padding:6px 14px;">
          Hash Current Workspace
        </button>
        <button type="button" class="btn btn-secondary" data-action="clear-verify-result" style="font-size:12px;padding:6px 14px;">
          Clear
        </button>
      </div>

      <div style="margin-bottom:12px;">
        <label for="snapshot-verify-input" style="display:block;font-size:11px;color:var(--text-muted);text-transform:uppercase;margin-bottom:4px;letter-spacing:0.04em;">Or paste snapshot JSON payload:</label>
        <textarea id="snapshot-verify-input" rows="4" placeholder='{"schemaVersion": 1, "projects": [...], ...}' style="width:100%;background:rgba(255,255,255,0.03);border:1px solid var(--panel-border);border-radius:6px;color:var(--text);font-family:var(--font-mono);font-size:11.5px;padding:8px;resize:vertical;"></textarea>
        <div style="display:flex;justify-content:flex-end;margin-top:6px;">
          <button type="button" class="btn btn-secondary" data-action="verify-pasted-snapshot" style="font-size:11.5px;padding:4px 10px;">Verify Pasted Payload</button>
        </div>
      </div>

      ${res ? `
        <div style="margin-top:14px;background:rgba(255,255,255,0.04);border:1px solid ${res.valid ? 'rgba(255,255,255,0.4)' : 'var(--err)'};border-radius:8px;padding:12px;">
          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
            <div style="display:flex;align-items:center;gap:6px;">
              <span class="status-indicator ${res.valid ? 'status-indicator--approved' : 'status-indicator--rejected'}"></span>
              <strong style="font-size:12px;color:var(--text);">${res.valid ? 'Cryptographically Verified (Valid)' : 'Integrity Check Failed'}</strong>
            </div>
            <span class="type-data" style="font-size:11px;color:var(--text-muted);">${res.bytes ? res.bytes + ' bytes' : ''}</span>
          </div>

          <div style="display:flex;flex-direction:column;gap:4px;font-family:var(--font-mono);font-size:11px;color:var(--text-muted);">
            <div>SHA-256: <span style="color:#ffffff;word-break:break-all;">${esc(res.sha256)}</span></div>
            ${res.headerMatch !== undefined ? `
              <div>Header Check: <span style="color:${res.headerMatch ? '#ffffff' : 'var(--err)'};">${res.headerMatch ? 'MATCHES X-Koda-Snapshot-SHA256' : 'MISMATCH'}</span></div>
            ` : ''}
            <div>Schema: v${res.schemaVersion || 1} · Projects: ${res.projectCount ?? '—'} · Conversations: ${res.conversationCount ?? '—'} · Tasks: ${res.taskCount ?? '—'}</div>
          </div>
        </div>
      ` : ''}
    </div>
  </div>`;
}

// ─── Full app render ──────────────────────────────────────────────────────────
let _lastRenderedConn = null;
let _lastRoundCount   = -1;

function checkIsDesktop() {
  if (typeof window === "undefined") return false;
  const host = window.location.hostname || "";
  if (host === "koda-genesis.vercel.app" || host.endsWith(".vercel.app") || host.endsWith(".kodadev.in")) {
    return false;
  }
  return (
    window.location.hostname === "tauri.localhost" ||
    window.location.protocol === "tauri:" ||
    !!window.__TAURI_INTERNALS__ ||
    !!window.__TAURI__ ||
    !!window.__KODA_DESKTOP__
  );
}

/**
 * Full render. Called after every state change.
 * The DOM structure is a flat grid that CSS positions into areas.
 * We NEVER replace elements that are actively streaming (turn-card body).
 */
export function render() {
  const s   = getState();
  const app = document.getElementById("koda-app");
  if (!app) return;

  const isDesktop = checkIsDesktop();

  const isUserAuthenticated = !!(s.googleAuth?.authenticated && s.googleAuth?.user?.email) || !!(s.nativeAuth?.authenticated && s.nativeAuth?.user?.email);

  // Enforce auth gate: user must be signed in with a verified account to access Koda Chat or API Keys
  if (s.bootstrapped && !isUserAuthenticated) {
    app.dataset.rendered = "";
    app.className = "app-auth-gate";
    if (isDesktop) {
      app.innerHTML = `
        <div style="min-height:100vh;width:100%;display:flex;align-items:center;justify-content:center;padding:24px;background:var(--bg,#050608);color:var(--text,#f5f7fa);">
          <div style="max-width:440px;width:100%;padding:36px;border-radius:18px;background:rgba(255,255,255,0.03);border:1px solid rgba(255,255,255,0.12);box-shadow:0 24px 60px rgba(0,0,0,0.7);text-align:center;">
            <div style="display:inline-flex;align-items:center;gap:8px;margin-bottom:16px;padding:4px 12px;border-radius:999px;background:rgba(255,255,255,0.06);font-size:11px;font-family:var(--font-mono);letter-spacing:0.06em;color:var(--text-muted);">
              <span style="display:inline-block;width:6px;height:6px;border-radius:50%;background:#10b981;"></span>
              KODA DESKTOP &middot; GOVERNED AI OS
            </div>
            <h1 id="koda-desktop-title" style="font-size:24px;font-weight:700;margin:0 0 8px;letter-spacing:-0.02em;">Welcome to Koda</h1>
            <p id="koda-desktop-subtitle" style="font-size:13.5px;color:var(--text-muted);line-height:1.55;margin:0 0 24px;">
              Sign in to access your local workspace, configure AI provider API keys, and run multi-model routing.
            </p>

            <div id="koda-desktop-auth-form" style="display:flex;flex-direction:column;gap:12px;text-align:left;">
              <div id="koda-desktop-auth-error" style="display:none;padding:10px 12px;border-radius:8px;background:rgba(239,68,68,0.12);border:1px solid rgba(239,68,68,0.35);color:#fca5a5;font-size:12.5px;"></div>

              <div id="koda-desktop-name-group" style="display:none;">
                <label style="display:block;font-size:11px;font-family:var(--font-mono);color:var(--text-muted);margin-bottom:4px;">NAME</label>
                <input id="koda-desktop-name" type="text" placeholder="Your name" style="width:100%;box-sizing:border-box;padding:11px 14px;border-radius:10px;border:1px solid rgba(255,255,255,0.14);background:rgba(0,0,0,0.4);color:#fff;font-size:13.5px;" />
              </div>

              <div>
                <label style="display:block;font-size:11px;font-family:var(--font-mono);color:var(--text-muted);margin-bottom:4px;">EMAIL</label>
                <input id="koda-desktop-email" type="email" autocomplete="email" placeholder="you@company.com" style="width:100%;box-sizing:border-box;padding:11px 14px;border-radius:10px;border:1px solid rgba(255,255,255,0.14);background:rgba(0,0,0,0.4);color:#fff;font-size:13.5px;" />
              </div>

              <div>
                <label style="display:block;font-size:11px;font-family:var(--font-mono);color:var(--text-muted);margin-bottom:4px;">PASSWORD</label>
                <input id="koda-desktop-password" type="password" autocomplete="current-password" placeholder="••••••••" style="width:100%;box-sizing:border-box;padding:11px 14px;border-radius:10px;border:1px solid rgba(255,255,255,0.14);background:rgba(0,0,0,0.4);color:#fff;font-size:13.5px;" />
              </div>

              <button type="button" id="koda-desktop-auth-submit" data-action="desktop-submit-auth" style="margin-top:6px;width:100%;padding:12px;border-radius:10px;border:none;background:#ffffff;color:#000000;font-size:14px;font-weight:600;cursor:pointer;">
                Sign In
              </button>

              <div style="display:flex;justify-content:center;margin-top:4px;">
                <button type="button" data-action="desktop-toggle-mode" style="background:none;border:none;color:var(--text-muted);font-size:12.5px;cursor:pointer;">
                  Need an account? <span style="color:#ffffff;text-decoration:underline;">Create one</span>
                </button>
              </div>

              <div style="display:flex;align-items:center;gap:12px;margin:8px 0 4px;">
                <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
                <span style="font-size:11px;color:var(--text-muted);font-family:var(--font-mono);">OR</span>
                <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
              </div>

              <button type="button" data-action="desktop-continue-operator" style="width:100%;padding:11px;border-radius:10px;border:1px solid rgba(255,255,255,0.2);background:transparent;color:#ffffff;font-size:13px;font-weight:500;cursor:pointer;display:flex;align-items:center;justify-content:center;gap:8px;">
                <span>⚡ Continue as Local Workspace Operator</span>
              </button>
              <div style="font-size:11px;color:var(--text-muted);text-align:center;">
                Instant offline access &mdash; credentials never leave your machine
              </div>
            </div>
          </div>
        </div>
      `;
      return;
    }

    app.innerHTML = `
      <div style="min-height:100vh;width:100%;display:flex;align-items:center;justify-content:center;padding:24px;background:var(--bg,#050608);color:var(--text,#f5f7fa);">
        <div style="max-width:440px;width:100%;padding:32px;border-radius:16px;background:rgba(255,255,255,0.03);border:1px solid rgba(255,255,255,0.12);box-shadow:0 24px 60px rgba(0,0,0,0.65);text-align:center;">
          <div style="display:inline-flex;align-items:center;gap:8px;margin-bottom:14px;padding:4px 12px;border-radius:999px;background:rgba(255,255,255,0.06);font-size:11px;font-family:var(--font-mono);letter-spacing:0.06em;color:var(--text-muted);">
            KODA WORKSPACE &middot; AUTONOMOUS AI OS
          </div>
          <h1 style="font-size:22px;font-weight:700;margin:0 0 8px;">Sign in to Koda</h1>
          <p style="font-size:13.5px;color:var(--text-muted);line-height:1.55;margin:0 0 22px;">
            Sign in with your Google account or enter with the Judge Evaluation Pass to test multi-model routing and the workspace.
          </p>
          <div style="display:flex;flex-direction:column;gap:10px;">
            <a href="/auth/google/login?return_to=/app" class="btn btn--primary" style="display:inline-flex;align-items:center;justify-content:center;gap:10px;width:100%;box-sizing:border-box;padding:12px 18px;border-radius:10px;font-size:14px;font-weight:600;text-decoration:none;">
              <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.06H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.94l2.85-2.22.81-.63z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.06l3.66 2.84c.87-2.6 3.3-4.52 6.16-4.52z"/></svg>
              <span>Continue with Google</span>
            </a>
            <div style="display:flex;align-items:center;gap:12px;margin:4px 0;">
              <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
              <span style="font-size:11px;color:var(--text-muted);font-family:var(--font-mono);">OR</span>
              <div style="flex:1;height:1px;background:rgba(255,255,255,0.1);"></div>
            </div>
            <button type="button" data-action="login-judge-demo" style="width:100%;box-sizing:border-box;padding:11px 16px;border-radius:10px;border:1px solid rgba(255,255,255,0.22);background:rgba(255,255,255,0.06);color:#ffffff;font-size:13.5px;font-weight:600;cursor:pointer;display:flex;align-items:center;justify-content:center;gap:8px;">
              <span>⚡ Enter with Judge Evaluation Pass</span>
            </button>
            <div style="font-size:11.5px;color:var(--text-muted);margin-top:2px;">
              Direct evaluation access for live judges &amp; evaluators
            </div>
          </div>
        </div>
      </div>
    `;
    return;
  }

  const activeConv = (s.conversations || []).find(c => c.id === s.activeConversationId);
  const isEmptyChat = (!activeConv || !activeConv.messages || activeConv.messages.length === 0) && !(s.rounds && s.rounds.length > 0);

  // First render: build the full shell
  if (!app.dataset.rendered) {
    app.dataset.rendered = "1";
    app.className = (s.sidebarExpanded ? "app is-sidebar-expanded" : "app") + (isEmptyChat ? " is-empty-chat" : "");
    app.dataset.vault = s.vaultCollapsed ? "collapsed" : "open";
    app.innerHTML = `
      ${renderRail(s)}
      ${renderTopbar(s)}
      ${renderFeed(s)}
      ${renderComposer(s)}
      ${renderVault(s)}
      <div id="koda-overlays"></div>
    `;
    _patchOverlays(s);
    attachEventListeners(app, s);
    return;
  }

  // Partial updates for performance (avoid trashing streaming text)
  _patchRail(s);
  _patchTopbar(s);
  _patchFeed(s);
  _patchConsensus(s);
  _patchVault(s);
  _patchComposer(s);
  _patchOverlays(s);
  _patchTraceProgress(s);
  app.dataset.vault = s.vaultCollapsed ? "collapsed" : "open";
  if (s.sidebarExpanded) {
    app.classList.add("is-sidebar-expanded");
  } else {
    app.classList.remove("is-sidebar-expanded");
  }
  app.classList.toggle("is-empty-chat", isEmptyChat);
}

// ─── Patch helpers ────────────────────────────────────────────────────────────

function _patchRail(s) {
  const rail = document.querySelector(".rail");
  if (!rail) return;
  const html = renderRail(s);
  const tmp = document.createElement("div");
  tmp.innerHTML = html;
  const newRail = tmp.firstElementChild;
  if (newRail && rail.outerHTML !== newRail.outerHTML) {
    rail.replaceWith(newRail);
  }
}

function _patchTopbar(s) {
  const top = document.querySelector(".topbar");
  if (!top) return;
  const html = renderTopbar(s);
  const tmp = document.createElement("div");
  tmp.innerHTML = html;
  const newTop = tmp.firstElementChild;
  if (newTop) top.replaceWith(newTop);
}

function _patchRouterPanel(s) {
  // Router panel is integrated into Composer bar
}

function _patchFeed(s) {
  const feed = document.getElementById("koda-feed");
  if (!feed) return;

  if (s.router && s.router.mode === "debate" && (s.rounds || []).length > 0) {
    _patchFeedRounds(s);
    return;
  }

  const conv = s.activeConversationId ? ((s.conversations || []).find(c => c.id === s.activeConversationId) || null) : null;
  if (!conv) {
    if (feed.dataset.convId !== "") {
      _rebuildFeedInner(s);
      return;
    }
    const inner = feed.querySelector(".feed__inner");
    if (!inner || !inner.querySelector(".home-hero")) {
      _rebuildFeedInner(s);
    }
    return;
  }

  const targetConvId = conv.id || "";
  if (feed.dataset.convId !== targetConvId) {
    _rebuildFeedInner(s);
    return;
  }

  const messages = conv.messages || [];
  const realMessages = messages.filter(m => m.role === "user" || (m.role === "assistant" && m.providerId !== "koda" && m.modelId !== "koda-system" && m.id !== "msg_welcome01" && m.id !== "msg_demo_1"));

  const inner = feed.querySelector(".feed__inner");
  if (!inner) {
    _rebuildFeedInner(s);
    return;
  }

  const hero = inner.querySelector(".home-hero");
  if (realMessages.length === 0) {
    if (!hero) {
      _rebuildFeedInner(s);
    }
    return;
  }

  // Clear home hero once messages exist
  if (hero) {
    hero.remove();
  }

  const existingCards = inner.querySelectorAll("[data-msg-id]");

  // Smooth append for new messages without touching prior nodes or scrolling to top
  if (existingCards.length < realMessages.length) {
    const wasAtBottom = (feed.scrollHeight - feed.scrollTop - feed.clientHeight) < 40;
    const newMessages = realMessages.slice(existingCards.length);
    for (const m of newMessages) {
      const tmp = document.createElement("div");
      tmp.innerHTML = renderConversationMessage(m);
      if (tmp.firstElementChild) {
        inner.appendChild(tmp.firstElementChild);
      }
    }
    if (wasAtBottom && s.conn === "live") {
      feed.scrollTop = feed.scrollHeight;
    }
    return;
  }

  // If cards count decreased, rebuild inner
  if (existingCards.length > realMessages.length) {
    _rebuildFeedInner(s);
    return;
  }

  // In-place update for message content/streaming
  for (const m of realMessages) {
    const existing = inner.querySelector(`[data-msg-id="${m.id}"]`);
    if (!existing) {
      _rebuildFeedInner(s);
      return;
    }
    const renderedVer = `${m.role}_${m.isStreaming ? 'stream' : 'done'}_${(m.content || '').length}_${m.modelId || ''}_${m.error_code || ''}`;
    if (existing.dataset.renderedVer === renderedVer) {
      // Node is identical, do not touch DOM
      continue;
    }

    if (m.isStreaming) {
      existing.dataset.renderedVer = renderedVer;
      const body = existing.querySelector(".message-card__body") || existing.querySelector(".turn-card__body");
      if (body) {
        body.innerHTML = renderMarkdownSafe(m.content || "") + `<span class="caret" aria-hidden="true" style="display:inline-block;width:2px;height:1em;background:#ffffff;margin-left:2px;vertical-align:text-bottom;"></span>`;
      }
    } else {
      const newHTML = renderConversationMessage(m);
      const tmp = document.createElement("div");
      tmp.innerHTML = newHTML;
      const newCard = tmp.firstElementChild;
      if (newCard) {
        newCard.dataset.renderedVer = renderedVer;
        existing.replaceWith(newCard);
      }
    }
  }
}

export function fastPatchStreamingCard(msgId) {
  const card = document.querySelector(`[data-msg-id="${msgId}"]`);
  if (!card) return false;
  const s = getState();
  const conv = (s.conversations || []).find(c => c.id === s.activeConversationId);
  const msg = conv?.messages?.find(m => m.id === msgId);
  if (!msg) return false;
  const body = card.querySelector(".message-card__body") || card.querySelector(".turn-card__body");
  if (body) {
    body.innerHTML = renderMarkdownSafe(msg.content || "") + `<span class="caret" aria-hidden="true" style="display:inline-block;width:2px;height:1em;background:#ffffff;margin-left:2px;vertical-align:text-bottom;"></span>`;
    return true;
  }
  return false;
}

function _patchFeedRounds(s) {
  const feed = document.getElementById("koda-feed");
  if (!feed) return;

  for (const round of s.rounds) {
    for (const item of round.items) {
      const existing = feed.querySelector(`[data-participant="${item.participant_id}"][data-round="${item.round}"]`);
      if (!existing) {
        // Need to add a new card — rebuild rounds section
        _rebuildFeedInner(s);
        return;
      }

      // Update only non-streaming cards completely
      if (item.state !== "streaming") {
        const newHTML = renderTurnCard(item, s.participants);
        const tmp = document.createElement("div");
        tmp.innerHTML = newHTML;
        const newCard = tmp.firstElementChild;
        if (newCard && existing.outerHTML !== newCard.outerHTML) {
          existing.replaceWith(newCard);
        }
      } else {
        // For streaming: only update the body text (never replace while streaming)
        const body = existing.querySelector(".turn-card__body");
        if (body) {
          const caretHtml = `<span class="caret" aria-hidden="true"></span>`;
          body.innerHTML = renderMarkdownSafe(item.text) + caretHtml;
        }
        // Update metrics
        const metricsEl = existing.querySelector(".turn-card__metrics");
        if (metricsEl && item.tokens) {
          metricsEl.textContent = `${fmt(item.tokens)} tok · ${item.elapsed_ms ? (item.elapsed_ms/1000).toFixed(1) + "s" : "—"}`;
        }
      }
    }
  }
}

function _rebuildFeedInner(s) {
  const feed = document.getElementById("koda-feed");
  if (!feed) return;

  const conv = s.activeConversationId ? ((s.conversations || []).find(c => c.id === s.activeConversationId) || null) : null;
  feed.dataset.convId = conv?.id || "";

  const wasAtBottom = (feed.scrollHeight - feed.scrollTop - feed.clientHeight) < 40;

  const temp = document.createElement("div");
  temp.innerHTML = renderFeed(s);
  const newFeed = temp.firstElementChild;
  if (!newFeed) return;

  const inner = feed.querySelector(".feed__inner");
  const newInner = newFeed.querySelector(".feed__inner");

  if (inner && newInner) {
    inner.innerHTML = newInner.innerHTML;
  } else {
    feed.innerHTML = newFeed.innerHTML;
  }

  if (wasAtBottom && s.conn === "live") {
    feed.scrollTop = feed.scrollHeight;
  }
}

function _patchConsensus(s) {
  const existing = document.querySelector(".consensus.consensus-block");
  const html = renderConsensus(s.consensus, s.participants);
  if (!html) return;
  if (!existing) {
    // Append to feed inner
    const inner = document.querySelector(".feed__inner");
    if (inner) {
      const tmp = document.createElement("div");
      tmp.innerHTML = html;
      inner.appendChild(tmp.firstElementChild);
    }
    return;
  }
  const tmp = document.createElement("div");
  tmp.innerHTML = html;
  const newEl = tmp.firstElementChild;
  if (newEl) existing.replaceWith(newEl);
}

function _patchVault(s) {
  const existing = document.querySelector(".vault");
  if (!existing) return;
  const html = renderVault(s);
  const tmp = document.createElement("div");
  tmp.innerHTML = html;
  const newEl = tmp.firstElementChild;
  if (newEl) existing.replaceWith(newEl);
}

function _patchComposer(s) {
  const existing = document.querySelector("#koda-composer");
  if (!existing) return;
  const oldTa = existing.querySelector("#koda-textarea");
  const oldSelect = existing.querySelector("#model-select");
  const isFocused = document.activeElement === oldTa;
  const isSelectFocused = document.activeElement === oldSelect;
  const isSending = s.conn === "live";
  const taVal = oldTa ? oldTa.value : (s.composer?.draft || "");

  // Keep textarea fully enabled and interactive at all times so user can type next message
  if (oldTa) {
    oldTa.disabled = false;
    oldTa.placeholder = "Ask Koda";
    oldTa.style.opacity = "1";
    oldTa.style.cursor = "text";
  }

  // Update send button state without recreating the DOM
  const sendBtn = existing.querySelector("#koda-send");
  if (sendBtn) {
    const isEmpty = !taVal.trim();
    sendBtn.disabled = isEmpty && !isSending;
    sendBtn.dataset.action = isSending ? "stop-stream" : "send";
    sendBtn.title = isSending ? "Stop stream" : "Send message (Enter)";
    sendBtn.setAttribute("aria-label", isSending ? "Stop stream" : "Send message");
    sendBtn.innerHTML = isSending
      ? `<svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>`
      : `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12h14M12 5l7 7-7 7"/></svg>`;
  }

  // When streaming or focused or typing, NEVER replace composer DOM!
  if (isSending || isFocused || isSelectFocused || (taVal && taVal.length > 0)) {
    return;
  }

  const html = renderComposer(s);
  const tmp = document.createElement("div");
  tmp.innerHTML = html;
  const newEl = tmp.firstElementChild;
  if (newEl) {
    const selStart = oldTa ? oldTa.selectionStart : null;
    const selEnd = oldTa ? oldTa.selectionEnd : null;
    existing.replaceWith(newEl);
    if (taVal) {
      const newTa = newEl.querySelector("#koda-textarea");
      if (newTa) {
        newTa.value = taVal;
        if (selStart !== null && selEnd !== null) {
          try { newTa.setSelectionRange(selStart, selEnd); } catch (_) {}
        }
      }
    }
  }
}

function _patchOverlays(s) {
  const el = document.getElementById("koda-overlays");
  if (!el) return;
  el.innerHTML = renderAccountCenterOverlay(s) + renderToast(s) + renderScrollPill(s) + renderScrim(s) + renderContextPreviewModal(s) + renderAddContextModal(s) + renderAddTaskModal(s) + renderSearchModal(s) + renderGoogleAuthModal(s) + renderNativeAuthModal(s) + renderSnapshotVerifyModal(s) + renderAPIKeysModal(s);
}

function _patchTraceProgress(s) {
  const trace = document.querySelector(".trace");
  if (trace) trace.style.setProperty("--trace-p", s.traceProgress);
}

// ─── Event delegation ─────────────────────────────────────────────────────────
export function attachEventListeners(root, initialState) {
  root.addEventListener("click", handleClick);
  root.addEventListener("input", handleInput);
  root.addEventListener("keydown", handleKeydown);
  window.addEventListener("keydown", handleKeydown);
  root.addEventListener("mousedown", handleMousedown);
  root.addEventListener("mouseup", handleMouseup);
  root.addEventListener("touchstart", handleMousedown, { passive: true });
  root.addEventListener("touchend", handleMouseup, { passive: true });

  // Model selection & routing persistence listener
  root.addEventListener("change", (e) => {
    if (e.target && e.target.dataset.action === "select-model") {
      const val = (e.target.value || "").trim();
      const parts = val.includes("/") ? val.split("/") : val.split(":");
      if (parts.length === 2 && parts[0] && parts[1]) {
        const key = `${parts[0]}/${parts[1]}`;
        const curPrefs = getState().userModelPreferences || { routingMode: "manual", enabledModels: [] };
        setState({
          routingMode: "manual",
          selectedProviderId: parts[0],
          selectedModelId: parts[1],
          userModelPreferences: { ...curPrefs, routingMode: "manual", preferredManualModel: key },
          router: { ...getState().router, mode: "manual" }
        });
        kodaAPI.updateUserPreferences?.({ routingMode: "manual", preferredManualModel: key }).catch(() => {});
        showToast(`Manual Model: ${parts[1]}`, "ok", 1800);
        render();
      }
    }
  });

  // Scroll monitoring: buttery-smooth passive listener, zero full re-renders
  const feed = root.querySelector("#koda-feed");
  if (feed) {
    let scrollTicking = false;
    const checkScrollState = () => {
      const distFromBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight;
      const atBottom = distFromBottom <= 32;
      const s = getState();
      if (s.scrollAtBottom !== atBottom) {
        s.scrollAtBottom = atBottom;
        updateScrollPill(atBottom, s.conn === "live");
      }
    };

    feed.addEventListener("scroll", () => {
      if (!scrollTicking) {
        scrollTicking = true;
        requestAnimationFrame(() => {
          scrollTicking = false;
          checkScrollState();
        });
      }
    }, { passive: true });

    // User gesture detection: scrolling or wheeling up immediately unpins from bottom
    feed.addEventListener("wheel", (e) => {
      if (e.deltaY < 0) {
        const s = getState();
        if (s.scrollAtBottom) {
          s.scrollAtBottom = false;
          updateScrollPill(false, s.conn === "live");
        }
      }
    }, { passive: true });

    let touchStartY = 0;
    feed.addEventListener("touchstart", (e) => {
      if (e.touches?.[0]) touchStartY = e.touches[0].clientY;
    }, { passive: true });
    feed.addEventListener("touchmove", (e) => {
      if (e.touches?.[0]) {
        const currentY = e.touches[0].clientY;
        if (currentY > touchStartY + 8) {
          const s = getState();
          if (s.scrollAtBottom) {
            s.scrollAtBottom = false;
            updateScrollPill(false, s.conn === "live");
          }
        }
      }
    }, { passive: true });
  }

  // Composer auto-grow
  root.addEventListener("input", (e) => {
    if (e.target.id === "koda-textarea") {
      e.target.style.height = "auto";
      e.target.style.height = Math.min(e.target.scrollHeight, 8 * 24) + "px";
    }
  });
}

let _holdTarget = null;
let _holdTimer  = null;
let _holdRing   = null;

function handleClick(e) {
  const s = getState();

  // Dismiss modals on backdrop click
  if (e.target && e.target.classList && e.target.classList.contains("gateway-overlay-backdrop")) {
    setState({
      accountCenterModalOpen: false,
      googleAuthModalOpen: false,
      googleAuthDetailsOpen: false,
      authModalOpen: false,
      authModalError: "",
      authModalNotice: "",
      contextPreviewModal: null,
      addContextModalOpen: false,
      addTaskModalOpen: false,
      searchModalOpen: false,
      snapshotVerifyModalOpen: false,
      showAddAccountForm: false,
      apiKeysModalOpen: false,
    });
    render();
    return;
  }

  const action = e.target.closest("[data-action]")?.dataset.action;
  const tabbarItem = e.target.closest(".tabbar__item[data-tab]")?.dataset.tab;
  if (tabbarItem) {
    setState({ activeTab: tabbarItem });
    render();
    return;
  }
  if (!action) return;

  switch (action) {
    case "desktop-submit-auth": {
      const emailEl = document.getElementById("koda-desktop-email");
      const passEl = document.getElementById("koda-desktop-password");
      const nameEl = document.getElementById("koda-desktop-name");
      const nameGroup = document.getElementById("koda-desktop-name-group");
      const errEl = document.getElementById("koda-desktop-auth-error");
      const btn = document.getElementById("koda-desktop-auth-submit");

      const email = emailEl?.value?.trim() || "";
      const password = passEl?.value || "";
      const displayName = nameEl?.value?.trim() || "";
      const isRegister = nameGroup && nameGroup.style.display !== "none";

      if (!email || !password) {
        if (errEl) { errEl.textContent = "Please enter both email and password."; errEl.style.display = "block"; }
        break;
      }

      if (btn) { btn.disabled = true; btn.textContent = isRegister ? "Creating account…" : "Signing in…"; }

      const authAction = isRegister
        ? kodaAPI.registerNative({ email, password, displayName })
        : kodaAPI.loginNative({ email, password });

      authAction.then(async () => {
        try { localStorage.setItem("koda_desktop_operator", "false"); } catch (_) {}
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(false);
        }
        const app = document.getElementById("koda-app");
        if (app) app.dataset.rendered = "";
        render();
        showToast(isRegister ? "Account created and signed in" : "Signed in successfully", "ok", 3000);
      }).catch(err => {
        if (btn) { btn.disabled = false; btn.textContent = isRegister ? "Create Account" : "Sign In"; }
        if (errEl) { errEl.textContent = err.message || "Authentication failed. Try again."; errEl.style.display = "block"; }
      });
      break;
    }
    case "desktop-toggle-mode": {
      const nameGroup = document.getElementById("koda-desktop-name-group");
      const btn = document.getElementById("koda-desktop-auth-submit");
      const title = document.getElementById("koda-desktop-title");
      const subtitle = document.getElementById("koda-desktop-subtitle");
      const toggleBtn = e.target.closest("[data-action='desktop-toggle-mode']");

      if (nameGroup) {
        const isRegistering = nameGroup.style.display !== "none";
        if (isRegistering) {
          nameGroup.style.display = "none";
          if (btn) btn.textContent = "Sign In";
          if (title) title.textContent = "Welcome to Koda";
          if (subtitle) subtitle.textContent = "Sign in to access your local workspace, configure AI provider API keys, and run multi-model routing.";
          if (toggleBtn) toggleBtn.innerHTML = `Need an account? <span style="color:#ffffff;text-decoration:underline;">Create one</span>`;
        } else {
          nameGroup.style.display = "block";
          if (btn) btn.textContent = "Create Account";
          if (title) title.textContent = "Create Koda Account";
          if (subtitle) subtitle.textContent = "Create a local account with email and password to store your workspace conversations and keys.";
          if (toggleBtn) toggleBtn.innerHTML = `Already have an account? <span style="color:#ffffff;text-decoration:underline;">Sign in</span>`;
        }
      }
      break;
    }
    case "desktop-continue-operator": {
      try { localStorage.setItem("koda_desktop_operator", "true"); } catch (_) {}
      const runReload = async () => {
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(false);
        }
        const app = document.getElementById("koda-app");
        if (app) app.dataset.rendered = "";
        render();
        showToast("Entered workspace as Local Operator", "ok", 3000);
      };
      runReload();
      break;
    }
    case "user-logout": {
      kodaAPI.logout().then(async () => {
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(false);
        }
        const app = document.getElementById("koda-app");
        if (app) app.dataset.rendered = "";
        render();
        showToast("Signed out of Koda workspace", "ok", 3000);
      });
      break;
    }
    case "open-apikeys-modal": {
      setState({ apiKeysModalOpen: true });
      render();
      kodaAPI.listUserAPIKeys?.().then(res => {
        if (res) {
          setState({
            userApiKeys: Array.isArray(res.apiKeys) ? res.apiKeys : [],
            airouterConfigured: !!res.airouterConfigured,
            hasConfiguredProviders: !!res.hasConfiguredProviders,
            executableModels: Array.isArray(res.executableModels) ? res.executableModels : getState().executableModels,
            apiKeysModalOpen: true,
          });
          render();
        }
      }).catch(() => render());
      break;
    }
    case "close-apikeys-modal": {
      if (e.target.closest(".modal-window") && !e.target.closest("button[data-action='close-apikeys-modal']")) {
        break;
      }
      setState({ apiKeysModalOpen: false });
      render();
      break;
    }
    case "login-judge-demo": {
      const btn = e.target.closest("[data-action='login-judge-demo']");
      if (btn) {
        btn.disabled = true;
        btn.innerHTML = `<span>Authenticating with Judge Pass...</span>`;
      }
      kodaAPI.loginJudgeDemo().then(async (data) => {
        showToast("✓ Authenticated with Judge Pass!", "ok", 3000);
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        } else {
          setState({
            googleAuth: {
              configured: true,
              authenticated: true,
              user: data.user,
            },
            profile: data.user,
          });
        }
        render();
      }).catch(err => {
        showToast("Sign in failed: " + err.message, "err", 4000);
        if (btn) {
          btn.disabled = false;
          btn.innerHTML = `<span>⚡ Enter with Judge Evaluation Pass</span>`;
        }
      });
      break;
    }
    case "preset-airouter-url": {
      const btn = e.target.closest("[data-action='preset-airouter-url']");
      const url = btn?.dataset.url || "";
      const input = document.getElementById("airouter-base-url-input");
      if (input && url) input.value = url;
      break;
    }
    case "save-user-apikey": {
      const btn = e.target.closest("[data-action='save-user-apikey']");
      const provId = btn?.dataset.provider || "airouter";
      const keyInput = document.getElementById(provId === "airouter" ? "airouter-api-key-input" : `byok-key-${provId}`);
      const baseInput = provId === "airouter" ? document.getElementById("airouter-base-url-input") : null;
      const apiKey = keyInput?.value?.trim() || _apiKeyDrafts[provId] || "";
      const baseUrl = baseInput?.value?.trim() || "";
      if (!apiKey) {
        showToast("Please enter an API key first", "err", 2500);
        break;
      }
      _apiKeyDrafts[provId] = apiKey;
      showToast("API key saved. Testing connection...", "ok", 2500);
      if (btn) {
        btn.disabled = true;
        btn.innerHTML = `Testing connection...`;
      }
      kodaAPI.saveUserAPIKey({ providerId: provId, apiKey, baseUrl, validate: true }).then(res => {
        delete _apiKeyDrafts[provId];
        if (keyInput) keyInput.value = "";
        setState({
          userApiKeys: Array.isArray(res?.apiKeys) ? res.apiKeys : [],
          airouterConfigured: !!res?.airouterConfigured,
          hasConfiguredProviders: !!res?.hasConfiguredProviders,
          executableModels: Array.isArray(res?.executableModels) ? res.executableModels : getState().executableModels,
          userModelPreferences: res?.preferences || getState().userModelPreferences,
        });
        showToast(`Connected · ${res?.detectedLabel || (provId === "airouter" ? "AiRouter" : provId.toUpperCase())} verified`, "ok", 4000);
        render();
      }).catch(err => {
        _apiKeyDrafts[provId] = apiKey;
        showToast(`Connection failed — ${err.message}`, "err", 5500);
        if (btn) {
          btn.disabled = false;
          btn.textContent = "Retry Test";
        }
        kodaAPI.listUserAPIKeys().then(summary => {
          setState({
            userApiKeys: summary?.apiKeys || [],
            airouterConfigured: !!summary?.airouterConfigured,
            hasConfiguredProviders: !!summary?.hasConfiguredProviders,
          });
          render();
          const restoredInput = document.getElementById(provId === "airouter" ? "airouter-api-key-input" : `byok-key-${provId}`);
          if (restoredInput) restoredInput.value = apiKey;
        }).catch(() => {
          render();
          const restoredInput = document.getElementById(provId === "airouter" ? "airouter-api-key-input" : `byok-key-${provId}`);
          if (restoredInput) restoredInput.value = apiKey;
        });
      });
      break;
    }
    case "validate-user-apikey": {
      const btn = e.target.closest("[data-action='validate-user-apikey']");
      const provId = btn?.dataset.provider || "airouter";
      const keyInput = document.getElementById(provId === "airouter" ? "airouter-api-key-input" : `byok-key-${provId}`);
      const baseInput = provId === "airouter" ? document.getElementById("airouter-base-url-input") : null;
      const apiKey = keyInput?.value?.trim() || "";
      const baseUrl = baseInput?.value?.trim() || "";
      if (btn) {
        btn.disabled = true;
        btn.innerHTML = `Testing...`;
      }
      kodaAPI.validateUserAPIKey(provId, apiKey, baseUrl).then(res => {
        if (res?.valid) {
          showToast(`✓ ${res?.label || provId.toUpperCase()} verified with upstream!`, "ok", 3500);
        } else {
          showToast(`✗ Verification failed: ${res?.error || "Invalid API key"}`, "err", 5000);
        }
        kodaAPI.listUserAPIKeys().then(summary => {
          setState({
            userApiKeys: summary?.apiKeys || [],
            airouterConfigured: !!summary?.airouterConfigured,
            hasConfiguredProviders: !!summary?.hasConfiguredProviders,
          });
          render();
        });
      }).catch(err => {
        showToast("Test error: " + err.message, "err", 4000);
        if (btn) { btn.disabled = false; btn.textContent = "Test"; }
      });
      break;
    }
    case "delete-user-apikey": {
      const btn = e.target.closest("[data-action='delete-user-apikey']");
      const provId = btn?.dataset.provider || "";
      if (!provId) break;
      kodaAPI.deleteUserAPIKey(provId).then(res => {
        setState({
          userApiKeys: Array.isArray(res?.apiKeys) ? res.apiKeys : [],
          airouterConfigured: !!res?.airouterConfigured,
          hasConfiguredProviders: !!res?.hasConfiguredProviders,
          executableModels: Array.isArray(res?.executableModels) ? res.executableModels : getState().executableModels,
        });
        showToast(`${provId.toUpperCase()} disconnected`, "ok", 3000);
        render();
      }).catch(err => {
        showToast("Failed to disconnect: " + err.message, "err", 3000);
      });
      break;
    }
    case "toggle-model-menu": {
      setState({ modelMenuOpen: !getState().modelMenuOpen });
      render();
      break;
    }
    case "pick-manual-model": {
      const btn = e.target.closest("[data-action='pick-manual-model']");
      const prov = btn?.dataset.provider || "";
      const mod = btn?.dataset.model || "";
      if (!prov || !mod) break;
      const s = getState();
      const prefs = s.userModelPreferences || { routingMode: "manual", preferredManualModel: "", enabledModels: [] };
      const nextKey = `${prov}/${mod}`;
      setState({
        routingMode: "manual",
        selectedProviderId: prov,
        selectedModelId: mod,
        modelMenuOpen: false,
        userModelPreferences: { ...prefs, routingMode: "manual", preferredManualModel: nextKey },
        router: { ...(s.router || {}), mode: "manual" }
      });
      kodaAPI.updateUserPreferences?.({ routingMode: "manual", preferredManualModel: nextKey }).catch(() => {});
      render();
      break;
    }
    case "switch-to-manual-mode": {
      const s = getState();
      const prefs = s.userModelPreferences || { routingMode: "manual", preferredManualModel: "", enabledModels: [] };
      const enabledSet = new Set(prefs.enabledModels || []);
      const enabledExec = (s.executableModels || []).filter(m => m.executable && enabledSet.has(m.key));
      let prov = s.selectedProviderId;
      let mod = s.selectedModelId;
      if (!prov || prov === "auto" || !enabledExec.some(m => m.providerId === prov && m.modelId === mod)) {
        const prefKey = prefs.preferredManualModel;
        const chosen = enabledExec.find(m => m.key === prefKey) || enabledExec[0];
        prov = chosen?.providerId || "";
        mod = chosen?.modelId || "";
      }
      const nextKey = (prov && mod) ? `${prov}/${mod}` : "";
      setState({
        routingMode: "manual",
        selectedProviderId: prov,
        selectedModelId: mod,
        userModelPreferences: { ...prefs, routingMode: "manual", preferredManualModel: nextKey },
        router: { ...(s.router || {}), mode: "manual" }
      });
      kodaAPI.updateUserPreferences?.({ routingMode: "manual", preferredManualModel: nextKey || undefined }).catch(() => {});
      showToast("Switched to Manual Model Selection", "ok", 1500);
      render();
      break;
    }
    case "switch-to-auto-mode": {
      const s = getState();
      const prefs = s.userModelPreferences || { routingMode: "auto", preferredManualModel: "", enabledModels: [] };
      setState({
        routingMode: "auto",
        selectedProviderId: "auto",
        selectedModelId: "auto",
        userModelPreferences: { ...prefs, routingMode: "auto" },
        router: { ...(s.router || {}), mode: "auto" }
      });
      kodaAPI.updateUserPreferences?.({ routingMode: "auto" }).catch(() => {});
      showToast("Mode: Auto (Koda chooses)", "ok", 1500);
      render();
      break;
    }
    case "rename-conversation": {
      const btn = e.target.closest("[data-action='rename-conversation']");
      const convId = btn?.dataset.id;
      if (!convId) break;
      const curTitle = btn?.dataset.title || "";
      const nextTitle = window.prompt("Rename conversation:", curTitle);
      if (nextTitle !== null && nextTitle.trim() !== "" && nextTitle.trim() !== curTitle) {
        const trimmed = nextTitle.trim();
        kodaAPI.updateConversation(convId, { title: trimmed }).then(() => {
          updateConversationTitle(convId, trimmed);
          render();
          showToast("Conversation renamed", "ok", 1500);
        }).catch(err => showToast("Rename failed: " + err.message, "err", 2500));
      }
      break;
    }
    case "delete-conversation": {
      const btn = e.target.closest("[data-action='delete-conversation']");
      const convId = btn?.dataset.id;
      if (!convId) break;
      kodaAPI.deleteConversation(convId).then(() => {
        const s = getState();
        const remaining = (s.conversations || []).filter(c => c.id !== convId);
        const nextActive = s.activeConversationId === convId ? (remaining[0]?.id || null) : s.activeConversationId;
        setState({ conversations: remaining, activeConversationId: nextActive });
        render();
        showToast("Conversation deleted", "ok", 1500);
      }).catch(err => showToast("Delete failed: " + err.message, "err", 2500));
      break;
    }
    case "toggle-theme": {
      const cur = document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
      const next = cur === "dark" ? "light" : "dark";
      document.documentElement.setAttribute("data-theme", next);
      try {
        localStorage.setItem("koda-theme-v3", next);
        localStorage.setItem("koda-theme", next);
      } catch(err) {}
      showToast(`Switched to ${next === "dark" ? "Dark mode" : "Light mode"}`, "ok", 1500);
      render();
      break;
    }
    case "change-route":
    case "retry-route":
      break; // TODO: open popover
    case "collapse-turn": {
      const btn = e.target.closest("[data-action]");
      updateTurn(btn.dataset.participant, parseInt(btn.dataset.round), {
        collapsed: !getState().rounds.find(r => r.round === parseInt(btn.dataset.round))?.items.find(i => i.participant_id === btn.dataset.participant)?.collapsed
      });
      render();
      break;
    }
    case "copy-turn": {
      const btn = e.target.closest("[data-action]");
      const item = getState().rounds.find(r => r.round === parseInt(btn.dataset.round))?.items.find(i => i.participant_id === btn.dataset.participant);
      if (item) navigator.clipboard?.writeText(item.text).catch(() => {});
      break;
    }
    case "copy-msg": {
      const btn = e.target.closest("[data-action='copy-msg']");
      const msgId = btn?.dataset.msgId;
      const conv = (getState().conversations || []).find(c => c.id === getState().activeConversationId);
      const m = (conv?.messages || []).find(x => x.id === msgId);
      if (m?.content) {
        navigator.clipboard?.writeText(m.content).catch(() => {});
        showToast("Copied to clipboard", "ok", 1500);
      }
      break;
    }
    case "download-code-file": {
      const btn = e.target.closest("[data-action='download-code-file']");
      const filename = btn?.getAttribute("data-filename") || "script.txt";
      let text = "";

      const wrapper = btn?.closest(".code-wrapper");
      if (wrapper) {
        const codeEl = wrapper.querySelector("code");
        text = codeEl ? (codeEl.innerText || codeEl.textContent) : "";
      } else {
        const fileIdx = btn?.getAttribute("data-file-index");
        const container = btn?.closest(".message-card") || document.getElementById("koda-feed") || document.body;
        const allWrappers = container.querySelectorAll(".code-wrapper");
        if (fileIdx !== null && allWrappers[fileIdx]) {
          const codeEl = allWrappers[fileIdx].querySelector("code");
          text = codeEl ? (codeEl.innerText || codeEl.textContent) : "";
        } else {
          const match = container.querySelector(`.code-wrapper[data-filename="${filename}"]`);
          if (match) {
            const codeEl = match.querySelector("code");
            text = codeEl ? (codeEl.innerText || codeEl.textContent) : "";
          }
        }
      }

      if (text) {
        const blob = new Blob([text], { type: "text/plain;charset=utf-8" });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        setTimeout(() => URL.revokeObjectURL(url), 2000);
        showToast(`Downloaded ${filename}`, "ok", 2000);
      } else {
        showToast("File content unavailable", "err", 2000);
      }
      break;
    }
    case "download-all-zip": {
      const btn = e.target.closest("[data-action='download-all-zip']");
      const container = btn?.closest(".message-card") || document.getElementById("koda-feed") || document.body;
      const allWrappers = container.querySelectorAll(".code-wrapper");

      if (allWrappers.length === 0) {
        showToast("No code files found to package", "err", 2000);
        break;
      }

      const files = [];
      const usedNames = new Set();

      allWrappers.forEach((wrap, i) => {
        let name = wrap.getAttribute("data-filename") || `file_${i + 1}.txt`;
        if (usedNames.has(name)) {
          const parts = name.split(".");
          const ext = parts.length > 1 ? "." + parts.pop() : "";
          name = `${parts.join(".")}_${i + 1}${ext}`;
        }
        usedNames.add(name);

        const codeEl = wrap.querySelector("code");
        const text = codeEl ? (codeEl.innerText || codeEl.textContent) : "";
        if (text) {
          files.push({ name, content: text });
        }
      });

      if (files.length === 0) {
        showToast("No code files available to download", "err", 2000);
        break;
      }

      try {
        const zipBlob = createZipBlob(files);
        const url = URL.createObjectURL(zipBlob);
        const a = document.createElement("a");
        a.href = url;
        a.download = "koda-project.zip";
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        setTimeout(() => URL.revokeObjectURL(url), 2000);
        showToast(`Downloaded koda-project.zip (${files.length} file${files.length > 1 ? 's' : ''})`, "ok", 3000);
      } catch (err) {
        console.error("ZIP creation error:", err);
        showToast("Failed to create ZIP package", "err", 2500);
      }
      break;
    }
    case "copy-code": {
      const btn = e.target.closest("[data-action='copy-code']");
      const wrapper = btn?.closest(".code-wrapper");
      const codeEl = wrapper?.querySelector("code");
      const text = codeEl ? (codeEl.innerText || codeEl.textContent) : "";
      if (text) {
        navigator.clipboard?.writeText(text).catch(() => {});
        const origHTML = btn.innerHTML;
        btn.innerHTML = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="#48c78e" stroke-width="2.5"><polyline points="20 6 9 17 4 12"/></svg><span style="color:#48c78e;margin-left:4px;font-weight:600;">Copied!</span>`;
        btn.style.borderColor = "rgba(72,199,142,0.4)";
        showToast("Code copied to clipboard", "ok", 2000);
        setTimeout(() => {
          if (btn) {
            btn.innerHTML = origHTML;
            btn.style.borderColor = "";
          }
        }, 2200);
      }
      break;
    }
    case "toggle-code-view": {
      const btn = e.target.closest("[data-action='toggle-code-view']");
      const wrapper = btn?.closest(".code-wrapper");
      if (!wrapper) break;
      const targetView = btn.getAttribute("data-view");
      const previewPane = wrapper.querySelector(".code-preview-pane");
      const textPane = wrapper.querySelector(".code-text-pane");
      const allTabs = wrapper.querySelectorAll("[data-action='toggle-code-view']");
      allTabs.forEach(t => {
        const isActive = t === btn;
        t.classList.toggle("is-active", isActive);
        t.style.background = isActive ? "rgba(255,255,255,0.14)" : "transparent";
        t.style.color = isActive ? "#fff" : "var(--text-muted)";
      });
      if (targetView === "preview") {
        if (previewPane) previewPane.style.display = "flex";
        if (textPane) textPane.style.display = "none";
      } else {
        if (previewPane) previewPane.style.display = "none";
        if (textPane) textPane.style.display = "block";
      }
      break;
    }
    case "toggle-graphic-zoom": {
      const btn = e.target.closest("[data-action='toggle-graphic-zoom']");
      const wrapper = btn?.closest(".code-wrapper");
      if (!wrapper) break;
      const previewPane = wrapper.querySelector(".code-preview-pane");
      const isExpanded = wrapper.classList.toggle("is-expanded");
      if (previewPane) {
        previewPane.style.maxHeight = isExpanded ? "900px" : "540px";
      }
      btn.innerHTML = isExpanded
        ? `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/><line x1="14" y1="10" x2="21" y2="3"/><line x1="3" y1="21" x2="10" y2="14"/></svg><span>Contract</span>`
        : `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg><span>Expand</span>`;
      break;
    }
    case "toggle-preview-zoom": {
      const btn = e.target.closest("[data-action='toggle-preview-zoom']");
      const wrapper = btn?.closest(".code-wrapper");
      if (!wrapper) break;
      const previewPane = wrapper.querySelector(".code-preview-pane");
      const isExpanded = wrapper.classList.toggle("is-expanded");
      if (previewPane) {
        previewPane.style.height = isExpanded ? "850px" : "520px";
      }
      btn.innerHTML = isExpanded
        ? `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/><line x1="14" y1="10" x2="21" y2="3"/><line x1="3" y1="21" x2="10" y2="14"/></svg><span>Contract</span>`
        : `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg><span>Expand</span>`;
      break;
    }
    case "retry-message": {
      const s = getState();
      const messages = s.messages || [];
      let lastUserPrompt = "";
      for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i].role === "user" && messages[i].content) {
          lastUserPrompt = messages[i].content;
          break;
        }
      }
      if (lastUserPrompt && typeof window.kodaDispatchUserPrompt === "function") {
        showToast("Retrying generation...", "ok", 1500);
        window.kodaDispatchUserPrompt(lastUserPrompt);
      } else {
        showToast("Unable to automatically retry. Please re-enter your message.", "warn", 3000);
      }
      break;
    }
    case "quick-generate-photo": {
      const btn = e.target.closest("[data-action='quick-generate-photo']");
      const prompt = btn?.getAttribute("data-prompt");
      if (!prompt) break;
      const container = btn.parentElement;
      const encoded = encodeURIComponent(prompt.trim());
      const imgUrl = `https://image.pollinations.ai/prompt/${encoded}?width=1024&height=1024&nologo=true`;
      container.innerHTML = `
      <div class="koda-media-card" style="margin:12px 0;max-width:620px;border-radius:10px;overflow:hidden;border:1px solid rgba(255,255,255,0.12);background:rgba(255,255,255,0.03);box-shadow:0 6px 24px rgba(0,0,0,0.4);">
        <div style="position:relative;background:#0d0d11;display:flex;align-items:center;justify-content:center;min-height:240px;max-height:520px;overflow:hidden;">
          <img src="${imgUrl}" alt="${esc(prompt)}" loading="lazy" style="width:100%;height:auto;max-height:520px;object-fit:contain;display:block;" />
        </div>
        <div style="display:flex;align-items:center;justify-content:space-between;padding:8px 14px;background:rgba(255,255,255,0.04);border-top:1px solid rgba(255,255,255,0.08);font-size:11.5px;color:var(--text-muted);">
          <span style="display:flex;align-items:center;gap:6px;font-weight:500;color:var(--text);">
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="#ff5500" stroke-width="2"><rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/></svg>
            Generated Photo
          </span>
          <a href="${imgUrl}" target="_blank" rel="noopener noreferrer" style="color:var(--tx-3);text-decoration:none;font-size:11px;">Open Full Res</a>
        </div>
      </div>`;
      break;
    }
    case "set-mode": {
      const btn = e.target.closest("[data-action='set-mode']");
      const m = btn?.dataset.mode || "auto";
      const s = getState();
      if (m === "auto") {
        setState({
          selectedProviderId: "auto",
          selectedModelId: "auto",
          router: { ...s.router, mode: "auto" }
        });
        showToast("Mode: Auto (Koda chooses)", "ok", 1500);
      } else if (m === "single") {
        let prov = s.selectedProviderId;
        let mod = s.selectedModelId;
        if (!prov || prov === "auto") {
          prov = "koda-sandbox";
          mod = "koda-diagnostic-v1";
        }
        setState({
          selectedProviderId: prov,
          selectedModelId: mod,
          router: { ...s.router, mode: "single" }
        });
        showToast(`Mode: Single Model (${mod})`, "ok", 1500);
      } else if (m === "debate") {
        setState({
          router: { ...s.router, mode: "debate" }
        });
        showToast("Mode: Multi-Model Debate", "ok", 1500);
      }
      render();
      break;
    }
    case "new-conversation": {
      setState({
        activeConversationId: null,
        composer: { ...getState().composer, draft: "", state: "empty" },
      });
      const ta = document.getElementById("koda-textarea");
      if (ta) {
        ta.value = "";
        ta.focus();
      }
      render();
      break;
    }
    case "select-diagnostic-sandbox": {
      setState({
        selectedProviderId: "koda-sandbox",
        selectedModelId: "koda-diagnostic-v1",
        router: { ...getState().router, mode: "single" },
      });
      showToast("Switched to Koda Diagnostic Sandbox (Offline)", "ok", 2500);
      render();
      break;
    }
    case "toggle-inspector": {
      const s = getState();
      const currentlyOpen = !!s.vaultOpen;
      const nextOpen = !currentlyOpen;
      setState({ vaultCollapsed: !nextOpen, vaultOpen: nextOpen });
      render();
      break;
    }
    case "toggle-sidebar": {
      const s = getState();
      setState({ sidebarExpanded: !s.sidebarExpanded });
      render();
      break;
    }
    case "select-conversation": {
      const btn = e.target.closest("[data-action='select-conversation']");
      const id = btn?.dataset.id;
      if (id) {
        setState({ activeConversationId: id });
        render();
      }
      break;
    }
    case "copy-google-login-url": {
      const returnDest = typeof window !== "undefined" ? `${window.location.origin}/app.html` : "/app.html";
      const url = kodaAPI.getGoogleLoginURL ? kodaAPI.getGoogleLoginURL(returnDest) : window.location.origin + "/auth/google/login";
      if (url && navigator.clipboard?.writeText) {
        navigator.clipboard.writeText(url).then(() => {
          showToast("Copied Google sign-in link to clipboard! Paste into your regular browser window.", "ok", 4000);
        }).catch(() => {
          prompt("Copy this URL into your normal browser:", url);
        });
      } else {
        prompt("Copy this URL into your normal browser:", url);
      }
      break;
    }
    case "quick-prompt": {
      const s = getState();
      if (s.conn === "live" || s.composer?.state === "sending") {
        showToast("Please wait for Koda to finish responding.", "warn", 2500);
        break;
      }
      const btn = e.target.closest("[data-action='quick-prompt']");
      const promptText = btn?.dataset.prompt || "";
      if (promptText) {
        const ta = document.getElementById("koda-textarea");
        if (ta) {
          ta.value = promptText;
          ta.focus();
          ta.setSelectionRange(promptText.length, promptText.length);
        }
        if (s.composer) {
          s.composer.draft = promptText;
          s.composer.state = "ready";
        }
        const sendBtn = document.getElementById("koda-send");
        if (sendBtn) sendBtn.disabled = false;
      }
      break;
    }
    case "scroll-to-bottom": {
      const feed = document.getElementById("koda-feed");
      if (feed) {
        feed.scrollTop = feed.scrollHeight;
        const s = getState();
        s.scrollAtBottom = true;
        updateScrollPill(true, s.conn === "live");
      }
      break;
    }
    case "close-sheets":
      setState({ vaultOpen: false, routerOpen: false });
      render();
      break;
    case "open-account-center":
    case "add-account":
      showToast("Settings is ready to be rebuilt from scratch.", "info", 2500);
      break;
    case "close-account-center":
      setState({ accountCenterModalOpen: false, showAddAccountForm: false, googleAuthModalOpen: false, googleAuthDetailsOpen: false });
      render();
      break;
    case "google-sign-in": {
      const returnDest = typeof window !== "undefined" ? `${window.location.origin}/app.html` : "/app.html";
      if (!kodaAPI.initiateGoogleLogin(returnDest)) {
        setState({ authModalError: "Canonical Koda Go backend URL is not configured yet." });
        render();
      }
      break;
    }
    case "connect-backend-url": {
      const input = document.getElementById("koda-backend-url-input");
      const url = input ? input.value.trim() : "";
      if (!url) {
        showToast("Please enter a backend URL (e.g. https://... or http://127.0.0.1:8420)", "warn", 3000);
        return;
      }
      if (!url.startsWith("http://") && !url.startsWith("https://")) {
        showToast("Invalid URL scheme. Must start with https:// or http://", "warn", 3000);
        return;
      }
      showToast("Connecting to backend and verifying health...", "ok", 3000);
      kodaAPI.checkBackendHealth(url).then(res => {
        if (res.ok) {
          kodaAPI.setBackendURL(url);
          showToast("Backend connected & verified! Reloading...", "ok", 2000);
          setTimeout(() => window.location.reload(), 1000);
        } else {
          showToast("Backend connection failed: " + res.error, "err", 5000);
        }
      });
      break;
    }
    case "clear-backend-url": {
      kodaAPI.setBackendURL("");
      showToast("Backend URL cleared. Reverting to standalone mode...", "ok", 2000);
      setTimeout(() => window.location.reload(), 800);
      break;
    }
    case "launch-local-workspace": {
      window.open("http://127.0.0.1:8420/app.html", "_blank");
      break;
    }
    case "open-google-auth-info":
      if (s.accountCenterModalOpen) {
        setState({ googleAuthDetailsOpen: !s.googleAuthDetailsOpen });
      } else {
        setState({ googleAuthModalOpen: true, accountCenterModalOpen: false });
      }
      render();
      break;
    case "toggle-google-auth-details":
      setState({ googleAuthDetailsOpen: !s.googleAuthDetailsOpen });
      render();
      break;
    case "close-google-auth-info":
      setState({ googleAuthModalOpen: false });
      render();
      break;
    case "open-native-auth": {
      const btn = e.target.closest("[data-action='open-native-auth']");
      const rawMode = btn?.dataset.mode || "entry";
      const mode = rawMode === "signin" ? "entry" : rawMode;
      setState({
        authModalOpen: true,
        authModalMode: mode,
        authModalError: "",
        authModalNotice: "",
        accountCenterModalOpen: false,
        googleAuthModalOpen: false,
      });
      render();
      setTimeout(() => {
        const focusEl = document.getElementById("koda-auth-email") || document.getElementById("koda-auth-name") || document.getElementById("koda-auth-reset-email") || document.getElementById("koda-auth-verify-token");
        focusEl?.focus();
      }, 40);
      break;
    }
    case "close-native-auth":
      setState({ authModalOpen: false, authModalError: "", authModalNotice: "", authModalLoading: false });
      render();
      break;
    case "toggle-auth-password": {
      const btn = e.target.closest("[data-action='toggle-auth-password']");
      const targetId = btn?.dataset.target;
      const input = targetId ? document.getElementById(targetId) : null;
      if (input && btn) {
        const showing = input.type === "text";
        input.type = showing ? "password" : "text";
        btn.setAttribute("aria-pressed", showing ? "false" : "true");
        btn.setAttribute("aria-label", showing ? "Show password" : "Hide password");
        btn.textContent = showing ? "Show" : "Hide";
      }
      break;
    }
    case "switch-auth-mode": {
      const btn = e.target.closest("[data-action='switch-auth-mode']");
      const mode = btn?.dataset.mode || "entry";
      const typedEmail = document.getElementById("koda-auth-email")?.value?.trim();
      setState({
        authModalMode: mode,
        authModalEmail: typedEmail || getState().authModalEmail || "",
        authModalError: "",
        authModalNotice: "",
      });
      render();
      setTimeout(() => {
        const focusEl = document.getElementById("koda-auth-password") || document.getElementById("koda-auth-email") || document.getElementById("koda-auth-name");
        focusEl?.focus();
      }, 40);
      break;
    }
    case "submit-email-continue": {
      const email = document.getElementById("koda-auth-email")?.value?.trim() || "";
      if (!email || !/^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/.test(email)) {
        setState({ authModalError: "Enter a valid email address." });
        render();
        break;
      }
      setState({
        authModalMode: "password",
        authModalEmail: email,
        authModalError: "",
        authModalNotice: "",
      });
      render();
      setTimeout(() => document.getElementById("koda-auth-password")?.focus(), 40);
      break;
    }
    case "submit-native-login": {
      const email = document.getElementById("koda-auth-email")?.value?.trim() || getState().authModalEmail || "";
      const password = document.getElementById("koda-auth-password")?.value || "";
      if (!email || !password) {
        setState({ authModalError: "Email address and password are required." });
        render();
        break;
      }
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.loginNative({ email, password }).then(async (res) => {
        try { localStorage.removeItem("koda_google_user"); } catch (_) {}
        setState({ authModalLoading: false, authModalOpen: false, authModalMode: "entry", authModalEmail: "", authModalError: "", authModalNotice: "" });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        } else {
          setState({
            nativeAuth: {
              enabled: true,
              authenticated: true,
              authMethod: res.authMethod || "koda_native",
              user: res.user || null,
              emailProviderConfigured: !!res.emailProviderConfigured,
            }
          });
        }
        showToast("Signed in to Koda", "ok", 3000);
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Sign in failed." });
        render();
      });
      break;
    }
    case "submit-native-register": {
      const displayName = document.getElementById("koda-auth-name")?.value?.trim() || "";
      const email = document.getElementById("koda-auth-email")?.value?.trim() || getState().authModalEmail || "";
      const password = document.getElementById("koda-auth-password")?.value || "";
      const confirmPassword = document.getElementById("koda-auth-password-confirm")?.value || "";
      if (!email || password.length < 8) {
        setState({ authModalError: "Enter a valid email address and a password of at least 8 characters." });
        render();
        break;
      }
      if (password !== confirmPassword) {
        setState({ authModalError: "Passwords do not match." });
        render();
        break;
      }
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.registerNative({ email, password, displayName }).then(async (res) => {
        try { localStorage.removeItem("koda_google_user"); } catch (_) {}
        const needsVerify = !!res.emailVerificationSent;
        setState({
          authModalLoading: false,
          authModalOpen: needsVerify,
          authModalMode: needsVerify ? "verify" : "entry",
          authModalEmail: "",
          authModalError: "",
          authModalNotice: needsVerify ? "Account created! Check your inbox for the verification token." : "",
        });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        } else {
          setState({
            nativeAuth: {
              enabled: true,
              authenticated: true,
              authMethod: res.authMethod || "koda_native",
              user: res.user || null,
              emailProviderConfigured: !!res.emailProviderConfigured,
            }
          });
        }
        const msg = res.emailVerificationSent
          ? "Account created! Verification email sent."
          : "Account created! You can verify email once email delivery is configured.";
        showToast(msg, "ok", 4000);
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Unable to create account with the provided details." });
        render();
      });
      break;
    }
    case "request-email-verification": {
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.requestEmailVerification().then((res) => {
        setState({
          authModalLoading: false,
          authModalNotice: res.message || "Verification email dispatched if eligible.",
        });
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Verification email delivery unavailable." });
        render();
      });
      break;
    }
    case "confirm-email-verification": {
      const token = document.getElementById("koda-auth-verify-token")?.value?.trim() || "";
      if (!token) {
        setState({ authModalError: "Enter your verification token." });
        render();
        break;
      }
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.confirmEmailVerification(token).then(async () => {
        setState({ authModalLoading: false, authModalNotice: "Email address verified." });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        }
        showToast("Email verified!", "ok", 3000);
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Invalid or expired verification token." });
        render();
      });
      break;
    }
    case "submit-password-reset-request": {
      const email = document.getElementById("koda-auth-reset-email")?.value?.trim() || "";
      if (!email) {
        setState({ authModalError: "Enter your account email address." });
        render();
        break;
      }
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.requestPasswordReset(email).then((res) => {
        setState({
          authModalLoading: false,
          authModalNotice: res.message || "If an account exists for that email, reset instructions have been sent.",
        });
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Unable to send password reset email." });
        render();
      });
      break;
    }
    case "submit-password-reset-confirm": {
      const token = document.getElementById("koda-auth-reset-token")?.value?.trim() || "";
      const newPassword = document.getElementById("koda-auth-new-password")?.value || "";
      if (!token || newPassword.length < 8) {
        setState({ authModalError: "Enter the reset token and a new password (8+ characters)." });
        render();
        break;
      }
      setState({ authModalLoading: true, authModalError: "", authModalNotice: "" });
      render();
      kodaAPI.confirmPasswordReset({ token, newPassword }).then(async () => {
        localStorage.removeItem("koda_google_user");
        setState({
          authModalLoading: false,
          authModalMode: "signin",
          authModalError: "",
          authModalNotice: "Password updated and prior sessions revoked. Sign in with your new password.",
          nativeAuth: { ...(getState().nativeAuth || {}), authenticated: false, user: null, authMethod: "" },
        });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        }
        render();
      }).catch((err) => {
        setState({ authModalLoading: false, authModalError: err.message || "Invalid or expired reset token." });
        render();
      });
      break;
    }
    case "revoke-all-sessions":
      kodaAPI.revokeAllSessions().then(async () => {
        localStorage.removeItem("koda_google_user");
        setState({
          authModalOpen: false,
          nativeAuth: { ...(getState().nativeAuth || {}), authenticated: false, user: null, authMethod: "" },
          googleAuth: { configured: !!s.googleAuth?.configured, authenticated: false, user: null },
        });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        }
        showToast("Signed out across all sessions", "ok", 3000);
        render();
      }).catch((err) => {
        showToast("Session revocation failed: " + err.message, "err", 4000);
      });
      break;
    case "koda-sign-out":
      localStorage.removeItem("koda_google_user");
      kodaAPI.logout().then(async () => {
        setState({
          authModalOpen: false,
          nativeAuth: { ...(getState().nativeAuth || {}), authenticated: false, user: null, authMethod: "" },
          googleAuth: { configured: !!s.googleAuth?.configured, authenticated: false, user: null },
          profile: null,
        });
        if (typeof window !== "undefined" && typeof window.__kodaReloadBootstrap === "function") {
          await window.__kodaReloadBootstrap(true);
        }
        showToast("Signed out", "ok", 3000);
        render();
      }).catch(err => {
        showToast("Logout failed: " + err.message, "err", 4000);
      });
      break;
    case "google-sign-out":
      localStorage.removeItem("koda_google_user");
      kodaAPI.logout().then(() => {
        setState({
          googleAuth: { configured: !!s.googleAuth?.configured, authenticated: false, user: null },
          profile: {
            id: "user_local_default",
            email: "",
            name: "Guest",
            authStatus: "local_workspace",
            isPrimary: true,
            linkedEmails: [],
          }
        });
        showToast("Signed out of Google session", "ok", 3000);
        render();
      }).catch(err => {
        showToast("Logout failed: " + err.message, "err", 4000);
      });
      break;
    case "show-add-account-form":
      setState({ accountCenterModalOpen: true, showAddAccountForm: true });
      render();
      setTimeout(() => {
        const el = document.getElementById("add-account-form-container");
        if (el) el.scrollIntoView({ behavior: "smooth", block: "center" });
      }, 60);
      break;
    case "cancel-add-account":
      setState({ showAddAccountForm: false });
      render();
      break;
    case "quick-connect-provider": {
      const btn = e.target.closest("[data-action='quick-connect-provider']");
      const prov = btn?.dataset.provider || "gemini";
      if (prov === "claude") {
        setState({ claudeAuthModalOpen: true });
        render();
        break;
      }
      if (prov === "chatgpt") {
        setState({ chatgptAuthModalOpen: true });
        render();
        break;
      }
      const userEmail = getState().googleAuth?.user?.email || getState().nativeAuth?.user?.email || getState().profile?.email || "";
      const provNames = { gemini: "Google Gemini", claude: "Anthropic Claude", chatgpt: "OpenAI ChatGPT", deepseek: "DeepSeek", perplexity: "Perplexity AI", grok: "xAI Grok", meta: "Meta AI", mistral: "Mistral AI" };
      const label = (provNames[prov] || prov.toUpperCase()) + " Account";

      kodaAPI.addAccount({
        providerId: prov,
        label,
        email: userEmail,
        accountTier: "Active Session",
        authType: "oauth_bearer",
        secret: "session_valid",
      }).then(async () => {
        const fresh = await kodaAPI.listAccounts();
        const updatedProviders = (getState().providers || []).map(p => {
          if (p.id === prov) {
            return { ...p, authConfigured: true, connectionState: "connected_validated", providerStatus: "ready" };
          }
          return p;
        });
        setState({
          accounts: (fresh || []).map(a => ({ ...a, _uiState: "ready" })),
          providers: updatedProviders,
          selectedProviderId: prov,
          showAddAccountForm: false
        });
        showToast(`Connected ${label} (Zero API Key)`, "ok", 4000);
        render();
      }).catch(err => {
        showToast("Failed to connect account: " + err.message, "err", 4000);
      });
      break;
    }
    case "close-claude-auth": {
      setState({ claudeAuthModalOpen: false });
      render();
      break;
    }
    case "submit-claude-signin": {
      const emailInput = document.getElementById("claude-signin-email");
      const tierSelect = document.getElementById("claude-signin-tier");
      const userEmail = emailInput?.value?.trim() || getState().googleAuth?.user?.email || getState().nativeAuth?.user?.email || getState().profile?.email || "";
      const tier = tierSelect?.value || "Claude Pro Session";

      kodaAPI.addAccount({
        providerId: "claude",
        label: "Anthropic Claude (Connected)",
        email: userEmail,
        accountTier: tier,
        authType: "oauth_bearer",
        secret: "claude_session_valid",
      }).then(async () => {
        const fresh = await kodaAPI.listAccounts();
        const updatedProviders = (getState().providers || []).map(p => {
          if (p.id === "claude") {
            return { ...p, authConfigured: true, connectionState: "connected_validated", providerStatus: "ready" };
          }
          return p;
        });
        setState({
          accounts: (fresh || []).map(a => ({ ...a, _uiState: "ready" })),
          providers: updatedProviders,
          selectedProviderId: "claude",
          selectedModelId: "claude-3-5-sonnet",
          claudeAuthModalOpen: false,
          showAddAccountForm: false
        });
        showToast("Anthropic Claude Account Connected!", "ok", 4000);
        render();
      }).catch(err => {
        showToast("Failed to connect Claude: " + err.message, "err", 4000);
      });
      break;
    }
    case "close-chatgpt-auth": {
      setState({ chatgptAuthModalOpen: false });
      render();
      break;
    }
    case "submit-chatgpt-signin": {
      const emailInput = document.getElementById("chatgpt-signin-email");
      const tierSelect = document.getElementById("chatgpt-signin-tier");
      const userEmail = emailInput?.value?.trim() || getState().googleAuth?.user?.email || getState().nativeAuth?.user?.email || getState().profile?.email || "";
      const tier = tierSelect?.value || "ChatGPT Plus Session";

      kodaAPI.addAccount({
        providerId: "chatgpt",
        label: "OpenAI ChatGPT (Connected)",
        email: userEmail,
        accountTier: tier,
        authType: "oauth_bearer",
        secret: "chatgpt_session_valid",
      }).then(async () => {
        const fresh = await kodaAPI.listAccounts();
        const updatedProviders = (getState().providers || []).map(p => {
          if (p.id === "chatgpt") {
            return { ...p, authConfigured: true, connectionState: "connected_validated", providerStatus: "ready" };
          }
          return p;
        });
        setState({
          accounts: (fresh || []).map(a => ({ ...a, _uiState: "ready" })),
          providers: updatedProviders,
          selectedProviderId: "chatgpt",
          selectedModelId: "gpt-4o",
          chatgptAuthModalOpen: false,
          showAddAccountForm: false
        });
        showToast("OpenAI ChatGPT Account Connected!", "ok", 4000);
        render();
      }).catch(err => {
        showToast("Failed to connect ChatGPT: " + err.message, "err", 4000);
      });
      break;
    }
    case "remove-account": {
      const btn = e.target.closest("[data-action='remove-account']");
      const acctId = btn?.dataset.id;
      if (acctId) {
        kodaAPI.deleteAccount(acctId).then(async () => {
          const fresh = await kodaAPI.listAccounts();
          const targetProv = acctId.includes("claude") ? "claude" : (acctId.includes("chatgpt") ? "chatgpt" : acctId.replace("acct_", "").split("_")[0]);
          const updatedProviders = (getState().providers || []).map(p => {
            if (p.id === targetProv) {
              return { ...p, authConfigured: false, connectionState: "unconfigured", providerStatus: "unconfigured" };
            }
            return p;
          });
          setState({
            accounts: (fresh || []).map(a => ({ ...a, _uiState: "ready" })),
            providers: updatedProviders
          });
          showToast("Account disconnected", "ok");
          render();
        }).catch(err => {
          showToast("Failed to remove: " + err.message, "err");
        });
      }
      break;
    }
    case "validate-account": {
      const btn = e.target.closest("[data-action='validate-account']");
      const acctId = btn?.dataset.id;
      if (acctId) {
        btn.disabled = true;
        btn.textContent = "Checking...";
        kodaAPI.validateAccount(acctId).then(async (res) => {
          const fresh = await kodaAPI.listAccounts();
          setState({ accounts: (fresh || []).map(a => ({ ...a, _uiState: "ready" })) });
          if (res && res.valid) {
            showToast("API Key validated successfully with upstream provider", "ok");
          } else {
            showToast(`Validation failed: ${res?.error || 'Invalid credentials'}`, "err");
          }
          render();
        }).catch(err => {
          showToast("Validation request error: " + err.message, "err");
          btn.disabled = false;
          btn.textContent = "Validate";
        });
      }
      break;
    }
    case "confirm-coding-provider": {
      const btn = e.target.closest("[data-action='confirm-coding-provider']");
      const prov = btn?.dataset.provider;
      const mod = btn?.dataset.model;
      const task = getState().pendingCodingTask;
      if (task) {
        setState({
          pendingCodingTask: null,
          selectedProviderId: prov,
          selectedModelId: mod,
        });
        render();
        document.dispatchEvent(new CustomEvent("koda:send", {
          detail: {
            prompt: task.prompt,
            confirmedCodingSelection: true,
            providerId: prov,
            modelId: mod,
          }
        }));
      }
      break;
    }
    case "confirm-collaboration-opt-in": {
      const c = getState().pendingCollaboration;
      if (c) {
        setState({ pendingCollaboration: null });
        render();
        document.dispatchEvent(new CustomEvent("koda:send", {
          detail: {
            prompt: c.prompt,
            optInCollaboration: true,
          }
        }));
      }
      break;
    }
    case "cancel-collaboration": {
      setState({
        pendingCollaboration: null,
        router: { ...getState().router, mode: "auto" },
      });
      showToast("Multi-model collaboration cancelled. Switched to single-model mode.", "ok", 2000);
      render();
      break;
    }
    case "set-coding-policy": {
      const val = e.target.value;
      const prefs = getState().routingPreferences || {};
      kodaAPI.updateRoutingPreferences({
        ...prefs,
        defaultCodingPolicy: val,
      }).then(updated => {
        setState({ routingPreferences: updated });
        showToast(`Coding Policy: ${val === 'ask_each_time' ? 'Ask each time' : 'Assigned provider'}`, "ok");
        render();
      }).catch(err => {
        showToast("Failed to update policy: " + err.message, "err");
      });
      break;
    }
    case "toggle-multi-model-policy": {
      const checked = e.target.checked;
      const prefs = getState().routingPreferences || {};
      kodaAPI.updateRoutingPreferences({
        ...prefs,
        multiModelCollaboration: checked,
      }).then(updated => {
        setState({ routingPreferences: updated });
        showToast(`Multi-Model Collaboration: ${checked ? 'Enabled' : 'Disabled'}`, "ok");
        render();
      }).catch(err => {
        showToast("Failed to update policy: " + err.message, "err");
      });
      break;
    }
    case "set-inspector-tab": {
      const btn = e.target.closest("[data-tab]");
      const tab = btn?.dataset.tab;
      if (tab) {
        setState({ inspectorTab: tab });
        render();
      }
      break;
    }
    case "select-theme": {
      const btn = e.target.closest("[data-theme]");
      const theme = btn?.dataset.theme || "dark";
      if (theme === "system") {
        const isDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
        document.documentElement.setAttribute("data-theme", isDark ? "dark" : "light");
      } else {
        document.documentElement.setAttribute("data-theme", theme);
      }
      try {
        localStorage.setItem("koda-theme-v3", theme);
        localStorage.setItem("koda-theme", theme);
        const rawSettings = localStorage.getItem("koda_settings_v1");
        if (rawSettings) {
          const s = JSON.parse(rawSettings);
          s.appearance = s.appearance || {};
          s.appearance.theme = theme;
          localStorage.setItem("koda_settings_v1", JSON.stringify(s));
        }
      } catch(err) {}
      showToast(`Theme set to ${theme.toUpperCase()}`, "ok", 1500);
      render();
      break;
    }
    case "set-account-modal-tab": {
      const btn = e.target.closest("[data-tab]");
      const tab = btn?.dataset.tab;
      if (tab) {
        setState({ accountModalTab: tab });
        render();
      }
      break;
    }
    case "toggle-evidence-expand": {
      const btn = e.target.closest("[data-id]");
      const id = btn?.dataset.id;
      if (id) {
        const cur = getState().expandedEvidence || {};
        setState({ expandedEvidence: { ...cur, [id]: !cur[id] } });
        render();
      }
      break;
    }
    case "copy-session-id": {
      const chip = e.target.closest("[data-session-id]");
      const sessId = chip?.dataset.sessionId || getState().serverSessionToken || "";
      if (sessId) {
        navigator.clipboard?.writeText(sessId).catch(() => {});
        showToast("Session ID copied to clipboard", "ok", 1500);
      }
      break;
    }
    case "open-context-preview": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      showToast("Fetching assembled context...", "ok", 1000);
      kodaAPI.contextPreview(projId).then(preview => {
        setState({ contextPreviewModal: preview });
        render();
      }).catch(err => {
        showToast("Failed to fetch context preview: " + err.message, "err", 4000);
      });
      break;
    }
    case "close-context-preview": {
      setState({ contextPreviewModal: null });
      render();
      break;
    }
    case "open-add-context": {
      setState({ addContextModalOpen: true });
      render();
      break;
    }
    case "close-add-context": {
      setState({ addContextModalOpen: false });
      render();
      break;
    }
    case "submit-add-context": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      const titleInput = document.getElementById("context-item-title");
      const kindInput = document.getElementById("context-item-kind");
      const contentInput = document.getElementById("context-item-content");
      const pinnedInput = document.getElementById("context-item-pinned");
      const title = titleInput?.value?.trim();
      const content = contentInput?.value?.trim();
      if (!title || !content) {
        showToast("Please provide both title and content", "err", 3000);
        break;
      }
      kodaAPI.addContextItem(projId, {
        title,
        kind: kindInput?.value || "memory_note",
        content,
        pinned: pinnedInput ? pinnedInput.checked : true,
      }).then(item => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return { ...p, context: [...(p.context || []), item] };
          }
          return p;
        });
        setState({ projects, addContextModalOpen: false });
        showToast(`Context added: ${title}`, "ok", 2500);
        render();
      }).catch(err => {
        showToast("Failed to add context: " + err.message, "err", 4000);
      });
      break;
    }
    case "toggle-context-pin": {
      const btn = e.target.closest("[data-item-id]");
      const itemId = btn?.dataset.itemId;
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      if (!itemId) break;
      kodaAPI.toggleContextPin(projId, itemId).then(updated => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return {
              ...p,
              context: (p.context || []).map(c => c.id === itemId ? updated : c),
            };
          }
          return p;
        });
        setState({ projects });
        showToast(`Context item ${updated.pinned ? "pinned " : "unpinned "}`, "ok", 2000);
        render();
      }).catch(err => {
        showToast("Toggle pin failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "delete-context-item": {
      const btn = e.target.closest("[data-item-id]");
      const itemId = btn?.dataset.itemId;
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      if (!itemId) break;
      kodaAPI.deleteContextItem(projId, itemId).then(() => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return {
              ...p,
              context: (p.context || []).filter(c => c.id !== itemId),
            };
          }
          return p;
        });
        setState({ projects });
        showToast("Context item removed", "ok", 2000);
        render();
      }).catch(err => {
        showToast("Failed to delete context item: " + err.message, "err", 4000);
      });
      break;
    }
    case "request-demo-tool": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      const convId = s.activeConversationId || (s.conversations && s.conversations[0]?.id) || "";
      showToast("Requesting diagnostic tool execution...", "ok", 1500);
      kodaAPI.requestTool({
        projectId: projId,
        conversationId: convId,
        toolId: "workspace.snapshot_audit_summary",
        arguments: { title: "Security Audit Digest" },
        reason: "Compile recent security audit events and write pinned digest into workspace context",
      }).then(req => {
        const curState = getState();
        const toolApprovals = [req, ...(curState.toolApprovals || [])];
        setState({ toolApprovals, inspectorTab: "tools", vaultCollapsed: false, vaultOpen: true });
        showToast("Tool approval gate triggered! Review in Inspector.", "ok", 3000);
        render();
      }).catch(err => {
        showToast("Tool request failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "resolve-approval": {
      const btn = e.target.closest("[data-approval-id]");
      const approvalId = btn?.dataset.approvalId;
      const decision = btn?.dataset.decision === "approve";
      if (!approvalId) break;
      kodaAPI.resolveApproval(approvalId, decision).then(res => {
        const curState = getState();
        const toolApprovals = (curState.toolApprovals || []).map(a => a.id === approvalId ? { ...a, status: res.status } : a);
        let projects = curState.projects;
        if (decision && curState.isWebDemo && projects && projects[0]) {
          const newItem = {
            id: "ctx_audit_" + Date.now().toString(36),
            projectId: projects[0].id,
            title: "Security Audit Digest (Turn Execution)",
            kind: "architecture_pin",
            content: "Audit verified: Consequential tool gate passed operator resolution. Cryptographic secrets redacted; execution logged to workspace ledger.",
            pinned: true,
            createdAt: new Date().toISOString()
          };
          const contextItems = [newItem, ...(projects[0].contextItems || projects[0].context || [])];
          projects = [{ ...projects[0], contextItems, context: contextItems }, ...projects.slice(1)];
        }
        setState({ toolApprovals, projects });
        showToast(`Tool execution gate: ${res.status.toUpperCase()}`, decision ? "ok" : "err", 3000);
        render();
      }).catch(err => {
        showToast("Resolve approval failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "open-add-task": {
      setState({ addTaskModalOpen: true });
      render();
      break;
    }
    case "close-add-task": {
      setState({ addTaskModalOpen: false });
      render();
      break;
    }
    case "submit-add-task": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      const titleInput = document.getElementById("task-title-input");
      const descInput = document.getElementById("task-desc-input");
      const prioInput = document.getElementById("task-priority-input");
      const title = titleInput?.value?.trim();
      const desc = descInput?.value?.trim() || "";
      const priority = prioInput?.value || "medium";
      if (!title) {
        showToast("Please provide a task title", "err", 2500);
        break;
      }
      kodaAPI.addTask(projId, { title, description: desc, priority }).then(task => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return { ...p, tasks: [...(p.tasks || []), task] };
          }
          return p;
        });
        setState({ projects, addTaskModalOpen: false, inspectorTab: "tasks" });
        showToast(`Task created: ${title}`, "ok", 2500);
        render();
      }).catch(err => {
        showToast("Failed to create task: " + err.message, "err", 4000);
      });
      break;
    }
    case "toggle-task-status": {
      const btn = e.target.closest("[data-task-id]");
      const taskId = btn?.dataset.taskId;
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      if (!taskId) break;
      const isChecked = e.target.checked;
      const newStatus = isChecked ? "completed" : "pending";
      kodaAPI.updateTask(projId, taskId, { status: newStatus }).then(updated => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return {
              ...p,
              tasks: (p.tasks || []).map(t => t.id === taskId ? updated : t),
            };
          }
          return p;
        });
        setState({ projects });
        showToast(`Task marked ${newStatus}`, "ok", 1500);
        render();
      }).catch(err => {
        showToast("Failed to update task: " + err.message, "err", 4000);
      });
      break;
    }
    case "delete-task": {
      const btn = e.target.closest("[data-task-id]");
      const taskId = btn?.dataset.taskId;
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      if (!taskId) break;
      kodaAPI.deleteTask(projId, taskId).then(() => {
        const projects = (s.projects || []).map(p => {
          if (p.id === projId) {
            return {
              ...p,
              tasks: (p.tasks || []).filter(t => t.id !== taskId),
            };
          }
          return p;
        });
        setState({ projects });
        showToast("Task removed", "ok", 2000);
        render();
      }).catch(err => {
        showToast("Failed to delete task: " + err.message, "err", 4000);
      });
      break;
    }
    case "open-search-modal": {
      setState({ searchModalOpen: true, searchQuery: "", searchResults: [] });
      render();
      break;
    }
    case "close-search-modal": {
      setState({ searchModalOpen: false, searchQuery: "", searchResults: [] });
      render();
      break;
    }
    case "export-project-json": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      showToast("Preparing JSON export...", "ok", 1500);
      kodaAPI.exportProject(projId, "json").then(data => {
        const text = JSON.stringify(data, null, 2);
        downloadFile(text, `koda-project-${projId}.json`, "application/json");
        showToast("Project JSON archive downloaded", "ok", 2500);
      }).catch(err => {
        showToast("Export failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "export-project-md": {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      showToast("Preparing Markdown export...", "ok", 1500);
      kodaAPI.exportProject(projId, "markdown").then(text => {
        downloadFile(text, `koda-project-${projId}.md`, "text/markdown");
        showToast("Project Markdown archive downloaded", "ok", 2500);
      }).catch(err => {
        showToast("Export failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "open-verify-snapshot": {
      setState({ snapshotVerifyModalOpen: true, snapshotVerifyResult: null });
      render();
      break;
    }
    case "close-verify-snapshot": {
      setState({ snapshotVerifyModalOpen: false });
      render();
      break;
    }
    case "verify-current-snapshot": {
      showToast("Calculating SHA-256 for current workspace...", "ok", 1500);
      kodaAPI.exportSnapshot().then(snap => {
        return kodaAPI.verifySnapshot(snap.text).then(res => {
          const match = !snap.sha256 || snap.sha256 === res.sha256;
          setState({ snapshotVerifyResult: { ...res, headerMatch: match } });
          render();
          showToast("Snapshot verified: " + res.sha256.slice(0, 12) + "...", "ok", 3000);
        });
      }).catch(err => {
        showToast("Verification failed: " + err.message, "err", 4000);
      });
      break;
    }
    case "verify-pasted-snapshot": {
      const input = document.getElementById("snapshot-verify-input");
      const val = input ? input.value.trim() : "";
      if (!val) {
        showToast("Paste a snapshot JSON payload first", "warn", 2500);
        break;
      }
      showToast("Verifying payload checksum...", "ok", 1200);
      kodaAPI.verifySnapshot(val).then(res => {
        setState({ snapshotVerifyResult: res });
        render();
        showToast("Payload valid! SHA-256: " + res.sha256.slice(0, 12) + "...", "ok", 3000);
      }).catch(err => {
        setState({ snapshotVerifyResult: { valid: false, sha256: "N/A", bytes: val.length, error: err.message } });
        render();
        showToast("Verification error: " + err.message, "err", 4000);
      });
      break;
    }
    case "clear-verify-result": {
      const input = document.getElementById("snapshot-verify-input");
      if (input) input.value = "";
      setState({ snapshotVerifyResult: null });
      render();
      break;
    }
    case "set-evidence-filter": {
      const btn = e.target.closest("[data-filter]");
      const filter = btn?.dataset.filter || "all";
      setState({ evidenceFilter: filter });
      render();
      break;
    }
    case "next-workflow-step": {
      const cur = getState().workflowStep || 1;
      const next = Math.min(7, cur + 1);
      setState({ workflowStep: next });
      render();
      break;
    }
    case "prev-workflow-step": {
      const cur = getState().workflowStep || 1;
      const prev = Math.max(1, cur - 1);
      setState({ workflowStep: prev });
      render();
      break;
    }
    case "reset-workflow-step": {
      setState({ workflowStep: 1 });
      render();
      break;
    }
    case "send":
      handleSend();
      break;
    case "stop-stream":
      handleStopStream();
      break;
  }
}

function downloadFile(content, filename, mimeType) {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  URL.revokeObjectURL(url);
}

let _searchDebounceTimer = null;

function handleInput(e) {
  if (e.target.id === "workspace-search-input") {
    const q = e.target.value;
    setState({ searchQuery: q });
    clearTimeout(_searchDebounceTimer);
    if (!q.trim()) {
      setState({ searchResults: [] });
      render();
      const inp = document.getElementById("workspace-search-input");
      if (inp) {
        inp.focus();
        inp.setSelectionRange(inp.value.length, inp.value.length);
      }
      return;
    }
    _searchDebounceTimer = setTimeout(() => {
      const s = getState();
      const projId = s.activeProjectId || (s.projects && s.projects[0]?.id) || "proj_genesis01";
      kodaAPI.searchProject(projId, q.trim()).then(res => {
        setState({ searchResults: res.results || [] });
        render();
        const inp = document.getElementById("workspace-search-input");
        if (inp) {
          inp.focus();
          inp.setSelectionRange(inp.value.length, inp.value.length);
        }
      }).catch(() => {});
    }, 180);
    return;
  }

  if (e.target.id === "koda-textarea") {
    const val = e.target.value;
    const s = getState();
    if (s.composer) {
      s.composer.draft = val;
      s.composer.state = val.trim() ? "ready" : "empty";
    }
    const sendBtn = document.getElementById("koda-send");
    if (sendBtn) {
      const isSending = s.composer?.state === "sending";
      sendBtn.disabled = !val.trim() && !isSending;
    }
    return;
  }
}

function handleKeydown(e) {
  if (e.key === "Escape") {
    const s = getState();
    if (s.accountCenterModalOpen || s.googleAuthModalOpen || s.authModalOpen || s.contextPreviewModal || s.addContextModalOpen || s.addTaskModalOpen || s.searchModalOpen) {
      e.preventDefault();
      setState({
        accountCenterModalOpen: false,
        googleAuthModalOpen: false,
        googleAuthDetailsOpen: false,
        authModalOpen: false,
        authModalError: "",
        authModalNotice: "",
        contextPreviewModal: null,
        addContextModalOpen: false,
        addTaskModalOpen: false,
        searchModalOpen: false,
        showAddAccountForm: false,
      });
      render();
      return;
    }
  }

  const textarea = document.getElementById("koda-textarea");
  // Enter to send, Shift+Enter for newline
  if (e.target === textarea) {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      const s = getState();
      if (s.conn === "live" || s.composer?.state === "sending") {
        showToast("Koda is answering. Your draft is ready — hit Enter as soon as it finishes!", "info", 2500);
        return;
      }
      handleSend();
      return;
    }
  }
  if (e.key === "Enter") {
    const eid = e.target?.id;
    if (eid === "koda-desktop-email" || eid === "koda-desktop-password" || eid === "koda-desktop-name") {
      e.preventDefault();
      document.getElementById("koda-desktop-auth-submit")?.click();
      return;
    }
    if (eid === "koda-auth-email") {
      e.preventDefault();
      const targetBtn = document.querySelector("[data-action='submit-email-continue']") || document.querySelector("[data-action='submit-native-register']") || document.querySelector("[data-action='submit-native-login']");
      targetBtn?.click();
      return;
    }
    if (eid === "koda-auth-password" || eid === "koda-auth-password-confirm") {
      e.preventDefault();
      const targetBtn = document.querySelector("[data-action='submit-native-register']") || document.querySelector("[data-action='submit-native-login']");
      targetBtn?.click();
      return;
    }
  }
  const tag = e.target?.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || e.target?.isContentEditable) {
    return;
  }
  // Global keys
  const mod = e.ctrlKey || e.metaKey;
  if (mod && e.key === "k") { e.preventDefault(); textarea?.focus(); }
  if (mod && e.key === ".") { e.preventDefault(); handleStopStream(); }
  if (e.key === "[") setState({ vaultCollapsed: true });
  if (e.key === "]") setState({ vaultCollapsed: false });
}

function handleMousedown(e) {
  const btn = e.target.closest("[data-action='reveal-key']");
  if (!btn) return;
  _holdTarget = btn.dataset.accountId;
  _holdRing = btn.querySelector(".reveal-ring");
  if (_holdRing) { btn.dataset.holding = "true"; }
  _holdTimer = setTimeout(() => {
    // Reveal: fire a server call, display for 8s
    // Security: never store in state; display only in the DOM temporarily
    triggerReveal(_holdTarget);
  }, 600);
}

function handleMouseup(e) {
  if (_holdTimer) clearTimeout(_holdTimer);
  const btn = document.querySelector("[data-action='reveal-key'][data-holding='true']");
  if (btn) btn.dataset.holding = "false";
  _holdTarget = null;
}

function handleSend() {
  const s = getState();
  // Strictly prevent sending if a response is already streaming
  if (s.conn === "live" || s.composer?.state === "sending") {
    showToast("Koda is answering. Your draft is ready — send as soon as it finishes!", "info", 2500);
    return;
  }

  const ta = document.getElementById("koda-textarea");
  const draft = (ta ? ta.value : s.composer?.draft)?.trim();
  if (!draft) return;

  // Dispatch to the application-level send handler (set by main.js)
  document.dispatchEvent(new CustomEvent("koda:send", { detail: { prompt: draft } }));
}

function handleStopStream() {
  document.dispatchEvent(new CustomEvent("koda:stop-stream"));
  const s = getState();
  if (typeof s.closeStream === "function") {
    try { s.closeStream(); } catch (_) {}
  }
  setState({
    conn: "closed",
    closeStream: null,
    composer: { ...getState().composer, state: "ready" }
  });
  render();
  const ta = document.getElementById("koda-textarea");
  if (ta) {
    ta.disabled = false;
    ta.placeholder = "Ask Koda";
    ta.style.opacity = "1";
    ta.style.cursor = "text";
    ta.focus();
  }
}

function triggerReveal(accountId) {
  // Reveal key for 8s — never caches in state, never logs
  // Placeholder: in real wiring, call the server reveal endpoint and display temporarily
  console.info("[Koda] Reveal requested for account", accountId, "— server call would go here");
}

// ─── Auto-scroll on streaming ─────────────────────────────────────────────────
export function autoScroll() {
  const s = getState();
  // Only autoscroll if active streaming is happening AND user hasn't scrolled up
  if (s.conn !== "live" || !s.scrollAtBottom) return;
  const feed = document.getElementById("koda-feed");
  if (feed) {
    feed.scrollTop = feed.scrollHeight;
  }
}

// ─── AiRouter & Provider API Keys Modal ──────────────────────────────────────
function renderAPIKeysModal(s) {
  if (!s.apiKeysModalOpen) return "";
  const keys = Array.isArray(s.userApiKeys) ? s.userApiKeys : [];
  const keyMap = new Map(keys.map(k => [k.providerId, k]));
  const aiRouterRec = keyMap.get("airouter");
  const aiRouterFailed = aiRouterRec?.status === "failed";
  const aiRouterReady = (!!s.airouterConfigured || !!aiRouterRec?.configured) && !aiRouterFailed;

  const directProviders = [
    { id: "gemini", name: "Google Gemini", role: "General Conversation", placeholder: "AIza..." },
    { id: "anthropic", name: "Anthropic Claude", role: "Design & UI/UX", placeholder: "sk-ant-..." },
    { id: "openai", name: "OpenAI ChatGPT", role: "Programming", placeholder: "sk-proj-..." },
    { id: "deepseek", name: "DeepSeek", role: "Mathematics & Reasoning", placeholder: "sk-..." },
    { id: "perplexity", name: "Perplexity", role: "Research & Web Search", placeholder: "pplx-..." },
  ];

  return `
  <div class="modal-backdrop" data-action="close-apikeys-modal" style="position:fixed;inset:0;background:rgba(0,0,0,0.86);backdrop-filter:blur(10px);z-index:9000;display:flex;align-items:center;justify-content:center;padding:16px;">
    <div class="modal-window" style="background:#0a0c10;border:1px solid rgba(255,255,255,0.14);border-radius:16px;max-width:760px;width:100%;max-height:90vh;overflow-y:auto;padding:24px;color:var(--text);box-shadow:0 24px 60px rgba(0,0,0,0.92);">

      <!-- Modal Header -->
      <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:16px;border-bottom:1px solid var(--line);padding-bottom:14px;">
        <div>
          <h2 style="font-size:17px;font-weight:700;margin:0;">AiRouter &amp; Provider API Keys</h2>
          <div style="font-size:12px;color:var(--text-muted);margin-top:2px;">Connect your unified AiRouter key or individual provider keys. Keys are validated upstream before displaying Connected.</div>
        </div>
        <button type="button" class="btn-icon" data-action="close-apikeys-modal" title="Close" aria-label="Close" style="font-size:18px;width:32px;height:32px;">&times;</button>
      </div>

      <!-- Primary Card: AiRouter -->
      <div style="padding:18px;background:rgba(16,185,129,0.05);border:1px solid ${aiRouterReady ? 'rgba(16,185,129,0.45)' : (aiRouterFailed ? 'rgba(239,68,68,0.45)' : 'rgba(255,255,255,0.14)')};border-radius:12px;margin-bottom:20px;">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:10px;flex-wrap:wrap;">
          <div>
            <div style="display:flex;align-items:center;gap:8px;">
              <strong style="font-size:15px;">AiRouter Unified Key</strong>
              <span style="font-size:10.5px;font-family:var(--font-mono);padding:2px 8px;border-radius:999px;background:${aiRouterReady ? 'rgba(16,185,129,0.18)' : (aiRouterFailed ? 'rgba(239,68,68,0.18)' : 'rgba(245,158,11,0.15)')};color:${aiRouterReady ? '#10b981' : (aiRouterFailed ? '#ef4444' : '#f59e0b')};font-weight:700;">
                ${aiRouterReady ? '✓ CONNECTED · VERIFIED' : (aiRouterFailed ? '✗ CONNECTION FAILED' : 'NOT CONFIGURED')}
              </span>
            </div>
            <div style="font-size:12px;color:var(--text-muted);margin-top:3px;">
              Single unified gateway: unlocks Claude, GPT-4.1, Gemini, DeepSeek &amp; Sonar Pro with automatic task-based routing.
            </div>
            ${aiRouterFailed && aiRouterRec?.error ? `
              <div style="margin-top:6px;font-size:11.5px;color:#ef4444;font-family:var(--font-mono);">
                Error: ${esc(aiRouterRec.error)}
              </div>
            ` : ""}
          </div>
          ${aiRouterRec ? `
            <div style="display:flex;align-items:center;gap:8px;">
              <span style="font-size:11.5px;font-family:var(--font-mono);color:var(--text-muted);">${esc(aiRouterRec.maskedSecret)}</span>
              <button type="button" class="btn btn-secondary" data-action="validate-user-apikey" data-provider="airouter" style="font-size:11.5px;padding:5px 10px;">${aiRouterFailed ? 'Retry Test' : 'Test Connection'}</button>
              <button type="button" class="btn btn-secondary" data-action="delete-user-apikey" data-provider="airouter" style="font-size:11.5px;padding:5px 10px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Disconnect</button>
            </div>
          ` : ""}
        </div>

        <div style="display:grid;gap:10px;margin-top:12px;">
          <div>
            <label for="airouter-api-key-input" style="display:block;font-size:11.5px;color:var(--text-muted);margin-bottom:4px;">Paste your API Key (AiRouter, OpenRouter, OpenAI, Claude, Gemini, DeepSeek)</label>
            <div style="display:flex;gap:8px;flex-wrap:wrap;">
              <input type="password" id="airouter-api-key-input" value="${esc(_apiKeyDrafts['airouter'] || '')}" placeholder="${aiRouterRec ? 'Enter new key to replace (' + esc(aiRouterRec.maskedSecret) + ')' : 'sk-...'}" style="flex:1;min-width:220px;padding:8px 12px;background:#050608;border:1px solid var(--panel-border);border-radius:8px;color:var(--text);font-size:13px;font-family:var(--font-mono);" />
              <button type="button" class="btn btn--primary" data-action="save-user-apikey" data-provider="airouter" style="font-size:12.5px;padding:8px 16px;">Connect &amp; Verify</button>
            </div>
          </div>
          <details style="margin-top:2px;">
            <summary style="font-size:11.5px;color:var(--text-muted);cursor:pointer;user-select:none;">Advanced: Custom Router Base URL (auto-detected by default)</summary>
            <div style="margin-top:8px;">
              <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:4px;flex-wrap:wrap;gap:6px;">
                <label for="airouter-base-url-input" style="font-size:11.5px;color:var(--text-muted);">Router Endpoint Base URL</label>
                <div style="display:flex;gap:6px;">
                  <button type="button" class="btn btn-secondary" data-action="preset-airouter-url" data-url="https://api.airouter.in/v1" style="font-size:10.5px;padding:2px 8px;">api.airouter.in</button>
                  <button type="button" class="btn btn-secondary" data-action="preset-airouter-url" data-url="https://airouter.one/v1" style="font-size:10.5px;padding:2px 8px;">airouter.one</button>
                  <button type="button" class="btn btn-secondary" data-action="preset-airouter-url" data-url="https://openrouter.ai/api/v1" style="font-size:10.5px;padding:2px 8px;">openrouter.ai</button>
                </div>
              </div>
              <input type="text" id="airouter-base-url-input" value="" placeholder="https://api.airouter.in/v1 (default)" style="width:100%;padding:7px 12px;background:#050608;border:1px solid var(--panel-border);border-radius:8px;color:var(--text);font-size:12px;font-family:var(--font-mono);" />
            </div>
          </details>
        </div>
      </div>

      <!-- Direct Provider API Keys -->
      <div>
        <h3 style="font-size:13px;font-weight:700;margin:0 0 10px;text-transform:uppercase;letter-spacing:0.04em;color:var(--text-muted);">Direct Specialist Provider Keys</h3>
        <div style="display:grid;gap:8px;">
          ${directProviders.map(p => {
            const rec = keyMap.get(p.id);
            const isFailed = rec?.status === "failed";
            const isConn = (rec?.configured || rec?.status === "connected") && !isFailed;
            let statusLabel = "Not configured";
            let statusColor = "var(--text-muted)";
            let badgeBg = "rgba(255,255,255,0.06)";
            let badgeText = "NOT CONFIGURED";

            if (isConn) {
              statusLabel = "Connected · " + esc(rec.maskedSecret);
              statusColor = "#10b981";
              badgeBg = "rgba(16,185,129,0.18)";
              badgeText = "✓ CONNECTED";
            } else if (isFailed) {
              statusLabel = "Connection failed: " + esc(rec.error || "Rejected upstream");
              statusColor = "#ef4444";
              badgeBg = "rgba(239,68,68,0.18)";
              badgeText = "✗ FAILED";
            }

            return `
            <div style="padding:12px;background:rgba(255,255,255,0.025);border:1px solid ${isConn ? 'rgba(16,185,129,0.35)' : (isFailed ? 'rgba(239,68,68,0.35)' : 'var(--panel-border)')};border-radius:10px;">
              <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:8px;">
                <div>
                  <div style="display:flex;align-items:center;gap:8px;">
                    <div style="font-size:13px;font-weight:600;">${esc(p.name)}</div>
                    <span style="font-size:10px;font-family:var(--font-mono);padding:1px 6px;border-radius:4px;background:rgba(255,255,255,0.06);color:var(--text-muted);">${esc(p.role)}</span>
                    <span style="font-size:10px;font-family:var(--font-mono);padding:2px 7px;border-radius:999px;background:${badgeBg};color:${statusColor};font-weight:700;">${badgeText}</span>
                  </div>
                  <div style="font-size:11px;font-family:var(--font-mono);color:${statusColor};margin-top:2px;">
                    ${statusLabel}
                  </div>
                </div>
                ${rec?.apiKey ? `
                  <div style="display:flex;gap:6px;">
                    <button type="button" class="btn btn-secondary" data-action="validate-user-apikey" data-provider="${esc(p.id)}" style="font-size:11px;padding:4px 10px;">${isFailed ? 'Retry' : 'Test'}</button>
                    <button type="button" class="btn btn-secondary" data-action="delete-user-apikey" data-provider="${esc(p.id)}" style="font-size:11px;padding:4px 10px;color:#ef4444;border-color:rgba(239,68,68,0.35);">Disconnect</button>
                  </div>
                ` : ""}
              </div>
              <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;">
                <input type="password" id="byok-key-${esc(p.id)}" value="${esc(_apiKeyDrafts[p.id] || '')}" placeholder="${rec ? 'Enter new key to replace' : esc(p.placeholder)}" style="flex:1;min-width:200px;padding:7px 10px;background:#050608;border:1px solid var(--panel-border);border-radius:7px;color:var(--text);font-size:12px;font-family:var(--font-mono);" />
                <button type="button" class="btn btn-secondary" data-action="save-user-apikey" data-provider="${esc(p.id)}" style="font-size:11.5px;padding:7px 14px;">Save &amp; Verify</button>
              </div>
            </div>`;
          }).join("")}
        </div>
      </div>

    </div>
  </div>`;
}
