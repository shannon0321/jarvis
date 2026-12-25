import { BASE } from "../lib/base";
import type { Point } from "./rfb-cursor";

export type SystemPoint = Point & { width: number; height: number };
const RECORD = 16;

export function cursorSocket(location: { protocol: string; host: string }, mid: string, token: string, pair: string): string {
  const scheme = location.protocol === "https:" ? "wss" : "ws";
  const query = new URLSearchParams({ token, pair, cursor: "1", refusals: "close" });
  return `${scheme}://${location.host}${BASE}/api/v1/machines/${encodeURIComponent(mid)}/screen/video/connect?${query}`;
}

/** Samples are unchanged by the relay, which can split or group records. */
export class SystemCursorFrames {
  private pending = new Uint8Array(0);

  push(data: ArrayBuffer): SystemPoint | null | undefined {
    const joined = new Uint8Array(this.pending.length + data.byteLength);
    joined.set(this.pending);
    joined.set(new Uint8Array(data), this.pending.length);
    const end = joined.length - joined.length % RECORD;
    this.pending = joined.slice(end);
    if (!end) return;
    const record = new DataView(joined.buffer, end - RECORD, RECORD);
    const x = record.getUint32(0), y = record.getUint32(4), width = record.getUint32(8), height = record.getUint32(12);
    return x < width && y < height ? { x, y, width, height } : null;
  }
}

/** Reject a console whose shape does not match the live RFB surface. */
export function systemPointOnFramebuffer(point: SystemPoint | null, width: number, height: number): Point | null {
  if (!point || !(width > 0 && height > 0)) return null;
  const sx = width / point.width, sy = height / point.height;
  if (Math.abs(sx / sy - 1) > 0.02) return null;
  return { x: point.x * sx, y: point.y * sy };
}
