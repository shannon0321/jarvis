// @vitest-environment jsdom
// The left column as a whole: its head, the keys that walk it, whose row is lit, its fold to the dock, and a phone's page of it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const screen = vi.hoisted(() => {
  const screen = { narrow: false };
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({ get matches() { return screen.narrow && query.startsWith("(max-width: 1023px"); }, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
  Element.prototype.scrollIntoView ??= () => {};
  return screen;
});
import { t } from "../i18n";
import { COLLAPSED_KEY, getLayout, toggleSidebarColumn, useLayout } from "../lib/layout";
import type { Route } from "../lib/router";
import { BINDINGS } from "../lib/shortcuts";
import { stepSidebarRow } from "../lib/sidebar-api";
import { reset } from "../lib/store";
import { set } from "../lib/store-state";
import type { Session } from "../lib/types";
import { useShortcuts } from "../lib/use-shortcuts";
import { PageBar } from "../ui/PageHead";
import { MissionProvider } from "./cockpit/mission-context";
import { Sidebar } from "./Sidebar";
import { SidebarRail } from "./SidebarRail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const agent = (id: string, over: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: id, title: `Agent ${id}`, cwd: "/work/app", status: "idle", state: "idle", started_at: at(60 + Number(id)), updated_at: at(5), ...over });
let host: HTMLDivElement, root: Root;
const search = vi.fn(), add = vi.fn(), left = vi.fn();
const button = (name: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.getAttribute("aria-label") === name || b.textContent?.startsWith(name))!;
const lit = () => [...host.querySelectorAll('[aria-current="page"]')].map((el) => el.textContent);
const settle = async () => { for (let i = 0; i < 4; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const show = async (route: Route = { name: "persona" }, phone?: string) => {
  await act(async () => root.render(<MissionProvider><PageBar.Provider value={phone ? { name: "Sidebar", under: phone, phone: {} } : null}><Sidebar route={route} onSearch={search} onNewAgent={add} onNavigate={left} /></PageBar.Provider></MissionProvider>));
  await settle();
};
beforeEach(() => {
  localStorage.clear();
  screen.narrow = false;
  if (getLayout().sidebarCollapsed) toggleSidebarColumn();
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  history.replaceState(null, "", "/");
  for (const fn of [search, add, left]) fn.mockClear();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() => set({ loaded: true, conn: "online", features: ["terminal_panes"], machines: [{ id: "m1", name: "Dev box", online: true }], sessions: { m1: [agent("1"), agent("2", { slot_id: "t1", space_id: "w1" })] } }));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.unstubAllGlobals();
});

describe("its head", () => {
  it("is the assistant, search and a new Agent, and Main; over the names stand the button that folds them all and the menu of the list", async () => {
    await show();
    const all = [...host.querySelectorAll<HTMLElement>("button, a[href], input")];
    expect(all.map((el) => el.getAttribute("aria-label") ?? el.textContent)).toEqual(["Persona", t("sidebar.collapse"), "搜索Ctrl+K", t("sidebar.new_agent"), t("sidebar.main_chat"), "全部折叠", "Agent 列表选项", "app22 个 Agent", "Agent 15 分钟", "Agent 25 分钟"]);
    act(() => button("搜索").click());
    act(() => button(t("sidebar.new_agent")).click());
    // one press each
    expect([search.mock.calls.length, add.mock.calls.length]).toEqual([1, 1]);
    expect(document.querySelector("[role=menu]")).toBeNull();
  });

  it("has the pages in the assistant's menu, and counts the computers there while one is away", async () => {
    await show();
    act(() => button("Persona").click());
    const items = () => [...document.querySelectorAll<HTMLElement>("[role=menuitem]")], names = () => items().map((el) => el.textContent);
    expect(names()).toEqual([t("sidebar.nav_inbox"), t("sidebar.nav_routines"), t("sidebar.nav_machines"), t("sidebar.nav_terminal"), t("sidebar.nav_settings")]);
    act(() => set({ machines: [{ id: "m1", name: "Dev box", online: true }, { id: "m2", name: "Laptop", online: false }] }));
    expect(names()[2]).toBe(`${t("sidebar.nav_machines")}1/2`);
    act(() => items()[3]!.click());
    expect(location.pathname).toBe("/terminal");
    expect(left).toHaveBeenCalledOnce();
  });

  it("leaves a lost connection to the pill over the page, and says it for the ear alone", async () => {
    await show();
    expect(host.querySelector("[data-assistant-line]")).toBeNull();
    act(() => set({ conn: "offline" }));
    const line = host.querySelector("[data-assistant-line]")!;
    expect([line.textContent, line.className]).toEqual([t("sidebar.unreachable"), "sr-only"]);
    expect(line.closest("button")!.getAttribute("aria-describedby")).toBe(line.id);
  });

  it("says it itself on a phone, where the column lies over that pill", async () => {
    await show({ name: "persona" }, t("sidebar.main_chat"));
    act(() => set({ conn: "offline" }));
    const line = host.querySelector("[data-assistant-line]")!;
    expect(line.textContent).toBe(t("sidebar.unreachable"));
    expect(line.className).not.toContain("sr-only");
  });

  it("begins on a phone with the way back, and then the assistant", async () => {
    await show({ name: "persona" }, t("sidebar.main_chat"));
    const bar = host.querySelector("header")!;
    expect([...bar.querySelectorAll("button")].map((b) => b.textContent)).toEqual([t("sidebar.main_chat"), "Persona"]);
    expect(host.querySelector("[data-fold-sidebar]")).toBeNull();
  });

  it("says on Main's row how Main stands where the column lies over it, and leaves that to Main beside it", async () => {
    const main = agent("9", { session_id: "main", assistant: true, state: "working", status: "working" }), mark = () => host.querySelector('a[href="/"] [data-state]')?.getAttribute("data-state");
    act(() => set({ assistant: { machine_id: "m1", main: "main", conversations: [main] } }));
    await show();
    expect(mark()).toBeUndefined();
    act(() => root.render(null));
    screen.narrow = true;
    await show({ name: "persona" }, t("sidebar.main_chat"));
    expect(mark()).toBe("working");
  });
});

describe("the keys", () => {
  const key = (name: string) => act(() => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true })); });
  const here = () => document.activeElement!.textContent;
  it("go from row to row with up and down, headings among them, over what is closed, and stop at the ends", async () => {
    act(() => set({ sessions: { m1: [agent("1"), agent("9", { updated_at: at(5000), started_at: at(6000) }), agent("8", { cwd: "/work/old", updated_at: at(5000), started_at: at(6000) })] } }));
    await show();
    button("搜索").focus();
    const walked = [here()];
    for (let i = 0; i < 6; i++) { key("ArrowDown"); walked.push(here()); }
    expect(walked).toEqual(["搜索Ctrl+K", "主对话", "app11 个 Agent · 更早 1", "Agent 15 分钟", "更早1", "更早的项目1", "更早的项目1"]);
    key("ArrowUp");
    expect(here()).toBe("更早1");
    act(() => (document.activeElement as HTMLElement).click());
    key("ArrowDown");
    expect(here()).toBe("Agent 93 天");
  });

  it("open the row before and the one after, Main among them", async () => {
    await show({ name: "session", mid: "m1", sid: "1" });
    vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([{}] as unknown as DOMRectList);
    expect(stepSidebarRow(1)).toBe(true);
    expect(location.pathname).toBe("/s/m1/2");
    expect(stepSidebarRow(-1)).toBe(true);
    expect(location.pathname).toBe("/");
    vi.restoreAllMocks();
  });
});

describe("whose row is lit", () => {
  it.each<[string, Route, string[]]>([
    ["Main's", { name: "persona" }, ["主对话"]],
    ["an Agent's", { name: "session", mid: "m1", sid: "1" }, ["Agent 15 分钟"]],
    ["that of the pane a tab shows", { name: "tab", mid: "m1", space: "w1", slot: "t1" }, ["Agent 25 分钟"]],
    ["nobody's beside a page", { name: "inbox" }, []],
  ])("is %s", async (_, route, rows) => {
    await show(route);
    expect(lit()).toEqual(rows);
  });

  it("is the Agent's own wherever it was opened from", async () => {
    history.replaceState({ personaUnder: { path: "/inbox", steps: 1 } }, "", "/s/m1/1");
    await show({ name: "session", mid: "m1", sid: "1" });
    expect(lit()).toEqual(["Agent 15 分钟"]);
  });
});

describe("folded to the dock", () => {
  function Column({ narrow = false, toggleDrawer = () => {} }: { narrow?: boolean; toggleDrawer?: () => void }) {
    const folded = useLayout().sidebarCollapsed, route: Route = { name: "inbox" };
    useShortcuts({ route, narrow, toggleDrawer, closeDrawer: () => {}, toggleRail: () => false, toggleSettings: () => {} });
    return <MissionProvider><div data-sidebar-column>{folded ? <SidebarRail route={route} onSearch={search} onNewAgent={add} /> : <Sidebar route={route} onSearch={search} onNewAgent={add} />}</div></MissionProvider>;
  }
  const press = () => act(() => { dispatchEvent(new KeyboardEvent("keydown", { key: "b", code: "KeyB", ctrlKey: true, altKey: true, bubbles: true, cancelable: true })); });

  it("takes the focus along to the button that opens it again, and is kept in this browser", async () => {
    await act(async () => root.render(<Column />));
    const fold = button(t("sidebar.collapse"));
    expect([fold.getAttribute("aria-expanded"), fold.title.includes("Ctrl+Alt+B")]).toEqual(["true", true]);
    fold.focus();
    act(() => fold.click());
    expect(document.activeElement).toBe(button(t("sidebar.expand")));
    expect(localStorage.getItem(COLLAPSED_KEY)).toBe("1");
    expect([...host.querySelectorAll(".dock > .dock-item")].map((el) => el.getAttribute("aria-label"))).toEqual(["Persona", t("sidebar.search"), t("sidebar.main_chat"), t("sidebar.expand")]);
    act(() => button(t("sidebar.expand")).click());
    expect(document.activeElement).toBe(button(t("sidebar.collapse")));
  });

  it("takes no focus that was not there, and keeps in the column one that was on a row", async () => {
    await act(async () => root.render(<Column />));
    act(() => button(t("sidebar.collapse")).click());
    expect(document.activeElement).toBe(document.body);
    press();
    host.querySelector<HTMLElement>("[data-sidebar-session]")!.focus();
    press();
    expect(document.activeElement).toBe(button(t("sidebar.expand")));
  });

  it("goes by its key on a wide window, and on a narrow one the key is the drawer's", async () => {
    expect(BINDINGS["left-sidebar"]).toBe("Mod+Alt+B");
    const drawer = vi.fn();
    await act(async () => root.render(<Column narrow toggleDrawer={drawer} />));
    press();
    expect([drawer.mock.calls.length, getLayout().sidebarCollapsed]).toEqual([1, false]);
    await act(async () => root.render(<Column toggleDrawer={drawer} />));
    press();
    expect([drawer.mock.calls.length, getLayout().sidebarCollapsed]).toEqual([1, true]);
  });
});
