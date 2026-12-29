// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { onOverlayEntry, useCloseOnBack } from "../lib/back-close";
import {
  closePalette,
  getPalette,
  openPalette,
  registerContextCommands,
  setPaletteQuery,
  usePalette,
} from "../lib/palette";
import { navigate } from "../lib/router";
import { NARROW } from "../lib/viewport";
import { Palette } from "./Palette";
import { closeHelp, toggleHelp, useHelpOpen } from "../lib/shortcut-help";
import { helpKey, paletteKey } from "../lib/use-shortcuts";
import { registerShortcut } from "../lib/shortcuts";
import { ShortcutHelp } from "./ShortcutHelp";
import type { Machine, Session } from "../lib/types";
import { setToken } from "../lib/api";
import { refreshAgentsDisplay } from "../lib/agents-display";
import { getState, reset } from "../lib/store";
import { t } from "../i18n";
import { setSideFold } from "../lib/side-fold";
import type { RuntimeSearchSnapshot } from "../lib/runtime-search";
import { mergeRuntimeHits, mergeRuntimeSession } from "./palette/RuntimeSearchResults";
import { isolateBlock, patched } from "../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
// the screen's width, read through matchMedia (lib/viewport.ts keeps one list per query and reads `matches` each time)
const backStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const screen = vi.hoisted(() => ({ narrow: true, query: "(max-width: 1023px)" }));
vi.hoisted(() => {
  backStubs.matchMedia = (query: string) => ({
    get matches() {
      return query === screen.query && screen.narrow;
    },
    addEventListener() {},
    removeEventListener() {},
  });
});
// the modules read the colour scheme when they load
const a11yStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  a11yStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
const agentsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  agentsStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  // jsdom lays nothing out: the palette keeps its active row in view
  (g.Element as { prototype: { scrollIntoView?: () => void } }).prototype.scrollIntoView = () => {};
});
const { getState: getStateAgents, reset: resetAgents } = await import("../lib/store");
const { closePalette: closePaletteAgents, getPalette: getPaletteAgents, openPalette: openPaletteAgents, setPaletteQuery: setPaletteQueryAgents } = await import("../lib/palette");
const { t: tAgents } = await import("../i18n");
const { Palette: PaletteAgents } = await import("./Palette");
// the palette imports lib/agent-search.ts with the first query typed, and the Filter's menu with its first click: loaded
// here first, so those imports are answered from the module cache however busy the test run is
await import("../lib/agent-search");
await import("./palette/AgentConditionsMenu");
const runtimeSearchStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  runtimeSearchStubs.matchMedia = (() => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  runtimeSearchStubs.scrollIntoView = () => {};
});
await import("../lib/runtime-search");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Back on a narrow screen (#1996, #11442): the palette closes first, as the drawer and the sheets do. Opening it pushes an
// entry, a pick that goes to a page takes that entry over (Back from the page lands where the palette opened), and a
// sheet a command opens reuses it. A wide screen's palette writes no history.
describe("back", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = backStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  let host: HTMLDivElement;

  let root: Root;

  let showSheet: (open: boolean) => void = () => {};

  /** A sheet as Dialog is on a phone: Back closes it. */
  function Sheet() {
    const [open, setOpen] = useState(false);
    showSheet = setOpen;
    useCloseOnBack(open, () => setOpen(false));
    return open ? <div data-testid="sheet" /> : null;
  }

  function Shell() {
    const { open } = usePalette();
    return (
      <>
        <Palette open={open} onClose={closePalette} onNewAgent={() => {}} />
        <Sheet />
      </>
    );
  }

  const option = (name: string) => [...document.querySelectorAll<HTMLElement>("[role=option]")].find((o) => o.textContent?.includes(name));

  const sheetShown = () => document.querySelector("[data-testid=sheet]") !== null;

  const popped = () => new Promise<void>((resolve) => {
    window.addEventListener("popstate", () => resolve(), { once: true });
  });

  const back = () => act(async () => {
    const done = popped();
    history.back();
    await done;
  });

  beforeEach(() => {
    screen.narrow = true;
    vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([{}] as unknown as DOMRectList);
    Element.prototype.scrollIntoView ??= () => {};
    // a fresh entry on top, so no entry is ahead of the current one and history.length counts what is under it
    history.pushState(null, "", "/agents");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() => root.render(<Shell />));
  });

  afterEach(() => {
    act(() => closePalette());
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
  });

  describe("the palette and Back on a narrow screen", () => {
    it("pushes one overlay entry and closes on Back without leaving the page", async () => {
      expect(screen.query).toBe(NARROW);
      const before = history.length;
      act(() => openPalette("jump"));
      expect(document.querySelector("[role=dialog]")).not.toBeNull();
      expect(history.length).toBe(before + 1);
      expect(onOverlayEntry()).toBe(true);
      expect(location.pathname).toBe("/agents");
      await back();
      expect(getPalette().open).toBe(false);
      expect(onOverlayEntry()).toBe(false);
      expect(location.pathname).toBe("/agents");
    });

    it("closed from the page, takes its entry back off", async () => {
      act(() => openPalette("jump"));
      const done = popped();
      act(() => closePalette());
      await act(() => done);
      expect(onOverlayEntry()).toBe(false);
      expect(location.pathname).toBe("/agents");
    });

    it("a pick that goes to a page replaces its entry instead of stacking a copy of this page under the new one", async () => {
      const off = registerContextCommands(() => [{ id: "test:go", section: "测试", title: "去设置页", run: () => navigate({ name: "settings" }) }]);
      try {
        act(() => openPalette("command"));
        const opened = history.length;
        await act(async () => option("去设置页")!.click());
        expect(getPalette().open).toBe(false);
        expect(location.pathname).toBe("/settings");
        expect(history.length).toBe(opened);
        expect(onOverlayEntry()).toBe(false);
        // one Back lands where the palette opened
        await back();
        expect(location.pathname).toBe("/agents");
        expect(onOverlayEntry()).toBe(false);
      } finally {
        off();
      }
    });

    it("a command that opens a sheet hands its entry over: one entry, and Back closes the sheet", async () => {
      const off = registerContextCommands(() => [{ id: "test:sheet", section: "测试", title: "打开面板", run: () => showSheet(true) }]);
      try {
        act(() => openPalette("command"));
        const opened = history.length;
        await act(async () => option("打开面板")!.click());
        expect(getPalette().open).toBe(false);
        expect(sheetShown()).toBe(true);
        expect(history.length).toBe(opened);
        expect(onOverlayEntry()).toBe(true);
        await back();
        expect(sheetShown()).toBe(false);
        expect(onOverlayEntry()).toBe(false);
        expect(location.pathname).toBe("/agents");
      } finally {
        off();
      }
    });
  });

  describe("the palette on a wide screen", () => {
    it("writes no history", async () => {
      screen.narrow = false;
      act(() => root.render(<Shell />));
      const before = history.length;
      act(() => openPalette("jump"));
      expect(document.querySelector("[role=dialog]")).not.toBeNull();
      expect(history.length).toBe(before);
      expect(onOverlayEntry()).toBe(false);
      await act(async () => closePalette());
      expect(location.pathname).toBe("/agents");
      expect(history.length).toBe(before);
    });
  });
});

// The palette for a screen reader and a keyboard: the field is named for what it does (a combobox over a listbox of
// options), the highlighted row is announced as the arrows move it, Tab stays inside, and closing gives the focus back.
describe("a11y", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = a11yStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  let host: HTMLDivElement;

  let root: Root;

  let opener: HTMLButtonElement;

  beforeEach(() => {
    // focusables() keeps only shown controls; jsdom lays nothing out, so every element would count as hidden
    vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([{}] as unknown as DOMRectList);
    Element.prototype.scrollIntoView ??= () => {};
    opener = document.createElement("button");
    opener.textContent = "open";
    host = document.createElement("div");
    document.body.append(opener, host);
    root = createRoot(host);
    opener.focus();
  });

  afterEach(() => {
    act(() => root.unmount());
    offCommands();
    closePalette();
    closeHelp();
    host.remove();
    opener.remove();
    vi.restoreAllMocks();
  });

  function show(open: boolean) {
    act(() => root.render(<Palette open={open} onClose={() => {}} onNewAgent={() => {}} />));
  }

  /** Opens it in command mode: the app's own command (New agent) and a page's own are listed. */
  let offCommands: () => void = () => {};

  function openCommands() {
    offCommands();
    offCommands = registerContextCommands(() => [{ id: "test:page", section: "测试", title: "页面命令", run: () => {} }]);
    act(() => openPalette("command"));
    show(true);
  }

  const dialog = () => document.querySelector<HTMLElement>("[role=dialog]")!;

  const field = () => dialog().querySelector<HTMLInputElement>("input")!;

  const selected = () => [...dialog().querySelectorAll<HTMLElement>("[role=option][aria-selected=true]")];

  function key(el: Element, k: string, shift = false): boolean {
    const e = new KeyboardEvent("keydown", { key: k, shiftKey: shift, bubbles: true, cancelable: true });
    act(() => void el.dispatchEvent(e));
    return e.defaultPrevented;
  }

  describe("the palette for assistive technology", () => {
    it("moves the highlight by transform alone, never on its first placing", async () => {
      openCommands();
      await act(async () => { await vi.dynamicImportSettled(); });
      const mark = () => (dialog().querySelector("[role=listbox]")!.previousElementSibling as HTMLElement).style;
      expect([mark().top, mark().transition]).toEqual(["0px", "none"]);
      key(field(), "ArrowDown");
      expect(mark().transition).toMatch(/^transform .*, height /);
      // closed and opened again, it is placed anew
      show(false);
      show(true);
      expect(mark().transition).toBe("none");
    });

    it("announces the highlighted option as the command combobox moves through its listbox", async () => {
      openCommands();
      await act(async () => { await vi.dynamicImportSettled(); });
      const input = field();
      expect(input.getAttribute("role")).toBe("combobox");
      expect(input.getAttribute("aria-label")).toBe("命令面板");
      expect(input.getAttribute("aria-autocomplete")).toBe("list");
      expect(input.getAttribute("aria-expanded")).toBe("true");
      const list = document.getElementById(input.getAttribute("aria-controls")!);
      expect(list?.getAttribute("role")).toBe("listbox");
      expect(list!.querySelectorAll("[role=option]").length).toBeGreaterThan(1);
      expect(dialog().getAttribute("aria-modal")).toBe("true");
      const first = selected();
      expect(first).toHaveLength(1);
      expect(input.getAttribute("aria-activedescendant")).toBe(first[0].id);
      key(input, "ArrowDown");
      const next = selected();
      expect(next).toHaveLength(1);
      expect(next[0]).not.toBe(first[0]);
      expect(input.getAttribute("aria-activedescendant")).toBe(next[0].id);
      expect(first[0].getAttribute("aria-selected")).toBe("false");
    });

    it("names the search field after the search outside command mode", () => {
      act(() => openPalette("jump"));
      show(true);
      expect(field().getAttribute("aria-label")).toBe("搜索会话");
    });

    it("traps Tab until the dialog closes and restores focus to its opener", () => {
      openCommands();
      expect(document.activeElement).toBe(field());
      const options = [...dialog().querySelectorAll<HTMLElement>("button")];
      const last = options[options.length - 1];
      last.focus();
      expect(key(last, "Tab")).toBe(true);
      expect(document.activeElement).toBe(field());
      expect(key(field(), "Tab", true)).toBe(true);
      expect(document.activeElement).toBe(last);
      show(false);
      expect(document.activeElement).toBe(opener);
    });

    it("gives the focus back to what opened it after a command opened a dialog in its place", () => {
      // the shell's palette and shortcut help: picking "Keyboard shortcuts" closes the one and opens the other in one render
      const unregister = registerShortcut("help", () => toggleHelp());
      function Shell() {
        const palette = usePalette();
        return (
          <>
            <Palette open={palette.open} onClose={closePalette} onNewAgent={() => {}} />
            <ShortcutHelp />
          </>
        );
      }
      try {
        act(() => openPalette("command"));
        act(() => root.render(<Shell />));
        act(() => setPaletteQuery(">app:help"));
        key(field(), "Enter");
        // the help Dialog is named by its title; the palette's card by aria-label
        const help = document.querySelector<HTMLElement>("[role=dialog][aria-labelledby]")!;
        expect(help.contains(document.activeElement)).toBe(true);
        key(document.activeElement!, "Escape");
        expect(document.activeElement).toBe(opener);
      } finally {
        unregister();
      }
    });
  });

  // Esc closed the palette only from its field: Tab to a result or the Filter, and Esc (the key its corner names) did
  // nothing, so ⌘/ then opened the shortcut help over it.
  describe("Esc anywhere in the palette", () => {
    /** The shell's palette: its own store, closed by Esc as App.tsx closes it. */
    function Shell() {
      const palette = usePalette();
      return (
        <>
          <Palette open={palette.open} onClose={closePalette} onNewAgent={() => {}} />
          <ShortcutHelp />
          <span data-help-open={String(useHelpOpen())} />
        </>
      );
    }
    const open = (mode: "jump" | "command") => {
      act(() => openPalette(mode));
      act(() => root.render(<Shell />));
    };

    it("closes it from a result row Tab reached, and gives the focus back to what opened it", () => {
      open("command");
      const row = dialog().querySelector<HTMLElement>("[role=option]")!;
      row.focus();
      expect(key(row, "Escape")).toBe(true); // taken: a page under it that uses Esc too must not see it as its own
      expect(getPalette().open).toBe(false);
      expect(document.activeElement).toBe(opener);
    });

    it("closes it from the Filter beside the field", () => {
      open("jump");
      const filter = dialog().querySelector<HTMLElement>("[data-testid=palette-agent-filter]")!;
      filter.focus();
      key(filter, "Escape");
      expect(getPalette().open).toBe(false);
      expect(document.activeElement).toBe(opener);
    });

    it("leaves it open for an Esc that ends an input method's word in the field", () => {
      open("jump");
      act(() => void field().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", isComposing: true, bubbles: true, cancelable: true })));
      expect(getPalette().open).toBe(true);
      key(field(), "Escape");
      expect(getPalette().open).toBe(false);
    });

    it("⌘/ puts the shortcut help in its place, never over it; ⌘K puts it back", () => {
      open("jump");
      act(() => helpKey());
      expect(getPalette().open).toBe(false);
      expect(document.querySelector("[data-help-open]")!.getAttribute("data-help-open")).toBe("true");
      expect(document.querySelectorAll('[role=dialog][aria-modal="true"]')).toHaveLength(1);
      const help = document.querySelector<HTMLElement>("[role=dialog][aria-labelledby]")!;
      expect(help.contains(document.activeElement)).toBe(true);
      act(() => paletteKey("jump"));
      expect(document.querySelector("[data-help-open]")!.getAttribute("data-help-open")).toBe("false");
      expect(getPalette().open).toBe(true);
      expect(document.activeElement).toBe(field());
      // and its Esc gives the focus back to where the first of them was opened from
      key(field(), "Escape");
      expect(document.activeElement).toBe(opener);
    });
  });
});

// ⌘K is the Agents list's search too (#6589): the list's operators narrow it to Agent sessions, plain words never filter
// (#4397), a match on the name comes first, then the project or computer, then what is inside a session (that line as
// the row's second line, the match marked); the Filter beside the field writes the list's filter choices into the query
// as its operators.
describe("agents", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = agentsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const machines: Machine[] = [
    { id: "mac", name: "Mac Studio", online: true },
    { id: "box", name: "Build Box", online: true },
  ];

  const agent = (sid: string, p: Partial<Session>): Session =>
    ({ machine_id: "mac", session_id: sid, title: sid, cwd: "/work/misc", status: "idle", state: "idle", updated_at: "2026-11-01T09:00:00Z", ...p }) as Session;

  const sessions: Session[] = [
    // found by what is inside it only
    agent("inside", { title: "Write the docs", last_text: "The parser crashed on an empty file", updated_at: "2026-11-03T09:00:00Z" }),
    // its project is the word
    agent("project", { title: "Fix login", cwd: "/work/parser", repo_root: "/work/parser", machine_id: "box", updated_at: "2026-11-02T09:00:00Z" }),
    // its name starts with the word
    agent("name", { title: "parser rewrite", cwd: "/work/tools" }),
    // a word the old hidden filters took (#4397)
    agent("pinned-words", { title: "write pinned notes doc", machine_id: "box" }),
  ];

  let host: HTMLDivElement;

  let root: Root;

  let closed = 0;

  beforeEach(() => {
    resetAgents();
    localStorage.clear();
    closed = 0;
    // reset() keeps the hub's features: the paged case's are its own
    Object.assign(getStateAgents(), { loaded: true, features: [], machines, sessions: { mac: sessions.filter((s) => s.machine_id === "mac"), box: sessions.filter((s) => s.machine_id === "box") } });
    history.replaceState(null, "", "/");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    closePaletteAgents();
    resetAgents();
  });

  async function search(query: string) {
    act(() => {
      openPaletteAgents("jump");
      setPaletteQueryAgents(query);
      root.render(<PaletteAgents open onClose={() => closed++} onNewAgent={() => {}} />);
    });
    await ticks();
    return document.body;
  }

  /** lib/agent-search.ts loads with the first query typed, or the Filter's first click. */
  async function ticks() {
    await act(async () => { await vi.dynamicImportSettled(); });
  }

  /** The Agent rows' titles, top to bottom. */
  const titles = () =>
    [...document.body.querySelectorAll<HTMLElement>('[role="option"]')].map((o) => o.querySelector(".truncate")?.textContent ?? "");

  describe("⌘K as the Agents list's search", () => {
    it("puts a match on the name first, then the project or computer, then what is inside, which its row does not quote", async () => {
      await search("parser");
      // newest first would be the other way round: the match decides
      expect(titles()).toEqual(["parser rewrite", "Fix login", "Write the docs"]);
      expect(document.body.querySelector("[data-evidence]")).toBeNull();
      expect(document.body.textContent).not.toContain("The parser crashed");
    });

    it("matches a computer's name as a place, the newest first among equals, no line marked", async () => {
      await search("studio");
      expect(titles()).toEqual(["Write the docs", "parser rewrite"]);
      expect(document.body.querySelector("[data-evidence]")).toBeNull();
      // every word is found in the one session: "box" is one session's computer, "crashed" is inside another
      await search("box crashed");
      expect(titles()).toEqual([]);
      await search("build");
      expect(titles()).toEqual(["Fix login", "write pinned notes doc"]);
    });

    it("narrows with the list's operators to Agent sessions alone", async () => {
      await search("machine:box");
      expect(titles()).toEqual(["Fix login", "write pinned notes doc"]);
      // no page ("Go to"), Inbox or terminal rows for a query about Agents
      expect(document.body.textContent).not.toContain("Go to");
      await search("project:parser");
      expect(titles()).toEqual(["Fix login"]);
      await search("machine:mac parser");
      expect(titles()).toEqual(["parser rewrite", "Write the docs"]);
    });

    it("never turns plain words into filters (#4397)", async () => {
      await search("pinned notes");
      expect(titles()).toEqual(["write pinned notes doc"]);
    });

    it("lists more than 40 Agents at work under state:working, and counts what 100 leaves out", async () => {
      const busy = Array.from({ length: 112 }, (_, n) => agent(`w${n}`, { title: `worker ${n}`, state: "working" }));
      Object.assign(getStateAgents(), { sessions: { mac: busy } });
      await search("state:working");
      expect(titles()).toHaveLength(100);
      expect(document.body.textContent).toContain(tAgents("palette.more_hits", { count: 12 }));
      Object.assign(getStateAgents(), { sessions: { mac: busy.slice(0, 50) } });
      await search("state:working ");
      expect(titles()).toHaveLength(50);
      expect(document.body.textContent).not.toContain("进一步缩小");
    });
  });

  const menuRow = (label: string) =>
    [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"], [role="menuitemcheckbox"]')].find((el) => el.textContent?.includes(label));

  async function choose(label: string) {
    const row = menuRow(label);
    expect(row, `menu row ${label}`).toBeTruthy();
    await act(async () => row!.click());
  }

  const filterButton = () => document.body.querySelector<HTMLButtonElement>("[data-testid=palette-agent-filter]")!;

  describe("the Filter beside ⌘K's field", () => {
    it("writes a choice into the query as the list's operator, counts it, and takes it out again", async () => {
      await search("");
      expect(filterButton().textContent).toBe("");
      await act(async () => filterButton().click());
      await ticks();
      await choose(tAgents("lib-agent-filter.filter_machine"));
      await choose("Build Box");
      expect(getPaletteAgents().query).toBe("machine:box ");
      expect(titles()).toEqual(["Fix login", "write pinned notes doc"]);
      expect(filterButton().textContent).toBe("1");
      // the menu stays open on its page: a second computer is either of them, choosing one again takes it out
      await choose("Mac Studio");
      expect(getPaletteAgents().query).toBe("machine:box machine:mac ");
      expect(filterButton().textContent).toBe("2");
      await choose("Build Box");
      expect(getPaletteAgents().query).toBe("machine:mac ");
    });

    it("toggles the parser's pin alias off in the Filter menu", async () => {
      await search("is:pin");
      await act(async () => filterButton().click());
      await ticks();
      expect(menuRow(tAgents("lib-agent-filter.filter_pinned"))?.querySelector("svg")?.getAttribute("class")).not.toContain("invisible");
      await choose(tAgents("lib-agent-filter.filter_pinned"));
      expect(getPaletteAgents().query.trim()).toBe("");
      expect(titles()).not.toEqual([]);
    });

    it("keeps the words typed, Pinned and the time window as operators, and Reset leaves the words alone", async () => {
      await search("parser");
      await act(async () => filterButton().click());
      await ticks();
      await choose(tAgents("lib-agent-filter.filter_pinned"));
      expect(getPaletteAgents().query).toBe("parser is:pinned ");
      await choose(tAgents("palette.cond_since"));
      await choose(tAgents("palette.since_7d"));
      expect(getPaletteAgents().query).toBe("parser is:pinned since:7d ");
      // one window at a time
      await choose(tAgents("palette.since_24h"));
      expect(getPaletteAgents().query).toBe("parser is:pinned since:24h ");
      await choose(tAgents("sidebar.back"));
      await choose(tAgents("lib-agent-filter.reset_filters"));
      expect(getPaletteAgents().query).toBe("parser ");
    });
  });
});

describe("runtime search", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = runtimeSearchStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => patched(Element.prototype, "scrollIntoView", () => {
    Element.prototype.scrollIntoView ??= runtimeSearchStubs.scrollIntoView as never;
  }));

  const agent = (id: string, title = `needle ${id}`, extra: Partial<Session> = {}): Session => ({ machine_id: "one", session_id: id, title, cwd: "/work/alpha", state: "idle", status: "idle", updated_at: "2026-11-14T08:00:00Z", rev: 2, ...extra });

  const local = [agent("local-a", "needle local A"), agent("local-b", "needle local B")];

  type Match = { session: Session; score: number; evidence?: { role: string; before: string; match: string; after: string } };

  const page = (hits: Match[], extra: Record<string, unknown> = {}) => ({ sessions: hits.map((hit) => hit.session), search_hits: Object.fromEntries(hits.map((hit) => [JSON.stringify([hit.session.machine_id, hit.session.session_id]), { score: hit.score, evidence: hit.evidence }])), revision: "frozen-query", total: hits.length, has_more: false, remove: [], ...extra });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement, root: Root, closed: number;

  let requests: { url: URL; signal?: AbortSignal | null; headers: Headers }[];

  let reply: (url: URL, init: RequestInit) => Promise<Response>;

  const flush = () => act(async () => { await Promise.resolve(); });

  const settled = async () => {
    await act(async () => { await vi.dynamicImportSettled(); });
    await act(async () => { await vi.advanceTimersByTimeAsync(210); });
  };

  const search = async (query = "needle", open = true) => {
    act(() => { openPalette(); setPaletteQuery(query); root.render(<Palette open={open} onClose={() => closed++} onNewAgent={() => {}} />); });
    await settled();
  };

  const options = () => [...document.querySelectorAll<HTMLButtonElement>('[role="option"]')];

  const field = () => document.querySelector<HTMLInputElement>('[role="combobox"]')!;

  const selected = () => document.getElementById(field().getAttribute("aria-activedescendant") ?? "");

  const key = (value: string) => act(() => field().dispatchEvent(new KeyboardEvent("keydown", { key: value, bubbles: true })));

  const button = (key: string) => [...document.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === t(`runtime-search.${key}`))!;

  const reads = () => requests.filter((request) => request.url.searchParams.has("search"));

  beforeEach(() => {
    reset(); localStorage.clear(); closed = 0; requests = [];
    Object.assign(getState(), { loaded: true, features: ["sessions_list", "sessions_search"], sessionSummaries: local, sessions: {}, assistant: null, machines: [{ id: "one", name: "First computer", online: true }, { id: "two", name: "Second computer", online: true }] });
    reply = async () => json(page([]));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    vi.stubGlobal("fetch", vi.fn((input: string, init: RequestInit = {}) => {
      const url = new URL(input, "http://example.invalid");
      requests.push({ url, signal: init.signal, headers: new Headers(init.headers) });
      return url.searchParams.has("search") || (url.pathname.endsWith("/todos") && url.searchParams.has("q")) ? reply(url, init) : Promise.resolve(json({}));
    }));
    history.replaceState(null, "", "/");
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(() => {
    act(() => { root.unmount(); closePalette(); reset(); setToken(""); }); host.remove();
    vi.useRealTimers(); vi.unstubAllGlobals();
  });

  describe("server-backed runtime search in the palette", () => {
    it("shows the primary name and keeps the CLI title as secondary when herdr names are enabled", async () => {
      const tab = { space_kind: "herdr", slot_id: "w1:t1", slot_name: "Export work" };
      const hit = agent("herdr", "CLI session name", tab);
      getState().sessionSummaries = [hit];
      reply = async () => json(page([{ session: hit, score: 60 }]));
      await search("Export");
      expect(options()[0]?.querySelector(".font-medium")?.textContent).toBe(hit.title);
      vi.mocked(fetch).mockResolvedValueOnce(json({ use_herdr_tab_name: true }));
      await act(refreshAgentsDisplay);
      expect(options()[0]?.querySelector(".font-medium")?.textContent).toBe(tab.slot_name);
      expect(options()[0]?.querySelector(".font-medium")?.getAttribute("title")).toBe(hit.title);
    });

    it("falls back to the tab in a search result for a shell prompt title", async () => {
      const hit = agent("herdr", "user@host:~/work", { space_kind: "herdr", slot_id: "w1:t1", slot_name: "Export work" });
      reply = async () => json(page([{ session: hit, score: 60 }]));
      await search("Export");
      expect(options()[0]?.querySelector(".font-medium")?.textContent).toBe("Export work");
    });

    it("an empty search leads on to a new Agent, and no page of past chats is offered", async () => {
      await search("历史");
      expect(options()).toHaveLength(0);
      expect([...document.querySelectorAll<HTMLButtonElement>("[role=dialog] button")].map((b) => b.textContent)).toContain(t("palette.new_agent"));
    });

    it("finds a stopped Agent's conversation by its words and opens it", async () => {
      reply = async () => json(page([{ session: agent("stopped", "Fix the notes index", { status: "offline", state: "offline" }), score: 45, evidence: { role: "agent", before: "Rebuilt the ", match: "index", after: " and pushed" } }]));
      await search("index");
      expect(options()).toHaveLength(1);
      key("ArrowDown"); key("Enter");
      expect([closed, decodeURIComponent(location.pathname)]).toEqual([1, expect.stringContaining("stopped")]);
    });

    it("finds an unloaded Agent by what it said, quotes none of it and opens that exact session", async () => {
      reply = async () => json(page([{ session: agent("unloaded", "Other work", { last_text: "Truncated preview" }), score: 45, evidence: { role: "agent", before: "The older preview contains ", match: "needle", after: " after its cutoff" } }]));
      await search();
      expect(reads()).toHaveLength(1);
      expect(reads()[0].url.searchParams.get("search")).toBe("needle");
      expect(reads()[0].url.searchParams.get("limit")).toBe("40");
      expect(reads()[0].url.searchParams.get("roots")).toBe("1");
      expect(options()).toHaveLength(1);
      expect(options()[0].textContent).toContain("Other work");
      for (const said of ["needle", "Truncated preview"]) expect(options()[0].textContent).not.toContain(said);
      // The initial local selection was removed by authoritative results: Enter cannot pick another Agent silently.
      expect(selected()).toBeNull(); key("Enter"); expect(closed).toBe(0);
      key("ArrowDown"); expect(selected()).toBe(options()[0]); key("Enter");
      expect(closed).toBe(1); expect(decodeURIComponent(location.pathname)).toContain("unloaded");
    });

    it("retains selected identity when a higher-ranked server row arrives, and removes stale local-only matches on completion", async () => {
      let complete!: (response: Response) => void;
      reply = () => new Promise((resolve) => { complete = resolve; });
      await search(); key("ArrowDown");
      expect(selected()?.textContent).toContain("needle local B");
      await act(async () => complete(json(page([
        { session: agent("first", "needle best", { updated_at: "2026-11-14T09:00:00Z" }), score: 105 },
        { session: local[1], score: 105 },
      ])))); await flush();
      expect(options()).toHaveLength(2);
      expect(options()[0].textContent).toContain("needle best");
      expect(selected()?.textContent).toContain("needle local B");
      expect(options().some((option) => option.textContent?.includes("needle local A"))).toBe(false);
      key("Enter"); expect(decodeURIComponent(location.pathname)).toContain("local-b");
    });

    it("deduplicates tuple identities while retaining distinct machines and richer same-version local titles", async () => {
      const full = agent("same", "needle complete local title");
      Object.assign(getState(), { sessionSummaries: [full] });
      reply = async () => json(page([
        { session: { ...full, title: "needle complete" }, score: 105 },
        { session: agent("same", "needle second computer", { machine_id: "two" }), score: 105 },
      ]));
      await search();
      expect(options()).toHaveLength(2);
      expect(options()[0].textContent).toContain("needle complete local title");
      expect(options()[1].textContent).toContain("Second computer");
    });

    it("makes the second server page visible beyond the old 40-row cap without closing the palette", async () => {
      const hits = Array.from({ length: 41 }, (_, index) => ({ session: agent(`remote-${String(index).padStart(2, "0")}`), score: 85 }));
      reply = async (url) => json(url.searchParams.has("cursor") ? page(hits.slice(40), { total: 41 }) : page(hits.slice(0, 40), { total: 41, has_more: true, next_cursor: "next" }));
      await search();
      expect(options()).toHaveLength(40);
      expect(options().filter((option) => option.textContent?.includes("remote-"))).toHaveLength(40);
      act(() => { button("more").click(); button("more").click(); }); await flush();
      expect(reads()).toHaveLength(2); expect(reads()[1].url.searchParams.get("cursor")).toBe("next");
      expect(options()).toHaveLength(41);
      expect(options().at(-1)?.textContent).toContain("remote-40");
      expect(closed).toBe(0); expect(button("more")).toBeUndefined();
      expect(document.querySelector('[role="listbox"] [data-runtime-search-status]')).toBeNull();
    });

    it("cancels superseded queries and closing, ignoring late responses", async () => {
      let complete!: (response: Response) => void;
      reply = () => new Promise((resolve) => { complete = resolve; });
      await search("first-query"); const first = reads()[0];
      act(() => setPaletteQuery("second-query")); await flush();
      expect(first.signal?.aborted).toBe(true);
      await act(async () => complete(json(page([{ session: agent("stale", "first-query stale"), score: 105 }]))));
      reply = async () => json(page([{ session: agent("new", "second-query result"), score: 105 }]));
      await settled(); expect(options().map((option) => option.textContent).join(" ")).not.toContain("stale");
      expect(options().map((option) => option.textContent).join(" ")).toContain("second-query result");
      reply = () => new Promise(() => {});
      act(() => setPaletteQuery("third-query")); await settled(); const pending = reads().at(-1)!;
      act(() => root.render(<Palette open={false} onClose={() => closed++} onNewAgent={() => {}} />)); await flush();
      expect(pending.signal?.aborted).toBe(true);
      await settled(); expect(reads()).toHaveLength(3);
    });

    it("isolates credential replacement and starts a fresh search for the new owner", async () => {
      setToken("synthetic-first");
      let complete!: (response: Response) => void;
      reply = () => new Promise((resolve) => { complete = resolve; });
      await search(); const old = reads()[0];
      reply = async () => json(page([{ session: agent("new-owner"), score: 105 }]));
      act(() => setToken("synthetic-second")); await settled();
      expect(old.signal?.aborted).toBe(true);
      await act(async () => complete(json(page([{ session: agent("old-owner"), score: 105 }])))); await flush();
      expect(options().map((option) => option.textContent).join(" ")).toContain("new-owner");
      expect(options().map((option) => option.textContent).join(" ")).not.toContain("old-owner");
      expect(reads()).toHaveLength(2);
    });

    it("keeps local matches and offers explicit retry after failure, without claiming no results", async () => {
      reply = async () => json({ error: "Synthetic failure" }, 500);
      await search(); expect(options()).toHaveLength(2);
      expect(document.querySelector('[data-runtime-search-status] [role="alert"]')).not.toBeNull();
      expect(button("retry")).toBeDefined();
      reply = async () => json(page([{ session: local[0], score: 105 }]));
      await act(async () => { button("retry").focus(); button("retry").click(); });
      expect(options()).toHaveLength(1);
      expect(reads()).toHaveLength(2);
      expect(button("retry")).toBeUndefined();
      expect(document.activeElement).toBe(field());
    });

    it("preserves raw operators and leaves an old bounded hub explicitly limited to loaded Agents", async () => {
      await search("machine:one needle");
      expect(reads()[0].url.searchParams.get("search")).toBe("machine:one needle");
      act(() => root.unmount()); root = createRoot(host);
      Object.assign(getState(), { features: ["sessions_list"] }); requests = [];
      await search("needle");
      expect(reads()).toHaveLength(0); expect(options()).toHaveLength(2);
      expect(document.body.textContent).toContain(t("runtime-search.loaded_only"));
    });

    it("preserves loaded pages after a failure and retries the same cursor", async () => {
      const first = { session: agent("first-page"), score: 105 };
      const second = { session: agent("second-page"), score: 85 };
      let failing = true;
      reply = async (url) => url.searchParams.has("cursor")
        ? failing ? json({ error: "Synthetic failure" }, 500) : json(page([second], { total: 2 }))
        : json(page([first], { total: 2, has_more: true, next_cursor: "next" }));
      await search();
      key("ArrowDown");
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView").mockClear();
      await act(async () => { button("more").focus(); button("more").click(); });
      expect(scroll).not.toHaveBeenCalled();
      scroll.mockRestore();
      expect(options()).toHaveLength(1);
      expect(options()[0].textContent).toContain("first-page");
      expect(button("retry")).toBeDefined(); failing = false;
      act(() => button("retry").click()); await flush();
      expect(reads().slice(1).map((request) => request.url.searchParams.get("cursor"))).toEqual(["next", "next"]);
      expect(options()).toHaveLength(2);
      expect(options()[1].textContent).toContain("second-page");
    });

    it("treats ignored search parameters as unsupported, retains local matches, and offers no dead Retry button", async () => {
      reply = async () => json({ sessions: [agent("unfiltered")], has_more: false, revision: "old", total: 1 });
      await search(); expect(options()).toHaveLength(2);
      expect(document.body.textContent).toContain(t("runtime-search.loaded_only"));
      expect(document.body.textContent).toContain(t("runtime-search.unsupported"));
      expect(button("retry")).toBeUndefined();
      expect(document.body.textContent).not.toContain("unfiltered");
    });

    it("never finds the conversation behind a shared chat", () => {
      const result: RuntimeSearchSnapshot = {
        query: "needle", hits: [{ session: { ...local[0]!, assistant: true, origin: "room" }, score: 90 }, { session: local[0]!, score: 50 }], loaded: true, loading: false,
        loadingMore: false, error: "", moreError: "", hasMore: false, total: 2, expired: false, supported: true, retryable: true,
      };
      const found = mergeRuntimeHits([], [], result);
      expect([found.hits.map((hit) => hit.s.origin), found.remoteKeys.size]).toEqual([[undefined], 1]);
    });

    it("opens a folded side hit at its own link and a parent hit at the parent", () => {
      const result: RuntimeSearchSnapshot = {
        query: "needle", hits: [{ session: local[0], score: 50, side: "btw" }], loaded: true, loading: false, loadingMore: false,
        error: "", moreError: "", hasMore: false, total: 1, expired: false, supported: true, retryable: true,
      };
      setSideFold(true);
      try {
        expect(mergeRuntimeHits([], [], result).hits.map((h) => h.to)).toEqual([{ name: "session", mid: "one", sid: "btw" }]);
        result.hits = [{ session: local[0], score: 50 }];
        expect(mergeRuntimeHits([], [], result).hits.map((h) => h.to)).toEqual([{ name: "session", mid: "one", sid: "local-a" }]);
      } finally {
        setSideFold(false);
      }
    });

    it("never lets omitted fields from an older local revision change the server row's state", () => {
      const remote = agent("same", "needle renamed", { rev: 3 });
      const merged = mergeRuntimeSession(remote, agent("same", "needle old", { rev: 2, start_error: "Old error", state: "needs_you" }));
      expect(merged).toEqual(remote);
    });

    it("explains an oversized query without offering a Retry that cannot run", async () => {
      await search("x".repeat(1025));
      expect(reads()).toHaveLength(0);
      expect(document.body.textContent).toContain(t("runtime-search.query_too_long"));
      expect(button("retry")).toBeUndefined();
    });

    it("loads page aliases with search intent and keeps them separate from Agent results", async () => {
      await search("cpu");
      expect(options().some((option) => option.textContent?.includes("机器"))).toBe(true);
    });

    it.each(["identity", "submillisecond"])("keeps server tie ordering by %s even when local rows arrived in reverse order", async (kind) => {
      const a = agent(kind === "identity" ? "a" : "z", "needle first", { updated_at: kind === "identity" ? "2026-11-14T08:00:00Z" : "2026-11-14T08:00:00.000000002Z" });
      const b = agent(kind === "identity" ? "b" : "a", "needle second", { updated_at: kind === "identity" ? "2026-11-14T08:00:00Z" : "2026-11-14T08:00:00.000000001Z" });
      Object.assign(getState(), { sessionSummaries: [b, a] });
      reply = async () => json(page([{ session: a, score: 105 }, { session: b, score: 105 }]));
      await search();
      expect(options()).toHaveLength(2);
      expect(options()[0].textContent).toContain("needle first");
      expect(options()[1].textContent).toContain("needle second");
    });

    it("returns focus to the combobox when keyboard-activated final More disappears", async () => {
      reply = async (url) => json(url.searchParams.has("cursor")
        ? page([{ session: agent("last"), score: 85 }], { total: 2 })
        : page([{ session: agent("first"), score: 105 }], { total: 2, has_more: true, next_cursor: "next" }));
      await search();
      act(() => { const more = button("more"); more.focus(); more.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); more.click(); });
      await flush();
      expect(button("more")).toBeUndefined();
      expect(document.activeElement).toBe(field());
      key("ArrowDown"); key("Enter"); expect(closed).toBe(1);
    });

    it("keeps focus where the user moved it while loading more", async () => {
      let complete!: (value: Response) => void;
      reply = async (url) => url.searchParams.has("cursor") ? new Promise((resolve) => { complete = resolve; })
        : json(page([{ session: agent("first"), score: 105 }], { total: 2, has_more: true, next_cursor: "next" }));
      await search("other");
      act(() => { button("more").focus(); button("more").click(); }); await flush();
      const target = options()[0]; act(() => target.focus());
      await act(async () => complete(json(page([{ session: agent("last"), score: 85 }], { total: 2 })))); await flush();
      expect(document.activeElement).toBe(target);
    });

    it("focuses Search again beside the error when an expired cursor replaces More", async () => {
      reply = async (url) => url.searchParams.has("cursor") ? json({ code: "cursor_expired", error: "Expired cursor" }, 409)
        : json(page([{ session: agent("first"), score: 105 }], { total: 2, has_more: true, next_cursor: "next" }));
      await search(); key("ArrowDown");
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView"); scroll.mockClear();
      act(() => { button("more").focus(); button("more").click(); }); await flush();
      expect(button("more")).toBeUndefined();
      expect(document.activeElement).toBe(button("search_again"));
      expect(document.body.textContent).toContain(t("runtime-search.expired"));
      expect(scroll).not.toHaveBeenCalled(); scroll.mockRestore();
      reply = async () => json(page([{ session: agent("renewed"), score: 105 }]));
      act(() => button("search_again").click()); await flush();
      expect(document.activeElement).toBe(field());
      expect(options()[0].textContent).toContain("renewed");
    });

    it("never starts runtime search for an empty query, command mode, or a closed palette", async () => {
      await search(""); await search(">new"); await search("needle", false);
      expect(reads()).toHaveLength(0);
    });
  });

  describe("on-demand older task search (todos_recent_v1)", () => {
    const archived = {
      id: "todo_old_1", title: "Historical billing migration",
      created_at: "2026-11-01T00:00:00Z", updated_at: "2026-11-02T00:00:00Z", done_at: "2026-11-02T00:00:00Z",
      view: { phase: "done", section: "done", reason: "done", rank: 0, since: "2026-11-02T00:00:00Z" },
    };
    const clipped = { ...archived, id: "todo_old_clipped", title: "Archive cleanup", notes: "a".repeat(180) };
    const taskReads = () => requests.filter(({ url }) => url.pathname.endsWith("/todos") && url.searchParams.has("q"));
    const tasks = () => [...document.querySelectorAll<HTMLElement>("[data-palette-task]")];

    it("merges server matches by hit ID and keeps the current mission row even when its notes were clipped", async () => {
      const { MissionProvider } = await import("./cockpit/mission-context");
      reply = async () => json({ todos: [archived, { ...clipped, title: "Old title" }] });
      Object.assign(getState(), { features: ["todos_recent_v1"], todos: [clipped], todosLoaded: true });
      setPaletteQuery("billing");
      await act(async () => root.render(<MissionProvider><Palette open onClose={() => {}} onNewAgent={() => {}} /></MissionProvider>));
      await settled();
      expect(taskReads().map(({ url }) => url.search)).toEqual(["?q=billing&limit=20"]);
      expect(tasks().map((row) => row.dataset.paletteTask)).toEqual([archived.id, clipped.id]);
      expect(tasks()[0].textContent).toContain(archived.title);
      expect(tasks()[1].textContent).toContain(clipped.title);
      act(() => setPaletteQuery("cleanup"));
      await settled();
      expect(tasks().filter((row) => row.dataset.paletteTask === clipped.id)).toHaveLength(1);
    });

    it("distinguishes a failed search from no matches and retries the same query", async () => {
      Object.assign(getState(), { features: ["todos_recent_v1"] });
      reply = async () => json({}, 500);
      await search("billing");
      const empty = t("palette.no_results", { query: "billing" });
      const alert = document.querySelector('[role="alert"]')!;
      expect(alert.textContent).toContain(t("palette.tasks_failed"));
      expect(document.body.textContent).not.toContain(empty);
      expect(document.body.textContent).not.toContain(t("palette.new_agent"));
      reply = async () => json({ todos: [archived] });
      act(() => alert.querySelector("button")!.click());
      expect(document.activeElement).toBe(field());
      expect(document.body.textContent).not.toContain(empty);
      await settled();
      expect(taskReads().map(({ url }) => url.searchParams.get("q"))).toEqual(["billing", "billing"]);
      expect(tasks()[0].textContent).toContain(archived.title);
      expect(document.body.textContent).not.toContain(t("palette.tasks_failed"));
      reply = async () => json({ todos: [] });
      await search("absent");
      expect(document.body.textContent).toContain(t("palette.no_results", { query: "absent" }));
    });
  });
});
