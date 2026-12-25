// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getState } from "../lib/store";
import { openAsk, type Todo, type TodoAsk } from "../lib/todos";
import { todoView } from "../test-support/todo-view";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

const api = vi.hoisted(() => vi.fn());
vi.mock("../lib/api", async (orig) => ({ ...(await orig<typeof import("../lib/api")>()), api }));
const navigate = vi.hoisted(() => vi.fn());
vi.mock("../lib/router", async (orig) => ({ ...(await orig<typeof import("../lib/router")>()), navigate }));
const toast = vi.hoisted(() => vi.fn());
vi.mock("../ui/atoms", async (orig) => ({ ...(await orig<typeof import("../ui/atoms")>()), toast }));

const { TaskDetails } = await import("../test-support/task-details");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ASKED = "2026-11-09T06:30:00.123456789Z";
const now = new Date().toISOString();
const decide: TodoAsk = { outcome: "decide", verdict: "🤔 需要你决定：两个方案各有取舍", recommend: "先发预发环境", asked_at: ASKED };
const todo = (o: Partial<Todo> = {}): Todo => ({ id: "todo_od_t1", title: "上线新登录页", created_at: now, updated_at: now, origin: "conv1", ask: decide, view: todoView("owner_decides"), ...o });

const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);
const before = { ...getState() };

let root: Root;
let host: HTMLDivElement;
const drawList = async (todos: Todo[], selectedId?: string) => {
  seed({ todos, todosLoaded: true, sessions: {}, interactions: [] });
  await act(async () => root.render(<TaskDetails selectedId={selectedId} />));
  await act(async () => vi.dynamicImportSettled());
};

describe("an ask, as the hub sends it", () => {
  it("is open only with a verdict and a round", () => {
    expect(openAsk(todo())).toEqual(decide);
    expect(openAsk(todo({ ask: undefined }))).toBeUndefined();
    expect(openAsk(todo({ ask: { verdict: "", asked_at: ASKED } }))).toBeUndefined();
    expect(openAsk(todo({ ask: { verdict: "✅ 已上线", asked_at: "" } }))).toBeUndefined();
  });

});

describe("a to-do on the To-dos page", () => {
  beforeEach(() => {
    api.mockReset();
    navigate.mockReset();
    toast.mockReset();
    api.mockImplementation(async (path: string) => (path === "/todos" ? { todos: [todo({ ask: undefined })] } : {}));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    seed(before);
  });

  it("shows a read-only decision until the ask is cleared", async () => {
    await drawList([todo()], "todo_od_t1");
    const panel = host.querySelector("[data-testid=todo-ask-panel]")!;
    expect(panel.textContent).toContain(todo().ask!.verdict);
    expect(panel.querySelector("button, a, textarea, input")).toBeNull();
    expect(api.mock.calls.some(([, init]) => init?.method && init.method !== "GET")).toBe(false);

    await drawList([todo({ ask: undefined })], "todo_od_t1");
    expect(host.querySelector("[data-testid=todo-ask-panel]")).toBeNull();
  });
});
