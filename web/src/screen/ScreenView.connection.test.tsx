// @vitest-environment jsdom
// The live screen's connection stats (#6558): a toggle in the bar of any live Mac (as the iOS app's ⋯ › Connection
// Stats), off by default and kept per Mac, showing a panel with what was measured on this connection and the round
// trip to the hub on its own line, only once a probe answered. The page hands noVNC the WebSocket it opened, so the
// bytes can be counted. A page an app embeds has no bar, so no toggle.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";

type FakeRFB = EventTarget & { canvas: HTMLCanvasElement; channel: unknown };
const rfbs = vi.hoisted(() => [] as FakeRFB[]);
const probes = vi.hoisted(() => ({
  frames: null as null | (() => void),
  hookable: true,
  bytes: null as null | ((n: number) => void),
  hub: null as null | ((ms: number) => void),
  stopped: [] as string[],
}));
vi.mock("@novnc/novnc", () => ({
  default: class extends EventTarget {
    viewOnly = true;
    canvas = document.createElement("canvas");
    channel: unknown;
    constructor(target: HTMLElement, channel: unknown) {
      super();
      this.channel = channel;
      target.append(this.canvas);
      rfbs.push(this as unknown as FakeRFB);
    }
    sendCredentials() {}
    disconnect() {
      this.canvas.remove();
    }
  },
}));
vi.mock("./probes", () => ({
  countFrames: (_r: object, on: () => void) => {
    if (!probes.hookable) return null;
    probes.frames = on;
    return () => probes.stopped.push("frames");
  },
  countBytes: (_s: WebSocket, on: (n: number) => void) => {
    probes.bytes = on;
    return () => probes.stopped.push("bytes");
  },
  probeHub: (on: (ms: number) => void) => {
    probes.hub = on;
    return () => probes.stopped.push("hub");
  },
}));
vi.mock("../views/theme", () => ({}));
vi.mock("./aes", () => ({ ensureSubtleAES: () => {} }));
vi.mock("../lib/api", async (actual) => ({
  ...(await actual<typeof import("../lib/api")>()),
  api: async (path: string) =>
    path === "/machines" ? { machines: [{ id: "macbook", name: "MacBook", online: true }] } : { enabled: true, screen_sharing: true, displays: [] },
}));
import { ScreenView } from "./ScreenView";
import { statsShown } from "./video";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

class FakeSocket extends EventTarget {
  closed = false;
  constructor(public url: string) {
    super();
  }
  close() {
    this.closed = true;
  }
}

let host: HTMLDivElement;
let root: Root;
const open = () =>
  act(async () => root.render(<ScreenView target={{ mid: "macbook", token: "tok" }} />));
const fire = (type: string, detail?: unknown) => act(async () => void rfbs.at(-1)!.dispatchEvent(new CustomEvent(type, { detail })));
const toggle = () => host.querySelector<HTMLButtonElement>('[data-testid="screen-stats-toggle"]');
const panel = () => host.querySelector<HTMLElement>('[data-testid="screen-stats"]');
async function connect() {
  await fire("connect", {});
  await act(async () => { await vi.dynamicImportSettled(); });
}
const second = () => act(async () => void vi.advanceTimersByTime(1000));

beforeEach(() => {
  rfbs.length = 0;
  Object.assign(probes, { frames: null, hookable: true, bytes: null, hub: null, stopped: [] });
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("connection stats on the live screen", () => {
  it("connects over the page socket and remembers the live stats toggle per Mac", async () => {
    await open();
    const channel = rfbs.at(-1)!.channel as FakeSocket;
    expect(channel).toBeInstanceOf(FakeSocket);
    expect(channel.url).toMatch(/\/api\/v1\/machines\/macbook\/ports\/5900\/connect\?token=tok$/);
    expect(toggle()).toBeNull(); // not live yet
    await connect();
    expect(toggle()!.getAttribute("aria-pressed")).toBe("false");
    expect(toggle()!.getAttribute("aria-label")).toBe(t("screen-video.stats"));
    expect(panel()).toBeNull();
    await act(async () => toggle()!.click());
    expect(toggle()!.getAttribute("aria-pressed")).toBe("true");
    expect(panel()?.textContent).toContain(t("screen-video.stats_vnc"));
    expect(panel()?.textContent).toContain(t("screen-video.stats_via_hub"));
    expect(statsShown("macbook")).toBe(true);
    // the next page for this Mac opens with it on
    act(() => root.unmount());
    root = createRoot(host);
    await open();
    await connect();
    expect(toggle()?.getAttribute("aria-pressed")).toBe("true");
    expect(panel()).not.toBeNull();
  });

  it("measures only while visible and reports hub latency when a probe answers", async () => {
    await open();
    await connect();
    await act(async () => toggle()!.click());
    const lines = () => [...panel()!.querySelectorAll("p")].map((p) => p.textContent);
    expect(lines()).toEqual([]); // nothing measured yet: mode and path only
    act(() => {
      probes.bytes!(250_000);
      for (let i = 0; i < 24; i++) probes.frames!();
    });
    await second();
    expect(lines()).toEqual([`${t("screen-video.stats_mbps", { mbps: "2.0" })}·${t("screen-video.stats_fps", { fps: 24 })}`]);
    expect(host.querySelector('[data-testid="screen-stats-hub"]')).toBeNull();
    act(() => probes.hub!(23.4));
    await second();
    expect(host.querySelector('[data-testid="screen-stats-hub"]')?.textContent).toBe(t("screen-video.stats_hub_round_trip", { ms: 23 }));
    // the round trip never joins the first line, where the picture's own latency would go
    expect(panel()!.firstElementChild!.textContent).not.toContain("23");

    expect(probes.stopped).toEqual([]);
    act(() => host.querySelector<HTMLButtonElement>('[data-testid="screen-stats-close"]')!.click());
    expect(panel()).toBeNull();
    expect(probes.stopped.sort()).toEqual(["bytes", "frames", "hub"]);
    expect(statsShown("macbook")).toBe(false);
    expect(toggle()!.getAttribute("aria-pressed")).toBe("false");
  });

  it("leaves the frame rate out when this noVNC could not be hooked", async () => {
    probes.hookable = false;
    await open();
    await connect();
    await act(async () => toggle()!.click());
    act(() => probes.bytes!(125_000));
    await second();
    expect(panel()!.querySelector("p")?.textContent).toBe(t("screen-video.stats_mbps", { mbps: "1.0" }));
  });
});

describe("ScreenView sign-in", () => {
  it("names its fields and announces a refused sign-in", async () => {
    await open();
    expect(rfbs).toHaveLength(1);
    await fire("credentialsrequired");

    const account = host.querySelector<HTMLInputElement>('input[autocomplete="username"]')!;
    const password = host.querySelector<HTMLInputElement>('input[type="password"]')!;
    expect(account.getAttribute("aria-label")).toBe(t("screen-screenview.account"));
    expect(password.getAttribute("aria-label")).toBe(t("screen-screenview.password"));
    expect(host.querySelector('[role="alert"]')).toBeNull();

    act(() => host.querySelector("form")!.requestSubmit());
    await fire("securityfailure", { reason: "nope" });
    const alert = host.querySelector('[role="alert"]');
    expect(alert?.textContent).toBe(t("screen-screenview.sign_in_failed", { reason: "nope" }));
  });
});
