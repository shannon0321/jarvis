// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { NO_SCREEN_SHARING } from "../../lib/computer";
import { resetLinkSwitchAttempts } from "../../lib/link-switch";
import type { Machine, Session } from "../../lib/types";
import { MachineDetail } from "./MachineDetail";
import { isolateBlock } from "../../test-support/shared-suite";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});
const fake = vi.hoisted(() => ({ machines: [] as Machine[], sessions: [] as Session[], features: [] as string[] }));
const { MachineDetail: MachineDetailLaunchers } = await import("./MachineDetail");
vi.mock("../../lib/store", async (importOriginal) => {
  const real = await importOriginal<typeof import("../../lib/store")>();
  return { ...real, useStore: <T,>(select: (s: ReturnType<typeof real.getState>) => T) => select({ ...real.getState(), loaded: true, machines: fake.machines, features: fake.features }) };
});
vi.mock("../../lib/sessions", async (importOriginal) => {
  const real = await importOriginal<typeof import("../../lib/sessions")>();
  return { ...real, useFullAgentSessions: () => ({ sessions: fake.sessions, loaded: true, error: "" }) };
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("basics", () => {
  isolateBlock();

  let host: HTMLDivElement;

  let root: Root;

  const box = () => host.querySelector("[data-offline-box]");

  const button = (label: string) => [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);

  const notFound = () => Response.json({ error: "not found" }, { status: 404 });

  async function open(machine: Machine) {
    fake.machines = [machine];
    await act(async () => root.render(<MachineDetail mid={machine.id} />));
  }

  beforeEach(() => {
    resetLinkSwitchAttempts();
    vi.stubGlobal("fetch", async () => notFound());
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  describe("MachineDetail boot time", () => {
    it.each([
      ["2026-07-01T04:30:00Z", "2026-12-01T12:00:00Z", "2026年7月1日", "00:30"],
      ["2026-12-01T04:30:00Z", "2027-07-01T12:00:00Z", "2026年11月30日", "23:30"],
    ])("shows the local time and date at boot (%s), not the offset when viewed", async (boot, now, date, time) => {
      vi.stubEnv("TZ", "America/New_York");
      vi.spyOn(Date, "now").mockReturnValue(Date.parse(now));
      await open({ id: "box", name: "Box", online: false, system: { boot_time: Date.parse(boot) / 1000 } } as Machine);
      const row = [...host.querySelectorAll("dt")].find((dt) => dt.textContent === "开机于")?.parentElement;
      expect(row?.textContent).toContain(date);
      expect(row?.textContent).toContain(time);
    });
  });

  describe("MachineDetail connectivity", () => {
    it("leads with the plain reason and puts the raw error last", async () => {
      const raw = "ssh: connect to host box port 22: Operation timed out";
      await open({ id: "box", name: "盒子", online: false, error: raw } as Machine);
      const lines = [...box()!.querySelectorAll("p")];
      expect(lines[0]!.getAttribute("data-failure")).toBe("timeout");
      expect(lines[0]!.textContent).not.toContain("ssh:");
      expect(lines.at(-1)!.hasAttribute("data-raw-error")).toBe(true);
      expect(lines.at(-1)!.textContent).toBe(raw);
    });

    it("shows the raw offline error first when no cause or switch explains it", async () => {
      await open({ id: "box", name: "盒子", kind: "ssh", online: false, error: "something odd", link_switch: { available: false, reason: "offline" } } as Machine);
      expect(box()!.querySelector("p")?.textContent).toBe("something odd");
      expect(box()!.querySelector("[data-raw-error]")).toBeNull();
      expect(host.querySelector("[data-link-switch]")).toBeNull();
    });

    it("hides the expected disconnect while a switch runs, and shows its steps", async () => {
      await open({ id: "box", name: "盒子", kind: "link", online: false, error: "Persona Link 没有连上来", error_code: "link_offline", link_switch: { available: false, reason: "in_progress", phase: "connecting" } } as Machine);
      expect(box()).toBeNull();
      expect(button("重新连接")).toBeUndefined();
      expect(host.querySelector("[data-step=connecting]")?.getAttribute("data-state")).toBe("current");
    });

    it("shows nothing about switching for an older hub", async () => {
      await open({ id: "box", name: "盒子", kind: "ssh", online: true } as Machine);
      expect(host.querySelector("[data-link-switch]")).toBeNull();
    });

    it("posts once through the app's request to the machine's link-switch route", async () => {
      const fetchMock = vi.fn(async (url: string, init?: RequestInit) =>
        init?.method === "POST" && url.endsWith("/link-switch")
          ? Response.json({ link_switch: { available: false, reason: "in_progress", phase: "checking", at: "2026-11-19T08:00:00Z" } }, { status: 202 })
          : notFound(),
      );
      vi.stubGlobal("fetch", fetchMock);
      await open({ id: "box", name: "盒子", kind: "ssh", online: true, home: "/home/alice", link_switch: { available: true } } as Machine);
      await act(async () => button("切换到 Persona Link…")!.click());
      await act(async () => button("切换")!.click());
      const posts = fetchMock.mock.calls.filter(([, init]) => init?.method === "POST");
      expect(posts).toHaveLength(1);
      const [url, init] = posts[0]!;
      expect(url).toMatch(/\/api\/v1\/machines\/box\/link-switch$/);
      expect(new Headers(init?.headers).get("Authorization")).toMatch(/^Bearer\b/);
      expect(host.querySelector("[data-step=checking]")?.getAttribute("data-state")).toBe("current");
    });
  });

  const screenLinks = () => [...host.querySelectorAll<HTMLAnchorElement>('a[href="/screen/mac"]')];

  const section = () => host.querySelector('[data-testid="computer-section"]')!;

  const ALLOW_HERE = t("machines-computersection.allow_from_here");

  // What the node reports while Cua Driver's daemon is not running (computer.status: permissions unknown, the hub's note).
  const NOTE = "Cua Driver 没在运行，助手要用时会自动打开它";

   // i18n-ignore: the hub's note, shown as it comes
  const daemonDown = { enabled: true, installed: true, daemon: false, ready: false, accessibility: "unknown", screen_recording: "unknown", note: NOTE };

  const mac = (computer: Machine["computer"], extra: Partial<Machine> = {}) => ({ id: "mac", name: "Mac", online: true, os: "darwin", computer, ...extra }) as Machine;

  describe("MachineDetail live screen", () => {
    it("follows screen sharing in the top bar and hint while the driver is stopped", async () => {
      await open(mac({ ...daemonDown, screen_sharing: true }));
      expect(section().textContent).toContain(NOTE);
      const links = screenLinks();
      expect(links).toHaveLength(1);
      expect(links[0]!.closest("header")).not.toBeNull();
      expect(links[0]!.textContent).toBe("查看屏幕");
      expect(links[0]!.target).toBe("_blank");
      expect(section().textContent).not.toContain(NO_SCREEN_SHARING);
      await open(mac({ ...daemonDown, screen_sharing: false }));
      expect(screenLinks()).toHaveLength(0);
      expect(section().textContent).toContain(NO_SCREEN_SHARING);
    });

    it("keeps the one entry when Cua Driver is ready: the section has no screen link or button", async () => {
      await open(mac({ enabled: true, installed: true, daemon: true, ready: true, accessibility: "granted", screen_recording: "granted", screen_sharing: true }));
      expect(screenLinks()).toHaveLength(1);
      expect(section().querySelector('a[href*="/screen/"]')).toBeNull();
      expect(section().textContent).not.toMatch(/VNC|查看屏幕/);
    });

    it("points to the top bar to click Allow while macOS's permission dialogs are up", async () => {
      const granted = { enabled: true, installed: true, daemon: true, ready: false, accessibility: "missing", screen_recording: "granted", job: { kind: "grant", state: "done" } };
      await open(mac({ ...granted, screen_sharing: true }));
      expect(screenLinks()).toHaveLength(1);
      expect(section().textContent).toContain(ALLOW_HERE);
      await open(mac({ ...granted, screen_sharing: false }));
      expect(section().textContent).not.toContain(ALLOW_HERE);
      expect(section().textContent).toContain(NO_SCREEN_SHARING);
    });

    it("reads Screen Sharing from the machine list for both the link and the hint", async () => {
      // the section's own read is older than the list's answer: the link and the hint still agree
      const fetchMock = vi.fn(async (url: string) =>
        url.endsWith("/machines/mac/computer") ? Response.json({ ...daemonDown, screen_sharing: false }) : notFound());
      vi.stubGlobal("fetch", fetchMock);
      await open(mac({ ...daemonDown, screen_sharing: true }));
      expect(fetchMock.mock.calls.some(([url]) => url.endsWith("/machines/mac/computer"))).toBe(true);
      expect(screenLinks()).toHaveLength(1);
      expect(section().textContent).not.toContain(NO_SCREEN_SHARING);
    });

    it("offers the screen through ego while Computer control is off", async () => {
      await open(mac({ ...daemonDown, enabled: false, screen_sharing: true }, { browser: { enabled: true, installed: true, set_up: true, ready: true, screen_sharing: true } }));
      expect(screenLinks()).toHaveLength(1);
    });

    it("offers nothing while the Mac is offline", async () => {
      await open(mac({ ...daemonDown, screen_sharing: true }, { online: false }));
      expect(screenLinks()).toHaveLength(0);
      await open(mac({ ...daemonDown, screen_sharing: false }, { online: false }));
      expect(section().textContent).not.toContain(NO_SCREEN_SHARING);
    });
  });
});

// Machine detail's Launchers (#5029): a Persona-managed provider by its display name with its startup ID beside it in small
// mono; an rc alias without one by its ID in mono, as before.
describe("launchers", () => {
  isolateBlock();

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });

  const LAUNCHERS = [
    { name: "relay-example-com", display_name: "我的中转 站", model: "glm-5" },
    { name: "cc_glm", agent: "claude" },
  ];

  beforeEach(() => {
    fake.machines = [{ id: "mac", name: "Mac", online: true, os: "darwin" } as Machine];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => Promise.resolve(
      String(input).endsWith("/machines/mac/launchers") ? json({ launchers: LAUNCHERS }) : json({ error: "not found" }, 404),
    )));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("MachineDetail launchers", () => {
    it("names a provider by its display name with its ID beside it, an rc alias by its ID", async () => {
      act(() => root.render(<MachineDetailLaunchers mid="mac" />));
      await flush();
      const row = (key: string) => [...host.querySelectorAll<HTMLElement>(".divide-y > div")].find((r) => r.textContent?.includes(key))!;
      const [title, id, model] = [...row("我的中转 站").querySelectorAll("span")].filter((s) => s.textContent);
      expect([title.textContent, title.className.includes("font-mono")]).toEqual(["我的中转 站", false]);
      expect([id.textContent, id.className.includes("font-mono"), id.className.includes("text-ink-3")]).toEqual(["relay-example-com", true, true]);
      expect(model.textContent).toBe("glm-5");
      const alias = [...row("cc_glm").querySelectorAll("span")].filter((s) => s.textContent);
      expect(alias.map((s) => [s.textContent, s.className.includes("font-mono")])).toEqual([["cc_glm", true]]);
    });
  });
});

// The Agents of a computer fold by space: the first rows, those that ask first and never folded, and one line for the
// rest; and a link can open the page at Computer control or at Browser.
describe("a computer with many Agents", () => {
  isolateBlock();

  let host: HTMLDivElement;

  let root: Root;

  const computer = { enabled: true, installed: true, daemon: true, ready: true };
  const browser = { enabled: true, installed: true, set_up: true, ready: true };

  const agents = (states: Session["state"][], space = "w1") => states.map((state, i): Session => ({
    machine_id: "mac", session_id: `${space}-${i}`, title: `${state} ${i}`, cwd: "/code", state, status: state === "needs_you" ? "blocked" : state!, space_id: space, space_name: space, slot_index: i,
  }));

  const open = async (extra: Partial<Machine> = {}) => {
    fake.machines = [{ id: "mac", name: "Mac", online: true, os: "darwin", ...extra } as Machine];
    await act(async () => root.render(<MachineDetail mid="mac" />));
  };

  const rows = () => [...host.querySelectorAll('a[href^="/s/mac/"]')].map((a) => a.textContent?.match(/[a-z_]+ \d+/)?.[0]);
  const more = () => [...host.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")];

  beforeEach(() => {
    vi.stubGlobal("fetch", async () => Response.json({ error: "not found" }, { status: 404 }));
    history.replaceState(null, "", "/machines/mac");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    fake.sessions = [];
    fake.features = [];
    vi.unstubAllGlobals();
  });

  it("shows six, those that ask and then those at work first, and the rest behind one line", async () => {
    fake.sessions = agents(Array.from({ length: 30 }, (_, i) => (i % 10 === 9 ? "needs_you" : i % 5 === 4 ? "working" : "idle")));
    await open();
    expect(rows()).toEqual(["needs_you 9", "needs_you 19", "needs_you 29", "working 4", "working 14", "working 24"]);
    expect(host.textContent).toContain("30");
    expect(more().map((b) => [b.textContent, b.getAttribute("aria-expanded")])).toEqual([["还有 24 个 Agent", "false"]]);
    await act(async () => more()[0]!.click());
    expect(rows()).toHaveLength(30);
    expect(more().map((b) => [b.textContent, b.getAttribute("aria-expanded")])).toEqual([["收起", "true"]]);
    await act(async () => more()[0]!.click());
    expect(rows()).toHaveLength(6);
  });

  it("never folds one that asks, however many", async () => {
    fake.sessions = agents([...Array.from({ length: 9 }, () => "needs_you" as const), ...Array.from({ length: 5 }, () => "idle" as const)]);
    await open();
    expect(rows()).toHaveLength(9);
    expect(rows().every((r) => r?.startsWith("needs_you"))).toBe(true);
    expect(more()[0]!.textContent).toBe("还有 5 个 Agent");
  });

  it("shows a single one left over, and folds each space by itself", async () => {
    fake.sessions = [...agents(Array.from({ length: 7 }, () => "idle" as const), "w1"), ...agents(Array.from({ length: 8 }, () => "idle" as const), "w2")];
    await open();
    expect(rows()).toHaveLength(13);
    expect(more().map((b) => b.textContent)).toEqual(["还有 2 个 Agent"]);
  });

  it("opens at the section the address names", async () => {
    const seen: string[] = [];
    const had = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) { seen.push(this.id); };
    try {
      await open({ computer, browser });
      expect(seen).toEqual([]);
      expect(host.querySelector("#computer [data-testid=computer-section]")).not.toBeNull();
      expect(host.querySelector("#browser [data-testid=browser-section]")).not.toBeNull();
      act(() => root.unmount());
      root = createRoot(host);
      history.replaceState(null, "", "/machines/mac#browser");
      await open({ computer, browser });
      expect(seen).toEqual(["browser"]);
    } finally {
      Element.prototype.scrollIntoView = had;
    }
  });

  it("mounts #android AndroidSection only on personal computers when wiring_source_machines_v1 is announced", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) =>
      String(input).includes("/assistant/wiring/android")
        ? Response.json({ source_id: "s_YW5kcm9pZA", machines: [], statuses: {} })
        : Response.json({ error: "not found" }, { status: 404 }),
    );
    vi.stubGlobal("fetch", fetchMock);

    // Without feature flag: absent
    fake.features = [];
    await open();
    expect(host.querySelector("#android")).toBeNull();

    // With feature flag on personal computer: mounted and reachable via #android
    await import("./AndroidSection");
    act(() => root.unmount());
    root = createRoot(host);
    fake.features = ["wiring_source_machines_v1", "wiring_android_status_v1"];
    await open();
    for (let i = 0; i < 4; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
    expect(host.querySelector('#android [data-testid="android-section"]')).not.toBeNull();

    // On work computer: hidden even with feature flag
    act(() => root.unmount());
    root = createRoot(host);
    await open({ trust: "work" });
    expect(host.querySelector("#android")).toBeNull();
  });
});
