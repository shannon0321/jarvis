import { drawnFeed, mergeInto } from "./feed-content";
import { conversationDeletionScope, deletedConversationID, onConversationDeleted } from "./conversation-deleted";
// Tasks dispatched from an assistant conversation (iOS TasksStore / Shared/Tasks.swift): the plans,
// each conversation's feed (what the hub inserted into it), where those go among the chat's lines, the day lines and
// the quick results. A task is a todo whose `origin` is the conversation; its state is the todo's (lib/todos.ts).
import { useSyncExternalStore } from "react";
import { api, ApiError, credentialOwner, enc, HubTimeoutError, isAbort, isTransient, onCredentialChange } from "./api";
import { getState, onHubEvent, todosPushed } from "./store";
import { applySnapshot } from "./assistant-views";
import { readFeedCache } from "./feed-cache";
import { readFeedPages, type FeedContinuation } from "./feed-reader";
import { decodeFeedEvent, decodePlanEvent } from "./feed-wire";
import { ReadRetry, retryableRead } from "./read-retry";
import { isResumed } from "./reconnect";
import type { TaskBrief } from "./brief";
import { todoLaunchState, type Todo, type TodoAsk } from "./todos";
import { BUILTIN_MANAGER, conversationManager, defaultManager, itemHeaders, managerHeaderFor, noteConversation } from "./manager-choice";
import { boolean, id, number, oneOf, record, shape, string } from "./wire-guards";

export type TaskWorkspace = "new" | "none" | { existing: string } | { new: { branch?: string } }
  | { backend: { operation_id: string; host?: string } }
  | { container: { selected_repo_ids?: string[]; operation_id?: string; host?: string } };
interface TaskWorkspaceResolved { machine: string; path: string; branch?: string; workspace_id?: string; created?: boolean }

export interface PlanTask {
  title: string;
  prompt: string;
  machine: string;
  cwd: string;
  workspace?: TaskWorkspace;
  workspace_resolved?: TaskWorkspaceResolved;
  launcher?: string;
  model?: string;
  /** An Agent preset (#2225): a tier of the model profile in use, resolved when the task starts. */
  tier?: string;
  permission?: string;
  /** The agent starts with Claude Code's ultracode on (#12). On start, `true` / `false` overrides it; left out, the hub keeps the assistant's choice. */
  ultracode?: boolean;
  /** Per-task supervisor override: false keeps review in Main; true attaches a Supervisor Agent; absent follows the global setting. */
  auto_supervisor?: boolean;
  /** The reasoning effort the assistant chose for its Agent (task_plan's `effort`); absent: the launcher's default. */
  effort?: string;
  /** The to-do the task runs on; cleared on an older plan once a later one continues that to-do (#11854). */
  todo_id?: string;
  started_agents?: { machine_id: string; session_id: string }[];
  /** How the Agent task_plan's `agent` named came to the task: "active" (it was running) or "resumed"; absent for a new one. */
  wake?: string;
  /** Why it takes a new Agent although somebody knows the subject, in the assistant's words. */
  new_agent?: string;
  /** The to-do this task runs on instead of a new one (task_plan's `todo_id`, kept as `reuse_todo`): stays when `todo_id` is cleared. */
  reuse_todo?: string;
  related_to?: string[];
  after?: string[];
  queue?: { claimed?: boolean; blockers?: string[] };
  error?: string;
  /** The failed start's coded refusal and its details (as a session's start_error_code / start_error_args). */
  error_code?: string;
  error_args?: Record<string, string>;
  /** Its launcher could not start on that computer: the others there a Retry may start it with, the first suggested
   *  (#10365, "Use … instead"). The hub's; absent from an older hub and for any other failure. */
  retry_with?: string[];
  /** The brief the task will be held to (#3822, lib/brief.ts). */
  brief?: TaskBrief;
}

export interface TaskPlan {
  space?: string;
  /** Client-side ownership, captured from the response or event envelope. */
  manager?: string;
  id: string;
  conversation: string;
  tasks: PlanTask[];
  state: "started" | "dismissed";
  created_at?: string;
}

type FeedKind = "plan" | "task" | "answered" | "receipt" | "routed" | "review" | "report" | "notice" | "brief" | "rule" | "memory";

export interface FeedItem {
  after_seq?: number;
  id: string;
  conversation: string;
  at: string;
  kind: FeedKind;
  ref?: string;
  body?: Record<string, unknown>;
}

/** `brief`: the fixed part of a morning or evening run (AGENTS/protocol/protocol.md), as the hub worked it out when the run started. */
export interface BriefRow {
  /** The card (waiting), the to-do (accept). */
  id: string;
  title: string;
  detail?: string;
  from?: string;
  link?: string;
  waited_s: number;
  nudged?: boolean;
  /** accept: when the round's "Please verify" ask was made (with or without a Lark card); the Accept button sends it back. */
  asked_at?: string;
  /** accept: the verdict line, word for word as the Lark card says it (#1226), in the bot's language; a hub from before leaves it out. */
  verdict?: string;
  /** accept: a conclusion's verdict (left out for a deployed task); decide waits for the user's decision, and Accept takes `recommend`. */
  outcome?: TodoAsk["outcome"];
  recommend?: string;
  /** waiting, later: the chat the card or the question came from (#2320), which Open opens in the app (#12055); a hub from
   *  before leaves them out, and Open is then the row's `link`. */
  machine_id?: string;
  session_id?: string;
}

/** What a `BriefRow` field says when it is text: the value if it is a string, nothing otherwise. The rows come off the
 *  wire and out of to-dos whose own `ask.from` is an object (`TodoAsk["from"]`), so a field typed `string` is not
 *  proof the value is one: drawn into a line it would read `[object Object]`. */
function text(v: unknown): string | undefined {
  return typeof v === "string" && v ? v : undefined;
}

/** A row as drawn: only the fields it has, each of the type it is declared with. A field of another type is dropped. */
function briefRow(raw: unknown): BriefRow | undefined {
  if (!record(raw)) return undefined;
  const r = raw;
  const id = text(r.id);
  if (!id) return undefined;
  const row: BriefRow = { id, title: text(r.title) ?? "", waited_s: typeof r.waited_s === "number" && Number.isFinite(r.waited_s) ? r.waited_s : 0 };
  for (const key of ["detail", "from", "link", "asked_at", "verdict", "recommend", "machine_id", "session_id"] as const) {
    const v = text(r[key]);
    if (v) row[key] = v;
  }
  if (r.nudged === true) row.nudged = true;
  const outcome = text(r.outcome);
  if (outcome) row.outcome = outcome;
  return row;
}

/** The accept row of a to-do's open ask, as its Needs you card draws it. Built field by field, never from the ask
 *  itself: `ask.from` is an object (where the task came from), `BriefRow.from` is the name of who asked. */
export function askRow(todo: Pick<Todo, "id" | "title">, ask: TodoAsk, now = Date.now()): BriefRow {
  return { id: todo.id, title: todo.title, waited_s: Math.max(0, (now - Date.parse(ask.asked_at)) / 1000), outcome: ask.outcome, verdict: ask.verdict, recommend: ask.recommend, asked_at: ask.asked_at };
}

export interface BriefFailed {
  kind: "task" | "routine";
  id: string;
  title: string;
  at: string;
  why?: string;
  skipped?: boolean;
}

/** How one thing that did not go through ended, in the brief: did not start, run failed, skipped. */
export function failedKey(x: BriefFailed): string {
  if (x.kind === "routine") return x.skipped ? "assistant-brief.failed_skipped" : "assistant-brief.failed_run";
  return "assistant-brief.failed_task";
}

/** A finished task that is not live: the brief asks once, ship it or leave it. */
export interface BriefUnshipped {
  id: string;
  title: string;
  state: "pr" | "merged" | "off";
  pr_url?: string;
  /** When the task closed. */
  at: string;
}

export interface BriefBody {
  title: string;
  at: string;
  hours: number;
  waiting_unknown?: boolean;
  waiting: BriefRow[];
  failed: BriefFailed[];
  failed_total: number;
  done: { id: string; title: string; at: string }[];
  done_total: number;
  accept: BriefRow[];
  /** A hub from before leaves the list out. */
  unshipped: BriefUnshipped[];
  unshipped_total: number;
  /** Questions Agents left to wait for a briefing, the oldest first (`id` is the one the Handled button sends). A hub that does not know them leaves the list out. */
  later: BriefRow[];
  later_total: number;
  progress: { id: string; title: string; stage?: string; stage_kind?: Todo["stage_kind"] }[];
  progress_total: number;
}

const briefFailed = shape<BriefFailed>({ kind: oneOf("task", "routine"), id, title: string, at: string }, {
  why: string, skipped: boolean,
});
const briefDone = shape<BriefBody["done"][number]>({ id, title: string, at: string });
const briefUnshipped = shape<BriefUnshipped>({ id, title: string, state: oneOf("pr", "merged", "off"), at: string }, { pr_url: string });
const briefProgress = shape<BriefBody["progress"][number]>({ id, title: string }, { stage: string, stage_kind: string });

/** A `brief` item's body, every list a list (a hub that left one out, or an item that is not one, gives nothing to draw). */
export function briefBody(it: FeedItem): BriefBody | undefined {
  const b = it.kind === "brief" ? it.body : undefined;
  if (!b) return undefined;
  const list = (v: unknown): unknown[] => Array.isArray(v) ? v : [];
  const rows = (v: unknown): BriefRow[] => list(v).map(briefRow).filter((row): row is BriefRow => !!row);
  const waiting = rows(b.waiting);
  const accept = rows(b.accept);
  const later = rows(b.later);
  const failed = list(b.failed).filter(briefFailed);
  const done = list(b.done).filter(briefDone);
  const progress = list(b.progress).filter(briefProgress);
  const unshipped = list(b.unshipped).filter(briefUnshipped);
  const num = (v: unknown, n: number) => number(v) ? v : n;
  return {
    title: typeof b.title === "string" ? b.title : "",
    at: typeof b.at === "string" ? b.at : it.at,
    hours: num(b.hours, 12),
    waiting_unknown: b.waiting_unknown === true,
    waiting,
    failed,
    failed_total: num(b.failed_total, failed.length),
    done,
    done_total: num(b.done_total, done.length),
    accept,
    unshipped,
    unshipped_total: num(b.unshipped_total, unshipped.length),
    later,
    later_total: num(b.later_total, later.length),
    progress,
    progress_total: num(b.progress_total, progress.length),
  };
}

// ── state ──

interface FeedState {
  feeds: Record<string, FeedItem[]>;
  plans: Record<string, TaskPlan>;
}

/** Main's words are drawn from the page this browser kept of it before the hub answers: what the feed put between them comes from there
 *  too. Another sign-in finds nothing (lib/feed-cache.ts). */
function keptFeeds(): FeedState["feeds"] {
  const page = readFeedCache();
  return page?.feed ? { [page.sessionID]: page.feed } : {};
}

let st: FeedState = { feeds: keptFeeds(), plans: {} };
const listeners = new Set<() => void>();
function set(patch: Partial<FeedState>) {
  st = { ...st, ...patch };
  listeners.forEach((l) => l());
}

export function useFeed<T>(select: (s: FeedState) => T): T {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => select(st),
    () => select(st), // static rendering (tests)
  );
}

export function getFeedState() {
  return st;
}

/** As much of a task's instruction as its card shows folded, in two lines. */
const PROMPT_SHOWN = 400;
/** What the chat draws of a conversation's feed, each plan as it is by now: for the page this browser keeps (lib/feed-cache.ts). */
export function feedToKeep(conversation: string): FeedItem[] | undefined {
  const { feeds, plans } = st;
  return feeds[conversation] && drawnFeed(feeds[conversation]).map((item) => {
    const plan = item.kind === "plan" && item.ref ? plans[item.ref] : undefined;
    if (!plan) return item;
    const tasks = plan.tasks.map(({ brief: _brief, ...task }) => ({ ...task, prompt: task.prompt.slice(0, PROMPT_SHOWN) }));
    return { ...item, body: { ...item.body, plan: { ...plan, tasks } } };
  });
}

function received(items: FeedItem[], patch: Partial<FeedState> = {}) {
  items = items.filter((it) => !deletedConversationID(it.conversation));
  const feeds = { ...(patch.feeds ?? st.feeds) };
  // one merge per conversation: merging item by item re-sorted the whole feed once per item of a 500-item page
  const byConversation = new Map<string, FeedItem[]>();
  for (const it of items) {
    const group = byConversation.get(it.conversation);
    if (group) group.push(it);
    else byConversation.set(it.conversation, [it]);
  }
  for (const [c, group] of byConversation) feeds[c] = mergeInto(feeds[c] ?? [], group);
  set({ ...patch, feeds });
  if (items.some((i) => i.kind === "task" || i.kind === "receipt")) todosPushed();
}

interface FeedRead {
  controller: AbortController;
  current: () => boolean;
  again: boolean;
  changes: LiveChanges;
}

interface LiveChanges {
  items: Map<string, FeedItem>;
  plans: Set<string>;
}

const reads = new Map<string, FeedRead>();
const retries = new Map<string, ReadRetry>();
interface FeedProgress {
  manager: string;
  // The lower bound for a new snapshot comes from a completed HTTP traversal.
  since?: string;
  pending?: { position: FeedContinuation; latestAt?: string; changes: LiveChanges };
}
const progressByConversation = new Map<string, FeedProgress>();

function changesDuringRead(conversation: string): LiveChanges | undefined {
  return reads.get(conversation)?.changes ?? progressByConversation.get(conversation)?.pending?.changes;
}

onCredentialChange(() => {
  for (const read of reads.values()) read.controller.abort();
  reads.clear();
  for (const retry of retries.values()) retry.stop();
  retries.clear();
  progressByConversation.clear();
  if (Object.keys(st.feeds).length || Object.keys(st.plans).length) {
    set({ feeds: keptFeeds(), plans: {} });
  }
});

/** A conversation's feed: what came since the newest item it has. A read asked for while one is out runs once more
 *  after it (a reconnect's hello during the first read on open was dropped, and what was pushed meanwhile stayed missing). */
export async function loadFeed(conversation: string) {
  if (deletedConversationID(conversation)) return;
  let retry = retries.get(conversation);
  if (!retry) retries.set(conversation, retry = new ReadRetry());
  retry.reset();
  await readFeed(conversation, retry);
}

async function readFeed(conversation: string, retry: ReadRetry) {
  const account = credentialOwner();
  const previous = reads.get(conversation);
  if (previous?.current()) {
    previous.again = true;
    return;
  }
  previous?.controller.abort();
  const controller = new AbortController();
  const scope = conversationDeletionScope();
  const read: FeedRead = {
    controller, again: false, changes: { items: new Map(), plans: new Set() },
    current: () => !controller.signal.aborted && scope === conversationDeletionScope() && account === credentialOwner(),
  };
  reads.set(conversation, read);
  try {
    do {
      read.again = false;
      if (!await receiveFeedPages(conversation, read)) break;
      retry.reset();
    } while (read.again && read.current());
  } catch (error) {
    // The transport records these failures. The rest of the chat can render without this read, which comes again by
    // itself: the manager is away after each release, and no hello tells an open page that it is back.
    if (!(error instanceof ApiError || error instanceof HubTimeoutError || isAbort(error) || isTransient(error))) throw error;
    if (read.current() && retryableRead(error)) retry.later(() => void readFeed(conversation, retry));
  } finally {
    if (reads.get(conversation) === read) reads.delete(conversation);
  }
}

async function receiveFeedPages(conversation: string, read: FeedRead): Promise<boolean> {
  const endpoint = `/assistant/conversations/${enc(conversation)}/feed`;
  const owner = conversationManager(conversation)
    ?? Object.values(getState().sessions).flat().find((s) => s.session_id === conversation)?.manager
    ?? managerHeaderFor(endpoint);
  const manager = owner ?? defaultManager();
  const options = { headers: itemHeaders(owner), signal: read.controller.signal, isAuthContextCurrent: read.current };
  const previous = progressByConversation.get(conversation);
  const progress: FeedProgress = previous?.manager === manager ? previous : { manager };
  const { since, pending } = progress;
  progress.pending = undefined;
  read.changes = pending?.changes ?? { items: new Map(), plans: new Set() };
  let latestAt = pending?.latestAt;
  for await (const { page, snapshot, complete, resume } of readFeedPages(endpoint, since, options, pending?.position)) {
    if (!read.current()) return false;
    const items = snapshot ? page.items.filter((item) => item.conversation === conversation) : page.items;
    for (const item of items) {
      if (item.conversation === conversation && (!latestAt || Date.parse(item.at) >= Date.parse(latestAt))) latestAt = item.at;
    }
    const plans = { ...st.plans };
    for (const plan of page.plans) {
      if (deletedConversationID(plan.conversation) || (snapshot && plan.conversation !== conversation)
        || read.changes.plans.has(plan.id)) continue;
      noteConversation(plan.conversation, manager);
      plans[plan.id] = { ...plan, manager };
    }
    received(items.map((item) => {
      const live = item.conversation === conversation ? read.changes.items.get(item.id) : undefined;
      return live ? { ...live, after_seq: live.after_seq ?? item.after_seq } : item;
    }), {
      feeds: st.feeds[conversation] ? st.feeds : { ...st.feeds, [conversation]: [] },
      plans: page.plans.length ? plans : st.plans,
    });
    applySnapshot(conversation, page);
    if (resume) {
      progress.pending = { position: resume, latestAt, changes: read.changes };
      progressByConversation.set(conversation, progress);
      return true;
    }
    if (complete) {
      // Keep the final timestamp in the next snapshot's window. The server's since filter is exclusive.
      const next = latestAt && (snapshot ? new Date(Date.parse(latestAt) - 1).toISOString() : latestAt);
      if (next && (!since || Date.parse(next) > Date.parse(since))) progress.since = next;
      progressByConversation.set(conversation, progress);
      return true;
    }
  }
  return false;
}

onHubEvent("assistant_feed", (m) => {
  const item = decodeFeedEvent(m);
  if (!item || deletedConversationID(item.conversation)) return;
  changesDuringRead(item.conversation)?.items.set(item.id, item);
  received([item]);
});
// A connection that did not resume missed events: the conversations open here read their feed (and cards) again.
onHubEvent("hello", (m) => {
  if (isResumed(m)) return;
  for (const c of progressByConversation.keys()) void loadFeed(c);
});
onHubEvent("task_plan", (m) => {
  const plan = decodePlanEvent(m);
  if (!plan || deletedConversationID(plan.conversation)) return;
  const manager = typeof m.manager === "string" ? m.manager : BUILTIN_MANAGER;
  noteConversation(plan.conversation, manager);
  changesDuringRead(plan.conversation)?.plans.add(plan.id);
  set({ plans: { ...st.plans, [plan.id]: { ...plan, manager } } });
});

// ── actions ──

/**
 * The header naming the manager of conversation, for what its feed offers (e.g. a briefing's question): the routes
 * name no conversation, so the hub would take them to the default manager (AGENTS/protocol/protocol.md "Per-manager
 * routing"), whichever assistant the conversation is (another made current, or another's conversation opened here).
 * The manager a page noted for it, else the one the hub's sessions list has it under; none for the default's.
 */
export function conversationHeaders(conversation: string): Record<string, string> | undefined {
  const noted = conversationManager(conversation);
  if (noted) return itemHeaders(noted);
  for (const list of Object.values(getState().sessions)) {
    const s = list.find((x) => x.session_id === conversation);
    if (s) return itemHeaders(s.manager);
  }
  return undefined;
}

/** The Handled button of a question in a `brief` item's `later` list: "marked", or "handled" when the hub says it is not in
 *  the queue any more (marked before, its to-do ended, or 7 days). Any other failure throws. */
export async function handledLater(id: string, conversation: string): Promise<"marked" | "handled"> {
  try {
    await api(`/later/${enc(id)}/handled`, { method: "POST", headers: conversationHeaders(conversation) });
  } catch (e) {
    if (e instanceof ApiError && e.status === 409) return "handled";
    throw e;
  }
  return "marked";
}

/**
 * Why a task's agent did not start: the todo's own word (#1077), else — from a hub before it, which left the todo open
 * — its plan's, while it has no agent. Undefined while it may still start.
 */
export function startFailure(todo: Todo, plans: Record<string, TaskPlan>): string | undefined {
  if (todo.start_error) return todo.start_error;
  if ((todo.agents ?? []).length > 0 || !todo.plan_id) return undefined;
  return plans[todo.plan_id]?.tasks.find((t) => t.todo_id === todo.id)?.error || undefined;
}

/**
 * Whether an Agent is being started for a to-do with none up yet (#7552): a plan made it (`plan_id`), or a plan that is
 * not dismissed holds it as a task (a to-do a plan takes over keeps no `plan_id`), and that start has not failed.
 * A to-do nobody dispatched (`todo_create`, a leader's piece, one made by hand) is not starting: it is "Not started".
 */
export function startInFlight(todo: Todo, plans: Record<string, TaskPlan>): boolean {
  if (todo.done_at || startFailure(todo, plans)) return false;
  const launch = todoLaunchState(todo);
  if (launch) return launch === "starting";
  if (todo.after?.length && todo.prerequisite_blockers === undefined) return false;
  const admitted = (task: PlanTask) => !task.error && (!task.queue || task.queue.claimed === true);
  if (todo.plan_id) {
    const task = plans[todo.plan_id]?.tasks.find((t) => t.todo_id === todo.id);
    if (task) return admitted(task);
  }
  return Object.values(plans).some((p) => p.state === "started" && p.tasks.some((t) => t.todo_id === todo.id && admitted(t))) || Boolean(todo.plan_id);
}

// ── the conversation's lines ──

onConversationDeleted((_mid, sid) => {
  const feeds = { ...st.feeds };
  delete feeds[sid];
  reads.get(sid)?.controller.abort();
  reads.delete(sid);
  retries.get(sid)?.stop();
  retries.delete(sid);
  progressByConversation.delete(sid);
  const plans = Object.fromEntries(Object.entries(st.plans).filter(([, plan]) => plan.conversation !== sid));
  set({ feeds, plans });
});

export { answeredItems, assistantAnswered, drawnFeed, feedNotice, field, mergeInto, isLegacyScheduledRunNotice, sentByPersona, type AnsweredItem } from "./feed-content";
export { dayLabel, displayLines, loadedFrom, startOfDay, type DisplayLine, type ReceiptFeedEntry } from "./feed-lines";
