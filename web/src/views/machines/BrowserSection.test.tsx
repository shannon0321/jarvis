// @vitest-environment jsdom
// "Browser (ego lite)" on a Mac's page (G107): the switch PUTs /browser and says so when that fails, the install / cancel /
// open buttons POST their action, the hub is asked again every 2 s while the setup is under way, and the sign-ins
// (BrowserLogins) only follow once the first-run setup is done.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const toasts = vi.hoisted(() => [] as { text: string; tone?: string }[]);
vi.mock("../../ui/atoms", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../ui/atoms")>()),
  toast: (text: string, tone?: string) => void toasts.push({ text, tone }),
}));
// the sign-ins are their own component (and their own requests); only whether they are there is this test's
vi.mock("./BrowserLogins", () => ({ BrowserLogins: () => <div data-testid="browser-logins" /> }));

import type { MachineBrowser } from "../../lib/browser";
import { BrowserSection } from "./BrowserSection";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Pending = {
  method: string;
  path: string;
  body?: unknown;
  answer: (value: MachineBrowser | { error: string }, status?: number) => void;
};
let pending: Pending[];
function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  return new Promise((resolve) => {
    pending.push({
      method: init?.method ?? "GET",
      path: String(input).split("?")[0]!,
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
      answer: (value, status = 200) => resolve(Response.json(value, { status })),
    });
  });
}

const notInstalled: MachineBrowser = { enabled: true, installed: false, can_install: true };
const ready: MachineBrowser = { enabled: true, installed: true, set_up: true, ready: true, version: "1.0" };
// the first-run setup was opened on the Mac: the page asks again every 2 s
const settingUp: MachineBrowser = { enabled: true, installed: true, set_up: false, job: { kind: "open", state: "running" } };

let host: HTMLDivElement;
let root: Root;
let visibility: DocumentVisibilityState = "visible";
const sw = () => host.querySelector<HTMLButtonElement>('button[role="switch"]');
const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === label);
const logins = () => host.querySelector('[data-testid="browser-logins"]');
const render = (mid: string, b: MachineBrowser) => act(() => root.render(<BrowserSection mid={mid} browser={b} online />));
const answer = (p: Pending, v: MachineBrowser) => act(async () => p.answer(v));
const tick = (ms: number) => act(() => void vi.advanceTimersByTime(ms));
const path = "/api/v1/machines/mac/browser";

beforeEach(() => {
  pending = [];
  toasts.length = 0;
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  visibility = "visible";
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visibility });
  vi.stubGlobal("fetch", vi.fn(hub));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  Reflect.deleteProperty(document, "visibilityState");
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("BrowserSection reads", () => {
  it("drops an answer for the machine that was shown before", async () => {
    render("a", ready);
    const a = pending.find((p) => p.path === "/api/v1/machines/a/browser")!;
    expect(a).toBeDefined();

    render("b", ready);
    // a's answer arrives after b's page opened: b keeps its own state
    await answer(a, notInstalled);
    expect(button("安装 ego lite")).toBeUndefined();
    expect(logins()).not.toBeNull();

    const b = pending.find((p) => p.path === "/api/v1/machines/b/browser")!;
    await answer(b, ready);
    expect(host.textContent).toContain("ego lite 1.0");
    expect(logins()).not.toBeNull();
    expect(button("安装 ego lite")).toBeUndefined();
  });

  it("drops a switch answer for the machine that was shown before", async () => {
    render("a", { enabled: false });
    act(() => sw()!.click());
    const put = pending.find((p) => p.method === "PUT")!;
    expect(put.path).toBe("/api/v1/machines/a/browser");

    render("b", ready);
    await answer(put, notInstalled);
    expect(button("安装 ego lite")).toBeUndefined();
    expect(logins()).not.toBeNull();
  });

  it("keeps the newer of two overlapping answers", async () => {
    render("mac", settingUp);
    tick(2000);
    const gets = pending.filter((p) => p.method === "GET");
    expect(gets).toHaveLength(2);

    // the newer answer comes first, the older one after it
    await answer(gets[1]!, ready);
    await answer(gets[0]!, notInstalled);
    expect(button("安装 ego lite")).toBeUndefined();
    expect(logins()).not.toBeNull();
  });

  it("does not ask while the tab is hidden, and asks once it is shown again", async () => {
    visibility = "hidden";
    render("mac", settingUp);
    const opened = pending.length;

    tick(2000);
    expect(pending).toHaveLength(opened);

    visibility = "visible";
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(pending).toHaveLength(opened + 1);
    expect(pending.at(-1)!.path).toBe("/api/v1/machines/mac/browser");
  });
});

describe("BrowserSection actions", () => {
  it("keeps the switch off after a rejected PUT and offers installation on retry", async () => {
    render("mac", { enabled: false });
    expect(sw()?.getAttribute("aria-checked")).toBe("false");
    act(() => sw()!.click());
    expect(pending[0]).toMatchObject({ method: "PUT", path, body: { enabled: true } });
    await act(async () => pending[0].answer({ error: "boom" }, 500));
    expect(toasts).toEqual([{ tone: "error", text: expect.stringContaining("打开失败") }]);
    expect(sw()?.getAttribute("aria-checked")).toBe("false");
    act(() => sw()!.click());
    expect(pending[1]).toMatchObject({ method: "PUT", path, body: { enabled: true } });
    await answer(pending[1], notInstalled);
    expect(pending[2]).toMatchObject({ method: "GET", path });
    await answer(pending[2], notInstalled);
    expect(sw()?.getAttribute("aria-checked")).toBe("true");
    expect(button("安装 ego lite")).toBeDefined();
  });

  it("installs, then cancels the running install", async () => {
    render("mac", notInstalled);
    await answer(pending[0], notInstalled);
    act(() => button("安装 ego lite")!.click());
    expect(pending[1]).toMatchObject({ method: "POST", path: path + "/install" });
    await answer(pending[1], { ...notInstalled, job: { kind: "install", state: "running" } });
    expect(host.textContent).toContain("正在安装");
    act(() => button("取消")!.click());
    expect(pending[2]).toMatchObject({ method: "POST", path: path + "/cancel" });
    await answer(pending[2], notInstalled);
    expect(button("安装 ego lite")).toBeDefined();
  });

  it("polls every two seconds from opening setup until sign-ins become available", async () => {
    const installed = { enabled: true, installed: true, set_up: false };
    render("mac", installed);
    await answer(pending[0], installed);
    expect(host.querySelectorAll("[data-step]")).toHaveLength(4);
    expect(logins()).toBeNull();
    tick(4000);
    expect(pending).toHaveLength(1);
    act(() => button("打开 ego lite")!.click());
    expect(pending[1]).toMatchObject({ method: "POST", path: path + "/open" });
    await answer(pending[1], settingUp);
    tick(1999);
    expect(pending).toHaveLength(2);
    tick(1);
    expect(pending[2]).toMatchObject({ method: "GET", path });
    await answer(pending[2], settingUp);
    expect(logins()).toBeNull();
    tick(2000);
    expect(pending[3]).toMatchObject({ method: "GET", path });
    await answer(pending[3], ready);
    expect(logins()).not.toBeNull();
    tick(6000);
    expect(pending).toHaveLength(4);
  });
});

describe("BrowserSection first enable and download", () => {
  const dialog = () => document.body.querySelector('[role="dialog"]');
  const dialogButton = (label: string) => [...document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.trim() === label)!;
  const firstTime: MachineBrowser = { enabled: false, plugin_off: true };

  it("asks before turning browser use on for the hub, and sends nothing until allowed", async () => {
    render("mac", firstTime);
    expect(pending).toHaveLength(0); // off: nothing is asked of the Mac
    act(() => sw()!.click());
    expect(dialog()?.textContent).toContain("允许助手用这台的浏览器？");
    expect(pending).toHaveLength(0);
    act(() => dialogButton("取消").click());
    expect(dialog()).toBeNull();
    expect(pending).toHaveLength(0);
    expect(sw()?.getAttribute("aria-checked")).toBe("false");

    act(() => sw()!.click());
    act(() => dialogButton("允许").click());
    expect(dialog()).toBeNull();
    expect(pending[0]).toMatchObject({ method: "PUT", path, body: { enabled: true } });
    await answer(pending[0], notInstalled);
    expect(sw()?.getAttribute("aria-checked")).toBe("true");
  });

  it("turns on at once when browser use is on already", () => {
    render("mac", { enabled: false });
    act(() => sw()!.click());
    expect(dialog()).toBeNull();
    expect(pending[0]).toMatchObject({ method: "PUT", path, body: { enabled: true } });
  });

  it("drops the question when another Mac is shown", () => {
    render("a", firstTime);
    act(() => sw()!.click());
    expect(dialog()).not.toBeNull();
    render("b", firstTime);
    expect(dialog()).toBeNull();
    expect(pending).toHaveLength(0);
  });

  it("links to the download and checks again, with no install button, when the Mac cannot download it", async () => {
    const byHand: MachineBrowser = { enabled: true, installed: false };
    render("mac", byHand);
    await answer(pending[0]!, byHand);
    const link = host.querySelector<HTMLAnchorElement>('a[href="https://lite.ego.app"]')!;
    expect(link.textContent).toBe("下载 ego lite");
    expect(link.target).toBe("_blank");
    expect(host.querySelectorAll("[data-step]")).toHaveLength(2);
    const todoBadge = host.querySelector<HTMLElement>("[data-step] > span:first-child")!;
    expect(todoBadge.className).toContain("bg-field");
    expect(todoBadge.className).toContain("text-ink-2");
    expect(todoBadge.className).not.toContain("bg-accent-tint");
    expect(todoBadge.className).not.toContain("text-accent-ink");
    expect(button("安装 ego lite")).toBeUndefined();
    act(() => button("再检查一次")!.click());
    expect(pending[1]).toMatchObject({ method: "GET", path });
  });

  it("keeps completed steps green while todo steps stay neutral", async () => {
    const mixed: MachineBrowser = { enabled: true, installed: true, set_up: true, ready: true, analytics: "on" };
    render("mac", mixed);
    await answer(pending[0]!, mixed);
    const doneBadge = host.querySelector<HTMLElement>('[data-step="setup"] > span:first-child')!;
    const todoBadge = host.querySelector<HTMLElement>('[data-step="analytics"] > span:first-child')!;
    expect(doneBadge.className).toContain("bg-green-tint");
    expect(doneBadge.className).toContain("text-green");
    expect(todoBadge.className).toContain("bg-field");
    expect(todoBadge.className).toContain("text-ink-2");
    expect(todoBadge.className).not.toContain("text-accent-ink");
  });
});
