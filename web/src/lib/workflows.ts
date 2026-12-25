// Background workflows (#2935, AGENTS/protocol/agent-states.md "Background workflows and Monitor"): a Claude Code agent whose turn ended to
// wait for its Workflow run is still at work. What the rows, the chat's header and the task cards say about them; the
// run's own card (#3434) is workflow-run.ts.
// Newer hubs send Session.workflows; an older one only lists the run in background (kind "workflow"). Fields a hub may
// not have yet (phase_stats, tool_use_id, agents_failed…) are read when they are there; without them it says less.
import { t } from "../i18n";
import { backgroundWaiting } from "./format";
import { took } from "./tasks";
import type { Session, Workflow, WorkflowAgent } from "./types";

/** Its runs still running. On a summary row (`summary=1`) its `workflow_progress`, the newest running run without its
 *  agents and phases, stands for them (#5888), even when the store kept an older complete row's `workflows`: fresh
 *  summary counts win, as in `backgroundWork`. */
function runningWorkflows(s: Session | undefined): Workflow[] {
  if (typeof s?.waiting === "boolean") return s.workflow_progress?.running ? [s.workflow_progress] : [];
  return (s?.workflows ?? []).filter((w) => w.running);
}

/** Its background tasks other than workflow runs (those have their own cards), newest hub or not. */
export function otherBackground(s: Session | undefined) {
  const runs = s?.workflows;
  // An older hub lists a run only in background: there it is a task like the others.
  return (s?.background ?? []).filter((b) => b.kind !== "workflow" || !runs);
}

/** Complete details count workflow runs once. Summary background_count is raw and may already include workflows,
 * so their separate scalar must not be added to it. */
export function backgroundCount(s: Session | undefined): number {
  if (typeof s?.waiting === "boolean") return s.background_count ?? 0;
  return otherBackground(s).length + runningWorkflows(s).length;
}

export function workflowName(w: Workflow): string {
  return w.name?.trim() || w.summary?.trim() || t("lib-workflows.untitled");
}

/** "Verify 2/2", "Verify", "" */
export function workflowPhase(w: Workflow): string {
  if (!w.phase) return "";
  const n = w.phases?.length || w.phase_count || 0; // a summary row's run has no phases, only how many (#5888)
  return w.phase_index && n ? `${w.phase} ${w.phase_index}/${n}` : w.phase;
}

/** How long it has run (or ran): "14 min". */
export function workflowElapsed(w: Workflow, now: number): string {
  const start = Date.parse(w.started_at ?? "");
  if (!Number.isFinite(start)) return "";
  const end = w.running ? now : Date.parse(w.ended_at ?? "") || now;
  return took(Math.max(0, Math.floor((end - start) / 1000)));
}

/** "169/185+" — the total is not known before it ends: done of those started so far, "+" while it runs (the script
 *  starts more as it goes); "169/185" once it has ended. */
export function workflowCounts(w: Workflow): string {
  return `${w.agents_done ?? 0}/${w.agents_started ?? 0}${w.running ? "+" : ""}`;
}

/** The workflow agent with this session id among s's runs, for the side panel's title. */
export function workflowAgentFor(s: Session | undefined, sid: string): { run: Workflow; agent: WorkflowAgent } | null {
  for (const run of s?.workflows ?? []) {
    const agent = run.agents?.find((a) => a.session_id === sid);
    if (agent) return { run, agent };
  }
  return null;
}

// ── the run's card (#3434) ──

/** Ended runs stay listed (and the chat's "Background" chip stays) this long after they ended: the node's workflowKeep. */
export const WORKFLOW_KEEP_MS = 24 * 60 * 60 * 1000;

export const ms = (ts?: string): number | null => {
  const v = Date.parse(ts ?? "");
  return Number.isFinite(v) ? v : null;
};

/** When it ended, or its last sign of life when the hub does not say. */
function endedAt(w: Workflow): number | null {
  return ms(w.ended_at) ?? ms(w.updated_at) ?? ms(w.started_at);
}

/** Its runs still running, and those that ended within the last day (the node lists them that long; an older one may
 *  list them longer): what the chat's Background tasks button and panel show. */
export function recentWorkflows(s: Session | undefined, now: number): Workflow[] {
  return (s?.workflows ?? []).filter((w) => {
    if (w.running) return true;
    const end = endedAt(w);
    return end === null || now - end <= WORKFLOW_KEEP_MS;
  });
}

/** The Workflow calls of a chat with a run the hub lists (#3434), by tool_use_id, with when each run started (ms, NaN when
 *  the hub does not say): those draw the run's card, inside the turn's folded work like every tool call (super rule 2). */
export interface WorkflowCalls {
  known: ReadonlySet<string>;
  startedAt: ReadonlyMap<string, number>;
}

export const NO_WORKFLOW_CALLS: WorkflowCalls = { known: new Set(), startedAt: new Map() };

/** What `workflowCalls` depends on: it is the same while this is (a run's progress, or its end, does not change it). */
export function workflowCallsKey(runs: Workflow[] | undefined): string {
  return (runs ?? []).filter((w) => w.tool_use_id).map((w) => `${w.tool_use_id}:${w.started_at ?? ""}`).join(",");
}

export function workflowCalls(runs: Workflow[] | undefined): WorkflowCalls {
  const known = new Set<string>();
  const startedAt = new Map<string, number>();
  for (const w of runs ?? []) {
    if (!w.tool_use_id) continue;
    known.add(w.tool_use_id);
    startedAt.set(w.tool_use_id, ms(w.started_at) ?? NaN);
  }
  return known.size ? { known, startedAt } : NO_WORKFLOW_CALLS;
}

/** What the chat's last line says once the turn is over and a workflow keeps the agent working (#3434): the run it waits
 *  for (the first running one, as the rows say) and where its clock starts. Background subagents, waiting commands and
 *  working commands have their own selectors below and in background-work.ts. */
export interface BackgroundLine {
  run: Workflow;
  /** Other runs running besides it. */
  more: number;
  /** The run's start. */
  since?: string;
}

export function backgroundLine(s: Session | undefined): BackgroundLine | null {
  const runs = s?.background_working ? runningWorkflows(s) : [];
  const [run] = runs;
  return run ? { run, more: runs.length - 1, ...(run.started_at ? { since: run.started_at } : {}) } : null;
}

/** What an agent waiting in the background waits on (#6045, Session.background_waiting): its first background
 *  command's description (or command, on one line), how many more, and since when it waits. Null otherwise. */
export interface WaitLine {
  what: string;
  more: number;
  since?: string;
}

function backgroundCommands(s: Session): NonNullable<Session["background"]> {
  return (s.background ?? []).filter((b) => b.kind === "shell" || b.kind === "monitor");
}

function commandLine(tasks: NonNullable<Session["background"]>, since?: string): WaitLine {
  const first = tasks[0];
  const what = (first?.description || first?.command || "").split("\n")[0]!.trim();
  return { what, more: Math.max(0, tasks.length - 1), ...(since ? { since } : {}) };
}

export function backgroundWaitLine(s: Session | undefined): WaitLine | null {
  if (!s || !backgroundWaiting(s)) return null;
  return commandLine(backgroundCommands(s), s.state_since);
}

/** A real background command after the turn (#7341): the same first command and count as the wait line, but timed from
 *  that command's own start. No listed command still returns the empty line, so the bar can show its label alone. */
export function backgroundCommandLine(s: Session | undefined): WaitLine | null {
  if (s?.background_working !== true) return null;
  const tasks = backgroundCommands(s);
  return commandLine(tasks, tasks[0]?.started_at);
}

/** The hub says the agent's turn is over and a workflow it launched keeps it working: the chat draws that turn finished. */
export function waitingOnWorkflow(s: Session | undefined): boolean {
  return Boolean(s?.background_working) && runningWorkflows(s).length > 0;
}
