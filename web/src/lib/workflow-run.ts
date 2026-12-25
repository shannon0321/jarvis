// The card of one workflow run (#3434, #5030, after cindy's AgentTaskCard): its phases, agents, progress and times
// (workflows.ts is what rows and headers say of it). Loaded with the card.
import { t } from "../i18n";
import { took } from "./tasks";
import type { Workflow, WorkflowAgent, WorkflowPhaseStats } from "./types";
import type { AgentStatus } from "./work-groups";
import { ms } from "./workflows";

export type WorkflowStatus = "running" | "completed" | "failed" | "killed" | "stalled";

export function workflowStatus(w: Workflow): WorkflowStatus {
  if (w.running) return "running";
  return (["failed", "killed", "stalled"] as const).find((s) => s === w.status) ?? "completed";
}

/** What one of its agents is doing: running, back with its result, failed, or stopped when the run ended without it. */
export type AgentRunState = "running" | "done" | "failed" | "stopped";

export function agentRunState(a: WorkflowAgent): AgentRunState {
  if (a.running) return "running";
  if (a.status === "failed") return "failed";
  if (a.status === "stopped") return "stopped";
  return "done";
}

/** How long an agent has run (or ran): "2 min"; "" when the hub does not say when it started. */
export function agentElapsed(a: WorkflowAgent, now: number): string {
  const start = ms(a.started_at);
  if (start === null) return "";
  const end = a.running ? now : (ms(a.ended_at) ?? ms(a.updated_at));
  return end === null ? "" : took(Math.max(0, Math.floor((end - start) / 1000)));
}

/** Its model and latest tool, for a wide row: the model, then "Reading example.go". */
export function agentDetail(a: WorkflowAgent): string {
  const tool = a.latest_tool ? a.latest_tool.summary?.trim() || a.latest_tool.name : "";
  return [a.model?.trim() ?? "", tool].filter(Boolean).join(" · ");
}

export function agentLabel(a: WorkflowAgent): string {
  return a.label?.trim() || t("lib-workflows.agent");
}

/** Where a block stands: its agents all back (done), some running (current), none started yet (next), or the run
 *  ended with some of them not back (stopped). */
export type PhaseState = "done" | "current" | "next" | "stopped";

/** One phase of a run as its card draws it. */
export interface PhaseBlock {
  /** The phase as the script names it ("": the agents whose phase is not known). */
  title: string;
  started: number;
  done: number;
  running: number;
  failed: number;
  /** Its agents the hub listed (the newest 60 of the run), in the order they started. */
  agents: WorkflowAgent[];
  state: PhaseState;
  /** The run is in this phase now: its block is lit. */
  current: boolean;
  /** More may still start in it: its count reads "5/8+". */
  growing: boolean;
}

/** Counts from the agents listed, for a hub without phase_stats: declared phases first, then any other an agent names,
 *  then the agents without one. They undercount once a run has more agents than the hub lists. */
function statsFromAgents(w: Workflow, agents: WorkflowAgent[]): WorkflowPhaseStats[] {
  const titles = [...(w.phases ?? [])];
  for (const a of agents) if (!titles.includes(a.phase ?? "")) titles.push(a.phase ?? "");
  return titles.map((title) => {
    const in_ = agents.filter((a) => (a.phase ?? "") === title);
    const states = in_.map(agentRunState);
    return {
      title,
      started: in_.length,
      running: states.filter((s) => s === "running").length,
      done: states.filter((s) => s === "done").length,
      failed: states.filter((s) => s === "failed").length,
    };
  });
}

/** Its phases, one block each, in the script's order (then undeclared ones, then agents without a phase). */
export function workflowPhaseBlocks(w: Workflow): PhaseBlock[] {
  const agents = w.agents ?? [];
  const stats = w.phase_stats?.length ? w.phase_stats : statsFromAgents(w, agents);
  // a run that names no phases at all: one block of its agents, or nothing when it has none
  if (stats.length === 1 && !stats[0].title && !stats[0].started) return [];
  const titled = Boolean(w.phase) && stats.some((s) => s.title === w.phase);
  // where the run is now: the phase of its newest running agent, else the first block with an agent running
  const currentAt = titled ? stats.findIndex((s) => s.title === w.phase) : w.running ? stats.findIndex((s) => s.running > 0) : -1;
  return stats.map((st, i) => {
    const failed = st.failed ?? 0;
    const current = w.running && i === currentAt;
    let state: PhaseState;
    if (st.running > 0 || current) state = "current";
    // none started (as far as the hub says): passed when the run went on beyond it; the phase an ended run stopped in
    // (a hub that lists neither its agents nor phase_stats) did run, done or not
    else if (!st.started) state = currentAt >= 0 && i < currentAt ? "done" : i === currentAt && !w.running ? (workflowStatus(w) === "completed" ? "done" : "stopped") : "next";
    else if (st.done + failed >= st.started) state = "done";
    else state = w.running ? "done" : "stopped";
    return {
      title: st.title,
      started: st.started,
      done: st.done,
      running: w.running ? st.running : 0,
      failed,
      agents: agents.filter((a) => (a.phase ?? "") === st.title || (!st.title && !stats.some((x) => x.title === a.phase))),
      state,
      current,
      growing: w.running && (st.running > 0 || current),
    };
  });
}

/** A block's count: done of started, "+" while more may start in it ("5/8+"). */
export function phaseCount(b: PhaseBlock): string {
  return `${b.done}/${b.started}${b.growing ? "+" : ""}`;
}

/** A block's name ("" is the agents whose phase is not known). */
export function phaseTitle(b: PhaseBlock): string {
  return b.title || t("lib-workflows.phase_untitled");
}

/** At most this many agents are rows in a block; the quiet ones after them fold into "n more". */
const PHASE_ROWS = 12;

/** How a block's rows stand: `rows` in start order; `folded` the listed ones not shown ("n more" opens them all), the
 *  first of them where `breakAt` rows have been shown; `unlisted` the block's earliest agents, which the hub no longer
 *  lists (it keeps the run's newest 60), said above its first row. */
export interface PhaseRows {
  rows: WorkflowAgent[];
  folded: number;
  breakAt: number;
  unlisted: number;
}

/**
 * The rows a block shows, in the order its agents started (never reordered, so nothing jumps as they finish), running
 * ones always. Normally its first PHASE_ROWS: the quiet tail folds. Once the hub's cap has cut into the block (it drops
 * the run's oldest agent each time one starts anywhere in the run), its last PHASE_ROWS instead: anchored to the end,
 * the rows stay put as the cap moves on, and all that is hidden comes before them.
 */
export function phaseRows(b: PhaseBlock, all = false, limit = PHASE_ROWS): PhaseRows {
  const unlisted = Math.max(0, b.started - b.agents.length);
  if (all) return { rows: b.agents, folded: 0, breakAt: b.agents.length, unlisted };
  const from = unlisted > 0 ? Math.max(0, b.agents.length - limit) : 0;
  const shown = (a: WorkflowAgent, i: number) => a.running || (i >= from && i < from + limit);
  const rows = b.agents.filter(shown);
  const firstHidden = b.agents.findIndex((a, i) => !shown(a, i));
  const breakAt = firstHidden < 0 ? rows.length : b.agents.slice(0, firstHidden).filter(shown).length;
  return { rows, folded: b.agents.length - rows.length, breakAt, unlisted };
}

/** "Verify: verify:chat-rich" while it runs: the phase it is in and its newest agent running there. */
export function workflowCurrent(w: Workflow): { phase: string; agent: string } | null {
  if (!w.running) return null;
  const agents = [...(w.agents ?? [])].reverse();
  const phase = w.phase ?? "";
  const lead = agents.find((a) => a.running && (!phase || a.phase === phase)) ?? agents.find((a) => a.running);
  const agent = lead ? agentLabel(lead) : "";
  return phase || agent ? { phase, agent } : null;
}

/** Its agents by how they stand, for the progress bar: those back, still running, failed, and stopped by its end. */
export interface WorkflowTally {
  started: number;
  done: number;
  running: number;
  failed: number;
  stopped: number;
}

export function workflowTally(w: Workflow): WorkflowTally {
  const started = Math.max(0, w.agents_started ?? 0);
  const done = Math.min(started, Math.max(0, w.agents_done ?? 0));
  const running = w.running ? Math.min(started - done, Math.max(0, w.agents_running ?? 0)) : 0;
  const failed = Math.min(started - done - running, Math.max(0, w.agents_failed ?? 0));
  // the ones not back when it ended (while it runs, the rest is not known yet: a hub before #5511 counts failures as done)
  const stopped = w.running ? 0 : started - done - running - failed;
  return { started, done, running, failed, stopped };
}

/** The bar's parts in order (done, running, failed, stopped): where each starts and how much of the bar it is (0…1). */
export function tallyParts(c: WorkflowTally): { key: "done" | "running" | "failed" | "stopped"; from: number; size: number }[] {
  const total = c.started || 1;
  let at = 0;
  return (["done", "running", "failed", "stopped"] as const).map((key) => {
    const size = c.started ? c[key] / total : 0;
    const part = { key, from: at, size };
    at += size;
    return part;
  });
}

// ── the run's card in the chat (#5030, after cindy's AgentTaskCard) ──

/** The task card's status word for a run: killed (stopped by hand) and stalled (no word from it for 30 minutes, its
 *  claude gone) both read Stopped; neither is known to have failed, and only a failure is red. */
export function workflowTaskStatus(w: Workflow): AgentStatus {
  const s = workflowStatus(w);
  return s === "killed" || s === "stalled" ? "stopped" : s;
}

/** How long an ended run ran (ms), to its end or its last sign of life; null while it runs or when the hub does not say. */
export function workflowDurationMs(w: Workflow): number | null {
  const start = ms(w.started_at);
  const end = w.running ? null : (ms(w.ended_at) ?? ms(w.updated_at));
  return start === null || end === null ? null : Math.max(0, end - start);
}

/** The card's progress line: its agents back (done or failed) of those started, and the phase it is in while it runs. */
export function workflowProgress(w: Workflow): { phase: string; done: number; total: number } | null {
  const c = workflowTally(w);
  if (!c.started) return null;
  return { phase: w.running ? (w.phase?.trim() ?? "") : "", done: c.done + c.failed, total: c.started };
}

/** One square of the card's strip: how an agent stands ("unknown": one the hub no longer lists that the counts do not
 *  account for), and its label when the hub lists it. */
export interface StripCell {
  state: AgentRunState | "unknown";
  label?: string;
}

/** At most this many squares in the strip; the rest is "+n". */
export const STRIP_CELLS = 40;

/**
 * The card's strip: one square per agent in the order they started, the first `max` of them, and how many more. The
 * hub lists only the run's newest agents: the earlier ones it leaves out are squares too, their states what the run's
 * counts leave over once the listed ones are counted (done first: the oldest are the likeliest back).
 */
export function workflowStrip(w: Workflow, max = STRIP_CELLS): { cells: StripCell[]; more: number } {
  const listed = w.agents ?? [];
  const tally = workflowTally(w);
  const total = Math.max(tally.started, listed.length);
  const cells: StripCell[] = [];
  let unlisted = total - listed.length;
  if (unlisted > 0) {
    const seen = { done: 0, running: 0, failed: 0, stopped: 0 };
    for (const a of listed) seen[agentRunState(a)]++;
    for (const s of ["done", "failed", "stopped", "running"] as const) {
      const n = Math.min(unlisted, Math.max(0, tally[s] - seen[s]));
      for (let i = 0; i < n && cells.length < max; i++) cells.push({ state: s });
      unlisted -= n;
    }
    for (let i = 0; i < unlisted && cells.length < max; i++) cells.push({ state: "unknown" });
  }
  for (const a of listed) {
    if (cells.length >= max) break;
    cells.push({ state: agentRunState(a), label: agentLabel(a) });
  }
  return { cells, more: total - cells.length };
}
