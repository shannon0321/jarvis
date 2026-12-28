import { field } from "./feed-content";
import { unwrapToolCall } from "./a2a-cards";
import { isRecord, toolString } from "./persona-tool-address";
import { workProcessAddress } from "./persona-action-cards";
import { scheduleCard } from "./schedule-cards";
import { externalTarget, parseA2ACall, promptHeadline, type A2ACall, type ExternalTarget } from "./work-collaboration";
import { dispatchFailureReasonKind, type DispatchFailureReasonKind, feedTaskPlan, legacySendRefusal, sendAction, workReceipt, workRefusal, workRefusalReason, workSendTarget, workToolFailed } from "./work-actions";
import { id, list, shape } from "./wire-guards";
import { withoutModelOnlyBlocks } from "./transcript-prose";
import type { TaskPlan } from "./feed";
import type { Step } from "./timeline-types";
import type { SendDelivery } from "./work-receipt";

type Outcome = SendDelivery | "pending" | "unknown" | "started" | "cancelled" | "saved";
type Evidence = "structured" | "legacy" | "missing" | "invalid";
type Kind = "agent_create" | "agent_send" | "task_dispatch" | "agent_handoff" | "agent_interrupt" |
  "interaction_answer" | "schedule_create" | "schedule_cancel";

interface Operation {
  id: string;
  kind: Kind;
  outcome: Outcome;
  evidence: Evidence;
  todoIds: string[];
  planId?: string;
  callId?: string;
  inputId?: string;
  interactionId?: string;
  failureKind?: DispatchFailureReasonKind;
  raw?: string;
  code?: string;
  /** Why a failed dispatch was refused (workRefusalReason). */
  refusal?: string;
  items: string;
}

type ToolStep = Extract<Step, { kind: "tool" }>;
type WorkCard =
  | { card: "collaboration"; call: A2ACall; action: "create" | ReturnType<typeof sendAction>; fallbackTitle?: string; external?: ExternalTarget }
  | { card: "schedule"; schedule: NonNullable<ReturnType<typeof scheduleCard>> }
  | { card: "dispatch"; tool: string; tasks: { title: string; prompt: string; todoId?: string }[] }
  | { card: "handoff"; plan?: TaskPlan; todoId?: string; targets?: { machine_id: string; session_id: string }[]; wake?: string; preview?: string };

export type WorkOperation = Operation & WorkCard;

export function workOperation(step: Step): WorkOperation | undefined {
  if (step.kind === "work_feed") return handoffOperation(step.feed);
  if (step.kind !== "tool") return;
  const { use, result } = step;
  const address = workProcessAddress(use);
  const callId = use.tool_use_id;
  const receipt = workReceipt(step, address);
  const projected = result?.work_operation;
  const raw = result?.text?.trim();
  const code = workRefusal(step);
  const evidence: Evidence = (projected?.id === callId && projected?.evidence === "invalid") || receipt === null ? "invalid" : receipt || code ? result?.work_receipt ? "structured" : "legacy" : "missing";
  const sendReceipt = receipt?.kind === "send" ? receipt : undefined;
  const base = { id: callId || use.id, callId, inputId: sendReceipt?.inputId, interactionId: sendReceipt?.interactionId,
    raw, code, failureKind: dispatchFailureReasonKind(code, raw), refusal: workRefusalReason(step), evidence,
    items: [use.id, result?.id].filter(Boolean).join(" "), todoIds: [] };
  if (step.workFeed) {
    const preview = withoutModelOnlyBlocks(toolString(unwrapToolCall(use)?.args.text)).trim() || undefined;
    const handoff = handoffOperation(step.workFeed);
    const send = receipt?.kind === "send" && receipt.machineId && receipt.sessionId ? receipt : undefined;
    const address = workSendTarget(step) ?? send;
    const targets = address?.machineId && address.sessionId ? [{ machine_id: address.machineId, session_id: address.sessionId }] : undefined;
    return { ...base, ...handoff, id: base.id, callId, items: base.items, targets: targets ?? handoff.targets,
      outcome: send?.delivery ?? handoff.outcome, evidence: receipt ? evidence : "legacy", preview };
  }
  const schedule = scheduleCard(step);
  if (schedule) return { ...base, kind: schedule.tool === "schedule_cancel" ? "schedule_cancel" : "schedule_create",
    outcome: schedule.status, evidence: result ? "legacy" : "missing", card: "schedule", schedule };
  if (address?.name === "task_plan") {
    const vars = isRecord(address.args) ? address.args : {};
    const proposed: unknown[] = Array.isArray(vars.tasks) && vars.tasks.length ? vars.tasks : [vars];
    const plan = receipt?.kind === "plan" ? receipt : undefined;
    const todos = plan?.count === proposed.length && plan.todos.length === proposed.length ? plan.todos : [];
    return { ...base, kind: "task_dispatch", card: "dispatch", tool: address.name, planId: plan?.plan, todoIds: plan?.todos ?? [],
      outcome: workToolFailed(result) ? "failed" : plan ? "accepted" : result ? "unknown" : "pending",
      tasks: proposed.map((value, i) => {
        const task = isRecord(value) ? value : {};
        return { title: toolString(task.title), prompt: toolString(task.prompt), todoId: todos[i] };
      }),
    };
  }
  const unwrapped = unwrapToolCall(use);
  if (!unwrapped && !use.facets?.collaboration && !result?.facets?.collaboration && !receipt &&
      !(result && address?.name === "agent_send")) return;
  const call = parseA2ACall(step, undefined, unwrapped);
  if (!call) return;
  const action = call.kind === "create" ? "create" : sendAction(unwrapped?.args);
  const kind = call.kind === "create" ? "agent_create"
    : projected?.id === callId && projected?.kind === "interaction_answer" || receipt?.kind === "send" && receipt.interactionId ||
      unwrapped?.tool === "interaction_answer" ? "interaction_answer"
      : action === "stop" ? "agent_interrupt" : action === "handoff" ? "agent_handoff"
        : action === "dispatch" || call.todoId ? "task_dispatch" : "agent_send";
  const status = call.kind === "create" ? call.state : call.delivery;
  return { ...base, kind, card: "collaboration", call, action,
    code: code ?? legacySendRefusal(call.error),
    fallbackTitle: call.kind === "create" ? promptHeadline(call.prompt) : undefined,
    external: call.kind === "send" ? externalTarget(call.sessionId, raw) : undefined,
    outcome: status === "starting" || status === "sending" ? "pending" : status,
    todoIds: call.kind === "send" && call.todoId ? [call.todoId] : [] };
}

const targetsFromWire = list(shape<{ machine_id: string; session_id: string }>({ machine_id: id, session_id: id }));

function handoffOperation(feed: NonNullable<ToolStep["workFeed"]>): Operation & Extract<WorkCard, { card: "handoff" }> {
  const plan = feedTaskPlan(feed);
  const todoId = feed.kind === "task" ? feed.ref : undefined;
  return { card: "handoff", kind: "task_dispatch", id: feed.id, items: "", outcome: "accepted",
    evidence: "legacy", plan, planId: plan?.id, todoId, wake: field(feed, "wake"),
    targets: targetsFromWire(feed.body?.started_agents) ? feed.body.started_agents : undefined,
    todoIds: plan?.tasks.flatMap((task) => task.todo_id ? [task.todo_id] : []) ?? (todoId ? [todoId] : []) };
}
