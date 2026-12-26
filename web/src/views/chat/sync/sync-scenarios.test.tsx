// @vitest-environment jsdom
// The shared chat sync scenarios (spec/fixtures/sync, #1106) against the web app's own state code: the real store,
// useTranscript, ChatView, the composer and the cards. Only the socket, fetch and the clock are the case's
// (sync/fake-hub.ts). Each step: deliver it, let the page do what is due, project the page (sync/project.ts) and check
// the step's expect and the invariants; at the end, settle and compare with the case's end.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import stream from "../../../../../spec/fixtures/sync/stream.json";
import { QUIET_STREAM } from "../../../lib/stale-page";
import type { Item } from "../../../lib/types";
import { FakeSocket, SyncHub, type Message, type Request, type Seen, type Step, type SyncCase, type View } from "./fake-hub";
import { project } from "./project";

const realInterval = vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  // The store's check of a silent socket starts with its module, before the case's clock: every five real seconds it
  // would find a socket silent for the minutes a case waited, and read the lists again.
  const interval = globalThis.setInterval;
  g.setInterval = () => 0;
  // a desktop browser: a precise pointer (Enter sends), a wide window
  g.matchMedia = (q: string) => ({ matches: /pointer: *fine|hover: *hover/.test(q), addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  return interval;
});

// What sits around a chat and is not about its sync: the avatar, the assistant's menus and task cards, the side panel.
vi.mock("../../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../../lib/panel")>(), usePanel: () => null }));
vi.mock("../../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }), PersonaAvatar: () => null }));
vi.mock("../../assistant/AssistantChat", () => ({
  AssistantFace: () => null,
  CompactionStrip: () => null,
  useMainActions: () => ({ items: [], info: () => "", dialogs: null }),
}));
// The new-conversation page's setup checks: ready, as a hub without readiness reports it. A refused start still shows
// its card (FailureCard), with the words back in the box.
vi.mock("../../assistant/Readiness", () => ({
  useReadinessGate: () => ({ readiness: null, step: null, blocked: undefined, dialog: null, help() {}, confirm() {} }),
  ReadinessCard: () => null,
  ChatOnlyNote: () => null,
  FailureCard: () => <div data-start-failure />,
}));
vi.mock("../../assistant/Tasks", () => ({
  DayLine: () => null,
  FeedLineView: () => null,
  RouteChip: () => null,
  AssistantActionBar: () => null,
  TaskDock: () => null,
  TaskQuestions: () => null,
}));
vi.mock("../ChatHeader", () => ({ Header: () => null, TakeoverAction: () => null }));
vi.mock("../ModelPill", () => ({ AgentModelPill: () => null, AssistantModelPill: () => null, ModelPill: () => null }));

const store = await import("../../../lib/store");
const { setToken } = await import("../../../lib/api");
const { t } = await import("../../../i18n");
const { ChatView } = await import("../ChatView");
// the main conversation's cards stand on the rail beside it
const { MissionProvider } = await import("../../cockpit/mission-context");
const { MissionRail } = await import("../../cockpit/MissionRail");
const { PersonaAssistant } = await import("../../PersonaAssistant");
const { resetOutboxClaimsForTests } = await import("../../../lib/outbox");
const { READ_TIMEOUT_MS } = await import("../../../lib/api");
const { loadPages } = await import("../../../lib/lazy-page");
await loadPages();
globalThis.setInterval = realInterval;
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const files = import.meta.glob<{ cases: SyncCase[] }>("../../../../../spec/fixtures/sync/*.json", { eager: true, import: "default" });

/** Cases this page does not pass yet: the bug, and what every failure of the case must say. A known case that fails
 *  for another reason, or passes, fails the suite: the fixed bug comes off this list, and a new one is not hidden. */
const KNOWN: Record<string, { issue: string; because: RegExp }> = {};

/** The most reads of the transcript a case's steps may cost: the one that opens the chat, unless named here. A page that keeps
 *  up by reading again and again also shows the right words, so the reads are counted. */
const READS: Record<string, number> = {
  lost_push_fills_gap: 2,
  revs_without_items_pulls: 2,
  burst_last_push_lost_pulls: 2,
  burst_list_before_push_pulls: 2,
  rev_moves_during_catch_up_pulls_again: 3,
  catch_up_over_cap_asks_rest: 2,
  lost_watch_says_when_it_runs: 2,
  manager_restart_mid_reply: 2,
  hub_switch_mid_reply: 2,
  failed_read_after_watching: 4, // two of them refused
};
const transcriptReads = () => hub.seen.flatMap((s) => (s.get === "/items" && !s.part ? [s.read] : []));

let host: HTMLDivElement;
let root: Root;
let hub: SyncHub;
/** The reads a case took by its last step; the long wait that settles it afterwards is the test's own. */
let spent: ReturnType<typeof transcriptReads>;

beforeAll(() => {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});

afterAll(async () => {
  await act(async () => root.unmount());
  host.remove();
});

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date", "requestAnimationFrame", "cancelAnimationFrame"] });
  vi.setSystemTime(new Date("2026-01-02T03:05:00Z"));
  vi.stubGlobal("WebSocket", FakeSocket);
  setToken("tok");
});

afterEach(async () => {
  await act(async () => root.render(null));
  store.disconnect();
  store.reset();
  resetOutboxClaimsForTests();
  FakeSocket.hub = null;
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  localStorage.clear();
});

/** Lets the page do what is due: `ms` of its clock, then three frames (the store batches its notices per frame). */
async function settle(ms = 0) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms + 51); });
}

/** The composer: the chat's, or the new-conversation page's before the chat exists. */
const BOX = "[data-chat-dock] textarea, [data-new-conversation] textarea";

function typeAndSend(words: string) {
  const box = host.querySelector<HTMLTextAreaElement>(BOX);
  if (!box) throw new Error("no composer");
  const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
  set.call(box, words);
  box.dispatchEvent(new Event("input", { bubbles: true }));
  box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
}

/** Taps a failed bubble's Retry or Delete for the message with these words. */
function onFailed(words: string, button: "retry" | "delete") {
  const label = t(`chat-outboxbubbles.${button}`);
  const entry = [...host.querySelectorAll<HTMLElement>("[data-outbox]")].find(
    (el) => el.querySelector('[data-user-bubble][data-send-state="failed"] [data-bubble-text]')?.textContent?.trim() === words,
  );
  if (!entry) throw new Error(`no failed bubble for ${JSON.stringify(words)}`);
  const el = [...entry.querySelectorAll("button")].find((b) => b.textContent === label);
  if (!el) throw new Error(`no ${label} on the failed bubble for ${JSON.stringify(words)}`);
  el.click();
}

function answer(id: string, resolution: Record<string, unknown>) {
  const card = [...host.querySelectorAll<HTMLElement>("[data-card]")].find((el) => el.dataset.card === id);
  if (!card) throw new Error(`no card ${id} on screen`);
  const label = resolution.allow === false ? t("chat-interactions.deny") : t("chat-interactions.allow");
  const button = [...card.querySelectorAll<HTMLButtonElement>("button")].find((b) => (b.textContent ?? "").trim() === label);
  if (!button) throw new Error(`card ${id} has no "${label}"`);
  button.click();
}

/** The requests since the last check, matched in order against what the case names (others may come between). */
function matchRequests(want: Request[], seen: Seen[], ops: (key: string) => Set<string>, before: Set<string>): string | null {
  let at = 0;
  const one = (w: Request, s: Seen): boolean => {
    if (w.one_of) return w.one_of.some((o) => one(o, s));
    if (w.get === "/ops") return s.get === "/ops" && s.key === w.id;
    if (w.get) return s.get === w.get && (w.after_seq === undefined || s.after_seq === w.after_seq);
    if (w.ws) return s.ws === w.ws && (w.since_seq === undefined || s.since_seq === w.since_seq);
    if (w.post !== s.post) return false;
    if (w.new_op) return s.op !== undefined && !before.has(s.op);
    return s.key === w.id;
  };
  for (const w of want) {
    const k = seen.findIndex((s, i) => i >= at && one(w, s));
    if (k < 0) return `no ${JSON.stringify(w)} in ${JSON.stringify(seen.slice(at))}`;
    at = k + 1;
  }
  void ops;
  return null;
}

/** Compares the page with a view: every message in its place, failed ones too. */
function differences(got: ReturnType<typeof project> & { status?: string }, want: View): string[] {
  const out: string[] = [];
  if (want.messages) {
    const listed = (ms: Message[]) => ms.map((m) => `${m.from}:${m.state ?? ""}:${m.text}`);
    if (JSON.stringify(listed(got.messages)) !== JSON.stringify(listed(want.messages))) out.push(`messages ${JSON.stringify(listed(got.messages))}, want ${JSON.stringify(listed(want.messages))}`);
  }
  if (want.cards) {
    const open = (cs: Record<string, string>) => Object.keys(cs).filter((id) => cs[id] === "open").sort();
    if (JSON.stringify(open(got.cards)) !== JSON.stringify(open(want.cards))) out.push(`open cards ${JSON.stringify(open(got.cards))}, want ${JSON.stringify(open(want.cards))}`);
  }
  if (want.live !== undefined && (got.live ?? null) !== want.live) out.push(`live ${JSON.stringify(got.live)}, want ${JSON.stringify(want.live)}`);
  if (want.status !== undefined && got.status !== want.status) out.push(`status ${got.status}, want ${want.status}`);
  return out;
}

/** A `new` chat: the main conversation's start page, then the conversation it starts, which the page shows once the hub names it main. */
function NewConversation() {
  return <PersonaAssistant />;
}

async function run(c: SyncCase, device: string, features?: string[]): Promise<string[]> {
  hub = new SyncHub(c, device, features);
  FakeSocket.hub = hub;
  vi.stubGlobal("fetch", hub.fetch);
  const { machine_id: mid, session_id: sid } = c.chat;
  store.connect();
  await settle();
  const hasCards = Boolean(
    c.start.hub.interactions.length ||
    c.steps.some((s) => s.hub?.raise || Object.values(s.frames ?? {}).flat().some((f) => f.type === "interaction" || f.type === "interaction_resolved")),
  );
  await act(async () => root.render(
    c.chat.new ? <NewConversation />
      : hasCards ? <MissionProvider><ChatView mid={mid} sid={sid} /><MissionRail /></MissionProvider>
        : <ChatView mid={mid} sid={sid} />,
  ));
  await settle(100);
  if (hasCards && host.querySelector("[data-mission-rail]")?.textContent?.includes(t("common.loading"))) {
    // MissionProvider's READ_WITHIN_MS (1500ms) releases the rail once lists settle.
    await settle(1500);
  }

  const sent: { id: string; text: string; discarded?: boolean; start?: boolean }[] = [];
  const ended = new Set<string>();
  const answering = new Set<string>();
  let checked = 0;
  const failures: string[] = [];
  const look = () => ({ ...project(host, sent.filter((s) => !s.discarded).map((s) => s.text)), status: store.getSession(mid, sid)?.state });

  const invariants = (where: string) => {
    const v = look();
    for (const s of sent) {
      if (s.discarded) continue;
      const n = v.messages.filter((m) => m.from === "user" && m.text === s.text).length;
      if (n !== 1) failures.push(`${where}: sent message ${s.id} shows ${n} times`);
    }
    for (const [id, state] of Object.entries(v.cards)) {
      if (state === "open" && (ended.has(id) || answering.has(id))) failures.push(`${where}: card ${id} is answerable again`);
    }
    return v;
  };

  for (const [i, st] of c.steps.entries()) {
    const where = `step ${i + 1} (${Object.keys(st).filter((k) => k !== "expect").join("+")})`;
    await step(st, device, { sent, ended, answering });
    await settle();
    const got = invariants(where);
    const want = st.expect?.[device];
    if (want) {
      for (const d of differences(got, want)) failures.push(`${where}: ${d}`);
      if (want.requests) {
        const before = new Set(hub.seen.slice(0, checked).flatMap((s) => (s.op ? [s.op] : [])));
        const miss = matchRequests(want.requests, hub.seen.slice(checked), (k) => hub.opsOf(k), before);
        if (miss) failures.push(`${where}: requests: ${miss}`);
        checked = hub.seen.length;
      }
    }
  }

  spent = transcriptReads();
  // the end: connected, every read answered, the page's timers run
  if (!hub.socket) {
    await settle(1000);
    const s = hub.waiting.at(-1);
    if (s) await act(async () => hub.open(s, true));
  }
  await settle(10_000);
  const finalView = invariants("end");
  for (const d of differences(finalView, c.end[device])) failures.push(`end: ${d}`);
  return failures;
}

async function step(st: Step, device: string, t: { sent: { id: string; text: string; discarded?: boolean; start?: boolean }[]; ended: Set<string>; answering: Set<string> }) {
  if (st.hub) hub.apply(st.hub);
  if (st.socket && st.socket.device === device) {
    if (st.socket.drop) await act(async () => hub.drop());
    if (st.socket.open) {
      // the page reconnects on its own clock: wait for its next socket
      for (let i = 0; i < 120 && !hub.waiting.length; i++) await settle(500);
      const s = hub.waiting.at(-1);
      if (!s) throw new Error("the page never reconnected");
      await act(async () => hub.open(s, st.socket!.open!.resumed));
      if (!st.socket.open.resumed) for (const id of t.answering) if (!hub.truth.pending.some((p) => p.id === id)) t.ended.add(id);
    }
  }
  for (const f of st.frames?.[device] ?? []) {
    if (f.type === "interaction_resolved") t.ended.add(String(f.id));
    await act(async () => hub.push(f));
  }
  const u = st.user;
  if (u && u.device === device) {
    if (u.send) {
      hub.expectSend(u.send.id, u.send.text);
      t.sent.push({ id: u.send.id, text: u.send.text });
      await act(async () => typeAndSend(u.send!.text));
    } else if (u.start) {
      // the first message on the new-conversation page; it counts as a sent message (README "Steps")
      hub.expectStart(u.start.id);
      t.sent.push({ id: u.start.id, text: u.start.text, start: true });
      await act(async () => typeAndSend(u.start!.text));
    } else if (u.retry && t.sent.find((s) => s.id === u.retry)?.start && !hub.started) {
      // a refused start is sent again from the new-conversation page, where its words are back in the box
      await act(async () => typeAndSend(t.sent.find((s) => s.id === u.retry)!.text));
    } else if (u.answer) {
      t.answering.add(u.answer.id);
      await act(async () => answer(u.answer!.id, u.answer!.resolution));
    } else if (u.retry) {
      await act(async () => onFailed(t.sent.find((s) => s.id === u.retry)!.text, "retry"));
    } else if (u.discard) {
      const s = t.sent.find((x) => x.id === u.discard)!;
      s.discarded = true;
      await act(async () => onFailed(s.text, "delete"));
    }
  }
  const r = st.reply;
  if (r && r.device === device) {
    await act(async () => hub.reply(r));
    if (t.answering.has(r.write) && !r.cut) {
      t.answering.delete(r.write);
      if ((r.status ?? 0) < 300 || r.status === 410) t.ended.add(r.write);
    }
  }
  if (st.wait) await settle(st.wait);
  if (st.hold && st.hold.device === device) hub.hold(st.hold.get);
  if (st.fail && st.fail.device === device) hub.fail(st.fail.get, st.fail.status, st.fail.times);
  if (st.release && st.release.device === device) await act(async () => hub.release(st.release!.get));
}

it.each(["delta", "text_patch"])("keeps a late %s without an input anchor out of the newly sent message", async (type) => {
  const device = "desktop";
  const address = { machine_id: "example-computer", session_id: "example-main" };
  const first = { id: "input-1", seq: 1, role: "user", kind: "text", text: "Did the build finish?" } as const;
  const reply = { id: "reply-2", seq: 2, role: "assistant", kind: "text", text: "The build and all checks passed." } as const;
  const next = { id: "input-3", seq: 3, role: "user", kind: "text", text: "Check the release next." } as const;
  const frames = (...events: Record<string, unknown>[]) => ({
    [device]: events.map((event) => ({ ...address, ...event })),
  });
  const snapshot = (text: string) => ({ type, offset: 0, text });
  const messages: Message[] = [
    { from: "user", text: first.text, state: "shown" },
    { from: "agent", text: reply.text },
    { from: "user", text: next.text, state: "shown" },
  ];
  const ready = { messages, live: null, status: "working" };
  const current = "The release is ready for review.";
  const failures = await run({
    name: "a late reply after a follow-up",
    description: "The last reply is already saved when its full live snapshot arrives again.",
    chat: { ...address, assistant: true },
    devices: [device],
    start: { hub: { history: "history-1", lines: [first], to_seq: 1, interactions: [], session: { state: "working" }, event_stream: "stream-1", event_seq: 1 } },
    steps: [
      { frames: frames(snapshot(reply.text)), expect: { [device]: { live: reply.text } } },
      {
        hub: { append: [reply], session: { state: "idle" } },
        frames: frames(snapshot(""), { type: "items", items: [reply], from_seq: 1, to_seq: 2 }),
      },
      { user: { device, send: { id: "follow-up", text: next.text } } },
      { reply: { device, write: "follow-up", body: { delivered: "written" } } },
      {
        hub: { append: [next], session: { state: "working" } },
        frames: frames({ type: "session", session: { ...address, assistant: true, state: "working", status: "working" } },
          { type: "items", items: [next], from_seq: 2, to_seq: 3 }),
        expect: { [device]: ready },
      },
      { frames: frames(snapshot(reply.text)), expect: { [device]: ready } },
      {
        frames: frames({ type: "text_patch", offset: 0, text: current, turn: 3, input_seq: 3, rev: 1 }),
        expect: { [device]: { ...ready, live: current } },
      },
    ],
    end: { [device]: { ...ready, live: current } },
  }, device);
  expect(failures).toEqual([]);
});

for (const [path, file] of Object.entries(files)) {
  describe(`sync ${path.split("/").pop()}`, () => {
    for (const c of file.cases) {
      for (const device of c.devices) {
        const name = c.devices.length > 1 ? `${c.name} as ${device}` : c.name;
        const known = KNOWN[name];
        it(known ? `${name} (known: ${known.issue})` : name, async () => {
          const failures = await run(c, device);
          const budget = READS[name] ?? 1;
          if (spent.length > budget) failures.push(`the transcript is read ${spent.length} times, at most ${budget}: ${spent.join(", ")}`);
          if (!known) return expect(failures, `${name}; requests this hub does not answer: ${hub.unknown.join(", ")}`).toEqual([]);
          expect(failures.length, `${name} passes now: take it off KNOWN (${known.issue})`).toBeGreaterThan(0);
          expect(failures.filter((f) => !known.because.test(f)), `${name} fails for another reason than ${known.issue}`).toEqual([]);
        }, 60_000);
      }
    }
  });
}


describe("a chat whose stream was lost", () => {
  const device = "desktop";
  const chat = { machine_id: "example-computer", session_id: "example-agent" };
  const ts = "2026-01-02T03:04:05Z";
  const said = (seq: number, role: Item["role"], words: string, extra: object = {}): Item => ({ id: `l${seq}#0`, seq, ts, role, kind: "text", text: words, ...extra });
  /** One exchange over ten lines, three commands and their results between the question and the answer. */
  const exchange = (n: number): Item[] => {
    const at = (n - 1) * 10 + 1;
    return [
      said(at, "user", `Question ${n}?`),
      ...[1, 2, 3].flatMap((k): Item[] => [
        { id: `l${at + k * 2 - 1}#0`, seq: at + k * 2 - 1, ts, role: "assistant", kind: "tool_use", tool_use_id: `call-${n}-${k}`, tool_name: "Bash", tool_input: { command: `make step-${n}-${k}` } },
        { id: `l${at + k * 2}#0`, seq: at + k * 2, ts, role: "user", kind: "tool_result", tool_use_id: `call-${n}-${k}`, text: "ok" },
      ]),
      said(at + 9, "assistant", `Answer ${n}.`),
    ];
  };
  const story = (lines: Item[], state: string): SyncCase => ({
    name: "", description: "", chat, devices: [device],
    start: { hub: { history: "h1", lines, to_seq: lines.at(-1)!.seq, interactions: [], session: { state }, event_stream: "ev1", event_seq: 1 } },
    steps: [], end: {},
  });
  const shown = () => project(host, []).messages.map((m) => m.text);

  it("keeps older pages, an opened fold, the reader's place, a draft and a send in flight", async () => {
    let top = 0;
    const size = { scrollHeight: 6000, clientHeight: 800 };
    vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => size.scrollHeight);
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => size.clientHeight);
    vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => top);
    vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((v: number) => { top = Math.max(0, Math.min(v, size.scrollHeight - size.clientHeight)); });
    const lines = Array.from({ length: 9 }, (_, i) => exchange(i + 1)).flat();
    hub = new SyncHub(story(lines, "working"), device);
    FakeSocket.hub = hub;
    vi.stubGlobal("fetch", hub.fetch);
    store.connect();
    await settle();
    await act(async () => root.render(<ChatView mid={chat.machine_id} sid={chat.session_id} />));
    await settle(100);

    const box = () => host.querySelector<HTMLTextAreaElement>(BOX)!;
    hub.expectSend("m1", "Add a bakery stop.");
    await act(async () => typeAndSend("Add a bakery stop."));
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), "and half a thought");
      box().dispatchEvent(new Event("input", { bubbles: true }));
    });
    const scroller = host.querySelector<HTMLElement>("[data-chat-scroll]")!;
    await act(async () => { scroller.dispatchEvent(new Event("scroll")); });
    await act(async () => {
      scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -5200, bubbles: true }));
      scroller.scrollTop = 0;
      scroller.dispatchEvent(new Event("scroll"));
    });
    await settle(500);
    expect(shown()).toContain("Question 1?");
    const group = () => [...host.querySelectorAll<HTMLElement>("[data-work-group]")].at(-1)!;
    await act(async () => group().querySelector<HTMLElement>(":scope > button")!.click());
    await settle(500);
    const commands = () => group().querySelectorAll("[data-action-row]").length;
    expect(commands()).toBe(3);
    const place = top;

    const kept = (where: string) => {
      const words = shown();
      for (const text of ["Question 1?", "Answer 4.", "Question 9?", "Add a bakery stop."]) {
        expect(words.filter((w) => w === text), `${where}: ${text}`).toHaveLength(1);
      }
      expect(commands(), `${where}: the opened fold`).toBe(3);
      expect(box().value, `${where}: the draft`).toBe("and half a thought");
      expect(hub.inFlight("messages", "m1"), `${where}: the send`).toBe(true);
      expect(top, `${where}: the reader's place`).toBe(place);
    };
    kept("before");
    const before = transcriptReads().length;

    // the manager restarts: the socket stays, and what was written meanwhile comes with the one read
    hub.apply({ append: [said(101, "assistant", "One more thing.")] });
    await act(async () => hub.push({ type: "watching", ...chat }));
    await settle(500);
    expect(shown()).toContain("One more thing.");
    kept("after a manager restart");
    expect(transcriptReads()).toHaveLength(before + 1);

    // another hub: a new socket, and a place in the updates it does not know
    await act(async () => hub.drop());
    hub.apply({ restart: { resumable: false }, append: [said(111, "assistant", "And the last one.")] });
    for (let i = 0; i < 120 && !hub.waiting.length; i++) await settle(500);
    await act(async () => hub.open(hub.waiting.at(-1)!, false));
    await act(async () => {
      hub.push({ type: "watching", ...chat });
      hub.push({ type: "items", ...chat, items: [], item_reset: true });
    });
    await act(async () => {
      hub.push({ type: "watching", ...chat });
      hub.push({ type: "items", ...chat, backlog: true, ...hub.truth.after(101) });
      hub.push({ type: "items", ...chat, items: [], item_cursor: "cursor" });
    });
    await settle(500);
    expect(shown()).toContain("And the last one.");
    kept("after a hub switch");
    expect(transcriptReads()).toHaveLength(before + 2);

    // the send is answered and its line comes: one message still
    await act(async () => hub.reply({ device, write: "m1", status: 200, body: { delivered: "written" } }));
    hub.apply({ append: [said(121, "user", "Add a bakery stop.", { client_msg_id: "m1" })] });
    await act(async () => hub.push({ type: "items", ...chat, history: "h1", items: [said(121, "user", "Add a bakery stop.", { client_msg_id: "m1" })], from_seq: 111, to_seq: 121 }));
    await settle(500);
    expect(shown().filter((w) => w === "Add a bakery stop.")).toHaveLength(1);
  }, 60_000);

  // A hub from before session_watching_v1 says nothing when its watch is back: the list moves on, and the page's own
  // net reads once.
  it("catches up without a word from an older hub", async () => {
    const marks = vi.spyOn(performance, "mark");
    const lines = exchange(1);
    const words = [...lines, said(11, "assistant", "One more thing.")].filter((i) => i.kind === "text")
      .map((i) => (i.role === "user" ? { from: "user" as const, text: i.text!, state: "shown" as const } : { from: "agent" as const, text: i.text! }));
    const end = { messages: words, cards: {}, status: "idle" };
    const c = story(lines, "working");
    c.steps = [
      { hub: { append: [said(11, "assistant", "One more thing.")], to_seq: 11, session: { state: "idle" } } },
      { frames: { [device]: [{ type: "sessions_delta", machine_id: chat.machine_id, upsert: [{ ...chat, title: "Weekend trip", cwd: "/home/user/project", status: "idle", state: "idle", assistant: false, updated_at: "2026-01-02T03:06:00Z", rev: 110 }], remove: [] }] } },
      { wait: 13_000, expect: { [device]: end } },
    ];
    c.end = { [device]: end };
    expect(await run(c, device, stream.features.filter((f) => f !== "session_watching_v1"))).toEqual([]);
    expect(transcriptReads()).toHaveLength(2);
    expect(marks.mock.calls.filter(([name]) => name === QUIET_STREAM)).toHaveLength(1);
  }, 60_000);
});

// The words an agy reply wrote before a tool call, then its answer after it (Owner report 2026-12-10: the words showed
// again under "用了工具"). The node retires a segment when its tool call starts; the transcript writes its local file
// link as a path, so only the item's identity can tell the page that the saved words are the live ones.
describe("a reply that goes on after a tool call", () => {
  const device = "desktop";
  const address = { machine_id: "example-computer", session_id: "example-main" };
  const input = { id: "0#0", seq: 1, role: "user", kind: "text", text: "Report the three results." } as const;
  const said = "Please confirm the two items below:";
  const liveBefore = `## Results\n\n- Read [audit.md](file:///tmp/work/audit.md) for the memory audit.\n\n${said}`;
  const before = { id: "1#text", seq: 2, role: "assistant", kind: "text", text: liveBefore.replace("file://", "") } as const;
  const ask = { id: "1#tool0", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call_ask", tool_name: "ask_question", tool_input: { question: "Archive the idle agents?" } } as const;
  const answered = { id: "2#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call_ask", text: "Archive them." } as const;
  const confirmed = "Both items are confirmed";
  const liveAfter = `\n\n${confirmed}: see [audit.md](file:///tmp/work/audit.md).`;
  const after = { id: "3#text", seq: 4, role: "assistant", kind: "text", text: liveAfter.trim().replace("file://", "") } as const;
  const anchor = (rev: number) => ({ turn: 1, input_seq: 1, rev });
  const patch = (text: string, rev: number) => ({ ...address, type: "text_patch", offset: 0, text, ...anchor(rev) });
  const items = (rows: object[], from: number, to: number) => ({ ...address, type: "items", items: rows, from_seq: from, to_seq: to });

  const chat = () => host.querySelector<HTMLElement>("[data-chat-content]")!;
  const times = (words: string) => (chat().textContent ?? "").split(words).length - 1;
  const answerWith = (words: string) => [...chat().querySelectorAll<HTMLElement>("[data-answer]")].find((el) => el.textContent?.includes(words));
  const tool = () => chat().querySelector<HTMLElement>("[data-work-group]");
  const precedes = (a: Element | null | undefined, b: Element | null | undefined) =>
    Boolean(a && b && a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
  const once = (where: string) => {
    expect(times(said), `${where}: the words before the tool call`).toBe(1);
    expect(precedes(answerWith(said), tool()), `${where}: they stay above the tool call`).toBe(true);
  };

  async function open() {
    hub = new SyncHub({
      name: "agy reply around a tool call", description: "", chat: { ...address, assistant: true }, devices: [device],
      start: { hub: { history: "history-1", lines: [input], to_seq: 1, interactions: [], session: { state: "working" }, event_stream: "stream-1", event_seq: 1 } },
      steps: [], end: { [device]: {} },
    }, device);
    FakeSocket.hub = hub;
    vi.stubGlobal("fetch", hub.fetch);
    store.connect();
    await settle();
    await mount();
  }
  async function mount() {
    await act(async () => root.render(<ChatView mid={address.machine_id} sid={address.session_id} />));
    await settle(100);
  }
  /** A page opened again: the chat reads the saved items, and the hub has no live words for a retired segment. */
  async function reopen() {
    await act(async () => root.render(null));
    await mount();
  }
  const deliver = async (...frames: Record<string, unknown>[]) => {
    for (const f of frames) await act(async () => hub.push(f));
    await settle();
  };

  it.each(["retired first", "saved first"])("shows the words before the tool call once, above it, when they are %s", async (order) => {
    await open();
    await deliver({ ...address, type: "turn.started", turn: 1, input_seq: 1 }, patch(liveBefore, 1));
    expect(times(said), "streaming").toBe(1);
    expect(answerWith(said)?.dataset.answer).toBe("streaming");

    // The model step ends at the tool call: the node retires the segment and the transcript saves it.
    hub.apply({ append: [before, ask] });
    const saved = items([before, ask], 1, 2);
    if (order === "retired first") await deliver(patch("", 2), saved);
    else await deliver(saved, patch("", 2));
    once("the tool call started");
    expect(chat().querySelector('[data-answer="streaming"]'), "no live copy is left").toBeNull();

    // The owner answers after 25 seconds; the turn goes on.
    await settle(25_000);
    hub.apply({ append: [answered] });
    await deliver(items([answered], 2, 3));
    once("the tool returned");

    await reopen();
    once("the page was opened again during the turn");

    await deliver(patch(liveAfter, 3));
    once("the next words stream");
    expect(times(confirmed), "the new words").toBe(1);
    expect(precedes(tool(), answerWith(confirmed)), "the new words come under the tool call").toBe(true);
    expect(answerWith(confirmed)?.dataset.answer).toBe("streaming");

    hub.apply({ append: [after], session: { state: "idle" } });
    await deliver(patch("", 4), items([after], 3, 4), { ...address, type: "turn.ended", turn: 1 },
      { ...address, type: "session", session: { ...address, assistant: true, state: "idle", status: "idle" } });
    await settle(READ_TIMEOUT_MS + 1000);
    once("the turn ended");
    expect(times(confirmed), "the answer after the tool call").toBe(1);
    expect(answerWith(confirmed)?.dataset.answer, "the answer is the saved item").toBe("true");

    await reopen();
    once("the history read after the turn");
    expect(times(confirmed), "the answer in the history").toBe(1);
    expect(precedes(tool(), answerWith(confirmed)), "the history keeps the order").toBe(true);
  }, 60_000);
});
