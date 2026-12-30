// Pure projection model for the lazy right-rail Agent Live Inspector (Option A):
// 3-tier background items (running / waiting / ended) and 3-tier CLI internal subagents (Model A + Model B).
import { t } from "../i18n";
import { unseen } from "./seen-outbox";
import { childStatus } from "./child-cards";
import { sessionTitle, stateOf } from "./format";
import { overviewBackgroundTasks } from "./session-overview-data";
import { backgroundDurationMs, backgroundStatus, backgroundTitle, loopCadence, loopNext, loopTask, modelChipLabel, nestedSubagentStatus, subagentTitle } from "./tasks";
import { sessionTimer } from "./turn-upcast";
import type { BackgroundTask, BackgroundTaskItem, LoopInfo, Session, Workflow } from "./types";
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
  sessionId?: string;
  parentId?: string;
  tier: LiveTier;
  depth: number;
  title: string;
  model?: string;
  doing?: string;
  startedAt?: number;
  status?: AgentStatus;
  embedded?: boolean;
  unread?: boolean;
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

/** The same child may appear in the chat, a session list and the background snapshot.
 *  Prefer its inspectable row. A background receipt alone has no chat link. */
export function inspectorSubagents(session: Session | undefined, listed: readonly Session[], children: readonly Session[]) {
  const rows = new Map<string, InspectorSubagentItem>();
  const known = new Set<string>();
  for (const agent of session?.subagents ?? []) {
    const status = nestedSubagentStatus(agent);
    const tier = agent.status === "waiting" ? "waiting" : status === "running" ? "running" : "ended";
    known.add(agent.session_id);
    rows.set(agent.id, {
      id: agent.id, sessionId: agent.session_id, parentId: agent.parent_id, embedded: true,
      title: subagentTitle(agent), status, tier, depth: 0,
      model: agent.model ? modelChipLabel(agent.model) : undefined,
      doing: tier !== "ended" ? agent.last_tool?.summary || agent.last_tool?.name : undefined,
      startedAt: tsMs(agent.started_at) ?? undefined,
    });
  }
  for (const child of [...listed, ...children]) {
    const id = child.session_id;
    if (known.has(id) || child.folded_as || !(child.is_subagent || child.parent_session_id || child.parent_thread_id || child.root_session_id)) continue;
    const status = childStatus(child);
    const state = stateOf(child);
    const wait = waitOf(child);
    const tier = state === "needs_you" || (state !== "working" && wait) ? "waiting" : status === "running" ? "running" : "ended";
    rows.set(id, {
      id, sessionId: id, parentId: child.parent_session_id, embedded: false,
      title: sessionTitle(child), status, tier, depth: 0, unread: unseen(child),
      model: child.model ? modelChipLabel(child.model) : undefined,
      doing: tier !== "ended" ? child.activity?.trim() || waitLine(wait, Date.now()) || undefined : undefined,
      startedAt: tsMs(child.started_at ?? child.updated_at) ?? undefined,
    });
  }
  for (const task of session?.facets?.background_tasks?.items ?? []) {
    if (task.kind !== "subagent" || rows.has(task.id) || known.has(task.id)) continue;
    const status = toAgentStatus(task.status);
    rows.set(task.id, {
      id: task.id, title: task.title && task.title !== task.id ? task.title : t("lib-tasks.kind_agent"),
      status, tier: status === "running" ? "running" : "ended", depth: 0,
      startedAt: tsMs(task.started_at) ?? undefined,
    });
  }
  for (const row of rows.values()) {
    let parent = row.parentId;
    const seen = new Set([row.id]);
    while (parent && rows.has(parent) && !seen.has(parent) && row.depth < 4) {
      seen.add(parent);
      row.depth++;
      parent = rows.get(parent)?.parentId;
    }
  }
  const sorted = [...rows.values()].sort((a, b) => (b.startedAt ?? 0) - (a.startedAt ?? 0));
  const tier = (value: LiveTier) => sorted.filter((row) => row.tier === value);
  return { running: tier("running"), waiting: tier("waiting"), ended: tier("ended"), total: sorted.length };
}
