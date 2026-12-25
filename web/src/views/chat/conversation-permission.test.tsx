// @vitest-environment jsdom
// What a conversation may do without asking, the last value under its box (#5324, #5584): the mode as its symbol alone (the owner,
// 2026-12-25), and the menu of modes it opens, each with its symbol, its description on hover, the current one checked; Full access asks
// again (#1379). A mode not known yet is named by no value (#5756). `/permissions` in the message box opens the same menu.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// jsdom has no matchMedia (the menu reads the phone-width query)
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({
    matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});
const api = vi.hoisted(() => vi.fn(async () => ({})));
vi.mock("../../lib/api", async (importOriginal) => ({ ...(await importOriginal<typeof import("../../lib/api")>()), api }));
vi.mock("../../lib/store", async (importOriginal) => ({ ...(await importOriginal<typeof import("../../lib/store")>()), upsertSession: vi.fn() }));

import { PermissionPill, usePlanMode, type PlanMode } from "./conversation-permission";
import { requestPermissionPicker } from "../../lib/permissions-command";
import { PERMISSION_MODES, switchableModes } from "../../lib/session-actions";
import type { Session } from "../../lib/types";
import { modeIconIn, modeIn, permissionIn } from "../../test-support/bar-values";
import { t } from "../../i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// a Persona conversation
const session = { machine_id: "server", session_id: "s1", assistant: true, agent: "claude", permission_mode: "acceptEdits", effort: "high" } as unknown as Session;
const startWidth = window.innerWidth;
let host: HTMLDivElement;
let root: Root;

function setInnerWidth(w: number) {
  Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: w });
}

beforeEach(() => {
  setInnerWidth(1280);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  show(session, true);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  setInnerWidth(startWidth);
  api.mockClear();
  vi.unstubAllGlobals();
});

/** Another conversation, or this one again as the hub has it now. */
function show(s: Session, main?: boolean, away?: boolean) {
  act(() => root.render(<PermissionPill key={s.session_id} session={s} main={main} away={away} />));
}
const open = () => act(() => permissionIn(host).click());
const now = () => modeIn(host);
const rows = () => [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitemradio"]')];
const panel = () => document.querySelector<HTMLElement>('[role="menu"]')!;
const label = (id: string) => PERMISSION_MODES.find((m) => m.id === id)!.title;

describe("its value", () => {
  it("is the symbol its row in the menu has, without a word or an arrow, and named on hover and for a screen reader", () => {
    expect(PERMISSION_MODES.map((m) => m.title)).toEqual([
      t("lib-session-actions.mode_default"), t("lib-session-actions.mode_accept_edits"), t("lib-session-actions.mode_plan"), t("lib-session-actions.mode_auto"), t("lib-session-actions.mode_bypass_permissions"),
    ]);
    for (const m of PERMISSION_MODES) {
      show({ ...session, permission_mode: m.id }, true);
      expect([now(), permissionIn(host).textContent, permissionIn(host).querySelectorAll("svg").length]).toEqual([m.title, "", 1]);
      expect(permissionIn(host).getAttribute("aria-label")).toBe(t("chat-sessiondialogs.header_mode", { mode: m.title }));
      // on hover what it does; Full access says its warning, which has its name in it, and is red
      const full = m.id === "bypassPermissions";
      expect(permissionIn(host).title).toBe(full ? t("lib-session-actions.bypass_warning") : `${m.title}\n${m.detail}`);
      expect(permissionIn(host).className.includes("text-red")).toBe(full);
      open();
      const [row] = rows().filter((r) => r.getAttribute("aria-checked") === "true");
      expect([row.textContent!.startsWith(m.title), row.querySelector("svg")!.dataset.icon]).toEqual([true, modeIconIn(host)]);
      open();
    }
    // a mode this page has no name for is named by its ID
    show({ ...session, permission_mode: "dontAsk" }, true);
    expect(now()).toBe("dontAsk");
  });

  // where it is decided elsewhere there is nothing to choose, and what the Agent may do is said all the same
  it("is only there to be read where the mode cannot be switched from here", () => {
    const codexApp = { machine_id: "mac", session_id: "c1", agent: "codex", agent_name: "Codex App", agent_surface: "desktop",
      source_kind: "codex_history", status: "working", permission_mode: "bypassPermissions", capabilities: { read: true, send: true } } as unknown as Session;
    const stopped = { machine_id: "mac", session_id: "o1", agent: "claude", status: "offline", permission_mode: "plan" } as unknown as Session;
    const reachable = { ...stopped, session_id: "o2", status: "idle", pane_id: "w1:p1" } as unknown as Session;
    for (const [s, away, words] of [[codexApp, false, label("bypassPermissions")], [stopped, false, label("plan")], [reachable, true, label("plan")]] as const) {
      show(s, false, away);
      expect(now()).toBe(words);
      expect(permissionIn(host).tagName).toBe("SPAN");
      expect(permissionIn(host).className.includes("text-red")).toBe(s === codexApp);
      expect(requestPermissionPicker(`mac/${s.session_id}`)).toBe(false);
    }
    // the same one, its computer back
    show(reachable);
    expect(permissionIn(host).tagName).toBe("BUTTON");
    // and nothing is guessed of one that does not say
    show({ ...codexApp, permission_mode: undefined } as Session);
    expect(now()).toBeUndefined();
  });
});

describe("its menu (#5584, #5324)", () => {
  it("lists every mode, each with its symbol, its name and its description as the row's tooltip", () => {
    open();
    const modes = switchableModes(true, "claude");
    expect(rows()).toHaveLength(modes.length);
    rows().forEach((row, i) => {
      // a Persona conversation takes Full access with its next message, which its row says under its name (#6476)
      if (modes[i].id === "bypassPermissions") {
        expect(row.textContent).toBe(modes[i].title + t("chat-sessiondialogs.bypass_next_message"));
        return;
      }
      expect(row.textContent).toBe(modes[i].title);
      expect(row.title).toBe(modes[i].detail);
      expect(row.getAttribute("aria-describedby")).toBeNull();
      expect(row.querySelectorAll("svg").length).toBeGreaterThanOrEqual(2); // the symbol and the check's place
    });
  });

  it("marks the current mode for the eye and for screen readers, and the check never shrinks away", () => {
    open();
    const current = rows().filter((r) => r.getAttribute("aria-checked") === "true");
    expect(current).toHaveLength(1);
    expect(current[0].textContent).toBe(label("acceptEdits"));
    for (const row of rows()) {
      const check = [...row.querySelectorAll("svg")].at(-1)!;
      expect(check.getAttribute("class")).toContain("shrink-0");
      expect(check.getAttribute("class")).toContain(row === current[0] ? "text-ink" : "invisible");
    }
  });

  // jsdom has no layout, so this checks only the placement.
  it("is placed at its 300px on a wide window and inside a 320px one", () => {
    open();
    expect(panel().style.width).toBe("300px");
    act(() => root.unmount());
    setInnerWidth(320);
    root = createRoot(host);
    show(session, true);
    open();
    const left = parseFloat(panel().style.left);
    const width = parseFloat(panel().style.width);
    expect(width).toBeLessThanOrEqual(304);
    expect(left).toBeGreaterThanOrEqual(8);
    expect(left + width).toBeLessThanOrEqual(312);
  });

  it("is chosen from the keyboard", async () => {
    open();
    const key = (k: string) => act(() => void window.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true })));
    key("ArrowDown");
    await act(async () => void window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })));
    expect(api).toHaveBeenCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "default" } });
    expect(document.querySelector('[role="menu"]')).toBeNull();
  });
});

describe("a mode not known yet (#5756, as iOS #5596)", () => {
  // Claude Code before its first prompt: no mode reported, and it can already be changed
  const fresh = { machine_id: "mac", session_id: "a2", agent: "claude", effort: "high" } as unknown as Session;

  it("is named by no value", () => {
    // absent, empty, or null as a hub may send it
    for (const permission_mode of [undefined, "", null as unknown as string]) {
      show({ ...fresh, permission_mode });
      expect(now()).toBe(t("chat-sessiondialogs.permission_mode"));
      expect(permissionIn(host).dataset.mode).toBeUndefined();
    }
  });

  it("checks no row, and any mode can still be picked", async () => {
    show(fresh);
    open();
    expect(rows().map((r) => r.textContent)).toEqual(expect.arrayContaining([expect.stringContaining(label("default")), expect.stringContaining(label("acceptEdits"))]));
    expect(rows().filter((r) => r.getAttribute("aria-checked") === "true")).toHaveLength(0);
    const edits = rows().find((r) => r.textContent?.includes(label("acceptEdits")))!;
    await act(async () => edits.click());
    expect(api).toHaveBeenCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "acceptEdits" } });
  });
});

describe("Full access on a running agent (#1379)", () => {
  const agent = (over: Partial<Session>) => ({ machine_id: "mac", session_id: "a1", agent: "claude", permission_mode: "acceptEdits", effort: "high", ...over }) as unknown as Session;
  const shown = (s: Session) => {
    show(s);
    open();
  };
  const bypassRow = () => [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role^="menuitem"]')].find((r) => r.textContent?.includes(label("bypassPermissions")));

  it("is shown disabled with its reason where the agent wasn't started so it can reach it", () => {
    shown(agent({}));
    expect(rows()).toHaveLength(4);
    const row = bypassRow()!;
    expect(row.disabled).toBe(true);
    expect(row.textContent).toContain(t("lib-session-actions.mode_bypass_permissions_detail"));
  });

  it("is offered in red when the node says it can reach it, and asks again before switching", async () => {
    shown(agent({ bypass_available: true }));
    expect(rows()).toHaveLength(5);
    const row = bypassRow()!;
    expect(row.className).toContain("text-red");
    await act(async () => row.click());
    expect(api).not.toHaveBeenCalled();
    expect(panel().textContent).toContain(t("chat-sessiondialogs.bypass_confirm"));
    expect(panel().textContent).toContain(t("lib-session-actions.bypass_warning"));
    await act(async () => bypassRow()!.click());
    expect(api).toHaveBeenCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "bypassPermissions" } });
  });

  it("is the checked row, in red, while the agent runs in it, so it can be switched away and back", () => {
    shown(agent({ permission_mode: "bypassPermissions" }));
    expect(rows()).toHaveLength(5);
    expect(bypassRow()!.getAttribute("aria-checked")).toBe("true");
    expect(bypassRow()!.className).toContain("text-red");
  });
});

// `/permissions` in the composer (#6476): the same menu, without the press. Full access for a terminal Claude Code started
// without a bypass flag restarts the session once its turn is over, which its row says, asking first.
describe("/permissions (#6476)", () => {
  const agent = (over: Partial<Session>) =>
    ({ machine_id: "mac", session_id: "c1", agent: "claude", status: "idle", state: "idle", pane_id: "w1:p1", permission_mode: "default", ...over }) as unknown as Session;
  // Full access's row turns into its question once clicked ("Switch to Full access"), which still names it
  const row = (id: string) => [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role^="menuitem"]')].find((r) => (id === "bypassPermissions" ? r.textContent?.includes(label(id)) : r.textContent?.startsWith(label(id))));

  it("opens the menu with all five modes, Plan mode and Auto included, the current one checked", () => {
    show(agent({ permission_mode: "acceptEdits" }));
    let opened = false;
    act(() => void (opened = requestPermissionPicker("mac/c1")));
    expect(opened).toBe(true);
    expect(rows()).toHaveLength(5);
    for (const id of ["default", "acceptEdits", "plan", "auto", "bypassPermissions"]) expect(row(id)).toBeTruthy();
    expect(rows().filter((r) => r.getAttribute("aria-checked") === "true").map((r) => r.textContent)).toEqual([label("acceptEdits")]);
  });

  it("switches at once to Plan mode and Auto", async () => {
    show(agent({}));
    act(() => void requestPermissionPicker("mac/c1"));
    await act(async () => row("plan")!.click());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/sessions/mac/c1/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "plan" } });
    act(() => void requestPermissionPicker("mac/c1"));
    await act(async () => row("auto")!.click());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "auto" } });
  });

  it("offers Full access to an agent started without a bypass flag, saying the session restarts, and asks first", async () => {
    show(agent({}));
    act(() => void requestPermissionPicker("mac/c1"));
    const bypass = row("bypassPermissions")!;
    expect(bypass.disabled).toBe(false);
    expect(bypass.textContent).toContain(t("chat-sessiondialogs.bypass_restart_detail"));
    await act(async () => bypass.click());
    expect(api).not.toHaveBeenCalled();
    expect(panel().textContent).toContain(t("chat-sessiondialogs.bypass_confirm"));
    expect(panel().textContent).toContain(t("chat-sessiondialogs.bypass_restart_detail"));
    await act(async () => row("bypassPermissions")!.click());
    expect(api).toHaveBeenCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "bypassPermissions" } });
  });

  it("says the restart waits once picked, on hover of the mode it still runs in and on the mode's own row", () => {
    show(agent({ permission_mode: "acceptEdits", bypass_pending: true }));
    expect(permissionIn(host).title).toBe(`${label("acceptEdits")}\n${t("chat-sessiondialogs.bypass_pending")}`);
    expect(permissionIn(host).dataset.pending).toBe("bypassPermissions");
    act(() => void requestPermissionPicker("mac/c1"));
    expect(row("bypassPermissions")!.textContent).toContain(t("chat-sessiondialogs.bypass_pending"));
  });

  it("has no menu to open once the row is gone: the composer sends the words", () => {
    show(agent({}));
    act(() => root.unmount());
    expect(requestPermissionPicker("mac/c1")).toBe(false);
    root = createRoot(host);
  });
});

describe("Plan mode, the + panel's check row (#5324)", () => {
  let plan: PlanMode | undefined;
  function Probe({ s, assistant }: { s: Session | undefined; assistant?: boolean }) {
    plan = usePlanMode(s, assistant);
    return null;
  }
  const agent = (over: Partial<Session>) => ({ machine_id: "mac", session_id: "p1", agent: "claude", permission_mode: "auto", ...over }) as unknown as Session;
  const probe = (s: Session | undefined, assistant?: boolean) => act(() => root.render(<Probe s={s} assistant={assistant} />));

  it("is offered only where the session has modes, checked while it plans", () => {
    probe(undefined);
    expect(plan).toBeUndefined();
    probe(agent({}));
    expect(plan?.on).toBe(false);
    probe(agent({ permission_mode: "plan" }));
    expect(plan?.on).toBe(true);
  });

  it("goes into Plan mode, and back to the mode this page saw before it", async () => {
    probe(agent({ permission_mode: "auto" }));
    await act(async () => plan!.toggle());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "plan" } });
    probe(agent({ permission_mode: "plan" }));
    await act(async () => plan!.toggle());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "auto" } });
  });

  it("goes back to Default permissions when it never saw another mode, and never into Full access", async () => {
    probe(agent({ session_id: "p2", permission_mode: "plan" }));
    await act(async () => plan!.toggle());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "default" } });
    probe(agent({ session_id: "p3", permission_mode: "bypassPermissions", bypass_available: true }));
    probe(agent({ session_id: "p3", permission_mode: "plan", bypass_available: true }));
    await act(async () => plan!.toggle());
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), { method: "POST", timeout: 95_000, json: { permission_mode: "default" } });
  });

  it("asks first when it leaves a Full access the agent can't come back to", async () => {
    const ask = vi.fn(() => false);
    vi.stubGlobal("confirm", ask);
    probe(agent({ session_id: "p4", permission_mode: "bypassPermissions" }));
    await act(async () => plan!.toggle());
    expect(ask).toHaveBeenCalledOnce();
    expect(String((ask.mock.calls[0] as unknown[])[0])).toContain(t("chat-sessiondialogs.leave_bypass_detail"));
    expect(api).not.toHaveBeenCalled();
  });
});

// #6476: a pick that restarts the session is drawn as waiting for it, never as the mode it does not run in yet
describe("the pick drawn before the hub answers (#6476)", () => {
  it("draws Full access by a restart as waiting, and another mode as dropping the wait", async () => {
    const { upsertSession } = await import("../../lib/store");
    const { applyModes } = await import("./SessionDialogs");
    const up = vi.mocked(upsertSession);
    up.mockClear();
    const s = { machine_id: "mac", session_id: "r1", agent: "claude", status: "idle", state: "idle", pane_id: "w1:p1", permission_mode: "default" } as unknown as Session;
    await applyModes(() => s, { permission_mode: "bypassPermissions" });
    expect(up).toHaveBeenLastCalledWith(expect.objectContaining({ permission_mode: "default", bypass_pending: true }));
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/modes"), expect.objectContaining({ json: { permission_mode: "bypassPermissions" } }));
    await applyModes(() => ({ ...s, bypass_pending: true }), { permission_mode: "auto" });
    expect(up).toHaveBeenLastCalledWith(expect.objectContaining({ permission_mode: "auto", bypass_pending: undefined }));
    // where shift+tab reaches it, it is drawn at once
    await applyModes(() => ({ ...s, bypass_available: true }), { permission_mode: "bypassPermissions" });
    expect(up).toHaveBeenLastCalledWith(expect.objectContaining({ permission_mode: "bypassPermissions" }));
  });
});

// #8261: a session of an agent that is not Claude Code lists the modes it takes (a runtime's Grok): the row names its own
// approval "Launcher default" (no mode reported is it), the menu offers that and Full access alone, and a pick goes to
// the session as any mode does.
describe("a session that lists its modes (#8261)", () => {
  const grok = (permission_mode?: string) => ({ machine_id: "mac", session_id: "g1", agent: "grok", agent_label: "Grok", source_kind: "runtime", status: "idle",
    permission_mode, capabilities: { read: true, send: true, modes: false, permission_modes: ["default", "bypassPermissions"] } }) as unknown as Session;

  it("names its own approval, offers it and Full access alone, and switches", async () => {
    show(grok());
    expect([now(), modeIconIn(host)]).toEqual([t("lib-session-actions.mode_launcher_default"), "shield"]);
    open();
    expect(rows()[0].querySelector("svg")!.dataset.icon).toBe("shield");
    expect(rows().map((r) => r.textContent)).toEqual([
      expect.stringContaining(t("lib-session-actions.mode_launcher_default")), expect.stringContaining(t("lib-session-actions.mode_bypass_permissions")),
    ]);
    // into Full access asks first, as Claude Code's does: the row turns into its question, a second choice runs it
    act(() => rows()[1].click());
    act(() => rows()[1].click());
    await act(async () => {});
    expect(api).toHaveBeenLastCalledWith(expect.stringContaining("/sessions/mac/g1/modes"), expect.objectContaining({ json: { permission_mode: "bypassPermissions" } }));
  });

  it("says when it runs in Full access", () => {
    show(grok("bypassPermissions"));
    expect(now()).toBe(t("lib-session-actions.mode_bypass_permissions"));
  });
});
