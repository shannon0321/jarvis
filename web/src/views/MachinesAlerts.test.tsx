// @vitest-environment jsdom
// The Machines page's alerts (#8037): a chip per alert on each card, worst first and the worst computers first; a chip
// opens the alert sheet on its alert without opening the computer; the hand-off sends one request to Persona's main
// chat; the Capabilities view lists every computer and is remembered.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Machine, MachineMetrics, Session } from "../lib/types";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

const fake = vi.hoisted(() => ({
  machines: [] as Machine[], sessions: [] as Session[], features: [] as string[],
  receiveHealth: undefined as ((event: Record<string, unknown>) => void) | undefined,
}));
vi.mock("../lib/store", async (load) => {
  const real = await load<typeof import("../lib/store")>();
  const state = () => ({ ...real.getState(), loaded: true, machines: fake.machines, features: fake.features, version: "v1-202611141020", assistant: { machine_id: "hub", main: "main-chat", conversations: [] } });
  return {
    ...real, getState: state, refresh: () => Promise.resolve(), useStore: <T,>(select: (s: ReturnType<typeof real.getState>) => T) => select(state()),
    onHubEvent: (type: string, listener: (event: Record<string, unknown>) => void) => {
      if (type !== "launcher_health") return real.onHubEvent(type, listener);
      fake.receiveHealth = listener;
      return () => { fake.receiveHealth = undefined; };
    },
  };
});
vi.mock("../lib/sessions", async (load) => {
  const real = await load<typeof import("../lib/sessions")>();
  return { ...real, useFullAgentSessions: () => ({ sessions: fake.sessions, loaded: true, error: "" }) };
});
const sent = vi.hoisted(() => [] as { mid: string; sid: string; text: string }[]);
vi.mock("../lib/outbox", async (load) => {
  const real = await load<typeof import("../lib/outbox")>();
  return { ...real, sendToSession: (mid: string, sid: string, out: { text: string }) => { sent.push({ mid, sid, text: out.text }); return Promise.resolve(true); } };
});

const { Machines } = await import("./Machines");
const { resetTools } = await import("../lib/machine-diagnosis");
const { resetCapabilityCache } = await import("./machines/MachineCapabilities");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const GB = 1024 ** 3;
const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
const metric = (mid: string, mem: number, disk = 0.3): MachineMetrics => ({ machine_id: mid, online: true, points: [], system: { cores: 8, memory: 32 * GB }, latest: { t: 1, cpu: 20, load: 2, mem_used: mem * 32 * GB, mem_total: 32 * GB, disk_used: disk * 1000, disk_total: 1000 } });
let metricsList: MachineMetrics[] = [];
let health: unknown[] = [];
let androidStatusPayload: unknown = { source_id: "s_YW5kcm9pZA", machines: [], statuses: {} };
const requests: string[] = [];

function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), "http://x");
  requests.push(`${init?.method ?? "GET"} ${url.pathname}${url.search}`);
  if (url.pathname === "/api/v1/metrics") return Promise.resolve(json({ machines: metricsList }));
  if (url.pathname === "/api/v1/launchers/health") return Promise.resolve(json({ records: health }));
  if (url.pathname === "/api/v1/assistant/wiring/android") return Promise.resolve(json(androidStatusPayload));
  const m = /^\/api\/v1\/machines\/([^/]+)\/(diagnosis|launchers)$/.exec(url.pathname);
  if (m?.[2] === "diagnosis") return Promise.resolve(json({ machine_id: m[1], at: 1, tools: [{ id: "git", version: "2.47" }], processes: { mem_total: 32 * GB, count: 10, groups: [] } }));
  if (m?.[2] === "launchers") return Promise.resolve(json({ launchers: [{ name: "claude" }, { name: "codex", agent: "codex" }] }));
  return Promise.resolve(json({ error: "not found", code: "not_found" }, 404));
}

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 8; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};
const $ = (sel: string) => document.body.querySelector(sel);
const $$ = (sel: string) => [...document.body.querySelectorAll(sel)];
const click = async (el: Element | null) => {
  expect(el).not.toBeNull();
  await act(async () => { (el as HTMLElement).dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 })); });
  await flush();
};
const card = (name: string) => [...host.querySelectorAll("section")].find((s) => s.querySelector("h2")?.textContent === name) ?? null;

beforeEach(() => {
  localStorage.clear();
  resetTools();
  resetCapabilityCache();
  sent.length = 0;
  requests.length = 0;
  health = [];
  fake.features = [];
  androidStatusPayload = { source_id: "s_YW5kcm9pZA", machines: [], statuses: {} };
  fake.machines = [
    { id: "ok", name: "Office Mini", online: true, os: "darwin", system: { cores: 8, memory: 32 * GB } },
    { id: "box", name: "Build Box", online: true, os: "linux", system: { cores: 8, memory: 32 * GB } },
    { id: "laptop", name: "Travel Laptop", online: true, os: "darwin", system: { cores: 8, memory: 32 * GB } },
    { id: "nas", name: "Garage NAS", online: false, error: "ssh: connect to host nas port 22: Operation timed out" },
  ];
  metricsList = [metric("ok", 0.3), metric("box", 0.4, 0.85), metric("laptop", 0.95)];
  fake.sessions = [
    { machine_id: "laptop", session_id: "w1", title: "Build the widget", cwd: "/code", status: "working", state: "working", todo: { id: "t1", title: "Ship 1.3" } },
    { machine_id: "laptop", session_id: "i1", title: "Draft the email", cwd: "/code", status: "idle", state: "idle" },
  ];
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  vi.stubGlobal("fetch", vi.fn(hub));
  history.replaceState(null, "", "/machines");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("alert chips on the Machines page", () => {
  it("updates launcher chips only from well-formed health pushes", async () => {
    await act(async () => root.render(<Machines />));
    const chip = () => card("Office Mini")?.querySelector("[data-alert=launcher]");
    const record = { machine: "ok", launcher: "codex", state: "failing", error: "Unavailable" };
    act(() => fake.receiveHealth!({ record: { ...record, error: [] } }));
    expect(chip()).toBeNull();
    act(() => fake.receiveHealth!({ record }));
    expect(chip()).not.toBeNull();
    act(() => fake.receiveHealth!({ record: { ...record, state: {} } }));
    expect(chip()).not.toBeNull();
    act(() => fake.receiveHealth!({ record: { ...record, state: "ok" } }));
    expect(chip()).toBeNull();
  });

  it("puts a chip per alert on each card, and the worst computers first", async () => {
    health = [{ machine: "ok", launcher: "codex", state: "failing", kind: "usage_limit" }, { machine: "ok", launcher: "claude", state: "ok" }];
    act(() => root.render(<Machines />));
    await flush();
    expect([...host.querySelectorAll("section h2")].map((h) => h.textContent).filter((n) => n !== "今日 Token")).toEqual(["Garage NAS", "Travel Laptop", "Office Mini", "Build Box"]); // two warnings keep the hub's order
    const chips = (name: string) => [...(card(name)?.querySelectorAll("[data-alert]") ?? [])].map((b) => `${b.getAttribute("data-alert")}:${b.getAttribute("data-severity")}`);
    expect(chips("Travel Laptop")).toEqual(["memory:critical"]);
    expect(chips("Build Box")).toEqual(["disk:warning"]);
    expect(chips("Office Mini")).toEqual(["launcher:warning"]);
    expect(chips("Garage NAS")).toEqual(["offline:critical"]);
    const memory = card("Travel Laptop")!.querySelector("[data-alert=memory]")!;
    expect(memory.tagName).toBe("BUTTON");
    expect(memory.getAttribute("aria-label")).toBe("严重：内存紧张 · 95%");
    expect(card("Garage NAS")!.querySelector("[data-alert]")?.textContent).toBe("离线 · 排查");
    // the offline card keeps its one red notice
    expect(card("Garage NAS")!.querySelectorAll('[data-notice-tone="danger"]')).toHaveLength(1);
  });

  it("opens the sheet on the chip's alert and stays on the page", async () => {
    act(() => root.render(<Machines />));
    await flush();
    await click(card("Build Box")!.querySelector("[data-alert=disk]"));
    expect(location.pathname).toBe("/machines");
    expect($("[data-testid=alert-sheet]")?.getAttribute("data-kind")).toBe("disk");
    expect($("[data-testid=alert-sheet]")?.getAttribute("data-machine")).toBe("box");
    expect($("[data-testid=alert-sheet-title]")?.textContent).toBe("Build Box 的问题");
    // a click inside the sheet doesn't open the computer either
    await click($("[data-part=what]"));
    expect(location.pathname).toBe("/machines");
  });

  it("opens the version sheet from the mismatch strip's Details", async () => {
    fake.machines = [{ id: "studio", name: "Studio Mac", online: true, kind: "ssh", node_mismatch: true, can_deploy: true, node_version: "v1-202611110815" }];
    metricsList = [];
    act(() => root.render(<Machines />));
    await flush();
    expect(card("Studio Mac")!.querySelector("[data-alert]")).toBeNull(); // the strip says it, not a chip as well
    await click(card("Studio Mac")!.querySelector("[data-testid=deploy-details]"));
    expect($("[data-testid=alert-sheet]")?.getAttribute("data-kind")).toBe("mismatch");
    expect(location.pathname).toBe("/machines");
  });

  it("hands work to another computer through one message to Persona's main chat", async () => {
    act(() => root.render(<Machines />));
    await flush();
    await click(card("Travel Laptop")!.querySelector("[data-alert=memory]"));
    await click($("[data-testid=handoff]"));
    const target = (id: string) => $(`[data-testid=handoff-targets] [data-target=${id}]`);
    expect(target("nas")?.getAttribute("data-eligible")).toBe("false");
    expect(target("nas")?.textContent).toContain("离线");
    // Office Mini: same system, more free memory than Build Box, no alert
    expect(($("[data-testid=handoff-targets] [data-target]") as HTMLElement).getAttribute("data-target")).toBe("ok");
    expect((target("ok")?.querySelector("input") as HTMLInputElement).checked).toBe(true);
    // the to-do's Agent is picked, the loose idle one is not
    expect(($("[data-session=w1] input") as HTMLInputElement).checked).toBe(true);
    expect(($("[data-session=i1] input") as HTMLInputElement).checked).toBe(false);
    await click($("[data-testid=handoff-next]"));
    expect($("[data-testid=handoff-confirm-list]")?.textContent).toContain("Build the widget");
    expect(sent).toHaveLength(0);
    await click($("[data-testid=handoff-confirm]"));
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ mid: "hub", sid: "main-chat" });
    expect(sent[0].text).toContain("Travel Laptop（电脑 ID：laptop）");
    expect(sent[0].text).toContain("Office Mini（电脑 ID：ok）");
    expect(sent[0].text).toContain("会话 ID：w1");
    expect(sent[0].text).toContain("待办 ID：t1");
    expect(sent[0].text).not.toContain("i1");
  });
});

describe("a Mac the assistant cannot drive", () => {
  const computer = { enabled: true, installed: true, daemon: true, accessibility: "missing", screen_recording: "granted", desktop: "locked", screen_sharing: true, ready: false };
  const browser = { enabled: true, installed: true, set_up: true, ready: true, screen_sharing: true };
  // its driver only idle: the node says not ready, and a call starts it
  const idle = { ...computer, daemon: false, accessibility: "unknown", screen_recording: "unknown", desktop: "active" };
  beforeEach(() => {
    fake.machines = [
      { id: "studio", name: "Studio Mac", online: true, os: "darwin", computer, browser },
      { id: "mini", name: "Spare Mini", online: true, os: "darwin", computer: idle },
      { id: "quiet", name: "Quiet Mac", online: true, os: "darwin", computer: { ...computer, screen_sharing: false }, browser: { ...browser, screen_sharing: false } },
    ];
    metricsList = [];
  });
  const screen = (name: string) => card(name)!.querySelector<HTMLAnchorElement>('a[href^="/screen/"]');

  it("says so on its card, with the live screen one press away that leaves the card alone", async () => {
    act(() => root.render(<Machines />));
    await flush();
    const chip = card("Studio Mac")!.querySelector("[data-alert=peripheral]")!;
    expect(chip.getAttribute("data-severity")).toBe("warning");
    expect(chip.getAttribute("aria-label")).toBe("注意：桌面已锁屏");
    expect(card("Spare Mini")!.querySelector("[data-alert]")).toBeNull();
    const link = screen("Studio Mac")!;
    expect([link.getAttribute("href"), link.target, link.rel, link.textContent]).toEqual(["/screen/studio", "_blank", "noopener noreferrer", "查看屏幕"]);
    expect(link.classList.contains("touch-hit")).toBe(true);
    expect(screen("Spare Mini")).not.toBeNull();
    expect(screen("Quiet Mac")).toBeNull(); // Screen Sharing off: nothing to show
    link.addEventListener("click", (e) => e.preventDefault()); // jsdom has no new tab
    await click(link);
    expect(location.pathname).toBe("/machines");
  });

  it("opens the sheet on what stops it, with the live screen and the computer's page at that section", async () => {
    act(() => root.render(<Machines />));
    await flush();
    await click(card("Studio Mac")!.querySelector("[data-alert=peripheral]"));
    expect($("[data-testid=alert-sheet]")?.getAttribute("data-kind")).toBe("peripheral");
    expect($$("[data-part]").map((p) => p.getAttribute("data-part"))).toEqual(["what", "why", "do"]);
    expect($$("[data-blocked]").map((p) => p.getAttribute("data-blocked"))).toEqual(["computer"]);
    const blocked = $("[data-blocked=computer]")!.textContent;
    expect(blocked).toContain("锁屏了");
    expect(blocked).toContain("辅助功能");
    expect($("[data-testid=view-screen]")?.getAttribute("href")).toBe("/screen/studio");
    await click($("[data-testid=computer-settings]"));
    expect([location.pathname, location.hash]).toEqual(["/machines/studio", "#computer"]);
  });

  it("offers the computer's page without a screen to show, at the browser's section for a browser", async () => {
    fake.machines = [{ id: "quiet", name: "Quiet Mac", online: true, os: "darwin", browser: { enabled: true, installed: true, set_up: false, ready: false } }];
    act(() => root.render(<Machines />));
    await flush();
    await click(card("Quiet Mac")!.querySelector("[data-alert=peripheral]"));
    expect($("[data-blocked=browser]")?.textContent).toContain("首次设置");
    expect($("[data-testid=view-screen]")).toBeNull();
    await click($("[data-testid=computer-settings]"));
    expect([location.pathname, location.hash]).toEqual(["/machines/quiet", "#browser"]);
  });

  it("lazily surfaces an enabled unready Android phone alert chip and jumps to /machines/<id>#android", async () => {
    fake.features = ["wiring_android_status_v1"];
    fake.machines = [
      { id: "studio", name: "Studio Mac", online: true, os: "darwin" },
      { id: "mini", name: "Spare Mini", online: true, os: "darwin" },
    ];
    androidStatusPayload = {
      source_id: "s_YW5kcm9pZA",
      machines: ["studio"],
      statuses: {
        studio: { enabled: true, ready: false, state: "locked", model: "Pixel 9", connection: "usb", locked: true, authorized: true },
      },
    };
    act(() => root.render(<Machines />));
    await act(() => vi.dynamicImportSettled());

    expect(requests.filter((r) => r === "GET /api/v1/assistant/wiring/android")).toHaveLength(1);
    const chip = card("Studio Mac")!.querySelector("[data-alert=peripheral]")!;
    expect(chip).not.toBeNull();
    expect(chip.getAttribute("aria-label")).toBe("注意：手机已锁屏");
    expect(card("Spare Mini")!.querySelector("[data-alert=peripheral]")).toBeNull();

    await click(chip);
    expect($("[data-blocked=android]")?.textContent).toContain("Pixel 9");
    await click($("[data-testid=computer-settings]"));
    expect([location.pathname, location.hash]).toEqual(["/machines/studio", "#android"]);
  });
});

describe("the Capabilities view", () => {
  it("lists every computer with what it can run, reads tools and launchers lazily, and is remembered", async () => {
    fake.machines = fake.machines.map((m) => m.id === "laptop" ? { ...m, engines: [{ id: "herdr", name: "herdr", available: true, version: "0.9.5" }] }
      : m.id === "box" ? { ...m, engines: [{ id: "herdr", name: "herdr", available: false }] } : m);
    act(() => root.render(<Machines />));
    await flush();
    await click([...host.querySelectorAll("[role=radio]")].find((b) => b.textContent === "能力") ?? null);
    await flush();
    const rows = $$("[data-testid=capabilities] [data-row]");
    expect(rows.map((r) => r.getAttribute("data-row"))).toEqual(["ok", "box", "laptop", "nas"]);
    const laptop = $("[data-row=laptop]")?.textContent ?? "";
    expect(laptop).toContain("8 核");
    expect(laptop).toContain("Claude Code");
    expect(laptop).toContain("Codex");
    expect(laptop).toContain("Git 2.47");
    expect(laptop).toContain("herdr 0.9.5");
    expect($("[data-row=laptop] [data-herdr=missing]")).toBeNull();
    // herdr is built in: a computer whose node cannot use it says so, with the alert chips' warning mark
    const missing = $("[data-row=box] [data-herdr=missing]");
    expect(missing?.textContent).toContain("缺少 herdr");
    expect(missing?.textContent).toContain("请在这台电脑上安装它");
    expect(missing?.querySelector("svg")?.getAttribute("class")).toContain("text-orange");
    expect($("[data-row=nas]")?.textContent).toContain("连上后才能看到");
    expect($("[data-row=nas] [data-herdr=missing]")).toBeNull();
    // only the online computers are asked, once each
    expect(requests.filter((r) => r.includes("/diagnosis?sections=tools")).sort()).toEqual(["GET /api/v1/machines/box/diagnosis?sections=tools", "GET /api/v1/machines/laptop/diagnosis?sections=tools", "GET /api/v1/machines/ok/diagnosis?sections=tools"]);
    expect(localStorage.getItem("persona.machines.view")).toBe("capabilities");
    expect(host.querySelector("[data-testid=machine-alerts]")).toBeNull(); // no cards in this view
  });
});
