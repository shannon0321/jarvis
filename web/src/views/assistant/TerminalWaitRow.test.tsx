// @vitest-environment jsdom
// The main conversation's row for a personad tty-exec terminal that waits for the owner: it comes with the assistant's
// event, opens the command's own terminal over the page (never a text field that sends a message), and goes when the
// command ends.
import { act, lazy, Suspense, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const hub = vi.hoisted(() => ({ listeners: new Map<string, Set<(msg: Record<string, unknown>) => void>>() }));
vi.mock("../../lib/store", async (load) => ({
  ...(await load<typeof import("../../lib/store")>()),
  onHubEvent: (type: string, l: (msg: Record<string, unknown>) => void) => {
    if (!hub.listeners.has(type)) hub.listeners.set(type, new Set());
    hub.listeners.get(type)!.add(l);
    return () => hub.listeners.get(type)?.delete(l);
  },
}));
const api = vi.hoisted(() => vi.fn(() => Promise.resolve({ terminals: [] })));
vi.mock("../../lib/api", async (load) => ({ ...(await load<typeof import("../../lib/api")>()), api }));
const opened = vi.hoisted(() => vi.fn());
vi.mock("../../lib/handoff", async (load) => ({ ...(await load<typeof import("../../lib/handoff")>()), openAgent: opened }));
const panels = vi.hoisted(() => [] as Record<string, unknown>[]);
vi.mock("../session/TerminalPanel", () => ({
  TerminalPanel: (props: Record<string, unknown>) => {
    panels.push(props);
    return <div data-stub-terminal={`${String(props.mid)}/${String(props.sid)}`} />;
  },
}));

import { t } from "../../i18n";
import { INTERACTIVE_TERMINALS_EVENT, resetInteractiveTerminals, useInteractiveTerminals, type InteractiveTerminalWait } from "../../lib/interactive-terminals";
import TerminalWaitRow from "./TerminalWaitRow";
import { FINISHED_MS } from "./TerminalWaitSheet";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const TerminalWaitHost = lazy(() => import("./TerminalWaitHost").then((m) => ({ default: m.TerminalWaitHost })));
/** The rows as the rail draws them, and the terminal that was opened as the shell holds it. */
function Waits() {
  const [open, setOpen] = useState<InteractiveTerminalWait>();
  return <>
    {useInteractiveTerminals().map((x) => <TerminalWaitRow key={x.id} terminal={x} onOpen={() => setOpen(x)} />)}
    {open && <Suspense fallback={null}><TerminalWaitHost terminal={open} onClose={() => setOpen(undefined)} /></Suspense>}
  </>;
}

const wire = (patch: Record<string, unknown> = {}) => ({
  id: "run-1", machine_id: "laptop", machine_name: "Example laptop", session_id: "worker", session_title: "Release worker",
  todo_id: "td-1", todo_title: "Ship the release", title: "Sign in to the VPN", hint: "one-time code", waiting: true,
  started_at: "2026-01-02T03:04:05Z", terminal_url: "/s/laptop/worker?view=term", ...patch,
});
const emit = (terminals: unknown[]) =>
  act(() => hub.listeners.get(INTERACTIVE_TERMINALS_EVENT)?.forEach((l) => l({ type: INTERACTIVE_TERMINALS_EVENT, terminals })));
const flush = async () => {
  for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); });
};
/** Until `find` finds something: a lazy chunk (the sheet, then the terminal panel in it) is in after a few rounds. */
const settle = async (find: () => Element | null) => {
  const end = performance.now() + 4000; // the sheet is imported on demand, which takes a busy machine a while
  while (!find() && performance.now() < end) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  return find();
};
const button = (label: string, within: ParentNode = document.body) =>
  [...within.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === label);

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  resetInteractiveTerminals();
  hub.listeners.clear();
  api.mockClear();
  opened.mockClear();
  panels.length = 0;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

describe("a terminal that waits for the owner (personad tty-exec)", () => {
  it("draws nothing while no terminal waits", async () => {
    act(() => root.render(<Waits />));
    await flush();
    expect(api).toHaveBeenCalledWith("/interactive-terminals", expect.objectContaining({ isAuthContextCurrent: expect.any(Function) }));
    expect(host.querySelector("[data-terminal-wait]")).toBeNull();
  });

  it("says which Agent waits, where and for what, and opens its terminal over the page", async () => {
    act(() => root.render(<Waits />));
    await flush();
    emit([wire()]);
    const row = host.querySelector<HTMLElement>('[data-terminal-wait="run-1"]')!;
    expect(row.dataset.waiting).toBe("true");
    // what for comes first; the line over the card names the task and its Agent
    expect(row.textContent).toMatch(/^one-time code/);
    expect(row.textContent).toContain("Sign in to the VPN · Example laptop");
    expect(row.textContent).not.toMatch(/Release worker|Ship the release/);
    // no field on the row: the owner types only into the terminal itself
    expect(row.querySelector("input, textarea")).toBeNull();

    act(() => button(t("main-terminal-wait.view_agent"), row)!.click());
    expect(opened).toHaveBeenCalledWith("laptop", "worker");

    act(() => button(t("main-terminal-wait.open"), row)!.click());
    expect(await settle(() => document.body.querySelector('[data-stub-terminal="laptop/worker"]'))).not.toBeNull();
    const sheet = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(sheet.contains(document.body.querySelector("[data-stub-terminal]"))).toBe(true);
    // it takes control at once, whatever "View only" this browser keeps (TerminalFeed's drive)
    expect(panels.at(-1)).toMatchObject({ mid: "laptop", sid: "worker", singlePane: true, embedded: true, drive: true });
    expect(sheet.querySelector("[data-terminal-safety]")?.textContent).toBe(t("main-terminal-wait.safety"));
    expect(sheet.textContent).toContain("Release worker");
  });

  it("keeps the open sheet in step with its terminal: a prompt that appears and a new hint show at once", async () => {
    act(() => root.render(<Waits />));
    await flush();
    emit([wire({ waiting: false, hint: "" })]);
    act(() => button(t("main-terminal-wait.open"), host)!.click());
    expect(await settle(() => document.body.querySelector("[data-stub-terminal]"))).not.toBeNull();
    const sheet = () => document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(sheet().textContent).toContain(t("main-terminal-wait.running", { agent: "Release worker", machine: "Example laptop" }));
    expect(sheet().textContent).not.toContain("Verification code:");

    emit([wire({ waiting: true, hint: "Verification code:" })]);
    expect(sheet().textContent).toContain(t("main-terminal-wait.waiting", { agent: "Release worker", machine: "Example laptop" }));
    expect(sheet().textContent).toContain("Verification code:");
    // the same terminal: its panel stays mounted, not opened again
    expect(sheet().querySelectorAll("[data-stub-terminal]")).toHaveLength(1);
  });

  it("says the command ended, then puts the sheet away, and the row goes with the command", async () => {
    act(() => root.render(<Waits />));
    await flush();
    emit([wire()]);
    act(() => button(t("main-terminal-wait.open"), host)!.click());
    expect(await settle(() => document.body.querySelector("[data-stub-terminal]"))).not.toBeNull();
    vi.useFakeTimers();
    emit([]);
    expect(host.querySelector("[data-terminal-wait]")).toBeNull();
    const sheet = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(sheet.querySelector("[data-terminal-finished]")?.textContent).toBe(t("main-terminal-wait.finished"));
    expect(sheet.querySelector("[data-stub-terminal]")).toBeNull();
    await act(async () => { vi.advanceTimersByTime(FINISHED_MS + 50); });
    await act(async () => { vi.advanceTimersByTime(1000); });
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();
  });

  it("shows a command with no prompt yet as running and preserves access to every waiting terminal", async () => {
    act(() => root.render(<Waits />));
    await flush();
    emit([wire({ waiting: false, session_title: "", todo_title: "" }), ...[2, 3, 4, 5].map((n) => wire({ id: `run-${n}`, session_id: `s${n}` }))]);
    const rows = host.querySelectorAll<HTMLElement>("[data-terminal-wait]");
    expect(rows).toHaveLength(5);
    expect(rows[0]!.dataset.waiting).toBeUndefined();
    expect(rows[0]!.textContent).toContain(t("main-terminal-wait.running", { agent: t("main-terminal-wait.agent_fallback"), machine: "Example laptop" }));
  });
});
