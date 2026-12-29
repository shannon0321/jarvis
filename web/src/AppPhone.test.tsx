// @vitest-environment jsdom
// A phone over the real shell: one page is on the screen, its bar names the page Back shows, and Back, by the button, by the
// browser or after a reload, goes there. The chats use the real header controls and composer bar with a fake hub.
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia = ((query: string) => ({ matches: query.startsWith("(max-width"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  Element.prototype.scrollIntoView ??= () => {};
});
function Chat({ id }: { id: string }) {
  const row = getSession("mac", id);
  return <div data-conversation={id}><SidebarButton /><RailToggle /><HomeButton /><RailFold />
    <ConversationBar session={row} main={id === "main"} away={false} />
  </div>;
}
vi.mock("./views/PersonaAssistant", () => ({ PersonaAssistant: () => <Chat id="main" /> }));
vi.mock("./views/chat/ChatView", async (load) => ({ ...(await load<typeof import("./views/chat/ChatView")>()), ChatView: ({ sid }: { sid: string }) => <Chat id={sid} /> }));
vi.mock("./views/Machines", () => ({ Machines: () => <PageHead>Machines</PageHead> }));
vi.mock("./views/machines/MachineDetail", () => ({ MachineDetail: () => <PageHead>MacBook</PageHead> }));
vi.mock("./lib/store", async (load) => ({ ...(await load<typeof import("./lib/store")>()), connect: () => {}, disconnect: () => {} }));
import { App } from "./App";
import { t } from "./i18n";
import { setToken } from "./lib/api";
import { afterBack, onOverlayEntry, openOverlay } from "./lib/back-close";
import { setRail } from "./lib/cockpit";
import { showSidebar } from "./lib/handoff";
import { getPanel, openPanel } from "./lib/panel";
import { navigate } from "./lib/router";
import { getSession, getState, refresh, reset } from "./lib/store";
import type { Todo } from "./lib/todos";
import { todoView } from "./test-support/todo-view";
import { Dialog, Menu } from "./ui/atoms";
import { HomeButton, PageHead } from "./ui/PageHead";
import { ConversationBar } from "./views/chat/ConversationBar";
import { RailFold, RailToggle } from "./views/cockpit/RailStrip";
import { SidebarButton } from "./views/ShellSwitch";
import "./views/cockpit/TaskBrief";
import "./views/Settings";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const at = "2026-11-10T08:00:00Z";
const session = (sid: string, title: string) => ({ machine_id: "mac", session_id: sid, title, cwd: "/code", status: "working", state: "working", updated_at: at });
const todo = (id: string, title: string, sid: string, more: Partial<Todo> = {}): Todo => ({ id, title, created_at: at, updated_at: at, origin: "main", agents: [{ machine_id: "mac", session_id: sid, linked_at: at }], view: todoView("agent_running"), ...more });
const answers: Record<string, unknown> = {
  "/api/v1/sessions": { sessions: [session("s1", "Release worker"), session("s2", "Notes worker")] }, "/api/v1/machines": { machines: [{ id: "mac", name: "MacBook", online: true }] },
  "/api/v1/todos": { todos: [todo("t1", "Ship the release", "s1"), todo("t2", "Write the notes", "s2", { part_of: "t1" })] }, "/api/v1/assistant": { machine_id: "mac", main: "main", conversations: [session("main", "Main")] },
  "/api/v1/usage/windows": { accounts: [{ id: "sample", name: "Codex", provider: "codex", sampled_at: new Date().toISOString(), windows: [{ label: "5h", window_minutes: 300, used_percent: 86 }] }] },
};
const MAIN = t("sidebar.main_chat"), TASKS = t("cockpit.palette_tasks"), SIDEBAR = t("lib-use-shortcuts.sidebar");
let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 6; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); }); };
const open = async (path?: string) => {
  if (path) history.replaceState(null, "", path);
  await act(() => refresh());
  await act(async () => root.render(<App />));
  await settle();
};
const press = async (el: Element | null | undefined) => { act(() => { (el as HTMLElement).focus(); (el as HTMLElement).click(); }); await settle(); };
const landed = async (go: () => void) => { await act(async () => { const gone = new Promise((r) => addEventListener("popstate", r, { once: true })); go(); await gone; }); await settle(); };
/** The page on the screen: the last one that takes input. Every other one is out of reach. */
const page = () => [...document.querySelectorAll<HTMLElement>("[data-sidebar-column], main, [data-rail=page]")].filter((el) => !el.closest("[inert]")).at(-1)!;
const back = () => page().querySelector<HTMLElement>("[data-page-back]");
const home = () => page().querySelector<HTMLElement>(`[aria-label="${t("cockpit.back_to_task", { title: MAIN })}"]:not([data-page-back])`);
/** Which page it is, where Back leads, and whether Main has a way of its own beside it. */
const seen = () => {
  const el = page(), it = el.matches("[data-sidebar-column]") ? "sidebar" : el.querySelector<HTMLElement>("[data-conversation]")?.dataset.conversation ?? el.querySelector("[data-task-heading] h2")?.textContent
    ?? (el.querySelector("[data-mission-rail]") ? "tasks" : [...el.querySelector("header")!.childNodes].find((node) => node instanceof Text)?.textContent);
  expect(el.querySelectorAll("[data-page-back]").length).toBe(it === "main" ? 0 : 1);
  return [it, back()?.textContent ?? null, home() !== null];
};

beforeEach(() => {
  localStorage.clear();
  setRail("open");
  setToken("tok");
  vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(Response.json(answers[new URL(url, "http://x").pathname] ?? {}))));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  const off = onOverlayEntry() && new Promise<void>((done) => afterBack(() => done()));
  await act(async () => root.unmount());
  await off;
  host.remove();
  history.replaceState(null, "", "/");
  reset();
  vi.unstubAllGlobals();
});

/** Main, its tasks, one of them, its subtask, and that one's Agent. */
const down = async () => {
  await open("/");
  await press(page().querySelector("[data-rail-toggle]"));
  await press(page().querySelector('[data-rail-task="t1"]'));
  await press(page().querySelector('[data-rail-task="t2"]'));
  await press(page().querySelector("[data-task-people] [data-agent-row]"));
};

describe("one page at a time", () => {
  it("keeps one reconnect action on the visible page when tasks cover the chat and after Back", async () => {
    const state = getState();
    Object.assign(state, { conn: "offline", link: { ...state.link, paused: true } });
    await open("/");
    const action = () => {
      const buttons = document.querySelectorAll("[data-connection-reconnect]");
      expect(buttons).toHaveLength(1);
      expect(page().contains(buttons[0])).toBe(true);
      expect(buttons[0].closest("[inert]")).toBeNull();
    };
    action();
    await press(page().querySelector("[data-rail-toggle]"));
    expect(page().matches("[data-rail=page]")).toBe(true);
    action();
    await landed(() => back()!.click());
    action();
  });

  it.each([["/", false], ["/s/mac/s1", false], ["/settings", true], ["/machines", true], ["/machines/mac", true]])("%s ends above the home indicator, by itself where its foot is a message box", async (path, clear) => {
    await open(path);
    expect(document.querySelector("main > :last-child")!.className.includes("safe-area-inset-bottom")).toBe(clear);
  });

  it("each step in is a page of its own, and each Back shows the page its bar named", async () => {
    await open("/");
    expect(seen()).toEqual(["main", null, false]);
    await press(page().querySelector("[data-rail-toggle]"));
    expect(seen()).toEqual(["tasks", MAIN, false]);
    expect(page().className).toContain("safe-area-inset-bottom"); // its last row ends above the home indicator
    await press(page().querySelector('[data-rail-task="t1"]'));
    expect(seen()).toEqual(["Ship the release", TASKS, true]);
    await press(page().querySelector('[data-rail-task="t2"]'));
    expect(seen()).toEqual(["Write the notes", "Ship the release", true]);
    await press(page().querySelector("[data-task-people] [data-agent-row]"));
    expect(seen()).toEqual(["s2", "Write the notes", true]);
    for (const want of [["Write the notes", "Ship the release", true], ["Ship the release", TASKS, true], ["tasks", MAIN, false], ["main", null, false]]) {
      await landed(() => back()!.click());
      expect(seen()).toEqual(want);
    }
  });

  it("the browser's Back does the same as the button, at every step", async () => {
    await down();
    const steps = [];
    for (let i = 0; i < 4; i++) { await landed(() => history.back()); steps.push(seen()[0]); }
    expect(steps).toEqual(["Write the notes", "Ship the release", "tasks", "main"]);
  });

  it("Main is one tap away from the deepest page, and nothing opens there again", async () => {
    await down();
    await landed(() => home()!.click());
    expect([seen(), location.pathname, getPanel(), onOverlayEntry()]).toEqual([["main", null, false], "/", null, false]);
    // from a page without an address too
    await press(page().querySelector("[data-rail-toggle]"));
    await press(page().querySelector('[data-rail-task="t1"]'));
    await press(page().querySelector('[data-rail-task="t2"]'));
    await landed(() => home()!.click());
    expect([seen(), getPanel(), onOverlayEntry()]).toEqual([["main", null, false], null, false]);
  });

  it("a page with an address names the page it was opened from, however far down Main is", async () => {
    await open("/");
    act(() => navigate({ name: "session", mid: "mac", sid: "s1", at: "m9" }));
    await settle();
    expect(seen()).toEqual(["s1", MAIN, false]);
    act(() => navigate({ name: "machines" }));
    await settle();
    expect(seen()).toEqual(["Machines", "Release worker", true]);
    act(() => navigate({ name: "machine", mid: "mac" }));
    await settle();
    expect(seen()).toEqual(["MacBook", t("app.title_machines"), true]);
    await landed(() => home()!.click());
    expect(seen()).toEqual(["main", null, false]);
  });

  const sidebar = () => press([...page().querySelectorAll("button")].find((el) => el.getAttribute("aria-label")?.startsWith(SIDEBAR)));
  const pick = (href: string) => press(page().querySelector(`a[href="${href}"]`));
  it("keeps subscription usage in the sidebar and the context ring in both chat bars", async () => {
    await open("/");
    const checkBar = () => {
      const bar = page().querySelector("[data-composer-bar]")!;
      expect(bar.textContent).not.toMatch(/%|MacBook|\bcode\b/);
      expect(bar.querySelector("[data-composer-place]")).toBeNull();
      expect(bar.querySelector("[role=progressbar]")).toBeNull();
      expect(bar.querySelector("[data-context-value]")).not.toBeNull();
    };
    checkBar();
    await sidebar();
    expect(page().querySelector("[data-usage-bars]")?.textContent).toContain("86%");
    await pick("/s/mac/s1");
    checkBar();
  });

  it("an Agent picked in the sidebar goes back to the sidebar, and from there to the next one in two taps", async () => {
    await open("/");
    await sidebar();
    expect(seen()).toEqual(["sidebar", MAIN, false]);
    // the page itself has the keyboard: a ring around its first button would say that somebody went there
    expect(document.activeElement).toBe(page());
    await pick("/s/mac/s1");
    expect(seen()).toEqual(["s1", SIDEBAR, true]);
    const entries = history.length;
    await landed(() => back()!.click());
    expect(seen()).toEqual(["sidebar", MAIN, false]);
    await pick("/s/mac/s2");
    expect([seen(), history.length]).toEqual([["s2", SIDEBAR, true], entries]);
    await landed(() => home()!.click());
    expect(seen()).toEqual(["main", null, false]);
  });

  it("the sidebar goes when the page under it is picked, and Main picked from anywhere is the one at the bottom", async () => {
    await open("/");
    act(() => navigate("/s/mac/s1"));
    await settle();
    act(() => showSidebar());
    await settle();
    expect(seen()).toEqual(["sidebar", "Release worker", false]); // its first row is Main
    await landed(() => page().querySelector<HTMLElement>('a[href="/s/mac/s1"]')!.click());
    expect(seen()).toEqual(["s1", MAIN, false]);
    act(() => showSidebar());
    await settle();
    await landed(() => page().querySelector<HTMLElement>('a[href="/"]')!.click());
    expect([seen(), history.state]).toEqual([["main", null, false], null]);
  });

  it("a menu that closes as its choice goes down to Main takes no entry of its own off as well", async () => {
    await open("/");
    act(() => navigate("/s/mac/s1"));
    await settle();
    act(() => showSidebar());
    await settle();
    const closeMenu = openOverlay(() => {});
    await landed(() => { navigate({ name: "persona" }); closeMenu(); });
    await act(() => new Promise((r) => setTimeout(r, 40)));
    expect([seen(), location.pathname, history.state]).toEqual([["main", null, false], "/", null]);
  });

  it("a link to Main in an Agent's chat goes down as well: the window it was opened from stays closed, whatever closes next", async () => {
    await down();
    await landed(() => navigate({ name: "persona" }));
    expect([seen(), getPanel()]).toEqual([["main", null, false], null]);
    await press(page().querySelector("[data-rail-toggle]"));
    await landed(() => back()!.click());
    expect([seen(), getPanel()]).toEqual([["main", null, false], null]);
  });

  it("after a reload every page still knows its way back", async () => {
    await down();
    await act(async () => root.unmount());
    root = createRoot(host);
    await open();
    expect(seen()).toEqual(["s2", "Write the notes", true]);
    for (const want of [["Write the notes", "Ship the release", true], ["Ship the release", TASKS, true], ["tasks", MAIN, false], ["main", null, false]]) {
      await landed(() => back()!.click());
      expect(seen()).toEqual(want);
    }
  });

  const line = () => page().querySelector("[data-rail-strip]")?.textContent;
  it.each([["/", MAIN], ["/s/mac/s1", "Release worker"]])("opens the session location from the ring on %s", async (path, title) => {
    await open(path);
    if (path === "/s/mac/s1") expect(line()).toBeUndefined();
    await press(page().querySelector("[data-context-value]"));
    const location = page().querySelector("[data-agent-inspector] [data-session-location]")!;
    expect([...location.querySelectorAll("dd")].map((row) => row.textContent)).toEqual(["MacBook", "/code"]);
    expect(back()?.textContent).toBe(title);
  });

  it("hides the phone live strip for a blank idle Agent with zero telemetry", async () => {
    vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(Response.json({
      ...answers,
      "/api/v1/sessions": { sessions: [{ ...session("s1", "Ship the release"), status: "idle", state: "idle" }] },
    }[new URL(url, "http://x").pathname] ?? {}))));
    await open("/s/mac/s1");
    expect([seen()[0], line()]).toEqual(["s1", undefined]);
  });

  it("what an Agent has beside it on a wide window is a page over it", async () => {
    await open("/s/mac/s1");
    act(() => openPanel({ kind: "link", url: "https://example.com/doc" }));
    await settle();
    expect(page().matches("[data-rail=page]")).toBe(true);
    // on the ground of the sides, not on the one any page of the phone has
    expect(page().classList).toContain("bg-canvas!");
    expect(back()?.textContent).toBe("Release worker");
    await landed(() => back()!.click());
    expect([seen()[0], getPanel()]).toEqual(["s1", null]);
  });
});

describe("over a page at most one light layer", () => {
  function Over({ menu, held }: { menu?: boolean; held?: boolean }) {
    const [open, setOpen] = useState(true);
    if (!menu) return <Dialog open={open} held={held} title="Rename" onClose={() => setOpen(false)}>…</Dialog>;
    return open && <Menu anchor={host} onClose={() => setOpen(false)} items={[{ key: "a", label: "A", onSelect() {} }]} />;
  }
  it.each([["a menu", <Over menu />, false], ["a dialog", <Over />, false], ["a dialog with words that would be lost", <Over held />, true]])("a page that comes takes %s along", async (_, layer, stays) => {
    await open("/");
    const over = createRoot(document.body.appendChild(document.createElement("div")));
    await act(async () => over.render(layer));
    const light = () => document.querySelector("[role=menu], [role=dialog]:not([data-rail], [data-sidebar-column])");
    expect(light()).not.toBeNull();
    act(() => navigate({ name: "machines" }));
    await settle();
    expect([seen()[0], light() !== null]).toEqual(["Machines", stays]);
    await act(async () => over.unmount());
    await settle();
  });
});
