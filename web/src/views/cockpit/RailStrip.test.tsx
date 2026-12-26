// @vitest-environment jsdom
// The one line the folded column is, under Main's header: the task at hand, never again the one whose question stands open in the
// tray over the message box (DecisionDock.tsx). The store is real, the hub faked, the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { foldTray, setOpenNeed } from "../../lib/cockpit";
import { getState, reset } from "../../lib/store";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { RailContext, type AgentRef } from "./rail-context";
import { RailFold } from "./RailStrip";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = new Date().toISOString(), ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const link = (id: string): TodoAgent => ({ machine_id: "mac", session_id: id, linked_at: at }) as TodoAgent;
const session = (id: string, state: string): Session => ({ machine_id: "mac", session_id: id, title: `Title of ${id}`, cwd: "/w", status: state, state, updated_at: at }) as Session;
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: `Task ${id}`, origin: "main", created_at: at, updated_at: at, agents: [link(id)], view: todoView("agent_running"), ...patch }) as Todo;
/** A question of the Agent on task `id`, asked `minutes` ago: the older one is the first in the tray. */
const question = (id: string, minutes: number) => ({ id: `q-${id}`, kind: "question", machine_id: "mac", session_id: id, created_at: ago(minutes), questions: [{ question: `Question ${id}?` }] }) as Interaction;

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const draw = async (todos: Todo[], asked: Interaction[], agent?: AgentRef) => {
  const sessions = todos.flatMap((todo) => todo.agents ?? []).map((a) => session(a.session_id, asked.some((ix) => ix.session_id === a.session_id) ? "needs_you" : "working"));
  Object.assign(getState(), { assistant: { machine_id: "mac", main: "main", conversations: [] }, todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }], sessions: { mac: sessions }, interactions: asked });
  await act(async () => root.render(<MissionProvider><RailContext.Provider value={{ shown: true, stands: false, floating: false, agent, toggle: () => {}, show: () => {}, openTerminal: () => {} }}><RailFold /></RailContext.Provider></MissionProvider>));
  await settle();
};
/** The line's words, or null without the line. */
const line = () => host.querySelector("[data-rail-strip]")?.textContent ?? null;
const needs = (id: string) => `Task ${id}${t("lib-state-labels.needs_you")}`;
const tray = async (change: () => void) => { await act(async () => change()); };

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  act(() => { foldTray(false); setOpenNeed(undefined); });
  reset();
  vi.unstubAllGlobals();
});

describe("the line under Main's header", () => {
  it("is not there for the one task whose question stands open over the box, and is once that is folded", async () => {
    await draw([task("a")], [question("a", 1)]);
    expect(line()).toBeNull();
    await tray(() => foldTray(true));
    expect(line()).toBe(needs("a"));
    await tray(() => foldTray(false));
    expect(line()).toBeNull();
  });

  it("says another task that is at work instead", async () => {
    await draw([task("a"), task("b")], [question("a", 1)]);
    expect(line()).toContain("Task b");
    expect(line()).not.toContain("Task a");
  });

  it("follows the question the tray shows: the other that waits is said", async () => {
    await draw([task("a"), task("c")], [question("a", 9), question("c", 1)]);
    expect(line()).toBe(needs("c"));
    await tray(() => setOpenNeed("interaction:q-c@now"));
    expect(line()).toBe(needs("a"));
  });

  it("leaves out a goal that waits for nothing but the open question, and keeps one that waits for more", async () => {
    const goal = task("p", { agents: [] }), part = (id: string) => task(id, { part_of: "p" });
    await draw([goal, part("s1"), part("s2")], [question("s1", 9)]);
    expect(line()).toBeNull();
    await draw([goal, part("s1"), part("s2"), task("b")], [question("s1", 9)]);
    expect(line()).toContain("Task b");
    await draw([goal, part("s1"), part("s3")], [question("s1", 9), question("s3", 1)]);
    expect(line()).toBe(needs("p"));
  });

  it("says how many parts of a goal failed, never that it is at work", async () => {
    const goal = task("p", { agents: [] });
    const broke = task("a-broke", { part_of: "p", start_error: "Branch conflict", view: todoView("failed_start", { section: "working", next_actor: "system" }) });
    await draw([goal, broke, task("b-live", { part_of: "p" })], []);
    expect(line()).toBe(`Task p${t("cockpit.parts_failed", { count: 1 })}`);
  });

  it("is as it was beside an Agent's page, which has no tray", async () => {
    await draw([task("a")], [question("a", 1)], { mid: "mac", sid: "main" });
    expect(line()).toBe(needs("a"));
  });
});
