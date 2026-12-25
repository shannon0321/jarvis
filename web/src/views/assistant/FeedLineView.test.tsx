// @vitest-environment jsdom
// The main chat re-renders on every streamed item and session push; a hub line whose item is the same object does not
// re-render with it, and still follows the plan and the todo it shows through its own selectors.
import { ProjectedFeed } from "./projected-feed.test.support";
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { FeedItem, TaskPlan } from "../../lib/feed";
import { loadPages } from "../../lib/lazy-page";
import type { Todo } from "../../lib/todos";

const hub = vi.hoisted(() => ({ listeners: new Map<string, ((m: Record<string, unknown>) => void)[]>() }));
vi.mock("../../lib/store", async (orig) => ({
  ...(await orig<typeof import("../../lib/store")>()),
  onHubEvent: (type: string, l: (m: Record<string, unknown>) => void) => {
    hub.listeners.set(type, [...(hub.listeners.get(type) ?? []), l]);
    return () => {};
  },
}));
const todos = vi.hoisted(() => ({ list: [] as unknown[], machines: [] as unknown[], posts: [] as string[] }));
vi.mock("../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../lib/api")>()),
  api: async (path: string, init?: { method?: string }) => {
    if (init?.method === "POST") {
      todos.posts.push(path);
      const m = /^\/task-plans\/([^/]+)\/dismiss$/.exec(path);
      if (m) return { plan: { id: m[1], conversation: "c1", state: "dismissed", tasks: [{ title: "x", prompt: "", machine: "box", cwd: "/w" }] } };
    }
    return path === "/todos" ? { todos: todos.list } : path === "/machines" ? { machines: todos.machines } : {};
  },
}));
// A brief card stands in for a line's subtree: each FeedLineView render of a brief item renders it once.
const briefRenders = vi.hoisted(() => ({ n: 0 }));
vi.mock("./Brief", () => ({
  BriefCard: ({ item }: { item: { id: string } }) => {
    briefRenders.n++;
    return <div data-testid="brief">{item.id}</div>;
  },
}));

import { refreshTodos } from "../../lib/store";
import { FeedLineView } from "./Tasks";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeAll(() => loadPages(), 60_000);

let host: HTMLDivElement;
let root: Root;
let bump: () => void = () => {};

/** The chat: re-renders on bump() and draws the same items each time. */
function Chat({ items }: { items: FeedItem[] }) {
  const [n, setN] = useState(0);
  bump = () => setN((x) => x + 1);
  return (
    <div data-n={n}>
      {items.map((it) => (
        <ProjectedFeed key={it.id} item={it} />
      ))}
    </div>
  );
}

const now = new Date().toISOString();
const item = (patch: Partial<FeedItem>): FeedItem => ({ id: "f1", conversation: "c1", at: now, kind: "brief", ref: "b1", ...patch });
const plan = (title: string, state: TaskPlan["state"] = "started"): TaskPlan => ({
  id: "p1", conversation: "c1", state, tasks: [{ title, prompt: "", machine: "box", cwd: "/w/app" }],
});
const todo = (title: string): Todo => ({ id: "t1", title, created_at: now, updated_at: now });
const emit = (type: string, m: Record<string, unknown>) => act(() => hub.listeners.get(type)?.forEach((l) => l(m)));

beforeEach(() => {
  briefRenders.n = 0;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("FeedLineView in the main chat", () => {
  it("does not re-render when the chat does and its item is the same", () => {
    const items = [item({})];
    act(() => root.render(<Chat items={items} />));
    expect(briefRenders.n).toBe(1);
    for (let i = 0; i < 5; i++) act(() => bump());
    expect(briefRenders.n).toBe(1);
    // an item whose body changed is a new object (mergeInto): that line draws again
    act(() => root.render(<Chat items={[{ ...items[0], body: { title: "Updated" } }]} />));
    expect(briefRenders.n).toBe(2);
  });

  it("renders started plans as read-only handoff cards without approval actions", () => {
    emit("task_plan", { plan: plan("补测试", "started") });
    act(() => root.render(<Chat items={[item({ id: "f2", kind: "plan", ref: "p1" })]} />));
    expect(host.textContent).toContain("补测试");
    expect(host.querySelector("[data-plan-actions]")).toBeNull();
    act(() => bump());
    expect(host.textContent).toContain("补测试");
    expect(host.querySelector("[data-plan-actions]")).toBeNull();
  });

  it("draws a plan from the item's own body when the store has none without approval actions", () => {
    const body = { plan: { ...plan("整理周报"), id: "p9" } };
    act(() => root.render(<Chat items={[item({ id: "f4", kind: "plan", ref: "p9", body })]} />));
    expect(host.textContent).toContain("整理周报");
    expect(host.querySelector("[data-plan-actions]")).toBeNull();
  });

  it("ignores a body plan that is not the item's own", () => {
    const body = { plan: { ...plan("别的计划"), id: "other" } };
    act(() => root.render(<Chat items={[item({ id: "f5", kind: "plan", ref: "p8", body })]} />));
    expect(host.textContent).toBe("");
  });

  it("draws a dismissed plan as its one-line outcome, without actions", () => {
    emit("task_plan", { plan: { ...plan("不做了", "dismissed"), id: "p7" } });
    act(() => root.render(<Chat items={[item({ id: "f6", kind: "plan", ref: "p7" })]} />));
    expect(host.querySelector("[data-plan-actions]")).toBeNull();
    expect(host.textContent).not.toBe("");
  });

  it("follows the todo its hand-off card shows", async () => {
    todos.list = [todo("修登录")];
    await act(() => refreshTodos());
    act(() => root.render(<Chat items={[item({ id: "f3", kind: "task", ref: "t1" })]} />));
    expect(host.textContent).toContain("修登录");
    act(() => bump());
    todos.list = [todo("修登录和注册")];
    await act(() => refreshTodos());
    expect(host.textContent).toContain("修登录和注册");
  });
});

describe("FeedLineView notice", () => {
  const draw = (kind: string, text: string) => act(() =>
    root.render(<FeedLineView item={{ id: "f1", conversation: "c1", at: now, kind, body: { text } } as FeedItem} />),
  );

  it("clears a centered notice when its text becomes blank", () => {
    draw("notice", "电脑和模型接好了，定时任务恢复运行，这次是「早报」");
    const line = host.querySelector('[data-testid="feed-notice"]');
    expect(line?.textContent).toBe("电脑和模型接好了，定时任务恢复运行，这次是「早报」");
    expect(line?.className).toContain("text-center");

    draw("notice", " ");
    expect(host.innerHTML).toBe("");
  });
  it("still skips a kind it does not know", () => {
    draw("something_newer", "not for this client");
    expect(host.innerHTML).toBe("");
  });
  it("draws nothing for legacy persisted external scheduled-task run notices", () => {
    draw("notice", "定时任务「消息检查」（工作电脑 · 消息助手）：**New Lead**");
    expect(host.innerHTML).toBe("");
  });
});
