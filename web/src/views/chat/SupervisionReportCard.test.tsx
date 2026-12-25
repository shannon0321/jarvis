// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { formatPersonaEnvelope } from "../../lib/injected";
import type { Segment, UserMessage } from "../../lib/timeline-types";
import type { Todo } from "../../lib/todos";
import { emptyTaskIndex } from "../../lib/tasks";
import type { Item } from "../../lib/types";
import { workBlocks, type WorkGroupNode } from "../../lib/work-groups";
import { STOPPED_REPORT } from "../../test-support/supervision-report-fixture";
import { ChatContext } from "./chat-context";
import { forgetExpanded } from "./expanded";
import SupervisionReportCard from "./SupervisionReportCard";

const held = vi.hoisted(() => ({ todos: [] as Todo[], openTask: vi.fn() }));
vi.mock("../../lib/handoff", async (load) => ({ ...await load<typeof import("../../lib/handoff")>(), openTask: held.openTask }));
vi.mock("../../lib/store", async (load) => {
  const store = await load<typeof import("../../lib/store")>();
  return { ...store, useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({
    ...store.getState(), assistant: { machine_id: "box", main: "main", conversations: [] }, todos: held.todos }) };
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-01-01T12:00:00Z";
const task = (criteria: number): Todo => ({ id: "todo_oncall", title: "Ask both on-call rotations", created_at: at, updated_at: at,
  supervision: { supervisor: "main", done_when: Array.from({ length: criteria }, (_, i) => `Criterion ${i + 1}`) } });
const PROTOCOL = /Cut to fit|spec_rev|Evidence ref|independent checks|Needs verification|How to handle|source=|session_id|agent-0001|persona-|omitted|\(\+/u;

let host: HTMLDivElement, root: ReturnType<typeof createRoot>;
beforeEach(() => { vi.useFakeTimers({ now: Date.parse(at) }); forgetExpanded(); held.openTask.mockClear(); held.todos = [task(2)]; host = document.body.appendChild(document.createElement("div")); root = createRoot(host); });
afterEach(() => { act(() => root.unmount()); host.remove(); vi.useRealTimers(); });

const draw = (state: "running" | "handled", text = STOPPED_REPORT, steps: Segment["steps"] = [], cut = false) => {
  const raw: Item = { id: "report", seq: 1, role: "user", kind: "text", ts: at, text, source: { kind: "supervision" } };
  const msg = { id: "report", text, images: [], contexts: [], source: { kind: "supervision" }, rawInput: [raw] } as unknown as UserMessage;
  const live = state === "running";
  const segment = { id: "turn", start: at, end: live ? undefined : at, steps, cut, answer: live ? undefined : { text: "Noted." } } as unknown as Segment;
  const made = workBlocks(steps, { live, turnStart: at })[0] as WorkGroupNode | undefined;
  const work = made ? { ...made, id: "report-report" } : live ? { kind: "group" as const, id: "report-report", children: [], live, startedAt: Date.parse(at) } : undefined;
  act(() => root.render(<ChatContext.Provider value={{ scope: "x:", tasks: emptyTaskIndex(), subagents: [], lineStyle: "assistant" }}>
    <SupervisionReportCard msg={msg} segment={segment} work={work} p={{ mid: "box", sid: "main", scope: "x:", expandFold: async () => {}, turnLive: live, turnStart: at }} />
  </ChatContext.Provider>));
};
/** Every line as it reads: its name with what it says after it, its word and its time. */
const lines = () => [...host.querySelectorAll<HTMLElement>("[data-work-group]")].map((line) => {
  const said = (name: string) => line.querySelector(`:scope > button [data-work-${name}]`)?.textContent ?? "";
  return `${line.dataset.workGroup}: ${said("name")}${said("heading").replace("\u00a0", " ")} | ${said("word")}${said("duration") || said("elapsed")}`;
});
const one = <T extends HTMLElement = HTMLElement>(selector: string) => host.querySelector<T>(selector);
const OPEN = "[data-work-group] > button";
const press = (selector: string) => {
  act(() => one<HTMLButtonElement>(selector)!.click());
  act(() => vi.advanceTimersByTime(1_000)); // the fold's motion
};
const wake = (blocks: string, ids = ["todo_oncall"]) => formatPersonaEnvelope({ v: 1, id: "wake", channel: "supervision", kind: "supervise", todo_ids: ids }, blocks);
const facts = (...states: string[]) => wake("1. Task “Ask both on-call rotations” (todo_oncall, signal=worker_stopped): the worker reported completion\n   It said:\n     Both answered.\n" +
  states.map((state, i) => `   #${i + 1} [${state.replace("*", "")}] source=x\n`).join("") +
  `   Needs verification:${states.flatMap((state, i) => state === "met" ? [] : [` #${i + 1}`]).join("")}\n`);
/** A call of one of Persona's tools, from second `from` to `to` of the turn. */
const call = (id: string, tool: string, input: Record<string, unknown>, from: number, to?: number): Segment["steps"][number] => {
  const ts = (s: number) => new Date(Date.parse(at) + s * 1000).toISOString();
  return { kind: "tool", id, use: { id, seq: from, role: "assistant", kind: "tool_use", tool_name: `mcp__persona__${tool}`, tool_use_id: id, tool_input: input, ts: ts(from) }, images: [],
    ...(to === undefined ? {} : { result: { id: `${id}-r`, seq: from, role: "user", kind: "tool_result", tool_use_id: id, text: "ok", ts: ts(to) } }) };
};
const review = (input: Record<string, unknown>) => [call("review", "task_review", { todo_id: "todo_oncall", ...input }, 0, 1)];

it("is one line with the work it started: the task's name and the step Main is at, then its mark and the time", () => {
  draw("running");
  expect(lines()).toEqual(["live: Ask both on-call rotations | 0s"]); // from before the first step, with no second line for "in progress"
  expect(one("[data-work-state] [data-spinner]")).not.toBeNull();
  draw("running", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)]);
  act(() => vi.advanceTimersByTime(0));
  expect(lines()[0]).toContain("live: Ask both on-call rotations · 看任务 |"); // the task is named once
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2), call("b", "agent_read", { session_id: "agent-0001" }, 3, 8)]);
  expect(lines()).toEqual(["done: Ask both on-call rotations | 8s"]);
  expect(host.querySelectorAll("button")).toHaveLength(1); // the line is the one control
  expect(one("button")!.getAttribute("aria-expanded")).toBe("false");
  expect(one("[data-work-state] [data-mark]")!.dataset.mark).toBe("next"); // the task's own mark, still
  expect(one("button")!.title).toBe("Ask both on-call rotations · 看了任务和看了 Agent 进展 · 2 次工具调用");
  // the eye has the mark for it, a screen reader the word
  expect([...host.querySelectorAll(".sr-only")].map((el) => el.textContent)).toEqual(["督办"]);
  // where the line is cut, what Main does gives way before the name
  draw("running", STOPPED_REPORT, [call("a", "agent_read", { session_id: "agent-0001" }, 1)]);
  expect([one("[data-work-name]")!.className.includes("shrink-["), one("[data-work-heading]")!.className.includes("shrink-[9999]")]).toEqual([false, true]);
});

it("says after the name the task that Main handed out, and what it could not hand out", () => {
  const plan = (result: object) => { const step = call("p", "task_plan", { tasks: [{ title: "Write the note", prompt: "Do it" }] }, 1, 3) as { result: object }; step.result = { ...step.result, ...result }; return [step] as unknown as Segment["steps"]; };
  draw("handled", STOPPED_REPORT, plan({ is_error: true, text: "Task plan rejected." }));
  expect(lines()).toEqual(["done: Ask both on-call rotations · 1 项任务没派出去 | 3s"]);
  expect(one("[data-work-lead]")!.dataset.workLead).toBe("warning");
});

it("stays as the reader left it when the turn it started is over, and when it is drawn again", () => {
  draw("running");
  draw("handled");
  expect(one("[data-report-body]")).toBeNull();
  draw("running");
  press(OPEN);
  draw("handled");
  expect(one("[data-report-body]")).not.toBeNull();
  act(() => root.unmount());
  root = createRoot(host);
  draw("handled");
  expect(one("[data-report-body]")).not.toBeNull();
});

it("opens to what the Agent said and then to the steps, on one rail", () => {
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)]);
  press(OPEN);
  const rail = one("[data-work-detail]")!;
  expect(rail.firstElementChild!.querySelector("[data-report-summary]")).not.toBeNull();
  expect(rail.querySelectorAll("[data-action-row]")).toHaveLength(1);
  expect(host.querySelectorAll("[data-work-detail]")).toHaveLength(1);
});

it("does not say its task's name again in the steps, only another task's", () => {
  held.todos = [task(2), { ...task(0), id: "todo_b", title: "Second" }];
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2), call("b", "todo_get", { id: "todo_b" }, 3, 4)]);
  press(OPEN);
  expect([...host.querySelectorAll("[data-action-row]")].map((row) => row.textContent)).toEqual(["看任务", "看任务 · Second"]);
});

it("opens on the Agent's words and one line of facts, with the evidence a second click away and no protocol in either", () => {
  draw("running");
  press(OPEN);
  expect(one("[data-report-summary]")!.textContent).toContain("The ticket is open and both engineers have joined.");
  expect(one("[data-report-facts]")!.textContent).toBe("Agent 自报 2/24 条证据打开任务");
  expect(one("[data-report-pieces]")).toBeNull();
  expect(host.textContent).not.toMatch(PROTOCOL);
  press("[data-report-evidence]");
  expect([...host.querySelectorAll("[data-report-pieces] li")].map((piece) => piece.textContent)).toEqual([
    "ticket=1001, chat=group_a … =engineer.b, card=message_1", "Feedback group: not joined (2300 … ary=engineer.c",
    "ticket create (rc=0 … read back: four questions, no private data.", "另有 1 条未随消息附上"]);
  expect([host.textContent, ...[...host.querySelectorAll("[title]")].map((el) => el.getAttribute("title"))].join("\n")).not.toMatch(PROTOCOL);
  press(OPEN);
  expect(one("[data-report-body]")).toBeNull();
});

it.each([
  ["whole", ["met*", "met*", "met*"], "Agent 自报 3/3"],
  ["checked by somebody", ["met", "met", "met"], "已核对 3/3"],
  ["on the way", ["met*", "not_met", "pending"], "Agent 自报 1/3 · 第 2 项未达成 · 第 3 项待完成"],
  ["none met", ["not_met", "not_met", "pending"], "第 1、2 项未达成 · 第 3 项待完成"],
  ["not begun", ["pending", "pending", "pending"], ""],
  ["named in part", ["met*", "met*"], "Agent 自报 · 第 1、2 项已达成"],
] as const)("counts criteria where it opens, each fact once and by whose word: %s", (_, states, words) => {
  held.todos = [task(3)];
  draw("handled", facts(...states));
  expect(lines()).toEqual(["done: Ask both on-call rotations | "]);
  press(OPEN);
  expect(one("[data-report-facts]")!.textContent).toBe(`${words}打开任务`);
});

it("says nothing of an accepted one that its Agent claimed, and counts nothing of a task it does not know", () => {
  draw("handled", facts("met*", "not_met"), review({ accept: { note: "ok" } }));
  press(OPEN);
  expect(one("[data-report-facts]")!.textContent).toBe("打开任务");
  forgetExpanded();
  held.todos = [];
  draw("handled", facts("met*", "not_met"));
  press(OPEN);
  expect(one("[data-report-facts]")!.textContent).toBe("Agent 自报 · 第 1 项已达成 · 第 2 项未达成打开任务");
});

it.each([
  ["the worker needs input (blocked); on box session_id=agent-0001", "worker_input", [], "阻塞", "next"],
  ["the worker could not continue (turn_error); on box session_id=agent-0001", "worker_fault", [], "异常", "next"],
  // what the mark says, or what says nothing, has no word
  ["the worker needs input (question); on box session_id=agent-0001", "worker_input", [], "", "next"],
  ["(Accepted by its supervisor Agent s2; all three checked)", "accepted", [], "", "verified"],
  ["(Cancelled, not done: no longer needed)", "accepted", [], "已取消", "closed"],
  ["(Closed as cannot be done: the repository is archived)", "accepted", [], "无法完成", "closed"],
  // what Main decided goes before what the report said
  ["the worker needs input (blocked); on box session_id=agent-0001", "worker_input", review({ close: { outcome: "cannot" } }), "无法完成", "closed"],
  ["the worker could not continue (turn_error); on box session_id=agent-0001", "worker_fault", review({ close: { outcome: "unwanted" } }), "已取消", "closed"],
  ["the worker needs input (blocked); on box session_id=agent-0001", "worker_input", review({ accept: { note: "ok" } }), "", "verified"],
  ["the worker reported completion; on box session_id=agent-0001", "worker_stopped", review({ rework: { reason: "one more" } }), "已退回", "rework"],
  ["the check you set is due; on box session_id=agent-0001", "check_due", review({ wait: { in: "25m" } }), "", "waiting"],
  // but a set check settles nothing
  ["the worker needs input (blocked); on box session_id=agent-0001", "worker_input", review({ wait: { in: "25m" } }), "阻塞", "waiting"],
] as const)("has a word only for what the mark cannot say: %s", (what, signal, steps, word, mark) => {
  held.todos = []; // a task that is no longer listed: the report itself says how it ended
  draw("handled", wake(`1. Task “Ask both on-call rotations” (todo_oncall, signal=${signal}): ${what}\n`), steps as Segment["steps"]);
  expect([one("[data-work-word]")?.textContent ?? "", one("[data-verdict]")?.dataset.verdict ?? one("[data-mark]")!.dataset.mark]).toEqual([word, mark]);
});

it("has the mark of the last verdict the turn gave on its task, however the call was written, and the task's own only without one", () => {
  const wait = { todo_id: "todo_oncall", wait: { in: "25m" } }, [waits] = review(wait);
  const proof = call("proof", "task_review", { todo_id: "todo_oncall", verification: [{ criterion: 1, subject_fingerprint: "a1" }] }, 2, 3);
  const mark = (...steps: Segment["steps"]) => {
    draw("handled", STOPPED_REPORT, steps);
    return one("[data-verdict]")?.dataset.verdict ?? one("[data-mark]")!.dataset.mark;
  };
  expect(mark(waits, call("later", "task_review", { todo_id: "todo_oncall", accept: {} }, 2, 3))).toBe("verified");
  expect(mark(waits, proof)).toBe("waiting"); // a proof is no verdict
  expect(mark(call("wrapped", "persona_call", { name: "task_review", arguments: wait }, 0, 1))).toBe("waiting");
  expect(mark(...review({ verdict: "parked" }))).toBe("waiting"); // an older transcript's
  // nothing was said of it, or only a proof; the call was refused, or is still on its way; it was about another task
  expect(mark()).toBe("next");
  expect(mark(proof)).toBe("next");
  expect(mark({ ...waits, result: { id: "r", seq: 1, role: "user", kind: "tool_result", text: "no task", is_error: true } } as typeof waits)).toBe("next");
  expect(mark(call("open", "task_review", wait, 0))).toBe("next");
  expect(mark(call("other", "task_review", { ...wait, todo_id: "todo_other" }, 0, 1))).toBe("next");
});

it("says that the turn was stopped, once it is", () => {
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)], true);
  expect(lines()).toEqual(["done: Ask both on-call rotations | 已中断2s"]);
});

const BATCH = wake("1. Task “First” (todo_a, signal=worker_fault): the worker could not continue (turn_error); on box session_id=agent-0001\n\n2. Task “Second” (todo_b, signal=accepted)\n   Acceptance criteria: not recorded\n\n3. Task “Third” (todo_c, signal=check_due): the check you set is due\n", ["todo_a", "todo_b", "todo_c"]);

it("puts each step of a batch on the line of the task it names, with the time it took; the line at work is the one that turns", () => {
  held.todos = [{ ...task(0), id: "todo_b", title: "Second", agents: [{ machine_id: "box", session_id: "agent-b", linked_at: at }] }];
  const steps = [call("a", "todo_get", { id: "todo_a" }, 1, 2), call("b", "agent_read", { session_id: "agent-b" }, 3, 9), call("k", "knowledge_search", { query: "x" }, 10, 13)];
  draw("handled", BATCH, steps);
  expect(lines()).toEqual(["done: First | 异常2s", "done: Second | 7s", "done: Third | 4s"]); // 13 s in all
  act(() => host.querySelectorAll<HTMLButtonElement>(OPEN)[1].click());
  act(() => vi.advanceTimersByTime(1_000));
  expect([...host.querySelectorAll("[data-action-row]")].map((row) => (row as HTMLElement).dataset.toolUse)).toEqual(["b"]);
  forgetExpanded();
  draw("running", BATCH, steps.slice(0, 1).concat(call("b", "agent_read", { session_id: "agent-b" }, 3)));
  expect(lines().map((line) => line.slice(0, 12))).toEqual(["done: First ", "live: Second", "done: Third "]);
  expect(host.querySelectorAll("[data-work-state] [data-spinner]")).toHaveLength(1);
});

it("takes no compact range for the work of one task of a batch before it is opened", () => {
  const range = { kind: "fold", id: "f", item: { id: "fold:f", seq: 2, role: "assistant", kind: "fold", ts: at, fold: { items: 4, tools: 2, thoughts: 0, through_seq: 6, through_id: "z", until: at, tool_names: ["mcp__persona__todo_get"] } } } as unknown as Segment["steps"][number];
  draw("handled", BATCH, [range]);
  expect(lines()).toEqual(["done: First | 异常", "done: Second | ", "done: Third | "]);
  expect([...host.querySelectorAll(OPEN)].every((line) => line.hasAttribute("aria-expanded"))).toBe(true); // any of them opens it
});

it("draws a line for each task of a batch, each open by itself; one with nothing to read opens its task", () => {
  draw("handled", BATCH);
  press(OPEN);
  draw("handled", BATCH);
  expect([...host.querySelectorAll("[data-report-body]")].map((body) => body.textContent)).toEqual(["异常告警打开任务"]);
  expect(held.openTask).not.toHaveBeenCalled(); // opening a report goes nowhere
  press("[data-report-task]");
  expect(held.openTask).toHaveBeenLastCalledWith("todo_a");
  const second = host.querySelectorAll<HTMLButtonElement>(OPEN)[1];
  expect(second.hasAttribute("aria-expanded")).toBe(false);
  act(() => second.click());
  expect(held.openTask).toHaveBeenLastCalledWith("todo_b");
});

it("names a to-do the Agent wrote by its id", () => {
  held.todos = [task(2), { ...task(0), id: "todo_0123456789abcdef", title: "Swap the upload channel" }];
  draw("handled", wake("1. Task “Ask both on-call rotations” (todo_oncall, signal=worker_stopped): the worker reported completion\n   It said:\n     Waits for todo_0123456789abcdef.\n"));
  press(OPEN);
  expect(one("[data-report-summary]")!.textContent).toBe("Waits for Swap the upload channel.");
});
