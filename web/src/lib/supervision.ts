import { formatDate, t } from "../i18n";
import { waitName } from "./state-labels";
import type { Todo } from "./todos";

// A task the main conversation supervises (#3124): what done means, where its review
// stands, and the reviews so far. Only such tasks carry `supervision`; an older hub sends none.

export type ReviewState = "" | "ready_for_main_closeout" | "pending_review" | "rework" | "parked" | "accepted" | "cancelled";

/** What a parked task waits for (#3804): the reason in one sentence, until when,
 *  what kind of thing it waits on, and how many times in a row it was parked with no agent turn in between. */
export interface Parked {
  reason: string;
  until: string;
  waiting_on: "owner_priority" | "someone_else" | "external_event" | "date" | "todo_handoff";
  count: number;
  /** Source-backed account recorded by task_review, not a provider receipt fetched by the hub. */
  evidence?: ParkEvidence;
  handoff?: { todo_id: string; title: string; check: string };
  /** What it waits on outside in the words of whoever parked it (task_review wait): free text, drawn as it is. */
  label?: string;
  summary?: string;
  actor?: string;
  link?: string;
  /** The condition watch that probes it. */
  watch?: string;
}

export interface ParkContact {
  channel: string;
  url: string;
  sender: string;
  sent_at: string;
  request: string;
  status: string;
}

export interface ParkEvidence {
  kind: "person_reply" | "merge_review" | "external_event" | "date";
  target: string;
  url?: string;
  wake: string;
  contact?: ParkContact;
  ready?: boolean;
  /** external_event only: the exact pending worker interaction the hub verified for this park. */
  interaction_id?: string;
  /** Recording conversation, not the person who sent the request. */
  recorded_by?: string;
}

export interface ReviewCheck {
  criterion: string;
  met: boolean;
  evidence?: string;
}

export interface TaskReview {
  at: string;
  verdict: "ready_for_main_closeout" | "accepted" | "rework" | "needs_user" | "parked" | "cancelled";
  /** "reviewer": a rework the independent reviewer's findings started (#2173); "hub": accepted by the hub's own checks;
   *  "judge": the done judge's acceptance; absent: the supervisor's. */
  by?: string;
  round?: number;
  rework_kind?: string;
  checks?: ReviewCheck[];
  note?: string;
  reason?: string;
  recommend?: string;
  options?: { label: string; leads_to?: string }[];
  until?: string;
  waiting_on?: Parked["waiting_on"];
  parks?: number;
  evidence?: ParkEvidence;
}

/** A typed check declared for one criterion; the hub runs it itself and records the result as its own evidence. */
export type CheckKind = "pr_merged" | "ci_green" | "deployed" | "http";

export interface CriterionCheck {
  criterion: string;
  kind: CheckKind;
  arg?: string;
}

export interface ExecutionPause {
  machine_id: string;
  session_id: string;
  at: string;
  count: number;
  limit: number;
}

export interface SupervisionRun {
  at: string;
  duration_ms: number;
  signals?: string[];
  summary?: { action: string; detail?: string };
  /** The supervising session (machine/session) whose turn it was; absent on older hubs. */
  actor?: string;
}

export interface Supervision {
  execution_pauses?: ExecutionPause[];
  control_phase?: "running" | "waiting_human" | "waiting_external" | "ready_for_review" | "done" | (string & {});
  supervisor: string;
  /** "auto" when the hub attached the supervisor Agent by itself; "plan" and "explicit" otherwise. Absent on older hubs. */
  supervisor_source?: "auto" | "plan" | "explicit" | string;
  /** Per-task override of assistant.todo_supervisor: false keeps review in Main; true requests a supervisor Agent. */
  auto_supervisor?: boolean;
  /** The conversation that supervised before the supervisor Agent, where decisions go. */
  above?: string;
  /** Typed checks declared per criterion text. Absent on older hubs. */
  checks?: CriterionCheck[];
  done_when?: string[];
  /** Latest per-entry reports/checks. Absent on older hubs; done_when owns text and order. */
  criteria?: CriterionStatus[];
  expect_minutes?: number;
  state?: ReviewState;
  /** Its supervisor Agent's open question or blocker to Main or the owner (report_to_supervisor): the report's text in a
   *  line and when. It waits on them until the owner or Main answers, a decision is recorded or it is reviewed again.
   *  Absent when none is open, and on an older hub. */
  escalation?: SupervisionEscalation;
  /** Present while `state` is "parked": what the task waits for. Absent otherwise, and on an older hub. */
  parked?: Parked;
  round?: number;
  reviews?: TaskReview[];
  runs?: SupervisionRun[];
  run_started_at?: string;
  run_started_signals?: string[];
  next_check_at?: string;
  updated_at?: string;
  /** When the task entered `pending_review`; absent in every other state, and from an older hub. The web lists every
   *  review alike (Persona reviewing, #8678); Android and Apple read it to tell an overdue one. */
  pending_since?: string;
  /** What its agent last reported to Persona (report_to_supervisor); kept by the hub while it runs. */
  progress?: TaskProgress;
}

export interface SupervisionEscalation {
  kind: "question" | "blocked" | (string & {});
  text: string;
  at: string;
}

interface CriterionStatus {
  criterion: string;
  state: "pending" | "met" | "not_met";
  evidence?: string;
  at?: string;
  /** agent:<machine>/<session>, supervisor:<conversation>, or judge. */
  by?: string;
}

type ReportKind = "progress" | "question" | "blocked" | "done";

/** A supervised task's agent's latest report: what it said in a line. */
interface TaskProgress {
  kind: ReportKind;
  /** The agent's own words, in one line. */
  text: string;
  /** The report paraphrased in one sentence in the user's language (#3181); absent until the hub's model wrote it, with
   *  no model, or on an older hub. */
  line?: string;
  /** The report as the agent wrote it (Markdown); absent when it is `text`, or on an older hub. */
  detail?: string;
  at?: string;
}

/** Whether its supervisor accepted it. Reopening ends an acceptance, so only a closed to-do has one. */
export function acceptanceStands(todo: { supervision?: Supervision }): boolean {
  return todo.supervision?.state === "accepted";
}

/** The review state that holds now: how a closed task was reviewed, or where an open one stands. A verified task waits
 *  for Main's closeout as for any review; a park an open question overtook holds nothing. */
export function reviewState(todo: Pick<Todo, "done_at"> & { supervision?: Supervision }): ReviewState {
  const st = todo.supervision?.state ?? "";
  if (todo.done_at) return st === "accepted" || st === "cancelled" ? st : "";
  if (st === "ready_for_main_closeout") return "pending_review";
  return st === "parked" && (!todo.supervision?.parked || todo.supervision.escalation) ? "" : st;
}

/** A legitimate park's word (#3804): Parked for one that waits only for a date, Waiting on external for one that waits
 *  on someone, an outside event, a PR or CI, or a prerequisite to-do. Drawn in the blue of a wait outside, never over a stalled to-do (todos.ts stalledLine). */
export function parkedLabel(sup: Supervision | undefined): string {
  return sup?.parked?.waiting_on === "date" ? t("assistant-tasks.review_parked") : waitName("external");
}

/** "Parked until Nov 14, 9:00 AM · The design team has to pick the icon set first": a parked task in a line, for its
 *  row among the tasks in progress and for its page; undefined for a task that is not parked, and for one the hub found
 *  stalled (`stalled`, todos.ts stalledLine): its park no longer holds it, so the stall is said instead. */
export function parkedLine(todo: (Pick<Todo, "done_at" | "stalled"> & { supervision?: Supervision }) | undefined): string | undefined {
  const p = todo?.supervision?.parked;
  if (!todo || !p || todo.stalled || reviewState(todo) !== "parked") return undefined;
  const time = formatDate(p.until, { dateStyle: "medium", timeStyle: "short" });
  return time ? t("assistant-tasks.review_parked_until", { time, reason: p.reason }) : t("assistant-tasks.review_parked_reason", { reason: p.reason });
}

export function controlWaitLabel(todo: Pick<Todo, "done_at" | "supervision">): string | undefined {
  if (todo.done_at) return undefined;
  switch (todo.supervision?.control_phase) {
    case "waiting_human": return t("assistant-tasks.control_waiting_human");
    case "waiting_external": return t("assistant-tasks.control_waiting_external");
  }
}

/** `claimed`: its own Agent says it is met and nobody has checked that. `recheck`: sent back, and handed in again since. */
export type CheckMark = "met" | "claimed" | "missing" | "recheck" | "open" | "unchecked";

export interface ChecklistEntry {
  criterion: string;
  mark: CheckMark;
  evidence?: string;
  /** `recheck` only: the round whose review `evidence` is from. */
  round?: number;
  at?: string;
  by?: string;
}

/** The hub keeps what an Agent reports of its own work as `met` too, and says so by who recorded it (criteria/ledger.go
 *  ByAgent). An older hub names nobody: that counts as checked, as it always did. */
const selfReported = (by: string | undefined) => Boolean(by?.startsWith("agent:"));

/**
 * Current criterion progress, independent of the task's acceptance. Older hubs
 * omit criteria: retain their review-derived display, including unchecked entries
 * added after a standing acceptance (#3156).
 */
export function checklist(sup: Supervision | undefined): ChecklistEntry[] {
  if (!sup) return [];
  const criteria = sup.done_when ?? [];
  const current = criteria.length ? sup.criteria : undefined;
  const latest = new Map<string, ChecklistEntry>();
  const again = sup.state === "pending_review";
  const round = again ? sup.reviews?.findLast((r) => r.verdict === "rework")?.round ?? sup.round : undefined;
  for (const c of current ?? sup.reviews?.flatMap((r) => r.checks ?? []) ?? []) {
    const state = "state" in c ? c.state : c.met ? "met" : "not_met";
    // an acceptance takes the Agent's word for what nobody checked one by one
    const mark = state === "met" ? "by" in c && selfReported(c.by) && sup.state !== "accepted" ? "claimed" : "met" : state !== "not_met" ? "open" : again ? "recheck" : "missing";
    latest.set(c.criterion, {
      criterion: c.criterion,
      mark,
      evidence: c.evidence || undefined,
      ...(mark === "recheck" && round ? { round } : {}),
      ...("state" in c ? { at: c.at, by: c.by } : {}),
    });
  }
  const settled = !current && acceptanceStands({ supervision: sup });
  return [
    ...criteria.map((criterion): ChecklistEntry => latest.get(criterion) ?? { criterion, mark: settled ? "unchecked" : "open", evidence: undefined }),
    ...(current ? [] : [...latest.values()].filter((c) => !criteria.includes(c.criterion))),
  ];
}

/** The latest review, if any. */
export function latestReview(sup: Supervision | undefined): TaskReview | undefined {
  const list = sup?.reviews ?? [];
  return list[list.length - 1];
}

/** How far the checking of a supervised task is: its Agent says so (`claimed`), its supervisor is at it (`checked`), sent
 *  it back (`rework`) or found all of it met (`verified`), or the main conversation took it (`accepted`). */
export interface CheckStanding {
  is: "claimed" | "checked" | "rework" | "verified" | "accepted";
  /** Criteria somebody other than its own Agent found met, of all. Those a standing acceptance left unchecked are not
   *  counted (an accepted task reads "5/5", not "5/8"). */
  count: string;
  /** How many more only its own Agent says are met. */
  claimed: number;
  /** The one wording of it in a row and in its Agent's line. */
  words: string;
}

/** Undefined for a task with nothing to check. The review state is the hub's; nothing here infers a verdict. */
export function checkStanding(sup: Supervision | undefined): CheckStanding | undefined {
  const list = checklist(sup).filter((c) => c.mark !== "unchecked");
  const of = (n: number) => `${n}/${list.length}`;
  const claimed = list.filter((c) => c.mark === "claimed").length;
  const met = list.filter((c) => c.mark === "met").length;
  const count = of(met);
  if (sup?.state === "accepted") return { is: "accepted", count, claimed, words: t("assistant-tasks.review_accepted") };
  if (!sup || !list.length) return undefined;
  if (sup.state === "rework") return { is: "rework", count, claimed, words: t("cockpit.checked_rework", { count, round: sup.round || 1 }) };
  if (sup.state === "ready_for_main_closeout") return { is: "verified", count, claimed, words: t("cockpit.checked_all", { count }) };
  if (claimed) return { is: "claimed", count, claimed, words: t("cockpit.claimed", { count: of(claimed + met) }) };
  return { is: "checked", count, claimed, words: t("cockpit.checked", { count }) };
}

