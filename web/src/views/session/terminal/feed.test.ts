// @vitest-environment jsdom
// The side panel's terminal while the hub link drops: the hub forgets who drives, so the page must not go on saying it
// does (keys would be dropped) until the hub grants it again.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const hub = vi.hoisted(() => ({
  features: ["terminal_stream", "terminal_control"],
  open: true,
  conn: "online",
  sent: [] as Record<string, unknown>[],
  machines: [] as { id: string; name: string; online: boolean }[],
  listeners: new Map<string, Set<(msg: Record<string, unknown>) => void>>(),
}));

vi.mock("../../../lib/store", () => ({
  getState: () => ({ features: hub.features, conn: hub.conn, machines: hub.machines }),
  isOpen: () => hub.open,
  send: (msg: Record<string, unknown>) => {
    if (hub.open) hub.sent.push(msg); // the real store drops what it cannot send
  },
  onHubEvent: (type: string, l: (msg: Record<string, unknown>) => void) => {
    const set = hub.listeners.get(type) ?? new Set();
    set.add(l);
    hub.listeners.set(type, set);
    return () => set.delete(l);
  },
}));

const typed = vi.hoisted(() => ({
  onData: null as ((d: string) => void) | null,
  wheel: null as ((e: WheelEvent) => boolean) | null,
  writes: [] as (string | Uint8Array)[],
  disposed: 0,
}));

const screenAPI = vi.hoisted(() => vi.fn<(path: string, init: RequestInit & { json?: unknown }) => Promise<unknown>>());
vi.mock("../../../lib/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../../lib/api")>(),
  api: screenAPI,
}));

vi.mock("./xterm", () => {
  const disposable = { dispose() {} };
  class Terminal {
    options: Record<string, unknown>;
    cols = 80;
    rows = 24;
    element: HTMLElement | undefined;
    modes = { applicationCursorKeysMode: false };
    buffer = { active: { viewportY: 0, getLine: (index: number) => index === 0 ? { translateToString: () => "prompt" } : undefined } };
    private selection = "";
    private selectionChanged?: () => void;
    constructor(options: Record<string, unknown>) {
      this.options = { ...options };
    }
    loadAddon() {}
    open(host: HTMLElement) {
      this.element = host;
    }
    onData(cb: (d: string) => void) {
      typed.onData = cb;
      return disposable;
    }
    onResize() {
      return disposable;
    }
    onWriteParsed() {
      return disposable;
    }
    onSelectionChange(cb: () => void) {
      this.selectionChanged = cb;
      return { dispose: () => { this.selectionChanged = undefined; } };
    }
    attachCustomKeyEventHandler() {}
    attachCustomWheelEventHandler(handler: (event: WheelEvent) => boolean) {
      typed.wheel = handler;
    }
    resize(cols: number, rows: number) {
      this.cols = cols;
      this.rows = rows;
    }
    reset() {}
    write(data: string | Uint8Array) {
      typed.writes.push(data);
    }
    focus() {}
    blur() {}
    hasSelection() {
      return this.selection !== "";
    }
    getSelection() {
      return this.selection;
    }
    selectAll() {
      this.selection = "prompt";
      this.selectionChanged?.();
    }
    clearSelection() {
      this.selection = "";
      this.selectionChanged?.();
    }
    dispose() {
      typed.disposed++;
    }
  }
  class FitAddon {
    proposeDimensions() {
      return { cols: 100, rows: 30 };
    }
  }
  class SearchAddon {
    clearDecorations() {}
    clearActiveDecoration() {}
    onDidChangeResults() {
      return disposable;
    }
  }
  return { Terminal, FitAddon, SearchAddon, ClipboardAddon: class {}, WebLinksAddon: class {}, matchTerminalWidths: () => {} };
});

vi.mock("./cjk", () => ({ cjkFontStack: () => Promise.resolve(null), terminalFontReady: () => Promise.resolve() }));

import { TerminalFeed } from "./feed";
import { t } from "../../../i18n";

const TICK_MS = 250;

function emit(type: string, msg: Record<string, unknown>) {
  hub.listeners.get(type)?.forEach((l) => l(msg));
}

function inputs() {
  return hub.sent.filter((m) => m.type === "terminal_input" && "text" in m);
}

describe("the side panel's terminal when the hub link drops", () => {
  let feed: TerminalFeed;

  beforeEach(() => {
    vi.useFakeTimers();
    hub.open = true;
    hub.conn = "online";
    hub.sent = [];
    hub.machines = [];
    hub.listeners.clear();
    typed.onData = null;
    localStorage.clear();
    globalThis.ResizeObserver ??= class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
  });

  afterEach(() => {
    feed?.dispose();
    vi.useRealTimers();
  });

  it("uses the host's selected mono family each time the single-pane terminal mounts", async () => {
    for (const family of ['"Menlo", monospace', '"Consolas", monospace']) {
      feed = new TerminalFeed("m1", "s1");
      const host = document.body.appendChild(document.createElement("div"));
      host.style.fontFamily = family;
      await feed.mount(host, document.createElement("div"));
      expect(feed.snapshot().fontFamily).toBe(family);
      feed.dispose(); host.remove();
    }
  });

  it("drives a terminal opened to type a password or code even where this browser keeps View only, and leaves that choice alone", async () => {
    localStorage.setItem("persona.terminal.watch", "1");
    feed = new TerminalFeed("m1", "s1");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    expect(feed.snapshot().wants).toBe(false);
    expect(hub.sent.some((m) => m.type === "terminal_subscribe" && m.control)).toBe(false);
    feed.dispose();

    hub.sent = [];
    feed = new TerminalFeed("m1", "s1", { drive: true });
    await feed.mount(document.createElement("div"), document.createElement("div"));
    expect(feed.snapshot().wants).toBe(true);
    expect(hub.sent.some((m) => m.type === "terminal_subscribe" && m.control)).toBe(true);
    emit("terminal_control", { machine_id: "m1", session_id: "s1", state: "active" });
    typed.onData!("482916\r");
    expect(inputs()).toEqual([{ type: "terminal_input", machine_id: "m1", session_id: "s1", text: "482916\r" }]);
    expect(localStorage.getItem("persona.terminal.watch")).toBe("1");
  });

  it("stops driving until the hub grants control again", async () => {
    feed = new TerminalFeed("m1", "s1");
    const host = document.createElement("div");
    await feed.mount(host, document.createElement("div"));
    expect(feed.snapshot().mode).toBe("stream"); // mount ticks once: it subscribes asking to drive
    expect(hub.sent.some((m) => m.type === "terminal_subscribe" && m.control)).toBe(true);

    emit("terminal_control", { machine_id: "m1", session_id: "s1", state: "active" });
    expect(feed.snapshot().control).toBe("active");
    expect(feed.driving).toBe(true);

    hub.open = false;
    hub.conn = "offline";
    vi.advanceTimersByTime(TICK_MS);
    expect(feed.snapshot().failure).not.toBeNull();
    expect(feed.snapshot().control).not.toBe("active");
    expect(feed.driving).toBe(false);

    hub.sent = [];
    hub.open = true; // the socket is back before the hub's hello: still nothing goes in
    typed.onData!("ls\r");
    feed.pressBare("ctrl+c");
    expect(inputs()).toEqual([]);

    hub.conn = "online";
    emit("hello", {});
    const sub = hub.sent.find((m) => m.type === "terminal_subscribe");
    expect(sub?.control).toEqual({ cols: 100, rows: 30 }); // it still asks to drive
    expect(feed.driving).toBe(false);

    emit("terminal_control", { machine_id: "m1", session_id: "s1", state: "active" });
    expect(feed.snapshot().control).toBe("active");
    expect(feed.driving).toBe(true);
    typed.onData!("ls\r");
    expect(inputs()).toEqual([{ type: "terminal_input", machine_id: "m1", session_id: "s1", text: "ls\r" }]);
  });
  it("stops driving when the hub says hello again before a tick sees the link drop", async () => {
    feed = new TerminalFeed("m1", "s1");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    emit("terminal_control", { machine_id: "m1", session_id: "s1", state: "active" });
    expect(feed.driving).toBe(true);

    // The socket dropped and came back within one tick: no tick saw it down, only the hub's hello tells.
    hub.sent = [];
    emit("hello", {});
    expect(feed.snapshot().control).toBe("starting");
    expect(feed.driving).toBe(false);
    const sub = hub.sent.find((m) => m.type === "terminal_subscribe");
    expect(sub?.control).toEqual({ cols: 100, rows: 30 }); // it still asks to drive
    typed.onData!("ls\r");
    feed.pressBare("ctrl+c");
    expect(inputs()).toEqual([]);

    emit("terminal_control", { machine_id: "m1", session_id: "s1", state: "active" });
    expect(feed.driving).toBe(true);
    typed.onData!("ls\r");
    expect(inputs()).toEqual([{ type: "terminal_input", machine_id: "m1", session_id: "s1", text: "ls\r" }]);
  });
});

// A takeover the hub never answers (it went with a node connection that dropped: a deploy restarted the node) must not
// leave the page on "Taking over…" for good: within ten seconds it says why, and asking again makes the hub ask the
// node again (#6327).
describe("the terminal when nothing answers its takeover", () => {
  let feed: TerminalFeed;
  const types = () => hub.sent.map((m) => m.type);
  const subscribes = () => hub.sent.filter((m) => m.type === "terminal_subscribe");

  beforeEach(() => {
    vi.useFakeTimers();
    hub.open = true;
    hub.conn = "online";
    hub.sent = [];
    hub.machines = [{ id: "m1", name: "Mac Studio", online: true }];
    hub.listeners.clear();
    localStorage.clear();
    globalThis.ResizeObserver ??= class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
  });

  afterEach(() => {
    feed?.dispose();
    vi.useRealTimers();
  });

  it("gives up after ten seconds, says why, and subscribes afresh", async () => {
    feed = new TerminalFeed("m1", "pane:w1:p3");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    expect(feed.snapshot().control).toBe("starting");
    expect(subscribes()).toHaveLength(1);

    vi.advanceTimersByTime(9_750);
    expect(feed.snapshot().failure).toBeNull(); // still within the wait: no reason yet
    hub.sent = [];
    vi.advanceTimersByTime(500);
    expect(feed.snapshot().failure).toBe(t("lib-terminal.not_answering", { name: "Mac Studio" }));
    expect(feed.snapshot().loaded).toBe(true); // the reason, not a spinner
    expect(feed.snapshot().control).toBe("starting"); // still taking it over between tries, not "View only"
    expect(types()).toEqual(["terminal_unsubscribe"]); // the hub drops it: the next one has it ask the node again

    vi.advanceTimersByTime(1_250); // the backoff's first second
    expect(subscribes()).toHaveLength(1);
    expect(subscribes()[0].control).toEqual({ cols: 100, rows: 30 });
    expect(subscribes()[0].epoch).toBeUndefined(); // from a whole frame
    expect(feed.snapshot().control).toBe("starting");

    emit("terminal_control", { machine_id: "m1", session_id: "pane:w1:p3", state: "active" });
    emit("terminal", { machine_id: "m1", session_id: "pane:w1:p3", epoch: "e1", seq: 1, full: true, cols: 100, rows: 30, data: btoa("$ ") });
    expect(feed.snapshot().failure).toBeNull();
    expect(feed.driving).toBe(true);
    hub.sent = [];
    vi.advanceTimersByTime(20_000);
    expect(types()).not.toContain("terminal_unsubscribe"); // answered: an idle shell that sends nothing is not given up on
  });

  it("Retry before any frame drops the unanswered subscription first", async () => {
    feed = new TerminalFeed("m1", "pane:w1:p3");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    hub.sent = [];
    feed.retry();
    expect(types()).toEqual(["terminal_unsubscribe", "terminal_subscribe"]);
  });

  it("subscribes again as soon as the computer is back online", async () => {
    hub.machines = [{ id: "m1", name: "Mac Studio", online: false }];
    feed = new TerminalFeed("m1", "pane:w1:p3");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    for (let i = 0; i < 4; i++) {
      // the hub answers each at once: its node is gone (the backoff grows: 1, 2, 4, 8 seconds)
      emit("terminal", { machine_id: "m1", session_id: "pane:w1:p3", error: "m1: offline" });
      vi.advanceTimersByTime(2 ** i * 1000 + 250);
    }
    emit("terminal", { machine_id: "m1", session_id: "pane:w1:p3", error: "m1: offline" });
    expect(feed.snapshot().failure).toBe(t("lib-terminal.offline", { name: "Mac Studio" })); // in the page's words, not the hub's
    expect(feed.snapshot().control).toBe("starting"); // it takes the terminal over once the computer is back
    hub.sent = [];
    vi.advanceTimersByTime(1_000);
    expect(subscribes()).toHaveLength(0); // the next try is 15 seconds away

    hub.machines = [{ id: "m1", name: "Mac Studio", online: true }];
    vi.advanceTimersByTime(250);
    expect(subscribes()).toHaveLength(1);
    expect(subscribes()[0].control).toEqual({ cols: 100, rows: 30 });
  });
});

function deferredScreen() {
  let resolve!: (value: { text: string }) => void;
  const promise = new Promise<{ text: string }>((done) => { resolve = done; });
  return { promise, resolve };
}

describe("the single-pane stream and screen", () => {
  const address = { machine_id: "m1", session_id: "s1" };
  let feed: TerminalFeed;
  let host: HTMLDivElement;

  const subscriptions = () => hub.sent.filter((m) => m.type === "terminal_subscribe");
  const frame = (seq: number, text: string, full = false, epoch = "e1") =>
    emit("terminal", { ...address, epoch, seq, full, cols: 80, rows: 24, data: btoa(text) });
  const writes = () => typed.writes.map((data) => typeof data === "string" ? data : new TextDecoder().decode(data));

  async function open(watch = true) {
    feed = new TerminalFeed("m1", "s1", { drive: !watch });
    host = document.createElement("div");
    const grid = host.appendChild(document.createElement("div"));
    grid.className = "xterm-screen";
    grid.style.width = "800px";
    grid.style.height = "480px";
    vi.spyOn(grid, "getBoundingClientRect").mockReturnValue(DOMRect.fromRect({ width: 800, height: 480 }));
    await feed.mount(host, document.createElement("div"));
  }

  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("ResizeObserver", class {
      observe() {}
      unobserve() {}
      disconnect() {}
    });
    hub.open = true;
    hub.conn = "online";
    hub.features = ["terminal_stream", "terminal_control", "terminal_scroll", "terminal_mouse"];
    hub.sent = [];
    hub.machines = [];
    hub.listeners.clear();
    typed.wheel = null;
    typed.writes = [];
    typed.disposed = 0;
    screenAPI.mockReset();
    localStorage.clear();
  });

  afterEach(() => {
    feed?.dispose();
    hub.features = ["terminal_stream", "terminal_control"];
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("continues from the last accepted frame after hello and requests a whole screen on a gap", async () => {
    await open();
    frame(1, "whole", true);
    frame(2, "first diff");
    emit("hello", {});
    expect(subscriptions().at(-1)).toEqual({ ...address, type: "terminal_subscribe", epoch: "e1", after_seq: 2 });

    frame(2, "duplicate");
    frame(3, "next diff");
    frame(5, "gap");
    frame(6, "stray tail");
    expect(subscriptions()).toHaveLength(3);
    expect(subscriptions().at(-1)).toEqual({ ...address, type: "terminal_subscribe" });
    frame(1, "replacement", true, "e2");
    expect(writes()).toEqual(["whole", "first diff", "next diff", "replacement"]);
  });

  it("keeps the watched grid fixed above history and replays from the latest whole frame", async () => {
    await open();
    frame(1, "visible", true);
    expect(feed.snapshot()).toMatchObject({ pinned: true, cols: 80, rows: 24 });
    expect(host.style.width).toBe("800px");
    screenAPI.mockResolvedValue({ text: "older", has_more: true });

    await feed.loadOlder();
    expect(screenAPI).toHaveBeenCalledWith("/sessions/m1/s1/screen/before", expect.objectContaining({
      json: { anchor: ["prompt"], lines: 200, loaded: 1, format: "ansi" },
    }));
    expect(feed.snapshot()).toMatchObject({ paused: true, hasOlder: true, older: [{ runs: [{ text: "older" }] }] });
    frame(2, "first diff");
    frame(3, "whole while paused", true);
    frame(4, "later diff");
    expect(writes()).toEqual(["visible"]);
    feed.resume();
    expect(writes()).toEqual(["visible", "whole while paused", "later diff"]);
    expect(feed.snapshot()).toMatchObject({ paused: false, older: [] });
  });

  it("requests a fresh frame when the paused backlog outgrows its byte limit", async () => {
    await open();
    frame(1, "visible", true);
    screenAPI.mockResolvedValue({ text: "older" });
    await feed.loadOlder();
    frame(2, " ".repeat((4 << 20) + 1));
    expect(writes()).toEqual(["visible"]);

    feed.resume();
    expect(subscriptions().at(-1)).toEqual({ ...address, type: "terminal_subscribe" });
    frame(3, "tail from before the restart");
    frame(1, "current", true, "e2");
    expect(writes()).toEqual(["visible", "current"]);
  });

  it("keeps polling an older node after streaming is refused and renders its plain LF rows", async () => {
    screenAPI.mockResolvedValue({ text: "one\ntwo\n", status: "running" });
    await open();
    feed.setWrap(true);
    emit("terminal", { ...address, error: "unknown method", unsupported: true });
    await vi.advanceTimersByTimeAsync(TICK_MS + 20);
    expect(screenAPI).toHaveBeenCalledWith("/sessions/m1/s1/screen?format=ansi&lines=30", expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(writes()).toEqual(["\x1b[?25lone\r\ntwo"]);
    expect(feed.snapshot()).toMatchObject({
      mode: "poll", ready: true, loaded: true, pinned: false,
      screen: { rows: [{ runs: [{ text: "one" }] }, { runs: [{ text: "two" }] }], cursor: null },
    });
    expect(subscriptions()).toHaveLength(1);
  });

  it("lets the page scroll while watching and coalesces driving wheel input at the first cell", async () => {
    await open();
    const wheel = (deltaY: number, clientX: number) => new WheelEvent("wheel", {
      deltaY, deltaMode: WheelEvent.DOM_DELTA_LINE, clientX, clientY: 21, cancelable: true,
    });
    const watched = wheel(-1, 81);
    expect(typed.wheel?.(watched)).toBe(false);
    expect(watched.defaultPrevented).toBe(false);
    feed.setWants(true);
    emit("terminal_control", { ...address, state: "active" });
    hub.sent = [];

    const driven = wheel(-1, 81);
    expect(typed.wheel?.(driven)).toBe(false);
    expect(driven.defaultPrevented).toBe(true);
    typed.wheel?.(wheel(-2, 121));
    expect(hub.sent).toEqual([]);
    vi.advanceTimersByTime(50);
    expect(hub.sent).toEqual([{ ...address, type: "terminal_input", scroll: 3, at: [10, 1] }]);
  });

  it("allows Shift+drag selection while driving and clears selection when the program receives the pointer", async () => {
    await open(false);
    emit("terminal_control", { ...address, state: "active" });
    hub.sent = [];
    const pagePress = vi.fn<(event: MouseEvent) => void>();
    host.addEventListener("mousedown", pagePress);
    const mouse = { bubbles: true, cancelable: true, buttons: 1, clientX: 5, clientY: 5 };
    host.dispatchEvent(new MouseEvent("mousedown", { ...mouse, shiftKey: true }));
    expect(pagePress).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ shiftKey: false }));
    expect(hub.sent).toEqual([]);

    feed.selectAll();
    expect(feed.snapshot().selection).toBe(true);
    expect(feed.selectedText()).toBe("prompt");
    host.dispatchEvent(new MouseEvent("mousedown", mouse));
    expect(feed.snapshot().selection).toBe(false);
    expect(feed.hasSelection()).toBe(false);
    expect(hub.sent).toEqual([{ ...address, type: "terminal_input", mouse: { action: "down", at: [0, 0], button: "left", mods: 0 } }]);
  });

  it("finds matches across the watched screen and history, then drops a match removed by resuming", async () => {
    hub.features = [];
    screenAPI.mockResolvedValueOnce({ text: "new match" }).mockResolvedValueOnce({ text: "older match" });
    await open();
    feed.setWrap(true);
    await feed.loadOlder();
    feed.find("match", false, 0);
    expect(feed.snapshot().find).toEqual({ index: 1, count: 2 });
    feed.find("match", false, 1);
    expect(feed.snapshot().find).toEqual({ index: 0, count: 2 });
    feed.resume();
    expect(feed.snapshot().find).toEqual({ index: -1, count: 1 });
    feed.clearFind();
    expect(feed.snapshot()).toMatchObject({ find: null, marks: null });
  });

  it("ignores a canceled history response after loading history again", async () => {
    await open();
    frame(1, "visible", true);
    const first = deferredScreen();
    const second = deferredScreen();
    screenAPI.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    const firstPage = feed.loadOlder();
    feed.resume();
    expect(screenAPI.mock.calls[0][1].signal?.aborted).toBe(true);
    const secondPage = feed.loadOlder();
    first.resolve({ text: "obsolete" });
    await firstPage;
    expect(feed.snapshot()).toMatchObject({ paused: true, loadingOlder: true, older: [] });

    second.resolve({ text: "current" });
    await secondPage;
    expect(feed.snapshot()).toMatchObject({ paused: true, loadingOlder: false, older: [{ runs: [{ text: "current" }] }] });
  });

  it("unsubscribes once and discards queued wheel events and late hub messages on disposal", async () => {
    await open(false);
    emit("terminal_control", { ...address, state: "active" });
    typed.wheel?.(new WheelEvent("wheel", { deltaY: -1, deltaMode: 1 }));
    hub.sent = [];
    const observed = vi.fn();
    feed.subscribe(observed);
    feed.dispose();
    feed.dispose();
    emit("hello", {});
    frame(1, "late", true);
    vi.advanceTimersByTime(1000);
    expect(hub.sent).toEqual([{ ...address, type: "terminal_unsubscribe" }]);
    expect([...hub.listeners.values()].every((listeners) => listeners.size === 0)).toBe(true);
    expect(typed.disposed).toBe(1);
    expect(typed.writes).toEqual([]);
    expect(observed).not.toHaveBeenCalled();
  });

  it("aborts an in-flight screen read when the terminal is disposed", async () => {
    hub.features = [];
    const pending = deferredScreen();
    screenAPI.mockReturnValue(pending.promise);
    await open();
    const signal = screenAPI.mock.calls[0][1].signal;
    const view = feed.snapshot();
    feed.dispose();
    expect(signal?.aborted).toBe(true);
    pending.resolve({ text: "late" });
    await pending.promise;
    expect(feed.snapshot()).toBe(view);
    expect(typed.writes).toEqual([]);
  });
});
