import { confirmedDelivery, decodeRefusalCode, decodeRefusalReason, decodeWorkReceipt, receiptID, type WorkReceipt } from "./work-receipt";
import { decodeLegacyWorkReceipt } from "./legacy-work-receipt";
import { workProcessAddress } from "./persona-action-cards";
import { isRecord, parseCallArgs, toolString } from "./persona-tool-address";
import type { FeedItem, TaskPlan } from "./feed";
import type { Item } from "./types";
import type { Step } from "./timeline-types";
import { toolReference } from "./tool-association";
import { workToolFailed } from "./tool-outcome";
import { decodeSessionAddress } from "./session-address";

export { workToolFailed } from "./tool-outcome";

type ToolStep = Extract<Step, { kind: "tool" }>;

type CollaborationAction = "start" | "send" | "dispatch" | "handoff" | "stop";
export type ProcessCardAction = CollaborationAction | `${CollaborationAction}_failed` | "schedule" | "cancel";
export type DispatchFailureReasonKind = "owner_input" | "too_long" | "cycle" | "invalid_params" | "computer" | "offered" | "generic";

/** A failed task_plan or dispatch's plain-language reason: its refusal code (workRefusal), else the code its words name. */
export function dispatchFailureReasonKind(code: string | undefined, raw?: string): DispatchFailureReasonKind {
  switch (code ?? legacyDispatchRefusal(raw)) {
    case "direct_owner_input_required":
      return "owner_input";
    case "too_long":
      return "too_long";
    case "dependency_cycle":
      return "cycle";
    case "computer_unavailable":
      return "computer";
    case "invalid_arguments":
      return "invalid_params";
    case "agent_offered":
      return "offered";
    default:
      return "generic";
  }
}

// A refused result without a code was written before the hub gave refusals one, or by a runtime that records an error
// result as its text alone (Claude Code keeps no structuredContent for one). Both are still read from history, so the
// words of the hub's refusals still name their code there; a result with a code is never read by its words.

/** The code a dispatch refusal's words name (dispatchFailureReasonKind). */
function legacyDispatchRefusal(raw?: string): string | undefined {
  const text = (raw ?? "").trim();
  if (!text) return;
  if (text.includes("Nothing started. Someone already knows this")) return "agent_offered"; // first: it quotes titles
  if (/direct_owner_input_required/i.test(text)) return "direct_owner_input_required";
  if (/should be at most \d+|at most \d+ characters|too long|exceeds? (?:max|the) length|should have at most \d+/i.test(text)) {
    return "too_long";
  }
  if (/dependency cycle|circular/i.test(text)) return "dependency_cycle";
  if (/offline|unreachable|bad machine|unknown machine|not connected/i.test(text)) return "computer_unavailable";
  if (/missing |required|invalid |unknown field|unexpected|Task plan rejected \(written=false\)/i.test(text)) return "invalid_arguments";
}

/** The code a refused send's words name (views/chat/A2ACard.tsx failureHint). */
export function legacySendRefusal(error = ""): string | undefined {
  if (/direct_owner_input_required/i.test(error)) return "direct_owner_input_required";
  if (/current leader is still running|current leader has queued/i.test(error)) return "leader_busy";
  if (/does not match the current leader/.test(error)) return "leader_changed";
  if (/supervisor conflicts|not supervised by the main/.test(error)) return "supervision_conflict";
  if (/already works on (?:supervised task|to-do)|works for task .* of another conversation|is on the user's own todo/.test(error)) return "agent_busy";
  if (/Agent is view-only/.test(error)) return "view_only";
  if (/owner's Resume/.test(error)) return "resume_refused";
  if (/is closed|no open to-do/.test(error)) return "todo_closed";
  if (/queued messages/.test(error)) return "queue_uncleared";
}

/** A result's dispatch receipt, as opposed to the refusal code an error result carries alone. */
export function hasDispatchReceipt(result: Item): boolean {
  const receipt = result.work_receipt;
  // a refusal carries its code, or its reason alone, and nothing a dispatch has
  return "work_receipt" in result && !receipt?.error_code && !(receipt?.reason && !receipt.delivery && !receipt.plan_id);
}

/** The refusal code a failed agent_send or task_plan call's result carries (the hub's proto.WorkRefusal). */
export function workRefusal(step: ToolStep): string | undefined {
  const call = workProcessAddress(step.use);
  if (!step.result || (call?.name !== "agent_send" && call?.name !== "task_plan") || !workToolFailed(step.result)) return;
  return decodeRefusalCode(call.name, step.result.work_receipt);
}

/** Why a failed agent_send or task_plan call was refused: the hub's words for the owner, else the first sentence of the
 *  refusal the runtime recorded (Claude Code keeps no structured content of an error result). */
export function workRefusalReason(step: ToolStep): string | undefined {
  const call = workProcessAddress(step.use);
  if (!step.result || (call?.name !== "agent_send" && call?.name !== "task_plan") || !workToolFailed(step.result)) return;
  const given = decodeRefusalReason(call.name, step.result.work_receipt);
  if (given) return given;
  const lines = (step.result.text ?? "").replace(/<\/?tool_use_error>/g, "").split("\n").map((line) => line.trim()).filter(Boolean);
  // a plan's refusal lists its problems under a header: the first problem says more than the header
  const line = lines.find((l) => l.startsWith("- "))?.slice(2) ?? lines[0]?.replace(/^Error:\s*/i, "") ?? "";
  const sentence = line.split(/(?<=[.!?])\s+|;\s+/)[0]?.trim();
  return sentence ? sentence.slice(0, 240) : undefined;
}

/** What became of a turn's agent_send and task_plan calls: `healedIds` failed and a later call of the same turn to the
 *  same target succeeded, or were only asked who should do the work; `unresolvedIds` are the new dispatches that failed
 *  and stayed failed. */
export interface WorkCallOutcomes {
  healedIds: ReadonlySet<string>;
  unresolvedIds: ReadonlySet<string>;
}

// the usual turn, with no failed call: one object, so what is drawn from it stays the same as its steps come in
const NO_FAILED_CALLS: WorkCallOutcomes = { healedIds: new Set(), unresolvedIds: new Set() };

const idKey = (kind: string, value: unknown) => {
  const id = toolString(value);
  return id ? `${kind}:${id}` : undefined;
};
// a session may be named with its computer ("machine/session"); its receipt names the two apart
const sessionKey = (value: unknown) => idKey("session", toolString(value).split("/").at(-1));
const presentKeys = (...keys: (string | undefined)[]) => keys.filter((key): key is string => key !== undefined);
const taskUnits = (tasks: unknown): string[][] =>
  Array.isArray(tasks) ? tasks.map((task) => isRecord(task) ? presentKeys(idKey("todo", task.todo_id)) : []) : [];

/** What an agent_send or task_plan call is addressed to, as its input and receipt say: one unit for a send (its Agent or to-do), and one per plan task with a known to-do. undefined for any
 *  other step. */
function workCallUnits(step: Step): string[][] | undefined {
  const feed = step.kind === "work_feed" ? step.feed : step.kind === "tool" ? step.workFeed : undefined;
  const call = step.kind === "tool" ? workProcessAddress(step.use) : undefined;
  if (step.kind !== "tool" || (call?.name !== "agent_send" && call?.name !== "task_plan")) {
    return feed ? taskUnits(feedTaskPlan(feed)?.tasks) : undefined;
  }
  const args = parseCallArgs(call.args);
  const receipt = workReceipt(step, call);
  if (call.name === "task_plan") {
    const units = taskUnits(args?.tasks ?? (feed && feedTaskPlan(feed)?.tasks));
    return receipt?.kind === "plan" && receipt.todos.length ? [...units, receipt.todos.map((id) => `todo:${id}`)] : units;
  }
  const task = isRecord(args?.task) ? args.task : undefined;
  const send = receipt?.kind === "send" ? receipt : undefined;
  return [presentKeys(sessionKey(args?.session_id), sessionKey(send?.sessionId), idKey("todo", args?.todo_id), idKey("todo", task?.todo_id),
    idKey("todo", send?.todoId))];
}

/** Whether a task_plan started nothing because somebody already knows the subject: the assistant chooses who does it. */
const offered = (step: Step): boolean => step.kind === "tool" && workToolFailed(step.result) &&
  dispatchFailureReasonKind(workRefusal(step), step.result?.text) === "offered";

/** Reconciles one turn's agent_send and task_plan calls. A failed call whose every unit a later successful call of the
 *  turn addresses again (the same Agent or to-do) is self-healed: parameter trial and error, not a failure
 *  to report. A failed new dispatch with no such retry stays unresolved; other calls never heal it. */
export function reconcileDispatchSteps(steps: readonly Step[]): WorkCallOutcomes {
  const healedIds = new Set<string>();
  const unresolvedIds = new Set<string>();
  const calls = steps.flatMap((step) => {
    const units = workCallUnits(step);
    const action = units && processCardAction(step);
    if (!units || !action) return [];
    const failed = action.kind.endsWith("_failed");
    // a call still waiting for its result has not succeeded yet; a bound plan feed is proof of dispatch
    const done = step.kind === "work_feed" || (step.kind === "tool" && Boolean(step.result || step.workFeed));
    return [{ step, units, failed, succeeded: done && !failed, dispatch: action.kind === "dispatch_failed" }];
  });
  if (!calls.some((call) => call.failed)) return NO_FAILED_CALLS;
  calls.forEach((call, i) => {
    if (!call.failed) return;
    const later = new Set(calls.slice(i + 1).flatMap((next) => next.succeeded ? next.units.flat() : []));
    if (offered(call.step) || call.units.length && call.units.every((unit) => unit.some((key) => later.has(key)))) healedIds.add(call.step.id);
    else if (call.dispatch) unresolvedIds.add(call.step.id);
  });
  return { healedIds, unresolvedIds };
}

// A task that only names an existing to-do (with the review mode or check-in it asserts) addresses that task: the call
// is a message about it, not a new assignment.
const EXISTING_TASK_FIELDS = new Set(["todo_id", "supervisor", "check_in"]);

export function sendAction(args?: Record<string, unknown>): Exclude<CollaborationAction, "start"> {
  if (args?.interrupt && !toolString(args.text)) return "stop";
  if (args?.handoff) return "handoff";
  const task = args?.task;
  if (isRecord(task)) {
    if (toolString(task.replace_leader)) return "handoff";
    const given = Object.keys(task).filter((key) => {
      const v = task[key];
      return Array.isArray(v) ? v.length : typeof v === "boolean" || toolString(v);
    });
    if (given.length && !(toolString(task.todo_id) && given.every((key) => EXISTING_TASK_FIELDS.has(key)))) return "dispatch";
  }
  return "send";
}

export function feedTaskPlan(item: FeedItem): TaskPlan | undefined {
  const plan = item.body?.plan as TaskPlan | undefined;
  return plan?.id === item.ref && Array.isArray(plan?.tasks) ? plan : undefined;
}

/** The result receipt proves which persisted to-do a send created or took over. */
export function dispatchedTodoId(step: ToolStep): string | undefined {
  const receipt = workReceipt(step);
  return receipt?.kind === "send" ? receipt.todoId : undefined;
}

export function workReceipt(step: ToolStep, call = workProcessAddress(step.use)): WorkReceipt | null | undefined {
  const { use, result } = step;
  if (!result || !call || (call.name !== "agent_send" && call.name !== "task_plan")) return;
  if (!completeWorkResult(use, result)) return null;
  const failed = workToolFailed(result);
  if (hasDispatchReceipt(result)) {
    const status = result.outcome?.status;
    if (call.terminal || failed || (status && status !== "ok") ||
        ["pending", "running", "background"].includes(result.facets?.tool?.status ?? "")) return null;
    return decodeWorkReceipt(call.name, result.work_receipt);
  }
  if (result.text) return decodeLegacyWorkReceipt(call.name, result.text, failed);
}

export function completeWorkResult(use: Item, result: Item): boolean {
  const ref = toolReference(result);
  return use.kind === "tool_use" && result.kind === "tool_result" && Boolean(ref && (ref === use.tool_use_id || ref === use.id)) &&
    !result.full_size && result.stored?.complete !== false;
}

/** The target projected from this call's confirmed receipt. Older rows can still resolve via their receipt or call. */
export function workSendTarget(step: ToolStep) {
  const { use, result } = step;
  const op = result?.work_operation;
  if (!result || !op || !use.tool_use_id || op.id !== use.tool_use_id || op.evidence !== "structured" ||
      !completeWorkResult(use, result) || workToolFailed(result)) return;
  const target = decodeSessionAddress(op.machine_id, op.session_id);
  if (!receiptID(target.machineId) || target.machineId.includes("/") || !receiptID(target.sessionId)) return;
  return { ...target, title: toolString(op.session_title) || undefined };
}

export function processCardAction(step: Step): { kind: ProcessCardAction; count: number } | undefined {
  const feed = step.kind === "work_feed" ? step.feed : step.kind === "tool" ? step.workFeed : undefined;
  if (feed) {
    const plan = feedTaskPlan(feed);
    return { kind: "dispatch", count: plan?.tasks.length || 1 };
  }
  if (step.kind !== "tool") return;
  const call = workProcessAddress(step.use);
  const args = parseCallArgs(call?.args);
  const facet = step.result?.facets?.collaboration ?? step.use.facets?.collaboration;
  const receipt = call && workReceipt(step, call);
  const send = receipt?.kind === "send" ? receipt : undefined;
  const assigned = send?.todoId;
  const structured = step.result && hasDispatchReceipt(step.result);
  const toolFailed = workToolFailed(step.result);
  const status = send?.delivery ?? (structured ? undefined : facet?.status);
  const failed = !assigned && (toolFailed || status === "failed" || status === "expired");
  const action = (kind: CollaborationAction): { kind: ProcessCardAction; count: number } =>
    ({ kind: failed ? `${kind}_failed` : kind, count: 1 });
  // The invocation identifies the action even if an old result carries a conflicting facet.
  switch (call?.name) {
    case "a2a_create":
    case "agent_create":
    case "agent_start":
      return action("start");
    case "agent_send": {
      const kind = sendAction(args);
      if (assigned && kind === "send") return action("dispatch");
      if (!assigned && !failed && (structured || receipt === null || send && !confirmedDelivery(send.delivery))) {
        return send && confirmedDelivery(send.delivery) ? action(kind === "stop" ? kind : "send") : undefined;
      }
      if (kind !== "send" || !args || facet || toolString(args.text) && (toolString(args.session_id) || toolString(args.todo_id))) return action(kind);
      return;
    }
    case "a2a_send":
    case "interaction_answer":
      if (!args || facet || toolString(args.session_id)) return action("send");
      return;
    case "task_plan": {
      if (toolFailed) return { kind: "dispatch_failed", count: 1 };
      if ((structured || receipt === null) && receipt?.kind !== "plan") return;
      const count = (receipt?.kind === "plan" ? receipt.count : undefined) ?? (Array.isArray(args?.tasks) ? args.tasks.length : undefined);
      return { kind: "dispatch", count: count || 1 };
    }
    case "schedule_followup":
      return { kind: "schedule", count: 1 };
    case "schedule_cancel":
      return { kind: "cancel", count: 1 };
  }
  if (facet?.kind === "create") return action("start");
  if (facet?.kind === "send") return action("send");
}
