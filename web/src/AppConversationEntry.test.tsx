// @vitest-environment jsdom
// One conversation, every way in: the shell, its routes, the store, the transcript and ChatView are the real ones, and
// only the hub is a stand-in (views/chat/sync/fake-hub.ts). Whatever address or load order opens Main, the page must
// draw the same rows, so no route can decide on its own what kind of conversation it opened.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item } from "./lib/types";
import { FakeSocket, SyncHub } from "./views/chat/sync/fake-hub";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: /pointer: *fine|hover: *hover/.test(q), media: q, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  Element.prototype.scrollIntoView = () => {};
});
// what stands beside the page's conversation
vi.mock("./views/Palette", () => ({ Palette: () => null }));
vi.mock("./views/NewAgent", () => ({ NewAgent: () => null }));
vi.mock("./views/NewWorktreeHost", () => ({ NewWorktreeHost: () => null }));
vi.mock("./views/SidePanel", () => ({ SidePanel: () => null }));
vi.mock("./views/ShortcutHelp", () => ({ ShortcutHelp: () => null }));
vi.mock("./views/SidebarColumn", () => ({ SidebarColumn: () => null }));
vi.mock("./views/NodePrompt", () => ({ NodePrompt: () => null }));
vi.mock("./views/CloseAgentHost", () => ({ CloseAgentHost: () => null }));
vi.mock("./views/chat/ForwardHost", () => ({ ForwardHost: () => null }));
vi.mock("./views/chat/ChatHeader", () => ({ Header: () => null, TakeoverAction: () => null }));
vi.mock("./views/chat/ModelPill", () => ({ AgentModelPill: () => null, AssistantModelPill: () => null, ModelPill: () => null }));
vi.mock("./views/right-column", () => ({ RightColumn: () => null }));
vi.mock("./lib/attention-signals", () => ({ AttentionSignals: () => null }));
vi.mock("./views/cockpit/DecisionFocus", () => ({ DecisionFocus: () => null }));
vi.mock("./views/cockpit/RailHost", () => ({
  ColumnPage: () => null,
  FloatingRail: () => null,
  NeedShortcut: () => null,
  StandingRail: () => null,
}));

import { App } from "./App";
import { t } from "./i18n";
import { setToken } from "./lib/api";
import { feedCacheScope, writeFeedCache } from "./lib/feed-cache";
import { formatPersonaEnvelope } from "./lib/injected";
import { loadPages } from "./lib/lazy-page";
import { routePath } from "./lib/router";
import { runRoute } from "./lib/routines";
import * as store from "./lib/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
await loadPages();

const MACHINE = "box";
const MAIN = "5e55a0de-0000-4000-8000-000000000001";
const OTHER = "0a6e47aa-0000-4000-8000-000000000002";
const ts = (n: number) => `2026-01-02T03:0${n}:00Z`;

const say = (seq: number, text: string, extra: Partial<Item> = {}): Item =>
  ({ id: `u${seq}#0`, seq, ts: ts(seq % 5), role: "user", kind: "text", text, ...extra });
const reply = (seq: number, text: string): Item => ({ id: `a${seq}#0`, seq, ts: ts(seq % 5), role: "assistant", kind: "text", text });
const read = (seq: number): Item => ({ id: `t${seq}#0`, seq, ts: ts(seq % 5), role: "assistant", kind: "tool_use", tool_use_id: `call-${seq}`,
  tool_name: "Read", tool_input: { file_path: "/tmp/sample.txt" } });

const result = (seq: number): Item => ({ id: `r${seq}#0`, seq, ts: ts(seq % 5), role: "user", kind: "tool_result", tool_use_id: `call-${seq}`, text: "ok" });

const relay = { kind: "conversation", conversation_id: OTHER, title: "Release desk",
  origin: { kind: "agent", transport: "relay", visibility: "normal", notify: "normal" } } as const;
const schedule = { kind: "patrol", title: "Daily check", schedule_run_id: "run-1",
  origin: { kind: "schedule", transport: "direct", visibility: "normal", notify: "normal" } } as const;
const supervision = { kind: "supervision", turn_id: "relay-1", origin: { kind: "supervision", transport: "relay", visibility: "internal", notify: "silent" } } as const;

/** A supervision wake as the hub types it into Main: the provenance block, the envelope, the report and how to handle
 *  it, stamped with its source and injected line. Main supervising a task itself and a supervisor Agent reporting up
 *  send this same shape; only the signal's words differ. */
function wake(seq: number, todo: string, title: string, signal: string, detail: string): Item {
  const report = `📋 Supervision: 1 of the tasks you handed out need you\n(This is a supervision message from Persona, not a message from the user.)\n` +
    `<persona-supervision level="triage" />\n\n1. Task “${title}” (${todo}, signal=${signal}): ${detail}\n\nHow to handle this signal:\n- Internal handling rules.`;
  const text = `<persona-context kind="message-source" title="">\n${JSON.stringify(supervision)}\n</persona-context>\n` +
    formatPersonaEnvelope({ v: 1, id: `env_${seq}`, channel: "supervision", kind: "supervise", level: "triage", todo_ids: [todo] }, report);
  return say(seq, text, { source: supervision, injected: { kind: "system", state: "supervise", level: "triage", line: "督办：1 个派出去的任务要处理" } });
}

/** Main supervises this task itself. */
const DIRECT = wake(7, "todo_release", "Verify the release", "worker_stopped",
  `the worker reported completion; on box session_id=${OTHER}\n   What the Agent said last:\n   All checks passed on the release build.\n   The bundle is within budget.\n   Nothing else is left to do.`);
/** A supervisor Agent reports this one up to Main. */
const DELEGATED = wake(10, "todo_review", "Review the patch", "worker_input",
  "the Agent is reporting to you on its own initiative: needs your call\n   It said:\n   Can the patch wait for the next window?");
const RUNNING = wake(12, "todo_build", "Watch the running build", "check_due", "the check you set is due");

/** Finished rounds of every origin, in one history. */
const HISTORY: Item[] = [
  say(1, "Please review the sample report.", { client_msg_id: "owner-1" }), reply(2, "The report is ready."),
  say(3, "The build finished.", { source: relay }), reply(4, "I will check the build."),
  say(5, "Run the daily check.", { source: schedule }), reply(6, "Nothing new today."),
  DIRECT, read(8), result(8), reply(9, "SILENT"),
  { ...DELEGATED, turn_visibility: "archived" }, reply(11, "The release needs your approval."),
];
/** The round Main is working on: its input came in, no reply yet. */
const LIVE = {
  relay: [say(12, "Compare both builds.", { source: relay }), read(13)],
  schedule: [say(12, "Run the evening check.", { source: schedule }), read(13)],
  supervision: [RUNNING, read(13)],
};

const WAYS_IN = [
  "/",
  "/?at=u3%230",
  `/persona/${MAIN}?at=u3%230`,
  `/s/${MACHINE}/${MAIN}`,
  `/s/${MACHINE}/${MAIN}?at=u3%230`,
  `/s/${MACHINE}/${MAIN}?at=input:owner-1`,
  `/s/${MACHINE}/${MAIN.slice(0, 8)}`,
  `/t/${MACHINE}/space/slot/${MAIN}`,
];

let host: HTMLDivElement;
let root: Root;
let hub: SyncHub;
/** What the page drew at any moment that a supervision wake must never draw: a fold, a note or a bubble in place of
 *  its report card, the raw wire text, or a line saying a message is being sent. */
let wrong: string[];
let watch: MutationObserver;
let releaseAssistant: (() => void) | undefined;
/** The conversation the hub names as Main, when it is not the one the page opens. */
let otherMain: string | undefined;

beforeAll(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterAll(async () => {
  await act(async () => root.unmount());
  host.remove();
});

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date", "requestAnimationFrame", "cancelAnimationFrame"] });
  localStorage.clear();
  setToken("tok");
});

afterEach(async () => {
  await close();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  localStorage.clear();
  otherMain = undefined;
});

async function close() {
  watch?.disconnect();
  await act(async () => root.render(null));
  store.disconnect();
  store.reset();
  FakeSocket.hub = null;
}

const RAW = ["<persona", "How to handle", "Internal handling rules"];
const FORBIDDEN_TEXT = [...RAW, t("chat-segmentview.sending")];
function checkSubtree(node: Node) {
  if (node.nodeType === Node.ELEMENT_NODE) {
    const el = node as Element;
    if (el.matches("[data-supervision], [data-injected]")) wrong.push(el.textContent ?? "");
    for (const bad of el.querySelectorAll("[data-supervision], [data-injected]")) wrong.push(bad.textContent ?? "");
  }
  const text = node.textContent ?? "";
  if (text) for (const words of FORBIDDEN_TEXT) if (text.includes(words)) wrong.push(words);
}
function noteMutations(records: MutationRecord[]) {
  for (const r of records) {
    for (const node of r.addedNodes) checkSubtree(node);
  }
}

async function settle(ms = 0) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms + 34); });
  checkSubtree(host);
}

type Arrival = "loaded" | "assistant last" | "cached";

/** Opens the app at `path` on a hub whose Main has `items`. */
async function open(path: string, items: Item[], arrival: Arrival = "loaded") {
  vi.setSystemTime(new Date("2026-01-02T03:10:00Z"));
  wrong = [];
  watch = new MutationObserver(noteMutations);
  watch.observe(host, { childList: true, subtree: true });
  hub = new SyncHub({
    name: "entry", description: "", chat: { machine_id: MACHINE, session_id: MAIN, assistant: true }, devices: ["web"],
    start: { hub: { history: "h1", lines: items, to_seq: items.at(-1)!.seq, interactions: [], session: { state: "working" }, event_stream: "s", event_seq: 1 } },
    steps: [], end: {},
  }, "web");
  FakeSocket.hub = hub;
  vi.stubGlobal("WebSocket", FakeSocket);
  const held = arrival === "loaded" ? undefined : new Promise<void>((done) => { releaseAssistant = done; });
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const assistant = new URL(String(input), "http://hub").pathname.endsWith("/api/v1/assistant");
    if (held && assistant) await held;
    const answer = await hub.fetch(input, init);
    return assistant && otherMain ? new Response(JSON.stringify({ ...await answer.json(), main: otherMain })) : answer;
  });
  if (arrival === "cached") writeFeedCache(feedCacheScope(), { machineID: MACHINE, sessionID: MAIN, items: HISTORY, hasMore: false, history: "h1" });
  history.replaceState(null, "", path);
  if (arrival === "loaded") {
    store.connect();
    await settle(50);
  }
  await act(async () => root.render(<App />));
  if (held) {
    await settle(200);
    await act(async () => releaseAssistant!());
  }
  await settle(2_000);
}

/** The reports' lines: the task, whether its turn is at work, the word after its name, and all it says. */
const cards = () => [...host.querySelectorAll<HTMLElement>("[data-supervision-report] > [data-work-group]")].map((el) => ({
  todo: el.querySelector<HTMLElement>("[data-task-anchor]")?.dataset.taskAnchor, status: el.dataset.workGroup,
  label: el.querySelector("[data-work-word]")?.textContent ?? "", text: el.textContent ?? "" }));
const workLine = () => host.querySelector("[data-work-pending] [data-turn-phase-label]")?.textContent;
/** The words of the conversation's rows, in order. */
const rows = () => [...host.querySelectorAll<HTMLElement>("[data-chat-content] [data-line]")].map((el) => el.textContent ?? "").filter(Boolean);

/** What `/` draws, read once for each running round. */
const rounds = ["relay", "schedule", "supervision"] as const;
const front = new Map<keyof typeof LIVE, string[]>();
async function frontPage(round: keyof typeof LIVE): Promise<string[]> {
  if (!front.has(round)) {
    await open("/", [...HISTORY, ...LIVE[round]]);
    expect(wrong).toEqual([]);
    front.set(round, rows());
    await close();
  }
  return front.get(round)!;
}

describe("Main opened from every address", () => {
  it.each(rounds)("shows the history and the active %s round on /", async (round) => {
    const text = (await frontPage(round)).join("\n");
    for (const words of ["The report is ready.", "I will check the build.", "Nothing new today.", "The release needs your approval.", "Verify the release", "Review the patch"]) expect(text).toContain(words);
    expect(text.includes("Watch the running build")).toBe(round === "supervision");
  });

  it.each(WAYS_IN.filter((path) => path !== "/").flatMap((path) => rounds.map((round) => [path, round] as const)))(
    "%s draws a running %s round as / does", async (path, round) => {
      const expected = await frontPage(round);
      await open(path, [...HISTORY, ...LIVE[round]]);
      expect(rows()).toEqual(expected);
      expect(wrong).toEqual([]);
    });

  it("says once that it is working, in a supervision round as in any other", async () => {
    for (const round of ["supervision", "relay"] as const) {
      await open("/", [...HISTORY, ...LIVE[round]]);
      expect(host.querySelectorAll("[data-work-group='live'], [data-message-feedback]")).toHaveLength(1);
      await close();
    }
  });

  it("clears the working mark when the hub confirms the session is idle", async () => {
    await open("/", HISTORY);
    await act(async () => store.upsertSession({ ...store.getSession(MACHINE, MAIN)!, status: "idle", state: "idle" }));
    await settle(200);
    expect(host.querySelectorAll("[data-work-group='live'], [data-message-feedback]")).toHaveLength(0);
  });

  it.each(WAYS_IN.flatMap((path) => (["assistant last", "cached"] as const).map((arrival) => [path, arrival] as const)))(
    "%s never flashes anything but the report cards when the page loads with %s", async (path, arrival) => {
      const expected = await frontPage("supervision");
      await open(path, [...HISTORY, ...LIVE.supervision], arrival);
      expect(wrong).toEqual([]);
      expect(rows()).toEqual(expected);
    });
});

it("opens a scheduled run's own conversation at its address, and only Main's address becomes /", async () => {
  const to = () => routePath(runRoute({ machine_id: MACHINE, session_id: MAIN }));
  otherMain = OTHER;
  await open(to(), HISTORY);
  expect(location.pathname).toBe(`/s/${MACHINE}/${MAIN}`);
  expect(rows().join("\n")).toContain("Nothing new today.");
  await close();

  otherMain = undefined; // the run went into Main itself
  await open(to(), HISTORY);
  expect(location.pathname).toBe("/");
  expect(rows().join("\n")).toContain("Nothing new today.");
});

describe("a supervision wake in Main", () => {
  it("draws Main's own and a supervisor's, finished and running, as the same line", async () => {
    await open("/", [...HISTORY, ...LIVE.supervision]);
    const got = cards();
    expect(got.map((card) => [card.todo, card.status, card.label])).toEqual([
      ["todo_release", "done", ""],
      ["todo_review", "done", ""],
      ["todo_build", "live", ""],
    ]);
    // each report is folded behind its line
    const toggles = [...host.querySelectorAll<HTMLButtonElement>("[data-supervision-report] > [data-work-group] > button")];
    expect(toggles.map((toggle) => toggle.getAttribute("aria-expanded"))).toEqual(["false", "false", "false"]);
    expect(host.querySelector("[data-report-body]")).toBeNull();
    await act(async () => toggles.forEach((toggle) => toggle.click()));
    const opened = cards();
    for (const [i, words] of [["Verify the release", "All checks passed on the release build."],
      ["Review the patch", "Can the patch wait for the next window?"], ["Watch the running build", t("todos.run_signal_scheduled")]].entries()) {
      expect(opened[i].text).toContain(t("chat-supervisionreport.label"));
      for (const part of words) expect(opened[i].text).toContain(part);
    }
    checkSubtree(host);
    expect(wrong).toEqual([]);
  });

  it("is in progress, never sending, while the hub submits it, and is handled in place once Main replies", async () => {
    await open("/", [...HISTORY, RUNNING]);
    await act(async () => store.upsertSession({ ...store.getSession(MACHINE, MAIN)!, facets: { turn_phase: "submitting" } }));
    await settle(200);
    const card = [...host.querySelectorAll("[data-supervision-report]")].at(-1)!;
    // its own line turns: there is no second one that says it is on its way
    expect(cards().at(-1)?.status).toBe("live");
    expect([workLine(), host.querySelector("[data-message-feedback]")]).toEqual([undefined, null]);

    await act(async () => {
      hub.push({ type: "items", machine_id: MACHINE, session_id: MAIN, history: "h1", items: [reply(13, "The build is green.")], from_seq: 12, to_seq: 13 });
      store.upsertSession({ ...store.getSession(MACHINE, MAIN)!, status: "idle", state: "idle", facets: {} });
    });
    await settle(2_000);
    expect([...host.querySelectorAll("[data-supervision-report]")].at(-1)).toBe(card);
    expect(cards().at(-1)).toMatchObject({ status: "done", label: "" });
    expect(host.textContent).toContain("The build is green.");
    expect(wrong).toEqual([]);
  });

  it("says no sending under an answered exchange while the hub submits a wake not yet in the transcript", async () => {
    await open("/", [...HISTORY, say(12, "Check the report again.", { client_msg_id: "owner-2" }), reply(13, "It has not changed.")]);
    await act(async () => store.upsertSession({ ...store.getSession(MACHINE, MAIN)!, facets: { turn_phase: "submitting" } }));
    await settle(200);
    expect(workLine()).toBe(t("chat-segmentview.processing"));
    expect(wrong).toEqual([]);
  });

  it("leaves your own message saying it is sending", async () => {
    await open("/", HISTORY);
    await act(async () => store.upsertSession({ ...store.getSession(MACHINE, MAIN)!, status: "idle", state: "idle" }));
    await settle(200);
    const box = host.querySelector<HTMLTextAreaElement>("[data-chat-dock] textarea")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box, "Ship it today.");
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })));
    await settle(200);
    expect(host.querySelector("[data-user-bubble][data-send-state='sending']")?.textContent).toContain("Ship it today.");
    expect(host.querySelector("[data-message-feedback='sending']")?.textContent).toContain(t("chat-segmentview.sending"));
    expect(cards()).toHaveLength(2);
  });
});

const waiting = { machine_id: MACHINE, session_id: "c0de0000-1111-4222-8333-444455556666", space_id: "space", slot_id: "slot",
  pane_id: "w1:p1", title: "First prompt", cwd: "/demo", agent: "codex", status: "idle", awaiting_first_message: true };
const reused = { ...waiting, session_id: "unrelated", awaiting_first_message: false, status: "working" };
const thread = { ...reused, session_id: "thread", aliases: [waiting.session_id], pane_id: "w2:p2", slot_id: "other" };

async function openWaiting(path: string) {
  await open("/", HISTORY);
  await act(async () => {
    hub.push({ type: "sessions", machine_id: MACHINE, sessions: [waiting] });
    history.pushState(null, "", `/${path}/${waiting.session_id}`);
    dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

it.each(["s/box", "t/box/space/slot"])("keeps a waiting address on /%s until its unique successor arrives", async (path) => {
  await openWaiting(path);
  await act(async () => hub.push({ type: "session", session: thread }));
  await settle();
  expect(location.pathname).toBe(`/s/box/${waiting.session_id}`);
  await act(async () => hub.push({ type: "sessions", machine_id: MACHINE, sessions: [reused, thread] }));
  await settle();
  expect(location.pathname).toBe("/t/box/space/other/thread");
});

it("waits for a declared successor after removal without following a reused pane", async () => {
  await openWaiting("s/box");
  for (const sessions of [[], [reused]]) {
    await act(async () => hub.push({ type: "sessions", machine_id: MACHINE, sessions }));
    await settle();
    expect(location.pathname).toBe(`/s/box/${waiting.session_id}`);
  }
  await act(async () => hub.push({ type: "session", session: thread }));
  await settle();
  expect(location.pathname).toBe("/t/box/space/other/thread");
});
