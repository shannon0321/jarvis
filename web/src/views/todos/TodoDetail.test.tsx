// @vitest-environment jsdom
// The order of a task's page and what it shows of its proof. The hub is faked and the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { resetPathPresence } from "../../lib/path-presence";
import { reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import { todoView } from "../../test-support/todo-view";
import { TodoDetail } from "./TodoDetail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const task = (id: string, state: "" | "pending_review" = "", patch: Partial<Todo> = {}): Todo => ({
  id, title: "Home cards", created_at: at, updated_at: at, view: todoView("agent_running"),
  agents: [{ machine_id: "mac", session_id: "w", cwd: "/w/app", linked_at: at }],
  supervision: { supervisor: "conv_main", state, done_when: ["It ships"], criteria: [{ criterion: "It ships", state: "met", by: "agent:mac/w", evidence: "截图 /w/app/home.png" }] },
  ...patch,
});

let host: HTMLDivElement, root: Root, gone: boolean;

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
  gone = false;
  vi.stubGlobal("fetch", async (url: string) => {
    const u = new URL(url, location.href);
    if (u.pathname.endsWith("/stat")) return Response.json({ stats: u.searchParams.get("paths")!.split("\n").map((path) => ({ path, kind: gone ? "missing" : "file", size: 9 })) });
    if (u.pathname.endsWith("/repositories")) return Response.json({ schema_version: 1, manager: "assistant", todo_id: u.pathname.split("/").at(-2), revision: 1, repositories: [] });
    return Response.json({});
  });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  reset();
  resetPathPresence();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const draw = async (todo: Todo, answered = false) => {
  await act(async () => root.render(<TodoDetail todo={todo} answered={answered} owner="" lookup={() => undefined} open={!todo.done_at} onOpenTodo={() => {}} todos={[todo]} named={() => ""} />));
  for (let i = 0; i < 3; i++) await act(async () => { await vi.advanceTimersByTimeAsync(60); await vi.dynamicImportSettled(); });
};
const delivery = () => host.querySelector<HTMLElement>("[data-testid=todo-section-repositories]");
const criteria = () => host.querySelector<HTMLElement>("[data-testid=todo-section-criteria]")!;
const pictures = () => [...host.querySelectorAll("[data-turn-images] button")].map((tile) => tile.getAttribute("aria-label"));
/** The delivery section stands above what the task must meet. */
const first = () => Boolean(delivery()!.compareDocumentPosition(criteria()) & Node.DOCUMENT_POSITION_FOLLOWING);
/** What hides a section with nothing but its name (TodoDetail.tsx). */
const bare = () => delivery()!.matches(":not(:has(> :nth-child(2), h3 + *))");

it("says in red that a task stands still only once asking its supervisor changed nothing", async () => {
  for (const [escalated, red] of [[false, false], [true, true]] as const) {
    await draw(task("s", "", { stalled: { reason: "no_worker", since: at, escalated }, view: todoView("rest") }));
    const line = host.querySelector("[data-testid=todo-detail-stalled]")!;
    expect([line.textContent, line.firstElementChild!.className.includes("text-red")]).toEqual(["异常搁置 · 没有 Agent 在做", red]);
  }
});

describe("a task's proof on its page", () => {
  it("stands first while the task waits for the owner, however it waits", async () => {
    for (const [todo, answered] of [[task("a", "pending_review"), false], [task("b", "", { view: todoView("owner_decides") }), false], [task("c"), true]] as const) {
      await draw(todo, answered);
      expect([pictures(), first(), bare()]).toEqual([["home.png"], true, false]);
      expect(delivery()!.parentElement!.className).toContain("hidden");
    }
  });

  it("waits to be asked: a task still at work keeps what it must meet first and shows none", async () => {
    await draw(task("d"));
    expect([delivery(), pictures(), criteria().isConnected]).toEqual([null, [], true]);
  });

  it("shows it of finished work as before", async () => {
    await draw(task("e", "", { done_at: at, view: todoView("completed") }));
    expect([pictures(), first()]).toEqual([["home.png"], true]);
  });

  it("leaves no section behind where the named files are gone", async () => {
    gone = true;
    await draw(task("f", "pending_review"));
    expect([pictures(), bare(), host.querySelector("[data-proof]")]).toEqual([[], true, null]);
  });
});
