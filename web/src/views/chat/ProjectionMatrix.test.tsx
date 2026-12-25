// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import wirePages from "../../../../spec/fixtures/wire/items.json";
import wireEvents from "../../../../spec/fixtures/wire/item_events.json";
import { chatLines } from "../../lib/chat-lines";
import { displayLines, type FeedItem, type TaskPlan } from "../../lib/feed";
import { loadPages } from "../../lib/lazy-page";
import { computeNeedsYou } from "../../lib/needs-you";
import { getState, reset } from "../../lib/store";
import { mergeItems } from "../../lib/transcript-items";
import type { Todo } from "../../lib/todos";
import type { ExternalDecision, Interaction, Item, MessageSource } from "../../lib/types";
import { cockpitFixture } from "../../test-support/cockpit-fixture";
import { FeedLineView } from "../assistant/Tasks";
import { ChatLineView } from "./Lines";
import { forgetExpanded } from "./expanded";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-01-02T03:04:05Z";
const conversation = "main";
const machine = "box";
const session = "worker";
const finalText = "The report is ready for review.";
const options = { role: "main" } as const;
const reply = (seq: number): Item => ({ id: `reply-${seq}`, seq, ts: at, role: "assistant", kind: "text", text: finalText });
const input = (seq: number, source?: MessageSource): Item => ({ id: `input-${seq}`, seq, ts: at, role: "user", kind: "text",
  text: "Please review the sample report.", source });
const supervisionInput = input(1, { kind: "supervision", origin: { kind: "supervision", transport: "relay", visibility: "internal", notify: "silent" } });
const record = (id: string, kind: FeedItem["kind"], ref?: string, body?: FeedItem["body"]): FeedItem =>
  ({ id, kind, at, ref, body, conversation });

const question: Interaction = { id: "ix-original", kind: "question", machine_id: machine, session_id: session, created_at: at,
  questions: [{ question: "What is the target?" }] };
const task: Todo = { id: "todo_review", title: "Review", origin: conversation, created_at: at, updated_at: at,
  agents: [{ machine_id: machine, session_id: session, linked_at: at }],
  view: { phase: "working", section: "working", reason: "agent_running", rank: 0, next_actor: "owner" } };
const decision: ExternalDecision = { id: "decision-review", state_hash: "v1", todo_id: task.id, source: "example", dedupe_key: "review",
  state: "pending", resume_policy: "wake_main", created_at: at, updated_at: at,
  card: { title: "Pick a format", actions: [{ id: "csv", label: "CSV", on_pick: "answer" }] } };

function owner(todos: Todo[], interactions: Interaction[], decisionsNeeds: ExternalDecision[] = []) {
  return computeNeedsYou({ todos, sessions: [], interactions,
    decisionsNeeds, pairingRequests: [], now: Date.parse("2026-01-02T04:00:00Z") });
}

function sample(variant: string): Item[] {
  const value = wirePages.find((entry) => entry.name === `items_work_${variant}`)?.input;
  if (!value || !("items" in value) || !Array.isArray(value.items)) throw new Error(`Missing wire sample ${variant}`);
  return value.items as Item[];
}

let host: HTMLElement;
let root: Root;
beforeAll(loadPages);
beforeEach(() => {
  forgetExpanded();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
});

it.each(["projected", "historical call", "historical receipt"] as const)("opens the correct remote session from a %s wrapped send", (source) => {
  const rows = sample("cross_machine");
  const [use, result] = rows;
  const toolUse = { ...use, ...(source === "projected" ? { tool_input: { name: "agent_send",
    arguments: { session_id: "codex-report", text: "Check the sample report." } } } : {}) };
  const { work_receipt, work_operation, facets: _facets, ...original } = result;
  const output: Item = { ...original, text: source === "historical call" ? original.text : "Sent.",
    ...(source === "historical receipt" && work_receipt ? { work_receipt: { ...work_receipt,
      machine_id: "box", session_id: "review-box/codex-report-review" } } : {}),
    ...(source === "projected" ? { work_operation } : {}) };
  // No sidebar inventory is needed to resolve the target.
  history.replaceState(null, "", "/s/box/main");
  try {
    render([toolUse, output]);
    const card = host.querySelector<HTMLButtonElement>('button[data-a2a-card="send"]')!;
    expect(card.querySelector("[data-work-process-title]")?.textContent).toBe("Report reviewer");
    expect(card.dataset.a2aTarget).toBe("review-box/codex-report-review");
    act(() => card.click());
    expect(location.pathname).toBe("/s/review-box/codex-report-review");
  } finally {
    history.replaceState(null, "", "/");
  }
});

function render(items: Item[], feeds: FeedItem[] = [], plans?: Record<string, TaskPlan>, live = false) {
  const rows = displayLines(chatLines(items, { ...options, live }), feeds, undefined, undefined, plans);
  act(() => root.render(rows.map((row) => row.kind === "chat" ?
    <ChatLineView key={row.id} line={row.line} mid={machine} sid={conversation} isMain expandFold={async () => true} /> :
    row.kind === "feed" ? <FeedLineView key={row.id} item={row.item} /> : null)));
  for (const heading of host.querySelectorAll<HTMLButtonElement>("[data-work-group] button[aria-expanded=false]")) act(() => heading.click());
  return rows;
}
/** The reports' lines, once their lazy chunk is in: at work or done. */
async function reports() {
  await act(() => vi.dynamicImportSettled());
  return [...host.querySelectorAll<HTMLElement>("[data-supervision-report] > [data-work-group]")].map((el) => el.dataset.workGroup);
}
const work = () => [...host.querySelectorAll<HTMLElement>("[data-work-operation]")];
const operationOwners = () => work().map((operation) => operation.closest("[data-work-group]"));

it("says on Main's report line the task by its mark and name, and in a word only what the mark cannot say", async () => {
  const { main, items, todos, sessions } = cockpitFixture();
  Object.assign(getState(), { todos, assistant: { machine_id: machine, main: conversation, conversations: [] },
    sessions: { "machine-1": sessions.filter((s) => s.machine_id === "machine-1"), "machine-2": sessions.filter((s) => s.machine_id === "machine-2") } });
  render(items[`${main.machine_id}/${main.session_id}`]);
  await reports();
  const lines = [...host.querySelectorAll<HTMLElement>("[data-supervision-report] > [data-work-group] > button")].filter((line) => ["todo_deploy", "todo_search"].includes(line.dataset.taskAnchor!));
  expect(lines.map((line) => [line.dataset.taskAnchor, line.querySelector("[data-work-name]")!.textContent, line.querySelector("[data-work-word]")?.textContent, line.querySelector<HTMLElement>("[data-verdict]")!.dataset.verdict]))
    .toEqual([["todo_deploy", "上线搜索建议缓存", "第 1 轮退回", "rework"], ["todo_search", "搜索结果去重", undefined, "verified"]]);
  // one line, one control, one arrow
  for (const line of lines) expect(line.querySelectorAll("[data-verdict] ~ svg, :scope > svg")).toHaveLength(1);
});

describe("a report and the work of its turn, in Main", () => {
  const tool = (seq: number, error = false): Item[] => [
    { id: `call-${seq}`, seq, ts: at, role: "assistant", kind: "tool_use", tool_name: "Read", tool_use_id: `use-${seq}`, tool_input: { file_path: "/work/report.md" } },
    { id: `result-${seq}`, seq: seq + 1, ts: at, role: "user", kind: "tool_result", tool_use_id: `use-${seq}`, text: "Three checks passed", is_error: error || undefined }];
  const round = { ...supervisionInput, turn_visibility: "archived" as const };
  const draw = async (items: Item[], live = false) => {
    const rows = displayLines(chatLines(items, { ...options, live }), []);
    await act(async () => root.render(rows.map((row) => row.kind === "chat" && <ChatLineView key={row.id} line={row.line} mid={machine} sid={conversation} isMain expandFold={async () => true} />)));
    await act(() => vi.dynamicImportSettled());
  };
  const groups = () => host.querySelectorAll("[data-work-group]").length;

  it("is one line before each piece of words: the report heads the first stretch, and work after words has a line of its own", async () => {
    const lines = () => [...host.querySelectorAll<HTMLElement>("[data-work-group], [data-words]")].map((el) => el.dataset.workGroup ? el.querySelector("[data-work-name]") ? "report" : "work" : "words");
    await draw([input(1), ...tool(2), reply(4)]);
    expect(lines()).toEqual(["work", "words"]);
    await draw([round, ...tool(2), reply(4)]);
    expect(lines()).toEqual(["report", "words"]);
    // one click opens it, with the steps under what was said
    await act(async () => { host.querySelector<HTMLButtonElement>("[data-work-group] > button")!.click(); await vi.dynamicImportSettled(); });
    expect(host.querySelector("[data-supervision-report] [data-work-detail]")?.textContent).toContain("report.md");
    await draw([round, ...tool(2), reply(4), ...tool(5), { ...reply(7), id: "reply-7" }]);
    expect(lines()).toEqual(["report", "words", "work", "words"]);
    await draw([round, reply(4)]);
    expect(lines()).toEqual(["report", "words"]);
    // at work, before its first step and between its words and the next
    await draw([round], true);
    expect([lines(), groups(), host.querySelectorAll("[data-work-group=live]").length]).toEqual([["report"], 1, 1]);
    await draw([round, ...tool(2), reply(4)], true);
    expect(host.querySelectorAll("[data-work-group=live]")).toHaveLength(1);
    expect(host.querySelector("[data-supervision-report] [data-work-group=live]")).toBeNull();
  });
});

describe("conversation and owner projection", () => {
  it("coalesces a send, task slot and routed receipt inside one work group", () => {
    const feeds = [record("card", "task", task.id), record("route", "routed", task.id, { from: "assistant", text: "Review" })];
    render([input(1), ...sample("projection_object"), reply(4)], feeds);
    expect(work()).toHaveLength(1);
    expect(operationOwners().every(Boolean)).toBe(true);
    expect(host.querySelector("[data-sent-by-persona]")).toBeNull();
  });

  it("keeps two dispatches with two slots and two routed receipts at two operations", () => {
    const first = sample("projection_object");
    const again = first.map((row) => ({ ...row, id: `next-${row.id}`, seq: row.seq + 2, tool_use_id: "next-work",
      work_operation: row.work_operation && { ...row.work_operation, id: "next-work", todo_ids: ["todo_build"] },
      work_receipt: row.work_receipt && { ...row.work_receipt, todo_id: "todo_build" } }));
    render([input(1), ...first, ...again, reply(6)], ["todo_review", "todo_build"].flatMap((id) =>
      [record(`card-${id}`, "task", id), record(`routed-${id}`, "routed", id, { from: "assistant", text: id })]));
    expect(work()).toHaveLength(2);
    expect(operationOwners().every(Boolean)).toBe(true);
    expect(host.querySelector("[data-sent-by-persona]")).toBeNull();
  });

  it("keeps a follow-up to an existing task inside the work group", () => {
    const rows = sample("projection_object").map((row) => ({ ...row, tool_input: row.kind === "tool_use" ? { session_id: session, text: "Continue", task: { todo_id: task.id } } : undefined,
      work_receipt: row.work_receipt && { ...row.work_receipt, todo_id: undefined } }));
    render([input(1), ...rows, reply(4)], [record("route", "routed", task.id, { from: "assistant", text: "Continue" })]);
    expect(work()).toHaveLength(1);
    expect(operationOwners()[0]).toBeTruthy();
  });

  it("keeps the same owner of a dispatch when replay crosses a day boundary", () => {
    const rows = [input(1), ...sample("projection_object"), reply(4)];
    render(rows, [record("card", "task", task.id)]);
    const id = work()[0]?.dataset.workOperation;
    render(rows.map((row) => ({ ...row, ts: "2026-01-03T03:04:05Z" })), [
      { ...record("card", "task", task.id), at: "2026-01-01T23:59:59Z" },
    ]);
    expect(work().map((op) => op.dataset.workOperation)).toEqual([id]);
  });

  it.each(["object", "string"])("reads the Go Claude %s receipt as delivered", (variant) => {
    render([input(1), ...sample(`projection_${variant}`), reply(4)]);
    expect(work()).toHaveLength(1);
    expect(work()[0].dataset.workOutcome).toBe("delivered");
    expect(work()[0].dataset.workEvidence).toBe("structured");
  });

  it("keeps a damaged receipt unknown and independent of an unrelated task slot", () => {
    render([input(1), ...sample("projection_damaged"), reply(4)]);
    expect(work().map((op) => op.dataset.workOutcome)).toEqual(["unknown"]);
  });

  it("preserves a genuine unconfirmed outcome", () => {
    render([input(1), ...sample("projection_unconfirmed"), reply(4)]);
    expect(work().map((op) => op.dataset.workOutcome)).toEqual(["unconfirmed"]);
  });

  it("keeps a partial plan's failed start within the plan's work group", () => {
    const plan: TaskPlan = { id: "plan_partial", conversation, state: "started", tasks: [
      { title: "Check", prompt: "Check the result", cwd: "", machine, todo_id: task.id },
      { title: "Export", prompt: "Create a sample export", cwd: "", machine, error: "The computer is offline." },
    ] };
    render([], [record("plan-feed", "plan", plan.id, { plan })]);
    expect(work()).toHaveLength(1);
    expect(operationOwners()[0]?.querySelector("[data-handoff-failure]")).toBeTruthy();
  });

  const event = wireEvents.find((item) => item.name === "items_collaboration")?.input as { items?: Item[] } | undefined;
  it.each([
    { label: "scheduled direct", source: { kind: "patrol", title: "Daily check", schedule_run_id: "run-1" }, kind: "schedule", transport: "direct" },
    { label: "scheduled relay", source: event?.items?.[1]?.source, kind: "schedule", transport: "relay" },
    { label: "ordinary relay", source: { kind: "conversation", title: "Review", conversation_id: session }, kind: "agent", transport: "relay" },
  ])("keeps the $label source and its final reply independently visible", ({ source, kind, transport }) => {
    expect(source).toBeTruthy();
    render([input(1, source), reply(2)]);
    expect(host.querySelector(`[data-origin-kind=${kind}][data-origin-transport=${transport}]`)).toBeTruthy();
    expect(host.textContent).toContain(finalText);
    expect(host.querySelector("[data-supervision]")).toBeNull();
  });

  it("draws explicit internal supervision in Main as its report card while it runs", async () => {
    render([supervisionInput], [], undefined, true);
    expect(await reports()).toEqual(["live"]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    expect(chatLines([supervisionInput], { live: true, role: "assistant" })[0]).toMatchObject({ kind: "supervision", live: true });
  });

  it("keeps the report card of internal supervision that finishes without words", async () => {
    render([{ ...supervisionInput, turn_visibility: "archived" }, ...sample("projection_object")]);
    expect(await reports()).toEqual(["done"]);
    expect(host.querySelector("[data-supervision]")).toBeNull();
  });

  it("keeps the final Main answer visible independently of the archived supervision stamp", () => {
    render([{ ...supervisionInput, turn_visibility: "archived" }, reply(2)]);
    expect(host.querySelector("[data-supervision]")).toBeNull();
    const answer = host.querySelector("[data-answer]");
    expect(answer?.textContent).toBe(finalText);
    expect(answer?.closest("[data-segment]")).toBeTruthy();
  });

  it("shows an internal supervision round's work in a Main WorkGroup, with or without a closing reply", () => {
    const round = [{ ...supervisionInput, turn_visibility: "archived" as const }, ...sample("projection_object")];
    render(round);
    expect(work().map((operation) => operation.dataset.workOutcome)).toEqual(["delivered"]);
    render([...round, reply(9)]);
    expect(host.querySelector("[data-supervision]")).toBeNull();
    expect(work().map((operation) => operation.dataset.workOutcome)).toEqual(["delivered"]);
    expect(operationOwners()[0]).toBeTruthy();
  });

  it("asks once for a working task whose request is a separate Decision", () => {
    const got = owner([task], [], [decision]);
    expect(got.actions.map((action) => action.kind)).toEqual(["decision"]);
    expect(got.entries.needsYou).toEqual([]);
  });

  it("does not put a working next_actor=owner task with no action in the queue", () => {
    expect(owner([task], []).count).toBe(0);
  });

  it("removes the withdrawn permission and counts only the surviving actionable entries", () => {
    const permission = { ...question, kind: "permission" as const, tool_name: "Review" };
    expect(owner([task], [permission]).count).toBe(1);
    const got = owner([task], [], [decision]);
    expect(got.count).toBe(got.actions.length);
    expect(got.actions.map((action) => action.id)).toEqual([decision.id]);
  });

  it("retains a new question after the prior request and its closed assignment end", () => {
    const next = { ...question, id: "ix-next", created_at: "2026-01-02T03:06:00Z" };
    const closed = { ...task, done_by: "superseded", done_at: "2026-01-02T03:05:00Z" };
    const reopened = { ...task, id: "todo_next", agents: [{ machine_id: machine, session_id: session, linked_at: next.created_at }] };
    expect(owner([closed, reopened], [question, next]).actions.map((a) => a.id)).toEqual([next.id]);
  });

  it("keeps an Owner message sent to a task visible", () => {
    render([input(1), reply(2)], [record("owner-message", "routed", task.id, { text: "Please check the attachment." })]);
    expect(host.textContent).toContain("Please check the attachment.");
    expect(work()).toHaveLength(0);
  });

  it("counts a question once, under its task", () => {
    const got = owner([task], [question, question]);
    expect(got.count).toBe(1);
    expect(got.entries.needsYou.map((row) => row.key)).toEqual([`task:${task.id}`]);
  });

  it("produces the same operations when WS and HTTP agree in either order", () => {
    const rows = [input(1), ...sample("projection_object"), reply(4)];
    const left = mergeItems(mergeItems([], rows.slice(2)), rows);
    const right = mergeItems(mergeItems([], rows), rows.slice(2));
    render(left);
    const expected = work().map((row) => row.dataset.workOperation);
    render(right);
    expect(work().map((row) => row.dataset.workOperation)).toEqual(expected);
  });

  it("preserves work and the final reply after a history page is placed before the live tail", () => {
    const rows = [input(1), ...sample("projection_object"), reply(4)];
    render(rows.slice(-1));
    render(mergeItems(rows.slice(-1), rows.slice(0, -1)));
    expect(work()).toHaveLength(1);
    expect(host.textContent).toContain(finalText);
  });

  it("projects the Go interaction answer as delivered without an input anchor", () => {
    const rows = render(sample("interaction_answer"), [
      record("agent-answer-feed", "answered", task.id, { by: "assistant", question: "Choose the format.", answer: "CSV" }),
      record("owner-answer-feed", "answered", task.id, { question: "Choose the separator.", answer: "Comma" }),
    ]);
    expect(work().map((row) => [row.dataset.workKind, row.dataset.workOutcome])).toEqual([["interaction_answer", "delivered"]]);
    expect(rows.flatMap((row) => row.kind === "feed" ? [row.item.id] : [])).toEqual(["owner-answer-feed"]);
  });
});
