// @vitest-environment jsdom
// A sessions push re-renders only the todo rows whose agents it changed: the rows are memoized on a view of plain
// values, and the lists, groups and callbacks they get stay the same objects while nothing they show moved.
// todoSteps is asked once per row render, so counting it counts the rows. The data is made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Todo } from "../lib/todos";
import type { Session } from "../lib/types";
import { todoView } from "../test-support/todo-view";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

const api = vi.hoisted(() => vi.fn(async (_path: string): Promise<unknown> => ({})));
vi.mock("../lib/api", async (orig) => ({
  ...(await orig<typeof import("../lib/api")>()),
  api,
}));

const renders = vi.hoisted(() => new Map<string, number>());
vi.mock("../lib/todo-steps", async (orig) => {
  const real = await orig<typeof import("../lib/todo-steps")>();
  return {
    ...real,
    todoSteps: (todo: Todo) => {
      renders.set(todo.id, (renders.get(todo.id) ?? 0) + 1);
      return real.todoSteps(todo);
    },
  };
});

const { getState, refreshTodos } = await import("../lib/store");
const { TaskDetails, unfoldDetails } = await import("../test-support/task-details");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const now = new Date().toISOString();
const todo = (id: string, title: string, sid: string): Todo =>
  ({ id, title, created_at: now, updated_at: now, agents: [{ machine_id: "m1", session_id: sid }], view: todoView("agent_running") }) as Todo;
const session = (sid: string, o: Partial<Session> = {}) =>
  ({ machine_id: "m1", session_id: sid, title: sid, cwd: "/work/app", status: "running", state: "working", updated_at: now, ...o }) as Session;

const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);
const before = { ...getState() };

let host: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  api.mockReset();
  api.mockResolvedValue({});
  seed({
    todos: [todo("ta", "整理发布清单", "s1"), todo("tb", "修登录页", "s2")],
    todosLoaded: true,
    sessions: { m1: [session("s1", { last_text: "在读代码" }), session("s2", { last_text: "在跑测试" })] },
    interactions: [],
    answered: {},
  });
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  // ta stays selected: without a selection the first row is, and a reorder would move it (a real change)
  await act(async () => root.render(<TaskDetails selectedId="ta" />));
  renders.clear();
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  seed(before);
});

describe("todo rows on a push", () => {

  it("refreshes evidence and reporter from a to-do update without waiting for a review", async () => {
    const list = getState().todos.map((td) => ({ ...td, supervision: {
      supervisor: "main", done_when: ["Tests pass", "PR opened"],
      criteria: [{ criterion: "Tests pass", state: "pending" as const }, { criterion: "PR opened", state: "pending" as const }],
    } }));
    api.mockImplementation(async (path) => path === "/todos" ? { todos: list } : {});
    await act(async () => { await refreshTodos(); });
    const updated = list.map((td) => td.id !== "tb" ? td : { ...td, supervision: { ...td.supervision, criteria: [
      { criterion: "Tests pass", state: "met" as const, evidence: "go test: PASS", at: now, by: "agent:m1/s2" },
      { criterion: "PR opened", state: "pending" as const },
    ] } });
    api.mockImplementation(async (path) => path === "/todos" ? { todos: updated } : {});
    await act(async () => { await refreshTodos(); });
    await act(async () => root.render(<TaskDetails selectedId="tb" />));
    await unfoldDetails();
    const detail = host.querySelector('[data-testid="review-checklist"]')!;
    expect(detail.textContent).toContain("自报");
    await act(async () => detail.querySelector<HTMLButtonElement>("[data-criterion-toggle]")!.click());
    expect(detail.textContent).toContain("go test: PASS");
    expect(detail.querySelector("time")?.dateTime).toBe(now);
  });
});
