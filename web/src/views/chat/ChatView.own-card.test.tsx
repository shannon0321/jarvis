// @vitest-environment jsdom
// The main conversation's questions stand on the mission rail beside it, each once, whoever asks: its own turn, or a
// worker folded under it. The chat's column draws none of them, so it neither jumps nor repeats one, and the composer
// stays there to go on. An Agent's own chat still has its Agent's card above its composer.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Interaction, Item, Session } from "../../lib/types";
import zh from "../../i18n/locales/zh-Hans/chat-interactions.json";
import en from "../../i18n/locales/en/chat-interactions.json";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});

const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../../lib/router", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), useRoute: () => ({ name: "persona" }) }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));

const { ChatView } = await import("./ChatView");
const { MissionProvider } = await import("../cockpit/mission-context");
const { MissionRail } = await import("../cockpit/MissionRail");
const { getState, reset, upsertSession } = await import("../../lib/store");
const { t } = await import("../../i18n");
const { loadPages } = await import("../../lib/lazy-page");
await loadPages();
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const bash = {
  id: "ix_bash", machine_id: "hub", session_id: "c1", session_title: "Persona", kind: "permission", tool_name: "Bash",
  tool_input: { command: "ssh vps 'cat /etc/example/config.json'", description: "Read the server config" },
  created_at: "2020-01-01T00:00:00Z",
} as Interaction;

const question = {
  id: "ix_question", machine_id: "hub", session_id: "c1", session_title: "Persona", kind: "question", tool_name: "AskUserQuestion",
  questions: [{ question: "Which mock change should ship?", header: "Mock choice", options: [{ label: "Use mock", description: "Local fixture only" }] }],
  created_at: "2020-01-01T00:01:00Z",
} as Interaction;

// A worker folded under the chat (#5120) asks too.
const workerQuestion = { ...question, id: "ix_worker_question", session_id: "w1", session_title: "Worker", folded_under: "c1", folded_as: "worker" } as Interaction;

const withWorker = () => upsertSession({ machine_id: "hub", session_id: "w1", title: "Worker", status: "working", state: "needs_you", agent: "claude", folded_under: "c1", folded_as: "worker" } as Session);

let host: HTMLDivElement;
let root: Root;
let fetcher: ReturnType<typeof vi.fn>;
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};
const card = (id = bash.id) => host.querySelector(`[data-card="${id}"]`);
/** The tray over Main's message box: every question that waits, once. */
const tray = () => host.querySelector("[data-column] [data-decision-dock]");
const asks = () => tray() ? tray()!.querySelectorAll("[data-seg]").length || 1 : 0;
const draw = async (sid = "c1") => {
  act(() => root.render(<MissionProvider><div data-column><ChatView mid="hub" sid={sid} /></div><MissionRail /></MissionProvider>));
  await flush();
};
const onRail = () => host.querySelectorAll("[data-mission-rail] [data-card]").length;
const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === label);
const resolves = () => fetcher.mock.calls.filter(([url]) => String(url).endsWith(`/interactions/${bash.id}/resolve`));
const revealed: string[] = [];
const originalScrollIntoView = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollIntoView");

beforeEach(() => {
  localStorage.clear();
  transcript.items = [];
  revealed.length = 0;
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, writable: true, value: function (this: HTMLElement) {
    const id = this.parentElement?.closest("[data-card]")?.getAttribute("data-card");
    if (id) revealed.push(id);
  } });
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => window.setTimeout(() => callback(0), 0));
  upsertSession({ machine_id: "hub", session_id: "c1", title: "Persona", status: "working", state: "needs_you", assistant: true, agent: "claude" } as Session);
  Object.assign(getState(), { loaded: true, todosLoaded: true, assistant: { machine_id: "hub", main: "c1", conversations: [] }, interactions: [bash], answered: {} });
  fetcher = vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
  vi.stubGlobal("fetch", fetcher);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  if (originalScrollIntoView) Object.defineProperty(HTMLElement.prototype, "scrollIntoView", originalScrollIntoView);
  else Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
  reset();
  vi.unstubAllGlobals();
});

// What a manager from before the owner got every approval at once sends for a quiet task's agent: the card marked as held,
// without a summary, and the agent's row still quiet.
describe("a supervised agent's approval, as an older manager sends it", () => {
  it("is drawn in the agent's own chat and in the tray of the main one", async () => {
    const { receiveInteraction } = await import("../../lib/store-interactions");
    upsertSession({ machine_id: "hub", session_id: "w9", title: "Supervised", status: "blocked", state: "needs_you", agent: "claude", quiet: true } as Session);
    Object.assign(getState(), { interactions: [], answered: {} });
    receiveInteraction({ ...bash, id: "w9-req-1", session_id: "w9", session_title: "Supervised", tool_input: { command: "make test" },
      created_at: new Date().toISOString(), supervisor_pending: true, delegating: true } as Interaction);
    await draw("w9");
    expect(host.querySelector('[data-column] [data-card="w9-req-1"]')?.textContent).toContain("make test");
    await draw();
    expect(onRail()).toBe(0);
    expect(asks()).toBe(1);
    expect(tray()!.textContent).toContain("make test");
  });
});

describe("the main conversation's questions (#4883)", () => {
  it("stand over its message box, answerable at once, and nowhere a second time", async () => {
    await draw();
    expect(onRail()).toBe(0);
    expect(asks()).toBe(1);
    expect(host.querySelectorAll("[data-card]")).toHaveLength(1);
    expect(tray()!.contains(card())).toBe(true);
    // that it waits is the tray's to say
    expect(card()?.textContent).not.toContain(t("chat-interactions.permission_kicker"));
    expect(card()?.textContent).toContain("ssh vps");
    expect(button(t("chat-interactions.allow"))).toBeDefined();
    expect(button(t("chat-interactions.deny"))).toBeDefined();
  });

  it("are counted once each, its own and its worker's, and the next opens as one is answered", async () => {
    withWorker();
    Object.assign(getState(), { interactions: [bash, workerQuestion], answered: {} });
    await draw();
    expect(asks()).toBe(2);
    expect(host.querySelectorAll("[data-card]")).toHaveLength(1);
    if (!card()) {
      act(() => [...tray()!.querySelectorAll<HTMLButtonElement>("[data-seg]")].find((seg) => !seg.getAttribute("aria-current"))!.click());
      await flush();
    }
    act(() => button(t("chat-interactions.allow"))!.click());
    await flush();
    expect(asks()).toBe(1);
    // the only one left: its choice sends it
    const choice = [...card(workerQuestion.id)!.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Use mock"));
    act(() => choice!.click());
    await flush();
    expect(getState().interactions).toEqual([]);
    expect(tray()).toBeNull();
  });

  it("end once allowed, and the chat goes on", async () => {
    await draw();
    act(() => button(t("chat-interactions.allow"))!.click());
    await flush();
    expect(resolves().length).toBe(1);
    expect(JSON.parse(String((resolves()[0][1] as RequestInit).body))).toMatchObject({ allow: true });
    expect(getState().interactions.some((i) => i.id === bash.id)).toBe(false);
    expect(button(t("chat-interactions.allow"))).toBeUndefined();
    expect(host.querySelector("[data-column] textarea")).not.toBeNull();
  });

  it("say they wait for the user's approval, in every language", () => {
    expect(zh.permission_kicker).toBe("等你确认");
    expect(en.permission_kicker).toBe("Waiting for your approval");
  });
});

it("ends in the conversation and its box: work under way stands on the rail beside it, never above the composer", async () => {
  const now = new Date().toISOString();
  const names = ["Check the client version", "Prepare the switch", "Confirm the release"];
  transcript.items = [{ id: "u", seq: 1, role: "user", kind: "text", text: "Go on", ts: now }, { id: "a", seq: 2, role: "assistant", kind: "text", text: "Handed out.", ts: now }];
  for (const [i, title] of names.entries()) upsertSession({ machine_id: "hub", session_id: `t${i}`, title, cwd: "/w", status: "working", state: "working", updated_at: now } as Session);
  upsertSession({ machine_id: "hub", session_id: "c1", title: "Persona", status: "idle", state: "idle", assistant: true, agent: "claude" } as Session);
  Object.assign(getState(), { conn: "online", interactions: [], machines: [{ id: "hub", name: "Hub", online: true }], todos: names.map((title, i) => ({ id: `todo_${i}`, title, origin: "c1", created_at: now, updated_at: now,
    agents: [{ machine_id: "hub", session_id: `t${i}`, linked_at: now }], view: { phase: "working", section: "working", reason: "agent_running", rank: i, next_actor: "system" } })) });
  await draw();
  await vi.waitFor(async () => { await flush(); expect(host.querySelectorAll("[data-mission-rail] [data-rail-task]")).toHaveLength(3); }, { timeout: 3000 });
  const column = host.querySelector<HTMLElement>("[data-column]")!;
  expect(column.textContent).toContain("Handed out.");
  expect(column.querySelector("[data-composer-input]")).not.toBeNull();
  for (const name of names) expect(column.textContent).not.toContain(name);
  expect(column.textContent).not.toContain(t("cockpit.turn_working"));
  expect(column.querySelector("[data-work-state=live]")).toBeNull();
});
