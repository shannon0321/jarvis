// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Interaction, Item, Session } from "../../lib/types";
import { loadPages } from "../../lib/lazy-page";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  (g.CSS as { escape?: (s: string) => string } | undefined) ?? (g.CSS = {});
  (g.CSS as { escape?: (s: string) => string }).escape ??= (s: string) => s;
});
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null, loadingEarlier: false, loadEarlier: async () => {}, expandFold: async () => {}, reload: () => {} }));
const { ChatView } = await import("./ChatView");
const { getState, reset, upsertSession } = await import("../../lib/store");
const { followChildSession, followSubagentLink, useSubagentLink } = await import("../../lib/subagent-link");
const { forgetExpanded } = await import("./expanded");
// The cards' chunks are loaded before the first synchronous render.
await loadPages();
// the cards' own chunk (lazy, like a subagent's): in before the first chat opens its work
await import("./ChildSessionCard");
// the stretches' own module, in before the clock is faked (the chat loads it lazily)
await import("./EarlierStretches");
const transcriptEngineSwitch = vi.hoisted(() => ({
  items: [] as Item[], loading: false, error: "", hasMore: false, preview: null, loadingEarlier: false,
  earlierPage: undefined as symbol | undefined, loadEarlier: async (): Promise<symbol | undefined> => undefined,
  expandFold: async () => {}, reload: () => {},
}));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("./useTranscript", () => swapped.mock("./useTranscript", {}, ["useTranscript"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A parent's chat with the child sessions folded under it (#5120, after cindy): each child is a card in the exchange
// during which it started, inside that exchange's folded work (super rule 2); the children's requests are answered on
// the parent's page, each saying which child asks; a link to a child's own conversation opens the parent at its card.
describe("children", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcript }))());
  });

  const T0 = Date.parse("2026-11-12T10:00:00Z");

  const at = (s: number) => new Date(T0 + s * 1000).toISOString();

  let n = 0;

  const item = (role: Item["role"], kind: Item["kind"], s: number, extra: Partial<Item> = {}): Item => ({ id: `i${++n}#0`, seq: n, role, kind, ts: at(s), ...extra });

  const call = (name: string, s: number, end: number): Item[] => {
    const id = `c${n + 1}`;
    return [item("assistant", "tool_use", s, { tool_name: name, tool_use_id: id, tool_input: { command: "npm test" } }), item("user", "tool_result", end, { tool_use_id: id, text: "ok" })];
  };

  const items = (): Item[] => [
    item("user", "text", 0, { text: "Rework the login flow." }),
    ...call("Bash", 2, 3),
    ...call("Bash", 20, 21),
    item("assistant", "text", 30, { text: "The refresh now runs in the middleware." }),
    item("user", "text", 100, { text: "Have agents add the tests and check CI." }),
    ...call("Bash", 102, 103),
    ...call("Bash", 160, 161),
    item("assistant", "text", 200, { text: "Two agents are checking the change." }),
  ];

  const parent: Session = { machine_id: "m", session_id: "p", title: "Rework the login flow", cwd: "/w", status: "idle", state: "idle", agent: "claude", children: { total: 3, working: 1 } };

  const child = (sid: string, s: number, extra: Partial<Session> = {}): Session => ({ machine_id: "m", session_id: sid, title: `Task ${sid}`, cwd: "/w", status: "idle", state: "idle", agent: "codex", started_at: at(s), updated_at: at(s + 30), folded_under: "p", is_subagent: true, parent_session_id: "p", ...extra });

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 8; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  /** Until `ok` (the cards' chunk and their groups opening take a few turns on a loaded machine), at most about a second. */
  const until = async (ok: () => boolean) => {
    for (let i = 0; i < 200 && !ok(); i++) await act(async () => { await new Promise((r) => setTimeout(r, 5)); });
  };

  const cardCount = () => host.querySelectorAll("[data-child-card]").length;

  const segments = () => [...host.querySelectorAll("[data-segment]")];

  const cardsIn = (el: Element) => [...el.querySelectorAll("[data-child-card]")].map((c) => c.getAttribute("data-tool-use"));

  const openWork = async () => {
    for (const b of host.querySelectorAll<HTMLButtonElement>("[data-work-group] > button[aria-expanded='false']")) act(() => b.click());
    await flush();
  };

  beforeEach(() => {
    localStorage.clear();
    forgetExpanded();
    n = 0;
    transcript.items = items();
    transcript.hasMore = false;
    Object.assign(getState(), { loaded: true });
    upsertSession(parent);
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ items: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.unstubAllGlobals();
  });

  describe("the children's cards in the parent's chat", () => {
    it("each sits in the exchange during which it started, in the folded work, by when it started", async () => {
      upsertSession(child("k1", 10));
      upsertSession(child("k2", 150, { state: "working", status: "working" }));
      upsertSession(child("late", 9000));
      // a grandchild folded under the same session, and a row of another session's: only the first is a card here
      upsertSession(child("grand", 170, { parent_session_id: "k2" }));
      upsertSession(child("other", 50, { folded_under: "q" }));
      act(() => root.render(<ChatView mid="m" sid="p" />));
      await flush();
      // folded (super rule 2): no card until the work summary is opened
      expect(host.querySelectorAll("[data-child-card]").length).toBe(0);
      await openWork();
      await until(() => cardCount() === 4);
      const [first, second] = segments();
      expect(cardsIn(first)).toEqual(["child:k1"]);
      expect(cardsIn(second)).toEqual(["child:k2", "child:grand", "child:late"]);
      // inside the work summary, never beside it
      for (const c of host.querySelectorAll("[data-child-card]")) expect(c.closest("[data-work-detail]")).not.toBeNull();
      expect(host.querySelector('[data-tool-use="child:k2"]')?.getAttribute("data-child-card")).toBe("running");
      // the exchange's last words stay outside the summary
      expect(second.querySelector("[data-latest-text]")?.textContent).toContain("Two agents are checking the change.");
    });

    it("one that started before the loaded history shows once that history is all in", async () => {
      upsertSession(child("old", -500));
      transcript.hasMore = true;
      act(() => root.render(<ChatView mid="m" sid="p" />));
      await flush();
      await openWork();
      expect(host.querySelectorAll("[data-child-card]").length).toBe(0);
      transcript.hasMore = false;
      transcript.items = [...transcript.items];
      act(() => root.render(<ChatView mid="m" sid="p" />));
      await flush();
      await openWork();
      await until(() => cardCount() === 1);
      expect(cardsIn(segments()[0])).toEqual(["child:old"]);
    });

    it.each([
      ["claude", "p@helper", "Agent"],
      ["codex", "codex-helper", "spawn_agent"],
      ["agy", "agy-helper", "invoke_subagent"],
    ])("opens the same %s launch before and after the child row arrives", async (agent, address, tool) => {
      const use = item("assistant", "tool_use", 5, { tool_use_id: "launch", tool_name: tool,
        tool_input: { prompt: "Verify this change" }, facets: { turn_id: "turn" } });
      const receipt = item("user", "tool_result", 6, { tool_use_id: "launch",
        facets: { subagent: { id: "native", relation: "spawn", session_id: address, status: "running" } } });
      transcript.items.splice(3, 0, use, receipt);
      transcript.items.push(item("assistant", "notice", 210, {
        facets: { subagent: { id: "native", relation: "result", session_id: address, status: "completed", summary: "Done" } } }));
      transcript.items = transcript.items.map((it, i) => ({ ...it, seq: i + 1 }));
      upsertSession({ ...parent, agent });
      upsertSession(child(address, 150, { machine_id: "elsewhere", agent }));
      upsertSession(child("unrelated", 150, { folded_under: "another", agent, source_thread_id: "native" }));
      await act(async () => root.render(<ChatView mid="m" sid="p" />));
      await openWork();
      const head = () => host.querySelector<HTMLButtonElement>('[data-tool-use="launch"] button');
      await until(() => head() !== null);
      expect(cardCount()).toBe(0);
      await act(async () => head()!.click());
      const link = host.querySelector<HTMLAnchorElement>("[data-subagent-session]")!;
      expect(decodeURIComponent(link.pathname)).toBe(`/s/m/${address}`);
      await act(async () => upsertSession(child(address, 150, { agent, source_thread_id: "different" })));
      await act(async () => { followChildSession("m", address, "p"); });
      await openWork();
      expect(segments().map(cardsIn)).toEqual([[`child:${address}`], []]);
      expect(host.querySelector('[data-tool-use="launch"]')).toBeNull();
      expect(host.querySelector("[data-child-card] [data-subagent-prompt]")?.textContent).toBe("Verify this change");
    });

    it("a push for a child redraws its card, not the exchanges", async () => {
      upsertSession(child("k1", 10, { state: "working", status: "working" }));
      act(() => root.render(<ChatView mid="m" sid="p" />));
      await flush();
      await openWork();
      await until(() => cardCount() === 1);
      const before = host.querySelector("[data-segment]");
      act(() => upsertSession(child("k1", 10, { state: "unread", status: "idle", updated_at: at(70) })));
      await flush();
      expect(host.querySelector("[data-segment]")).toBe(before);
      expect(host.querySelector('[data-tool-use="child:k1"]')?.getAttribute("data-child-card")).toBe("completed");
    });
  });

  describe("the children's requests on the parent's page", () => {
    const ask: Interaction = {
      id: "ix_kid", machine_id: "m", session_id: "k1", session_title: "Write the regression tests", folded_under: "p", kind: "question",
      questions: [{ question: "Which database should the tests use?", options: [{ label: "test" }, { label: "staging" }] }], created_at: at(40),
    } as Interaction;
    const approve: Interaction = {
      id: "ix_kid2", machine_id: "m", session_id: "k2", session_title: "Check the CI config", folded_under: "p", kind: "permission", tool_name: "Bash",
      tool_input: { command: "npm run migrate -- --env test" }, created_at: at(45),
    } as Interaction;
    const own: Interaction = { id: "ix_own", machine_id: "m", session_id: "p", kind: "permission", tool_name: "Bash", tool_input: { command: "ls" }, created_at: at(30) } as Interaction;

    it("shows them with its own, oldest first, each saying which child asks", async () => {
      upsertSession(child("k1", 10, { state: "needs_you", status: "blocked" }));
      upsertSession(child("k2", 150));
      Object.assign(getState(), { interactions: [own, ask, approve, { ...ask, id: "ix_elsewhere", folded_under: "q", session_id: "k9" }] });
      act(() => root.render(<ChatView mid="m" sid="p" />));
      await flush();
      const ids = () => [...host.querySelectorAll("[data-card]")].map((c) => c.getAttribute("data-card"));
      // the slot shows the first waiting card; its "1 / 3" chip opens the rest (oldest first)
      expect(ids()).toEqual(["ix_own"]);
      const chip = host.querySelector<HTMLButtonElement>("[data-chat-cards-position]")!;
      expect(chip.textContent).toBe("1 / 3");
      act(() => chip.click());
      expect(ids()).toEqual(["ix_own", "ix_kid", "ix_kid2"]);
      const from = (id: string) => host.querySelector(`[data-card="${id}"] [data-permission-from]`)?.textContent;
      expect(from("ix_kid")).toBe("来自子 Agent · Write the regression tests");
      expect(from("ix_kid2")).toBe("来自子 Agent · Check the CI config");
      expect(from("ix_own")).toBeUndefined();
      // answerable here: the child's row says it may be approved
      expect(host.querySelector<HTMLFieldSetElement>('[data-card="ix_kid2"] fieldset')?.disabled).toBe(false);
      // never inside the work summary
      expect(host.querySelector('[data-card="ix_kid"]')?.closest("[data-work-detail]")).toBeNull();
    });
  });

  describe("a link to a child's own conversation", () => {
    it("opens the parent's chat with the child's card opened, and is then done", async () => {
      upsertSession(child("k2", 150));
      let asked: string | undefined;
      function Probe() {
        asked = useSubagentLink("m", "p");
        return null;
      }
      act(() => void followChildSession("m", "k2", "p"));
      act(() => root.render(<><Probe /><ChatView mid="m" sid="p" /></>));
      await until(() => Boolean(host.querySelector('[data-tool-use="child:k2"] button[aria-expanded="true"]')));
      expect(asked).toBeUndefined();
      const card = host.querySelector('[data-tool-use="child:k2"]');
      expect(card).not.toBeNull();
      expect(card?.querySelector("button")?.getAttribute("aria-expanded")).toBe("true");
    });

    it("keeps a parent@agent link until its folded child row arrives", async () => {
      Object.assign(getState(), { loaded: false });
      followSubagentLink("m", "p@helper");
      await act(async () => root.render(<ChatView mid="m" sid="p" />));
      await act(async () => upsertSession(child("p@helper", 150, { agent: "claude" })));
      await flush();
      expect(host.querySelector('[data-tool-use="child:p@helper"] button')?.getAttribute("aria-expanded")).toBe("true");
    });

    it("a child that is not this session's: just the chat", async () => {
      let asked: string | undefined;
      function Probe() {
        asked = useSubagentLink("m", "p");
        return null;
      }
      act(() => void followChildSession("m", "gone", "p"));
      act(() => root.render(<><Probe /><ChatView mid="m" sid="p" /></>));
      await flush();
      expect(asked).toBeUndefined();
      expect(host.querySelectorAll("[data-child-card]").length).toBe(0);
    });
  });
});

// Day separators in the Agent transcript (#8160): one divider at the first message of each new calendar day, with
// day-only keys so an older page inserted above and a message arriving across midnight neither move nor duplicate a
// divider. The chat-start center line and the engine/model dividers are separate.
describe("day dividers", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcript }))());
  });

  // Local calendar times: the divider keys are local YYYY-MM-DD, so the fixtures stay independent of the test zone.
  const at = (dayOffset: number, h: number, m = 0) => {
    const d = new Date();
    d.setDate(d.getDate() + dayOffset);
    d.setHours(h, m, 0, 0);
    return d.toISOString();
  };

  const dayKey = (dayOffset: number) => new Date(Date.parse(at(dayOffset, 9))).toLocaleDateString("sv");

  let seq = 0;

  const pair = (dayOffset: number, h: number, word: string): Item[] => {
    const n = ++seq;
    return [
      { id: `u${n}#0`, seq: n * 2 - 1, role: "user", kind: "text", text: `${word}-q`, ts: at(dayOffset, h) },
      { id: `a${n}#0`, seq: n * 2, role: "assistant", kind: "text", text: `${word}-a`, ts: at(dayOffset, h, 30) },
    ];
  };

  let host: HTMLDivElement;

  let root: Root;

  const render = () => act(() => root.render(<ChatView mid="m" sid="s1" />));

  const dividerIds = () => [...host.querySelectorAll("[data-day-divider]")].map((el) => el.getAttribute("data-day-divider"));

  /** The transcript's reading order: user bubbles, replies and the day dividers between them. */
  const reading = () =>
    [...host.querySelectorAll("[data-bubble-text], [data-answer], [data-day-divider]")].map((el) =>
      el.hasAttribute("data-day-divider") ? `— ${el.getAttribute("data-day-divider")}` : (el.textContent ?? "").trim(),
    );

  beforeEach(() => {
    // Pin a midday clock: the "today" fixtures use fixed hours, and withDayDividers hides lines dated after now; without
    // this the suite flakes in the first minute after midnight (the future-clock guard would hide today's divider).
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 10, 15, 12, 0, 0));
    localStorage.clear();
    forgetExpanded();
    seq = 0;
    transcript.items = [];
    transcript.loading = false;
    transcript.hasMore = false;
    Object.assign(getState(), { loaded: true });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ items: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    upsertSession({ machine_id: "m", session_id: "s1", title: "Multi-day", cwd: "/w", status: "idle", state: "idle", agent: "claude" } as Session);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  describe("day separators in the Agent transcript", () => {
    it("shows exactly one divider per boundary across four days, labelled full date, yesterday and today", async () => {
      transcript.items = [...pair(-3, 9, "old"), ...pair(-2, 9, "older"), ...pair(-1, 9, "yesterday"), ...pair(0, 9, "today")];
      await render();
      expect(dividerIds()).toEqual([`day-${dayKey(-2)}`, `day-${dayKey(-1)}`, `day-${dayKey(0)}`]);
      const labels = [...host.querySelectorAll("[data-day-divider]")].map((el) => el.textContent ?? "");
      expect(labels[0]).toMatch(/月.*日/); // the full date, not the Today/Yesterday wording
      expect(labels[0].startsWith("今天") || labels[0].startsWith("昨天")).toBe(false);
      expect(labels[1].startsWith("昨天")).toBe(true);
      expect(labels[2].startsWith("今天")).toBe(true);
      // each divider stands immediately before the first message of its day, after the previous day's reply
      const order = reading();
      expect(order.indexOf(`— day-${dayKey(-1)}`)).toBe(order.indexOf("yesterday-q") - 1);
      expect(order.indexOf(`— day-${dayKey(0)}`)).toBe(order.indexOf("today-q") - 1);
      expect(order.indexOf("older-a")).toBeLessThan(order.indexOf(`— day-${dayKey(-1)}`));
      // the chat-start center line is still there once, separate from the dividers (this session names its project)
      expect(host.textContent?.match(/在 w 开始/g)).toHaveLength(1);
      expect(host.querySelector("[data-engine-switch]")).toBeNull();
    });

    it("inserts the older day's divider when an earlier page loads, without shifting or duplicating existing ones", async () => {
      transcript.items = [...pair(-1, 9, "yesterday"), ...pair(0, 9, "today")];
      await render();
      const before = dividerIds();
      expect(before).toEqual([`day-${dayKey(0)}`]);
      // the older page arrives above the lines already on screen
      transcript.items = [...pair(-3, 9, "old"), ...pair(-2, 9, "older"), ...transcript.items];
      await render();
      const after = dividerIds();
      expect(after).toEqual([`day-${dayKey(-2)}`, `day-${dayKey(-1)}`, `day-${dayKey(0)}`]);
      expect(new Set(after).size).toBe(after.length);
      for (const id of before) expect(after.filter((x) => x === id)).toEqual([id]); // stable, still once
    });

    it("adds a divider once when a message arrives across midnight, and keeps it stable on re-render", async () => {
      transcript.items = [
        { id: "u1#0", seq: 1, role: "user", kind: "text", text: "night-q", ts: at(-1, 23, 50) },
        { id: "a1#0", seq: 2, role: "assistant", kind: "text", text: "night-a", ts: at(-1, 23, 55) },
      ];
      await render();
      expect(dividerIds()).toEqual([]);
      // the next exchange lands after midnight, on the new day
      transcript.items = [...transcript.items,
        { id: "u2#0", seq: 3, role: "user", kind: "text", text: "morning-q", ts: at(0, 0, 10) },
        { id: "a2#0", seq: 4, role: "assistant", kind: "text", text: "morning-a", ts: at(0, 0, 15) },
      ];
      await render();
      expect(dividerIds()).toEqual([`day-${dayKey(0)}`]);
      const order = reading();
      expect(order.indexOf(`— day-${dayKey(0)}`)).toBeLessThan(order.indexOf("morning-q"));
      // a re-render with the same lines flashes no second divider and keeps the same key
      await render();
      expect(dividerIds()).toEqual([`day-${dayKey(0)}`]);
    });

    it("draws no divider for a transcript that stays on one day", async () => {
      transcript.items = [...pair(0, 8, "early"), ...pair(0, 14, "noon"), ...pair(0, 23, "late")];
      await render();
      expect(dividerIds()).toEqual([]);
      expect(reading()).toEqual(["early-q", "early-a", "noon-q", "noon-a", "late-q", "late-a"]);
    });
  });
});

// An earlier stretch waits for a fresh gesture before retrying a failed page.
describe("engine switch retry", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcript }))());
  });

  const T0 = Date.parse("2026-11-12T09:00:00Z");

  const at = (m: number) => new Date(T0 + m * 60_000).toISOString();

  const user = (sid: string, seq: number, m: number, text: string): Item => ({ id: `${sid}u${seq}#0`, seq, role: "user", kind: "text", text, ts: at(m) });

  const handoff = '<persona-context kind="engine-switch" title="Handoff" from="claude" to="codex">\nWhat happened so far.\n</persona-context>\n\n';

  let host: HTMLDivElement;

  let root: Root;

  let asks = 0;

  const tick = async (ms: number) => {
    for (let i = 0; i < 10; i++) await act(async () => { await vi.advanceTimersByTimeAsync(ms / 10); });
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    localStorage.clear();
    asks = 0;
    Object.assign(getState(), { loaded: true });
    upsertSession({ machine_id: "m", session_id: "b", title: "Login page", cwd: "/w", status: "idle", state: "idle", agent: "codex", engine_history: [{ session_id: "a", agent: "claude", until: at(10) }] });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
      if (url.includes("/sessions/m/a/items?")) {
        // the first ask fails, the next one gets A's stretch
        return ++asks === 1 ? json({ error: "the node did not answer" }, 502) : json({ items: [user("a", 1, 1, "Build a login page.")], has_more: false });
      }
      return json({ items: [] });
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("a failed earlier page", () => {
    it("can retry after backoff on a new upward gesture", async () => {
      Object.assign(transcript, { items: [], loading: true, hasMore: false });
      act(() => root.render(<ChatView mid="m" sid="b" />));
      Object.assign(transcript, { loading: false, items: [user("b", 1, 11, `${handoff}Now add the tests.`)] });
      act(() => root.render(<ChatView mid="m" sid="b" />));
      await act(async () => { await vi.dynamicImportSettled(); });
      const scroller = host.querySelector("[data-chat-scroll]")!;
      const scrollUp = () => act(() => scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true })));
      await tick(200);
      expect(asks).toBe(0);
      scrollUp();
      await tick(100);
      expect(asks).toBe(1);
      expect(host.querySelector("[data-engine-stretch-error]")).not.toBeNull();
      // still waiting: nothing asked again
      await tick(2_500);
      expect(asks).toBe(1);
      await tick(500);
      expect(asks).toBe(1);
      scrollUp();
      await tick(100);
      expect(asks).toBe(2);
      expect(host.querySelector("[data-engine-stretch='a']")?.textContent).toContain("Build a login page.");
      expect(host.querySelector("[data-engine-stretch-error]")).toBeNull();
    });
  });
});

// A conversation that moved between Claude Code and Codex (#5054): the live row names the sessions that ran it before
// (engine_history), and its chat reads them in order above its own, as one conversation. They load only once the live
// transcript has no older page, read only; each later stretch opens with its switch divider.
describe("engine switch", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcriptEngineSwitch }))());
  });

  const T0 = Date.parse("2026-11-12T09:00:00Z");

  const at = (m: number) => new Date(T0 + m * 60_000).toISOString();

  const block = (from: string, to: string, resumed = false) =>
    `<persona-context kind="engine-switch" title="Handoff" from="${from}" to="${to}" model="${to === "codex" ? "gpt-5.5" : "claude-opus-5-5"}"${resumed ? ' resumed="1"' : ""}>\nWhat happened so far.\n</persona-context>\n\n`;

  const user = (sid: string, seq: number, m: number, text: string): Item => ({ id: `${sid}u${seq}#0`, seq, role: "user", kind: "text", text, ts: at(m) });

  const said = (sid: string, seq: number, m: number, text: string): Item => ({ id: `${sid}a${seq}#0`, seq, role: "assistant", kind: "text", text, ts: at(m) });

  const row = (sid: string, extra: Partial<Session> = {}): Session => ({ machine_id: "m", session_id: sid, title: "Login page", cwd: "/w", status: "idle", state: "idle", ...extra });

  /** What the hub answers for another session's items, by session id: a page of the given items. */
  let pages: Record<string, Item[]> = {};

  let asked: string[] = [];

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 10; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  /** Until `ok` (the stretches' module loads with the chat; a loaded machine takes a few turns), at most about a second. */
  const until = async (ok: () => boolean) => {
    for (let i = 0; i < 200 && !ok(); i++) await act(async () => { await new Promise((r) => setTimeout(r, 5)); });
  };

  /** Opens the chat as a page does: the transcript loading, then its first page in (the chat lands at the end first). */
  async function open(sid: string, items: Item[]) {
    Object.assign(transcriptEngineSwitch, { items: [], loading: true });
    act(() => root.render(<ChatView mid="m" sid={sid} />));
    Object.assign(transcriptEngineSwitch, { items, loading: false });
    act(() => root.render(<ChatView mid="m" sid={sid} />));
    await act(async () => { await vi.dynamicImportSettled(); });
    await flush();
  }

  /** The chat's words in the order drawn: user bubbles, replies and switch dividers. */
  const scrollUp = () => act(() => {
    host.querySelector("[data-chat-scroll]")!.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true }));
  });

  const reading = () =>
    [...host.querySelectorAll("[data-bubble-text], [data-answer], [data-engine-switch]")].map((el) =>
      el.hasAttribute("data-engine-switch") ? `⇄ ${el.getAttribute("data-engine-switch")}` : (el.textContent ?? "").trim(),
    );

  beforeEach(() => {
    localStorage.clear();
    forgetExpanded();
    pages = {};
    asked = [];
    transcriptEngineSwitch.items = [];
    transcriptEngineSwitch.loading = false;
    transcriptEngineSwitch.hasMore = false;
    transcriptEngineSwitch.loadEarlier = async () => undefined;
    transcriptEngineSwitch.earlierPage = undefined;
    Object.assign(getState(), { loaded: true });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      const m = /\/sessions\/m\/([^/]+)\/items\?/.exec(url);
      if (m && pages[m[1]]) {
        asked.push(`${m[1]}${url.includes("before_seq") ? " older" : ""}`);
        return new Response(JSON.stringify({ items: pages[m[1]], has_more: false }), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  describe("a conversation across engines", () => {
    it("A → B: reads A's stretch, then the divider and B's, once B has no older page", async () => {
      upsertSession(row("b", { agent: "codex", engine_history: [{ session_id: "a", agent: "claude", until: at(10) }] }));
      pages.a = [user("a", 1, 1, "Build a login page."), said("a", 2, 2, "The login page is in.")];
      let older = 0;
      transcriptEngineSwitch.hasMore = true;
      transcriptEngineSwitch.loadEarlier = async () => { older++; return undefined; };
      await open("b", [user("b", 1, 11, `${block("claude", "codex")}Now add the tests.`), said("b", 2, 12, "Tests added.")]);
      // B still has older pages: they come first, and nothing of A is asked for
      expect(older).toBe(0);
      scrollUp();
      expect(older).toBe(1);
      expect(asked).toEqual([]);
      expect(reading()).toEqual(["⇄ summary", "Now add the tests.", "Tests added."]);
      // The next upward gesture reads A once B reaches its start.
      transcriptEngineSwitch.hasMore = false;
      act(() => root.render(<ChatView mid="m" sid="b" />));
      scrollUp();
      await until(() => host.querySelector("[data-engine-stretch='a']") !== null);
      expect(asked).toEqual(["a"]);
      expect(reading()).toEqual(["Build a login page.", "The login page is in.", "⇄ summary", "Now add the tests.", "Tests added."]);
      expect(host.querySelector("[data-engine-stretch='a']")).not.toBeNull();
      // the block is no context chip, and the bubble keeps the user's words only
      expect(host.textContent).not.toContain("What happened so far.");
      expect(host.textContent).not.toContain("Handoff");
      const jump = host.querySelector<HTMLButtonElement>("[data-jump-pill]");
      expect(jump).not.toBeNull();
      act(() => jump!.click());
      expect(host.querySelector("[data-engine-stretch='a']")).toBeNull();
    });

    it("A → B → A: A's first stretch, B's, then A's own again, each later one after its divider", async () => {
      upsertSession(row("a", { agent: "claude", engine_history: [{ session_id: "a", agent: "claude", until: at(10) }, { session_id: "b", agent: "codex", until: at(20) }] }));
      pages.b = [user("b", 1, 11, `${block("claude", "codex")}Now add the tests.`), said("b", 2, 12, "Tests added.")];
      await open("a", [
        user("a", 1, 1, "Build a login page."), said("a", 2, 2, "The login page is in."),
        user("a", 3, 21, `${block("codex", "claude", true)}Review the tests.`), said("a", 4, 22, "They look right."),
      ]);
      scrollUp();
      await until(() => host.querySelector("[data-engine-stretch='a']") !== null);
      expect(asked).toEqual(["b"]);
      expect(reading()).toEqual(["Build a login page.", "The login page is in.", "⇄ summary", "Now add the tests.", "Tests added.", "⇄ resumed", "Review the tests.", "They look right."]);
      expect([...host.querySelectorAll("[data-engine-stretch]")].map((el) => el.getAttribute("data-engine-stretch"))).toEqual(["a", "b"]);
    });

    it("anchors an older A page when it renders above B without changing the live A front", async () => {
      upsertSession(row("a", { agent: "claude", engine_history: [
        { session_id: "a", agent: "claude", until: at(10) }, { session_id: "b", agent: "codex", until: at(20) },
      ] }));
      pages.b = [user("b", 1, 11, "Now add the tests."), said("b", 2, 12, "Tests added.")];
      let baseHeight = 800;
      const height = () => baseHeight + (host.querySelector("[data-engine-stretch='a'] [data-line*='au1']") ? 550 : 0);
      const firstPage = [user("a", 3, 3, "Build a login page."), user("a", 10, 21, "Review the tests.")];
      await open("a", firstPage);
      scrollUp();
      await until(() => host.querySelector("[data-engine-stretch='a']") !== null);
      expect(reading()).toContain("Build a login page.");
      const scroller = host.querySelector<HTMLElement>("[data-chat-scroll]")!;
      baseHeight = 1300;
      Object.defineProperties(scroller, {
        scrollHeight: { get: height },
        clientHeight: { value: 800 },
        scrollTop: { value: 250, writable: true },
      });
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        // the row being read starts where the older one, once drawn, ends
        const start = this === scroller ? 0 : (this.closest("[data-line*='au1']") ? 250 : height() - 1300 + 250) - scroller.scrollTop;
        return new DOMRect(0, start, 800, 100);
      });
      // Leave following before the old page starts, like a reader scrolling away from the newest messages.
      act(() => scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, bubbles: true })));
      scroller.scrollTop = 250;
      act(() => { scroller.dispatchEvent(new Event("scroll")); });

      let release!: (page: symbol) => void;
      const pending = new Promise<symbol>((resolve) => { release = resolve; });
      const loadEarlier = vi.fn(() => pending);
      Object.assign(transcriptEngineSwitch, { hasMore: true, loadEarlier });
      act(() => root.render(<ChatView mid="m" sid="a" />));
      await flush();
      scrollUp();
      expect(loadEarlier).toHaveBeenCalledOnce();

      const page = Symbol();
      await act(async () => { release(page); });
      // These older rows belong to A's first stretch, not the live stretch.
      Object.assign(transcriptEngineSwitch, { items: [user("a", 1, 1, "Start with the login form."), ...firstPage], earlierPage: page, hasMore: false });
      act(() => root.render(<ChatView mid="m" sid="a" />));
      expect(reading()).toContain("Start with the login form.");
      expect(scroller.scrollTop).toBe(800);
    });

    it("keeps A's early stretch back until B's is in, so nothing moves in between what is on screen", async () => {
      upsertSession(row("a", { agent: "claude", engine_history: [{ session_id: "a", agent: "claude", until: at(10) }, { session_id: "b", agent: "codex", until: at(20) }] }));
      // no page for b: it stays empty, as a stretch still loading does
      let hold: () => void = () => {};
      pages.b = [];
      vi.mocked(fetch).mockImplementation(() => new Promise((resolve) => { hold = () => resolve(new Response(JSON.stringify({ items: [] }), { status: 200 })); }));
      await open("a", [user("a", 1, 1, "Build a login page."), user("a", 3, 21, `${block("codex", "claude", true)}Review the tests.`)]);
      expect(reading()).toEqual(["⇄ resumed", "Review the tests."]);
      hold();
    });

    it("offers nothing that writes on an earlier stretch's messages", async () => {
      upsertSession(row("b", { agent: "codex", engine_history: [{ session_id: "a", agent: "claude", until: at(10) }] }));
      pages.a = [user("a", 1, 1, "Build a login page."), said("a", 2, 2, "The login page is in.")];
      await open("b", [user("b", 1, 11, `${block("claude", "codex")}Now add the tests.`), said("b", 2, 12, "Tests added.")]);
      scrollUp();
      await until(() => host.querySelector("[data-engine-stretch='a']") !== null);
      const earlier = host.querySelector("[data-engine-stretch='a']")!;
      const live = [...host.querySelectorAll("[data-user-bubble]")].find((el) => !earlier.contains(el))!;
      const labels = (el: Element) => [...el.querySelectorAll("button[aria-label]")].map((b) => b.getAttribute("aria-label"));
      expect(labels(live)).toContain("引用");
      expect(labels(earlier)).toContain("复制消息");
      expect(labels(earlier)).not.toContain("引用");
      expect(labels(earlier)).not.toContain("改后重发");
    });

    it("omits content-visibility (.seg-cv) inside a windowed earlier stretch past WINDOW_MIN_ROWS", async () => {
      upsertSession(row("b", { agent: "codex", engine_history: [{ session_id: "a", agent: "claude", until: at(100) }] }));
      pages.a = Array.from({ length: 30 }, (_, i) => [
        user("a", i * 2 + 1, i + 1, `Turn ${i + 1}`),
        said("a", i * 2 + 2, i + 1, `Reply ${i + 1}`),
      ]).flat();
      await open("b", [user("b", 1, 101, `${block("claude", "codex")}Continue.`), said("b", 2, 102, "Continued.")]);
      scrollUp();
      await until(() => host.querySelector("[data-engine-stretch='a']") !== null);
      const earlier = host.querySelector("[data-engine-stretch='a']")!;
      expect(earlier.querySelector('[data-transcript-window="lines"]')).not.toBeNull();
      expect(earlier.querySelector(".seg-cv")).toBeNull();
    });

    it("is the chat as it was for a conversation that never switched", async () => {
      upsertSession(row("b", { agent: "codex" }));
      await open("b", [user("b", 1, 11, "Hello."), said("b", 2, 12, "Hi.")]);
      expect(reading()).toEqual(["Hello.", "Hi."]);
      expect(asked).toEqual([]);
      expect(host.querySelector("[data-engine-stretch]")).toBeNull();
    });
  });
});
