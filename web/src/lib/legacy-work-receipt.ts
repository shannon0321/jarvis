import { isRecord, toolString } from "./persona-tool-address";
import { confirmedDelivery, planReceiptID, receiptID, isSendDelivery, todoReceiptID, validPlanTodos, type WorkReceipt, type WorkReceiptTool } from "./work-receipt";

const deliveryPrefix = "Persona delivery: ";

function parseJSON(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function readTextBlock(block: unknown): string | undefined {
  return isRecord(block) && block.type === "text" && typeof block.text === "string" ? block.text : undefined;
}

function unwrapResult(text: string): string | null {
  if (text[0] !== "[" && text[0] !== "{") return text;
  const wrapped = parseJSON(text);
  if (isRecord(wrapped) && (wrapped.isError === true || wrapped.is_error === true || "structuredContent" in wrapped)) return null;
  const blocks = isRecord(wrapped) ? wrapped.content : wrapped;
  if (!Array.isArray(blocks)) return isRecord(wrapped) ? text : null;
  if (blocks.length === 1 || blocks.length === 2 && readTextBlock(blocks[1])?.startsWith("[New] ")) {
    return readTextBlock(blocks[0]) ?? null;
  }
  return null;
}

function readPlan(text: string, payload?: Record<string, unknown>): WorkReceipt | null | undefined {
  if (payload) {
    const { plan_id: plan, todo_ids: todos, count } = payload;
    return planReceiptID(plan) && typeof count === "number" && validPlanTodos(todos, count) && !("delivery" in payload)
      ? { kind: "plan", plan, todos, count } : null;
  }
  const count = Number(/^Queued (\d+) task(?:\(s\)|s)? for dispatch:/.exec(text)?.[1]) || undefined;
  const plan = count ? [...text.matchAll(/^Plan (plan_\S+) recorded\.(?: |$)/gm)].at(-1)?.[1] :
    /^Plan (plan_\S+) recorded\.(?: |$)/.exec(text)?.[1];
  const todos = count ? [...text.matchAll(/^-[^\n]* → todo (\S+) on /gm)].map((match) => match[1]) : [];
  if (count && !validPlanTodos(todos, count)) return null;
  if (plan || count) return { kind: "plan", plan, count, todos };
}

// agent_send's words for a stopped Agent it resumed and then gave the text (assistant tools.go, agent_resume.go): "Resumed
// <Agent> on <computer> (same session, …) and sent." or "… and queued the message for compaction."
const resumedPrefix = /^Resumed .+ \(same session, [^)\n]*\) and (sent|queued the message for compaction)\./;

/** What a successful send's first words say became of the text; undefined for words that are no send receipt. */
function proseDelivery(text: string): "waiting" | "delivered" | undefined {
  if (/^Queued for /.test(text)) return "waiting";
  if (/^Sent(?:\.| to )/.test(text)) return "delivered";
  const resumed = resumedPrefix.exec(text)?.[1];
  return resumed === "sent" ? "delivered" : resumed ? "waiting" : undefined;
}

function readSend(text: string, failed: boolean, payload?: Record<string, unknown>): WorkReceipt | null | undefined {
  if (failed) {
    if (payload) return null;
    const todoId = /\(task (todo_[\da-f]+) stays: the message may have arrived[^\n]*\)$/.exec(text)?.[1] ??
      /\(to-do (todo_[\da-f]+) remains assigned to the replacement Agent[^\n]*\)$/.exec(text)?.[1];
    if (todoId) return { kind: "send", delivery: "unconfirmed", todoId };
    return;
  }
  const status = payload?.delivery;
  if (status !== undefined && !isSendDelivery(status)) return null;
  const delivery = status ?? proseDelivery(text);
  if (delivery === undefined) return;
  if (payload && "plan_id" in payload) return null;
  const machineId = toolString(payload?.machine_id) || undefined;
  const sessionId = toolString(payload?.session_id) || undefined;
  const at = toolString(payload?.at);
  const inputId = toolString(payload?.input_id) || (at.startsWith("input:") ? at.slice(6) : undefined);
  let todoId: string | undefined;
  if (payload && "todo_id" in payload) {
    const id = payload.todo_id;
    if (id !== "") {
      if (!todoReceiptID(id) || !receiptID(payload.machine_id) || !receiptID(payload.session_id) || !receiptID(payload.input_id)) return null;
      todoId = id;
    }
  } else if (proseDelivery(text)) {
    // the to-do is named as an older hub wrote it (`todo_… ("Title")`) or as the current one does (`todo_… "Title" [open]`)
    const firstLine = text.split("\n", 1)[0];
    todoId = / It is now your task (todo_[\da-f]+) [("]/.exec(firstLine)?.[1] ??
      / This Agent took over to-do (todo_[\da-f]+) [("]/.exec(firstLine)?.[1];
  }
  const title = toolString(payload?.title) || /^Sent to ([^\n]+) on [^\n]+?\.(?:\s|$)/.exec(text)?.[1];
  return { kind: "send", delivery, todoId: confirmedDelivery(delivery) ? todoId : undefined, machineId, sessionId, inputId,
    reason: toolString(payload?.reason) || undefined, title,
    launcher: toolString(payload?.launcher) || undefined, note: toolString(payload?.note) || undefined };
}

/** Read historical results only when the persisted item has no structured receipt. */
export function decodeLegacyWorkReceipt(tool: WorkReceiptTool, output: string, failed: boolean): WorkReceipt | null | undefined {
  const text = unwrapResult(output.trim());
  if (text === null) return null;
  const lines = text.trimEnd().split("\n");
  const index = lines.findLastIndex((line) => line.startsWith(deliveryPrefix));
  if (index >= 0) {
    if (index < lines.length - 1 && !lines[index + 1].startsWith("[New] ")) return null;
    // Older Mac transcripts can end the JSON line with the sentence's final period.
    const payload = parseJSON(lines[index].slice(deliveryPrefix.length).trimEnd().replace(/\.$/, ""));
    if (!isRecord(payload) || "v" in payload || "tool" in payload || "persona_work_receipt" in payload) return null;
    return tool === "agent_send" ? readSend(lines.slice(0, index).join("\n"), failed, payload) : failed ? null : readPlan(text, payload);
  }
  const bare = text[0] === "{" ? parseJSON(text) : undefined;
  if (isRecord(bare) && ("work_receipt" in bare || "persona_work_receipt" in bare || "v" in bare && "tool" in bare)) return null;
  if (tool === "agent_send") return readSend(text, failed, isRecord(bare) && "delivery" in bare && !("todo_id" in bare) ? bare : undefined);
  if (!failed) return readPlan(text);
}
