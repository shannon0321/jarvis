// @vitest-environment jsdom
// The Terminals page: named and refreshed from its header, and a terminal opened by its address has the list beside it,
// or under it on a phone, with the way back.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
const media = vi.hoisted(() => {
  const state = { narrow: false };
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((q: string) => ({ get matches() { return q.startsWith("(max-width") && state.narrow; }, media: q, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
  return state;
});
vi.mock("../session/TerminalPanel", () => ({ TerminalPanel: ({ sid }: { sid: string }) => <div data-terminal={sid} /> }));
import { t } from "../../i18n";
import { getState, reset } from "../../lib/store";
import { TerminalPage } from "./TerminalPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const panes = { hosts: [{ kind: "herdr", stream: true, control: true, new_tab: true, workspaces: [{ id: "w1", label: "app" }], tabs: [{ id: "t1", workspace_id: "w1", label: "shell" }],
  panes: [{ pane: "w1:p1", terminal: "pane:w1:p1", tab_id: "t1", workspace_id: "w1", title: "build", cwd: "/srv/app" }] }] };
let host: HTMLDivElement, root: Root, reads: number;
const render = (route: Parameters<typeof TerminalPage>[0]["route"]) => act(async () => root.render(<TerminalPage route={route} />));
const list = () => host.querySelector<HTMLElement>("[data-terminals-list]")!;
const row = () => list().querySelector<HTMLAnchorElement>("a")!;

beforeEach(() => {
  media.narrow = false;
  reads = 0;
  vi.stubGlobal("fetch", vi.fn((url: string) => { if (url.endsWith("/panes")) reads++; return Promise.resolve(Response.json(panes)); }));
  Object.assign(getState(), { loaded: true, machines: [{ id: "mac", name: "MacBook", online: true }] });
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

it("says what it is, lists the terminals, and reads them again from its header", async () => {
  await render({ name: "terminal" });
  expect(host.querySelector("h1")?.textContent).toBe(t("terminal-terminalpage.terminals"));
  expect(row().textContent).toContain("build");
  expect(row().getAttribute("href")).toBe("/terminal/mac/pane%3Aw1%3Ap1");
  expect(host.textContent).toContain(t("terminal-terminalpage.pick_terminal"));
  const before = reads;
  await act(async () => host.querySelector<HTMLButtonElement>(`header button[aria-label="${t("terminal-terminalpage.refresh")}"]`)!.click());
  expect(reads).toBe(before + 1);
});

it.each([["beside its list", false], ["over its list on a phone, with the way back to it", true]])("shows a terminal opened by its address %s", async (_, narrow) => {
  media.narrow = narrow;
  await render({ name: "terminal", mid: "mac", id: "pane:w1:p1" });
  expect(host.querySelector("[data-terminal]")?.getAttribute("data-terminal")).toBe("pane:w1:p1");
  expect(row().getAttribute("aria-current")).toBe("page");
  expect(list().hasAttribute("inert")).toBe(narrow);
  const back = [...host.querySelectorAll("a")].find((a) => a.textContent === t("terminal-terminalpage.back_terminals"));
  expect(back?.getAttribute("href")).toBe("/terminal?view=terminals");
});
