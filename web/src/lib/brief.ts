// A task's brief (#3822): one record per piece of work, made when it is
// handed out and never rewritten. The hub sends it on a plan's task before it starts (`tasks[i].brief`) and on a
// to-do (`brief`, with the `lineage` of the to-dos that worked for it). Types and the reading of them only: nothing
// here says a word, so the first screen can name the types without the strings (views/assistant/TaskBrief.tsx draws).

/** The owner's message that led to the task, as they wrote it (`truncated`: the hub kept its first 2000 characters). */
interface BriefRequest {
  text: string;
  truncated?: boolean;
  at: string;
  conversation?: string;
  message_id?: string;
}

/** One entry of a brief's log: a scope/estimate change, a clock checkpoint, or a supervisor Agent action. */
export interface BriefEvent {
  at: string;
  kind: "scope" | "estimate" | "overdue" | "estimate_due" | "supervision" | (string & {});
  todo_id?: string;
  by?: string;
  change?: string;
  why?: string;
  done_when?: string[];
  expect_minutes?: number;
  added?: string[];
  dropped?: string[];
  approval?: BriefRequest;
  auto?: boolean;
  act?: "send" | "rework" | "answer" | "escalate" | "attach" | "detach" | "move" | (string & {});
  member?: string;
  round?: number;
  rework_kind?: string;
}

type CriterionState = "met" | "not_met" | "unchecked" | "dropped";

/** One criterion when the work ended (or, on a receipt, as it stood when the agent stopped). */
export interface BriefCriterion {
  criterion: string;
  state: CriterionState | (string & {});
  evidence?: string;
  /** dropped: the scope change that dropped it, and when. */
  change?: string;
  changed_at?: string;
}

/** How the work ended against its brief: each criterion, then what was done beyond it. */
export interface BriefResult {
  at: string;
  todo_id?: string;
  by?: string;
  verdict?: string;
  criteria: BriefCriterion[];
  also_done?: string[];
}

type BriefStarter = "owner" | "assistant" | "leader" | "routine" | "hub" | "unknown";

export interface TaskBrief {
  id: string;
  created_at: string;
  request?: BriefRequest;
  started_by: BriefStarter | (string & {});
  trigger?: string;
  trigger_title?: string;
  reason?: string;
  conversation?: string;
  done_when?: string[];
  expect_minutes?: number;
  /** Made later for a task from before briefs: `handover` is the prompt its agent got, not the owner's words. */
  reconstructed?: boolean;
  handover?: string;
  log?: BriefEvent[];
  result?: BriefResult;
  /** `done_when` and `expect_minutes` as the scope changes left them. */
  criteria?: string[];
  expect_minutes_now?: number;
  clock_at?: string;
  due_at?: string;
  /** It ran past its clock and its supervisor was told. */
  overdue_at?: string;
}

/** One to-do of a brief's lineage: who worked on it, from when to when, and why it stopped. */
export interface LineageStep {
  todo_id: string;
  title?: string;
  agent?: string;
  machine?: string;
  session_id?: string;
  started: string;
  ended?: string;
  why?: string;
  continues?: string;
  superseded_by?: string;
  /** The to-do the lineage was asked for. */
  current?: boolean;
}

/** The criteria in effect now (a hub that sends none: as the brief was made). */
export function briefCriteria(brief: TaskBrief): string[] {
  return brief.criteria ?? brief.done_when ?? [];
}

/** How the work of to-do `id` ended against its brief: the brief's result when it is this to-do's; a to-do another
 *  took the work over from has none (the result is that one's). */
export function resultOf(todo: { id: string; brief?: TaskBrief } | undefined): BriefResult | undefined {
  const r = todo?.brief?.result;
  return r && Array.isArray(r.criteria) && (!r.todo_id || r.todo_id === todo?.id) ? r : undefined;
}

/** What a finished to-do's result says that its criteria list (the supervision ledger's, #3635) cannot: the criteria a
 *  scope change dropped, each with the change, and what was done beyond the brief. Undefined when there is neither. */
export function resultExtras(todo: { id: string; brief?: TaskBrief } | undefined): { dropped: BriefCriterion[]; alsoDone: string[] } | undefined {
  const r = resultOf(todo);
  const dropped = r?.criteria.filter((c) => c.state === "dropped") ?? [];
  const alsoDone = r?.also_done ?? [];
  return dropped.length || alsoDone.length ? { dropped, alsoDone } : undefined;
}
