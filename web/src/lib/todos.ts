import { t } from "../i18n";
import { reviewState, type Supervision } from "./supervision";
import type { LineageStep, TaskBrief } from "./brief";
import type { TodoSummary, TodoSupervisionLog } from "./todo-view-wire";
import { api, ApiError, enc } from "./api";
import { parseAPIError, retryable, unrecoverableError } from "./api-errors";
import { stateOf } from "./format";
import { foldedState } from "./child-sessions";
import { foldRows } from "./folded-rows";
import type { AgentState, Interaction, Question, Session, TaskConditions, TodoLaunchState } from "./types";
import { byTime, timeMs } from "./times";
import { launchLabel, stateName } from "./state-labels";
import { usageLimitAgent } from "./usage-limit";
import { countedAgents, isSupervisorAgent } from "./todo-members";

/** How an Agent came onto the to-do; `leader`, `worker` and `review` belong to a to-do a supervisor Agent runs
 *  (lib/todo-supervisor.ts): its supervisor, a worker on the worker's own to-do, an independent reviewer. */
type TodoAgentSource = "manual" | "space" | "spawned" | "chat" | "leader" | "worker" | "review";

/** What one Agent answers for when several work on a to-do; absent for an Agent on the whole to-do. */
export interface TodoAgentAssignment {
  title: string;
  /** Texts of the to-do's criteria this Agent answers for. */
  criteria?: string[];
  expect_minutes?: number;
  state?: "working" | "done";
  round?: number;
  /** How many times the hub moved the estimate later by itself because the Agent made progress. */
  extended?: number;
}

export interface TodoAgent {
  machine_id: string;
  session_id: string;
  linked_at: string;
  released_at?: string | null;
  dismissed_at?: string | null;
  title?: string;
  cwd?: string;
  agent?: string;
  start_error?: string;
  source?: TodoAgentSource;
  via?: string;
  assignment?: TodoAgentAssignment;
}

export interface TodoSpace {
  machine_id: string;
  space: string;
  linked_at: string;
}

type TodoResponsibleKind = "session" | "person";

/** A responsible party that is not a Persona-started agent (#12712). */
export interface TodoResponsible {
  kind: TodoResponsibleKind;
  name: string;
  machine_id?: string;
  session_id?: string;
}

/** The to-do's responsible party, when the hub sent a whole one (valid kind and non-empty name). */
export function responsibleOf(todo: Pick<Todo, "responsible"> | undefined): TodoResponsible | undefined {
  const r = todo?.responsible;
  if (!r) return undefined;
  if (r.kind !== "session" && r.kind !== "person") return undefined;
  const name = typeof r.name === "string" ? r.name.trim() : "";
  if (!name) return undefined;
  const machine_id = typeof r.machine_id === "string" && r.machine_id.trim() ? r.machine_id.trim() : undefined;
  const session_id = typeof r.session_id === "string" && r.session_id.trim() ? r.session_id.trim() : undefined;
  return {
    kind: r.kind,
    name,
    ...(machine_id ? { machine_id } : {}),
    ...(session_id ? { session_id } : {}),
  };
}

/** Private image metadata on a to-do; bytes are read separately from `url`. */
export interface TodoImage {
  id: string;
  mime: string;
  width: number;
  height: number;
  url: string;
  name?: string;
  size?: number;
}

export interface Todo {
  /** Client marker. Load full content before presenting the detail. */
  light?: boolean;
  conditions?: TaskConditions;
  id: string;
  title: string;
  notes?: string;
  /** The manager that owns this to-do on a multi-manager hub. */
  manager?: string;
  /** When it is due (#1683): a moment, or a day ("YYYY-MM-DD",
   * due by its end in the user's time zone); at most one. Unset from hubs without them. */
  due_at?: string | null;
  due_date?: string | null;
  /** When the phone is pushed about it, and when that was done (a new time is pushed again). */
  remind_at?: string | null;
  reminded_at?: string | null;
  /** "high" or "low"; unset or "" is normal. */
  priority?: string;
  /** The slug of the knowledge-base project it belongs to (#2581); unset for none. */
  project?: string;
  /** The shared chat this task came out of (lib/rooms.ts), and the title its card there has. */
  room_id?: string;
  public_title?: string;
  /** The to-do whose request this one is a piece of, and the pieces it waits for (docs/assistant/todos.md "Requests in
   *  pieces"); unset for a to-do that is no piece and from hubs without them. */
  part_of?: string;
  /** Who the owner or the main conversation chose to supervise it and its pieces: a supervisor Agent, or the main conversation.
   *  Unset: as the to-do it is a piece of has it (`supervision.supervisor` says who does now). */
  supervisor_choice?: "agent" | "main";
  after?: string[];
  /** Unmet prerequisite to-do IDs, in dependency order. An empty list means none. */
  prerequisite_blockers?: string[];
  launch_state?: TodoLaunchState | (string & {});
  done_at?: string | null;
  created_at: string;
  updated_at: string;
  agents?: TodoAgent[];
  spaces?: TodoSpace[];
  /** Stored pictures; their private bytes are not embedded in list responses (#11084). */
  images?: TodoImage[];
  /** The assistant conversation that opened it as a task, and the plan; unset for a todo made by hand. */
  origin?: string;
  /** Direct, undirected links explicitly chosen by Main. */
  related_ids?: string[];
  plan_id?: string;
  /** The Inbox item this task was explicitly dispatched for. */
  inbox_item?: string;
  /** "concern" records a question the owner wants answered; unset for other to-dos and older hubs. */
  kind?: string;
  /** "auto" when the hub marked the task done because its work was judged finished, with why. */
  done_by?: string;
  done_reason?: string;
  /** Cancellation is closed but not completed; the hub derives both fields for current and legacy rows (#5732). */
  cancelled_at?: string | null;
  cancelled_reason?: string;
  /** When the user last reopened it after it was done. */
  reopened_at?: string | null;
  /** The last read receipt recorded by the hub. A to-do seen
   *  since it got there is filed under Done. Unset when never seen, and from hubs before it. */
  seen_at?: string | null;
  /** Opened from the main conversation while "notify tasks the main chat dispatched only in the main chat" was on (#1731). */
  quiet?: boolean;
  /** The task's Agent did not start, why and when: it is open and waits for the owner to start it again or close it. */
  start_error?: string;
  start_failed_at?: string | null;
  /** The main conversation supervises it (#3124): what done means and where its review stands (lib/supervision.ts). */
  supervision?: Supervision;
  /** What that came to, as the manager reads its ledger; only on a task read by itself. */
  supervision_log?: TodoSupervisionLog;
  /** This task is waiting for its first automatic supervision review. */
  supervisor_pending?: boolean;
  /** How far the work got (`plan` / `develop` / `review` / `merge` / `deploy` / `verify`, #2776); unset on hubs that
   * don't send it, and unknown values draw nothing (lib/todo-stage.ts). */
  stage?: string;
  /** "code" uses the six stages; "general" hides them. Unset or unknown kinds keep the existing stage behavior. */
  stage_kind?: string;
  /** Closed with nothing left to deploy (#11590): the bar ends with Done after `stage` instead of marking it current.
   *  Unset while open, for work that went out or is held short of live, and from hubs before it. */
  stage_done?: boolean;
  /** The pull or merge request the work is in, when the hub knows one. */
  pr_url?: string;
  /** How far its finished work went out; short of live, where it is held and who can unhold it. */
  delivery?: TodoDelivery;
  /** The hub's latest automatic completion check of its work, while still current (#3180
   *  "Automatic completion"); unset before one, after a reopen or a new turn, and from hubs without it. */
  check?: TodoCheck;
  /** The chat thread the todo is bound to (#5279); unset while it has none. */
  thread?: TodoThread;
  /** Optional responsible party that is not a Persona-started agent (#12712); linked agents take precedence when present. */
  responsible?: TodoResponsible;
  /** What it waits on from the user (#2056); unset while nothing does,
   *  and from hubs before it. */
  ask?: TodoAsk;
  /** Nobody is working on it (#3618): every agent of this open
   *  to-do is gone and nothing brings one back. `reason`: `error` (closed after a model error), `offline` (its computer
   *  is not connected) or `closed`; `since` is when the hub first saw it. Unset otherwise, and from hubs before it. */
  orphaned?: { reason?: "error" | "offline" | "closed" | (string & {}); since?: string };
  /** Nothing moves it (zero silent stalls): the hub's invariant scan of this open to-do found no live worker Agent, no
   *  wait on something outside that is not overdue, no question to the owner and no live follow-up. `reason` says which
   *  (`worker_offline`, `worker_interrupted`, `no_worker`, `supervisor_idle`, `supervisor_gone`, `wait_overdue`,
   *  `supervision_stopped`: repeated supervision changed nothing, so nothing wakes it on its own; others may come),
   *  `since` when the hub first saw it, `escalated` once it told Main. Unset otherwise, and from hubs before
   *  it. It goes ahead of a park everywhere (stalledLine). */
  stalled?: {
    reason?: "worker_offline" | "worker_interrupted" | "no_worker" | "supervisor_idle" | "supervisor_gone" | "wait_overdue" | "supervision_stopped" | (string & {});
    since?: string;
    escalated?: boolean;
  };
  /** The brief its work is held to and the to-dos that worked for it, oldest first (#3822, lib/brief.ts,
   *  docs/assistant/unified-entry.md "Briefs"); unset for a to-do that is no task, and from hubs before briefs. */
  brief?: TaskBrief;
  lineage?: LineageStep[];
  /** The owner's latest restore of it, and until when they put it off (Someday; a far date means no date), as the hub
   *  keeps them; unset when never, and from hubs before them. */
  restored_at?: string | null;
  someday_until?: string | null;
  /** The hub's view of the row (steps, attention, actions). Unset from managers without `todo_view`. */
  view?: TodoSummary;
  answer_status?: "recorded" | "delivered";
}

/** Whether this closed to-do was cancelled, including the legacy supervision-only representation. */
export function isCancelled(todo: Pick<Todo, "cancelled_at" | "done_at" | "done_by" | "supervision">): boolean {
  return Boolean(todo.cancelled_at) || todo.done_by === "cancelled" || (todo.done_by === "review" && reviewState(todo) === "cancelled");
}

/** Closed with its work done or given up. A task whose Agent did not start is open (`start_error`), unless related work
 *  finished it: the view says so. */
export const isClosed = (todo: Pick<Todo, "done_at" | "start_error" | "view">) => Boolean(todo.done_at || todo.start_error && todo.view?.phase === "done");

/** Closed, but not done: called off, or taken over by another task. */
export const closedUndone = (todo: Todo) => isCancelled(todo) || todo.view?.line?.key === "superseded";

export function todoClosedAt(todo: Pick<Todo, "cancelled_at" | "done_at">): number {
  return timeMs(todo.cancelled_at) || timeMs(todo.done_at);
}

export function compareTodosByCreation(a: Pick<Todo, "created_at" | "id">, b: Pick<Todo, "created_at" | "id">): number {
  return byTime(b.created_at, a.created_at) || a.id.localeCompare(b.id);
}

/** A parent's subtasks as they were laid out: the oldest first, and those made at once by their numbers (② before ⑪). */
export function compareSubtasks(a: Pick<Todo, "created_at" | "title" | "id">, b: Pick<Todo, "created_at" | "title" | "id">): number {
  const plain = (todo: Pick<Todo, "title">) => todo.title.normalize("NFKC");
  return byTime(a.created_at, b.created_at) || plain(a).localeCompare(plain(b), undefined, { numeric: true }) || a.id.localeCompare(b.id);
}

export function compareTodosByClosure(a: Todo, b: Todo): number {
  return (todoClosedAt(b) || timeMs(b.created_at)) - (todoClosedAt(a) || timeMs(a.created_at)) || a.id.localeCompare(b.id);
}

/** "Nobody is working on this" and why ("closed after an error"), for an open to-do the hub found orphaned; undefined
 *  for every other. A reason this page does not know leaves the lead alone. */
export function orphanedLine(todo: Pick<Todo, "orphaned" | "done_at">): { lead: string; reason: string } | undefined {
  if (!todo.orphaned || todo.done_at) return undefined;
  const reason = todo.orphaned.reason;
  return { lead: t("lib-todos.orphaned"), reason: reason === "error" || reason === "offline" || reason === "closed" ? t(`lib-todos.orphaned_${reason}`) : "" };
}

/** Stall reasons where what carried the to-do dropped out (Lost contact) rather than nothing picking it up (Stalled). */
const LOST_CONTACT: ReadonlySet<string> = new Set(["worker_offline", "worker_interrupted", "supervisor_gone"]);
const STALL_REASONS: ReadonlySet<string> = new Set([...LOST_CONTACT, "no_worker", "supervisor_idle", "wait_overdue", "supervision_stopped"]);
/** Those that say only that nobody set what comes next. The hub asks its supervisor then, and nothing has gone wrong until that
 *  changes nothing either (`escalated`). */
const NOTHING_SET: ReadonlySet<string> = new Set(["no_worker", "supervisor_idle"]);

/** Whether the hub's stall finding (`stalled`) holds for this to-do now: it is open and not cancelled, and, when its
 *  `status` is given, none of its Agents is working, waiting on something that brings it back or asking the owner — what
 *  the page sees live outranks the hub's last scan (the hub counts those Agents live too). Stopped supervision is the
 *  exception to "working": an Agent at work does not bring its supervisor back. */
export function isStalled(todo: Pick<Todo, "stalled" | "done_at" | "cancelled_at" | "done_by" | "supervision">, status?: string): boolean {
  if (!todo.stalled || todo.done_at || isCancelled(todo)) return false;
  if (status === "working") return todo.stalled.reason === "supervision_stopped";
  return status !== "waiting" && status !== "needs_you";
}

/** "Lost contact · its Agent went offline" or "Stalled · its wait is overdue": an open to-do the hub found nothing moves
 *  (isStalled), as orphanedLine says it; undefined for every other. Lost contact when its worker or supervisor Agent dropped
 *  out, else Stalled; a reason this page does not know leaves the lead alone. It goes ahead of a park (supervision.ts
 *  parkedLine says nothing for it) and of orphanedLine's finding. One that has not `failed` waits (NOTHING_SET). */
export function stalledLine(todo: Pick<Todo, "stalled" | "done_at" | "cancelled_at" | "done_by" | "supervision">, status?: string): { lead: string; reason: string; failed: boolean } | undefined {
  if (!isStalled(todo, status)) return undefined;
  const reason = todo.stalled?.reason ?? "";
  return {
    lead: LOST_CONTACT.has(reason) ? t("lib-todos.stalled_lost") : t("lib-todos.stalled"),
    reason: STALL_REASONS.has(reason) ? t(`lib-todos.stalled_${reason}`) : "",
    failed: !NOTHING_SET.has(reason) || Boolean(todo.stalled?.escalated),
  };
}

/**
 * The ask a to-do waits on, as GET /todos carries it: a deployed to-do's "Please verify" (no outcome), or a supervised
 * task's conclusion — `done`, `cannot` (cannot be done) or `decide` (needs the user's decision, with the option the
 * supervisor recommends when it has one). `verdict` is the line its Lark card says, in the request's language;
 * `asked_at` is the round, which POST /todos/{id}/accept takes back (an earlier round's is 409).
 */
export interface TodoAsk {
  /** The original form of a native question that expired into a to-do. */
  questions?: Question[];
  outcome?: "done" | "cannot" | "decide" | string;
  verdict: string;
  recommend?: string;
  asked_at: string;
  /** An owner-only terminal action on this task. Older decision cards can still name it as an option. */
  resume_terminal?: { machine_id: string; session_id: string };
  /** A decision's own fields (#3804), absent from an older hub and from an ask that is no decision: what is to be
   *  decided in one sentence, why only the owner can, the options (2 to 4, the recommended one first) with what each
   *  leads to, and what waiting costs. */
  question?: string;
  why_owner?: "irreversible" | "visible_to_others" | "priority" | "acceptance" | "only_owner_knows" | string;
  options?: AskOption[];
  cost_of_waiting?: string;
  /** Where the task came from and where it stands, as one line the hub wrote in the request's language; `from` and
   *  `stands` are its parts. */
  background?: string;
  from?: { conversation?: string; title?: string; main?: boolean; at?: string; message?: string; by_assistant?: boolean; started_by?: string };
  stands?: string;
  /** `default` "taken": the recommendation is taken at `deadline` when nobody answers; "never": it never is. */
  deadline?: string;
  default?: "taken" | "never" | string;
  /** The fixed answers supported alongside the decision's options. */
  responses?: string[];
  /** The fixed answer already given while the decision still waits (`explain_first`: Persona is to ask again with the
   *  background; the options stay answerable meanwhile). */
  response?: string;
}

/** One option of a decision: its label, which is the answer, and what choosing it leads to. */
export interface AskOption {
  label: string;
  leads_to?: string;
}

/** The ask a to-do waits on, when the hub supplied its verdict and round. */
export function openAsk(todo: Pick<Todo, "id" | "ask">): TodoAsk | undefined {
  const ask = todo.ask;
  if (ask?.outcome === "decide" && !todo.id.startsWith("todo_od_") && !todo.id.startsWith("todo_ask_")) return undefined;
  return ask?.verdict && ask.asked_at ? ask : undefined;
}

/** The tone of the ask's verdict. */
export function askTone(ask: TodoAsk): "attention" | "red" | "green" {
  return ask.outcome === "decide" ? "attention" : ask.outcome === "cannot" ? "red" : "green";
}

/** A chat thread a todo is bound to: the channel, the chat and the thread in it name it; the title is only a label. */
export interface TodoThread {
  channel: string;
  chat_id: string;
  thread_id: string;
  title: string;
}

export interface TodoDelivery {
  state: "live" | "pr" | "merged" | "off" | "none" | string;
  gate?: string;
  /** Who can unhold it. `supervisor` (#13191): an owner hold an Agent reported on a supervised task that its supervisor
   *  has not reviewed yet; it is not the owner's until the supervisor opens a decision. Only `user` is the owner's. */
  unblock?: "user" | "agent" | "other" | "supervisor" | string;
  at?: string;
}

/** A completion check: `verdict` is `done`, `not_done`, `waiting`, `needs_user`, `undelivered` or `unsure` (others may
 *  come); `reason` is the judge's line in the user's language; `work_since` the start of the work it judged. */
interface TodoCheck {
  verdict: string;
  reason?: string;
  at: string;
  work_since?: string;
}

/** A task whose work is finished but held short of live (stopped at a PR, merged, off by default), open or accepted
 *  and closed since; else null. */
export function heldDelivery(todo: Todo): TodoDelivery | null {
  const d = todo.delivery;
  // accepted work stays held short of live after it closed (the manager clears its gate and who unblocks it then);
  // a cancellation shipped nothing
  if (!d || isCancelled(todo)) return null;
  return d.state === "pr" || d.state === "merged" || d.state === "off" ? d : null;
}

export type TodoStatus = "done" | "needs_you" | "interrupted" | "usage_limit" | "unread" | "working" | "waiting" | "follow_up" | "not_started" | "failed";

/** A status's tone. `blue` is a legitimately parked to-do's (todoLook): no status has it
 *  of its own. A stall that failed (stalledLine) is `red`. */
export type TodoTone = "red" | "green" | "amber" | "idle" | "off" | "blue";

/** Finished work that still waits to be looked at: its supervisor's review, its own ask to verify or acknowledge, or a
 *  live delivery nobody accepted (#4896), as the manager's view reads it finished. */
export function awaitsReview(todo: Todo): boolean {
  return Boolean(todo.view?.reason.startsWith("finished_")) &&
    (reviewState(todo) === "pending_review" || !!openAsk(todo) || todo.delivery?.state === "live");
}

/** Each status's word and tone. What a waiting one waits for is said in a line of its own (lib/waits.ts). */
export const TODO_STATUS_INFO: Record<TodoStatus, { label: string; tone: TodoTone }> = {
  done: { label: stateName("done"), tone: "off" },
  needs_you: { label: stateName("needs_you"), tone: "amber" },
  interrupted: { label: stateName("interrupted"), tone: "red" },
  usage_limit: { label: t("lib-usage-limit.short"), tone: "amber" },
  unread: { label: stateName("unread"), tone: "green" },
  working: { label: stateName("working"), tone: "amber" },
  waiting: { label: stateName("waiting"), tone: "idle" },
  follow_up: { label: stateName("follow_up"), tone: "idle" },
  not_started: { label: stateName("not_started"), tone: "off" },
  failed: { label: stateName("failed"), tone: "red" },
};

export type SessionLookup = ((mid: string, sid: string) => Session | undefined) & {
  /** Exact pending-card lookup, present when the caller supplied its current interaction list. */
  interaction?: (id: string) => Interaction | undefined;
  /** The computer has listed its sessions and this is none of them (archived, deleted, no longer listed), so it is at work on
   *  nothing. Without this, a session with no row is one the page has not read yet. */
  gone?: (mid: string, sid: string) => boolean;
};

/** The hub closed it because its task's work was judged finished; reopening undoes it. */
export function isAutoDone(todo: Todo): boolean {
  return Boolean(todo.done_at) && todo.done_by === "auto";
}

/** Its supervisor closed it after reviewing the work (done_by review, #3124). */
function isReviewDone(todo: Todo): boolean {
  return Boolean(todo.done_at) && todo.done_by === "review";
}

/** The status's word for this to-do, and the tone it is drawn in: "Auto-completed" for one the hub
 *  closed, "Accepted" for one its supervisor did. A stalled one says so (stalledLine: Lost contact or Stalled), in red once it failed,
 *  ahead of all but a cancellation. A supervised to-do none of whose Agents runs or asks says where its review holds it:
 *  Waiting, in the blue of a wait, or Rework round N. The tone is else the status's. */
export function todoLook(todo: Todo, status: TodoStatus): { label: string; tone: TodoTone } {
  const look = statusLook(todo, status);
  return { label: look.label, tone: look.tone ?? TODO_STATUS_INFO[status].tone };
}

function statusLook(todo: Todo, status: TodoStatus): { label: string; tone?: TodoTone } {
  if (isCancelled(todo)) return { label: t("lib-todos.review_cancelled") };
  const launch = status === "not_started" && todoLaunchState(todo);
  if (launch) return { label: launchLabel(launch), tone: "idle" };
  const stall = stalledLine(todo, status);
  if (stall) return { label: stall.lead, tone: stall.failed ? "red" : undefined };
  if (todo.view?.reason === "owner_decides" && !todo.done_at) return { label: t("work-entry.pending") };
  if (awaitsReview(todo)) return { label: t("assistant-tasks.review_pending") };
  if (status === "done" && isReviewDone(todo)) return { label: t("lib-todos.review_done") };
  if (atRest(status) && !openAsk(todo)) {
    const review = reviewState(todo);
    if (review === "parked") return { label: stateName("waiting"), tone: "blue" };
    if (review === "rework") return { label: t("assistant-tasks.review_rework", { round: todo.supervision?.round ?? 1 }) };
  }
  return { label: status === "done" && isAutoDone(todo) ? t("lib-todos.auto_done") : TODO_STATUS_INFO[status].label };
}

/** None of its Agents runs, asks or is cut short: its state is what holds it, not what its Agents do. */
function atRest(status: TodoStatus): boolean {
  return status === "follow_up" || status === "not_started";
}

export function withInteractionLookup(base: SessionLookup, interactions: readonly Interaction[]): SessionLookup {
  const lookup: SessionLookup = (mid: string, sid: string) => base(mid, sid);
  // Resolve explicit card IDs against the current interaction list.
  lookup.interaction = (id) => interactions.find((ix) => ix.id === id);
  return lookup;
}

export function makeSessionLookup(sessions: Session[] | Record<string, Session[]>, interactions?: readonly Interaction[]): SessionLookup {
  let base: SessionLookup;
  if (Array.isArray(sessions)) {
    const map = new Map<string, Session>();
    for (const s of sessions) map.set(`${s.machine_id}/${s.session_id}`, s);
    base = (mid, sid) => map.get(`${mid}/${sid}`);
  } else {
    base = (mid, sid) => (sessions[mid] ?? []).find((s) => s.session_id === sid);
  }
  return interactions ? withInteractionLookup(base, interactions) : base;
}

function todoAgentState(s: Session, lookup?: SessionLookup): AgentState {
  const id = s.work?.interaction_id;
  // The card can be withdrawn before the cached session's owner-wait projection catches up.
  if (s.status === "working" && s.state === "needs_you" && id && lookup?.interaction && !lookup.interaction(id)) {
    return foldedState({ ...s, state: "working" });
  }
  return foldedState(s);
}

/** A pending launch before the to-do has a worker. Older projections can still name unmet prerequisites. */
export function todoLaunchState(todo: Todo): TodoLaunchState | undefined {
  if (todo.done_at || todo.start_error || todo.agents?.some((a) => !a.released_at && !a.dismissed_at && !isSupervisorAgent(a))) return;
  if (todo.prerequisite_blockers?.length) return "waiting_prerequisites";
  switch (todo.launch_state) {
    case "waiting_prerequisites": case "starting": case "queued": case "unconfirmed": return todo.launch_state as TodoLaunchState;
  }
}

/** The first readable prerequisite and how many the task still needs. */
export function prerequisiteLine(ids: readonly string[] | undefined, todos: readonly Todo[]): string | undefined {
  if (!ids?.length) return;
  for (const id of ids) {
    const title = todos.find((todo) => todo.id === id)?.title.trim();
    if (title) return ids.length === 1 ? t("assistant-tasks.status_prerequisite_single", { title })
      : t("assistant-tasks.status_prerequisite_multiple", { title, total: ids.length });
  }
}

/** Why an Agent at rest comes back by itself: its own timer, a command that only waits, or the hub's retry. */
const WAKES: ReadonlySet<string> = new Set(["timer", "command", "background"]);

/** A to-do's state, read off the manager's view: whether something waits on the owner, works, waits or finished is the
 *  view's to say. A run cut off is the owner's Interrupted only while the view files it under Needs you; its supervisor
 *  or Main works on any other, and Main on a failed start the view files under Working. What nothing works on is Follow
 *  up once somebody was on it, else Not started. `lookup`, the Agents
 *  with the cards answered here applied (session-answers.ts): once every Agent the view says asks is back at work, so is
 *  the to-do, until the manager's next view says it (#4186). */
export function todoStatus(todo: Todo, lookup?: SessionLookup): TodoStatus {
  const v = todo.view;
  if (todo.start_error && v?.phase !== "working") return "failed";
  if (todo.done_at) return "done";
  if (v?.phase === "needs_you") {
    const answered = v.reason === "agent_asks" && v.asks?.every((ask) => ask.run && lookup?.(ask.run.machine_id, ask.run.session_id)?.state === "working");
    return answered ? "working" : v.reason === "interrupted" ? "interrupted" : "needs_you";
  }
  if (todoLaunchState(todo)) return "not_started";
  if (v?.reason === "usage_limit") return "usage_limit";
  if (v?.phase === "working") return "working";
  if (v?.phase === "waiting" && (WAKES.has(v.reason) || v.line?.key === "run_waits")) return "waiting";
  if (v?.phase === "ready") return "unread";
  return countedAgents(todo).length || responsibleOf(todo) ? "follow_up" : "not_started";
}

/** The agent stopped on a model API error (the hub's turn_error): cut off, not finished (#1516). */
export function interruptedAgent(s?: Session): boolean {
  if (!s?.turn_error || usageLimitAgent(s)) return false;
  const st = stateOf(s);
  return st === "unread" || st === "idle";
}

/** The hub's own word on a turn that had no output at all (#10187): `no_output` (the model service answered nothing) or
 *  `stopped` (Persona's Stop interrupted it with its conversation). Not a model API error: its turn_error is a sentence
 *  in the user's language, said as it is. */
const SILENT_TURN_KINDS: ReadonlySet<string> = new Set(["no_output", "stopped"]);

/** Why the model service cut the agent off (#1516), in words, and whether "Continue" can help (a login or a bad request is
 *  not fixed by going on); undefined when it was not cut off. A turn with no output says the hub's sentence for it. */
export function interruption(s?: Session): { reason: string; canContinue: boolean; invalid?: boolean } | undefined {
  if (!interruptedAgent(s)) return undefined;
  if (s?.turn_error_kind === "unrecoverable" || s?.turn_error_code === "compaction_sealed" || unrecoverableError(s?.turn_error)) {
    return { reason: t("lib-api-errors.conversation_invalid"), canContinue: false, invalid: true };
  }
  if (SILENT_TURN_KINDS.has(s?.turn_error_kind ?? "")) return { reason: s!.turn_error!.trim(), canContinue: true };
  const info = parseAPIError(s?.turn_error);
  return { reason: info?.reason ?? t("lib-todos.model_request_failed"), canContinue: !info || retryable(info) };
}

/** The local midnight starting a todo's due_date ("YYYY-MM-DD"), in ms; undefined without a readable one. */
export function todoDueDay(todo: Todo): number | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(todo.due_date ?? "");
  if (!m) return undefined;
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3])).getTime();
}

/** The moment a todo is due by, in ms: its due_at, or the end of its due day; undefined without either. */
export function todoDueBy(todo: Todo): number | undefined {
  if (todo.due_at) {
    const at = Date.parse(todo.due_at);
    if (!Number.isNaN(at)) return at;
  }
  const day = todoDueDay(todo);
  if (day === undefined) return undefined;
  const end = new Date(day);
  end.setDate(end.getDate() + 1);
  return end.getTime() - 1000;
}

/**
 * Finds the most pressing agent of a todo and its summary
 */
export function mostUrgentAgent(
  todo: Todo,
  lookup?: SessionLookup,
): { agent: TodoAgent; session?: Session; status: AgentState | "failed" } | null {
  const active = countedAgents(todo);
  if (active.length === 0) return null;

  const score = (st: AgentState | "failed", s?: Session) => {
    if (interruptedAgent(s)) return 3.5; // after one waiting on the user, before one done
    if (usageLimitAgent(s)) return 3.4;
    switch (st) {
      case "needs_you":
        return 4;
      case "unread":
        return 3;
      case "working":
        return 2;
      case "failed":
        return 1;
      default:
        return 0;
    }
  };

  let best: { agent: TodoAgent; session?: Session; status: AgentState | "failed" } | null = null;
  let bestScore = -1;

  for (const a of active) {
    const s = lookup?.(a.machine_id, a.session_id);
    const st: AgentState | "failed" = a.start_error ? "failed" : s ? todoAgentState(s, lookup) : "offline";
    const sc = score(st, s);
    if (sc > bestScore || !best) {
      bestScore = sc;
      best = { agent: a, session: s, status: st };
    }
  }

  return best;
}

// ── Decision log (#1618) ───────────────

/** A recorded choice or outcome, with its source and the actor projected by the Manager. */
export interface TodoDecision {
  id: string;
  todo_id: string;
  question: string;
  choice: string;
  reason: string;
  source: "manual" | "card" | "outcome" | "agent" | "thread" | "supervisor" | (string & {});
  actor?: "owner" | "supervisor" | "worker" | (string & {});
  source_machine: string;
  source_session: string;
  /** The question card (interaction id) it was answered in; empty for one written by hand. */
  source_message: string;
  /** The earlier decision this one replaces. */
  supersedes_id: string;
  /** The newest decision that replaces this one; empty while it is in effect. */
  superseded_by: string;
  created_at: string;
  /** Completion time for an outcome written by Persona, which may be recorded later. */
  phase_completed_at?: string;
}

export function decisionActor(decision: TodoDecision): "owner" | "supervisor" | undefined {
  if (decision.actor === "owner") return "owner";
  if (decision.actor === "supervisor") return "supervisor";
  if (decision.actor) return undefined;
  if (decision.source === "supervisor") return "supervisor";
  if (decision.source === "manual" || decision.source === "card" || decision.source === "thread") return "owner";
}

/** How a to-do's Decisions list is shown (#6447): the first few, the
 *  default each time a to-do opens; every one; or none, folded under its title. */
export type DecisionsView = "first" | "all" | "folded";
/** How many decisions the list shows before Show all. */
export const DECISIONS_FIRST = 5;

/** What `view` shows of `list` (the current decisions, or the full history), in its order. */
export function shownDecisions<T>(list: readonly T[], view: DecisionsView): T[] {
  if (view === "folded") return [];
  return view === "first" ? list.slice(0, DECISIONS_FIRST) : [...list];
}

/** Every decision of a todo, oldest first, superseded ones included (`superseded_by` set). */
export async function fetchTodoDecisions(todoId: string): Promise<TodoDecision[]> {
  const r = await api<{ decisions: TodoDecision[] }>(`/todos/${enc(todoId)}/decisions?all=1`);
  return r.decisions ?? [];
}

/**
 * Which todo a project hangs on:
 * returns the unfinished Todo that holds the project (machineId, spaceName).
 */
export function findTodoForSpace(todos: Todo[], machineId: string, spaceName: string): Todo | undefined {
  if (!machineId || !spaceName) return undefined;
  for (const t of todos) {
    if (t.done_at) continue;
    if (t.spaces?.some((sp) => sp.machine_id === machineId && sp.space === spaceName)) {
      return t;
    }
  }
  return undefined;
}

/**
 * Check if an error from the spaces (or decisions, #1618) endpoints is a legacy hub 404 (route does not exist).
 * In Persona hub, jsonRouteErrors produces code === "not_found" and error === "Not Found"
 * for unregistered routes. Handlers themselves return specific messages like "todo not found"
 * or a localized "todo does not exist". Only a route-level 404 (code === "not_found" and error === "Not Found", or non-JSON 404)
 * marks the hub as legacy; other 404s are ordinary business failures (#881 review).
 */
export function isLegacySpacesRouteError(e: unknown): boolean {
  if (!(e instanceof ApiError) || e.status !== 404) return false;
  if (!e.isJson) return true;
  return e.body?.code === "not_found" && e.body?.error === "Not Found";
}

/**
 * Check whether todos data supports the spaces field (legacy hub compatibility).
 * An empty list is treated as unknown/unsupported (returns false).
 * Only returns true if at least one todo explicitly contains a spaces array.
 */
export function isSpacesSupported(todos: Todo[]): boolean {
  if (todos.length === 0) return false;
  return todos.some((t) => "spaces" in t && Array.isArray(t.spaces));
}

/** An agent going on ("Needs you" / "Working") that no task has (#1113, iOS DockAgent). */
interface DockAgent {
  session: Session;
  state: "needs_you" | "working";
}

/**
 * Every agent going on that no task stands for — the ones opened by hand on the Agents page — waiting
 * for the user first, then the newest in its state. Persona's own conversations are not agents. A
 * task's agents (a task not done, from any conversation) are its pill already; an agent the hub tags with a todo shows
 * only when that todo was made by hand, so a task the todo list has not caught up with stays out too. A child session
 * folded under one of them is no entry of its own: its parent's entry carries its state (#5120).
 */
const dockTodosCache = new WeakMap<readonly Todo[], { taskAgents: ReadonlySet<string>; manual: ReadonlySet<string> }>();

function dockTodoSets(todos: readonly Todo[]) {
  let cached = dockTodosCache.get(todos);
  if (!cached) {
    const taskAgents = new Set<string>();
    const manual = new Set<string>();
    for (const t of todos) {
      if (!t.origin) manual.add(t.id);
      else if (!t.done_at) for (const a of t.agents ?? []) if (!a.released_at) taskAgents.add(`${a.machine_id}/${a.session_id}`);
    }
    cached = { taskAgents, manual };
    dockTodosCache.set(todos, cached);
  }
  return cached;
}

export function dockAgents(sessions: Session[], todos: readonly Todo[]): DockAgent[] {
  sessions = foldRows(sessions);
  const { taskAgents, manual } = dockTodoSets(todos);
  const out: DockAgent[] = [];
  for (const s of sessions) {
    if (s.assistant) continue;
    const state = stateOf(s);
    if (state !== "needs_you" && state !== "working") continue;
    if (taskAgents.has(`${s.machine_id}/${s.session_id}`)) continue;
    if (s.todo && !manual.has(s.todo.id)) continue;
    out.push({ session: s, state });
  }
  return out.sort(
    (a, b) =>
      (a.state === "needs_you" ? 0 : 1) - (b.state === "needs_you" ? 0 : 1) ||
      byTime(b.session.state_since, a.session.state_since) ||
      `${a.session.machine_id}/${a.session.session_id}`.localeCompare(`${b.session.machine_id}/${b.session.session_id}`),
  );
}
