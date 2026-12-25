import { t } from "../i18n";
import type { Session, Subagent, Workflow } from "./types";
import { backgroundCommandLine, waitingOnWorkflow, type CommandLine } from "./workflows";
import { runningChildren } from "./child-sessions";
import { codexTaskText } from "./turn-upcast";
import { sessionTitle, stateOf } from "./format";
import { dots, lasted, moves, waitOf } from "./waits";

/** Live work, not a waiting label: summary counts win over omitted detail arrays. */
export interface BackgroundWork {
  tasks: number;
  subagents: number;
  workflows: number;
  workflow?: Workflow;
}

export function backgroundWork(session: Session | undefined): BackgroundWork | undefined {
  if (!session) return undefined;
  const background = session.background ?? [];
  const summary = typeof session.waiting === "boolean";
  const workflow = summary ? session.workflow_progress : session.workflows?.find((w) => w.running);
  const workflows = summary ? session.running_workflows ?? 0 : session.workflows?.filter((w) => w.running).length
    ?? background.filter((b) => b.kind === "workflow").length;
  const own = summary ? session.running_subagents ?? 0 : session.subagents?.filter((a) => a.running).length
    ?? background.filter((b) => b.kind === "agent").length;
  // its child sessions at work (#5120) are its subagents too; a parent may list the same ones as background
  // agents already, so the larger count stands rather than their sum
  const subagents = Math.max(own, runningChildren(session));
  // Old summaries expose only a raw background count, which may include workflows and agents. It cannot be split
  // reliably: retain a generic active-work line rather than invent an independent job count.
  const tasks = session.background_tasks_count ?? (summary ? 0
    : background.filter((b) => b.kind !== "workflow" && b.kind !== "agent").length);
  return tasks || subagents || workflows || session.background_working || (summary && session.background_tasks_count === undefined && (session.background_count ?? 0) > 0)
    ? { tasks, subagents, workflows, workflow } : undefined;
}

/** The hub says the agent's turn is over and a subagent it launched in the background still runs (#5030, cindy's
 *  background subtasks): the chat draws that turn finished (its summary folded, the subagent's card running inside it),
 *  and the chat's last line says what they do. A running workflow says so first (workflows.ts
 *  backgroundLine). */
export function waitingOnSubagents(s: Session | undefined, subagents: Subagent[] | undefined = s?.subagents): boolean {
  return Boolean(s?.background_working) && !waitingOnWorkflow(s) && (subagents ?? []).some((a) => a.running && a.background);
}

/** The helpers (subagents) at work, for the lines that say so. `done` and `failed` are the current turn's. */
export interface Helpers {
  running: number;
  done: number;
  failed: number;
  /** The running one that moved last: its title (never an id) and how many steps it took. */
  name?: string;
  steps?: number;
  /** When a running one last wrote anything (server time, ms). Absent when that is not known of each of them. */
  movedAt?: number;
  /** The Background tasks panel lists one of them; else `call` is the call that launched the one named,
   *  or `childSessionId` is the Model B folded child session to jump to in the chat. */
  listed: boolean;
  call?: string;
  childSessionId?: string;
}

const movedMs = (ts: string | undefined) => {
  const at = Date.parse(ts ?? "");
  return at > 0 ? at : undefined; // Go's zero time is no time
};

/** Undefined while none runs. A listed background agent counts when the session says nothing more of it,
 *  and Model B folded child sessions (Codex / live AGY) are included when provided. */
export function helpersAtWork(s: Session | undefined, turnStart?: string, children?: readonly Session[]): Helpers | undefined {
  const all = s?.subagents ?? [];
  const agents = (s?.background ?? []).filter((b) => b.kind === "agent");
  const known = new Set(all.map((a) => a.id));
  const knownSessions = new Set(all.map((a) => a.session_id));
  const live = all.filter((a) => a.running);
  const bare = agents.filter((b) => !known.has(b.id));
  const childSubs = (children ?? []).filter((c) =>
    !c.folded_as && !knownSessions.has(c.session_id) && (c.is_subagent || c.parent_session_id || c.parent_thread_id),
  );
  const liveChildren = childSubs.filter((c) => stateOf(c) === "working" || stateOf(c) === "needs_you" || Boolean(c.background_working));
  const running = live.length + bare.length + liveChildren.length;
  if (!running) return undefined;
  const since = movedMs(turnStart);
  const over = since === undefined ? [] : all.filter((a) => !a.running && (movedMs(a.updated_at ?? a.started_at) ?? 0) >= since);
  const overChildren = since === undefined ? [] : childSubs.filter((c) => !liveChildren.includes(c) && (movedMs(c.updated_at ?? c.started_at) ?? 0) >= since);
  const lead = live.reduce<Subagent | undefined>((best, a) => !best || (movedMs(a.updated_at) ?? 0) > (movedMs(best.updated_at) ?? 0) ? a : best, undefined);
  const leadChild = liveChildren.reduce<Session | undefined>((best, c) => !best || (movedMs(c.updated_at ?? c.started_at) ?? 0) > (movedMs(best.updated_at ?? best.started_at) ?? 0) ? c : best, undefined);
  const useChild = Boolean(leadChild && (!lead || (movedMs(leadChild.updated_at ?? leadChild.started_at) ?? 0) > (movedMs(lead.updated_at) ?? 0)));
  const moved = [...live.map((a) => movedMs(a.updated_at)), ...liveChildren.map((c) => movedMs(c.updated_at ?? c.started_at))];
  return {
    running,
    done: over.filter((a) => a.status !== "failed" && a.status !== "cancelled").length + overChildren.filter((c) => c.status !== "error").length,
    failed: over.filter((a) => a.status === "failed").length + overChildren.filter((c) => c.status === "error").length,
    name: useChild && leadChild ? codexTaskText(sessionTitle(leadChild)) : codexTaskText(lead ? lead.description : bare[0]?.description),
    steps: useChild ? undefined : lead?.steps,
    movedAt: !bare.length && moved.every((at) => at !== undefined) ? Math.max(...(moved as number[])) : undefined,
    listed: agents.length > 0,
    call: useChild ? undefined : lead?.tool_use_id,
    childSessionId: useChild ? leadChild?.session_id : undefined,
  };
}

/** How long without a word from any of them before the line says so. */
const QUIET_MS = 90_000;

/** "1 subagent · name · 23 steps", or several with how many are done and failed. `quiet`: nothing has been recorded
 *  for a while as of `now`; it is a statement about a time stamp, not a state. */
export function helpersWords(h: Helpers, now?: number): { text: string; quiet: boolean } {
  const total = h.running + h.done + h.failed;
  const silent = now !== undefined && h.movedAt !== undefined && now - h.movedAt > QUIET_MS ? now - h.movedAt : 0;
  const text = [
    t("lib-work-groups.helpers", { count: total }),
    ...(total === 1
      ? [h.name, h.steps ? t("lib-work-groups.helpers_steps", { count: h.steps }) : undefined]
      : [h.done ? t("lib-work-groups.helpers_done", { count: h.done }) : undefined,
        h.failed ? t("lib-work-groups.helpers_failed", { count: h.failed }) : undefined,
        h.name ? t("lib-work-groups.helpers_now", { name: h.name }) : undefined]),
    silent ? t("lib-work-groups.helpers_quiet", { m: Math.floor(silent / 60_000) }) : undefined,
  ].filter(Boolean).join(" · ");
  return { text, quiet: silent > 0 };
}

export type BackgroundTurnKind = "workflow" | "subtasks" | "waiting" | "command";

export interface BackgroundActivity {
  streaming: boolean;
  outgoing: boolean;
  awaiting: boolean;
}

/** The one background kind that represents an ended turn, in display priority order: its own work first, else that it waits and
 *  goes on by itself (the row's `wait`; a usage limit has its own banner). Null leaves the turn live. A
 *  command requires the hub's explicit background_working flag: a foreground turn, and an older hub without the flag,
 *  keep their old rendering even when background tasks are listed. */
export function backgroundTurn(s: Session | undefined, subagents: Subagent[] | undefined, activity: BackgroundActivity): { kind: BackgroundTurnKind; line?: CommandLine } | null {
  if (!s || activity.streaming || activity.outgoing || activity.awaiting) return null;
  if (waitingOnWorkflow(s)) return { kind: "workflow" };
  if (waitingOnSubagents(s, subagents)) return { kind: "subtasks" };
  const wait = waitOf(s);
  if (wait && wait.kind !== "model") return { kind: "waiting" };
  // Some runtimes list delegated work only as background agents / workflows, without the detail arrays above. Listed
  // agents after the turn are subtasks all the same; neither is a shell-command fallback, and a runtime that sends only
  // background_working still gets the label alone.
  if (s.background_working && !subagents?.length && s.background?.some((b) => b.kind === "agent")) return { kind: "subtasks" };
  if (s.background?.some((b) => b.kind === "agent" || b.kind === "workflow")) return null;
  const command = backgroundCommandLine(s);
  return command ? { kind: "command", line: command } : null;
}

/** What an Agent does this moment, and since when: the step it is at while its turn is open, else what it left running. A list's row
 *  knows only how many commands that is. */
export function doing(s: Session | undefined, step: string | undefined, now: number): string {
  if (!s) return step ?? "";
  if (stateOf(s) === "working" || !moves(s)) return step ? dots(step, step === s.activity?.trim() && lasted(s.activity_at, now)) : "";
  const { tasks = 0, subagents = 0, workflows = 0, workflow } = backgroundWork(s) ?? {}, command = s.background?.find((b) => b.kind === "shell");
  if (subagents) return t("lib-state-labels.moves_agents", { count: subagents });
  if (workflows) return dots(t("lib-state-labels.moves_workflow", { what: workflow?.name ?? "" }).trim(), lasted(workflow?.started_at, now));
  const what = (command?.description || command?.command)?.split("\n")[0]!.trim();
  return what ? dots(t("lib-state-labels.moves_command", { what }), lasted(command?.started_at, now)) : t("lib-state-labels.moves_commands", { count: Math.max(1, tasks) });
}
