// @vitest-environment jsdom
// The terminal's code did not download (a weak connection, a hub that was restarting): each view says so instead of
// waiting on, and its button downloads the code again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const network = { down: true, asked: 0, built: 0 };

function xterm() {
  network.asked++;
  if (network.down) throw new TypeError("Failed to fetch dynamically imported module");
  const disposable = () => ({ dispose: () => {} });
  class Terminal {
    cols = 80;
    rows = 24;
    element: HTMLElement | null = null;
    options: Record<string, unknown>;
    parser = { registerCsiHandler: disposable };
    constructor(options: Record<string, unknown>) { this.options = options; network.built++; }
    open(host: HTMLElement) { this.element = host.appendChild(document.createElement("div")); }
    onData = disposable;
    onResize = disposable;
    onWriteParsed = disposable;
    onSelectionChange = disposable;
    attachCustomKeyEventHandler() {}
    attachCustomWheelEventHandler() {}
    hasSelection = () => false;
    loadAddon() {}
    focus() {}
    reset() {}
    refresh() {}
    resize() {}
    write() {}
    dispose() {}
  }
  class FitAddon { proposeDimensions = () => ({ cols: 80, rows: 24 }); }
  class SearchAddon { onDidChangeResults = disposable; }
  return { Terminal, FitAddon, SearchAddon, ClipboardAddon: class {}, WebLinksAddon: class {}, matchTerminalWidths: () => {} };
}
vi.mock("./cjk", () => ({ cjkFontStack: () => Promise.resolve(null), terminalFontReady: () => Promise.resolve() }));

import { t } from "../../../i18n";
import { TerminalFeed } from "./feed";
import { FullTerminal } from "./FullTerminal";
import { LinkStatus } from "./LinkStatus";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  Object.assign(network, { down: true, asked: 0, built: 0 });
  vi.doMock("./xterm", xterm); // anew for each test: one that loaded would stay loaded
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }));
  localStorage.clear();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === label);
const loaded = () => act(async () => { await vi.dynamicImportSettled(); });

it("full view: the wait ends with the reason, and Reconnect downloads the terminal", async () => {
  act(() => root.render(<FullTerminal mid="m1" sid="s1" cwd="" slot={null} live delay={0} onFallback={() => {}} onFailed={() => {}} />));
  expect(host.textContent).toContain(t("terminal-full.opening"));
  await loaded();
  expect(host.textContent).not.toContain(t("terminal-full.opening"));
  expect(host.querySelector('[role="status"]')?.textContent).toContain(t("terminal-full.load_failed"));

  act(() => button(t("terminal-full.reconnect"))!.click());
  expect(host.textContent).toContain(t("terminal-full.opening"));
  await loaded();
  expect(network.asked).toBe(2);
  expect(host.textContent).toContain(t("terminal-full.load_failed")); // still down: said again

  network.down = false;
  act(() => button(t("terminal-full.reconnect"))!.click());
  await loaded();
  expect(network).toMatchObject({ asked: 3, built: 1 });
  expect(host.textContent).not.toContain(t("terminal-full.load_failed"));
});

it("single pane: Retry downloads the terminal, and nothing claims to be retrying until then", async () => {
  const feed = new TerminalFeed("m1", "s1");
  await feed.mount(document.createElement("div"), document.createElement("div"));
  expect(feed.snapshot()).toMatchObject({ ready: false, loaded: true, failure: t("session-terminal-feed.load_failed") });
  act(() => root.render(<LinkStatus feed={feed} />));
  expect(host.textContent).toContain(t("session-terminal-feed.load_failed"));
  expect(host.textContent).not.toContain(t("lib-terminal.retrying"));

  network.down = false;
  act(() => button(t("session-terminal-linkstatus.retry"))!.click());
  expect(feed.snapshot()).toMatchObject({ loaded: false, failure: null, stale: false }); // the wait is back
  await loaded();
  expect(network).toMatchObject({ asked: 2, built: 1 });
  expect(feed.snapshot().ready).toBe(true);
  feed.dispose();
});
