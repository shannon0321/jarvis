// @vitest-environment jsdom
// The key bar's ctrl / alt / shift do not outlive driving the pane: a disabled key cap gets no pointerup, so a modifier
// pressed (or tapped once, or locked) when control goes would otherwise turn the first key typed after it comes back
// into a chord — a plain "c" sent as Ctrl+C.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NO_MODIFIERS } from "../../../lib/terminal";
import { HINT_KEY } from "../../../lib/terminal-mode";

const hub = vi.hoisted(() => ({
  features: [] as string[],
  sent: [] as Record<string, unknown>[],
  listeners: new Map<string, Set<(m: Record<string, unknown>) => void>>(),
  typed: null as ((d: string) => void) | null,
}));

vi.mock("../../../lib/store", () => ({
  getState: () => ({ conn: "online", features: hub.features, machines: [], sessions: {} }),
  isOpen: () => true,
  send: (m: Record<string, unknown>) => void hub.sent.push(m),
  onHubEvent: (type: string, listener: (m: Record<string, unknown>) => void) => {
    if (!hub.listeners.has(type)) hub.listeners.set(type, new Set());
    hub.listeners.get(type)!.add(listener);
    return () => hub.listeners.get(type)?.delete(listener);
  },
}));

vi.mock("./cjk", () => ({ cjkFontStack: async () => null, terminalFontReady: async () => {} }));

vi.mock("./xterm", () => {
  const disposable = () => ({ dispose() {} });
  class Terminal {
    options: Record<string, unknown>;
    cols = 80;
    rows = 24;
    element = document.createElement("div");
    modes = { applicationCursorKeysMode: false };
    constructor(o: Record<string, unknown>) {
      this.options = { ...o };
    }
    onData(cb: (d: string) => void) {
      hub.typed = cb;
      return disposable();
    }
    parser = { registerCsiHandler: disposable };
    onResize = disposable;
    onWriteParsed = disposable;
    onSelectionChange = disposable;
    loadAddon() {}
    open() {}
    attachCustomKeyEventHandler() {}
    attachCustomWheelEventHandler() {}
    focus() {}
    blur() {}
    hasSelection() {
      return false;
    }
    resize() {}
    write() {}
    reset() {}
    dispose() {}
  }
  class FitAddon {
    proposeDimensions() {
      return { cols: 80, rows: 24 };
    }
  }
  class SearchAddon {
    onDidChangeResults = disposable;
  }
  class Addon {}
  return { Terminal, FitAddon, SearchAddon, ClipboardAddon: Addon, WebLinksAddon: Addon, matchTerminalWidths() {} };
});

import { TerminalFeed } from "./feed";
import { FullFeed } from "./full";

beforeEach(() => {
  hub.sent = [];
  hub.listeners.clear();
  hub.typed = null;
  localStorage.clear();
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
});
afterEach(() => { vi.unstubAllGlobals(); });

function emit(type: string, msg: Record<string, unknown>) {
  hub.listeners.get(type)?.forEach((listener) => listener({ type, ...msg }));
}

// All three modes can be active together. Exercise the entire reset on each loss of control.
const chords = {
  held: ["ctrl", "alt", "shift"],
  locked: ["shift", "ctrl", "alt"],
  once: ["alt", "shift", "ctrl"],
} as const;

function arm(feed: TerminalFeed | FullFeed, ctrl: keyof typeof chords) {
  const [held, locked, once] = chords[ctrl];
  feed.holdModifier(held);
  feed.tapModifier(locked, false);
  feed.tapModifier(locked, true);
  feed.tapModifier(once, false);
  expect(feed.snapshot().mods).toEqual({ [held]: "held", [locked]: "locked", [once]: "once", usedWhileHeld: false });
}

describe("TerminalFeed key-bar modifiers", () => {
  let feed: TerminalFeed;
  const event = (type: string, fields: Record<string, unknown>) => emit(type, { machine_id: "m1", session_id: "s1", ...fields });
  const inputs = () => hub.sent.filter((m) => m.type === "terminal_input" && typeof m.text === "string").map((m) => m.text);

  beforeEach(async () => {
    hub.features = ["terminal_stream", "terminal_control"];
    feed = new TerminalFeed("m1", "s1");
    await feed.mount(document.createElement("div"), document.createElement("div"));
    event("terminal_control", { state: "active" });
    expect(feed.snapshot().control).toBe("active");
  });
  afterEach(() => feed.dispose());

  it("spends a tapped Ctrl on the next key while driving", () => {
    feed.tapModifier("ctrl", false);
    hub.typed!("c");
    expect(inputs()).toEqual(["\x03"]);
    expect(feed.snapshot().mods).toEqual(NO_MODIFIERS);
  });

  it.each([
    ["taken", "held", () => event("terminal_control", { state: "taken" })],
    ["lost", "once", () => event("terminal_control", { state: "lost" })],
    ["busy", "locked", () => event("terminal_control", { state: "busy" })],
    ["the stream ended", "held", () => event("terminal", { error: "pane closed" })],
    ["watch-only chosen", "once", () => feed.watchOnly()],
    ["watching chosen", "locked", () => feed.setWants(false)],
  ] as const)("clears the chord on loss of control (%s)", (name, ctrl, lose) => {
    arm(feed, ctrl);
    lose();
    expect(feed.snapshot().control).not.toBe("active");
    expect(feed.snapshot().mods).toEqual(NO_MODIFIERS);
    if (name === "watching chosen") feed.setWants(true);
    event("terminal_control", { state: "active" });
    expect(feed.snapshot().control).toBe("active");
    hub.typed!("c");
    expect(inputs()).toEqual(["c"]);
  });
});

describe("FullFeed key-bar modifiers", () => {
  let feed: FullFeed;
  const inputs = () => hub.sent.filter((m) => m.type === "herdr_input").map((m) => m.data);
  const openId = () => hub.sent.filter((m) => m.type === "herdr_open").at(-1)!.id;
  function goLive() {
    expect(openId()).toBeDefined();
    emit("herdr_state", { id: openId(), cols: 80, rows: 24 });
    expect(feed.snapshot().control).toBe("active");
  }

  beforeEach(async () => {
    hub.features = ["herdr_client"];
    localStorage.setItem(HINT_KEY, "1");
    feed = new FullFeed("m1", "s1");
    await feed.mount(document.createElement("div"));
    feed.reconnect();
    goLive();
  });
  afterEach(() => feed.dispose());

  it("spends a tapped Ctrl on the next key while live", () => {
    feed.tapModifier("ctrl", false);
    hub.typed!("c");
    expect(inputs()).toEqual(["\x03"]);
    expect(feed.snapshot().mods).toEqual(NO_MODIFIERS);
  });

  it.each([
    ["the view ended", "held", () => emit("herdr_end", { id: openId(), error: "client exited" }), true],
    ["released", "once", () => feed.release(), true],
    ["reconnected", "locked", () => feed.reconnect(), false],
    ["the hub said hello again", "held", () => emit("hello", {}), false],
  ] as const)("clears the chord when input stops (%s)", (_, ctrl, end, needsReconnect) => {
    arm(feed, ctrl);
    end();
    expect(feed.snapshot().control).toBe("off");
    expect(feed.snapshot().mods).toEqual(NO_MODIFIERS);
    if (needsReconnect) feed.reconnect();
    goLive();
    hub.typed!("c");
    expect(inputs()).toEqual(["c"]);
  });
});
