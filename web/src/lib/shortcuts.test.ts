import { afterEach, describe, expect, it, vi } from "vitest";
import {
  chordOfEvent,
  chordParts,
  dispatchKey,
  eventChord,
  expandChord,
  focusKind,
  formatChord,
  LOCAL_SHORTCUTS,
  matchShortcuts,
  parseChord,
  passesToApp,
  platformOf,
  registerShortcut,
  runShortcut,
  SHORTCUTS,
  type Dispatchable,
  type KeyEventLike,
} from "./shortcuts";

const key = (k: string, mods: Partial<Pick<KeyEventLike, "ctrlKey" | "metaKey" | "altKey" | "shiftKey">> = {}, extra: Partial<KeyEventLike> = {}): KeyEventLike => ({
  key: k,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  shiftKey: false,
  ...mods,
  ...extra,
});
const ctrl = (k: string, more: Partial<KeyEventLike> = {}, extra: Partial<KeyEventLike> = {}) => key(k, { ctrlKey: true, ...more }, extra);
const cmd = (k: string, more: Partial<KeyEventLike> = {}, extra: Partial<KeyEventLike> = {}) => key(k, { metaKey: true, ...more }, extra);

describe("platform", () => {
  it("is a Mac for Apple platforms and Windows / Linux otherwise", () => {
    expect(platformOf({ platform: "MacIntel" })).toBe("mac");
    expect(platformOf({ userAgentData: { platform: "macOS" }, platform: "x" })).toBe("mac");
    expect(platformOf({ userAgent: "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X)" })).toBe("mac");
    expect(platformOf({ platform: "Linux x86_64" })).toBe("other");
    expect(platformOf({ platform: "Win32" })).toBe("other");
    expect(platformOf(undefined)).toBe("other");
  });
});

describe("chord parsing", () => {
  it("reads a chord into its parts", () => {
    expect(parseChord("Mod+Alt+Shift+Up")).toEqual({ alt: true, shift: true, key: "Up" });
    expect(parseChord("ctrl+shift+p")).toEqual({ alt: false, shift: true, key: "P" });
    expect(parseChord("Shift+Alt+mod+b")).toEqual({ alt: true, shift: true, key: "B" });
    expect(parseChord("cmd+,")).toEqual({ alt: false, shift: false, key: "," });
    expect(parseChord("Mod+enter")).toEqual({ alt: false, shift: false, key: "Enter" });
    expect(parseChord("Mod+f5")).toEqual({ alt: false, shift: false, key: "F5" });
    expect(parseChord("Mod+1-9")).toEqual({ alt: false, shift: false, key: "1-9" });
  });
  it("needs Mod and a key: a bare key is not a chord", () => {
    expect(parseChord("K")).toBeNull();
    expect(parseChord("Shift+K")).toBeNull();
    expect(parseChord("Alt+K")).toBeNull();
    expect(parseChord("Mod")).toBeNull();
    expect(parseChord("Mod+")).toBeNull();
    expect(parseChord("Mod+Esc")).toBeNull();
    expect(parseChord("Mod+Tab")).toBeNull();
    expect(parseChord("Mod+Hyper+K")).toBeNull();
    expect(parseChord("Mod+F13")).toBeNull();
  });
  it("expands the digits chord into its nine", () => {
    expect(expandChord("Mod+Alt+1-9")).toEqual(Array.from({ length: 9 }, (_, i) => `Mod+Alt+${i + 1}`));
    expect(expandChord("Mod+K")).toEqual(["Mod+K"]);
    expect(expandChord("nope")).toEqual([]);
  });
});

describe("chord formatting", () => {
  it("writes Ctrl / Alt / Shift on Windows and Linux", () => {
    expect(chordParts("Mod+Alt+Shift+Up", "other")).toEqual(["Ctrl", "Alt", "Shift", "↑"]);
    expect(formatChord("Mod+Shift+P", "other")).toBe("Ctrl+Shift+P");
    expect(formatChord("Mod+1-9", "other")).toBe("Ctrl+1–9");
  });
  it("writes ⌥⇧⌘ in Apple's order on a Mac", () => {
    expect(chordParts("Mod+Alt+Shift+Up", "mac")).toEqual(["⌥", "⇧", "⌘", "↑"]);
    expect(formatChord("Mod+K", "mac")).toBe("⌘K");
    expect(formatChord("Mod+Alt+Left", "mac")).toBe("⌥⌘←");
    expect(formatChord("Mod+,", "mac")).toBe("⌘,");
  });
  it("is empty for something that is not a chord", () => {
    expect(chordParts("K", "mac")).toEqual([]);
  });
});

describe("keyboard events", () => {
  it("takes Ctrl as Mod on Windows / Linux and ⌘ as Mod on a Mac, not the other way round", () => {
    expect(chordOfEvent(ctrl("k"), "other")).toBe("Mod+K");
    expect(chordOfEvent(cmd("k"), "other")).toBeNull();
    expect(chordOfEvent(cmd("k"), "mac")).toBe("Mod+K");
    // ⌃K on a Mac is the terminal's (kill line)
    expect(chordOfEvent(ctrl("k"), "mac")).toBeNull();
    expect(chordOfEvent(ctrl("k", { metaKey: true }), "mac")).toBeNull();
  });
  it("is nothing without Mod: bare keys, Shift and Alt alone", () => {
    expect(chordOfEvent(key("k"), "other")).toBeNull();
    expect(chordOfEvent(key("K", { shiftKey: true }), "other")).toBeNull();
    expect(chordOfEvent(key("k", { altKey: true }), "mac")).toBeNull();
    expect(chordOfEvent(key("Enter", { shiftKey: true }), "other")).toBeNull();
  });
  it("is nothing while only a modifier is down, or for keys chords do not use", () => {
    expect(chordOfEvent(ctrl("Control"), "other")).toBeNull();
    expect(chordOfEvent(cmd("Meta"), "mac")).toBeNull();
    expect(chordOfEvent(ctrl("Escape"), "other")).toBeNull();
    expect(chordOfEvent(ctrl("Tab"), "other")).toBeNull();
  });
  it("names a key by its position when Option composed or Shift changed what it types", () => {
    expect(chordOfEvent(cmd("∫", { altKey: true }, { code: "KeyB" }), "mac")).toBe("Mod+Alt+B");
    expect(chordOfEvent(ctrl("!", { shiftKey: true }, { code: "Digit1" }), "other")).toBe("Mod+Shift+1");
    expect(chordOfEvent(ctrl("<", { shiftKey: true }, { code: "Comma" }), "other")).toBe("Mod+Shift+,");
    expect(chordOfEvent(ctrl("ArrowUp", { altKey: true, shiftKey: true }, { code: "ArrowUp" }), "other")).toBe("Mod+Alt+Shift+Up");
    expect(chordOfEvent(ctrl("ArrowLeft", { altKey: true }), "other")).toBe("Mod+Alt+Left");
    expect(chordOfEvent(ctrl("Enter", { shiftKey: true }), "other")).toBe("Mod+Shift+Enter");
  });
  it("follows the layout's labels for letters", () => {
    // Dvorak: the key at KeyJ's position types "c"
    expect(chordOfEvent(ctrl("c", {}, { code: "KeyJ" }), "other")).toBe("Mod+C");
  });
  it("does not take AltGr (Ctrl+Alt on some layouts) for Mod+Alt", () => {
    const altGr = ctrl("@", { altKey: true }, { code: "KeyQ", getModifierState: (k: string) => k === "AltGraph" });
    expect(chordOfEvent(altGr, "other")).toBeNull();
    expect(eventChord(altGr, "other")?.mod).toBe(false);
  });
  it("keeps the chord of a key without Mod for the settings to answer", () => {
    expect(eventChord(key("k"), "other")).toEqual({ alt: false, shift: false, key: "K", mod: false });
  });
});

describe("the registry", () => {
  it("has a Chinese label, a valid default chord and a scope for every command, each id once and each chord once in its scope", () => {
    const ids = new Set<string>();
    const chords = new Map<string, string>();
    for (const s of SHORTCUTS) {
      expect(s.label).toMatch(/[一-鿿]/);
      expect(parseChord(s.chord), s.id).not.toBeNull();
      expect(["global", "session", "sidebar"]).toContain(s.scope);
      expect(ids.has(s.id)).toBe(false);
      ids.add(s.id);
      for (const c of expandChord(s.chord)) {
        // one chord may serve an Agent's page and, where that command does not apply, the whole app
        expect(chords.get(c), `${s.id} ${c}`).not.toBe(s.scope);
        chords.set(c, s.scope);
      }
    }
  });
  it("carries the default keymap", () => {
    const defaults = Object.fromEntries(SHORTCUTS.map((s) => [s.id, s.chord]));
    expect(defaults).toMatchObject({
      jump: "Mod+K",
      commands: "Mod+Shift+P",
      rail: "Mod+\\",
      "next-need": "Mod+J",
      "terminal-chat": "Mod+Alt+J",
      "terminal-mode": "Mod+Alt+F",
      "right-panel": "Mod+B",
      maximize: "Mod+Shift+Enter",
      "focus-input": "Mod+I",
      settings: "Mod+,",
      machine: "Mod+1-9",
      "prev-tab": "Mod+Alt+Left",
      "next-tab": "Mod+Alt+Right",
      help: "Mod+/",
    });
  });
});

// ── the dispatcher ───────────────────────────────────────

function event(e: KeyEventLike, target?: unknown): Dispatchable & { prevented: boolean; stopped: boolean } {
  const out = {
    ...e,
    target,
    prevented: false,
    stopped: false,
    defaultPrevented: false,
    preventDefault() {
      out.prevented = true;
    },
    stopPropagation() {
      out.stopped = true;
    },
  };
  return out;
}

/** An element as `closest` sees it: it matches the selectors that mention one of `kinds`. */
const el = (...kinds: string[]) => ({ closest: (sel: string) => (kinds.some((k) => sel.includes(k)) ? {} : null) });
const terminal = el(".xterm", "textarea");
const input = el("input, textarea");
const page = el();

const cleanups: (() => void)[] = [];
const on = (id: string, run: Parameters<typeof registerShortcut>[1]) => cleanups.push(registerShortcut(id, run));
afterEach(() => {
  while (cleanups.length) cleanups.pop()!();
});

describe("focus", () => {
  it("tells the terminal from a text field from the page", () => {
    expect(focusKind(terminal)).toBe("terminal");
    expect(focusKind(input)).toBe("input");
    expect(focusKind(page)).toBe("page");
    expect(focusKind(null)).toBe("page");
    expect(focusKind(undefined)).toBe("page");
    expect(focusKind({ isContentEditable: true, closest: () => null })).toBe("input");
    // a window or document as the target
    expect(focusKind({})).toBe("page");
  });
});

describe("dispatching a key", () => {
  it("runs the command, and consumes the event so the browser (and xterm) leave it", () => {
    const run = vi.fn();
    on("jump", run);
    const e = event(ctrl("k"), page);
    expect(dispatchKey(e, { platform: "other" })).toBe(true);
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ focus: "page" }));
    expect(e.prevented).toBe(true);
    expect(e.stopped).toBe(true);
  });
  it("fires while typing in a text field: every chord has Mod, so it is never a character", () => {
    const run = vi.fn();
    on("jump", run);
    const e = event(ctrl("k"), input);
    expect(dispatchKey(e, { platform: "other" })).toBe(true);
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ focus: "input" }));
    expect(e.prevented).toBe(true);
  });
  it("fires in the terminal (Ctrl+K opens the palette, not ^K), saying so", () => {
    const run = vi.fn();
    on("jump", run);
    const e = event(ctrl("k"), terminal);
    expect(dispatchKey(e, { platform: "other" })).toBe(true);
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ focus: "terminal" }));
    expect(e.prevented).toBe(true);
  });
  it("leaves herdr's prefix to herdr in the full surface (Ctrl+B is 右侧面板 elsewhere), and only there", () => {
    const run = vi.fn();
    on("right-panel", run);
    const full = el("[data-herdr-full]", ".xterm", "textarea");
    const inFull = event(ctrl("b"), full);
    expect(dispatchKey(inFull, { platform: "other" })).toBe(false);
    expect(inFull.prevented).toBe(false);
    expect(run).not.toHaveBeenCalled();
    // the single-pane terminal and the page keep it
    expect(dispatchKey(event(ctrl("b"), terminal), { platform: "other" })).toBe(true);
    expect(dispatchKey(event(ctrl("b"), page), { platform: "other" })).toBe(true);
    expect(run).toHaveBeenCalledTimes(2);
    // another chord of the registry is still Persona's in the full surface
    const jump = vi.fn();
    on("jump", jump);
    expect(dispatchKey(event(ctrl("k"), full), { platform: "other" })).toBe(true);
    expect(jump).toHaveBeenCalledTimes(1);
  });
  it("leaves bare keys alone, in a text field and in the terminal", () => {
    const run = vi.fn();
    for (const id of SHORTCUTS.map((s) => s.id)) on(id, run);
    for (const target of [input, terminal, page]) {
      for (const k of [key("k"), key("K", { shiftKey: true }), key("b", { altKey: true }), key("Enter", { shiftKey: true }), key("ArrowUp", { altKey: true }), key("1"), key(",")]) {
        const e = event(k, target);
        expect(dispatchKey(e, { platform: "other" })).toBe(false);
        expect(e.prevented).toBe(false);
      }
    }
    expect(run).not.toHaveBeenCalled();
  });
  it("leaves a Mod key that is nobody's alone (Ctrl+C reaches the terminal)", () => {
    for (const id of SHORTCUTS.map((s) => s.id)) on(id, vi.fn());
    for (const k of ["c", "v", "x", "a", "d", "z", "t", "w"]) {
      const e = event(ctrl(k), terminal);
      expect(dispatchKey(e, { platform: "other" })).toBe(false);
      expect(e.prevented).toBe(false);
    }
  });
  it("leaves a command alone that nothing handles here", () => {
    const e = event(ctrl("k"), page);
    expect(dispatchKey(e, { platform: "other" })).toBe(false);
    expect(e.prevented).toBe(false);
  });
  it("leaves the key alone when the command says it does not apply", () => {
    const run = vi.fn(() => false);
    on("next-need", run);
    const e = event(ctrl("j"), page);
    expect(dispatchKey(e, { platform: "other" })).toBe(false);
    expect(run).toHaveBeenCalled();
    expect(e.prevented).toBe(false);
    expect(e.stopped).toBe(false);
  });
  it("has one command for ⌘J, the next question, also over a dialog, and the terminal on ⌥⌘J", () => {
    const need = vi.fn(), terminal = vi.fn();
    on("terminal-chat", terminal);
    on("next-need", need);
    expect(dispatchKey(event(ctrl("j"), page), { platform: "other", overlay: true })).toBe(true);
    expect([need.mock.calls.length, terminal.mock.calls.length]).toEqual([1, 0]);
    expect(dispatchKey(event(ctrl("j", { altKey: true }, { code: "KeyJ" }), page), { platform: "other" })).toBe(true);
    expect([need.mock.calls.length, terminal.mock.calls.length]).toEqual([1, 1]);
    const chords = SHORTCUTS.map((s) => s.chord);
    expect(new Set(chords).size).toBe(chords.length);
  });
  it("hands the digit to the machine command", () => {
    const run = vi.fn();
    on("machine", run);
    expect(dispatchKey(event(ctrl("3", {}, { code: "Digit3" }), page), { platform: "other" })).toBe(true);
    expect(run).toHaveBeenLastCalledWith(expect.objectContaining({ digit: 3 }));
    expect(dispatchKey(event(ctrl("0", {}, { code: "Digit0" }), page), { platform: "other" })).toBe(false);
    expect(dispatchKey(event(ctrl("3", { altKey: true }, { code: "Digit3" }), page), { platform: "other" })).toBe(false);
  });
  it("focuses the waiting card on its default chord, Mod+Alt+Enter — free of the other commands", () => {
    const run = vi.fn();
    on("focus-card", run);
    expect(SHORTCUTS.filter((s) => s.id !== "focus-card").some((s) => expandChord(s.chord).includes("Mod+Alt+Enter"))).toBe(false);
    expect(dispatchKey(event(ctrl("Enter", { altKey: true }), input), { platform: "other" })).toBe(true);
    expect(run).toHaveBeenCalledTimes(1);
  });
  it("does not run during an IME composition or for an event someone already handled", () => {
    const run = vi.fn();
    on("jump", run);
    expect(dispatchKey(event(ctrl("k", {}, { isComposing: true }), input), { platform: "other" })).toBe(false);
    expect(dispatchKey(event(ctrl("k", {}, { keyCode: 229 }), input), { platform: "other" })).toBe(false);
    const handled = event(ctrl("k"), input);
    handled.defaultPrevented = true;
    expect(dispatchKey(handled, { platform: "other" })).toBe(false);
    expect(run).not.toHaveBeenCalled();
  });
  it("runs only the commands that work over a dialog while one is open", () => {
    const jump = vi.fn();
    const panel = vi.fn();
    on("jump", jump);
    on("right-panel", panel);
    expect(dispatchKey(event(ctrl("b"), page), { platform: "other", overlay: true })).toBe(false);
    expect(dispatchKey(event(ctrl("k"), page), { platform: "other", overlay: true })).toBe(true);
    expect(panel).not.toHaveBeenCalled();
    expect(jump).toHaveBeenCalledTimes(1);
  });
  it("runs a held key once", () => {
    const toggle = vi.fn();
    on("right-panel", toggle);
    const held = (e: KeyEventLike) => event({ ...e, repeat: true }, page);
    const b = held(ctrl("b"));
    expect(dispatchKey(b, { platform: "other" })).toBe(true);
    expect(b.prevented).toBe(true);
    expect(toggle).not.toHaveBeenCalled();
  });
});

describe("the terminal's passthrough decision", () => {
  it("hands registered chords to the app: Ctrl+K is not sent to the program", () => {
    on("jump", vi.fn());
    expect(passesToApp(ctrl("k"), undefined, "other")).toBe(true);
    expect(passesToApp(cmd("k"), undefined, "mac")).toBe(true);
    // ⌃K on a Mac is the program's
    expect(passesToApp(ctrl("k"), undefined, "mac")).toBe(false);
  });
  it("does the same for the keypress and keyup of the key", () => {
    on("jump", vi.fn());
    expect(passesToApp(ctrl("k", {}, { type: "keypress" }), undefined, "other")).toBe(true);
    expect(passesToApp(ctrl("k", {}, { type: "keyup" }), undefined, "other")).toBe(true);
  });
  it("keeps the program's keys: bare keys, Ctrl+C, Ctrl+R, Ctrl+Z, Alt+B", () => {
    for (const id of SHORTCUTS.map((s) => s.id)) on(id, vi.fn());
    expect(passesToApp(key("k"), undefined, "other")).toBe(false);
    expect(passesToApp(key("Enter", { shiftKey: true }), undefined, "other")).toBe(false);
    for (const k of ["c", "r", "z", "d", "a", "l", "u", "w"]) expect(passesToApp(ctrl(k), undefined, "other"), k).toBe(false);
    expect(passesToApp(key("b", { altKey: true }), undefined, "other")).toBe(false);
  });
  it("does not take a chord nothing handles (no shell mounted)", () => {
    expect(passesToApp(ctrl("k"), undefined, "other")).toBe(false);
  });
  it("leaves an IME composition to xterm", () => {
    on("jump", vi.fn());
    expect(passesToApp(ctrl("k", {}, { isComposing: true }), undefined, "other")).toBe(false);
    expect(passesToApp(ctrl("k", {}, { keyCode: 229 }), undefined, "other")).toBe(false);
  });
  it("matches the command a key is for", () => {
    expect(matchShortcuts(ctrl("p", { shiftKey: true }), undefined, "other")[0]?.def.id).toBe("commands");
    expect(matchShortcuts(ctrl("q"), undefined, "other")).toEqual([]);
  });
});

describe("running a command by id (the palette)", () => {
  it("runs the handler, and reports a command that is not here or does not apply", () => {
    const run = vi.fn();
    on("settings", run);
    expect(runShortcut("settings")).toBe(true);
    expect(run).toHaveBeenCalledWith({ focus: "page" });
    on("help", () => false);
    expect(runShortcut("help")).toBe(false);
    expect(runShortcut("jump")).toBe(false);
  });
});

describe("keys a component handles itself (the terminal's find bar)", () => {
  it("are no command's default, and a key they use never reaches the app from the terminal", () => {
    for (const platform of ["mac", "other"] as const) {
      for (const l of LOCAL_SHORTCUTS) {
        for (const s of SHORTCUTS) expect(expandChord(s.chord)).not.toContain(l.chord[platform]);
      }
    }
    for (const id of SHORTCUTS.map((s) => s.id)) on(id, vi.fn());
    expect(passesToApp(ctrl("f", { shiftKey: true }), undefined, "other")).toBe(false);
    expect(passesToApp(ctrl("f"), undefined, "other")).toBe(false);
    expect(passesToApp(cmd("f"), undefined, "mac")).toBe(false);
    const e = event(ctrl("f", { shiftKey: true }), terminal);
    expect(dispatchKey(e, { platform: "other" })).toBe(false);
    expect(e.prevented).toBe(false);
  });
});

describe("opening Persona (#5581)", () => {
  it("is a global command on Mod+Alt+P, free of the other commands on both platforms", () => {
    const def = SHORTCUTS.find((s) => s.id === "persona")!;
    expect(def).toMatchObject({ chord: "Mod+Alt+P", scope: "global", label: "打开 Persona" });
    expect(def.overlay).toBeFalsy();
    expect(SHORTCUTS.filter((o) => o.id !== "persona").some((o) => expandChord(o.chord).includes(def.chord))).toBe(false);
    expect(formatChord(def.chord, "mac")).toBe("⌥⌘P");
    expect(formatChord(def.chord, "other")).toBe("Ctrl+Alt+P");
  });
  it("⌥⌘P / Ctrl+Alt+P runs it, also when ⌥ composed the key into π", () => {
    const run = vi.fn();
    on("persona", run);
    expect(dispatchKey(event(ctrl("p", { altKey: true }, { code: "KeyP" }), page), { platform: "other" })).toBe(true);
    expect(dispatchKey(event(cmd("π", { altKey: true }, { code: "KeyP" }), page), { platform: "mac" })).toBe(true);
    expect(run).toHaveBeenCalledTimes(2);
    // not with a dialog or the palette open, and Mod+Shift+P is still the palette's
    expect(dispatchKey(event(ctrl("p", { altKey: true }, { code: "KeyP" }), page), { platform: "other", overlay: true })).toBe(false);
    expect(matchShortcuts(ctrl("p", { shiftKey: true }), undefined, "other")[0]?.def.id).toBe("commands");
  });
});
