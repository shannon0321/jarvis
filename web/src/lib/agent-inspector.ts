// Pure projection model for the lazy right-rail Agent Live Inspector (Option A):
// 3-tier background items (running / waiting / ended) and 3-tier CLI internal subagents (Model A + Model B).
import { t } from "../i18n";
import { sessionTitle, stateOf } from "./format";
import { overviewBackgroundTasks } from "./session-overview-data";
import { backgroundDurationMs, backgroundStatus, backgroundTitle, loopCadence, loopNext, loopTask, modelChipLabel, subagentTitle } from "./tasks";
import { sessionTimer } from "./turn-upcast";
import type { BackgroundTask, BackgroundTaskItem, LoopInfo, Session, Subagent, Workflow } from "./types";
import { waitLine, waitOf } from "./waits";
import { tsMs, type AgentStatus } from "./work-groups";
import { otherBackground, recentWorkflows, workflowName } from "./workflows";
import { workflowDurationMs, workflowProgress, workflowTaskStatus } from "./workflow-run";

export type LiveTier = "running" | "waiting" | "ended";

export interface InspectorBackgroundItem {
  id: string;
  tier: LiveTier;
  kind: "shell" | "monitor" | "workflow" | "loop";
  title: string;
  command?: string;
  meta?: string;
  status?: AgentStatus;
  startedAt?: number;
  durationMs?: number;
  canStop: boolean;
  opensDetail: boolean;
  outputFile?: string;
  workflow?: Workflow;
  loop?: LoopInfo;
}

export interface InspectorSubagentItem {
  id: string;
  sessionId: string;
  parentId?: string;
  tier: LiveTier;
  depth: number;
  title: string;
  model?: string;
  doing?: string;
  startedAt?: number;
  status?: string;
  /** True for Model A (embedded session.subagents), false for Model B (folded child Session row). */
  embedded: boolean;
}

function toAgentStatus(status: string | undefined): AgentStatus | undefined {
  switch (status) {
    case "running":
    case "completed":
    case "failed":
    case "stopped":
      return status;
    default:
      return undefined;
  }
}

const isWaitingCommand = (session: Session, task: BackgroundTaskItem, raw?: BackgroundTask): boolean => {
  if (raw?.kind === "monitor" || task.kind === "monitor") return true;
  if (session.background_waiting && !session.background_working) return true;
  const cmd = (task.detail_command ?? raw?.command ?? "").trim();
  return /^(?:sleep|wait)\b/.test(cmd) || /\bgh\s+run\s+watch\b/.test(cmd);
};

/** Unified 3-tier background list merging overviewBackgroundTasks (shell/async) with loops, monitors, and workflows. */
export function inspectorBackgroundItems(
  session: Session | undefined,
  legacyItems: readonly BackgroundTaskItem[] = [],
  now = Date.now(),
): { running: InspectorBackgroundItem[]; waiting: InspectorBackgroundItem[]; ended: InspectorBackgroundItem[] } {
  if (!session) return { running: [], waiting: [], ended: [] };
  const running: InspectorBackgroundItem[] = [];
  const waiting: InspectorBackgroundItem[] = [];
  const ended: InspectorBackgroundItem[] = [];
  const seen = new Set<string>();

  const rawById = new Map<string, BackgroundTask>();
  for (const row of [...(session.background ?? []), ...(session.background_ended ?? [])]) {
    if (row.id) rawById.set(row.id, row);
  }

  for (const task of overviewBackgroundTasks(session, legacyItems)) {
    if (task.kind === "subagent" || seen.has(task.id)) continue;
    seen.add(task.id);
    const raw = rawById.get(task.id);
    const startedAt = tsMs(task.started_at ?? raw?.started_at) ?? undefined;
    const active = task.status === "running";
    const kind = raw?.kind === "monitor" ? "monitor" : "shell";
    const tier: LiveTier = !active ? "ended" : isWaitingCommand(session, task, raw) ? "waiting" : "running";
    const item: InspectorBackgroundItem = {
      id: task.id,
      tier,
      kind,
      title: task.title,
      command: task.detail_command ?? raw?.command,
      status: toAgentStatus(task.status),
      startedAt,
      durationMs: task.duration_ms,
      canStop: active && Boolean(task.can_stop),
      opensDetail: Boolean(raw?.output_file) || raw?.kind === "shell" || raw?.kind === "monitor",
      outputFile: raw?.output_file,
    };
    if (tier === "running") running.push(item);
    else if (tier === "waiting") waiting.push(item);
    else ended.push(item);
  }

  const endedIDs = new Set((session.background_ended ?? []).map((task) => task.id));
  for (const raw of otherBackground(session)) {
    if (!raw.id || seen.has(raw.id) || raw.kind === "agent" || raw.kind === "workflow" || endedIDs.has(raw.id)) continue;
    seen.add(raw.id);
    const status = backgroundStatus(raw, true);
    const tier: LiveTier = raw.kind === "monitor" ? "waiting" : "running";
    const item: InspectorBackgroundItem = {
      id: raw.id,
      tier,
      kind: raw.kind === "monitor" ? "monitor" : "shell",
      title: backgroundTitle(raw),
      command: raw.command,
      status,
      startedAt: tsMs(raw.started_at) ?? undefined,
      durationMs: backgroundDurationMs(raw, status === "running", now) ?? undefined,
      canStop: Boolean(raw.can_stop),
      opensDetail: Boolean(raw.output_file) || raw.kind === "shell" || raw.kind === "monitor",
      outputFile: raw.output_file,
    };
    if (tier === "waiting") waiting.push(item);
    else running.push(item);
  }
  for (const raw of session.background_ended ?? []) {
    if (!raw.id || seen.has(raw.id) || raw.kind === "agent" || raw.kind === "workflow") continue;
    seen.add(raw.id);
    const status = backgroundStatus(raw, false);
    ended.push({
      id: raw.id,
      tier: "ended",
      kind: raw.kind === "monitor" ? "monitor" : "shell",
      title: backgroundTitle(raw),
      command: raw.command,
      status,
      startedAt: tsMs(raw.started_at) ?? undefined,
      durationMs: backgroundDurationMs(raw, false, now) ?? undefined,
      canStop: false,
      opensDetail: Boolean(raw.output_file) || raw.kind === "shell" || raw.kind === "monitor",
      outputFile: raw.output_file,
    });
  }

  const runs = recentWorkflows(session, now);
  for (const run of runs) {
    if (!run.task_id || seen.has(run.task_id)) continue;
    seen.add(run.task_id);
    const progress = workflowProgress(run);
    const meta = progress ? t("chat-subagentcard.workflow_progress_count", { done: progress.done, total: progress.total }) : run.phase;
    const item: InspectorBackgroundItem = {
      id: `wf:${run.task_id}`,
      tier: run.running ? "running" : "ended",
      kind: "workflow",
      title: workflowName(run),
      meta: meta || undefined,
      status: workflowTaskStatus(run),
      startedAt: tsMs(run.started_at) ?? undefined,
      durationMs: workflowDurationMs(run) ?? undefined,
      canStop: false,
      opensDetail: true,
      workflow: run,
    };
    if (run.running) running.push(item);
    else ended.push(item);
  }

  const loop = sessionTimer(session);
  if (loop) {
    const meta = [loopCadence(loop), loopNext(loop, now)].filter(Boolean).join(" · ") || undefined;
    waiting.push({
      id: "loop:active",
      tier: "waiting",
      kind: "loop",
      title: loopTask(loop) || t("chat-activity.loop"),
      meta,
      canStop: false,
      opensDetail: false,
      loop,
    });
  }

  return { running, waiting, ended };
}

function subagentTierOf(agent: Subagent, child?: Session): LiveTier {
  if (child) {
    const st = stateOf(child);
    if (st === "needs_you" || (st !== "working" && waitOf(child) !== undefined)) return "waiting";
    if (st === "working" || Boolean(child.background_working)) return "running";
    return "ended";
  }
  if (agent.status === "waiting") return "waiting";
  return agent.running ? "running" : "ended";
}

/** Merges Model A embedded subagents and Model B folded child sessions (preserving child.model & child.activity),
 *  classified into running / waiting / ended with tree depth preserved. */
export function inspectorSubagents(
  session: Session | undefined,
  listed: readonly Session[],
  children: readonly Session[],
): { running: InspectorSubagentItem[]; waiting: InspectorSubagentItem[]; ended: InspectorSubagentItem[]; total: number } {
  if (!session) return { running: [], waiting: [], ended: [], total: 0 };
  const embedded = session.subagents ?? [];
  const embeddedIds = new Set(embedded.map((a) => a.session_id));

  const childMap = new Map<string, Session>();
  for (const row of listed) childMap.set(row.session_id, row);
  for (const child of children) {
    if (!child.folded_as && (child.is_subagent || child.parent_session_id || child.parent_thread_id)) {
      childMap.set(child.session_id, child);
    }
  }

  type Entry = { agent: Subagent; child?: Session; embedded: boolean; tier: LiveTier };
  const all: Entry[] = [
    ...embedded.map((agent): Entry => ({ agent, embedded: true, tier: subagentTierOf(agent) })),
    ...[...childMap.values()]
      .filter((child) => !embeddedIds.has(child.session_id))
      .map((child): Entry => {
        const agent: Subagent = {
          id: child.session_id,
          session_id: child.session_id,
          parent_id: child.parent_session_id,
          description: sessionTitle(child),
          running: stateOf(child) === "working" || stateOf(child) === "needs_you" || Boolean(child.background_working),
          started_at: child.started_at ?? child.updated_at,
          model: child.model,
          ...(child.activity?.trim() ? { last_tool: { id: "", name: "", summary: child.activity.trim() } } : {}),
        };
        return { agent, child, embedded: false, tier: subagentTierOf(agent, child) };
      }),
  ];

  const byId = new Map(all.map((e) => [e.agent.id, e]));
  const depthOf = (id: string, seen = new Set<string>()): number => {
    const entry = byId.get(id);
    const parent = entry?.agent.parent_id;
    if (!parent || parent === id || !byId.has(parent) || seen.has(id)) return 0;
    seen.add(id);
    return Math.min(4, depthOf(parent, seen) + 1);
  };

  const newest = (e: Entry) => tsMs(e.agent.started_at) ?? 0;
  const sortOrder = (a: Entry, b: Entry) => newest(b) - newest(a);
  const toItem = (e: Entry): InspectorSubagentItem => {
    const doing = e.tier !== "ended"
      ? (e.agent.last_tool?.summary || e.agent.last_tool?.name || (e.child ? waitLine(waitOf(e.child), Date.now()) : undefined)) || undefined
      : undefined;
    return {
      id: e.agent.id,
      sessionId: e.agent.session_id,
      parentId: e.agent.parent_id,
      tier: e.tier,
      depth: depthOf(e.agent.id),
      title: subagentTitle(e.agent),
      model: e.agent.model ? modelChipLabel(e.agent.model) : undefined,
      doing,
      startedAt: tsMs(e.agent.started_at) ?? undefined,
      status: e.agent.status,
      embedded: e.embedded,
    };
  };

  const running = all.filter((e) => e.tier === "running").sort(sortOrder).map(toItem);
  const waiting = all.filter((e) => e.tier === "waiting").sort(sortOrder).map(toItem);
  const ended = all.filter((e) => e.tier === "ended").sort(sortOrder).map(toItem);
  return { running, waiting, ended, total: all.length };
}
