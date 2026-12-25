// @vitest-environment jsdom
// What an Agent's page says while nothing of it can go on: its computer is offline, its supervisor has the work, or the
// hub is out of reach, or a terminal of it waits for the owner to type. One quiet line each, and nothing that spins, counts or offers to stop what is not known to run.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Interaction, Item, Session } from "../../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));

const { ChatView } = await import("./ChatView");
const { getState, reset, upsertSession } = await import("../../lib/store");
const { beginMessageSend, resetMessageFeedback } = await import("../../lib/message-send");
const { resetInteractiveTerminals } = await import("../../lib/interactive-terminals");
const { RailContext } = await import("../cockpit/rail-context");
const { t } = await import("../../i18n");
const { loadPages } = await import("../../lib/lazy-page");
await loadPages();
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const worker = (): Session => ({ machine_id: "m2", session_id: "w", title: "Collector", cwd: "/code", agent: "claude", status: "working", state: "working", state_since: at(60), updated_at: at(5),
  capabilities: { send: true, interrupt: true }, todo: { id: "task", title: "Unify retries" } }) as Session;
const computer = (online: boolean) => [{ id: "m2", name: "电脑 02", online }];
const task = (state?: string) => ({ id: "task", title: "Unify retries", created_at: at(900), updated_at: at(5), view: { phase: "working", section: "working", reason: "agent_running", rank: 0 },
  agents: [{ machine_id: "m2", session_id: "w", linked_at: at(900) }], supervision: { supervisor: "m1/lead", round: 1, state, ...(state ? { run_started_at: at(20), pending_since: at(30) } : {}) } });

let host: HTMLDivElement;
let root: Root;
const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); }); };
const show = async (state: Record<string, unknown>) => {
  Object.assign(getState(), { loaded: true, todosLoaded: true, conn: "online", assistant: { machine_id: "m1", main: "main", conversations: [] }, interactions: [], todos: [], machines: computer(true), ...state });
  upsertSession(worker());
  await act(async () => root.render(<ChatView mid="m2" sid="w" />));
  await flush();
};
const live = () => [...host.querySelectorAll<HTMLElement>("[data-work-state=live]")];
const placeholder = () => host.querySelector("[data-composer-input]")?.getAttribute("placeholder");
const stop = () => host.querySelector("[data-testid=composer-stop]");
const supervised = () => host.querySelector<HTMLElement>("[data-worker-supervision]");

beforeEach(() => {
  localStorage.clear();
  history.replaceState(null, "", "/s/m2/w");
  transcript.items = [
    { id: "u", seq: 1, role: "user", kind: "text", text: "Unify the retries", ts: at(60) },
    { id: "a", seq: 2, role: "assistant", kind: "text", text: "Handed in.", ts: at(30) },
  ];
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  resetMessageFeedback();
  reset();
  vi.unstubAllGlobals();
});

it("says that its computer is offline where one would act, and shows no work going on", async () => {
  await show({ machines: computer(false), todos: [task("pending_review")] });
  expect(placeholder()).toBe("等待连上 电脑 02…");
  expect([live().length, stop(), supervised()]).toEqual([0, null, null]);
  // back again it is as it was
  await act(async () => { Object.assign(getState(), { machines: computer(true) }); upsertSession({ ...worker(), updated_at: at(1) }); });
  await flush();
  expect(placeholder()).not.toContain("连上");
  expect(live().length).toBeGreaterThan(0);
  expect(stop()).not.toBeNull();
});

it("says in one line that its supervisor has the work, which opens the supervisor, and not also that something is in progress", async () => {
  await show({ todos: [task("pending_review")] });
  expect(live()).toHaveLength(1);
  expect(supervised()?.textContent).toBe("督办 Agent 正在核对第 2 轮 · 不用你处理");
  expect(supervised()?.querySelector("[data-work-elapsed]")).toBeNull();
  await act(async () => supervised()!.querySelector("button")!.click());
  expect(location.pathname).toBe("/s/m1/lead");
});

it("shows its own progress while nobody else has the work", async () => {
  await show({ todos: [task()] });
  expect(live()).toHaveLength(1);
  expect(host.querySelector("[data-work-pending]")?.textContent).toContain(t("lib-work-groups.in_progress"));
});

it("says that a message goes by itself once connected, with nothing turning or counting beside it", async () => {
  transcript.items = [];
  await show({ conn: "offline" });
  await act(async () => { beginMessageSend("m2", "w", "waits", "Hold the release"); });
  const line = host.querySelector<HTMLElement>("[data-message-feedback]")!;
  expect(line.textContent).toBe("连上后自动发送");
  expect(line.querySelector("[data-spinner], [data-work-elapsed]")).toBeNull();
});

it("says that a terminal of its Agent waits for the owner, with the way in where one reads, and not that it is at work", async () => {
  const waiting = { id: "term", machine_id: "m2", machine_name: "电脑 02", session_id: "w", title: "Sign in", hint: "等一次性验证码", waiting: true, started_at: at(20), terminal_url: "/t" };
  const openTerminal = vi.fn();
  let terminals: unknown[] = [waiting];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(String(url).includes("/interactive-terminals") ? { terminals } : {})));
  resetInteractiveTerminals();
  Object.assign(getState(), { loaded: true, todosLoaded: true, conn: "online", assistant: { machine_id: "m1", main: "main", conversations: [] }, interactions: [], todos: [], machines: computer(true) });
  upsertSession(worker());
  await act(async () => root.render(<RailContext.Provider value={{ shown: true, stands: false, floating: false, toggle: () => {}, show: () => {}, openTerminal }}><ChatView mid="m2" sid="w" /></RailContext.Provider>));
  await flush();
  const line = () => host.querySelector<HTMLElement>("[data-terminal-waits]");
  expect(line()?.textContent).toBe("等一次性验证码打开终端输入");
  expect(live()).toHaveLength(0);
  expect(placeholder()).toBe(t("chat-chatview.terminal_waits_placeholder"));
  act(() => line()!.querySelector("button")!.click());
  expect(openTerminal).toHaveBeenCalledWith(expect.objectContaining({ id: "term" }));
  // its card takes the code itself: one request, in one place
  const card = { id: "scr", machine_id: "m2", session_id: "w", kind: "screen", created_at: at(20), interactive_terminal_id: "term", secret: true } as Interaction;
  await act(async () => { Object.assign(getState(), { interactions: [card] }); upsertSession({ ...worker(), state: "needs_you", status: "blocked" }); });
  await flush();
  expect(host.querySelector("[data-interactive-terminal-input]")).not.toBeNull();
  expect(line()).toBeNull();
  await act(async () => { Object.assign(getState(), { interactions: [] }); upsertSession(worker()); });
  // the code is in: it is at work again
  terminals = [];
  await act(async () => { resetInteractiveTerminals(); root.render(<ChatView key="again" mid="m2" sid="w" />); });
  await flush();
  expect(line()).toBeNull();
  expect(live()).toHaveLength(1);
});
