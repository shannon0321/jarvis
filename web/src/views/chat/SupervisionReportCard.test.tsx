// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { transcriptItems } from "../../lib/item-upserts";
import { loadPages } from "../../lib/lazy-page";
import { chatLines } from "../../lib/chat-lines";
import type { ConversationRole } from "../../lib/conversation-role";
import story from "../../../../spec/fixtures/cockpit/asked_owner.json";
import { formatPersonaEnvelope } from "../../lib/injected";
import { missionOf, taskLook, type Mission, type MissionInput } from "../../lib/mission";
import { EMPTY_MISSION, MissionContext, missionStore } from "../../lib/mission-store";
import type { Segment, UserMessage } from "../../lib/timeline-types";
import { makeSessionLookup, type Todo } from "../../lib/todos";
import { emptyTaskIndex } from "../../lib/tasks";
import type { ExternalDecision, Item, Session } from "../../lib/types";
import { workBlocks, type WorkGroupNode } from "../../lib/work-groups";
import { STOPPED_REPORT } from "../../test-support/supervision-report-fixture";
import { ChatContext } from "./chat-context";
import { forgetExpanded } from "./expanded";
import { ChatLineView } from "./Lines";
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
beforeAll(async () => { await loadPages(); }, 60_000);
beforeEach(() => { vi.useFakeTimers({ now: Date.parse(at) }); forgetExpanded(); held.openTask.mockClear(); held.todos = [task(2)]; host = document.body.appendChild(document.createElement("div")); root = createRoot(host); });
afterEach(() => { act(() => root.unmount()); host.remove(); vi.useRealTimers(); });

const draw = (state: "running" | "handled", text = STOPPED_REPORT, steps: Segment["steps"] = [], cut = false, mission: Mission = EMPTY_MISSION) => {
  const raw: Item = { id: "report", seq: 1, role: "user", kind: "text", ts: at, text, source: { kind: "supervision" } };
  const msg = { id: "report", text, images: [], contexts: [], source: { kind: "supervision" }, rawInput: [raw] } as unknown as UserMessage;
  const live = state === "running";
  const segment = { id: "turn", start: at, end: live ? undefined : at, steps, cut, answer: live ? undefined : { text: "Noted." } } as unknown as Segment;
  const made = workBlocks(steps, { live, turnStart: at })[0] as WorkGroupNode | undefined;
  const work = made ? { ...made, id: "report-report" } : live ? { kind: "group" as const, id: "report-report", children: [], live, startedAt: Date.parse(at) } : undefined;
  act(() => root.render(<MissionContext.Provider value={missionStore({ ...mission, fresh: [], online: true, known: true, reading: false, hold: () => {} })}>
    <ChatContext.Provider value={{ scope: "x:", tasks: emptyTaskIndex(), subagents: [], lineStyle: "assistant" }}>
      <SupervisionReportCard msg={msg} segment={segment} work={work} p={{ mid: "box", sid: "main", scope: "x:", expandFold: async () => {}, turnLive: live, turnStart: at }} />
    </ChatContext.Provider>
  </MissionContext.Provider>));
};
/** Every line as it reads: why it came in, its name with what it says after it, its word and its time. */
const lines = () => [...host.querySelectorAll<HTMLElement>("[data-work-group]")].map((line) => {
  const said = (name: string) => line.querySelector(`:scope > button [data-work-${name}]`)?.textContent ?? "";
  return `${line.dataset.workGroup}: ${said("label")} | ${said("name")}${said("heading").replace("\u00a0", " ")} | ${said("word")}${said("duration") || said("elapsed")}`;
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

it("is one line with the work it started: why it came in, the task's name and the step Main is at, then its mark and the time", () => {
  draw("running");
  expect(lines()).toEqual(["live: 督办 · 验收 | Ask both on-call rotations | 0s"]); // from before the first step, with no second line for "in progress"
  expect(one("[data-work-state] [data-spinner]")).not.toBeNull();
  draw("running", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)]);
  act(() => vi.advanceTimersByTime(0));
  expect(lines()[0]).toContain("live: 督办 · 验收 | Ask both on-call rotations · 看任务 |"); // the task is named once
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2), call("b", "agent_read", { session_id: "agent-0001" }, 3, 8)]);
  expect(lines()).toEqual(["done: 督办 · 验收 | Ask both on-call rotations | 8s"]);
  expect(host.querySelectorAll("button")).toHaveLength(1); // the line is the one control
  expect(one("button")!.getAttribute("aria-expanded")).toBe("false");
  expect(one("[data-work-state] [data-verdict]")!.dataset.verdict).toBe("heartbeat"); // what the turn came to: it only looked
  expect(one("button")!.title).toBe("督办 · 验收 · Ask both on-call rotations · 看了任务和看了 Agent 进展 · 2 次工具调用");
  expect(host.querySelector(".sr-only")).toBeNull(); // read out as it is seen
  // where the line is cut, what Main does gives way before the name, and why it came in never
  draw("running", STOPPED_REPORT, [call("a", "agent_read", { session_id: "agent-0001" }, 1)]);
  expect([one("[data-work-name]")!.className.includes("shrink-["), one("[data-work-heading]")!.className.includes("shrink-[9999]"), one("[data-work-label]")!.className.includes("shrink-0")]).toEqual([false, true, true]);
});

it("says after the name the task that Main handed out, and what it could not hand out", () => {
  const plan = (result: object) => { const step = call("p", "task_plan", { tasks: [{ title: "Write the note", prompt: "Do it" }] }, 1, 3) as { result: object }; step.result = { ...step.result, ...result }; return [step] as unknown as Segment["steps"]; };
  draw("handled", STOPPED_REPORT, plan({ is_error: true, text: "Task plan rejected." }));
  expect(lines()).toEqual(["done: 督办 · 验收 | Ask both on-call rotations · 1 项任务没派出去 | 3s"]);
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
  expect(lines()).toEqual(["done: 督办 · 验收 | Ask both on-call rotations | "]);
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

const reads = () => [one("[data-work-label]")!.textContent, one("[data-verdict]")!.dataset.verdict, one("[data-work-word]")?.textContent ?? ""];
const REASONS = [
  ["worker_input", "the worker needs input (question); on box session_id=agent-0001", "提问", "Question"],
  ["worker_input", "the worker needs input (blocked); on box session_id=agent-0001", "受阻", "Blocked"],
  ["worker_stopped", "the worker reported completion; on box session_id=agent-0001", "验收", "Review"],
  ["worker_stopped", "the worker ended its turn; on box session_id=agent-0001", "验收", "Review"],
  ["check_due", "the check you set is due; on box session_id=agent-0001", "复查", "Recheck"],
  ["worker_fault", "the worker could not continue (turn_error); on box session_id=agent-0001", "异常", "Issue"],
  ["parent_closeout", "the child to-dos are complete", "子任务完成", "Subtasks completed"],
  ["ready_for_main_closeout", "checks passed, still open for Main to decide", "复核通过", "Checks passed"],
  ["todo_ready", "the prerequisites are satisfied", "任务就绪", "Task ready"],
  ["main_reviewed", "Main closed subtask todo_release. Continue supervising the remaining work", "主对话已复核子任务", "Main reviewed a subtask"],
  ["delivery_update", "(The pull request reports: open.)", "有更新", "Update"],
] as const;
const VERDICTS = [
  [{ accept: { note: "ok" } }, "verified", "", ""], [{ wait: { in: "25m" } }, "waiting", "", ""], [{ rework: { reason: "one more" } }, "rework", "已退回", "Sent back"],
  [{ close: { outcome: "cannot" } }, "closed", "无法完成", "Can't be done"], [{ close: { outcome: "unwanted" } }, "closed", "已取消", "Cancelled"], [undefined, "heartbeat", "", ""],
] as const;

it.each(["zh-Hans", "en"] as const)("says before the name why the task came in, and by its mark and a word after it what was decided: %s", async (language) => {
  held.todos = []; // a task that is no longer listed: the report itself says how it ended
  await initI18n(language);
  const zh = language === "zh-Hans", why = (word: string) => zh ? `督办 · ${word}` : `Supervision · ${word}`;
  const came = (signal: string, what: string, steps: Segment["steps"] = []) => { draw("handled", wake(`1. Task “Ask both on-call rotations” (todo_oncall, signal=${signal}): ${what}\n`), steps); return reads(); };
  try {
    for (const [signal, what, zhWord, enWord] of REASONS) for (const [verdict, mark, zhThen, enThen] of VERDICTS) {
      expect(came(signal, what, verdict && review(verdict)), `${signal} ${mark}`).toEqual([why(zh ? zhWord : enWord), mark, zh ? zhThen : enThen]);
    }
    // a report of how it ended has its mark from the start, and says it once
    expect(came("accepted", "(Accepted by its supervisor Agent s2; all three checked)")).toEqual([why(zh ? "已结束" : "Ended"), "verified", ""]);
    expect(came("accepted", "(Cancelled, not done: no longer needed)")).toEqual([why(zh ? "已取消" : "Cancelled"), "closed", ""]);
    expect(came("accepted", "(Closed as cannot be done: the repository is archived)")).toEqual([why(zh ? "无法完成" : "Can't be done"), "closed", ""]);
    // one this page does not know is still said to be supervision
    expect(came("a_later_signal", "something new")).toEqual([zh ? "督办" : "Supervision", "heartbeat", ""]);
  } finally { await initI18n("zh-Hans"); }
});

it("leaves the long English word out on a phone, where the task's name needs the room", async () => {
  vi.stubGlobal("matchMedia", (media: string) => ({ matches: media.includes("767px"), media, addEventListener() {}, removeEventListener() {} }));
  try {
    draw("handled");
    expect(reads()[0]).toBe("督办 · 验收");
    await initI18n("en");
    draw("handled");
    expect(reads()[0]).toBe("Review");
  } finally { vi.unstubAllGlobals(); await initI18n("zh-Hans"); }
});

/** A conversation as its page draws it, from the items the hub sends. */
const converse = async (role: ConversationRole, ...items: Partial<Item>[]) => {
  const all = items.map((item, seq): Item => ({ id: `m${seq}#0`, seq, role: "user", kind: "text", ts: at, ...item }));
  await act(async () => {
    root.render(<ChatContext.Provider value={{ scope: "x:", tasks: emptyTaskIndex(), subagents: [], lineStyle: role === "main" ? "assistant" : "agents" }}>
      {chatLines(all, { role }).map((line) => <ChatLineView key={line.id} line={line} mid="box" sid="s" isMain={role === "main"} expandFold={async () => {}} />)}
    </ChatContext.Provider>);
    await vi.dynamicImportSettled(); // the line comes with a chunk of its own
  });
};
/** The server's own sample of a message. */
const sample = (name: string) => readFileSync(join(__dirname, `../../../../server/internal/assistant/testdata/prompts/${name}.golden`), "utf8");
const MARKED: Partial<Item> = { source: { kind: "supervision" }, injected: { kind: "system", state: "supervise", level: "triage", line: "督办：1 个派出去的任务要处理" } };

// A decision, a report during its tool loop, then an owner message before the final reply.
const replay = transcriptItems(readFileSync(join(__dirname,
  "../../../../server/internal/node/harness/agy/agyruntime/testdata/mid_turn.golden.jsonl"), "utf8").trim().split("\n").map(line => JSON.parse(line)));

it.each(["en", "zh-Hans"] as const)("keeps mixed work outside the incoming report in native order (%s)", async (lang) => {
  await initI18n(lang);
  try {
    await converse("main", ...replay);
    const segments = host.querySelectorAll("[data-segment]");
    expect(segments).toHaveLength(3);
    expect(segments[2].textContent).toContain("What changed?");
    expect(segments[1].textContent).toContain("Select cover image");
    const report = segments[1].querySelector("[data-supervision-report]")!;
    press("[data-supervision-report] " + OPEN);
    expect(report.textContent).toContain("Waiting for a color choice.");
    expect(report.querySelector("[data-verdict]")?.getAttribute("data-verdict")).toBe("steer");
    expect(report.querySelector("[data-work-duration], [data-thinking], [data-work-operation]")).toBeNull();
    const work = segments[1].querySelector<HTMLElement>('[data-group-id^="work-"]')!;
    act(() => work.querySelector("button")!.click());
    await act(async () => { await vi.dynamicImportSettled(); });
    const steps = [...work.querySelectorAll<HTMLElement>("[data-thinking], [data-work-operation]")];
    expect(steps.map(row => row.dataset.workOutcome ?? row.textContent)).toEqual([
      "Retry with the missing summary.", "failed", "delivered", "Wait for the check.", "accepted",
    ]);
    const failure = steps[1];
    expect(failure.textContent).toContain(t("assistant-tasks.dispatch_reason_invalid_params"));
    expect(failure.textContent).not.toMatch(/written=false|part_of|Example:|verify tasks/);
    expect(failure.querySelector("button")?.getAttribute("aria-expanded")).toBe("false");
    act(() => failure.querySelector("button")!.click());
    expect(failure.textContent).toContain('Example: [{"title":"Check the guide"');
  } finally {
    await initI18n("zh-Hans");
  }
});

it.each([
  ["envelope", "plan"], ["envelope", "task"], ["heading", "plan"], ["heading", "task"],
])("keeps earlier mixed work separate with report IDs in the %s and parent on the %s", async (report, parent) => {
  const earlier = replay.map(item => {
    if (item.source?.kind === "supervision") {
      const text = report === "heading" ? item.text!.slice(item.text!.indexOf("1. Task")) : item.text;
      return { ...item, text, facets: { ...item.facets, input: { via: "typed" } } };
    }
    const args = item.tool_input;
    if (parent === "task" && args?.part_of && Array.isArray(args.tasks)) {
      const { part_of, tasks, ...rest } = args;
      return { ...item, tool_input: { ...rest, tasks: tasks.map(task => ({ ...task, part_of })) } };
    }
    return item;
  });
  await converse("main", ...earlier);
  expect(host.querySelectorAll("[data-segment]")).toHaveLength(3);
  expect(one("[data-supervision-report] [data-work-name]")?.textContent).toContain("Select cover image");
  expect(one("[data-supervision-report] [data-work-duration]")).toBeNull();
  expect(host.querySelectorAll('[data-group-id^="work-"]')).toHaveLength(2);
});

it.each(["steer", "queued", "typed"])("only a report that starts work heads its steps (%s)", async (via) => {
  const report = { ...MARKED, text: STOPPED_REPORT, facets: { input: { via } } };
  await converse("main", report, { role: "assistant", kind: "thinking", text: "Consider the response." });
  press("[data-supervision-report] " + OPEN);
  expect(Boolean(one("[data-supervision-report] [data-thinking]"))).toBe(via === "typed");
  expect(host.querySelectorAll("[data-work-group]")).toHaveLength(via === "typed" ? 1 : 2);
});

it("keeps a queued report separate from an unrelated send, including its status", async () => {
  await converse("main", { ...MARKED, text: STOPPED_REPORT, queued: true },
    { role: "assistant", kind: "tool_use", tool_name: "mcp__persona__agent_send", tool_use_id: "send", tool_input: { session_id: "other", text: "Continue" } },
    { kind: "tool_result", tool_use_id: "send", text: "Sent." });
  expect(host.querySelectorAll("[data-work-group]")).toHaveLength(2);
  expect(one("[data-supervision-report] [data-verdict]")?.dataset.verdict).toBe("heartbeat");
});

it.each(["main", "supervisor", "agent"] as const)("is the same line wherever the supervising is done, with a reason for each signal the server knows: %s", async (role) => {
  held.todos = [];
  const text = sample("supervisor_message.every_kind"), signals = [...text.matchAll(/signal=(\w+)\)/gu)].map(([, signal]) => signal);
  expect(signals).toEqual(["worker_stopped", "worker_fault", "worker_input", "check_due", "todo_ready", "parent_closeout", "accepted", "ready_for_main_closeout", "delivery_update"]);
  const example = (why: string) => `done: 督办 · ${why} | Example task | `;
  const expected = [
    ...["验收", "异常", "提问", "复查", "任务就绪", "子任务完成"].map(example),
    "done: 督办 · 有更新 | Release | ",
    example("复核通过"), example("有更新"),
  ];
  // as today's hub marks it, as one that gives only the mark, and from a page kept from before either
  for (const wire of [MARKED, { injected: MARKED.injected, client_msg_id: "sent-1" }, {}]) {
    await converse(role, { text, ...wire });
    // the line is drawn by a chunk of its own: on a busy machine its first load ends after dynamicImportSettled
    await vi.waitFor(() => expect(lines()).toEqual(expected), { timeout: 10_000 });
    expect(host.querySelector("[data-user-bubble], [data-injected], [data-supervision]")).toBeNull();
  }
}, 30_000);

it("draws what a supervisor Agent starts with as the tasks it takes on, and not as somebody's message", async () => {
  held.todos = [];
  const role = '<persona-context kind="conversation-role">\nSupervise this to-do.\n</persona-context>\n\n', text = role + sample("task_supervisor_attached");
  const wire = { client_msg_id: "first-1", facets: { native: { agent: "claude", type: "user" } } };
  for (const chat of ["supervisor", "agent"] as const) {
    await converse(chat, { text, ...wire });
    expect(lines()).toEqual(["done: 督办 · 接手 | Example task | ", "done: 督办 · 接手 | Another task | "]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
  }
  press(OPEN);
  expect([...host.querySelectorAll("[data-report-summary] li")].map((li) => li.textContent)).toEqual(["The change is merged", "The checks pass"]);
  expect(host.textContent).not.toMatch(/todo_example|Monitor and review/u);
  // the same words from somebody are their message
  await converse("supervisor", { text: sample("task_supervisor_attached"), ...wire });
  expect(host.querySelector("[data-user-bubble]")).not.toBeNull();
});

it("keeps the way to its task over the steps where the message says nothing more, once and only there", () => {
  const due = wake("1. Task “Ask both on-call rotations” (todo_oncall, signal=check_due): the check you set is due\n");
  draw("handled", due, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)]);
  press(OPEN);
  expect(one("[data-report-body]")!.textContent).toBe(t("chat-supervisionreport.open_task"));
});

const refused = (step: Segment["steps"][number]) => ({ ...step, result: { id: "r", seq: 1, role: "user", kind: "tool_result", text: "no task", is_error: true } }) as typeof step;
const mark = (...steps: Segment["steps"]) => {
  draw("handled", STOPPED_REPORT, steps);
  return one("[data-verdict]")!.dataset.verdict;
};

it("has the mark of the last verdict the turn gave on its task, however the call was written, and without one that it looked", () => {
  const wait = { todo_id: "todo_oncall", wait: { in: "25m" } }, [waits] = review(wait);
  const proof = call("proof", "task_review", { todo_id: "todo_oncall", verification: [{ criterion: 1, subject_fingerprint: "a1" }] }, 2, 3);
  expect(mark(waits, call("later", "task_review", { todo_id: "todo_oncall", accept: {} }, 2, 3))).toBe("verified");
  expect(mark(waits, proof)).toBe("waiting"); // a proof is no verdict
  expect(mark(call("wrapped", "persona_call", { name: "task_review", arguments: wait }, 0, 1))).toBe("waiting");
  expect(mark(...review({ verdict: "parked" }))).toBe("waiting"); // an older transcript's
  const [step] = review({}), shell = (command: string) => mark({ ...step, use: { ...(step as { use: Item }).use, tool_name: "Bash", tool_input: { command } } } as typeof step);
  expect(shell(`personad tool task_review '{"todo_id":"todo_oncall","accept":{"note":"ok"}}'`)).toBe("verified"); // from the runtime's shell
  // nothing was said of it, or only a proof; the call was refused, or is still on its way; it was about another task
  expect(mark()).toBe("heartbeat");
  expect(mark(proof)).toBe("heartbeat");
  expect(mark(refused(waits))).toBe("heartbeat");
  expect(mark(call("open", "task_review", wait, 0))).toBe("heartbeat");
  expect(mark(call("other", "task_review", { ...wait, todo_id: "todo_other" }, 0, 1))).toBe("heartbeat");
});

it("has the mark of a question it asked, of the owner from Main and of Main from a supervisor Agent", () => {
  const about = { todo_id: "todo_oncall" }, ask = call("ask", "decision_request", { ...about, question: "Which one?", options: ["A"] }, 1, 2);
  expect(mark(ask)).toBe("escalated");
  expect(mark(call("up", "ask_escalate", { ...about, reason: "Only you can say" }, 1, 2))).toBe("escalated");
  expect(mark(call("wrapped", "persona_call", { name: "decision_request", arguments: { ...about, question: "Which one?" } }, 1, 2))).toBe("escalated");
  expect([mark(...review({ escalate: { question: "Which one?" } })), mark(...review({ verdict: "needs_user" }))]).toEqual(["escalated", "escalated"]); // an older transcript's
  expect(mark(...review({ rework: { reason: "one more" } }), ask)).toBe("rework"); // what it decided goes before what it asked besides
  expect(reads()[2]).toBe("已退回");
  // it did not go through, or is about another task, or none
  expect(mark(refused(ask))).toBe("heartbeat");
  expect(mark(call("ask", "decision_request", { question: "Which one?" }, 1, 2))).toBe("heartbeat");
  const passed = (input: Record<string, unknown>) => mark(call("report", "report_to_supervisor", input, 1, 2));
  expect(passed({ kind: "question", text: "Which one?" })).toBe("escalated"); // it has the one task
  expect(passed({ todo_id: "", kind: "question", text: "Which one?" })).toBe("escalated");
  expect(passed({ ...about, kind: "blocked", text: "No access" })).toBe("escalated");
  expect(passed({ todo_id: "todo_other", kind: "question", text: "Which one?" })).toBe("heartbeat");
  expect(passed({ ...about, kind: "progress", text: "Half of it" })).toBe("heartbeat");
});

it("has the mark of a message where the turn only wrote to an Agent, whoever is on the task since", () => {
  const send = (input: Record<string, unknown>) => call("send", "agent_send", { text: "Go on", ...input }, 1, 2);
  const marks = () => [...host.querySelectorAll<HTMLElement>("[data-verdict]")].map((el) => el.dataset.verdict);
  for (const todos of [[{ ...task(2), agents: [{ machine_id: "box", session_id: "agent-0001", linked_at: at }] }], []]) {
    held.todos = todos;
    expect(mark(send({ session_id: "agent-0001" }))).toBe("steer");
  }
  expect(mark(call("answer", "interaction_answer", { interaction_id: "i1", answer: "1" }, 1, 2))).toBe("steer");
  expect(mark(send({ session_id: "agent-0001" }), ...review({ wait: { in: "25m" } }))).toBe("waiting"); // what it decided goes before
  expect(mark(refused(send({ session_id: "agent-0001" })))).toBe("heartbeat");
  draw("handled", wake("1. Task “Ask both on-call rotations” (todo_oncall, signal=accepted): (Accepted by its supervisor Agent s2)\n"), [send({ session_id: "agent-0001" })]);
  expect(marks()).toEqual(["verified"]); // it came in with its verdict
  // of a batch, the line of the task whose Agent it is — by live todo, by todo_id, by the wake's session_id, or from a shell
  held.todos = [{ ...task(0), id: "todo_c", agents: [{ machine_id: "box", session_id: "agent-c", linked_at: at }] }];
  draw("handled", BATCH, [send({ session_id: "agent-c" })]);
  expect(marks()).toEqual(["heartbeat", "verified", "steer"]);
  held.todos = [];
  draw("handled", BATCH, [send({ todo_id: "todo_c" })]);
  expect(marks()).toEqual(["heartbeat", "verified", "steer"]);
  draw("handled", BATCH, [send({ session_id: "agent-0001" })]);
  expect(marks()).toEqual(["steer", "verified", "heartbeat"]);
  const baseStep = send({ session_id: "agent-0001" });
  const shellSend = { ...baseStep, use: { ...(baseStep as { use: Item }).use, tool_name: "Bash", tool_input: { command: `personad tool agent_send '{"session_id":"agent-0001","text":"Go on"}'` } } } as typeof baseStep;
  draw("handled", BATCH, [shellSend]);
  expect(marks()).toEqual(["steer", "verified", "heartbeat"]);
});

// The story the manager's own test records (server/internal/assistant/asked_owner_test.go): an Agent asks, Main puts the
// question to the owner, who answers; then Main leaves the task without a next step, and asking it again changes nothing.
it("says of a turn what it did, whatever becomes of its task", () => {
  const stopped: Session = { machine_id: "box", session_id: "s1", agent: "claude", cwd: "/code/app", status: "idle", state: "idle" } as Session;
  const card = { id: "odc_1", todo_id: "todo_1", state: "pending", created_at: at, card: { title: "Which logs may be archived?", actions: [] } } as unknown as ExternalDecision;
  const states = (["asked", "answered", "left", "given_up"] as const).map((step) => {
    const todos = held.todos = [story[step] as unknown as Todo];
    const needsYou = { actions: step === "asked" ? [{ kind: "decision", id: card.id, revision: "1", decision: card }] : [], entries: { needsYou: [], agents: [] } } as unknown as MissionInput["needsYou"];
    const mission = missionOf({ loaded: true, todos, needsYou, lookup: makeSessionLookup([stopped]), interactions: [], now: Date.parse(at) });
    draw("handled", story.told, [call("ask", "decision_request", story.request, 1, 2)], false, mission);
    const look = taskLook(mission.tasks.get("todo_1")!, true);
    return [...reads(), look.state, look.why];
  });
  expect(states).toEqual([
    ["督办 · 提问", "escalated", "", "needs", ""],
    ["督办 · 提问", "escalated", "", "waits", expect.any(String)],
    ["督办 · 提问", "escalated", "", "waits", "异常搁置 · 没有 Agent 在做"], // its supervisor is being asked: said in words, no failure
    ["督办 · 提问", "escalated", "", "failed", "异常搁置 · 没有 Agent 在做"],
  ]);
});

it("says that the turn was stopped, once it is", () => {
  draw("handled", STOPPED_REPORT, [call("a", "todo_get", { id: "todo_oncall" }, 1, 2)], true);
  expect(lines()).toEqual(["done: 督办 · 验收 | Ask both on-call rotations | 已中断2s"]);
});

const BATCH = wake("1. Task “First” (todo_a, signal=worker_fault): the worker could not continue (turn_error); on box session_id=agent-0001\n\n2. Task “Second” (todo_b, signal=accepted)\n   Acceptance criteria: not recorded\n\n3. Task “Third” (todo_c, signal=check_due): the check you set is due\n", ["todo_a", "todo_b", "todo_c"]);

it("puts each step of a batch on the line of the task it names, with the time it took; the line at work is the one that turns", () => {
  held.todos = [{ ...task(0), id: "todo_b", title: "Second", agents: [{ machine_id: "box", session_id: "agent-b", linked_at: at }] }];
  const steps = [call("a", "todo_get", { id: "todo_a" }, 1, 2), call("b", "agent_read", { session_id: "agent-b" }, 3, 9), call("k", "knowledge_search", { query: "x" }, 10, 13)];
  draw("handled", BATCH, steps);
  expect(lines()).toEqual(["done: 督办 · 异常 | First | 2s", "done: 督办 · 已结束 | Second | 7s", "done: 督办 · 复查 | Third | 4s"]); // 13 s in all
  act(() => host.querySelectorAll<HTMLButtonElement>(OPEN)[1].click());
  act(() => vi.advanceTimersByTime(1_000));
  expect([...host.querySelectorAll("[data-action-row]")].map((row) => (row as HTMLElement).dataset.toolUse)).toEqual(["b"]);
  forgetExpanded();
  draw("running", BATCH, steps.slice(0, 1).concat(call("b", "agent_read", { session_id: "agent-b" }, 3)));
  expect(lines().map((line) => line.split(" | ").slice(0, 2).join(" "))).toEqual(["done: 督办 · 异常 First", expect.stringContaining("live: 督办 · 已结束 Second"), "done: 督办 · 复查 Third"]);
  expect(host.querySelectorAll("[data-work-state] [data-spinner]")).toHaveLength(1);
});

it("takes no compact range for the work of one task of a batch before it is opened", () => {
  const range = { kind: "fold", id: "f", item: { id: "fold:f", seq: 2, role: "assistant", kind: "fold", ts: at, fold: { items: 4, tools: 2, thoughts: 0, through_seq: 6, through_id: "z", until: at, tool_names: ["mcp__persona__todo_get"] } } } as unknown as Segment["steps"][number];
  draw("handled", BATCH, [range]);
  expect(lines()).toEqual(["done: 督办 · 异常 | First | ", "done: 督办 · 已结束 | Second | ", "done: 督办 · 复查 | Third | "]);
  expect([...host.querySelectorAll(OPEN)].every((line) => line.hasAttribute("aria-expanded"))).toBe(true); // any of them opens it
});

it("draws a line for each task of a batch, each open by itself; one with nothing to read opens its task", () => {
  const batch = BATCH.replace("(turn_error); on box", "(turn_error) (The model did not answer.); on box");
  draw("handled", batch);
  press(OPEN);
  draw("handled", batch);
  expect([...host.querySelectorAll("[data-report-body]")].map((body) => body.textContent)).toEqual(["The model did not answer.打开任务"]);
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
