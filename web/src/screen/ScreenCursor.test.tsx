// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { cursorPlacement, ScreenCursor } from "./ScreenCursor";
import type { ScreenRFB } from "./rfb-cursor";
import type { Shape } from "./rfb-cursor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("maps a framebuffer hotspot through a cropped, scaled canvas", () => {
  const canvas = document.createElement("canvas");
  canvas.width = 1600;
  canvas.height = 800;
  const host = document.createElement("div");
  canvas.getBoundingClientRect = () => new DOMRect(-360, 40, 800, 400);
  host.getBoundingClientRect = () => new DOMRect(40, 40, 400, 400);
  expect(cursorPlacement({ x: 1000, y: 100 }, canvas, host)).toEqual({ x: 100, y: 50, sx: 0.5, sy: 0.5 });
  expect(cursorPlacement({ x: 1600, y: 100 }, canvas, host)).toBeNull();
});

it("leaves partial cursor records and the visible marker intact when a text frame arrives", () => {
  const host = document.createElement("div"), canvas = document.createElement("canvas");
  const root = createRoot(host);
  canvas.width = 100;
  canvas.height = 50;
  canvas.getBoundingClientRect = () => new DOMRect(0, 0, 100, 50);
  const socket = {
    onmessage: (_event: MessageEvent<unknown>) => {},
    close: vi.fn(),
  };
  vi.stubGlobal("WebSocket", class { constructor() { return socket; } });
  try {
    const rfb = Object.assign(new EventTarget(), { remotePoint: null, remoteShape: null });
    act(() => root.render(<ScreenCursor rfb={rfb as ScreenRFB} canvas={canvas} control={false} video display={undefined} source="wss://example.com/cursor" />));
    const record = new ArrayBuffer(16);
    const view = new DataView(record);
    [20, 10, 100, 50].forEach((field, i) => view.setUint32(i * 4, field));
    const send = (data: unknown) => socket.onmessage(new MessageEvent("message", { data }));
    const remote = host.querySelector<HTMLElement>('[data-testid="screen-remote-cursor"]')!;
    send(record.slice(0, 8));
    send("unexpected frame");
    expect(remote.hidden).toBe(true);
    send(record.slice(8));
    expect(remote.hidden).toBe(false);
    expect(remote.style.transform).toBe("translate(20px, 10px)");
    send("unexpected frame");
    expect(remote.style.transform).toBe("translate(20px, 10px)");
  } finally {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  }
});

it("updates the remote marker in view mode and only marks sent presses in control mode", () => {
  vi.useFakeTimers();
  const host = document.createElement("div");
  const root = createRoot(host);
  const canvas = document.createElement("canvas");
  canvas.width = 1000;
  canvas.height = 500;
  canvas.getBoundingClientRect = () => new DOMRect(20, 10, 500, 250);
  const rfb = Object.assign(new EventTarget(), { remotePoint: { x: 400, y: 160 }, remoteShape: null as Shape | null });
  const render = (control: boolean, video = false) => act(() => root.render(<ScreenCursor rfb={rfb as ScreenRFB} canvas={canvas} control={control} video={video} display={undefined} />));
  const input = (x: number, y: number, mask: number) => rfb.dispatchEvent(new CustomEvent("screenpointerinput", { detail: { x, y, mask } }));
  try {
    render(false);
    const remote = host.querySelector<HTMLDivElement>('[data-testid="screen-remote-cursor"]')!;
    const hit = host.querySelector<HTMLSpanElement>('[data-testid="screen-pointer-feedback"]')!;
    expect(remote.hidden).toBe(false);
    expect(remote.dataset.shape).toBe("arrow");
    expect(remote.querySelector("svg path")?.getAttribute("d")).toMatch(/^M0 0/);
    expect(remote.style.transform).toBe("translate(220px, 90px)");
    rfb.remotePoint = { x: 200, y: 100 };
    rfb.dispatchEvent(new Event("screencursor"));
    expect(remote.style.transform).toBe("translate(120px, 60px)");
    input(100, 100, 1);
    expect(hit.hidden).toBe(true);
    render(true, true);
    input(100, 100, 8);
    expect(hit.hidden).toBe(true);
    input(100, 100, 1);
    expect(hit.hidden).toBe(false);
    expect(remote.hidden).toBe(true);
    expect(hit.style.transform).toBe("translate(70px, 60px)");
    input(200, 300, 1);
    expect(hit.style.transform).toBe("translate(120px, 160px)");
    input(200, 300, 0);
    vi.runOnlyPendingTimers();
    expect(hit.hidden).toBe(true);
    expect(remote.hidden).toBe(false);
    render(false);
    expect(remote.hidden).toBe(false);
  } finally {
    act(() => root.unmount());
    vi.useRealTimers();
  }
});

it("keeps a visible RichCursor and its server hotspot when video paints the screen", () => {
  const host = document.createElement("div"), canvas = document.createElement("canvas");
  const root = createRoot(host);
  canvas.width = 1000;
  canvas.height = 500;
  canvas.getBoundingClientRect = () => new DOMRect(0, 0, 500, 250);
  const putImageData = vi.fn();
  vi.stubGlobal("ImageData", class { constructor() {} });
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({ putImageData } as unknown as CanvasRenderingContext2D);
  try {
    const rfb = Object.assign(new EventTarget(), {
      remotePoint: { x: 400, y: 160 },
      remoteShape: { rgba: new Uint8Array(8 * 10 * 4).fill(255), hotX: 2, hotY: 4, width: 8, height: 10 },
    });
    act(() => root.render(<ScreenCursor rfb={rfb as unknown as ScreenRFB} canvas={canvas} control={false} video display={undefined} />));
    const remote = host.querySelector<HTMLDivElement>('[data-testid="screen-remote-cursor"]')!;
    expect(remote.hidden).toBe(false);
    expect(remote.dataset.shape).toBe("rich");
    expect(remote.querySelector("canvas")?.style.transform).toBe("translate(-1px, -2px)");
    expect(putImageData).toHaveBeenCalledOnce();
  } finally {
    act(() => root.unmount());
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});
