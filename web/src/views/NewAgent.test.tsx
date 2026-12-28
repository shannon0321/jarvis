// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Launcher, Machine } from "../lib/types";
import { NewAgent } from "./NewAgent";
import { t } from "../i18n";
import type { NewAgentPreset } from "../lib/new-agent";
import { type RecentSetup, recentSetupsKey } from "../lib/recent-setups";
import { resetModelListsForTests } from "../lib/session-models";
import { FolderAgentDraft } from "./FolderAgentDraft";
import { credentialOwner } from "../lib/api";
import { defaultManager } from "../lib/manager-choice";
import { panelStoreKey } from "../ui/model-panel/store";
import { isolateBlock } from "../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
const state = vi.hoisted(() => ({ loaded: true, features: [] as string[], machines: [] as Machine[], sessions: {} as Record<string, unknown[]>, seen: {}, launches: {} }));
const statePlaced = vi.hoisted(() => ({ loaded: true, features: [] as string[], machines: [] as Machine[], sessions: {} as Record<string, unknown[]>, seen: {}, launches: {}, fine: true }));
vi.mock("../lib/current-assistant", async () => {
  const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
  return { useScopedMachines: () => store.useStore((s) => s.machines), useScopedCounts: () => ({ badge: 0, quietCounted: 0 }) };
});
vi.mock("react-dom", async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }));
vi.mock("../lib/store", async (importOriginal) => swapped.mock("../lib/store", await importOriginal<object>(), ["useStore","hubHas","getState"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("basics", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({ useStore: (selector: (value: { machines: Machine[] }) => unknown) => selector(state), hubHas: () => false }))());
  });

  const TWO: Machine[] = [{ id: "first", name: "First computer", online: true }, { id: "second", name: "Second computer", online: true }];

  afterEach(() => { mediaStub.use = mediaStub.none; });

  type Pending = { path: string; signal?: AbortSignal | null; answer: (value: unknown) => void; reject: (error: unknown) => void };

  let pending: Pending[];

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { await Promise.resolve(); });

  const dirs = (name: string) => ({ path: `/projects/${name}`, entries: [{ name, path: `/projects/${name}/child` }] });

  const clickMachine = (name: string) => act(() => [...host.querySelectorAll<HTMLButtonElement>("[data-computer]")].find((tile) => tile.title.split("\n")[0] === name)!.click());

  beforeEach(() => {
    state.machines = TWO;
    localStorage.clear();
    pending = [];
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      if (!String(input).includes("/dirs?")) return Promise.resolve(new Response("{}"));
      return new Promise<Response>((resolve, reject) => pending.push({ path: String(input), signal: init?.signal, answer: (value) => resolve(new Response(JSON.stringify(value))), reject }));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() => root.render(<NewAgent open onClose={() => {}} />));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("NewAgent directory requests", () => {
    it("keeps the current machine's directories when an old answer arrives last", async () => {
      await flush();
      const first = pending[0]!;
      clickMachine("Second computer");
      await flush();
      const second = pending.at(-1)!;
      expect(second.path).toContain("/machines/second/dirs?");
      await act(async () => second.answer(dirs("current-folder")));
      expect(host.textContent).toContain("current-folder");
      await act(async () => first.answer(dirs("stale-folder")));
      expect(host.textContent).not.toContain("stale-folder");
      expect(host.textContent).toContain("current-folder");
      expect(first.signal?.aborted).toBe(true);
    });

    it("keeps the current directories when a cancelled request rejects", async () => {
      await flush();
      const first = pending[0]!;
      clickMachine("Second computer");
      await flush();
      await act(async () => pending.at(-1)!.answer(dirs("current-folder")));
      await act(async () => first.reject(new DOMException("Aborted", "AbortError")));
      expect(host.textContent).toContain("current-folder");
    });

    it("keeps the directory spinner until the current request finishes", async () => {
      await flush();
      const first = pending[0]!;
      clickMachine("Second computer");
      await flush();
      const spinner = () => host.querySelector('span[style*="width: 10px"]');
      expect(spinner()).not.toBeNull();
      await act(async () => first.reject(new DOMException("Aborted", "AbortError")));
      expect(spinner()).not.toBeNull();
      await act(async () => pending.at(-1)!.answer(dirs("current-folder")));
      expect(spinner()).toBeNull();
    });
  });

  describe("NewAgent with no computer", () => {
    it("says why the 电脑 field is empty and offers 添加电脑 instead of a form that cannot start", async () => {
      state.machines = [];
      act(() => root.render(<NewAgent open onClose={() => {}} key="none" />));
      await flush();
      const empty = document.body.querySelector('[data-testid="new-agent-no-computer"]');
      expect(empty?.textContent).toContain("还没有电脑");
      expect([...empty!.querySelectorAll("button")].map((b) => b.textContent?.trim())).toContain("添加电脑");
      expect(document.body.textContent).not.toContain("选一个目录");
    });
  });

  describe("NewAgent's row under the box", () => {
    it("draws the computer it would start on as that computer is drawn everywhere", async () => {
      state.machines = [{ id: "first", name: "First computer", online: true, os: "linux" }];
      act(() => root.render(<NewAgent open onClose={() => {}} key="linux" />));
      await flush();
      expect(document.body.querySelector("[data-composer-place] svg")?.getAttribute("data-icon")).toBe("server");
    });
  });

  describe("NewAgent with an Inbox item (#5933)", () => {
    it("shows the item's card, forwarded from where it came, over the first message, and the ask in the box", async () => {
      const forward = { id: "inbox:lark:f1:1", kind: "context" as const, title: "Lark · Example", url: "", text: "Example: is it merged?" };
      act(() => root.render(<NewAgent open onClose={() => {}} preset={{ forwards: [forward], prompt: "Look into it" }} key="inbox" />));
      await flush();
      const card = document.body.querySelector("[data-new-agent-forward]");
      expect(card?.textContent).toContain("Lark · Example");
      expect(card?.textContent).toContain("Example: is it merged?");
      expect(card?.textContent).toContain("转发自 Lark · Example");
      expect([...document.body.querySelectorAll("textarea")].some((t) => t.value.startsWith("Look into it"))).toBe(true);
    });
  });

  describe("NewAgent draft persistence under storage pressure", () => {
    it("keeps the box mounted when its prompt draft write hits a full localStorage", async () => {
      const quotaError = () => {
        const err = new Error("QuotaExceededError");
        err.name = "QuotaExceededError";
        throw err;
      };
      const original = Storage.prototype.setItem;
      const spy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, key: string, value: string) {
        if (key === "draft:new-agent") quotaError();
        return original.call(this, key, value);
      });
      try {
        expect(() => act(() => root.render(<NewAgent open onClose={() => {}} preset={{ prompt: "Check this machine" }} key="quota" />))).not.toThrow();
        await flush();
        expect(localStorage.getItem("draft:new-agent")).toBeNull(); // the failed write stayed quiet, nothing half-written
        expect([...document.body.querySelectorAll("textarea")].some((t) => t.value.startsWith("Check this machine"))).toBe(true);
      } finally {
        spy.mockRestore();
      }
    });
  });
});

// "New agent"'s folder step (NewAgentFolder.tsx): Recent first (the folders this computer's sessions ran in, a tap picks
// one), Browse the computer's folders (a tap goes in and picks it, the crumbs go back up, the house goes home), a path
// typed there followed once typing pauses (#9452: its subfolders, or for a partial name the folder it is in keeping the
// names that start with it), a name narrowing the rows, a filter, and ↑ ↓ ↵ from the fields.
describe("folder", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({ getState: () => state, useStore: (selector: (value: { machines: Machine[] }) => unknown) => selector(state), hubHas: () => false }))());
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const entry = (dir: string, name: string) => ({ name, path: `${dir}/${name}` });

  // the computer's folders, as the node lists them (it cleans a trailing slash away, and every answer carries the recent
  // folders); "" is home
  const RECENTS = [{ path: "/srv/work/recent-repo", name: "recent-repo", last_used: "2026-11-30T05:00:00Z" }];

  // what each answer carries as the recent folders (null: Go's empty list, the computer has none)
  let RECENT: typeof RECENTS | null = RECENTS;

  const HOME = { path: "/home/me", parent: "/home", entries: [entry("/home/me", "notes")] };

  const FOLDERS: Record<string, unknown> = {
    "": HOME,
    "/home/me": HOME,
    "/home/me/Desktop/work": { path: "/home/me/Desktop/work", parent: "/home/me/Desktop", entries: [entry("/home/me/Desktop/work", "src")] },
    "/srv/work/recent-repo": { path: "/srv/work/recent-repo", parent: "/srv/work", entries: [entry("/srv/work/recent-repo", "docs")] },
    "/srv/work": { path: "/srv/work", parent: "/srv", entries: [entry("/srv/work", "Alpha"), entry("/srv/work", "alpine"), entry("/srv/work", "beta")] },
    "/srv/work/beta": { path: "/srv/work/beta", parent: "/srv/work", entries: [entry("/srv/work/beta", "src")] },
    "/srv": { path: "/srv", parent: "/", entries: [entry("/srv", "work")] },
  };

  let asked: string[];

  let requested: string[];

  let host: HTMLDivElement;

  let root: Root;

  const tick = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

  const frame = () => host.querySelector<HTMLElement>('[data-testid="new-agent-folder"]')!;

  const field = () => host.querySelector<HTMLInputElement>('[data-testid="new-agent-folder-path"]')!;

  const filter = () => [...frame().querySelectorAll<HTMLInputElement>("input")].find((i) => i.placeholder === t("newagent.filter_folders"))!;

  async function input(el: HTMLInputElement, value: string) {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const typeFolder = (value: string) => input(field(), value);

  const key = (el: HTMLElement, k: string, meta = false) => act(async () => { el.dispatchEvent(new KeyboardEvent("keydown", { key: k, metaKey: meta, bubbles: true })); });

  // the rows shown, by name, and one of them by its path
  const options = () => [...frame().querySelectorAll<HTMLElement>('[role="option"]')];

  const rows = () => options().map((o) => o.querySelector("span")?.textContent ?? "");

  const row = (path: string) => options().find((o) => o.dataset.folder === path)!;

  const chosen = () => options().filter((o) => o.getAttribute("aria-selected") === "true").map((o) => o.dataset.folder);

  const view = () => (frame().querySelector('[data-folder-view="recent"]')?.getAttribute("aria-checked") === "true" ? "recent" : "browse");

  const showView = (v: "recent" | "browse") => act(async () => frame().querySelector<HTMLButtonElement>(`[data-folder-view="${v}"]`)!.click());

  const crumbs = () => [...frame().querySelectorAll<HTMLButtonElement>("nav button")].map((b) => b.textContent);

  const crumb = (label: string) => [...frame().querySelectorAll<HTMLButtonElement>("nav button")].find((b) => b.textContent === label)!;

  const click = (el: HTMLElement) => act(async () => el.click());

  beforeEach(() => {
    vi.useFakeTimers();
    state.machines = [{ id: "computer", name: "Computer", online: true }];
    localStorage.clear();
    asked = [];
    requested = [];
    RECENT = RECENTS;
    state.sessions = {};
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (request: RequestInfo | URL) => {
      const url = new URL(String(request), "http://hub.invalid");
      requested.push(url.pathname);
      if (!url.pathname.endsWith("/dirs")) return json({});
      const path = url.searchParams.get("path") ?? "";
      asked.push(path);
      const listed = FOLDERS[path.length > 1 ? path.replace(/\/+$/, "") : path];
      return listed ? json({ ...listed, recent: RECENT }) : json({ error: `open ${path}: no such file or directory`, code: "internal" }, 502);
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  async function openFolderStep() {
    await act(async () => root.render(<NewAgent open onClose={() => {}} />));
    await tick();
  }

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  describe("NewAgent's folder step", () => {
    beforeEach(openFolderStep);

    it("opens Recent by default and browses home without a selected path", async () => {
      expect(view()).toBe("recent");
      expect(rows()).toEqual(["recent-repo"]);
      await showView("browse");
      expect(rows()).toEqual(["notes"]);
      expect(crumbs()).toEqual(["~"]); // home, by the computer's own answer for no folder
    });

    it("lists a typed folder's subfolders once typing pauses, and goes back to Recent when cleared", async () => {
      await typeFolder("/srv/work/");
      await tick(100);
      expect(asked).not.toContain("/srv/work/"); // not on every keystroke
      await tick(200);
      expect(asked.at(-1)).toBe("/srv/work/");
      expect(view()).toBe("browse");
      expect(rows()).toEqual(["Alpha", "alpine", "beta"]);
      expect(crumbs()).toEqual(["/", "srv", "work"]);

      await typeFolder("");
      await tick(300);
      expect(view()).toBe("recent");
      expect(rows()).toEqual(["recent-repo"]);
    });

    it("lists the folders starting with a partial name beside it, ignoring case", async () => {
      await typeFolder("/srv/work/al");
      await tick(300);
      expect(asked.slice(-2)).toEqual(["/srv/work/al", "/srv/work"]);
      expect(rows()).toEqual(["Alpha", "alpine"]);
      expect(field().value).toBe("/srv/work/al"); // the list never rewrites what was typed
    });

    it("picks a folder in Browse, follows crumbs up and returns home from a partial path", async () => {
      await typeFolder("/srv/work");
      await tick(300);
      await click(row("/srv/work/beta"));
      await tick();
      expect(field().value).toBe("/srv/work/beta");
      expect(rows()).toEqual(["src"]);
      expect(crumbs()).toEqual(["/", "srv", "work", "beta"]);
      expect(crumb("beta").getAttribute("aria-current")).toBe("location");

      await click(crumb("work"));
      await tick();
      expect(field().value).toBe("/srv/work");
      expect(rows()).toEqual(["Alpha", "alpine", "beta"]);
      await click(crumb("srv"));
      await tick();
      expect(rows()).toEqual(["work"]);

      await typeFolder("/srv/work/b");
      await tick(300);
      expect(rows()).toEqual(["beta"]);

      await click(frame().querySelector<HTMLButtonElement>(`[aria-label="${t("newagent.home_folder")}"]`)!);
      await tick();
      expect(field().value).toBe("/home/me");
      expect(view()).toBe("browse");
      expect(crumbs()).toEqual(["~"]);
      expect(rows()).toEqual(["notes"]);
    });

    it("keeps the list where it was when a folder gone into can't be read, with that folder picked", async () => {
      await typeFolder("/srv/work");
      await tick(300);
      await click(row("/srv/work/alpine"));
      await tick();
      expect(field().value).toBe("/srv/work/alpine");
      expect(asked.slice(-2)).toEqual(["/srv/work/alpine", "/srv/work"]);
      expect(rows()).toEqual(["Alpha", "alpine", "beta"]);
      expect(chosen()).toEqual(["/srv/work/alpine"]);
    });

    it("filters the rows by name, names starting with it first, and Enter there takes the first one left", async () => {
      await typeFolder("/srv/work");
      await tick(300);
      await input(filter(), "a");
      expect(rows()).toEqual(["Alpha", "alpine", "beta"]);
      await input(filter(), "ph");
      expect(rows()).toEqual(["Alpha"]);
      await input(filter(), "zz");
      expect(rows()).toEqual([]);
      expect(frame().textContent).toContain(t("newagent.no_matching_folders"));

      await input(filter(), "BET");
      await key(filter(), "Enter");
      await tick();
      expect(field().value).toBe("/srv/work/beta");
      expect(filter().value).toBe(""); // a folder gone into is not filtered by what narrowed the one before
      expect(rows()).toEqual(["src"]);
    });

    it("moves through the rows with the arrow keys from the path, and takes one with Enter", async () => {
      await typeFolder("/srv/work");
      await tick(300);
      await key(field(), "ArrowDown");
      await key(field(), "ArrowDown");
      const active = field().getAttribute("aria-activedescendant");
      expect(active && host.querySelector(`[id="${active}"]`)?.getAttribute("data-folder")).toBe("/srv/work/alpine");
      await key(field(), "ArrowUp");
      await key(field(), "ArrowUp");
      const wrapped = field().getAttribute("aria-activedescendant");
      expect(wrapped && host.querySelector(`[id="${wrapped}"]`)?.getAttribute("data-folder")).toBe("/srv/work/beta"); // from the first up to the last
      await key(field(), "Enter");
      await tick();
      expect(field().value).toBe("/srv/work/beta");
      expect(rows()).toEqual(["src"]);
    });

    it("leaves a relative path alone: it names no folder the computer would agree on, it narrows the rows", async () => {
      await typeFolder("repo");
      await tick(300);
      expect(asked.every((p) => p === "")).toBe(true);
      expect(view()).toBe("recent");
      expect(rows()).toEqual(["recent-repo"]);
      await typeFolder("work/al");
      await tick(300);
      expect(asked.every((p) => p === "")).toBe(true);
      expect(rows()).toEqual([]);
    });
  });

  describe("NewAgent's folder step never acts on what it no longer shows", () => {
    it("starts afresh when the path is typed: neither a filter left from before nor a keyed row takes Enter", async () => {
      await openFolderStep();
      await typeFolder("/srv/work");
      await tick(300);
      await input(filter(), "al");
      expect(rows()).toEqual(["Alpha", "alpine"]);
      await typeFolder("/srv");
      expect(filter().value).toBe("");
      await key(field(), "Enter");
      await tick();
      expect(asked.at(-1)).toBe("/srv");
      expect(field().value).toBe("/srv");
      expect(rows()).toEqual(["work"]);

      await key(field(), "ArrowDown");
      await typeFolder("/srv/work");
      expect(field().getAttribute("aria-activedescendant")).toBeNull();
      await key(field(), "Enter");
      await tick(300);
      expect(field().value).toBe("/srv/work");
      expect(rows()).toEqual(["Alpha", "alpine", "beta"]);
    });

    it("reports a failed read, retries both paths and leaves no stale crumbs or selectable rows", async () => {
      await openFolderStep();
      await typeFolder("/srv/work");
      await tick(300);
      await typeFolder("/missing/place");
      await tick(300);
      expect(asked.slice(-2)).toEqual(["/missing/place", "/missing"]);
      // the alert says what failed and carries the Retry that reads both paths again
      const alert = frame().querySelector('[role="alert"]')!;
      expect(alert.textContent).toContain(t("newagent.folder_unreadable"));
      const retry = [...alert.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === t("sidebar.retry"));
      expect(retry).toBeDefined();
      const before = asked.length;
      await click(retry!);
      await tick();
      expect(asked.length).toBe(before + 2);
      expect(crumbs()).toEqual([]);
      expect(rows()).toEqual([]);
      await input(filter(), "be");
      await key(filter(), "Enter");
      await tick(300);
      expect(field().value).toBe("/missing/place");
    });

    it("shows a computer's empty Recent as empty, not the folders of the sessions the hub listed", async () => {
      RECENT = null;
      state.sessions = { computer: [{ session_id: "s1", machine_id: "computer", cwd: "/srv/removed-since", updated_at: "2026-11-29T00:00:00Z" }] };
      await openFolderStep();
      expect(options().map((o) => o.dataset.folder)).toEqual(["/home/me/notes"]); // Browse: home, no Recent
      expect(frame().querySelector('[data-folder-view="recent"]')).toBeNull();
    });

    it("never starts in a name typed to narrow the rows, and says what to type", async () => {
      await openFolderStep();
      await typeFolder("recent");
      await tick(300);
      expect(rows()).toEqual(["recent-repo"]);
      expect(host.querySelector('[data-testid="new-agent-folder-hint"]')?.textContent).toBe(t("newagent.folder_needs_full_path"));
      const start = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("newagent.start"))!;
      expect(start.disabled).toBe(true);
      await key(field(), "Enter", true);
      await tick();
      expect(requested.some((p) => p.endsWith("/sessions"))).toBe(false);
      expect(localStorage.getItem("new.cwd.computer")).toBeNull();
      // Enter takes the one row the name leaves: a full path, then a start is possible
      await key(field(), "Enter");
      await tick(300);
      expect(field().value).toBe("/srv/work/recent-repo");
      expect(host.querySelector('[data-testid="new-agent-folder-hint"]')).toBeNull();
    });
  });

  describe("NewAgent's folder step with a folder filled in", () => {
    it("keeps the remembered Desktop folder without reading it until Browse opens", async () => {
      const saved = "/home/me/Desktop/work";
      localStorage.setItem("new.cwd.computer", saved);
      await openFolderStep();
      expect(field().value).toBe(saved);
      expect(asked).not.toContain(saved);
      expect(view()).toBe("recent");
      expect(rows()).toEqual(["recent-repo"]);
      await showView("browse");
      expect(asked.at(-1)).toBe(saved);
      expect(rows()).toEqual(["src"]);
      expect(crumbs()).toEqual(["~", "Desktop", "work"]);
    });

    it("marks a recent folder picked as the chosen one and stays on Recent", async () => {
      await openFolderStep();
      await click(row("/srv/work/recent-repo"));
      await tick();
      expect(field().value).toBe("/srv/work/recent-repo");
      expect(view()).toBe("recent");
      expect(chosen()).toEqual(["/srv/work/recent-repo"]);
      await showView("browse");
      expect(rows()).toEqual(["docs"]);
    });

    it("does not carry a picked Desktop folder to another computer", async () => {
      const desktop = "/home/me/Desktop/work";
      state.machines.push({ id: "second", name: "Second", online: true });
      localStorage.setItem("new.cwd.second", desktop);
      await openFolderStep();
      await typeFolder(desktop);
      await tick(300);
      expect(asked).toContain(desktop);
      await click(host.querySelector<HTMLElement>('[data-computer="second"]')!);
      await tick(300);
      expect(field().value).toBe(desktop);
      const dirs = vi.mocked(fetch).mock.calls
        .map(([request]) => new URL(String(request), "http://hub.invalid"))
        .filter((url) => url.pathname.endsWith("/machines/second/dirs"));
      expect(dirs.length).toBeGreaterThan(0);
      expect(dirs.map((url) => url.searchParams.get("path"))).not.toContain(desktop);
    });

    it("lists where browsing starts when the folder filled in is gone", async () => {
      localStorage.setItem("new.cwd.computer", "/srv/work/gone");
      await openFolderStep();
      expect(asked).not.toContain("/srv/work/gone");
      expect(view()).toBe("recent");
      await showView("browse");
      expect(asked.slice(-2)).toEqual(["/srv/work/gone", ""]);
      expect(rows()).toEqual(["notes"]);
    });
  });
});

// "New agent" opened on a place (a project's + in By project, a space's or a board card's New agent, #13523): the
// computer and the folder are filled in, so with a fine pointer the caret is in the first message, ready for it; on a
// touch screen the sheet keeps the keyboard down, and an opening on no place leaves the focus where the sheet puts it.
describe("placed", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({ getState: () => statePlaced, useStore: (selector: (value: { machines: Machine[] }) => unknown) => selector(statePlaced), hubHas: () => false }))());
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (value: unknown) => new Response(JSON.stringify(value), { headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement;

  let root: Root;

  const firstMessage = () => host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${t("newagent.first_message")}"]`)!;

  const folderField = () => [...host.querySelectorAll<HTMLInputElement>("input")].find((i) => i.placeholder === t("newagent.folder_placeholder"))!;

  async function open(preset: NewAgentPreset | null) {
    await act(async () => root.render(<NewAgent open preset={preset} onClose={() => {}} />));
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
  }

  beforeEach(() => {
    vi.useFakeTimers();
    statePlaced.machines = [{ id: "laptop", name: "Laptop", online: true }, { id: "server", name: "Server", online: true }];
    statePlaced.fine = true;
    localStorage.clear();
    // the media list is kept once read (lib/viewport.ts): its answer follows `state.fine`
    (mediaStub.use = (query: string) => ({ get matches() { return query === "(any-pointer: fine)" && statePlaced.fine; }, media: query, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), "http://hub.invalid");
      if (url.pathname.endsWith("/dirs")) return json({ path: url.searchParams.get("path") || "/home/me", parent: "/", entries: [] });
      return json({});
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("New agent opened on a place (#13523)", () => {
    it("fills in the computer and the folder and puts the caret in the first message", async () => {
      await open({ machineId: "server", cwd: "/srv/site" });
      expect(folderField().value).toBe("/srv/site");
      // the computer picked is the one drawn chosen
      const tile = (id: string) => host.querySelector<HTMLButtonElement>(`[data-computer="${id}"]`)!;
      expect(tile("server").getAttribute("aria-pressed")).toBe("true");
      expect(tile("laptop").getAttribute("aria-pressed")).toBe("false");
      expect(document.activeElement).toBe(firstMessage());
    });

    it("leaves the keyboard down on a touch screen", async () => {
      statePlaced.fine = false;
      await open({ machineId: "server", cwd: "/srv/site" });
      expect(folderField().value).toBe("/srv/site");
      expect(document.activeElement).not.toBe(firstMessage());
    });

    it("leaves the caret alone when it opens on no place", async () => {
      await open(null);
      expect(document.activeElement).not.toBe(firstMessage());
      await open({ prompt: "Summarize the notes" });
      expect(document.activeElement).not.toBe(firstMessage());
    });
  });
});

// "New agent" names a model provider by its display name (#5029): in the model panel (#5104) its rail cell, its group and
// the pill by the title alone; "Follow Model settings" says the default's provider by its title; the note under the box
// for a launcher that can't start here and its help have the startup ID beside the name (in mono), a preset the ID in its
// tooltip. An ID this computer's list doesn't have is looked up in the model configuration's providers; a recent setup
// on such a launcher is no preset. An rc alias has no display name and reads as before (its ID, in mono where the ID is
// shown).
describe("provider names", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => state,
      useStore: (selector: (value: typeof state) => unknown) => selector(state),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const LAUNCHERS: Launcher[] = [
    { name: "relay-example-com", display_name: "我的中转 站", agent: "claude", model: "glm-5" },
    { name: "cc_glm", agent: "claude" },
    { name: "team-relay", display_name: "Team relay", health: { state: "blocked", kind: "not_in_terminal", checked_at: "2026-11-09T08:00:00Z" } },
  ];

  const PURPOSE = {
    purpose: { id: "agent.new", effective: { provider: "launcher.relay-example-com" } },
    providers: [
      { id: "launcher.relay-example-com", name: "我的中转 站", kind: "launcher" },
      { id: "launcher.elsewhere", name: "Elsewhere relay", kind: "launcher" },
    ],
  };

  const setup = (s: Partial<RecentSetup>): RecentSetup => ({ machine: "mac", cwd: "/code/app", launcher: "", model: "", agent_type: "claude", mode: "", effort: "", at: "2026-11-09T03:00:00Z", ...s });

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); });

  const q = (sel: string) => document.body.querySelector<HTMLElement>(sel);

  const presets = () => [...document.body.querySelectorAll<HTMLButtonElement>('[data-testid="new-agent-presets"] [data-preset]')];

  const button = (text: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === text)!;

  const pill = () => q("[data-testid=new-agent-model] [data-model-pill]")!;

  const rows = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")];

  const row = (key: string) => rows().find((r) => r.dataset.panelRow === key)!;

  const group = (name: string) => [...document.body.querySelectorAll<HTMLElement>("[data-panel-section]")].find((g) => g.getAttribute("aria-label") === name);

  async function openPanel() {
    act(() => pill().click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    // These caller tests inspect model actions; disclose the catalog first.
    for (const header of document.body.querySelectorAll<HTMLButtonElement>('[data-panel-launcher][aria-expanded="false"]')) act(() => header.click());
    await flush();
  }

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [{ id: "mac", name: "Mac", online: true }];
    localStorage.clear();
    localStorage.setItem("new.machine", "mac");
    localStorage.setItem("new.cwd.mac", "/code/app");
    // the latest on a launcher only the model configuration has (Elsewhere relay), then two this computer has
    localStorage.setItem(recentSetupsKey(), JSON.stringify([setup({ launcher: "elsewhere" }), setup({ launcher: "relay-example-com" }), setup({ cwd: "/code/web", launcher: "cc_glm" })]));
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json(PURPOSE);
      if (url.includes("/launchers/") && url.includes("/models")) return json({ models: [] });
      if (url.includes("/launchers")) {
        return json({
          launchers: LAUNCHERS,
          default: { provider: "relay-example-com", model: "glm-5" },
          tiers: [{ name: "quick", launcher: "relay-example-com", model: "glm-5" }, { name: "alias", launcher: "cc_glm" }],
          tiers_profile: { id: "p", name: "Daily" },
        });
      }
      return json({ path: "/code", entries: [] });
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() => root.render(<NewAgent open onClose={() => {}} />));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("New agent: provider display names (#5029)", () => {
    // The launcher chips are gone (#5104): the panel draws every provider by its title, as Cindy's does, with no startup ID
    // beside it (the tooltips and the monospace alias that were the chips' are no longer there).
    it("titles each launcher by its display name in the panel and the pill; an rc alias by its ID", async () => {
      await flush();
      expect(pill().title).toContain("我的中转 站");
      expect(pill().title).not.toContain("relay-example-com");
      await openPanel();
      const cells = [...document.body.querySelectorAll<HTMLElement>("[data-panel-launcher]")].filter((c) => !["recent", "favorites", "all"].includes(c.dataset.panelLauncher!));
      expect(cells.map((c) => [c.dataset.panelLauncher, c.getAttribute("aria-label")])).toEqual([
        ["relay-example-com", "我的中转 站"],
        ["cc_glm", "cc_glm"],
        ["team-relay", "Team relay"],
      ]);
      // the startup ID is secondary text (#5029): the rail cell's tooltip, small and monospace in the group's header
      expect(cells.map((c) => c.title)).toEqual(["我的中转 站 (relay-example-com)", "cc_glm", "Team relay (team-relay): 这台电脑的终端里用不了"]);
      expect(group("我的中转 站")).toBeDefined();
      expect(group("cc_glm")).toBeDefined();
      expect(group("relay-example-com")).toBeUndefined();
      // The model stays beneath the named launcher, rather than repeating the heading on each row.
      expect(row("model:cc_glm\ndefault").closest("[data-panel-section]")?.getAttribute("aria-label")).toBe("cc_glm");
    });

    // The "Default: …" chip went with the chips, and its ID tooltip with it: the follow row says the provider by its title.
    it("names the default's provider by its title in Follow Model settings", async () => {
      await flush();
      await openPanel();
      const follow = q("[data-follow-row]")!;
      expect(follow.getAttribute("aria-pressed")).toBe("true");
      expect(follow.textContent).toBe("跟随模型配置我的中转 站 · glm-5");
    });

    it("names a blocked launcher by its title in its group, its ID beside it in mono in the note and its help", async () => {
      await flush();
      await openPanel();
      const blocked = group("Team relay")!;
      expect(blocked.textContent).toContain("这台电脑的终端里用不了");
      act(() => [...blocked.querySelectorAll("button")].find((b) => b.textContent === "怎么修好")!.click());
      const help = q('[data-testid="launcher-blocked-help"]')!;
      expect(help.textContent).toContain("Team relay");
      expect(help.textContent).toContain("team-relay");
      expect(help.textContent).toContain("「Team relay」");
      // tried anyway: the launcher that runs this time is said under the box, its ID beside its title
      act(() => button("仍然使用").click());
      const note = q('[data-testid="new-agent-blocked"]')!;
      const span = (text: string) => [...note.querySelectorAll("span")].find((s) => s.textContent === text)!;
      const [title, id] = [span("Team relay"), span("team-relay")];
      expect([title.textContent, title.className.includes("font-mono")]).toEqual(["Team relay", false]);
      expect([id.textContent, id.className.includes("font-mono")]).toEqual(["team-relay", true]);
      expect(note.querySelector("button")!.getAttribute("aria-label")).toBe("怎么修好 Team relay");
    });

    it("names a preset's launcher by its display name, its ID in the tooltip, and offers none on a launcher this computer lacks", async () => {
      await flush();
      // the computer's own title, its ID the tooltip's second line; the alias is its ID, said once
      expect(presets().map((p) => [p.textContent, p.title])).toEqual([
        ["我的中转 站", "我的中转 站\nrelay-example-com"],
        ["cc_glm", "cc_glm"],
      ]);
      // "elsewhere" is only the model configuration's (titled "Elsewhere relay" there): this computer can't run it
      const shown = q('[data-testid="new-agent-presets"]')!;
      expect(shown.textContent).not.toContain("Elsewhere relay");
      expect(presets().some((p) => p.title.includes("elsewhere"))).toBe(false);
    });
  });
});

// Model-profile Agent presets (tiers) stay on the hub for Assistant and A2A dispatch; the web model selector's
// Recent and favorites view lists only saved favorites and recent picks, never tier rows such as backend or frontend.
describe("tiers", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (async (importOriginal) => {
      const actual = await importOriginal<typeof import("../lib/store")>();
      return {
        ...actual,
        getState: () => state,
        useStore: (selector: (value: typeof state) => unknown) => selector(state),
        hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
      };
    })(<T,>() => vi.importActual<T>("../lib/store")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const TIERS = [
    { name: "backend", launcher: "claude", model: "opus", effort: "max", description: "Backend tasks" },
    { name: "frontend", launcher: "claude", model: "opus", effort: "max", description: "Frontend tasks" },
    { name: "simple", launcher: "agy", model: "gemini-4-neon-xhigh", description: "Simple tasks" },
  ];

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });

  const pill = () => document.body.querySelector<HTMLButtonElement>("[data-model-pill]")!;

  const panel = () => document.body.querySelector<HTMLElement>("[data-model-panel]");

  let wideMode = true;

  const mediaListeners = new Set<() => void>();

  function installMatchMedia() {
    (mediaStub.use = (q: string) => ({
      get matches() {
        return wideMode ? q === "(min-width: 768px)" || q === "(any-pointer: fine)" : false;
      },
      media: q,
      addEventListener(_type: string, fn: () => void) { mediaListeners.add(fn); },
      removeEventListener(_type: string, fn: () => void) { mediaListeners.delete(fn); },
    }));
  }

  function setWideMode(wide: boolean) {
    wideMode = wide;
    for (const fn of mediaListeners) fn();
  }

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [{ id: "mac", name: "Mac", online: true }];
    localStorage.clear();
    localStorage.setItem("new.cwd.mac", "/code/app");
    setWideMode(true);
    installMatchMedia();
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.includes("/launchers/claude/models")) return json({ agent: "claude", models: [{ id: "default", name: "Default", default: true }, { id: "opus", name: "Opus 5.5", efforts: ["high", "max"] }] });
      if (url.includes("/launchers/agy/models")) return json({ agent: "agy", models: [{ id: "gemini-4-neon-xhigh", name: "Gemini 4 Neon (xhigh)", default_effort: "xhigh" }] });
      if (url.includes("/machines/mac/launchers")) return json({ launchers: [{ name: "claude", agent: "claude" }, { name: "agy", agent: "agy" }], tiers: TIERS });
      return json({ path: "/code", entries: [] });
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  async function openModelPanel() {
    act(() => pill().click());
    await act(async () => { await vi.dynamicImportSettled(); });
    await flush();
    expect(panel()).not.toBeNull();
  }

  describe("web model selector omits hub Agent presets (tiers)", () => {
    it.each([true, false])("FolderAgentDraft hides profile tiers in wide=%s mode and keeps Recent and favorites to saved setups only", async (wide) => {
      setWideMode(wide);
      localStorage.setItem(panelStoreKey("agent", "recent"), JSON.stringify([{ provider: "claude", model: "opus", effort: "high" }]));
      await act(async () =>
        root.render(
          <FolderAgentDraft
            draft={{
              id: "d1",
              key: "d1",
              owner: credentialOwner(),
              manager: defaultManager(),
              machine: "mac",
              cwd: "/code/app",
              label: "app",
              choice: { launcher: "", model: "", effort: "" },
              permissionMode: "",
              attachments: { images: [] },
              submitting: false,
            }}
          />,
        ),
      );
      await flush();
      await openModelPanel();

      if (wide) {
        const savedSide = [...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-side]")].find((b) => b.dataset.panelSide === "\nsaved")!;
        expect(savedSide).not.toBeNull();
        act(() => savedSide.click());
        await flush();
      }

      expect(document.body.querySelector('[data-panel-section="presets"]')).toBeNull();
      const quick = document.body.querySelector<HTMLElement>("[data-panel-quick]")!;
      expect(quick).not.toBeNull();
      expect(quick.textContent).toContain("Opus 5.5");
      for (const tierName of ["backend", "frontend", "simple"]) {
        expect(panel()!.textContent).not.toContain(tierName);
      }
    });

    it("NewAgent hides Recent and favorites when there are no saved setups even if the hub returns tiers", async () => {
      await act(async () => root.render(<NewAgent open onClose={() => {}} />));
      await flush();
      await openModelPanel();

      expect([...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-side]")].find((b) => b.dataset.panelSide === "\nsaved")).toBeUndefined();
      expect(document.body.querySelector('[data-panel-section="presets"]')).toBeNull();
      for (const tierName of ["backend", "frontend", "simple"]) {
        expect(panel()!.textContent).not.toContain(tierName);
      }
    });
  });
});
