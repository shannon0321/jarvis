// A to-do's steps on its status line (#11858, lib/todo-steps.ts): the hub's count on the row's view, said in place of
// Not started when no Agent of its own is on it, with what is next once every step is closed, or after its Agent count;
// nothing without the view. The hub's own cases (spec/fixtures/todo-view) are drawn with their count as sent. The data
// is made up.
import { beforeAll, describe, expect, it } from "vitest";
import fixture from "../../../spec/fixtures/todo-view/todo_view.json";
import { initI18n, t } from "../i18n";
import type { TodoSummary } from "./todo-view-wire";
import { stepsWords, todoSteps } from "./todo-steps";
import { todoStatus, type Todo } from "./todos";
import type { Session } from "./types";

const at = "2026-11-10T08:00:00Z";
const view = (steps?: { done: number; total: number; closeout?: string }): TodoSummary => ({ phase: "todo", section: "todo", reason: "rest", rank: 0, ...(steps && { steps }) });
const goal = (patch: Partial<Todo> = {}): Todo => ({ id: "goal", title: "Plan the trip", created_at: at, updated_at: at, ...patch });

beforeAll(() => initI18n("en"));

describe("a to-do's steps on its status line (#11858)", () => {
  it("says nothing without the hub's count: no view, no steps, none counted, or closed", () => {
    expect(stepsWords(goal(), "not_started")).toBeUndefined();
    expect(stepsWords(goal({ view: view() }), "not_started")).toBeUndefined();
    expect(stepsWords(goal({ view: view({ done: 0, total: 0 }) }), "not_started")).toBeUndefined();
    expect(stepsWords(goal({ view: view({ done: 2, total: 2 }), done_at: at }), "done")).toBeUndefined();
    // a failed start keeps done_at: its line is the failure's, as before
    expect(todoSteps(goal({ view: view({ done: 1, total: 2 }), done_at: at, start_error: "offline" }))).toBeUndefined();
  });

  it("puts the steps in place of Not started, and nothing about handing it over, while some are open", () => {
    expect(stepsWords(goal({ view: view({ done: 3, total: 9 }) }), "not_started")).toEqual({ label: "Subtasks 3/9", tail: "" });
  });

  it("says every step is done, and whether the hub is closing the request or awaits its closeout, once all are closed", () => {
    expect(stepsWords(goal({ view: view({ done: 9, total: 9, closeout: "closing" }) }), "not_started")).toEqual({ label: "9/9 subtasks done", tail: "closing" });
    expect(stepsWords(goal({ view: view({ done: 9, total: 9, closeout: "awaiting" }) }), "not_started")).toEqual({ label: "9/9 subtasks done", tail: "awaiting closeout" });
    // nothing arranged, or a state a newer hub sends: no claim about what is next
    expect(stepsWords(goal({ view: view({ done: 9, total: 9 }) }), "not_started")).toEqual({ label: "9/9 subtasks done", tail: "" });
    expect(stepsWords(goal({ view: view({ done: 9, total: 9, closeout: "later" }) }), "not_started")).toEqual({ label: "9/9 subtasks done", tail: "" });
  });

  it("keeps the status of a to-do whose own result is finished or awaits review, as the hub's finish reads it", () => {
    const all = view({ done: 3, total: 3 });
    const pending = { state: "pending_review" } as unknown as Todo["supervision"];
    expect(stepsWords(goal({ view: all, supervision: pending }), "not_started")).toEqual({ after: "Subtasks 3/3", tail: "" });
    expect(stepsWords(goal({ view: all, delivery: { state: "live" } }), "not_started")).toEqual({ after: "Subtasks 3/3", tail: "" });
    expect(stepsWords(goal({ view: all, ask: { verdict: "done", outcome: "done", asked_at: at } }), "not_started")).toEqual({ after: "Subtasks 3/3", tail: "" });
    expect(stepsWords(goal({ view: all, ask: { verdict: "check it", asked_at: at } }), "not_started")).toEqual({ after: "Subtasks 3/3", tail: "" });
    // not finished: an ask to decide, a concern deployed, a pr delivery
    expect(stepsWords(goal({ view: all, ask: { verdict: "which", outcome: "decide", asked_at: at } }), "not_started")?.label).toBe("3/3 subtasks done");
    expect(stepsWords(goal({ view: all, kind: "concern", delivery: { state: "live" } }), "not_started")?.label).toBe("3/3 subtasks done");
    expect(stepsWords(goal({ view: all, delivery: { state: "pr" } }), "not_started")?.label).toBe("3/3 subtasks done");
  });

  it("keeps the status of a to-do its own Agent is on, the steps after its Agent count", () => {
    expect(stepsWords(goal({ view: view({ done: 1, total: 2 }) }), "working")).toEqual({ after: "Subtasks 1/2" });
    expect(stepsWords(goal({ view: view({ done: 2, total: 2 }) }), "follow_up")).toEqual({ after: "Subtasks 2/2" });
  });

  it.each([
    { lang: "zh-Hans", count: "子任务 3/9", done: "9/9 项子任务已完成", closing: "正在收尾", awaiting: "等待收尾" },
    { lang: "en", count: "Subtasks 3/9", done: "9/9 subtasks done", closing: "closing", awaiting: "awaiting closeout" },
  ] as const)("names subtasks in $lang", async ({ lang, count, done, closing, awaiting }) => {
    await initI18n(lang);
    expect(t("todos.steps_count", { done: 3, total: 9 })).toBe(count);
    expect(t("todos.steps_all_done", { done: 9, total: 9 })).toBe(done);
    expect(t("todos.steps_closing")).toBe(closing);
    expect(t("todos.steps_awaiting_closeout")).toBe(awaiting);
  });
});

interface Case {
  name: string;
  input: { todo: Todo; sessions?: Session[] };
  expected: { view?: TodoSummary };
}

describe("the hub's cases with steps (spec/fixtures/todo-view)", () => {
  const cases = (fixture as unknown as { cases: Case[] }).cases.filter((c) => c.expected.view?.steps);

  it("has some", () => expect(cases.length).toBeGreaterThan(0));

  it.each(cases.map((c) => [c.name, c] as const))("%s: draws the count the hub sends", (_name, c) => {
    const todo: Todo = { ...c.input.todo, view: c.expected.view };
    const { done, total } = c.expected.view!.steps!;
    const words = stepsWords(todo, todoStatus(todo));
    const said = words?.label ?? words?.after ?? "";
    expect(said).toContain(`${done}/${total}`);
  });
});
