// @vitest-environment jsdom
// One file that does not load (the hub restarting, a tab older than its files) costs its own part of the page: the rest
// stays, with what was typed in it, and the part says so with a way to try again. The chats are stand-ins; the hub is faked.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia = ((query: string) => ({ matches: query.startsWith("(min-width"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const down = vi.hoisted(() => {
  const files = new Set<string>();
  const down = { files, broken: false, load: (file: string) => { if (files.has(file)) throw new TypeError(down.broken ? "cannot read it" : `Failed to fetch dynamically imported module: /assets/${file}.js`); } };
  return down;
});
vi.mock("./views/PersonaAssistant", () => ({ PersonaAssistant: () => <><textarea data-main-chat /><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} /></> }));
vi.mock("./views/chat/ChatView", async (load) => ({ ...(await load<typeof import("./views/chat/ChatView")>()), ChatView: ({ sid }: { sid: string }) => <textarea data-transcript={sid} /> }));
vi.mock("./views/cockpit/TaskBrief", async (load) => {
  const real = await load<typeof import("./views/cockpit/TaskBrief")>();
  return { ...real, TaskPage: (props: Parameters<typeof real.TaskPage>[0]) => { down.load("TaskBrief"); return <real.TaskPage {...props} />; } };
});
vi.mock("./views/assistant/TaskDecision", () => ({ DecisionCard: ({ decision }: { decision: { card: { title: string } } }) => { down.load("TaskDecision"); return <p data-decision>{decision.card.title}</p>; } }));
vi.mock("./views/agents/AgentList", async (load) => {
  const { AgentList } = await load<typeof import("./views/agents/AgentList")>();
  return { AgentList: (props: Parameters<typeof AgentList>[0]) => { down.load("Sidebar"); return <AgentList {...props} />; } };
});
vi.mock("./views/SpaceMenu", () => ({ SpaceMenu: () => { down.load("SpaceMenu"); return <div role="menu" data-space-menu />; } }));
vi.mock("./views/cockpit/DecisionFocus", () => ({ DecisionFocus: () => { down.load("Shell"); return null; } }));
vi.mock("./lib/chunk-recovery", async (load) => ({ ...(await load<typeof import("./lib/chunk-recovery")>()), recoverWebShell: async () => {} }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { App } from "./App";
import { t } from "./i18n";
import { setToken } from "./lib/api";
import { setRail } from "./lib/cockpit";
import { resetCachedDecisions } from "./lib/decisions";
import { navigate } from "./lib/router";
import { refresh, reset } from "./lib/store";
import { dropToast, getToasts } from "./lib/toast";
import { SpaceMenu } from "./views/AgentMenus";
import { ChatDockCards } from "./views/chat/ChatDock";
// Resolve the mock’s real dependencies before navigation. TaskPage still throws on render.
import "./views/cockpit/TaskBrief";
import { todoView } from "./test-support/todo-view";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const title = "Ship the release";
const answers: Record<string, unknown> = {
  "/api/v1/sessions": { sessions: [{ machine_id: "mac", session_id: "s1", title: "Release worker", cwd: "/code", status: "working", state: "working", updated_at: at }] },
  "/api/v1/machines": { machines: [{ id: "mac", name: "MacBook", online: true }] },
  "/api/v1/todos": { todos: [{ id: "t1", title, created_at: at, updated_at: at, origin: "main", agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }], view: todoView("agent_running") }] },
  "/api/v1/assistant": { machine_id: "mac", main: "main", conversations: [] },
  "/api/v1/decisions": { decisions: [{ id: "d1", state: "pending", state_hash: "h", source: "persona.internal", dedupe_key: "main/d1", resume_policy: "wake_main", created_at: at, updated_at: at,
    card: { title: "Ship today?", summary: "", actions: [{ id: "o1", label: "Today", on_pick: "answer" }] } }] },
};
let host: HTMLDivElement;
let root: Root;
const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
};
const open = async (path: string) => {
  history.replaceState(null, "", path);
  await act(() => refresh());
  act(() => root.render(<App />));
  await settle();
};
const go = async (to: Parameters<typeof navigate>[0]) => { act(() => navigate(to)); await settle(); };
const rail = () => host.querySelector<HTMLElement>("[data-rail=standing]")!;
const sidebar = () => host.querySelector<HTMLElement>("[data-sidebar-column]")!;
const failed = (el: Element) => el.querySelector("[role=alert]")?.textContent ?? "";
const button = (el: Element, label: string) => [...el.querySelectorAll("button")].find((b) => b.textContent?.includes(label))!;

beforeEach(() => {
  localStorage.clear();
  down.files.clear();
  down.broken = false;
  setRail("open");
  setToken("tok");
  // what React says of an error a boundary took
  vi.spyOn(console, "error").mockImplementation(() => {});
  vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(Response.json(answers[new URL(url, "http://x").pathname] ?? {}))));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  resetCachedDecisions();
  reset();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("a task that does not load leaves the sidebar and the half-written message, and every task is there from Main", async () => {
  down.files.add("TaskBrief");
  await open("/s/mac/s1");
  // Option A lands directly on AgentInspector; Back turns the rail to its owning task (TaskBrief), which fails inside its own boundary
  await act(async () => rail().querySelector<HTMLButtonElement>("[data-page-back]")!.click());
  await settle();
  expect(failed(rail())).toContain(t("pageboundary.chunk_title"));
  expect(button(rail(), t("pageboundary.reload"))).toBeDefined();
  expect(failed(sidebar())).toBe("");
  expect(host.querySelector("[data-transcript=s1]")).not.toBeNull();
  await go({ name: "persona" });
  expect(failed(rail())).toBe("");
  expect(rail().textContent).toContain(title);
});

// Chromium keeps the failure of an import as long as the page lives: a second try would fail without asking the hub
it("a decision whose file does not load offers a reload in its own card, one that fails to draw another try", async () => {
  down.files.add("TaskDecision");
  await open("/");
  const card = () => host.querySelector<HTMLElement>("[data-decision-dock] [data-testid=todo-part-failed]");
  expect([...card()!.querySelectorAll("button")].map((b) => b.textContent)).toEqual([t("pageboundary.reload")]);
  act(() => root.render(null));
  down.broken = true;
  await open("/");
  expect(card()?.textContent).toContain(t("todos.part_failed"));
  expect(rail().textContent).toContain(title);
  down.files.clear();
  await act(async () => button(card()!, t("todos.retry")).click());
  await settle();
  expect(card()).toBeNull();
  expect(host.querySelector("[data-decision-dock] [data-decision]")?.textContent).toBe("Ship today?");
});

it("a sidebar that fails leaves the conversation and the tasks", async () => {
  down.files.add("Sidebar");
  await open("/");
  expect(failed(sidebar())).toContain(t("pageboundary.chunk_title"));
  expect(host.querySelector("[data-main-chat]")).not.toBeNull();
  expect(rail().textContent).toContain(title);
});

it("whatever else of the page fails, it says so with a reload, never an empty page", async () => {
  down.files.add("Shell");
  await open("/");
  expect(failed(host)).toContain(t("pageboundary.chunk_title"));
  expect(button(host, t("pageboundary.reload"))).toBeDefined();
});

it("a folder's menu that does not load closes and says so with a reload", async () => {
  down.files.add("SpaceMenu");
  const onClose = vi.fn();
  const props = { onClose } as unknown as Parameters<typeof SpaceMenu>[0];
  act(() => root.render(<SpaceMenu key={1} {...props} />));
  await settle();
  expect(onClose).toHaveBeenCalledOnce();
  expect(host.innerHTML).toBe("");
  expect(getToasts().at(-1)).toMatchObject({ text: t("todos.part_failed"), action: { label: t("pageboundary.reload") } });
  getToasts().forEach((shown) => dropToast(shown.id));
});
