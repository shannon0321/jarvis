import { DRAWN_FEED_KINDS, drawnFeed, mergeInto } from "./feed-content";
import { conversationDeletionScope, deletedConversationID, onConversationDeleted } from "./conversation-deleted";
// Tasks dispatched from an assistant conversation (iOS TasksStore / Shared/Tasks.swift): the plans,
// each conversation's feed (what the hub inserted into it), where those go among the chat's lines, the day lines and
// the quick results. A task is a todo whose `origin` is the conversation; its state is the todo's (lib/todos.ts).
import { useSyncExternalStore } from "react";
import { api, ApiError, credentialOwner, enc, HubTimeoutError, isAbort, isTransient, onCredentialChange } from "./api";
import { getState, onHubEvent, todosPushed } from "./store";
import { applySnapshot } from "./assistant-views";
import { readFeedCache } from "./feed-cache";
import { readFeedPages, type FeedContinuation, type FeedReadFilter } from "./feed-reader";
import { decodeFeedEvent, decodeFeedPage, decodePlanEvent, FEED_WINDOW_FEATURE, type FeedPage } from "./feed-wire";
import { ReadRetry, retryableRead } from "./read-retry";
import { isResumed } from "./reconnect";
import type { TaskBrief } from "./brief";
import { todoLaunchState, type Todo, type TodoAsk } from "./todos";
import { conversationManager, defaultManager, itemHeaders, managerHeaderFor, messageManager, noteConversation } from "./manager-choice";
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

function received(items: FeedItem[], plans = st.plans, conversation?: string, changes?: LiveChanges) {
  items = items.filter((it) => !deletedConversationID(it.conversation));
  const feeds = { ...st.feeds };
  if (conversation) feeds[conversation] ??= [];
  // Merge once per conversation so a page only sorts each feed once.
  const byConversation = new Map<string, FeedItem[]>();
  for (const it of items) {
    const group = byConversation.get(it.conversation);
    if (group) group.push(it);
    else byConversation.set(it.conversation, [it]);
  }
  for (const [c, group] of byConversation) feeds[c] = mergeInto(feeds[c] ?? [], group, changes?.get(c)?.items);
  set({ feeds, plans });
  if (items.some((i) => i.kind === "task" || i.kind === "receipt")) todosPushed();
}

type LiveChanges = Map<string, { items: Set<string>; plans: Set<string> }>;

interface FeedRead {
  manager: string;
  controller: AbortController;
  current: () => boolean;
  changes: LiveChanges;
}

const FEED_WINDOW_LIMIT = 100;
const FEED_OLDER_PAGES_CAP = 20;

interface FeedWindow {
  next?: FeedContinuation;
  coveredFrom?: number;
  reading?: boolean;
}

// A cursor and the coverage it proves belong to one manager.
interface FeedHistory {
  manager: string;
  since?: string;
  pending?: { position: FeedContinuation; latestAt?: string; changes: LiveChanges };
  window?: FeedWindow;
}

// The conversation keeps its demand and retry budgets while its owner is being resolved.
interface FeedProgress {
  conversation: string;
  endpoint: string;
  owner: () => string;
  current: () => boolean;
  active: Set<FeedRead>;
  foreground?: { read: FeedRead; again: boolean; windowed: boolean };
  retry: ReadRetry;
  olderRetry: ReadRetry;
  history?: FeedHistory;
  wantFrom?: number;
}
const progressByConversation = new Map<string, FeedProgress>();

function stopReads(progress: FeedProgress) {
  for (const read of progress.active) read.controller.abort();
  progress.retry.stop();
  progress.olderRetry.stop();
}

function conversationOwner(conversation: string) {
  const noted = conversationManager(conversation);
  if (noted) return noted;
  for (const list of Object.values(getState().sessions)) {
    const session = list.find((s) => s.session_id === conversation);
    if (session) return session.manager;
  }
}

function feedProgress(conversation: string): FeedProgress {
  const account = credentialOwner();
  const previous = progressByConversation.get(conversation);
  if (previous?.current()) return previous;
  if (previous) stopReads(previous);
  const scope = conversationDeletionScope();
  const endpoint = `/assistant/conversations/${enc(conversation)}/feed`;
  const progress: FeedProgress = {
    conversation, endpoint, active: new Set(), retry: new ReadRetry(), olderRetry: new ReadRetry(),
    owner: () => conversationOwner(conversation) ?? managerHeaderFor(endpoint) ?? defaultManager(),
    current: () => scope === conversationDeletionScope() && account === credentialOwner() && progressByConversation.get(conversation) === progress,
  };
  progressByConversation.set(conversation, progress);
  return progress;
}

function startRead(progress: FeedProgress, manager: string, changes: LiveChanges = new Map()): FeedRead {
  const controller = new AbortController();
  const read = { manager, controller, changes, current: () => !controller.signal.aborted && progress.current() && manager === progress.owner() };
  progress.active.add(read);
  return read;
}

function readOptions(read: FeedRead) {
  return { headers: itemHeaders(read.manager), signal: read.controller.signal, isAuthContextCurrent: read.current };
}

// The hub routes an unaddressed request by conversation even before the roster tells us its owner.
// A legacy foreground page can also publish rows into another conversation.
function recordPush(conversation: string, kind: "items" | "plans", id: string) {
  function mark(changes: LiveChanges) {
    let rows = changes.get(conversation);
    if (!rows) changes.set(conversation, rows = { items: new Set(), plans: new Set() });
    rows[kind].add(id);
  }
  for (const progress of progressByConversation.values()) {
    if (progress.conversation === conversation) {
      for (const read of progress.active) mark(read.changes);
    } else if (progress.foreground) {
      mark(progress.foreground.read.changes);
    }
    const pending = progress.history?.pending;
    if (pending && (progress.conversation === conversation || pending.position.mode === "legacy")) mark(pending.changes);
  }
}

function needsMoreOlder(progress: FeedProgress): progress is FeedProgress & { wantFrom: number; history: FeedHistory & { window: FeedWindow } } {
  const window = progress.history?.window;
  const { wantFrom } = progress;
  return !!window?.next && wantFrom !== undefined && (window.coveredFrom === undefined || window.coveredFrom >= wantFrom);
}

onCredentialChange(() => {
  for (const progress of progressByConversation.values()) stopReads(progress);
  progressByConversation.clear();
  if (Object.keys(st.feeds).length || Object.keys(st.plans).length) {
    set({ feeds: keptFeeds(), plans: {} });
  }
});

/** A reconnect during a read queues one more catch-up from the completed HTTP window. */
export async function loadFeed(conversation: string) {
  if (deletedConversationID(conversation)) return;
  const progress = feedProgress(conversation);
  progress.retry.reset();
  await readFeed(progress);
}

async function readFeed(progress: FeedProgress): Promise<void> {
  if (progress.foreground?.read.current()) {
    progress.foreground.again = true;
    return;
  }
  const { retry } = progress;
  while (progress.current()) {
    const manager = progress.owner();
    if (progress.history?.manager !== manager) {
      for (const active of progress.active) {
        if (active.manager !== manager) active.controller.abort();
      }
      progress.history = { manager };
    }
    const history = progress.history;
    const read = startRead(progress, manager, history.pending?.changes);
    const foreground = { read, again: false, windowed: getState().features.includes(FEED_WINDOW_FEATURE) };
    progress.foreground = foreground;
    let complete = false;
    try {
      complete = await receiveFeedPages(progress, history, read, foreground.windowed);
    } catch (error) {
      // The manager can be away after a release without another hello to trigger a read.
      if (!(error instanceof ApiError || error instanceof HubTimeoutError || isAbort(error) || isTransient(error))) throw error;
      if (read.current() && retryableRead(error)) retry.later(() => void readFeed(progress));
    } finally {
      progress.active.delete(read);
      if (progress.foreground === foreground) progress.foreground = undefined;
    }
    if (read.controller.signal.aborted) return;
    if (manager !== progress.owner()) continue;
    if (!complete) return;
    retry.reset();
    if (!foreground.again) return;
  }
}

/** A push during this read owns its row. Coverage always uses the original HTTP timestamps. */
function mergeFeedPage(progress: FeedProgress, read: FeedRead, page: FeedPage, scoped: boolean) {
  const { conversation } = progress;
  const { manager } = read;
  const items = scoped ? page.items.filter((it) => it.conversation === conversation) : page.items;
  const plans = page.plans.length ? { ...st.plans } : st.plans;
  for (const plan of page.plans) {
    if (deletedConversationID(plan.conversation) || (scoped && plan.conversation !== conversation)
      || read.changes.get(plan.conversation)?.plans.has(plan.id)) continue;
    noteConversation(plan.conversation, manager);
    plans[plan.id] = { ...plan, manager };
  }
  received(items, plans, conversation, read.changes);
  return items;
}

async function receiveFeedPages(progress: FeedProgress, history: FeedHistory, read: FeedRead, windowed: boolean): Promise<boolean> {
  const { conversation, endpoint } = progress;
  const { since, pending } = history;
  const initialWindowed = windowed && !since && !pending;
  const filter: FeedReadFilter | undefined = initialWindowed
    ? { order: "desc", kinds: DRAWN_FEED_KINDS, limit: FEED_WINDOW_LIMIT, slim: true, maxPages: 1 }
    : windowed ? { kinds: DRAWN_FEED_KINDS, slim: true } : undefined;
  const options = { ...readOptions(read), filter };
  history.pending = undefined;
  let latestAt = pending?.latestAt;
  for await (const { page, snapshot, next, limited } of readFeedPages(endpoint, since, options, pending?.position)) {
    if (!read.current()) return false;
    const items = mergeFeedPage(progress, read, page, snapshot);
    for (const item of items) {
      if (item.conversation === conversation && (!latestAt || Date.parse(item.at) >= Date.parse(latestAt))) latestAt = item.at;
    }
    applySnapshot(conversation, page);
    if (initialWindowed && snapshot && page.order === "desc") {
      history.window = { next };
      coverOlder(history.window, items);
    } else if (next) {
      if (!limited) continue;
      history.pending = { position: next, latestAt, changes: read.changes };
      return true;
    }
    // Include ties at the last timestamp in the next snapshot's exclusive since filter.
    const from = latestAt && (snapshot ? new Date(Date.parse(latestAt) - 1).toISOString() : latestAt);
    if (from && (!since || Date.parse(from) > Date.parse(since))) history.since = from;
    if (needsMoreOlder(progress)) void loadOlderFeed(conversation, progress.wantFrom);
    return true;
  }
  return false;
}

function coverOlder(window: FeedWindow, items: readonly FeedItem[]) {
  for (const item of items) {
    const at = Date.parse(item.at);
    if (window.coveredFrom === undefined || at < window.coveredFrom) window.coveredFrom = at;
  }
}

/** Pages backwards through Main's feed under `feed_window_v1` only as far as the loaded transcript (`targetFromMs`). */
export async function loadOlderFeed(conversation: string, targetFromMs: number): Promise<void> {
  if (deletedConversationID(conversation)) return;
  const progress = feedProgress(conversation);
  progress.wantFrom = Math.min(progress.wantFrom ?? targetFromMs, targetFromMs);
  if (!getState().features.includes(FEED_WINDOW_FEATURE) || !progress.history) return;
  if (progress.history.manager !== progress.owner()) return readFeed(progress);
  if (!needsMoreOlder(progress) || progress.history.window.reading) return;

  const { history, olderRetry } = progress;
  const { window } = history;
  const read = startRead(progress, history.manager);
  const options = { ...readOptions(read), filter: { slim: true, maxPages: FEED_OLDER_PAGES_CAP } };
  window.reading = true;
  try {
    for await (const { page, next } of readFeedPages(progress.endpoint, undefined, options, window.next)) {
      if (!read.current() || progress.history.window !== window) break;
      coverOlder(window, mergeFeedPage(progress, read, page, true));
      window.next = next;
      olderRetry.reset();
      if (!needsMoreOlder(progress)) break;
    }
  } catch (error) {
    if (!(error instanceof ApiError || error instanceof HubTimeoutError || isAbort(error) || isTransient(error))) throw error;
    if (read.current() && retryableRead(error) && needsMoreOlder(progress)) {
      const want = progress.wantFrom;
      olderRetry.later(() => { if (progress.current()) void loadOlderFeed(conversation, want); });
    }
  } finally {
    window.reading = false;
    progress.active.delete(read);
  }
  if (progress.current() && progress.history === history && history.manager !== progress.owner()) await readFeed(progress);
}

async function readTargetedFeed(conversation: string, query: string) {
  const progress = feedProgress(conversation);
  const read = startRead(progress, progress.owner());
  try {
    const raw = await api<unknown>(`${progress.endpoint}?${query}`, readOptions(read));
    if (!read.current()) return;
    const page = decodeFeedPage(raw);
    if (!page || (!page.items.length && !page.plans.length)) return;
    return mergeFeedPage(progress, read, page, true);
  } catch (error) {
    if (!(error instanceof ApiError || error instanceof HubTimeoutError || isAbort(error) || isTransient(error))) throw error;
  } finally {
    progress.active.delete(read);
  }
}

/** Loads recent notice items (e.g. instruction sync conflicts in Settings) without pulling the whole feed. */
export async function loadFeedNotices(conversation: string): Promise<void> {
  if (deletedConversationID(conversation)) return;
  if (!getState().features.includes(FEED_WINDOW_FEATURE)) return loadFeed(conversation);
  await readTargetedFeed(conversation, `paginate=1&order=desc&limit=${FEED_WINDOW_LIMIT}&kinds=notice&slim=1`);
}

/** Looks up the dispatch feed item(s) for an Agent/task on the hub when outside the loaded feed window. */
export async function lookupDispatchFeed(
  conversation: string,
  target: { todoId?: string; planId?: string; sessionId?: string },
): Promise<FeedItem | undefined> {
  if (deletedConversationID(conversation)) return undefined;
  const params = new URLSearchParams({ slim: "1" });
  if (target.todoId) params.set("todo_id", target.todoId);
  if (target.planId) params.set("plan_id", target.planId);
  if (target.sessionId) params.set("agent", target.sessionId);
  if (params.size === 1) return undefined;
  const page = await readTargetedFeed(conversation, params.toString());
  if (!page) return;
  const ids = new Set(page.map((it) => it.id));
  const items = st.feeds[conversation]?.filter((it) => ids.has(it.id)) ?? [];
  return items.find((it) => it.kind === "routed" && target.sessionId && it.body?.new_agent === target.sessionId)
    ?? (target.planId ? items.find((it) => it.kind === "plan" && it.ref === target.planId) : undefined)
    ?? (target.todoId ? items.find((it) => it.kind === "task" && it.ref === target.todoId) : undefined)
    ?? items.find((it) => it.kind === "plan")
    ?? items[0];
}

onHubEvent("assistant_feed", (m) => {
  const item = decodeFeedEvent(m);
  if (!item || deletedConversationID(item.conversation)) return;
  recordPush(item.conversation, "items", item.id);
  received([item]);
});
// A connection that did not resume missed events: the conversations open here read their feed (and cards) again.
// If hello announces feed_window_v1 while an unwindowed initial read is still in flight, cancel it and switch to windowed mode.
onHubEvent("hello", (m) => {
  const windowed = getState().features.includes(FEED_WINDOW_FEATURE);
  for (const [c, progress] of progressByConversation) {
    const foreground = progress.foreground;
    const { history } = progress;
    if (windowed && foreground && !foreground.windowed && !history?.since) {
      foreground.read.controller.abort();
      progress.foreground = undefined;
      void loadFeed(c);
    } else if (!isResumed(m)) {
      // A targeted read or a transcript bound alone does not subscribe the conversation.
      if (history?.since || history?.window || foreground) void loadFeed(c);
    } else if (needsMoreOlder(progress)) {
      void loadOlderFeed(c, progress.wantFrom);
    }
  }
});
onHubEvent("task_plan", (m) => {
  const plan = decodePlanEvent(m);
  if (!plan || deletedConversationID(plan.conversation)) return;
  const manager = messageManager(m);
  noteConversation(plan.conversation, manager);
  recordPush(plan.conversation, "plans", plan.id);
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
  return itemHeaders(conversationOwner(conversation));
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
  const progress = progressByConversation.get(sid);
  if (progress) stopReads(progress);
  progressByConversation.delete(sid);
  const plans = Object.fromEntries(Object.entries(st.plans).filter(([, plan]) => plan.conversation !== sid));
  set({ feeds, plans });
});

export { DRAWN_FEED_KINDS, answeredItems, assistantAnswered, drawnFeed, feedNotice, field, mergeInto, isLegacyScheduledRunNotice, sentByPersona, type AnsweredItem } from "./feed-content";
export { FEED_WINDOW_FEATURE } from "./feed-wire";
export { dayLabel, displayLines, loadedFrom, startOfDay, type DisplayLine, type ReceiptFeedEntry } from "./feed-lines";
