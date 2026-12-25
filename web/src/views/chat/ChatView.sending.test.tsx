// @vitest-environment jsdom
import { act, Profiler } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";
import { setQuotes } from "../../lib/drafts";
import { storedValue } from "../../lib/compatibility";
import { outboxEntry, resetOutboxClaimsForTests, resetRestoredForTests } from "../../lib/outbox";
import { initI18n, t } from "../../i18n";
import { beginMessageSend, resetMessageFeedback } from "../../lib/message-send";
import { createLiveTextSource, type LiveTextSource } from "./live-preview";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const captured = vi.hoisted(() => ({
  session: { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "idle", state: "idle" } as Session,
}));
// one transcript object for every render, as the hook keeps one
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null }));
const { ChatView } = await import("./ChatView");
const { t: tDraftRefusal } = await import("../../i18n");
const capturedNativeSend = vi.hoisted(() => ({
  session: { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", agent: "claude", pending_effort: "high" } as Session,
}));
const transcriptNativeSend = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null, firstRead: true, authoritative: true, reload: vi.fn() }));
const otherTranscript = vi.hoisted(() => ({ ...transcriptNativeSend, reload: vi.fn() }));
const { getState, setOutbox } = await import("../../lib/store");
const { navigate } = await import("../../lib/router");
await initI18n("zh-Hans");
const capturedRunningBar = vi.hoisted(() => ({
  session: { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "idle", state: "idle" } as Session,
  /** The hub names the chat as Persona's main conversation. */
  main: false,
}));
const transcriptRunningBar = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, streamEnded: false, foregroundEnded: false, preview: null as LiveTextSource | null }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
vi.mock("./useTranscript", () => swapped.mock("./useTranscript", {}, ["useTranscript"]));
vi.mock("../../lib/store", async (importOriginal) => swapped.mock("../../lib/store", await importOriginal<object>(), ["getSession","useStore"]));
vi.mock("../../lib/router", async (importOriginal) => swapped.mock("../../lib/router", await importOriginal<object>(), ["useRoute","navigate"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A send refused because the computer's input box holds unsent text (409 `input_draft`, #6409): the composer emptied
// at the send and the words wait in the chat as a failed bubble, so "Clear and send" retries that bubble and never
// leaves the same words in the web box, where Enter would send them twice. What was typed while the dialog was open
// stays in the box, and a retry that fails again keeps the words in the failed bubble.
describe("draft refusal", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcript }))());
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (importOriginal) => {
      const store = await importOriginal<typeof import("../../lib/store")>();
      return {
        ...store,
        getSession: () => captured.session,
        useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({ ...store.getState(), sessions: { hub: [captured.session] } }),
      };
    })(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), useRoute: () => ({ name: "session", mid: "hub", id: "c1" }) }))(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  const DRAFT_KEY = "draft:hub/c1";

  const TERMINAL_DRAFT = "half-typed at the computer";

  let host: HTMLDivElement;

  let root: Root;

  let fetcher: ReturnType<typeof vi.fn>;

  const flush = async () => {
    for (let i = 0; i < 4; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  const box = () => host.querySelector<HTMLTextAreaElement>("textarea")!;

  const typeInto = (text: string) =>
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
      box().dispatchEvent(new Event("input", { bubbles: true }));
    });

  const sendButton = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${tDraftRefusal("chat-composer.send")}"]`)!;

  const pressEnter = () => act(() => void box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })));

  // open, not still leaving: a closing dialog keeps its body for the exit animation
  const openDialog = () => document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]');

  const dialogOpen = () => openDialog() !== null;

  const buttonIn = (scope: ParentNode | null, label: string) => [...(scope?.querySelectorAll<HTMLButtonElement>("button") ?? [])].find((b) => b.textContent === label);

  // the dialog's button; the failed bubble in the chat offers its own (OutboxBubbles)
  const clearAndSend = () => buttonIn(openDialog(), tDraftRefusal("chat-chatview.clear_and_send"));

  const bubbleClearAndSend = () => buttonIn(host, tDraftRefusal("chat-outboxbubbles.clear_and_send"));

  const posts = () => fetcher.mock.calls.filter(([url]) => String(url).endsWith("/sessions/hub/c1/messages")).map(([, init]) => JSON.parse(String((init as RequestInit).body)));

  // past the composer's 250 ms debounce that saves what is typed
  const saved = () => act(async () => { await new Promise((r) => setTimeout(r, 300)); });

  const refused = () =>
    new Response(JSON.stringify({ error: "There is a draft in the terminal.", code: "input_draft", delivered: "none", draft: TERMINAL_DRAFT, clearable: TERMINAL_DRAFT }), { status: 409, headers: { "Content-Type": "application/json" } });

  const ok = () => new Response(JSON.stringify({ ok: true }), { status: 200, headers: { "Content-Type": "application/json" } });

  /** The hub's answers to the conversation's sends, in order; anything else answers `{}`. */
  const answering = (...replies: (() => Response)[]) =>
    fetcher.mockImplementation(async (url) => {
      if (String(url).endsWith("/sessions/hub/c1/messages")) return (replies.shift() ?? ok)();
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });

  /** Types `text`, sends it, and waits for the refusal's dialog. */
  const sendRefused = async (text: string) => {
    act(() => root.render(<ChatView mid="hub" sid="c1" />));
    await flush();
    typeInto(text);
    act(() => sendButton().click());
    await flush();
    expect(posts()).toHaveLength(1);
    expect(dialogOpen()).toBe(true);
    expect(clearAndSend()).toBeDefined();
  };

  beforeEach(() => {
    localStorage.clear();
    setQuotes("hub/c1", []);
    captured.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "idle", state: "idle", agent: "claude" } as Session;
    transcript.items = [];
    fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("Clear and send after the computer's box refused a send (input_draft, #6409)", () => {
    it.each(["dialog", "failed bubble"])("sends once from the %s, clearing the computer's draft, and leaves the web box and its saved draft empty", async (from) => {
      answering(refused, ok);
      await sendRefused("hello");
      // the refused words wait in the chat, not in the box
      expect(box().value).toBe("");
      expect(storedValue(DRAFT_KEY)).toBeNull();
      expect(bubbleClearAndSend()).toBeDefined();

      if (from === "failed bubble") {
        // "Not now" first: the bubble's own button is what is left
        await act(async () => buttonIn(openDialog(), tDraftRefusal("chat-chatview.not_now"))!.click());
        await flush();
        expect(dialogOpen()).toBe(false);
        await act(async () => bubbleClearAndSend()!.click());
      } else await act(async () => clearAndSend()!.click());
      await flush();
      await saved();

      const [first, retry] = posts();
      expect(posts()).toHaveLength(2);
      expect(retry.text).toBe("hello");
      expect(retry.clear_draft).toBe(TERMINAL_DRAFT);
      // the hub answered the refused one: the retry is another operation
      expect(retry.client_msg_id).not.toBe(first.client_msg_id);
      expect(outboxEntry("hub", "c1", retry.client_msg_id)?.state).toBe("sent");
      expect(dialogOpen()).toBe(false);
      expect(box().value).toBe("");
      expect(storedValue(DRAFT_KEY)).toBeNull();

      // Enter in the box now has nothing to send: no second copy
      pressEnter();
      await flush();
      expect(posts()).toHaveLength(2);
    });

    it("keeps what was typed in the box while the dialog was open", async () => {
      answering(refused, ok);
      await sendRefused("hello");
      typeInto("a follow-up I am still writing");
      await saved();

      await act(async () => clearAndSend()!.click());
      await flush();
      await saved();

      expect(posts()).toHaveLength(2);
      expect(posts()[1].text).toBe("hello");
      expect(box().value).toBe("a follow-up I am still writing");
      expect(storedValue(DRAFT_KEY)).toBe("a follow-up I am still writing");
    });

    it("keeps the words when the retry fails too: a failed bubble with Retry, never put back for a second send", async () => {
      answering(refused, () => new Response(JSON.stringify({ error: "The computer is offline.", code: "machine_offline", delivered: "none" }), { status: 502, headers: { "Content-Type": "application/json" } }));
      await sendRefused("hello");

      await act(async () => clearAndSend()!.click());
      await flush();

      const retry = posts()[1];
      expect(posts()).toHaveLength(2);
      const kept = outboxEntry("hub", "c1", retry.client_msg_id);
      expect(kept?.state).toBe("failed");
      expect(kept?.text).toBe("hello");
      expect(host.textContent).toContain("hello");
      expect(box().value).toBe("");
      pressEnter();
      await flush();
      expect(posts()).toHaveLength(2);
    });
  });
});

describe("native send", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: (_mid: string, sid: string) => sid === "c1" ? transcriptNativeSend : otherTranscript }))());
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (importOriginal) => {
      const store = await importOriginal<typeof import("../../lib/store")>();
      const sessions = () => [capturedNativeSend.session, { ...capturedNativeSend.session, session_id: "c2", title: "Other conversation" }];
      return {
        ...store,
        getSession: (_mid: string, sid: string) => sessions().find((session) => session.session_id === sid),
        useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({ ...store.getState(), sessions: { hub: sessions() } }),
      };
    })(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), navigate: vi.fn(), useRoute: () => ({ name: "session", mid: "hub", id: "c1" }) }))(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  let host: HTMLDivElement;

  let root: Root;

  let fetcher: ReturnType<typeof vi.fn>;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  const box = () => host.querySelector<HTMLTextAreaElement>("textarea")!;

  const typeInto = (text: string) =>
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
      box().dispatchEvent(new Event("input", { bubbles: true }));
    });

  const sendButton = () => host.querySelector<HTMLButtonElement>('[data-testid="composer-send"]')!;

  const messagePosts = () =>
    fetcher.mock.calls
      .filter(([url]) => String(url).endsWith("/sessions/hub/c1/messages"))
      .map(([, init]) => ({
        opId: new Headers((init as RequestInit).headers).get("X-Persona-Op-Id"),
        body: JSON.parse(String((init as RequestInit).body)),
      }));

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    localStorage.clear();
    setQuotes("hub/c1", []);
    for (const k of Object.keys(getState().outbox)) setOutbox(k, []);
    resetOutboxClaimsForTests();
    resetRestoredForTests();
    resetMessageFeedback();
    vi.mocked(navigate).mockClear();
    capturedNativeSend.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", agent: "claude", pending_effort: "high" } as Session;
    transcriptNativeSend.items = [];
    transcriptNativeSend.firstRead = true;
    transcriptNativeSend.authoritative = true;
    transcriptNativeSend.error = "";
    transcriptNativeSend.reload.mockClear();
    otherTranscript.reload.mockClear();
    fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    for (const k of Object.keys(getState().outbox)) setOutbox(k, []);
    resetOutboxClaimsForTests();
    resetRestoredForTests();
    resetMessageFeedback();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("follow-up during a running turn", () => {
    it("posts another ordinary message before the first send responds", async () => {
      let finish!: (reply: Response) => void;
      fetcher.mockImplementation(async (url) => {
        if (String(url).endsWith("/sessions/hub/c1/messages") && messagePosts().length === 1) {
          return new Promise<Response>(resolve => { finish = resolve; });
        }
        return Response.json({ delivered: "sent" });
      });
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      for (const prompt of ["First follow-up", "Second follow-up"]) {
        typeInto(prompt);
        act(() => sendButton().click());
        await flush();
      }
      const posts = messagePosts();
      expect(posts.map(({ body }) => body.text)).toEqual(["First follow-up", "Second follow-up"]);
      expect(posts[0].opId).not.toBe(posts[1].opId);
      for (const { body, opId } of posts) {
        expect(body.client_msg_id).toBe(opId);
        expect(body).not.toHaveProperty("wait_for_effort");
        expect(body).not.toHaveProperty("queue_next_turn");
      }
      expect(host.querySelector("[data-composer-top]")).toBeNull();
      expect(host.textContent).toContain("First follow-up");
      expect(host.textContent).toContain("Second follow-up");
      finish(Response.json({ delivered: "sent" }));
      await flush();
      expect(host.textContent?.match(/First follow-up/g)).toHaveLength(1);
      expect(host.textContent?.match(/Second follow-up/g)).toHaveLength(1);
    });
  });

  it.each(["same page", "new URL", "new conversation"])("follows the first-send thread only while its page is current (%s)", async (page) => {
    let finish!: (reply: Response) => void;
    fetcher.mockImplementation((url) => String(url).endsWith("/sessions/hub/c1/messages")
      ? new Promise<Response>((resolve) => { finish = resolve; })
      : Promise.resolve(Response.json({})));
    const initial = location.href;
    try {
      act(() => root.render(<ChatView mid="hub" sid="c1" inPage />));
      await flush();
      typeInto("Start a thread");
      act(() => sendButton().click());
      await flush();
      expect(messagePosts()).toHaveLength(1);
      if (page === "new URL") history.replaceState(null, "", "?other-conversation");
      if (page === "new conversation") {
        act(() => root.render(<ChatView mid="hub" sid="c2" inPage />));
        await flush();
        expect(host.textContent).not.toContain("Start a thread");
      }

      finish(Response.json({ delivered: "sent", session: { ...capturedNativeSend.session, session_id: "thread" } }));
      await flush();

      expect(getState().sessions.hub).toEqual(expect.arrayContaining([expect.objectContaining({ session_id: "thread" })]));
      expect(vi.mocked(navigate).mock.calls).toEqual(page === "same page" ? [[{ name: "session", mid: "hub", sid: "thread" }, true]] : []);
    } finally {
      history.replaceState(null, "", initial);
    }
  });

  it("checks an uncertain send under its original operation across a conversation change", async () => {
    let finishCheck!: (reply: Response) => void;
    const messages = "/api/v1/sessions/hub/c1/messages";
    const checkPaths: string[] = [];
    fetcher.mockImplementation((url) => {
      const path = new URL(String(url), location.href).pathname;
      if (path === messages) return Promise.resolve(Response.json({
        error: "Delivery unknown", delivered: "unknown", code: "input_draft", draft: "Held input", clearable: "Held input",
      }, { status: 409 }));
      if (path.startsWith("/api/v1/ops/")) {
        checkPaths.push(path);
        return new Promise<Response>((resolve) => { finishCheck = resolve; });
      }
      return Promise.resolve(Response.json({}));
    });
    act(() => root.render(<ChatView mid="hub" sid="c1" />));
    await flush();
    typeInto("Only send this once");
    act(() => sendButton().click());
    await flush();

    const [post] = messagePosts();
    expect(post.opId).toBeTruthy();
    const uncertain = host.querySelector('[data-in-doubt="unknown"]');
    expect(uncertain).not.toBeNull();
    const actions = Array.from(uncertain!.querySelectorAll("button"));
    expect(actions.map((button) => button.textContent)).toEqual([t("chat-outboxbubbles.check"), t("chat-outboxbubbles.delete")]);
    expect(host.textContent).not.toContain(t("chat-chatview.clear_and_send"));
    act(() => actions[0].click());
    await flush();
    expect(checkPaths).toEqual([`/api/v1/ops/${post.opId}`]);

    act(() => root.render(<ChatView mid="hub" sid="c2" />));
    await flush();
    finishCheck(Response.json({ id: post.opId, kind: "message", target: { path: messages }, state: "pending" }));
    await flush();
    expect(transcriptNativeSend.reload).not.toHaveBeenCalled();
    expect(otherTranscript.reload).not.toHaveBeenCalled();
    expect(host.textContent).not.toContain("Only send this once");

    act(() => root.render(<ChatView mid="hub" sid="c1" />));
    await flush();
    expect(host.querySelector('[data-in-doubt="unknown"]')).not.toBeNull();
    expect(host.textContent).toContain("Only send this once");
    expect(messagePosts()).toHaveLength(1);
  });

  it("keeps exactly one bubble in every commit when the reply precedes its echo or arrives with it", async () => {
    fetcher.mockImplementation(async () => Response.json({ delivered: "sent" }));
    const commits: number[] = [];
    const render = () => root.render(<Profiler id="timeline" onRender={() => {
      commits.push(host.querySelectorAll("[data-user-bubble]").length);
    }}><ChatView mid="hub" sid="c1" /></Profiler>);
    act(render);
    await flush();
    typeInto("Check order");
    act(() => sendButton().click());
    await flush();
    const id = messagePosts()[0].body.client_msg_id;
    const bubble = host.querySelector("[data-user-bubble]");
    expect(bubble).toBeTruthy();
    commits.length = 0;
    const reply: Item = { id: "a", seq: 2, role: "assistant", kind: "text", text: "Ordered reply" };
    transcriptNativeSend.items = [reply];
    act(render);
    await flush();
    expect(host.textContent!.indexOf("Check order")).toBeLessThan(host.textContent!.indexOf("Ordered reply"));
    transcriptNativeSend.items = [{ id: "u", seq: 1, role: "user", kind: "text", text: "Check order", client_msg_id: id }, { ...reply, text: "Updated reply" }];
    act(render);
    await flush();
    expect(host.querySelector("[data-user-bubble]")).toBe(bubble);
    expect(host.querySelector("[data-user-bubble]")?.hasAttribute("data-send-state")).toBe(false);
    expect(commits.length).toBeGreaterThan(1);
    expect(new Set(commits)).toEqual(new Set([1]));
    expect(messagePosts()).toHaveLength(1);
  });

  it("does not restore a failed draft after a refused read and checks the receipt once a window is trusted", async () => {
    const { keepOutgoing, outboxEntry } = await import("../../lib/outbox");
    const id = "interrupted";
    keepOutgoing("hub/c1", { id, state: "sending", text: "Earlier draft", at: Date.now(), images: [] });
    transcriptNativeSend.authoritative = false;
    transcriptNativeSend.error = "Incomplete";
    fetcher.mockImplementation(async (url) => Response.json(String(url).endsWith("/ops/interrupted")
      ? { id, kind: "message", target: { path: "/api/v1/sessions/hub/c1/messages" }, state: "done" } : {}));
    const render = () => root.render(<ChatView mid="hub" sid="c1" />);
    act(render);
    await flush();
    expect(outboxEntry("hub", "c1", id)).toBeUndefined();
    expect(host.textContent).not.toContain("Earlier draft");
    transcriptNativeSend.authoritative = true;
    transcriptNativeSend.error = "";
    act(render);
    await flush();
    expect(fetcher.mock.calls.filter(([url]) => String(url).endsWith("/ops/interrupted"))).toHaveLength(1);
    expect(outboxEntry("hub", "c1", id)?.state).toBe("sent");
    expect(messagePosts()).toHaveLength(0);
  });
});

// A conversation at work says so in exactly one place, at the end of its messages: sending or preparing, then the live work
// line, then the words themselves while they come, across transcript loads and state pushes. Work that outlives the turn
// (a workflow, subagents, a wait, a command) takes that place once the turn is over.
describe("the one live line", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("./useTranscript", await (() => ({ useTranscript: () => transcriptRunningBar }))());
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (importOriginal) => {
      const store = await importOriginal<typeof import("../../lib/store")>();
      return {
        ...store,
        getSession: () => capturedRunningBar.session,
        useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) =>
          select({ ...store.getState(), sessions: { hub: [capturedRunningBar.session] }, assistant: capturedRunningBar.main ? { machine_id: "hub", main: "c1", conversations: [] } as unknown as ReturnType<typeof store.getState>["assistant"] : null }),
      };
    })(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/router", await (async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), useRoute: () => ({ name: "session", mid: "hub", id: "c1" }) }))(<T,>() => vi.importActual<T>("../../lib/router")));
  });

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  const liveWorkLine = () => host.querySelector('[data-work-group="live"]');

  const sendFeedback = () => host.querySelector("[data-message-feedback]");

  /** The work a finished turn left behind. */
  const background = () => host.querySelector("[data-background-work]")?.getAttribute("data-background-work");

  /** Everything that says the conversation is at work. */
  const indicators = () => host.querySelectorAll('[data-work-group="live"], [data-message-feedback], [data-answer="streaming"], [data-background-work]');

  beforeEach(async () => {
    capturedRunningBar.main = false;
    localStorage.clear();
    const { setOutbox } = await import("../../lib/store");
    for (const key of Object.keys((await import("../../lib/store")).getState().outbox)) setOutbox(key, []);
    transcriptRunningBar.items = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "What should I do today?", ts: "2026-11-13T01:00:00Z" }];
    transcriptRunningBar.loading = false;
    transcriptRunningBar.preview = null;
    transcriptRunningBar.streamEnded = false;
    transcriptRunningBar.foregroundEnded = false;
    vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } })));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    resetMessageFeedback();
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("the Persona conversation says its foreground turn exactly once (#6230)", () => {
    it("shows Processing for an applied input and retires the clock and Stop on its completion", async () => {
      capturedRunningBar.main = true;
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Persona", cwd: "/code", assistant: true,
        status: "working", state: "working", facets: { turn_phase: "submitting" },
        capabilities: { read: true, send: true, interrupt: true } } as Session;
      const render = () => root.render(<ChatView mid="hub" sid="c1" />);
      const stop = () => host.querySelector('[data-testid="composer-stop"]');
      await act(async () => render());
      expect(liveWorkLine()?.querySelector("[data-turn-phase-label]")?.textContent).toBe(t("chat-segmentview.processing"));
      expect(stop()).not.toBeNull();

      await act(async () => {
        transcriptRunningBar.items = [...transcriptRunningBar.items, { id: "a2", seq: 2, role: "assistant", kind: "text", text: "Finished." }];
        transcriptRunningBar.foregroundEnded = true;
        render();
      });
      for (const turn_phase of ["thinking", "responding", "thinking"] as const) {
        capturedRunningBar.session = { ...capturedRunningBar.session!, facets: { turn_phase } };
        await act(async () => render());
        expect(liveWorkLine()).toBeNull();
        expect(stop()).toBeNull();
      }
      expect(host.textContent).toContain("Finished.");
      expect(liveWorkLine()).toBeNull();
      expect(stop()).toBeNull();
    });

    it("keeps one indicator across the whole working turn", async () => {
      capturedRunningBar.main = true;
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z" } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(liveWorkLine()).not.toBeNull();

      // Reloading with cached history keeps the live work line in place.
      act(() => { transcriptRunningBar.loading = true; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      expect(indicators()).toHaveLength(1);

      // The streamed answer remains visible while the reload is still pending.
      act(() => { transcriptRunningBar.preview = createLiveTextSource("The answer so far"); root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(indicators()).toHaveLength(1);
      expect(host.querySelector('[data-answer="streaming"]')?.textContent).toContain("The answer so far");
      act(() => { transcriptRunningBar.loading = false; transcriptRunningBar.preview = null; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(indicators()).toHaveLength(1);
      expect(liveWorkLine()).not.toBeNull();
    });

    it("shows Stop during a native foreground question without showing a working indicator", async () => {
      capturedRunningBar.main = true;
      capturedRunningBar.session = { ...capturedRunningBar.session, agent: "agy", status: "blocked", state: "needs_you",
        capabilities: { read: true, send: true, interrupt: true } } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      const stop = () => host.querySelector<HTMLButtonElement>('[data-testid="composer-stop"]');
      expect(indicators()).toHaveLength(0);
      expect(stop()).not.toBeNull();
      await act(async () => stop()?.click());
      await flush();
      expect(vi.mocked(fetch).mock.calls.some(([url]) => String(url).endsWith("/sessions/hub/c1/interrupt"))).toBe(true);

      capturedRunningBar.session = { ...capturedRunningBar.session, status: "idle" };
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(stop()).toBeNull();
    });

    it("keeps an ended Antigravity preview above the next outgoing input", async () => {
      capturedRunningBar.main = true;
      const { noteSent } = await import("../../lib/outbox");
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code",
        agent: "agy", status: "idle", state: "idle", capabilities: { read: true, send: true } } as Session;
      transcriptRunningBar.preview = createLiveTextSource("Reply from the previous turn");
      transcriptRunningBar.streamEnded = true;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(host.textContent).toContain("Reply from the previous turn");

      act(() => {
        noteSent("hub", "c1", { text: "Next user message" });
        root.render(<ChatView mid="hub" sid="c1" />);
      });
      await flush();
      expect(host.textContent).toContain("Next user message");
      const previous = host.textContent!.indexOf("Reply from the previous turn");
      expect(previous).toBeGreaterThanOrEqual(0);
      expect(previous).toBeLessThan(host.textContent!.indexOf("Next user message"));
    });

    it("shows Processing feedback on a brand-new working Persona conversation before its first transcript item arrives", async () => {
      capturedRunningBar.main = true;
      const { noteSent } = await import("../../lib/outbox");
      transcriptRunningBar.items = [];
      noteSent("hub", "c1", { text: "Inspect the current workspace" });
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z" } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" starting />));
      await flush();
      expect(sendFeedback()?.getAttribute("data-message-feedback")).toBe("processing");
      expect(indicators()).toHaveLength(1);
    });

    // The sending / awaiting window (an outbox message on its way, before the hub reports working) is covered end to end in
    // ChatView.failure.test.tsx, which drives the real message-send feedback.

    it("says what a finished turn left waiting, also while its transcript loads again", async () => {
      capturedRunningBar.main = true;
      // state stays "working" but only background commands wait, so the turn is drawn finished
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", background_waiting: true } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(background()).toBe("waiting");
      act(() => { transcriptRunningBar.loading = true; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(background()).toBe("waiting");
      expect(indicators()).toHaveLength(1);
    });

    it("draws an ended turn with a working background command finished, and names that command", async () => {
      capturedRunningBar.main = true;
      transcriptRunningBar.items = [...transcriptRunningBar.items, { id: "a1#0", seq: 2, role: "assistant", kind: "text", text: "The build runs.", ts: "2026-11-13T01:00:03Z" }];
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", background_working: true,
        background: [{ id: "build", kind: "shell", description: "Build release", command: "make release", started_at: "2026-11-13T01:00:02Z" }] } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(background()).toBe("command");
      expect(indicators()).toHaveLength(1);
      expect(host.querySelector("[data-background-work]")?.textContent).toContain("Build release");
      expect(host.querySelector("[data-latest-time]")).toBeNull(); // the time stands under the reply, as after any other turn
      expect(host.querySelector('[data-testid="composer-stop"]')).toBeNull();
    });

    it("keeps the live transcript line when an Agent's cached transcript reloads", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z" } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      act(() => { transcriptRunningBar.loading = true; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      expect(indicators()).toHaveLength(1);
    });

    it("leaves an idle agy composer ready to send while its background command runs", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", agent: "agy",
        status: "done", state: "working", background_working: true, capabilities: { send: true, interrupt: true },
        background: [{ id: "preview", kind: "shell", command: "npm run dev", started_at: "2026-11-13T01:00:02Z" }] } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      const placeholder = () => host.querySelector("[data-composer-input]")?.getAttribute("placeholder");
      const stop = () => host.querySelector('[data-testid="composer-stop"]');
      expect(background()).toBe("command");
      expect(placeholder()).toBe(t("chat-chatview.agent_placeholder"));
      expect(stop()).toBeNull();

      capturedRunningBar.session = { ...capturedRunningBar.session, status: "working", background_working: false };
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      // at work: the box says that a message does not stop it, but not where one would be refused
      expect(placeholder()).toBe(t("chat-chatview.working_placeholder"));
      expect(stop()).not.toBeNull();
      capturedRunningBar.session = { ...capturedRunningBar.session, capabilities: { send: true, interrupt: true, harness: { send_while_busy: "reject", model_switch_policy: "live" } } } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(placeholder()).toBe(t("chat-chatview.agent_placeholder"));
    });

    it("says what an Agent left behind once its answer is over, not beside the words while they come", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", background_working: true, background_waiting: true,
        background: [{ id: "wait", kind: "shell", description: "Wait for CI", command: "gh pr checks --watch", started_at: "2026-11-13T01:00:02Z" }] } as Session;
      transcriptRunningBar.preview = createLiveTextSource("The answer so far");
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(host.querySelector('[data-answer="streaming"]')).not.toBeNull();
      expect(indicators()).toHaveLength(1);

      transcriptRunningBar.preview = null;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(background()).toBe("waiting");
      expect(host.querySelector("[data-background-work]")?.textContent).toContain("Wait for CI");
      expect(indicators()).toHaveLength(1);

      capturedRunningBar.session = { ...capturedRunningBar.session, background_waiting: false,
        subagents: [{ id: "a", session_id: "c1@a", running: true, background: true }] } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(background()).toBe("subtasks");
      expect(indicators()).toHaveLength(1);
    });
  });

  // A former main conversation: only its row (session.assistant) says it is Persona's. The foreground turn still says its
  // state once (#6230).
  describe("a former main conversation says its foreground turn exactly once (#6230)", () => {
    it("keeps one indicator across the whole working turn", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Supervisor", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: true } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(liveWorkLine()).not.toBeNull();

      // The generic route still uses the cached work line during a reload.
      act(() => { transcriptRunningBar.loading = true; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      expect(indicators()).toHaveLength(1);

      // An empty transcript still needs an in-stream fallback while loading.
      const cached = transcriptRunningBar.items;
      act(() => { transcriptRunningBar.items = []; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(sendFeedback()?.getAttribute("data-message-feedback")).toBe("processing");
      expect(indicators()).toHaveLength(1);
      act(() => { transcriptRunningBar.items = cached; transcriptRunningBar.loading = false; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(liveWorkLine()).not.toBeNull();

      // streaming the answer: still one place
      act(() => { transcriptRunningBar.preview = createLiveTextSource("The answer so far"); root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(indicators()).toHaveLength(1);
      act(() => { transcriptRunningBar.preview = null; root.render(<ChatView mid="hub" sid="c1" />); });
    });

    it("says once what a finished turn left waiting", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Supervisor", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: true, background_waiting: true } as Session;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(background()).toBe("waiting");
      expect(indicators()).toHaveLength(1);
    });

    it("says that a plain Agent is at work before its transcript has a row", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Agent", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: false } as Session;
      const history = transcriptRunningBar.items;
      transcriptRunningBar.items = [];
      transcriptRunningBar.loading = true;
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      // the chat says that it is loading, and nothing under it
      expect(host.textContent).toContain(t("chat-chatview.loading_chat"));
      expect(indicators()).toHaveLength(0);

      act(() => { transcriptRunningBar.loading = false; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(sendFeedback()?.getAttribute("data-message-feedback")).toBe("processing");
      expect(indicators()).toHaveLength(1);

      act(() => { transcriptRunningBar.items = history; root.render(<ChatView mid="hub" sid="c1" />); });
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      expect(indicators()).toHaveLength(1);
      expect(host.querySelectorAll("[data-work-elapsed]")).toHaveLength(1);
    });
  });

  describe("an Agent chat keeps one foreground progress line", () => {
    const workClocks = () => host.querySelectorAll("[data-work-elapsed]");

    it("uses send feedback by itself before the transcript catches up", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Agent", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: false } as Session;
      transcriptRunningBar.items = [];
      beginMessageSend("hub", "c1", "send-no-transcript", "Fix the bug").finish("delivered");
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(sendFeedback()?.getAttribute("data-message-feedback")).toBe("processing");
      expect(liveWorkLine()).toBeNull();
      expect(workClocks()).toHaveLength(0);
    });

    it("keeps the compact, expandable live work summary and its own elapsed timer", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Agent", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: false } as Session;
      transcriptRunningBar.items = [
        { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Fix the bug", ts: "2026-11-13T01:00:00Z" },
        { id: "t1#0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "call-1", tool_input: { command: "git status" }, ts: "2026-11-13T01:00:01Z" },
        { id: "t1-r#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call-1", text: "clean", ts: "2026-11-13T01:00:02Z" },
      ];
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      const toggle = liveWorkLine()?.querySelector<HTMLButtonElement>(":scope > button");
      expect(toggle?.getAttribute("aria-expanded")).toBe("false");
      expect(workClocks()).toHaveLength(1);
      act(() => { toggle!.click(); });
      expect(toggle?.getAttribute("aria-expanded")).toBe("true");
    });

    it("lets an Agent's streamed words be the one live indicator: no work line under them, no second clock", async () => {
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Agent", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: false } as Session;
      transcriptRunningBar.items = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "Fix the bug", ts: "2026-11-13T01:00:00Z" }];
      transcriptRunningBar.preview = createLiveTextSource("Investigating now.");
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(host.querySelector('[data-answer="streaming"]')?.textContent).toContain("Investigating now.");
      expect(liveWorkLine()).toBeNull();
      expect(workClocks()).toHaveLength(0);
      expect(host.textContent).not.toContain("正在工作");
    });

    it("shows the elapsed time in Persona chats too", async () => {
      capturedRunningBar.main = true;
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Persona", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant: true } as Session;
      transcriptRunningBar.items = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "What is next?", ts: "2026-11-13T01:00:00Z" }];
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(liveWorkLine()).not.toBeNull();
      expect(workClocks()).toHaveLength(1);
    });
  });

  // Sending, then Processing until the hub has the message in the chat; from then on the live exchange answering it says
  // that it is worked on, with the spinner alone where its first step will come: one indicator, never "Working…".
  describe("once the message is in the chat, the exchange answering it is the one live line", () => {
    it.each([["an Agent chat", false], ["a Persona conversation", true]])("in %s", async (_, assistant) => {
      capturedRunningBar.main = assistant;
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Chat", cwd: "/code", status: "working", state: "working", state_since: "2026-11-13T01:00:01Z", assistant } as Session;
      transcriptRunningBar.items = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "Fix the bug", client_msg_id: "sent-1", ts: "2026-11-13T01:00:00Z" }];
      beginMessageSend("hub", "c1", "sent-1", "Fix the bug").finish("delivered");
      act(() => root.render(<ChatView mid="hub" sid="c1" />));
      await flush();
      expect(sendFeedback()).toBeNull();
      expect(indicators()).toHaveLength(1);
      const pending = host.querySelector('[data-work-group="live"][data-work-pending]');
      expect(pending?.querySelector("[data-spinner]")).not.toBeNull();
      expect(pending?.querySelector(".bg-clip-text")).toBeNull();
      expect(host.textContent).not.toContain("正在工作");
      expect(host.textContent).not.toContain(t("chat-segmentview.processing"));
    });
  });

  describe("the shared conversation interrupt", () => {
    it.each([true, false])("releases the composer on a settled receipt before the next session push (assistant=%s)", async (assistant) => {
      capturedRunningBar.main = assistant;
      capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code",
        status: "working", state: "working", state_since: "2026-11-13T01:00:01Z",
        capabilities: { read: true, send: true, interrupt: true } } as Session;
      vi.mocked(fetch).mockImplementation(async (request) => new Response(
        String(request).endsWith("/interrupt") ? '{"ok":true,"settled":true}' : "{}",
        { status: 200, headers: { "Content-Type": "application/json" } },
      ));
      const render = () => root.render(<ChatView mid="hub" sid="c1" />);
      act(render);
      await flush();
      const stop = () => host.querySelector<HTMLButtonElement>('[data-testid="composer-stop"]');
      expect(stop()).not.toBeNull();
      await act(async () => stop()!.click());
      expect(stop()).toBeNull();
      expect(host.querySelector("[data-composer-input]")?.getAttribute("aria-disabled")).not.toBe("true");

      act(() => {
        transcriptRunningBar.preview = createLiveTextSource("Late fragment from the interrupted turn");
        render();
      });
      expect(host.textContent).not.toContain("Late fragment from the interrupted turn");
      expect(stop()).toBeNull();

      act(() => {
        capturedRunningBar.session = { ...capturedRunningBar.session, state_since: "2026-11-13T01:00:02Z" };
        transcriptRunningBar.items = [...transcriptRunningBar.items, { id: "u2", seq: 2, role: "user", kind: "text", text: "Follow-up" }];
        transcriptRunningBar.preview = null;
        render();
      });
      expect(stop()).not.toBeNull();
    });
  });

  it("does not wait another minute for the stopped input when an older node reports idle", async () => {
    capturedRunningBar.main = true;
    transcriptRunningBar.items = [{ id: "recent", seq: 1, role: "user", kind: "text", text: "Pending answer", ts: new Date().toISOString() }];
    capturedRunningBar.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code",
      status: "working", state: "working", capabilities: { read: true, send: true, interrupt: true } } as Session;
    vi.mocked(fetch).mockImplementation(async (request) => new Response(
      String(request).endsWith("/interrupt") ? '{"ok":true}' : "{}",
      { status: 200, headers: { "Content-Type": "application/json" } },
    ));
    const render = () => root.render(<ChatView mid="hub" sid="c1" />);
    act(render);
    await flush();
    const stop = () => host.querySelector<HTMLButtonElement>('[data-testid="composer-stop"]');
    expect(stop()).not.toBeNull();
    await act(async () => stop()!.click());
    expect(stop()?.disabled).toBe(true);
    act(() => {
      capturedRunningBar.session = { ...capturedRunningBar.session, status: "idle", state: "idle" };
      render();
    });
    expect(stop()).toBeNull();
  });
});
