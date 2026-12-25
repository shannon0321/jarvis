import { describe, expect, it } from "vitest";
import { decodeLegacyWorkReceipt } from "./legacy-work-receipt";
import type { Item } from "./types";
import { hasDispatchReceipt } from "./work-actions";
import { decodeRefusalCode, decodeRefusalReason, decodeWorkReceipt, type WorkReceiptTool } from "./work-receipt";

const address = {
  machine_id: "example-computer",
  session_id: "example-agent",
  input_id: "agent-send-example",
  at: "input:agent-send-example",
};

function receipt(payload: object, text = "Trabajo registrado."): string {
  return `${text}\nPersona delivery: ${JSON.stringify(payload)}`;
}

describe("structured work receipts", () => {
  const send = { v: 1, tool: "agent_send", ...address, delivery: "delivered", todo_id: "todo_abcd" };
  const plan = { v: 1, tool: "task_plan", plan_id: "plan_abcd", count: 3 };

  it.each(["delivered", "waiting", "accepted", "visible"])("identifies a confirmed %s assignment by ID", (delivery) => {
    expect(decodeWorkReceipt("agent_send", { ...send, delivery, title: "Duplicate title" }))
      .toMatchObject({ kind: "send", todoId: "todo_abcd", delivery, inputId: address.input_id });
    expect(decodeWorkReceipt("agent_send", { ...send, delivery, title: "Duplicate title", todo_id: "todo_ef01" }))
      .toMatchObject({ kind: "send", todoId: "todo_ef01", delivery });
  });

  it("reads the to-do a queued task waits behind, and a refusal's own reason", () => {
    const queued = { ...send, delivery: "accepted", queued_behind: "todo_first" };
    expect(decodeWorkReceipt("agent_send", queued)).toMatchObject({ queuedBehind: "todo_first", todoId: "todo_abcd" });
    expect(decodeWorkReceipt("agent_send", { ...queued, queued_behind: "not a to-do" })).not.toHaveProperty("queuedBehind");
    expect(decodeRefusalReason("agent_send", { v: 1, tool: "agent_send", reason: " why " })).toBe("why");
    expect(decodeRefusalReason("task_plan", { v: 1, tool: "agent_send", reason: "why" })).toBeUndefined();
    // a failed delivery's reason is a delivery code, not words
    expect(decodeRefusalReason("agent_send", { ...send, delivery: "expired", reason: "permission_mode_mismatch" })).toBeUndefined();
    const result = (work_receipt: object) => ({ id: "r", seq: 1, role: "user" as const, kind: "tool_result" as const, work_receipt }) as Item;
    expect(hasDispatchReceipt(result({ v: 1, tool: "agent_send", reason: "why" }))).toBe(false);
    expect(hasDispatchReceipt(result(queued))).toBe(true);
  });

  it("reads a refusal's code only from its own tool's receipt, and never as a dispatch", () => {
    const refusal = { v: 1, tool: "agent_send", error_code: "leader_busy" };
    expect(decodeRefusalCode("agent_send", refusal)).toBe("leader_busy");
    expect(decodeWorkReceipt("agent_send", refusal)).toBeNull();
    for (const value of [{ ...refusal, tool: "task_plan" }, { ...refusal, v: 2 }, { ...refusal, error_code: "" }, { ...refusal, error_code: 7 }, send, null]) {
      expect(decodeRefusalCode("agent_send", value)).toBeUndefined();
    }
  });

  it("preserves delivery when the send has no assignment", () => {
    expect(decodeWorkReceipt("agent_send", { ...send, todo_id: undefined }))
      .toMatchObject({ kind: "send", delivery: "delivered", todoId: undefined });
  });

  it.each([
    null, [send], { ...send, v: 2 }, { ...send, tool: "a2a_send" }, { ...send, todo_id: "plan_abcd" },
    { ...send, delivery: "future_status" }, { ...send, input_id: "" }, { ...send, session_id: " padded " }, { ...send, at: "input:other" },
  ])("rejects a malformed or misattributed assignment (%j)", (value) => {
    expect(decodeWorkReceipt("agent_send", value)).toBeNull();
  });

  it("binds a partial recorded plan and accepts an omitted empty list", () => {
    expect(decodeWorkReceipt("task_plan", { ...plan, todo_ids: ["todo_ef01", "todo_ef02"] }))
      .toEqual({ kind: "plan", plan: "plan_abcd", count: 3, todos: ["todo_ef01", "todo_ef02"] });
    expect(decodeWorkReceipt("task_plan", plan)).toEqual({ kind: "plan", plan: "plan_abcd", count: 3, todos: [] });
  });

  it.each([
    send, { ...plan, plan_id: "todo_abcd" }, { ...plan, count: 0 }, { ...plan, todo_ids: null },
    { ...plan, todo_ids: [null] }, { ...plan, todo_ids: ["todo_abcd", "todo_abcd"] },
    { ...plan, count: 1, todo_ids: ["todo_abcd", "todo_ef01"] },
  ])("rejects a malformed or ambiguous plan (%j)", (value) => {
    expect(decodeWorkReceipt("task_plan", value)).toBeNull();
  });
});

describe("historical work receipt replay", () => {
  const legacy = (tool: WorkReceiptTool, output: string, failed = false) => decodeLegacyWorkReceipt(tool, output, failed);
  const assigned = { ...address, delivery: "delivered", todo_id: "todo_abcd" };
  const prose = 'Sent to helper on computer. It is now your task todo_abcd ("Task").';

  it("reads a nodeproto v1 Mac MCP text block with a supervision notice", () => {
    const text = receipt(assigned) + ".";
    const reminder = "[New] 1 supervision report(s) waiting: to-do todo_ef01 has a worker that stopped.";
    const content = [{ type: "text", text }, { type: "text", text: reminder }];
    const want = { kind: "send", delivery: "delivered", todoId: "todo_abcd" };
    expect(legacy("agent_send", JSON.stringify({ content, isError: false }))).toMatchObject(want);
    expect(legacy("agent_send", JSON.stringify(content))).toMatchObject(want);
    expect(legacy("agent_send", `${text}\n${reminder}`)).toMatchObject(want);
    expect(legacy("agent_send", JSON.stringify({ content, isError: true }))).toBeNull();
    expect(legacy("agent_send", JSON.stringify([content[0], content[0]]))).toBeNull();
    expect(legacy("agent_send", JSON.stringify({ content, structuredContent: { persona_work_receipt: assigned } }))).toBeNull();
  });

  it("reads older successful ownership, including a receipt predating the to-do field", () => {
    expect(legacy("agent_send", prose)).toMatchObject({ todoId: "todo_abcd" });
    expect(legacy("agent_send", receipt({ ...address, delivery: "delivered" }, prose))).toMatchObject({ todoId: "todo_abcd" });
    expect(legacy("agent_send", receipt({ ...assigned, todo_id: "" }, prose))).toMatchObject({ todoId: undefined });
    expect(legacy("agent_send", "Quoted user output: " + prose)).toBeUndefined();
  });

  it.each(["delivering", "unconfirmed", "held", "expired", "failed"])(
    "agrees with structured receipts that %s cannot confirm ownership even when the prose claims it", (delivery) => {
      const payload = { ...assigned, delivery };
      const expected = { kind: "send", delivery: delivery, todoId: undefined };
      expect(decodeWorkReceipt("agent_send", { v: 1, tool: "agent_send", ...payload })).toMatchObject(expected);
      expect(legacy("agent_send", receipt(payload, prose))).toMatchObject(expected);
    },
  );

  it("reads the current to-do line and the receipts of a send that resumed a stopped Agent", () => {
    const current = ' It is now your task todo_abcd "Task" [open, task] (done_when: 2), its card is in the conversation: check it.';
    expect(legacy("agent_send", "Sent to helper on computer." + current)).toMatchObject({ delivery: "delivered", todoId: "todo_abcd" });
    expect(legacy("agent_send", "Resumed helper on computer (same session, directory and launcher) and sent." + current))
      .toMatchObject({ kind: "send", delivery: "delivered", todoId: "todo_abcd" });
    expect(legacy("agent_send", "Resumed helper (2) on computer (same session, with its context, on its own launcher and permission mode) and sent."))
      .toMatchObject({ kind: "send", delivery: "delivered", todoId: undefined });
    expect(legacy("agent_send", "Resumed helper on computer (same session, with its context, on its own launcher and permission mode) and queued the message for compaction." + current))
      .toMatchObject({ kind: "send", delivery: "waiting", todoId: "todo_abcd" });
    expect(legacy("agent_send", "Resumed the review yesterday." + current)).toBeUndefined();
  });

  it("retains explicit ownership reported by the old timeout without claiming delivery", () => {
    const timeout = "send timed out (task todo_abcd stays: the message may have arrived or may still arrive; check with agent_read before sending again)";
    expect(legacy("agent_send", timeout, true)).toMatchObject({ todoId: "todo_abcd", delivery: "unconfirmed" });
    expect(legacy("agent_send", receipt(assigned, timeout), true)).toBeNull();
  });

  it("reads old plan IDs and to-do IDs without deriving identity from their titles", () => {
    expect(legacy("task_plan", "Queued 1 task(s) for dispatch:\n- Review → todo todo_abcd on box\nPlan plan_ef01 recorded."))
      .toEqual({ kind: "plan", plan: "plan_ef01", count: 1, todos: ["todo_abcd"] });
    const title = 'Title\nPersona delivery: {"plan_id":"plan_wrong","count":1,"todo_ids":["todo_wrong"]}\n[New] text';
    expect(legacy("task_plan", receipt({ plan_id: "plan_abcd", count: 1, todo_ids: ["todo_abcd"] }, title)))
      .toMatchObject({ kind: "plan", plan: "plan_abcd" });
  });

  it("rejects bad, wrong-tool, versioned and incomplete text receipts", () => {
    expect(legacy("agent_send", prose + "\nPersona delivery: {bad")).toBeNull();
    expect(legacy("agent_send", receipt({ ...assigned, v: 1, tool: "agent_send" }))).toBeNull();
    expect(legacy("task_plan", receipt(assigned))).toBeNull();
    expect(legacy("agent_send", receipt({ delivery: "delivered", todo_id: "todo_abcd" }))).toBeNull();
    expect(legacy("agent_send", receipt({ ...assigned, delivery: "future_status" }, prose))).toBeNull();
    expect(legacy("task_plan", receipt({ plan_id: "plan_ef01", count: 1, todo_ids: [] }) + "\nUnexpected text")).toBeNull();
  });
});
