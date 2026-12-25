// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { InteractionCard, PendingCards } from "./Interactions";
import { setToken } from "../../lib/api";
import { SESSIONS_HIERARCHY_FEATURE } from "../../lib/child-sessions";
import { answerBlock } from "../../lib/format";
import { SESSIONS_LOOKUP_FEATURE } from "../../lib/runtime-list";
import { SESSIONS_LIST_FEATURE } from "../../lib/session-list";
import { getState, rememberSessionRow, reset, upsertSession } from "../../lib/store";
import { useChildSessions } from "../../lib/use-child-sessions";
import { t } from "../../i18n";
import type { Interaction, Session } from "../../lib/types";
import { resetChatTapGuardForTest } from "./card-tap-guard";
import { cutBelow } from "./card-cut";
import { TrayCard } from "./interaction-card-context";
import { loadPages } from "../../lib/lazy-page";
import { isolateBlock, patched } from "../../test-support/shared-suite";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const cutStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
// Each card's observer (its end mark and its title), driven by the test through `say`; `options` is what it was made with.
type Watcher = { els: Element[]; call: (entries: unknown[]) => void; options?: IntersectionObserverInit };
const io = vi.hoisted(() => ({ watchers: [] as Watcher[] }));
vi.hoisted(() => {
  cutStubs.IntersectionObserver = class {
    private me: Watcher;
    constructor(call: (entries: unknown[]) => void, options?: IntersectionObserverInit) {
      this.me = { els: [], call, options };
      io.watchers.push(this.me);
    }
    observe(el: Element) { this.me.els.push(el); }
    unobserve() {}
    disconnect() { io.watchers = io.watchers.filter((w) => w !== this.me); }
    takeRecords() { return []; }
  };
});
await loadPages();
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A card this page can't answer says why (#7497), as iOS (#6868) and Android do: a Codex thread Persona hasn't joined
// offers Live link, which makes the card answerable; any other session says to answer on the computer. An answerable
// card has no line, and neither has a manager work card, whose local defer and dismiss still work. A paging hub's
// refresh() never reads an off-page session or a child its parent's chat holds: Live link reads that row itself.
describe("blocked", () => {
  isolateBlock();

  const question = { id: "q_1", machine_id: "m", session_id: "s", kind: "question", questions: [{ question: "Which one?", options: [{ label: "A", description: "" }, { label: "B", description: "" }] }] } as Interaction;

  const row = (capabilities?: Session["capabilities"], source_kind?: string) => ({ machine_id: "m", session_id: "s", title: "Demo", state: "needs_you", source_kind, capabilities }) as Session;

  const unjoinedCaps = { read: true, send: true, approve: false, attach: true };

  const linkedCaps = { read: true, send: true, approve: true, attach: false };

  const unjoined = row(unjoinedCaps, "codex_app_server");

  const subagent = row({ read: true, send: false, approve: false, attach: false }, "codex_app_server");

  describe("answerBlock", () => {
    it("is null for a card the page can answer, a sessionless one included", () => {
      expect(answerBlock(question, row())).toBeNull();
      expect(answerBlock(question, row({ read: true, approve: true }, "runtime"))).toBeNull();
      expect(answerBlock({ session_id: "" }, undefined)).toBeNull();
    });
    it("offers attach only where the session can be linked live, else the computer", () => {
      expect(answerBlock(question, unjoined)).toBe("attach");
      expect(answerBlock(question, { ...unjoined, attached: true })).toBe("computer");
      expect(answerBlock(question, subagent)).toBe("computer");
      expect(answerBlock(question, undefined)).toBe("computer");
    });
  });

  // A hub with session m/s, a Codex thread its node joins on POST …/attach, after which it can approve. `parent`: s is
  // folded under p. A paging hub's Agents list (the bounded root page) never holds s.
  let linked = false;

  let attached: string[] = [];

  function hub(parent?: string) {
    const full = () => ({ ...row(linked ? linkedCaps : unjoinedCaps, "codex_app_server"), cwd: "/w", status: "idle", folded_under: parent });
    const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
    const page = (sessions: unknown[]) => ({ sessions, remove: [], has_more: false, revision: "r1", total: sessions.length });
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      const u = new URL(url, "http://x");
      const q = u.searchParams;
      if (init?.method === "POST" && u.pathname.endsWith("/attach")) {
        attached.push(u.pathname);
        linked = true;
        return json({ ok: true });
      }
      if (u.pathname.endsWith("/interactions")) return json({ interactions: getState().interactions });
      if (u.pathname.endsWith("/machines")) return json({ machines: [] });
      if (!u.pathname.endsWith("/sessions")) return json({});
      // a hub that pushes every row answers a plain read with all of them
      if (!q.has("summary")) return json({ sessions: [full()] });
      if (q.get("counts") === "1") return json({ total: 0, machine: {}, project: {}, group: {}, state: {}, revision: "r1" });
      if (q.get("session_id") === "s") return json(page([q.get("summary") === "0" ? full() : { ...full(), waiting: false }]));
      if (q.get("parent_session_id") === parent) return json(page([{ ...full(), waiting: false }]));
      return json(page([]));
    }));
  }

  let host: HTMLDivElement;

  let root: Root;

  const line = () => host.querySelector<HTMLElement>("[data-card-blocked]");

  const option = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("[data-card] button")].find((b) => b.textContent?.includes(label))!;

  const locked = (b: HTMLButtonElement) => b.disabled || !!b.closest("fieldset[disabled]");

  // Waits until `check` holds: the lazy line, a hub read and a reread take as many turns as they take. Every wait is its own
  // act, so what resolves meanwhile (the line's chunk included) lands in one and is rendered before the next check; one act
  // around the whole wait would hold Suspense's retry until it ended. Bounded, so a change that never comes fails here.
  const until = async (check: () => void, timeout = 3000) => {
    const end = Date.now() + timeout;
    for (;;) {
      await act(() => new Promise((r) => setTimeout(r, 10)));
      try {
        return check();
      } catch (e) {
        if (Date.now() > end) throw e;
      }
    }
  };

  const render = (ui: ReactNode) => act(async () => root.render(ui));

  // A blocked card: its line is its own chunk (lazyPage), so wait for the line itself, not a number of turns.
  const renderBlocked = async (ui: ReactNode) => {
    await render(ui);
    await until(() => expect(line()).not.toBeNull());
  };

  const liveLink = async () => {
    const link = [...line()!.querySelectorAll("button")].find((b) => b.textContent === t("chat-chatview.attach"))!;
    expect(link.disabled).toBe(false);
    await act(async () => link.click());
    await until(() => expect(attached).toHaveLength(1));
  };

  // Linked: the session's new row reaches the card, which answers, and the line goes.
  const answersOnceLinked = () => until(() => {
    expect(line()).toBeNull();
    expect(locked(option("A"))).toBe(false);
  });

  // the module once, as the page has it from its idle preload: a render then waits only for lazyPage's own load
  beforeAll(async () => {
    await import("./CardBlockedLine");
  });

  beforeEach(() => {
    setToken("tok");
    linked = false;
    attached = [];
    Object.assign(getState(), { interactions: [question], answered: {} });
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

  describe("a card the page can't answer", () => {
    it("an unjoined thread's card says linking answers it here, and Live link makes it answerable", async () => {
      hub();
      upsertSession(unjoined);
      await renderBlocked(<InteractionCard ix={question} />);
      expect(locked(option("A"))).toBe(true);
      expect(line()?.dataset.cardBlocked).toBe("attach");
      expect(line()?.textContent).toContain(t("chat-cardblocked.attach"));
      await liveLink();
      await answersOnceLinked();
      expect(attached).toEqual([expect.stringMatching(/\/sessions\/m\/s\/attach$/)]);
    });

    it("a subagent its parent drives says to answer on the computer, with no Live link", async () => {
      upsertSession(subagent);
      await renderBlocked(<InteractionCard ix={question} />);
      expect(locked(option("A"))).toBe(true);
      expect(line()?.textContent).toBe(t("chat-cardblocked.computer"));
      expect(line()?.querySelector("button")).toBeNull();
    });

    it("an answerable card is as before: no line", async () => {
      upsertSession(row());
      await render(<InteractionCard ix={question} />);
      expect(locked(option("A"))).toBe(false);
      expect(line()).toBeNull();
    });
  });

  describe("Live link on a paging hub", () => {
    beforeEach(() => {
      Object.assign(getState(), { loaded: true, features: [SESSIONS_LIST_FEATURE, SESSIONS_LOOKUP_FEATURE, SESSIONS_HIERARCHY_FEATURE] });
    });

    it("an off-page session's card answers once linked: its exact lookup reads the new row", async () => {
      hub();
      // what the card's exact summary lookup put among the row hints; the Agents list's page doesn't hold it
      rememberSessionRow({ ...unjoined, waiting: false });
      await renderBlocked(<InteractionCard ix={question} />);
      expect(line()?.dataset.cardBlocked).toBe("attach");
      await liveLink();
      await answersOnceLinked();
      expect(attached).toEqual([expect.stringMatching(/\/sessions\/m\/s\/attach$/)]);
    });

    it("a child's card on its parent's page answers once linked: the parent's held children are read again", async () => {
      hub("p");
      const kid = { ...question, folded_under: "p" } as Interaction;
      Object.assign(getState(), { interactions: [kid] });
      function Parent() {
        useChildSessions("m", "p", true);
        return <InteractionCard ix={kid} />;
      }
      await renderBlocked(<Parent />);
      expect(locked(option("A"))).toBe(true);
      expect(line()?.dataset.cardBlocked).toBe("attach");
      await liveLink();
      await answersOnceLinked();
      expect(attached).toEqual([expect.stringMatching(/\/sessions\/m\/s\/attach$/)]);
    });
  });
});

// A waiting card taller than the room left for it in the dock keeps its answers in view at the box's bottom edge, while
// what they answer is out of view above them (audit item 10): the answer row then says what it answers (the card's title
// and its command), a click on that brings the whole card into view, and the stack's first card says how many it holds.
describe("cut", () => {
  isolateBlock();

  beforeAll(() => patched(globalThis, "IntersectionObserver", () => {
    (globalThis as unknown as Record<string, unknown>).IntersectionObserver = cutStubs.IntersectionObserver;
  }));

  const question = { id: "q_1", machine_id: "m", session_id: "s", kind: "question", questions: [{ question: "Which test framework?", options: [{ label: "Swift Testing" }, { label: "XCTest" }] }] } as Interaction;

  const permission = { id: "p_1", machine_id: "m", session_id: "s", kind: "permission", tool_name: "Bash", tool_input: { command: "swift test" } } as Interaction;

  let host: HTMLDivElement;

  let root: Root;

  const card = (id: string) => host.querySelector(`[data-card="${id}"]`)!;

  const watcher = (id: string) => io.watchers.find((w) => w.options?.rootMargin !== undefined && card(id).contains(w.els[0]))!;

  /** The card's end out of view below its answer row (`below`) or not; its title wholly in view (`title`, the default) or not. */
  const say = (id: string, below: boolean, title = true) => act(() => {
    const [end, head] = watcher(id).els;
    watcher(id).call([
      { target: end, isIntersecting: !below, intersectionRatio: below ? 0 : 1, boundingClientRect: { top: below ? 900 : 300 }, rootBounds: { bottom: 700 } },
      { target: head, isIntersecting: title, intersectionRatio: title ? 1 : 0, boundingClientRect: { top: 200 }, rootBounds: { bottom: 700 } },
    ]);
  });

  /** Opens every waiting card, as a tap on the first one's "2 / 6" does (the stack folds to that first card otherwise). */
  const openAll = () => act(() => host.querySelector<HTMLButtonElement>("[data-chat-cards-position]")!.click());

  const draw = (cards: Interaction[], narrow = false) => act(() => root.render(<PendingCards interactions={cards} answered={[]} narrow={narrow} keyboard={false} onDismissKeyboard={() => {}} />));

  beforeEach(() => {
    resetChatTapGuardForTest();
    io.watchers = [];
    upsertSession({ machine_id: "m", session_id: "s", title: "Demo", state: "needs_you" } as Session);
    Object.assign(getState(), { interactions: [question, permission], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
    reset();
  });

  describe("a waiting card cut off below the dock's box", () => {
    it("is told apart from one in view or above it", () => {
      expect(cutBelow(false, { top: 720 }, 700)).toBe(true);
      expect(cutBelow(true, { top: 680 }, 700)).toBe(false);
      expect(cutBelow(false, { top: 40 }, 700)).toBe(false); // scrolled up past it: its row is not at the bottom edge
    });

    it("shows the clipped request until its answer row brings the card back into view and focuses it", () => {
      draw([question, permission]);
      openAll();
      expect(host.querySelector("[data-card-answers]")).toBeNull();
      say("p_1", true);
      const line = card("p_1").querySelector<HTMLButtonElement>("[data-card-answers]")!;
      expect(line.closest("[data-card-actions]")).not.toBeNull();
      expect(line.textContent).toBe(`${t("chat-interactions.permission_title", { tool: "Bash" })} · swift test`);
      // a pointer reads the whole of it, however much the line truncates
      expect(line.title).toBe(line.textContent);
      expect(line.getAttribute("aria-label")).toBe(`${t("chat-interactions.show_card")}: ${line.textContent}`);
      // beside the answers it is about, which stay as they were
      const answers = [...card("p_1").querySelectorAll("[data-card-actions] button")].map((b) => b.textContent);
      expect(answers).toEqual(expect.arrayContaining([t("chat-interactions.deny"), t("chat-interactions.allow")]));
      const scrolled = vi.fn();
      const whole = card("p_1").querySelector<HTMLElement>("[data-pending-card]")!;
      whole.scrollIntoView = scrolled;
      act(() => line.click());
      expect(scrolled).toHaveBeenCalledWith({ block: "nearest" });
      expect(document.activeElement).toBe(whole);
      say("p_1", false);
      expect(host.querySelector("[data-card-answers]")).toBeNull();
    });

    it("has the stack's first card say how many the stack holds while any is cut off once all are opened, and only then", () => {
      draw([question, permission]);
      // folded to the first card, it says where it stands instead; opened, the same chip folds them back
      say("q_1", true);
      expect(host.querySelector("[data-chat-cards-count]")).toBeNull();
      expect(card("q_1").querySelector("[data-chat-cards-position]")?.getAttribute("aria-expanded")).toBe("false");
      openAll();
      expect(card("q_1").querySelector("[data-chat-cards-position]")?.textContent).toBe(t("chat-interactions.first_only"));
      say("q_1", false);
      expect(host.querySelector("[data-chat-cards-count]")).toBeNull();
      say("p_1", true);
      const count = host.querySelector("[data-chat-cards-count]")!;
      expect(count.textContent).toBe(t("chat-interactions.pending", { count: 2 }));
      expect(card("q_1").contains(count)).toBe(true);
      say("p_1", false);
      expect(host.querySelector("[data-chat-cards-count]")).toBeNull();
      // a lone card has no stack to count
      draw([permission]);
      say("p_1", true);
      expect(host.querySelector("[data-chat-cards-count]")).toBeNull();
      expect(host.querySelector("[data-card-answers]")).not.toBeNull();
    });

    it("measures the cut above the answer row stuck at the box's bottom edge: what is under that row is out of view too", () => {
      const height = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
      Object.defineProperty(HTMLElement.prototype, "offsetHeight", { configurable: true, get(this: HTMLElement) { return this.hasAttribute("data-card-actions") ? 46 : 0; } });
      try {
        draw([permission]);
        expect(watcher("p_1").options?.rootMargin).toBe("0px 0px -46px 0px");
      } finally {
        if (height) Object.defineProperty(HTMLElement.prototype, "offsetHeight", height);
      }
    });

    it("in the tray has beside its buttons what they mean and the way back to the computer, and names the question nowhere again", () => {
      const beside = () => card("p_1").querySelector("[data-card-actions]")!, always = t("chat-interactions.always_scope_commands"), back = t("chat-interactions.hand_back");
      act(() => root.render(<TrayCard.Provider value={{ sends: "click" }}><InteractionCard ix={permission} /></TrayCard.Provider>));
      expect([...beside().querySelectorAll("button")].map((b) => b.textContent)).toEqual([t("chat-interactions.deny"), t("chat-interactions.always_allow"), t("chat-interactions.allow"), back]);
      expect([beside().textContent!.includes(always), card("p_1").textContent!.split(always)]).toEqual([true, [expect.any(String), expect.any(String)]]);
      // the tray brings it in: a movement of its own would make it higher than it is, for as long as that lasts
      const moves = () => card("p_1").querySelector<HTMLElement>("[data-pending-card]")!.style.animation;
      expect(moves()).toBe("");
      // its title never leaves the tray, however far the rest is scrolled
      say("p_1", true, false);
      expect(card("p_1").querySelector("[data-card-answers]")).toBeNull();
      // on the Agent's own page both stand where they did, under what is asked
      draw([permission]);
      expect([beside().textContent!.includes(always), beside().textContent!.includes(back), card("p_1").textContent!.includes(always), card("p_1").textContent!.includes(back)]).toEqual([false, false, true, true]);
      expect(moves()).toContain("fade-up");
    });

    it("does not repeat a question whose title is in view: only once the question is out of view as well", () => {
      // two questions: their card pages and sends from its answer row
      const paged = { ...question, questions: [...question.questions!, { question: "Which runner?", options: [{ label: "Local" }, { label: "CI" }] }] } as Interaction;
      // The delayed card also has a tap guard observing its answer buttons.
      vi.useFakeTimers();
      draw([]);
      act(() => vi.advanceTimersByTime(1100));
      draw([paged, permission]);
      openAll();
      say("q_1", true);
      expect(card("q_1").querySelector("[data-card-answers]")).toBeNull();
      // the stack still says it goes on below
      expect(host.querySelector("[data-chat-cards-count]")?.textContent).toBe(t("chat-interactions.pending", { count: 2 }));
      say("q_1", true, false);
      expect(card("q_1").querySelector("[data-card-answers]")?.textContent).toBe("Which test framework?");
      // a tool approval's line says its command, which its title does not, title in view or not
      say("p_1", true);
      expect(card("p_1").querySelector("[data-card-answers]")).not.toBeNull();
    });

    it("keeps the next card mounted, with what was typed in it, when the card above it goes", () => {
      draw([permission, question]);
      openAll();
      const next = card("q_1");
      const field = next.querySelector<HTMLInputElement>(`input[aria-label="${t("chat-interactions.custom_answer")}"]`)!;
      act(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "Quick");
        field.dispatchEvent(new Event("input", { bubbles: true }));
      });
      act(() => field.focus());
      draw([question]);
      expect(card("q_1")).toBe(next);
      expect(next.querySelector<HTMLInputElement>(`input[aria-label="${t("chat-interactions.custom_answer")}"]`)?.value).toBe("Quick");
      expect(document.activeElement).toBe(field);
    });

    it("says how many a narrow stack holds once it is opened in full, and where it stands while folded to the first", () => {
      draw([question, permission], true);
      say("q_1", true);
      // folded: the first card only, with its place in the run instead of the count
      expect(host.querySelector("[data-chat-cards-count]")).toBeNull();
      expect(card("q_1").querySelector("[data-chat-cards-position]")).not.toBeNull();
      openAll();
      say("p_1", true);
      expect(host.querySelector("[data-chat-cards-count]")?.textContent).toBe(t("chat-interactions.pending", { count: 2 }));
      expect(card("q_1").contains(host.querySelector("[data-chat-cards-count]"))).toBe(true);
    });
  });
});
