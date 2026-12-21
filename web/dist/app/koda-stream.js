// koda-stream.js — SSE event adapter for Koda
// Maps backend events → spec §6.1 event catalog
// Uses fetch + ReadableStream (POST) since backend debate endpoint is POST.
// Exposes openKodaStream() per spec §6.2.

import { resolveURL } from "./api.js";

let _sessionToken = "";
export function setStreamToken(tok) { _sessionToken = tok || ""; }

// ─── SSE frame parser ─────────────────────────────────────────────────────────
function parseSseFrames(buffer) {
  const frames = buffer.split("\n\n");
  const remaining = frames.pop() ?? "";
  const events = [];
  for (const frame of frames) {
    if (!frame.trim()) continue;
    let id = null, eventName = "message", data = "";
    for (const line of frame.split("\n")) {
      if (line.startsWith("id:")) { id = line.slice(3).trim(); }
      else if (line.startsWith("event:")) { eventName = line.slice(6).trim(); }
      else if (line.startsWith("data:")) { data += line.slice(5).trim(); }
    }
    if (data) events.push({ id, type: eventName, data });
  }
  return { events, remaining };
}

// ─── Event name mapper ────────────────────────────────────────────────────────
// Backend events → spec events
const EVENT_MAP = {
  debate_started:         "debate.open",
  contribution_received:  "turn.end",      // synthetic; split to turn.start + turn.delta + turn.end
  critique_completed:     "consensus.update",
  consensus_synthesized:  "consensus.final",
  plan_event:             "turn.delta",
  meta:                   "route.decision",
  delta:                  "turn.delta",
  done:                   "done",
  error:                  "error",
  ping:                   "ping",
  // Already-spec events pass through
  "route.start":          "route.start",
  "route.signals":        "route.signals",
  "route.decision":       "route.decision",
  "route.fallback":       "route.fallback",
  "route.error":          "route.error",
  "vault.status":         "vault.status",
  "vault.rotate":         "vault.rotate",
  "debate.open":          "debate.open",
  "round.start":          "round.start",
  "turn.start":           "turn.start",
  "turn.delta":           "turn.delta",
  "turn.metrics":         "turn.metrics",
  "turn.end":             "turn.end",
  "turn.error":           "turn.error",
  "consensus.update":     "consensus.update",
  "consensus.final":      "consensus.final",
};

// ─── Delta batcher (requestAnimationFrame, per §6.3) ─────────────────────────
const _deltaBuf = new Map(); // participantId → { seq: number[], text: string[], flush: () => void }
let _rafPending = false;

function flushDeltas(dispatch) {
  _rafPending = false;
  for (const [pid, buf] of _deltaBuf) {
    if (buf.pending.length === 0) continue;
    const sorted = buf.pending.sort((a, b) => a.seq - b.seq);
    for (const item of sorted) {
      if (item.seq <= buf.lastSeq) continue; // drop duplicate
      buf.lastSeq = item.seq;
      dispatch({ type: "turn.delta", participant_id: pid, round: item.round, seq: item.seq, text: item.text });
    }
    buf.pending = [];
  }
}

function bufferDelta(dispatch, participantId, round, seq, text) {
  if (!_deltaBuf.has(participantId)) {
    _deltaBuf.set(participantId, { pending: [], lastSeq: -1 });
  }
  _deltaBuf.get(participantId).pending.push({ seq, round, text });
  if (!_rafPending) {
    _rafPending = true;
    requestAnimationFrame(() => flushDeltas(dispatch));
  }
}

// ─── Synthetic events for contribution_received ───────────────────────────────
let _syntheticSeq = 0;

function emitContribution(payload, dispatch) {
  // contribution_received → turn.start + turn.delta + turn.end
  const pid = payload.modelId || payload.participant_id || "unknown";
  const round = payload.round ?? 0;
  dispatch({
    type: "turn.start",
    debate_id: payload.debate_id,
    round,
    participant_id: pid,
  });
  if (payload.text || payload.content || payload.response) {
    const text = payload.text || payload.content || payload.response || "";
    bufferDelta(dispatch, pid, round, ++_syntheticSeq, text);
    // force flush immediately (not actually an animation-critical stream)
    requestAnimationFrame(() => flushDeltas(dispatch));
  }
  dispatch({
    type: "turn.end",
    debate_id: payload.debate_id,
    round,
    participant_id: pid,
    final_tokens: payload.tokens || payload.tokenCount || 0,
  });
}

function emitCritiqueUpdate(payload, dispatch) {
  // critique_completed → consensus.update with stances
  const stances = (payload.critiques || []).map(c => ({
    participant_id: c.modelId || c.participantId || "?",
    stance: "agree",
  }));
  dispatch({
    type: "consensus.update",
    debate_id: payload.debate_id,
    stances,
    draft: payload.summary || null,
  });
}

function emitConsensus(payload, dispatch) {
  // consensus_synthesized → consensus.final
  const report = payload.report || payload;
  const participants = report.participants || report.contributions || [];
  const dissents = (report.divergentPoints || []).map((d, i) => ({
    participant_id: participants[i]?.modelId || `model-${i}`,
    reason: d,
  }));
  dispatch({
    type: "consensus.final",
    debate_id: report.debateId || payload.debate_id || "d0",
    answer: report.synthesizedDeliverable || report.answer || "",
    agree_count: Math.round((report.consensusConfidence || 100) / 100 * Math.max(1, participants.length)),
    total: participants.length || 1,
    dissents,
  });
}

// ─── Main openKodaStream ──────────────────────────────────────────────────────
/**
 * Opens a Koda SSE session backed by POST /api/v1/debate/stream.
 * Falls back gracefully to GET EventSource if ever a GET endpoint exists.
 *
 * @param {string} sessionId - debate/conversation session id
 * @param {(e: KodaEvent) => void} dispatch - receives spec-named events
 * @param {object} [opts]
 * @param {string} [opts.endpoint] - override default endpoint
 * @param {object} [opts.payload] - POST body override
 * @returns {() => void} close function
 */
export function openKodaStream(sessionId, dispatch, opts = {}) {
  const endpoint = opts.endpoint || "/api/v1/debate/stream";
  const payload   = opts.payload || { sessionId };

  let closed = false;
  let retryCount = 0;
  let lastBeat = Date.now();
  let watchdog = -1;
  let abortCtrl = null;

  // Connection state helper
  let _connState = "live";
  function setConn(state) {
    if (_connState === state) return;
    _connState = state;
    dispatch({ type: "__conn", state }); // internal meta event consumed by shell
  }

  async function connect() {
    if (closed) return;
    abortCtrl = new AbortController();
    const signal = abortCtrl.signal;

    let resp;
    try {
      resp = await fetch(resolveURL(endpoint), {
        method: "POST",
        credentials: "include",
        headers: {
          "Content-Type": "application/json",
          "Accept": "text/event-stream",
          ...(_sessionToken ? { "X-Koda-Session-Token": _sessionToken } : {}),
        },
        body: JSON.stringify(payload),
        signal,
      });
    } catch (e) {
      if (closed) return;
      setConn("reconnecting");
      const delay = Math.min(1000 * Math.pow(2, retryCount++), 15000);
      setTimeout(connect, delay);
      return;
    }

    if (!resp.ok || !resp.body) {
      if (closed) return;
      if (resp.status === 428 || resp.status === 401 || resp.status === 403) {
        let errData = {};
        try { errData = await resp.json(); } catch {}
        dispatch({
          type: "error",
          code: errData.code || `HTTP_${resp.status}`,
          message: errData.error || `Stream request rejected (HTTP ${resp.status})`,
        });
        setConn("closed");
        return;
      }
      setConn("reconnecting");
      const delay = Math.min(1000 * Math.pow(2, retryCount++), 15000);
      setTimeout(connect, delay);
      return;
    }

    retryCount = 0;
    setConn("live");

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    try {
      while (true) {
        const { value, done } = await reader.read();
        if (done || closed) break;
        buffer += decoder.decode(value, { stream: true });
        const { events, remaining } = parseSseFrames(buffer);
        buffer = remaining;
        for (const ev of events) {
          lastBeat = Date.now();
          processEvent(ev, dispatch);
          if (ev.type === "done") { close(); return; }
        }
      }
    } catch (e) {
      if (closed) return;
      setConn("reconnecting");
      const delay = Math.min(1000 * Math.pow(2, retryCount++), 15000);
      setTimeout(connect, delay);
    }
  }

  function processEvent(ev, dispatch) {
    let payload;
    try { payload = JSON.parse(ev.data); } catch { return; }

    const raw = ev.type;
    const specType = EVENT_MAP[raw] || raw;

    switch (raw) {
      case "contribution_received":
      case "model_response":
        emitContribution(payload.contribution || payload, dispatch);
        return;
      case "critique_completed":
      case "critique":
        emitCritiqueUpdate(payload.critique || payload, dispatch);
        return;
      case "consensus_synthesized":
      case "report":
        emitConsensus(payload.report || payload, dispatch);
        return;
      case "debate_started":
      case "stage": {
        // Map to debate.open + route.decision signals
        const targets = payload.targets || payload.participants || [];
        dispatch({
          type: "debate.open",
          debate_id: payload.debateId || payload.debate_id || "d0",
          participants: targets.map((t, i) => ({
            id: t.accountId || t.id || `p${i}`,
            model: t.modelId || t.model || "?",
            account_id: t.accountId || t.id || `p${i}`,
          })),
          rounds: payload.rounds || 2,
        });
        if (!payload.prompted) {
          dispatch({ type: "route.start", id: payload.debateId || "r0", prompt_hash: "" });
        }
        return;
      }
      case "meta": {
        // conversation stream meta → route.decision
        dispatch({
          type: "route.decision",
          id: payload.conversationId || "r0",
          model: payload.modelId || "",
          account_id: payload.accountId || "",
          est_ms: payload.estimatedLatencyMs || 0,
          est_cost: payload.estimatedCost || 0,
          reason: payload.reason || "",
        });
        return;
      }
      case "delta": {
        // conversation stream delta → batched turn.delta
        bufferDelta(
          dispatch,
          payload.conversationId || "main",
          0,
          ++_syntheticSeq,
          payload.text || ""
        );
        return;
      }
      case "plan_event": {
        if (payload.type === "delta" || payload.delta) {
          bufferDelta(dispatch, "plan", 0, ++_syntheticSeq, payload.text || payload.delta || "");
        }
        return;
      }
      default:
        // Pass through already-named spec events
        dispatch({ type: specType, ...payload });
    }
  }

  function close() {
    if (closed) return;
    closed = true;
    clearInterval(watchdog);
    abortCtrl?.abort();
    setConn("closed");
  }

  // Liveness watchdog: if no beat in 25s, reconnect (§6.2)
  watchdog = window.setInterval(() => {
    if (Date.now() - lastBeat > 25000 && !closed) {
      abortCtrl?.abort();
      connect();
    }
  }, 5000);

  connect();
  return close;
}

// ─── Mock stream (§8 Gate 5) ──────────────────────────────────────────────────
/**
 * Plays a scripted sequence of KodaEvents with simulated delays.
 * Used by /dev/states and the mock stream harness.
 */
export function openMockStream(dispatch, opts = {}) {
  const PARTICIPANTS = [
    { id: "p1", model: "claude-sonnet", account_id: "acct-a" },
    { id: "p2", model: "gpt-4o",        account_id: "acct-b" },
    { id: "p3", model: "gemini-2.5-pro",account_id: "acct-c" },
  ];
  const DEBATE_ID = "mock-debate-1";

  const script = [
    // Route
    { delay: 0,    ev: { type: "route.start", id: "r1", prompt_hash: "abc123" } },
    { delay: 200,  ev: { type: "route.signals", id: "r1", signals: ["code", "long-context", "low-latency"] } },
    { delay: 500,  ev: { type: "route.decision", id: "r1", model: "claude-sonnet", account_id: "acct-a", est_ms: 2100, est_cost: 0.014, reason: "Best context for code + fast account" } },
    // Vault
    { delay: 600,  ev: { type: "vault.status", account_id: "acct-a", state: "active", quota_used: 7600, quota_total: 10000, resets_at: "14:20 UTC" } },
    { delay: 620,  ev: { type: "vault.status", account_id: "acct-b", state: "cooling", quota_used: 10000, quota_total: 10000, resets_at: "14:00 UTC", cooldown_s: 42 } },
    { delay: 640,  ev: { type: "vault.status", account_id: "acct-c", state: "exhausted", quota_used: 10000, quota_total: 10000, resets_at: "00:00 UTC" } },
    // Debate open
    { delay: 800,  ev: { type: "debate.open", debate_id: DEBATE_ID, participants: PARTICIPANTS, rounds: 2 } },
    // Round 1
    { delay: 900,  ev: { type: "round.start", debate_id: DEBATE_ID, round: 1, kind: "initial" } },
    { delay: 950,  ev: { type: "turn.start", debate_id: DEBATE_ID, round: 1, participant_id: "p1" } },
    { delay: 980,  ev: { type: "turn.delta", participant_id: "p1", round: 1, seq: 0, text: "The primary concern with this architecture is " } },
    { delay: 1100, ev: { type: "turn.delta", participant_id: "p1", round: 1, seq: 1, text: "the lack of a clear separation between the routing layer and the execution layer. " } },
    { delay: 1300, ev: { type: "turn.delta", participant_id: "p1", round: 1, seq: 2, text: "I recommend introducing an explicit middleware contract." } },
    { delay: 1500, ev: { type: "turn.metrics", participant_id: "p1", round: 1, tokens: 412, elapsed_ms: 1800 } },
    { delay: 1600, ev: { type: "turn.end", participant_id: "p1", round: 1, final_tokens: 412 } },
    { delay: 1700, ev: { type: "turn.start", debate_id: DEBATE_ID, round: 1, participant_id: "p2" } },
    { delay: 1750, ev: { type: "turn.delta", participant_id: "p2", round: 1, seq: 0, text: "Disagree. The routing and execution are intentionally co-located for latency reasons. " } },
    { delay: 1950, ev: { type: "turn.delta", participant_id: "p2", round: 1, seq: 1, text: "The real problem is the absence of circuit-breaker semantics on the account pool." } },
    { delay: 2200, ev: { type: "turn.metrics", participant_id: "p2", round: 1, tokens: 318, elapsed_ms: 1600 } },
    { delay: 2300, ev: { type: "turn.end", participant_id: "p2", round: 1, final_tokens: 318 } },
    // Simulate fallback mid-stream
    { delay: 2400, ev: { type: "route.fallback", id: "r1", from_account: "acct-b", to_account: "acct-c", cause: "rate_limited" } },
    { delay: 2450, ev: { type: "vault.rotate", from: "acct-b", to: "acct-c", cause: "rate_limited" } },
    // p3 turn (interrupted then resumed)
    { delay: 2500, ev: { type: "turn.start", debate_id: DEBATE_ID, round: 1, participant_id: "p3" } },
    { delay: 2550, ev: { type: "turn.delta", participant_id: "p3", round: 1, seq: 0, text: "Both perspectives miss the core issue: " } },
    { delay: 2700, ev: { type: "turn.delta", participant_id: "p3", round: 1, seq: 1, text: "the system has no cost-accounting at the call site, making intelligent routing impossible." } },
    { delay: 2900, ev: { type: "turn.metrics", participant_id: "p3", round: 1, tokens: 287, elapsed_ms: 1400 } },
    { delay: 3000, ev: { type: "turn.end", participant_id: "p3", round: 1, final_tokens: 287 } },
    // Round 2
    { delay: 3200, ev: { type: "round.start", debate_id: DEBATE_ID, round: 2, kind: "rebuttal" } },
    { delay: 3300, ev: { type: "turn.start", debate_id: DEBATE_ID, round: 2, participant_id: "p1", replies_to: { participant_id: "p2", point: "circuit-breaker semantics" } } },
    { delay: 3350, ev: { type: "turn.delta", participant_id: "p1", round: 2, seq: 0, text: "Conceding on circuit breakers — but the middleware contract is still needed for observability." } },
    { delay: 3550, ev: { type: "turn.end", participant_id: "p1", round: 2, final_tokens: 201 } },
    { delay: 3600, ev: { type: "turn.start", debate_id: DEBATE_ID, round: 2, participant_id: "p2", replies_to: { participant_id: "p3", point: "cost-accounting at call site" } } },
    { delay: 3650, ev: { type: "turn.delta", participant_id: "p2", round: 2, seq: 0, text: "Cost accounting is a cross-cutting concern; it belongs in the middleware layer — so I now agree with p1 on that." } },
    { delay: 3850, ev: { type: "turn.end", participant_id: "p2", round: 2, final_tokens: 224 } },
    { delay: 3900, ev: { type: "turn.start", debate_id: DEBATE_ID, round: 2, participant_id: "p3" } },
    { delay: 3950, ev: { type: "turn.delta", participant_id: "p3", round: 2, seq: 0, text: "Maintained position: cost accounting is the primary lever, middleware is secondary." } },
    { delay: 4150, ev: { type: "turn.end", participant_id: "p3", round: 2, final_tokens: 180 } },
    // Consensus
    { delay: 4300, ev: { type: "consensus.update", debate_id: DEBATE_ID, stances: [{ participant_id: "p1", stance: "agree" }, { participant_id: "p2", stance: "agree" }, { participant_id: "p3", stance: "dissent" }], draft: "Forming consensus…" } },
    { delay: 4800, ev: { type: "consensus.final", debate_id: DEBATE_ID, answer: "Introduce a middleware layer with explicit cost-accounting and circuit-breaker semantics at the routing boundary. The routing and execution layers may remain co-located for latency, but the contract must be observable.", agree_count: 2, total: 3, dissents: [{ participant_id: "p3", reason: "Cost accounting belongs at the call site, not in middleware, to preserve single-responsibility." }] } },
    { delay: 5000, ev: { type: "done", session_id: DEBATE_ID } },
  ];

  let closed = false;
  const timers = [];

  dispatch({ type: "__conn", state: "live" });

  for (const { delay, ev } of script) {
    const t = setTimeout(() => {
      if (!closed) dispatch(ev);
    }, delay);
    timers.push(t);
  }

  return () => {
    closed = true;
    timers.forEach(clearTimeout);
    dispatch({ type: "__conn", state: "closed" });
  };
}

// ─── Split-consensus mock (for /dev/states) ───────────────────────────────────
export function openSplitConsensusMock(dispatch) {
  const PARTICIPANTS = [
    { id: "p1", model: "claude-sonnet", account_id: "acct-a" },
    { id: "p2", model: "gpt-4o",        account_id: "acct-b" },
  ];
  const script = [
    { delay: 0,   ev: { type: "route.start", id: "r2", prompt_hash: "xyz" } },
    { delay: 300, ev: { type: "route.decision", id: "r2", model: "claude-sonnet", account_id: "acct-a", est_ms: 1800, est_cost: 0.011, reason: "" } },
    { delay: 500, ev: { type: "debate.open", debate_id: "split-1", participants: PARTICIPANTS, rounds: 1 } },
    { delay: 600, ev: { type: "round.start", debate_id: "split-1", round: 1, kind: "initial" } },
    { delay: 700, ev: { type: "turn.start", debate_id: "split-1", round: 1, participant_id: "p1" } },
    { delay: 750, ev: { type: "turn.delta", participant_id: "p1", round: 1, seq: 0, text: "Position A: use eventual consistency with conflict-free replicated data types." } },
    { delay: 950, ev: { type: "turn.end", participant_id: "p1", round: 1, final_tokens: 310 } },
    { delay: 1050,ev: { type: "turn.start", debate_id: "split-1", round: 1, participant_id: "p2" } },
    { delay: 1100,ev: { type: "turn.delta", participant_id: "p2", round: 1, seq: 0, text: "Position B: strong consistency with distributed transactions is non-negotiable for this use case." } },
    { delay: 1300,ev: { type: "turn.end", participant_id: "p2", round: 1, final_tokens: 280 } },
    { delay: 1500,ev: { type: "consensus.update", debate_id: "split-1", stances: [{ participant_id: "p1", stance: "dissent" }, { participant_id: "p2", stance: "dissent" }] } },
    { delay: 2000,ev: { type: "consensus.final", debate_id: "split-1", answer: "", agree_count: 0, total: 2, dissents: [{ participant_id: "p1", reason: "CRDTs are sufficient; strong consistency introduces unacceptable latency." }, { participant_id: "p2", reason: "Eventual consistency violates the ACID requirements stated in the spec." }] } },
    { delay: 2200,ev: { type: "done", session_id: "split-1" } },
  ];
  let closed = false;
  const timers = (script || []).filter(Boolean).map((item) => setTimeout(() => { if (!closed && item && item.ev) dispatch(item.ev); }, (item && item.delay) || 0));
  return () => { closed = true; timers.forEach(clearTimeout); };
}
