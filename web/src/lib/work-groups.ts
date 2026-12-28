// An exchange as one continuous answer (Claude desktop's turn): the agent's words in the order it wrote them, and
// between them each stretch of other work (tool calls, thoughts with words, background notices, folded history) as
// one quiet collapsed row that says in words what was done and opens to its steps. Nothing is replaced as the run
// goes on; the turn's total time is said once, under its finished answer (SegmentView's reply bar).

import { workOperation } from "./work-operation";
import { currentLanguage, formatList, t } from "../i18n";
import { feedTaskPlan, processCardAction, reconcileDispatchSteps, workReceipt, workToolFailed, type ProcessCardAction, type WorkCallOutcomes } from "./work-actions";
import { workProcessAddress } from "./persona-action-cards";
import { isRecord, parseCallArgs, toolString } from "./persona-tool-address";
import { agentStatus, isNestedSubagentStep, nestedSubagentStatus, subagentFor } from "./tasks";
import type { Item, Subagent, TaskNote } from "./types";
import { isChildSessionStep } from "./child-cards";
import { wakeSummary } from "./tasks";
import { exchangeSteps, isGenericTaskUpdateLiteral, isGenericTaskUpdateText } from "./turn-segments";
import { stepPosition, type Segment, type Step } from "./timeline-types";
import { codexTaskName, codexTaskText, commandText, itemFacets } from "./turn-upcast";
import type { PlanEntry } from "./turn-model-wire";
import { isPlanEntry, type PlanSnapshot } from "./agent-plan";
import { describeTool } from "./tool-registry";
import { commandName } from "./command-name";
import { ownEntry, personaCall, personaTool, toolWords } from "./turn-labels";
import { stableValue } from "./stable-lines";

export type ToolStep = Extract<Step, { kind: "tool" }>;

export type AgentStatus = "running" | "completed" | "failed" | "stopped";

/** A stretch of work (`children` hold its steps), or a step in the open (words, a compaction, a visualization). */
export type WorkNode = WorkGroupNode | { kind: "step"; step: Step };

export interface WorkGroupNode {
  kind: "group";
  /** Its first real step's key (`work-…`): stable as the stretch grows and from live to done. */
  id: string;
  /** Its first step's seq: a stretch inside a fold the reader opened starts open. */
  seq?: number;
  children: WorkNode[];
  /** The stretch still going at the end of a live exchange: the exchange's one live indicator. */
  live: boolean;
  /** Where its live clock starts (ms): see liveSince. */
  startedAt?: number;
  /** How long it worked (ms), once it is over: the exchange's counted time from the words before it (or the exchange's
   *  start) to the words after it, so the clock that ran while it was live stops where it was. Absent without times. */
  ms?: number;
}

interface WorkGroupOptions {
  /** The agent is at work on this exchange: its tail stretch is the live one. */
  live: boolean;
  /** When the exchange began (your message): the live clock counts from there, or from the latest wake. */
  turnStart?: string;
  /** Live words are being written after the steps: the tail stretch is over. */
  streaming?: boolean;
  /** Place the native checklist where the exchange first wrote it. */
  agentPlan?: string;
}

/** History that was never loaded, or the agent idle in between: a step further than this after the work before it
 *  starts a new run of work, and the time between is not counted. */
const IDLE_GAP_MS = 30 * 60 * 1000;

const isCompactStep = (s: Step) => s.kind === "notice" && Boolean(s.item.compact);
/** A Codex visualize fragment is response content, like the words: it stands in the open where it was written. */
const isVisualizationStep = (s: Step) => s.kind === "visualization";

export const tsMs = (ts?: string): number | null => {
  const t = Date.parse(ts ?? "");
  return Number.isFinite(t) ? t : null;
};

function stepStart(s: Step): number | null {
  return tsMs(stepPosition(s).ts);
}

/** When a step was over: a tool at its result, folded work at its last step. */
function stepEnd(s: Step): number | null {
  const start = stepStart(s);
  let end: number | null = null;
  if (s.kind === "tool") end = tsMs(s.result?.ts);
  else if (s.kind === "fold") end = tsMs(s.item.fold?.until);
  if (start === null) return end;
  return end === null ? start : Math.max(start, end);
}

const isWords = (s: Step) => s.kind === "text" && Boolean(s.item.text?.trim());
/** The notice of the agent's own background work reporting back to it (AGENTS/protocol/protocol.md `wake`). */
const isWake = (s: Step) => s.kind === "notice" && Boolean(s.item.wake);
/** A generic "background task updated" pulse with no task detail of its own stays folded and never creates an empty row. */
const isGenericTaskUpdateStep = (s: Step) => {
  if (s.kind !== "notice") return false;
  const text = (s.item.text ?? "").trim();
  const isGenericUpdate = isGenericTaskUpdateLiteral(text) || (s.item.facets?.notice?.code === "task_update" && !text);
  if (!isGenericUpdate) return false;
  return !s.item.compact &&
    !s.item.model_refusal &&
    !s.item.facets?.plan &&
    !s.item.task?.title &&
    !s.item.task?.detail &&
    !s.item.task?.output_file &&
    !s.item.facets?.task?.title &&
    !s.item.facets?.task?.command &&
    !s.item.facets?.task?.output_file &&
    !s.item.facets?.subagent?.summary;
};

/** A thought without words (Claude Code writes most of them so) says nothing: it is no step of the work, so a turn of
 *  nothing else has no stretch and it never splits one (#5155). */
const isWordlessThought = (s: Step) => s.kind === "thinking" && !s.item.text?.trim();

/** What only the machine does (it loads tools, keeps a run's notes, holds a resource: PersonaTool.aside) is no step of the work: no row
 *  and no stretch tells it, live or done. One that failed is told, in words that say so. */
function isAside(s: Step): boolean {
  if (s.kind === "tool") return Boolean(callWork(s.use).aside) && !workToolFailed(s.result);
  const fold = s.kind === "fold" ? s.item.fold : undefined, names = fold?.tool_names ?? [];
  return Boolean(fold) && !fold!.errors && !fold!.thoughts && names.length > 0 && names.length < FOLD_TOOL_NAMES_MAX && names.every(asideByName);
}

/** The step a stretch is known by: its first real one, so a live stretch keeps its key as it grows and once it is
 *  done. A child session's card is not one: it comes in with the child's row, and the stretch keeps the key (and the
 *  reader's open state) it had without it. */
const anchorStep = (run: Step[]) => run.find((s) => s.kind !== "text" && s.kind !== "work_feed" && !isChildSessionStep(s)) ?? run.find((s) => s.kind !== "text") ?? run[0];

/** A stretch's key: its anchor's seq and block (a fold's is the seq of the first step it stands for, block 0). */
function anchorKey(run: Step[]): string {
  const first = anchorStep(run);
  const it = stepPosition(first);
  return `${it.seq}.${first.kind === "fold" ? 0 : (it.id.split("#")[1] ?? 0)}`;
}

function createGroup(run: Step[]): WorkGroupNode {
  const first = anchorStep(run);
  const start = stepStart(first);
  return {
    kind: "group",
    id: `work-${anchorKey(run)}`,
    seq: stepPosition(first).seq,
    children: run.map((step) => ({ kind: "step", step })),
    live: false,
    ...(start !== null ? { startedAt: start } : {}),
  };
}

/** Shell output already attached to a call need only appear there. A silent wake still starts a work clock. */
export function exchangeWorkSteps(segment: Segment, calls: ReadonlyMap<string, string>): Step[] {
  const steps = exchangeSteps(segment);
  const localCalls = new Set(steps.flatMap((step) => step.kind === "tool" && step.use.tool_use_id ? [step.use.tool_use_id] : []));
  if (!localCalls.size) return steps;
  return steps.flatMap((step): Step[] => {
    if (step.kind !== "notice" || (step.item.task?.kind ?? step.item.facets?.task?.kind) !== "shell") return [step];
    const call = calls.get(step.item.id);
    if (!call || !localCalls.has(call)) return [step];
    if (!step.item.wake) return [];
    const { facets } = step.item;
    const item = { ...step.item, text: "", task: undefined, facets: facets && { ...facets, task: undefined } };
    return [{ ...step, item }];
  });
}

/** What a runtime tells its model of a setting: the answer says itself which model wrote it (SegmentView). */
const isRemark = (s: Step) => s.kind === "notice" && ["model_switched", "mode_switched"].includes(s.item.facets?.notice?.code ?? "");

/** Drawn in the open, between two stretches of work. */
const standsAlone = (s: Step) => isWords(s) || isCompactStep(s) || isVisualizationStep(s);

/** One exchange's steps (its words among them, in order) as what the chat draws: every piece of words, compaction and
 *  visualization in the open where it was written, each maximal stretch of other steps between them one group. While
 *  the agent works, the tail stretch is live (nothing written after it). */
export function workBlocks(steps: Step[], opts: WorkGroupOptions): WorkNode[] {
  const out: WorkNode[] = [];
  const clock = workClock(opts.turnStart);
  let run: Step[] = [];
  // the exchange's counted time where the words before the current stretch began
  let mark = 0;
  const flush = () => {
    // a text without words is no boundary: it goes with the stretch around it, and alone it is drawn as nothing; a
    // wake or generic task update pulse alone is part of the answer, not a standalone empty row
    if (run.some((s) => s.kind !== "text" && !isWake(s) && !isGenericTaskUpdateStep(s))) {
      const group = createGroup(run);
      const ms = clock.read().ms;
      if (ms !== undefined && ms > mark) group.ms = ms - mark;
      out.push(group);
    }
    run = [];
  };
  for (const s of steps) {
    clock.add(s);
    if (opts.agentPlan !== undefined && (s.kind === "tool" || s.kind === "notice") && s.plan) {
      if (s.id === opts.agentPlan) {
        flush();
        mark = clock.read().ms ?? mark;
        out.push({ kind: "step", step: s });
      }
      continue;
    }
    if (isWordlessThought(s) || isRemark(s) || isAside(s)) continue;
    if (standsAlone(s)) {
      // the stretch before them worked until the next piece of the answer began
      flush();
      mark = clock.read().ms ?? mark;
      out.push({ kind: "step", step: s });
      continue;
    }
    run.push(s);
  }
  flush();
  const tail = out.at(-1);
  if (opts.live && !opts.streaming && tail?.kind === "group") {
    tail.live = true;
    const since = liveSince(steps, opts.turnStart, opts.agentPlan);
    if (since !== undefined) tail.startedAt = since;
  }
  return out;
}

/** A stretch told apart by what its steps are about. `of` names a step's part; one that names none is the last part's.
 *  Each part has the time its own steps took of the whole, and the one the latest step is in is the one at work. What a
 *  compact range holds is not known before it is opened: until then every part has it, and none a time. */
export function splitWork(g: WorkGroupNode, ids: readonly string[], of: (step: Step) => number, turnStart?: string): WorkGroupNode[] {
  if (ids.length === 1) return [g];
  const parts = ids.map((id): WorkGroupNode => ({ kind: "group", id, children: [], live: false }));
  const clock = workClock(turnStart), took = ids.map(() => 0);
  let at = ids.length - 1, counted = 0;
  for (const child of g.children) {
    if (child.kind === "step" && child.step.kind === "fold") {
      for (const part of parts) part.children.push(child);
      continue;
    }
    const part = child.kind === "step" ? of(child.step) : -1;
    at = part < 0 ? ids.length - 1 : part;
    parts[at].children.push(child);
    if (child.kind === "step") clock.add(child.step);
    const { ms = counted } = clock.read();
    took[at] += ms - counted;
    counted = ms;
  }
  if (g.live) Object.assign(parts[at], { live: true, startedAt: g.startedAt === undefined ? undefined : (clock.end() ?? g.startedAt) - took[at] });
  if (g.ms === undefined || g.children.some((child) => child.kind === "step" && child.step.kind === "fold")) return parts;
  took[at] += g.ms - counted;
  return parts.map((part, i) => part.children.length ? { ...part, ms: took[i] } : part);
}

const nodeKey = (node: WorkNode) => node.kind === "group" ? node.id : node.step.id;

/** `next`, with every node that says the same as `prev`'s kept as that object: workBlocks builds them afresh for each new
 *  step, and only the stretch it landed in has to draw again. */
export function shareNodes(prev: readonly WorkNode[], next: WorkNode[]): WorkNode[] {
  const before = new Map(prev.map((node) => [nodeKey(node), node]));
  return next.map((node) => {
    const old = before.get(nodeKey(node));
    if (node.kind !== "group" || old?.kind !== "group") return stableValue(old, node);
    const shared = { ...node, children: shareNodes(old.children, node.children) };
    return stableValue(old, shared);
  });
}

/** Where the clock of the work going on now starts (ms), so that it reads what the finished stretch will: at the words
 *  before it, or where the current run of work began when that is later (your message, a wake). */
export function liveSince(steps: Step[], turnStart?: string, agentPlan?: string): number | undefined {
  const clock = workClock(turnStart);
  let words: number | null = null;
  for (const s of steps) {
    clock.add(s);
    if (standsAlone(s) || s.id === agentPlan) words = clock.end();
  }
  const { since } = clock.read();
  return since === undefined ? undefined : Math.max(since, words ?? since);
}

/** The calls a live stretch's line can name, in order. */
export function namedCalls(g: WorkGroupNode): ToolStep[] {
  return g.children.flatMap((c) => c.kind === "step" && c.step.kind === "tool" ? [c.step] : []);
}

/** How long the exchange worked (`ms`) and where its current run of work began (`since`, ms): from your message, or
 *  its first step without one, to the latest end of any step. A wake (the agent's own background work reporting back
 *  to an idle agent) or a step more than IDLE_GAP_MS after the work before it starts a new run; the idle time before
 *  it is not counted. A compaction is not work. A live clock counting from `since` never shows more than `ms` grows to. */
export function workTime(steps: Step[], turnStart?: string): { ms?: number; since?: number } {
  const clock = workClock(turnStart);
  for (const s of steps) clock.add(s);
  return clock.read();
}

/** workTime counted step by step: what it reads after a step is the time worked up to that step. */
function workClock(turnStart?: string) {
  let total = 0;
  let start = tsMs(turnStart);
  let end: number | null = start;
  return {
    add(s: Step) {
      if (isCompactStep(s)) return;
      const at = stepStart(s);
      if (at !== null && end !== null && start !== null && (isWake(s) || at - end > IDLE_GAP_MS)) {
        total += end - start;
        start = at;
        end = at;
      }
      if (start === null) start = at;
      const e = stepEnd(s);
      if (e !== null) end = end === null ? e : Math.max(end, e);
    },
    /** The latest end of any step so far. */
    end: () => end,
    read(): { ms?: number; since?: number } {
      return start === null ? {} : { ms: total + Math.max(0, (end ?? start) - start), since: start };
    },
  };
}

export interface Todo {
  id?: string;
  content: string;
  status: "pending" | "in_progress" | "completed";
  activeForm?: string;
}

export function planTodos(s: ToolStep): Todo[] {
  const plan = s.result?.facets?.plan ?? s.use.facets?.plan;
  return Array.isArray(plan?.entries) ? planEntriesToTodos(plan.entries) : [];
}

function planEntriesToTodos(entries: PlanEntry[]): Todo[] {
  return entries.flatMap((entry): Todo[] => {
    if (!isPlanEntry(entry) || !entry.title || entry.status === "cancelled") return [];
    const status = entry.status === "in_progress" ? "in_progress"
      : entry.status === "completed" || entry.status === "skipped" ? "completed" : "pending";
    return [{ ...(entry.id ? { id: entry.id } : {}), content: entry.title, status, activeForm: entry.active_form }];
  });
}

/** The first accepted call anchors the card, and the last accepted result supplies its list. */
export function agentPlanCard(steps: Step[]): { id: string; todos: Todo[] } | undefined {
  let id: string | undefined;
  let latest: PlanSnapshot | undefined;
  for (const step of steps) {
    const snapshot = step.kind === "tool" || step.kind === "notice" ? step.plan?.snapshot : undefined;
    if (!snapshot) continue;
    id ??= step.id;
    if (!latest || snapshot.order >= latest.order) latest = snapshot;
  }
  if (!id || !latest) return;
  return { id, todos: planEntriesToTodos(latest.entries) };
}

/** done / total, the current step (in progress, else the next pending, else the last), and its 1-based number. */
export function planProgress(todos: Todo[]): { done: number; total: number; current: string; step: number; allDone: boolean } {
  const done = todos.filter((t) => t.status === "completed").length;
  const total = todos.length;
  const active = todos.findIndex((t) => t.status === "in_progress");
  const pending = todos.findIndex((t) => t.status === "pending");
  const idx = active >= 0 ? active : pending >= 0 ? pending : Math.max(0, total - 1);
  const allDone = total > 0 && done >= total;
  return { done, total, current: todos[idx]?.content ?? "", step: allDone ? total : idx + 1, allDone };
}

// ── what a group says and shows ──

/** The groups holding the tool call `call` (its tool_use_id), outer first, down to the one it sits in: what opens to
 *  bring it into view (a background task's "Jump to the step that started it", iOS ChatView.jumpToCall). Empty: it is in the open; null:
 *  not among these nodes. */
export function groupsHolding(nodes: WorkNode[], call: string): string[] | null {
  for (const n of nodes) {
    if (n.kind === "step") {
      const id = n.step.kind === "child_session" ? n.step.id : n.step.kind === "tool" ? n.step.use.tool_use_id : undefined;
      if (id === call) return [];
      continue;
    }
    const inner = groupsHolding(n.children, call);
    if (inner) return [n.id, ...inner];
  }
  return null;
}

/** Every nonempty stretch can be inspected, even a single running tool call. */
export const groupOpens = (g: WorkGroupNode): boolean => g.children.length > 0;

/** A Persona conversation ("assistant") or an Agent's: what a finished exchange adds under its answer differs (its
 *  changed files), never how its work is drawn. */
export type WorkLineStyle = "agents" | "assistant";
export const workLineStyle = (persona: boolean): WorkLineStyle => (persona ? "assistant" : "agents");

/** cindy's formatSessionDuration: under an hour `6s`, `1m 5s`, `2m` (the same in every language's catalog; at least a
 *  second); from an hour the language's form, always with the minutes ("1h 0m", "1 小时 0 分", "1時間0分"; "1d 2h 5m").
 *  `opts` are cindy's formatDuration options. */
export function workDuration(msValue: number, opts: { minimumSeconds?: number; alwaysShowRemainder?: boolean } = {}): string {
  const total = Math.max(opts.minimumSeconds ?? 1, Math.round((Number.isFinite(msValue) ? msValue : 0) / 1000));
  if (total < 60) return t("lib-work-groups.dur_seconds", { s: total });
  if (total >= 3600) {
    const d = Math.floor(total / 86_400);
    const h = Math.floor((total % 86_400) / 3600);
    const m = Math.floor((total % 3600) / 60);
    return d > 0 ? t("lib-work-groups.dur_days_hours_minutes", { d, h, m }) : t("lib-work-groups.dur_hours_minutes", { h, m });
  }
  const m = Math.floor(total / 60);
  const s = total % 60;
  return s || opts.alwaysShowRemainder ? t("lib-work-groups.dur_minutes_seconds", { m, s }) : t("lib-work-groups.dur_minutes", { m });
}

/** A tool call's own elapsed time, from its call timestamp to its result's (#8163). Both are transcript timestamps
 *  rather than provider-recorded timing; null when either is missing or unparseable, or the result predates the call. */
export function toolDurationMs(s: ToolStep): number | null {
  const reported = s.result?.outcome?.duration_ms;
  if (typeof reported === "number" && Number.isFinite(reported) && reported >= 0) return reported;
  const start = tsMs(s.use.ts);
  const end = tsMs(s.result?.ts);
  return start !== null && end !== null && end >= start ? end - start : null;
}

/** Only reliable spans of at least 30 seconds warrant an action-row duration; unfinished calls do not guess. */
export function toolDurationLabel(s: ToolStep): string | null {
  const ms = toolDurationMs(s);
  if (ms === null) return null;
  if (s.result?.outcome?.duration_ms === ms) {
    return ms < 1000 ? t("lib-work-groups.dur_milliseconds", { ms }) : workDuration(ms);
  }
  return ms >= 30_000 ? workDuration(ms) : null;
}

/** How many tool calls a stretch made, whatever agent made them: each call once, what its compact ranges stand for,
 *  and the calls of the stretches nested in it. */
export function toolCalls(g: WorkGroupNode): number {
  const seen = new Set<string>();
  let calls = 0;
  const count = (node: WorkNode) => {
    if (node.kind === "group") return node.children.forEach(count);
    const { step } = node;
    if (step.kind === "fold") calls += step.item.fold?.tools ?? 0;
    else if (step.kind === "tool") {
      const id = step.use.tool_use_id || step.use.id;
      if (!seen.has(id)) calls++;
      seen.add(id);
    }
  };
  g.children.forEach(count);
  return calls;
}

/** What a stretch did, by kind, in the order it first did each (Codex's "Read files, ran commands"): reading and
 *  searching, commands, edits, the web, other agents, the plan; what it did with Persona's own tools (PERSONA_TOOLS),
 *  where `x` is a look and `x_…` something done to it; any other tool. */
const ACTIVITIES = [
  "read", "run", "edit", "web", "agent", "plan", "agents", "agents_change", "tasks", "tasks_review", "tasks_change", "asked", "report",
  "knowledge", "knowledge_change", "settings", "settings_change", "computers", "chat", "chat_change", "tool",
] as const;
export type Activity = (typeof ACTIVITIES)[number];

// a background command's output read or its stop (TaskOutput, TaskStop: the "task" kind) is running commands
const ACTIVITY: Record<string, Activity> = {
  read: "read", search: "read", execute: "run", task: "run", edit: "edit", write: "edit", delete: "edit", move: "edit",
  fetch: "web", web_search: "web", agent: "agent", workflow: "agent", plan: "plan",
};

/** At most this many tool names come with a compact range (proto.FoldToolNamesMax). */
const FOLD_TOOL_NAMES_MAX = 10;

/** What a stretch's line can say of a call: the kind of work it did, else its verb (PersonaTool). An aside is told only where it
 *  failed, and its verb says that. */
interface CallWork {
  did?: Activity;
  verb: string;
  aside?: boolean;
}

function toolWork(own: ReturnType<typeof personaTool>, name: string, kind: string): CallWork {
  if (own) return { did: own.did, verb: t(`lib-turns.${own.verb}`), aside: own.aside };
  const verb = toolWords(name, kind);
  return name === "ToolSearch" ? { verb, aside: true } : { did: ownEntry(ACTIVITY, kind) ?? "tool", verb };
}

const callWork = (use: Item): CallWork => toolWork(personaCall(use)?.tool, use.tool_name ?? "", itemFacets(use).tool?.kind ?? describeTool(use.tool_name ?? "").kind);
/** An aside for sure, by its name alone: what was called through a wrapper (persona_call) its name does not say. */
const asideByName = (name: string): boolean => name === "ToolSearch" || Boolean(personaTool(name)?.aside && !personaTool(name)?.wraps);
/** As far as a tool's name says. */
const namedWork = (name: string, kind = describeTool(name).kind): CallWork => toolWork(personaTool(name), name, kind);

/** Whether a call did what it is for. One refused before it ran did not, nor did one of Persona's that failed; a command
 *  that failed still ran. */
function callDone({ use, result }: ToolStep): boolean {
  return !refused(result?.outcome?.status) && !(personaCall(use) && workToolFailed(result));
}
const refused = (status?: string) => status === "denied" || status === "blocked";

function collectGroupSteps(g: WorkGroupNode): Step[] {
  const out: Step[] = [];
  const walk = (node: WorkNode) => {
    if (node.kind === "group") node.children.forEach(walk);
    else out.push(node.step);
  };
  g.children.forEach(walk);
  return out;
}

export function nodeHasStepId(node: WorkNode, ids: ReadonlySet<string>): boolean {
  if (!ids.size) return false;
  if (node.kind === "step") return ids.has(node.step.id);
  return node.children.some((child) => nodeHasStepId(child, ids));
}

/** A call that launched a subagent, and not a later word to one (wait, send, close). */
export function isSubagentCall(step: Step): step is ToolStep {
  if (step.kind !== "tool") return false;
  const relation = step.use.facets?.subagent?.relation;
  return relation ? relation === "spawn" : itemFacets(step.use).tool?.kind === "agent";
}

function subagentName(step: ToolStep): string | undefined {
  const input = step.use.tool_input ?? {};
  return [step.use.facets?.subagent?.name, input.description, codexTaskName(input.task_name), input.nickname, input.name]
    .map(codexTaskText).find(Boolean);
}

/** The exchange's subagent calls that failed, by step id. */
export function failedSubagentSteps(steps: readonly Step[], all: Subagent[], notes: ReadonlyMap<string, TaskNote[]>): string[] {
  return steps.filter(isSubagentCall).filter((step) => {
    const meta = subagentFor(all, step.use);
    const status = isNestedSubagentStep(step) ? nestedSubagentStatus(meta)
      : agentStatus(step.result, meta, false, notes.get(step.use.tool_use_id ?? ""));
    return status === "failed";
  }).map((step) => step.id);
}

/** The to-dos a dispatch names: its call's task titles, a plan feed's, else the Agent session its receipt names. */
function dispatchNames(step: Step): string[] {
  const feed = step.kind === "work_feed" ? step.feed : step.kind === "tool" ? step.workFeed : undefined;
  let tasks: unknown[] = (feed && feedTaskPlan(feed)?.tasks) ?? [];
  let fallback: string | undefined;
  if (!tasks.length && step.kind === "tool") {
    const call = workProcessAddress(step.use);
    const args = parseCallArgs(call?.args);
    tasks = Array.isArray(args?.tasks) ? args.tasks : [args?.task];
    const receipt = workReceipt(step, call);
    if (receipt?.kind === "send") fallback = receipt.title;
  }
  const names = tasks.map((task) => (isRecord(task) ? toolString(task.title) : "")).filter(Boolean);
  return names.length ? names : fallback ? [fallback] : [];
}

type LineKind = Activity | ProcessCardAction;

/** What a stretch's line has to say, each thing once: the kinds of work it did and how often, in the order it first did
 *  each; the tasks it handed out, by name; the verbs of what no kind stands for; and the kind its mark is of. */
function groupWork(g: WorkGroupNode, healedIds: ReadonlySet<string>): { kinds: Map<LineKind, number>; dispatched: string[]; verbs: string[]; lead?: LineKind } {
  const operations = new Set<string>();
  const kinds = new Map<LineKind, number>();
  const dispatched: string[] = [];
  const verbs = new Set<string>(), asides = new Set<string>(), undone = new Map<string, Activity | undefined>();
  const add = (kind: LineKind, count = 1) => kinds.set(kind, (kinds.get(kind) ?? 0) + count);
  const say = ({ did, verb, aside }: CallWork) => did ? add(did) : aside || verbs.add(verb);
  const visit = (node: WorkNode) => {
    if (node.kind === "group") return node.children.forEach(visit);
    const { step } = node;
    if (healedIds.has(step.id)) return;
    const action = processCardAction(step);
    if (action) {
      const id = step.kind === "tool" ? step.use.tool_use_id || step.id : step.id;
      if (operations.has(id)) return;
      operations.add(id);
      add(action.kind, action.count);
      if (action.kind === "dispatch") dispatched.push(...dispatchNames(step));
    } else if (step.kind === "fold") {
      // a compact range names the tools it called, each once in the order first called (proto.Fold.ToolNames). A list at
      // its cap may leave later ones out, and an older node sends none: then what it read and edited and its last
      // step's kind (a thought is no tool) say more, calls it names nothing of being tools. An older producer's range
      // says neither: the heading counts the calls instead.
      const fold = step.item.fold;
      const names = fold?.tool_names ?? [];
      names.forEach((name) => say(namedWork(name)));
      if (names.length && names.length < FOLD_TOOL_NAMES_MAX) return;
      const activity = fold?.activity;
      if (!activity) return;
      if (activity.read_files) add("read");
      if (activity.edited_files) add("edit");
      const latest = activity.latest;
      if (latest && latest.kind !== "thinking") say(namedWork(latest.tool ?? "", latest.kind));
      else if (!names.length && fold?.tools && !activity.read_files && !activity.edited_files) add("tool");
    } else if (step.kind === "tool") {
      const work = callWork(step.use);
      if (work.aside) asides.add(work.verb);
      else if (callDone(step)) say(work);
      else undone.set(work.verb, work.did);
    }
  };
  g.children.forEach(visit);
  // one thing is said once: a look at it goes without saying beside what was done to it
  const all = [...kinds.keys()];
  for (const kind of all) if (isActivity(kind) && all.some((other) => other.startsWith(`${kind}_`))) kinds.delete(kind);
  const lead = kinds.has("dispatch_failed") ? "dispatch_failed" : kinds.keys().next().value;
  if (kinds.size || verbs.size) return { kinds, dispatched, verbs: [...verbs], lead };
  // a stretch that got nothing done says what it tried, else which of the machine's own steps failed
  if (undone.size) return { kinds, dispatched, verbs: [[...[...undone.keys()].slice(0, HEADING_KINDS), t("lib-work-groups.not_done")].join(" · ")], lead: undone.values().next().value };
  return { kinds, dispatched, verbs: [...asides] };
}

const isActivity = (kind: string): kind is Activity => (ACTIVITIES as readonly string[]).includes(kind);

/** The kinds in words as one phrase that starts a line ("Read files and ran commands"); a Latin word the list's
 *  joiner follows keeps its space before Chinese ("交给了子 Agent 和运行了命令"), as the catalog writes them. */
function activityList(parts: string[]): string {
  if (!parts.length) return "";
  const phrase = formatList(parts).replace(/([A-Za-z0-9])(?=[\u3400-\u9fff])/g, "$1 ").replace(/([\u3400-\u9fff])(?=\d)/g, "$1 ");
  return phrase.charAt(0).toLocaleUpperCase(currentLanguage()) + phrase.slice(1);
}

/** A stretch's row in words, the same for every agent: what it did by kind, live or not (while it is the exchange's
 *  live indicator its spinner says it is at it, as Codex's); else how many calls it made; a stretch without any tool
 *  says its background task's notice or that it thought, else that it is work. Never that it is working (the spinner
 *  says that), never which files or steps (opening it shows them), never how long (the row's clock says that). */
export function groupHeading(g: WorkGroupNode): string {
  return groupSummary(g).heading;
}

/** A heading names this many kinds of doing at the most: the ones there were most of, in the order they were first done. */
const HEADING_KINDS = 3;
/** At most this many names in a heading; the rest are a number. */
const HEADING_NAMES = 3;

/** "Dispatched · name", or "Dispatched 3 · a, b, c"; undefined when none is known. */
function dispatchHeading(count: number, names: string[]): string | undefined {
  if (!names.length) return undefined;
  if (count === 1) return t("lib-work-groups.dispatch_name", { name: names[0] });
  const shown = names.slice(0, HEADING_NAMES);
  const list = [shown.join(t("lib-work-groups.names_separator")), count > shown.length ? `+${count - shown.length}` : ""].filter(Boolean).join(" ");
  return t("lib-work-groups.dispatch_names", { count, names: list });
}

/** One subagent by its name, several by their number, and how many of them failed; undefined for a single one without a
 *  name that did not fail. `children`: those that have a conversation of their own and no call here. */
function subagentHeading(calls: ToolStep[], children: number, failed: number): string | undefined {
  const count = calls.length + children;
  if (!count) return undefined;
  const name = count === 1 ? calls[0] && subagentName(calls[0]) : undefined;
  const who = count > 1 || children ? t("lib-work-groups.helpers", { count })
    : name ? t("lib-work-groups.subagent_named", { name }) : failed ? t("lib-work-groups.helpers", { count: 1 }) : undefined;
  if (!who || !failed) return who;
  return `${who} · ${count === 1 ? t("lib-work-groups.subagent_failed") : t("lib-work-groups.helpers_failed", { count: failed })}`;
}

/** The to-dos this stretch handed out, each once in the order they were, from its calls' receipts; a dispatch that was
 *  refused, or has no receipt yet, names none. */
export interface DispatchedTask { id: string; title?: string; plan?: string; /** The call that did, once nothing is left to say of it: it arrived and waits for nobody. */ step?: string }

export function dispatchedTasks(g: WorkGroupNode, healedIds: ReadonlySet<string> = new Set()): DispatchedTask[] {
  const out = new Map<string, DispatchedTask>();
  for (const step of collectGroupSteps(g)) {
    if (healedIds.has(step.id)) continue;
    const operation = workOperation(step);
    if (operation?.kind !== "task_dispatch" || operation.outcome === "failed") continue;
    const titles = dispatchNames(step);
    const settled = (operation.outcome === "accepted" || operation.outcome === "delivered" || operation.outcome === "visible") &&
      !(operation.card === "collaboration" && operation.call.kind === "send" && operation.call.queuedBehind);
    operation.todoIds.forEach((id, i) => {
      if (!out.has(id)) out.set(id, { id, title: titles.length === operation.todoIds.length ? titles[i] : undefined, plan: operation.planId, step: settled ? step.id : undefined });
    });
  }
  return [...out.values()];
}

/** `outcomes`: what became of the agent_send and task_plan calls of the turn the stretch is in (reconcileDispatchSteps
 *  over the exchange's steps), so a retry in a later stretch heals a failure in this one; a stretch on its own is its
 *  own turn. The failures a retry healed are left out of what it says and counts. `failedAgents`: the turn's failed
 *  subagent calls (failedSubagentSteps). `listed`: the tasks it handed out stand under it by name, so it only counts them. */
export function groupSummary(g: WorkGroupNode, outcomes: WorkCallOutcomes = reconcileDispatchSteps(collectGroupSteps(g)), failedAgents: readonly string[] = [], listed = false) {
  const { healedIds } = outcomes;
  const steps = collectGroupSteps(g);
  const unresolvedIds = new Set(steps.flatMap((step) => outcomes.unresolvedIds.has(step.id) || failedAgents.includes(step.id) ? [step.id] : []));
  const { kinds: work, dispatched, verbs, lead: tried } = groupWork(g, healedIds);
  const calls = callsPhrase(g);
  // a kind that can name its subject says it first, after a dispatch that was not sent; the rest follow as one phrase
  const agents = [...new Map(steps.filter(isSubagentCall).map((step) => [step.use.facets?.subagent?.id ?? step.use.tool_use_id ?? step.id, step])).values()];
  const agentFailures = agents.filter((step) => failedAgents.includes(step.id)).length;
  const children = g.children.filter((child) => child.kind === "step" && isChildSessionStep(child.step)).length;
  const named = new Map<LineKind, string | undefined>([
    ["dispatch", listed ? undefined : dispatchHeading(work.get("dispatch") ?? 0, dispatched)],
    ["agent", subagentHeading(agents, children, agentFailures)],
  ]);
  const say = (kinds: LineKind[]) => activityList(kinds.map((kind) => t(`lib-work-groups.activity_${kind}`, { count: work.get(kind)! })));
  const kinds = [...work.keys(), ...(children && !work.has("agent") ? ["agent" as const] : [])];
  const subjects = kinds.flatMap((kind) => named.get(kind) ?? []);
  // what failed, and what has a name, is said whatever else was done
  const kept = kinds.filter((kind) => kind.endsWith("_failed") || named.get(kind));
  const most = kinds.filter((kind) => !kept.includes(kind)).sort((a, b) => work.get(b)! - work.get(a)!).slice(0, Math.max(0, HEADING_KINDS - kept.length));
  const told = kinds.filter((kind) => kept.includes(kind) || most.includes(kind)), rest = told.filter((kind) => !named.get(kind));
  const lead = told.find((kind) => kind === "dispatch_failed") ?? told[0] ?? tried;
  // a dispatch that was not sent comes first, so that it is never cut, and apart from what was done
  const said = [say(rest.filter((kind) => kind === "dispatch_failed")), ...subjects, say(rest.filter((kind) => kind !== "dispatch_failed")), ...verbs.slice(0, Math.max(0, HEADING_KINDS - told.length))];
  const heading = said.filter(Boolean).join(" · ") || calls || quietSummary(g) || t("lib-work-groups.work");
  return {
    heading,
    /** The tasks it handed out alone: all that a line with a name of its own says of its work. */
    handedOut: named.get("dispatch") ?? (work.has("dispatch") ? say(["dispatch"]) : undefined),
    calls,
    outcomes,
    unresolvedIds,
    unresolvedFailures: unresolvedIds.size,
    lead: agentFailures
      ? "warning" as const
      : lead
        ? isActivity(lead)
          ? lead
          : lead === "dispatch_failed"
            ? "warning" as const
            : lead === "schedule" || lead === "cancel"
              ? "schedule" as const
              : "agent" as const
        : children
          ? "agent" as const
          : calls
            ? "tool" as const
            : undefined,
  };
}

/** Whether a call ran a command. */
export const isCommandCall = (use: Item): boolean => itemFacets(use).tool?.kind === "execute";
/** A command call by its name ("npm test"); "" for a command that has none (command-name.ts). */
export const commandCallName = (use: Item): string => commandName(commandText(use.tool_input ?? {}));

/** What the finished line of a stretch whose only call ran a command says on an Agent's page: that command by its name, and
 *  the time that call took. The same while the page has the call and once it has a compact range alone. Undefined for any
 *  other stretch: that line says the kinds of work and the time they took. */
export function onlyCommand(g: WorkGroupNode): { words: string; ms?: number } | undefined {
  if (toolCalls(g) !== 1) return;
  const step = collectGroupSteps(g).find((s) => s.kind === "tool" || (s.kind === "fold" && Boolean(s.item.fold?.tools)));
  const ran = step?.kind === "fold" ? step.item.fold?.command
    : step?.kind === "tool" && isCommandCall(step.use) ? { line: commandText(step.use.tool_input ?? {}), status: step.result?.outcome?.status, duration_ms: toolDurationMs(step) ?? undefined }
      : undefined;
  const name = ran && commandName(ran.line);
  return name ? { words: refused(ran.status) ? `${name} · ${t("lib-work-groups.not_done")}` : name, ms: ran.duration_ms } : undefined;
}

/** How many calls a stretch made, in words ("3 tool calls"; "" for none): its hover title, and its heading where it
 *  can say nothing of what they did (an older producer's compact range). */
export function callsPhrase(g: WorkGroupNode): string {
  const calls = toolCalls(g);
  return calls ? t("lib-work-groups.tool_calls", { count: calls }) : "";
}

/** A stretch without tool calls: its first notice in one line (a background task's or a failure, never a wake's or a
 *  runtime's remark to its model: those are no news to the reader), else that it thought (in the open or in a compact
 *  range). */
function quietSummary(g: WorkGroupNode): string {
  const steps = g.children.flatMap((c) => (c.kind === "step" ? [c.step] : []));
  for (const s of steps) {
    if (s.kind !== "notice" || isWake(s) || isGenericTaskUpdateStep(s) || !s.item.task && s.item.facets?.notice?.severity === "info") continue;
    const text = (s.item.task ? wakeSummary(s.item).text : s.item.text?.split("\n")[0]?.trim()) ?? "";
    if (text && !isGenericTaskUpdateText(text)) return text;
  }
  return steps.some((s) => s.kind === "thinking" || (s.kind === "fold" && Boolean(s.item.fold?.thoughts))) ? t("lib-work-groups.thought") : "";
}
