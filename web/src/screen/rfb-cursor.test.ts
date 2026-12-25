// @vitest-environment jsdom
import RFB from "@novnc/novnc";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { APPLE_POINTER_POSITION, POINTER_POSITION, ScreenRFB } from "./rfb-cursor";

const ctx = { drawImage() {}, fillRect() {}, putImageData() {}, getImageData: () => ({ data: new Uint8ClampedArray(4) }) };
const channel = () => ({ send() {}, close() {}, binaryType: "", onerror: null, onmessage: null, onopen: null, protocol: "", readyState: WebSocket.CONNECTING }) as unknown as WebSocket;

beforeEach(() => {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(ctx as unknown as CanvasRenderingContext2D);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("isSecureContext", true);
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("negotiates both hotspot formats alongside RichCursor and publishes exact sent input", () => {
  const rfb = new ScreenRFB(document.createElement("div"), channel());
  const raw = rfb as unknown as {
    _sock: { flush(): void; sQpush32(value: number): void };
    _fbDepth: number;
    _FBU: { encoding: number; x: number; y: number };
    _sendEncodings(): void;
    _handleRect(): boolean;
  };
  vi.spyOn(raw._sock, "flush").mockImplementation(() => {});
  const numbers = vi.spyOn(raw._sock, "sQpush32");
  raw._fbDepth = 24;
  raw._sendEncodings();
  expect(numbers.mock.calls.flat()).toEqual(expect.arrayContaining([-239, POINTER_POSITION, APPLE_POINTER_POSITION]));
  const changed = vi.fn();
  const sent = vi.fn();
  rfb.addEventListener("screencursor", changed);
  rfb.addEventListener("screenpointerinput", sent);
  for (const encoding of [APPLE_POINTER_POSITION, POINTER_POSITION]) {
    Object.assign(raw._FBU, { encoding, x: 320, y: 180 });
    expect(raw._handleRect()).toBe(true);
    expect(rfb.remotePoint).toEqual({ x: 320, y: 180 });
  }
  expect(changed).toHaveBeenCalledTimes(2);
  RFB.messages.pointerEvent(raw._sock, 400, 250, 1);
  expect(sent.mock.calls[0]?.[0].detail).toEqual({ x: 400, y: 250, mask: 1 });
  rfb.disconnect();
});

it("owns the desktop cursor without ever attaching noVNC's body canvas", () => {
  const target = document.createElement("div");
  const rfb = new ScreenRFB(target, channel());
  const canvas = target.querySelector("canvas")!;
  const render = rfb as unknown as {
    _updateCursor(rgba: Uint8Array, x: number, y: number, w: number, h: number): void;
    _cursor: { move(x: number, y: number): void };
  };
  vi.stubGlobal("ImageData", class { constructor() {} });
  const image = vi.spyOn(HTMLCanvasElement.prototype, "toDataURL").mockReturnValue("data:image/png;base64,AA==");
  try {
    rfb.viewOnly = true;
    expect(canvas.style.cursor).toBe("default");
    render._updateCursor(new Uint8Array(8 * 10 * 4).fill(255), 2, 4, 8, 10);
    expect(canvas.style.cursor).toBe("default");
    expect(image).not.toHaveBeenCalled();
    rfb.viewOnly = false;
    expect(canvas.style.cursor).toBe('url("data:image/png;base64,AA==") 2 4, default');
    expect(image.mock.instances[0]).toMatchObject({ width: 8, height: 10 });
    render._updateCursor(new Uint8Array(4), 0, 0, 1, 1);
    expect(canvas.style.cursor).toBe("default");
    render._cursor.move(40, 80);
    expect(document.querySelectorAll("body > canvas")).toHaveLength(0);
    rfb.viewOnly = true;
    expect(canvas.style.cursor).toBe("default");
  } finally {
    rfb.disconnect();
  }
});
