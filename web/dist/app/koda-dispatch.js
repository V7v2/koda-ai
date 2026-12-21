// koda-dispatch.js — Maps KodaEvent stream events → store state mutations
// Every handler is a pure function; side effects go to store helpers only.

import {
  setState, getState,
  ensureRound, ensureTurn, updateTurn, appendTurnText,
  addTraceNode, setTraceNode,
  startCooldown, showToast,
  participantLabel,
} from "./koda-store.js";

/**
 * Main dispatch: called for every event from openKodaStream / openMockStream.
 * @param {KodaEvent} ev
 */
export function dispatch(ev) {
  switch (ev.type) {
    // ── Internal ────────────────────────────────────────────────────────────
    case "__conn":
      setState({ conn: ev.state });
      return;

    // ── Route ────────────────────────────────────────────────────────────────
    case "route.start":
      addTraceNode("route", "live");
      setState({ router: { ...getState().router, state: "analyzing", signals: [] } });
      return;

    case "route.signals": {
      const { signals } = ev;
      setState({ router: { ...getState().router, signals: signals || [] } });
      return;
    }

    case "route.decision": {
      setTraceNode("route", "done");
      setState({
        router: {
          ...getState().router,
          state: "routed",
          model: ev.model,
          account_id: ev.account_id,
          est_ms: ev.est_ms,
          est_cost: ev.est_cost,
          reason: ev.reason,
        }
      });
      // Mark account active
      const accts = getState().accounts.map(a =>
        a.id === ev.account_id ? { ...a, _uiState: "active" } : { ...a, _uiState: a._uiState === "active" ? "ready" : a._uiState }
      );
      setState({ accounts: accts });
      return;
    }

    case "route.fallback":
      setState({
        router: {
          ...getState().router,
          state: "fallback",
          fallback_from: ev.from_account,
          fallback_to: ev.to_account,
        }
      });
      return;

    case "route.error":
      setTraceNode("route", "failed");
      setState({
        router: {
          ...getState().router,
          state: "failed",
          error_code: ev.code,
          error_msg: ev.message,
        }
      });
      return;

    // ── Vault ─────────────────────────────────────────────────────────────────
    case "vault.status": {
      const { account_id, state: acctState, quota_used, quota_total, resets_at, cooldown_s } = ev;
      let accounts = getState().accounts.map(a => {
        if (a.id !== account_id) return a;
        return { ...a, _uiState: acctState, quota_used, quota_total, resets_at };
      });
      // If account not yet in list, add a skeleton entry
      if (!accounts.find(a => a.id === account_id)) {
        accounts = [...accounts, { id: account_id, label: account_id, _uiState: acctState, quota_used, quota_total, resets_at }];
      }
      setState({ accounts });
      if (cooldown_s && cooldown_s > 0) startCooldown(account_id, cooldown_s);
      return;
    }

    case "vault.rotate": {
      const { from, to } = ev;
      const accounts = getState().accounts.map(a => {
        if (a.id === from) return { ...a, _uiState: "ready" };
        if (a.id === to)   return { ...a, _uiState: "active" };
        return a;
      });
      setState({ accounts });
      return;
    }

    // ── Debate ────────────────────────────────────────────────────────────────
    case "debate.open": {
      const { debate_id, participants, rounds: numRounds } = ev;
      setState({ debateId: debate_id, participants: participants || [] });
      addTraceNode("route", "done"); // ensure route node is done
      // Create queued turn skeletons for round 1
      ensureRound(1, "initial");
      for (const p of (participants || [])) {
        ensureTurn(p.id, 1);
        addTraceNode(`turn-1-${p.id}`, "pending");
      }
      if (numRounds > 1) {
        ensureRound(2, "rebuttal");
        for (const p of (participants || [])) {
          ensureTurn(p.id, 2);
          addTraceNode(`turn-2-${p.id}`, "pending");
        }
      }
      addTraceNode("consensus", "pending");
      return;
    }

    case "round.start": {
      const { round, kind } = ev;
      ensureRound(round, kind);
      return;
    }

    case "turn.start": {
      const { participant_id, round, replies_to } = ev;
      ensureRound(round, "initial");
      ensureTurn(participant_id, round);
      setTraceNode(`turn-${round}-${participant_id}`, "live");
      updateTurn(participant_id, round, {
        state: "streaming",
        replies_to: replies_to || null,
      });
      return;
    }

    case "turn.delta": {
      const { participant_id, round, text } = ev;
      // appendTurnText is called here because delta batching happens in koda-stream.js
      appendTurnText(participant_id, round, text);
      return;
    }

    case "turn.metrics": {
      const { participant_id, round, tokens, elapsed_ms } = ev;
      updateTurn(participant_id, round, { tokens, elapsed_ms });
      return;
    }

    case "turn.end": {
      const { participant_id, round, final_tokens, stance } = ev;
      setTraceNode(`turn-${round}-${participant_id}`, stance === "dissent" ? "dissent" : "done");
      updateTurn(participant_id, round, {
        state: "complete",
        tokens: final_tokens || getState().rounds.find(r => r.round === round)?.items.find(i => i.participant_id === participant_id)?.tokens || 0,
        // on mobile: default to collapsed after completion
        collapsed: window.innerWidth < 600,
      });
      return;
    }

    case "turn.error": {
      const { participant_id, round, code, message } = ev;
      setTraceNode(`turn-${round}-${participant_id}`, "failed");
      updateTurn(participant_id, round, {
        state: "errored",
        error_code: code,
        error_msg: message,
      });
      return;
    }

    // ── Consensus ─────────────────────────────────────────────────────────────
    case "consensus.update": {
      const { stances, draft } = ev;
      setTraceNode("consensus", "live");
      setState({
        consensus: {
          ...getState().consensus,
          state: "forming",
          stances: stances || [],
          draft: draft || null,
        }
      });
      return;
    }

    case "consensus.final": {
      const { answer, agree_count, total, dissents } = ev;
      const reached = agree_count >= Math.ceil(total * 0.6); // ≥60% agree
      setTraceNode("consensus", reached ? "done" : "dissent");
      setState({
        consensus: {
          state: reached ? "reached" : "split",
          stances: getState().consensus.stances,
          answer,
          agree_count,
          total,
          dissents: dissents || [],
          draft: null,
        }
      });
      // Advance trace to 1.0
      setState({ traceProgress: 1 });
      return;
    }

    // ── Lifecycle ─────────────────────────────────────────────────────────────
    case "ping":
      // Liveness heartbeat — no UI effect per §6.3
      return;

    case "done":
      setState({ composer: { ...getState().composer, state: "ready" } });
      setState({ conn: "closed" });
      return;

    case "error": {
      const { code, message } = ev;
      showToast(`${code}: ${message}`, "err");
      setState({ conn: "closed" });
      return;
    }

    default:
      // Unknown events are silently ignored
  }
}
