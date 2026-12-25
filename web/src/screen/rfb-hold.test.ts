// @vitest-environment jsdom
// The real noVNC message table keeps cursor metadata flowing while hardware video paints the screen.
import RFB from "@novnc/novnc";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { limitPictureUpdates } from "./rfb-hold";

const ctx = { drawImage() {}, fillRect() {}, putImageData() {}, getImageData: () => ({ data: new Uint8ClampedArray(4) }), imageSmoothingEnabled: false };
type Sock = { flush: () => void; sQpush8: (v: number) => void; sQpush16: (v: number) => void };
const request = (rfb: object, incremental: boolean) =>
  (RFB as unknown as { messages: { fbUpdateRequest: (s: unknown, i: boolean, x: number, y: number, w: number, h: number) => void } }).messages.fbUpdateRequest(
    (rfb as { _sock: unknown })._sock, incremental, 0, 0, 480, 300);

beforeEach(() => {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(ctx as unknown as CanvasRenderingContext2D);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("isSecureContext", true);
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const realRFB = () => {
  const channel = { send() {}, close() {}, binaryType: "", onerror: null, onmessage: null, onopen: null, protocol: "", readyState: WebSocket.CONNECTING };
  const div = document.createElement("div");
  document.body.append(div);
  return Object.assign(new RFB(div, channel as unknown as WebSocket), { _fbWidth: 480, _fbHeight: 300 });
};

describe("limitPictureUpdates", () => {
  it("uses a one-pixel subscription for video and restores a full refresh", () => {
    const a = realRFB(), b = realRFB();
    const pushed: number[] = [];
    const regions: number[] = [];
    const sa = (a as unknown as { _sock: Sock })._sock;
    vi.spyOn(sa, "sQpush8").mockImplementation((v) => void pushed.push(v));
    vi.spyOn(sa, "sQpush16").mockImplementation((v) => void regions.push(v));
    vi.spyOn(sa, "flush").mockImplementation(() => {});
    const flushB = vi.spyOn((b as unknown as { _sock: Sock })._sock, "flush").mockImplementation(() => {});

    expect(limitPictureUpdates(a, true)).toBe(true);
    request(a, true);
    expect(pushed).toEqual([3, 0, 3, 1]);
    expect(regions).toEqual([0, 0, 1, 1, 0, 0, 1, 1]);
    request(b, true);
    expect(flushB).toHaveBeenCalledTimes(1); // another connection is untouched

    expect(limitPictureUpdates(a, false)).toBe(true);
    expect(regions.slice(-4)).toEqual([0, 0, 480, 300]);
    expect(pushed.slice(-2)).toEqual([3, 0]);
    request(a, true);
    expect(pushed.slice(-2)).toEqual([3, 1]);
    expect(regions.slice(-4)).toEqual([0, 0, 480, 300]);
    a.disconnect();
    b.disconnect();
  });

  it("reconfigures a continuous subscription in both directions", () => {
    const rfb = Object.assign(realRFB(), { _enabledContinuousUpdates: true });
    const sock = (rfb as unknown as { _sock: Sock })._sock;
    const header = vi.spyOn(sock, "sQpush8").mockImplementation(() => {});
    const region = vi.spyOn(sock, "sQpush16").mockImplementation(() => {});
    vi.spyOn(sock, "flush").mockImplementation(() => {});
    limitPictureUpdates(rfb, true);
    expect(header.mock.calls.map(([v]) => v)).toEqual([150, true]);
    expect(region.mock.calls.map(([v]) => v)).toEqual([0, 0, 1, 1]);
    limitPictureUpdates(rfb, false);
    expect(region.mock.calls.map(([v]) => v).slice(-8)).toEqual([0, 0, 480, 300, 0, 0, 480, 300]);
    rfb.disconnect();
  });

  it("leaves a connection without a framebuffer untouched", () => {
    expect(limitPictureUpdates({}, true)).toBe(false);
  });
});
