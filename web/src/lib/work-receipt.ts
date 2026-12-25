import { isRecord } from "./persona-tool-address";
import { decodeSessionAddress } from "./session-address";

const sendDeliveries = ["delivered", "waiting", "accepted", "visible", "delivering", "held", "expired", "unconfirmed", "failed"] as const;
export type SendDelivery = typeof sendDeliveries[number];
export type WorkReceiptTool = "agent_send" | "task_plan";

export type WorkReceipt =
  | { kind: "send"; delivery: SendDelivery; todoId?: string; machineId?: string; sessionId?: string; inputId?: string; interactionId?: string; reason?: string; title?: string; launcher?: string; note?: string; queuedBehind?: string }
  | { kind: "plan"; plan?: string; todos: string[]; count?: number };

export function receiptID(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && !/\s/.test(value);
}

export function todoReceiptID(value: unknown): value is string {
  return receiptID(value) && value.startsWith("todo_") && value.length > "todo_".length;
}

export function planReceiptID(value: unknown): value is string {
  return receiptID(value) && value.startsWith("plan_") && value.length > "plan_".length;
}

export function isSendDelivery(value: unknown): value is SendDelivery {
  return sendDeliveries.some((status) => status === value);
}

export function confirmedDelivery(status: SendDelivery): boolean {
  return status === "delivered" || status === "waiting" || status === "accepted" || status === "visible";
}

export function validPlanTodos(todos: unknown, count: unknown): todos is string[] {
  return typeof count === "number" && Number.isSafeInteger(count) && count > 0 &&
    Array.isArray(todos) && todos.length <= count && todos.every(todoReceiptID) && new Set(todos).size === todos.length;
}

/** The refusal code a refused call's error result carries (the hub's proto.WorkRefusal); undefined without one. */
export function decodeRefusalCode(tool: WorkReceiptTool, value: unknown): string | undefined {
  if (!isRecord(value) || value.v !== 1 || value.tool !== tool || typeof value.error_code !== "string" || !value.error_code) return;
  return value.error_code;
}

/** Why a call was refused, in the owner's words (the hub's WorkReceipt.reason on a refusal, which names no input or
 *  delivery); undefined without one. */
export function decodeRefusalReason(tool: WorkReceiptTool, value: unknown): string | undefined {
  if (!isRecord(value) || value.v !== 1 || value.tool !== tool || value.input_id !== undefined || value.delivery !== undefined) return;
  return typeof value.reason === "string" && value.reason.trim() ? value.reason.trim() : undefined;
}

/** A wire receipt belongs to the resolved tool of the associated result. */
export function decodeWorkReceipt(tool: WorkReceiptTool, value: unknown): WorkReceipt | null {
  if (!isRecord(value) || value.v !== 1 || value.tool !== tool) return null;
  if (tool === "agent_send") {
    const { machine_id: machine, session_id: session, session_title: title, input_id: inputId, todo_id: todoId, at, reason } = value;
    const { machineId, sessionId } = decodeSessionAddress(receiptID(machine) ? machine : undefined, receiptID(session) ? session : undefined);
    if (!receiptID(machineId) || machineId.includes("/") || !receiptID(sessionId) || (reason !== undefined && typeof reason !== "string") ||
        !isSendDelivery(value.delivery) || "plan_id" in value || "todo_ids" in value || "count" in value) return null;
    const target = { machineId, sessionId, ...(typeof title === "string" && title.trim() ? { title } : {}) };
    const delivery = value.delivery;
    const interactionId = value.interaction_id;
    if (interactionId !== undefined) {
      if (!receiptID(interactionId) || delivery !== "delivered" || inputId !== undefined || at !== undefined || todoId !== undefined) return null;
      return { kind: "send", ...target, interactionId, delivery, reason };
    }
    if ((inputId !== undefined && !receiptID(inputId)) || (confirmedDelivery(delivery) && !inputId) ||
        (todoId !== undefined && !todoReceiptID(todoId)) ||
        (at !== undefined && (!inputId || at !== `input:${inputId}`))) return null;
    // a task queued for a busy Agent waits behind a to-do (an older hub or node names none)
    const queuedBehind = confirmedDelivery(delivery) && todoReceiptID(value.queued_behind) ? value.queued_behind : undefined;
    return { kind: "send", ...target, inputId, delivery, reason, todoId: confirmedDelivery(delivery) ? todoId : undefined,
      ...(queuedBehind ? { queuedBehind } : {}) };
  }
  const { plan_id: plan, count } = value;
  const todos = value.todo_ids === undefined ? [] : value.todo_ids;
  if (!planReceiptID(plan) || typeof count !== "number" || !validPlanTodos(todos, count) ||
      "delivery" in value || "todo_id" in value || "machine_id" in value || "session_id" in value || "input_id" in value || "interaction_id" in value) return null;
  return { kind: "plan", plan, todos, count };
}
