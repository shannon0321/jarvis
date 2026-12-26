// @vitest-environment jsdom
// Pressing through the #2975 parity pieces: a routine row's right-click menu and the footer that names it, "All" on the
// task dock and the "Today" card opening the task board, the plan card's "Edit" dialog starting with its edits, and the
// todos page's "To-dos" back on a narrow screen popping the entry a row click pushed. The hub is faked; the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { loadPages } from "../lib/lazy-page";
import type { Task } from "../lib/routines";
import type { Todo } from "../lib/todos";

const media = vi.hoisted(() => ({ noHover: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    // read each time: lib/viewport caches one list per query
    get matches() {
      return query === "(hover: none)" ? media.noHover : false;
    },
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

const { credentialOwner, getToken } = await import("../lib/api");
const api = vi.fn(async (_path: string, _init?: unknown): Promise<unknown> => ({}));
vi.mock("../lib/api", async (orig) => ({
  ...(await orig<typeof import("../lib/api")>()),
  api: (...args: Parameters<typeof import("../lib/api").api>) => api(...args),
}));

const { getState } = await import("../lib/store");
const { Routines } = await import("./assistant/Routines");
const { TaskDetails } = await import("../test-support/task-details");
beforeAll(() => loadPages(), 60_000);

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};
const render = async (el: React.ReactNode) => {
  await act(async () => root.render(el));
  await flush();
};
const byText = (label: string, sel = "button, [role=menuitem]") =>
  [...document.querySelectorAll<HTMLElement>(sel)].find((b) => b.textContent?.trim() === label);
const click = async (el: Element | undefined | null) => {
  expect(el, "element").toBeTruthy();
  await act(async () => (el as HTMLElement).click());
  await flush();
};

const iso = (agoMs: number) => new Date(Date.now() - agoMs).toISOString();
const todo = (o: Partial<Todo> = {}): Todo => ({ id: "t1", title: "整理发布清单", created_at: iso(7_200_000), updated_at: iso(3_600_000), ...o });
const routine = (o: Partial<Task> = {}): Task => ({ id: "r1", title: "回头看看 CI", prompt: "看 CI", repeat: "once", at: iso(-3_600_000), enabled: true, ...o });

const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);
const before = { ...getState() };

beforeEach(() => {
  api.mockReset();
  api.mockImplementation(async () => ({}));
  media.noHover = false;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  seed(before);
  vi.restoreAllMocks();
});

describe("a routine row's menu", () => {
  const withTasks = (tasks: Task[]) =>
    api.mockImplementation(async (path: string) => (path === "/assistant/tasks" ? { tasks } : path === "/assistant/runs" ? { runs: [] } : { session_id: "run-1" }));
  const mutation = (path: string, body: { method: string; json?: unknown }) => {
    const call = api.mock.calls.find(([called]) => called === path);
    expect(call?.[0]).toBe(path);
    const init = call?.[1] as Record<string, unknown> | undefined;
    expect(init && Object.keys(init).sort()).toEqual([...Object.keys(body), "headers", "isAuthContextCurrent", "token", "tokenOwner"].sort());
    for (const [key, value] of Object.entries(body)) expect(init?.[key]).toEqual(value);
    expect(init).toMatchObject({ headers: undefined, token: getToken(), tokenOwner: credentialOwner() });
    expect((init?.isAuthContextCurrent as () => boolean)()).toBe(true);
  };

  it("right click offers 立即运行 / 编辑 / 删除, and 删除 asks once more", async () => {
    withTasks([routine()]);
    await render(<Routines />);
    const row = [...document.querySelectorAll<HTMLElement>("[role=button]")].find((r) => r.textContent?.includes("回头看看 CI"));
    expect(row).toBeTruthy();
    await act(async () => void row!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })));
    await flush();
    const labels = [...document.querySelectorAll("[role=menuitem]")].map((m) => m.textContent?.replace("⌫", "").trim());
    expect(labels).toEqual(["立即运行", "编辑", "删除"]);
    await click([...document.querySelectorAll("[role=menuitem]")].find((m) => m.textContent?.startsWith("删除")));
    expect(api.mock.calls.some(([, init]) => (init as { method?: string } | undefined)?.method === "DELETE")).toBe(false);
    const asking = [...document.querySelectorAll("[role=menuitem]")].find((m) => m.textContent?.startsWith("确认删除"));
    expect(asking).toBeTruthy();
    await click(asking);
    mutation("/assistant/tasks/r1", { method: "DELETE" });
  });

  it("立即运行 drops a one-off from the list as it runs", async () => {
    withTasks([routine()]);
    await render(<Routines />);
    const row = [...document.querySelectorAll<HTMLElement>("[role=button]")].find((r) => r.textContent?.includes("回头看看 CI"))!;
    await act(async () => void row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })));
    await flush();
    withTasks([]); // the hub has run it
    await click(byText("立即运行"));
    mutation("/assistant/tasks/r1/run", { method: "POST", json: {} });
    expect(document.body.textContent).not.toContain("回头看看 CI");
  });

  it("names the right click under 一次性跟进 only where there is one", async () => {
    withTasks([routine()]);
    await render(<Routines />);
    expect(document.body.textContent).toContain("右键可以立即运行或删除");
    await act(async () => root.unmount());
    media.noHover = true;
    root = createRoot(host);
    await render(<Routines />);
    expect(document.body.textContent).toContain("Persona 在对话里替自己安排的，到点自己醒来接着做。");
    expect(document.body.textContent).not.toContain("右键");
  });
});

describe("a todo's sections", () => {
  it("are named in the page's language", async () => {
    seed({ todos: [todo()], todosLoaded: true, sessions: {} });
    await render(<TaskDetails selectedId="t1" />);
    const heads = [...document.querySelectorAll("[data-todo-section] h3")].filter((h) => h.parentElement?.parentElement?.hasAttribute("data-todo-section")).map((h) => h.textContent);
    // nothing written yet: no empty notes, criteria, decisions, or quick actions
    expect(heads).toEqual(["交付"]);
    expect(document.querySelector("[data-testid=todo-section-actions]")).toBeNull();
    expect(document.body.textContent).not.toContain("AGENTS");
  });
});
