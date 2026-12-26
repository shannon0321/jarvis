// Pure state types, port memory, and viewport math for the dev server preview panel.
import { PHONE_SIZE, previewOptions, type PreviewMessage, type PreviewOption, type PreviewServers, type PreviewSize } from "../../../lib/preview";
import type { Port } from "../../../lib/types";

const KEEP = "persona.preview.";
export const MAX_DPR = 2;

export type Phase =
  | { kind: "loading" }
  | { kind: "old" }
  | { kind: "failed"; error: string }
  | { kind: "choose" }
  | { kind: "starting"; option: PreviewOption; terminal?: string; since: number }
  | { kind: "live"; port: number; path: string; name: string };

export type Bar =
  | { kind: "external"; url: string }
  | { kind: "failed"; url: string; error: string }
  | { kind: "crashed" }
  | { kind: "notice"; code: string }
  | { kind: "dialog"; dialog: Extract<PreviewMessage, { t: "dialog" }> };

export type Conn =
  | { kind: "connecting" }
  | { kind: "open" }
  | { kind: "lost"; tries: number }
  | { kind: "error"; code: string; error: string }
  | { kind: "closed" };

export interface PageState {
  url: string;
  title: string;
  loading: boolean;
  back: boolean;
  forward: boolean;
}

export interface LiveTarget {
  port: number;
  path: string;
  name: string;
}

/** The server last shown for a session, so the panel opens on it again. */
export function remembered(mid: string, sid: string): { port: number; path: string } | null {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(KEEP + `${mid}/${sid}`) ?? "null");
    if (!v || typeof v !== "object" || !("port" in v) || typeof v.port !== "number" ||
        !Number.isInteger(v.port) || v.port <= 0 || v.port > 65535) return null;
    return { port: v.port, path: "path" in v && typeof v.path === "string" ? v.path : "/" };
  } catch {
    return null;
  }
}

export function remember(mid: string, sid: string, port: number, path: string) {
  try {
    sessionStorage.setItem(KEEP + `${mid}/${sid}`, JSON.stringify({ port, path }));
  } catch {
    // private mode: it opens on the first server next time
  }
}

/** Picks the server to open first: explicit link port, remembered session port, or first listening server. */
export function pickInitialServer(
  res: PreviewServers,
  ports: readonly Port[] | undefined,
  mid: string,
  sid: string,
  port?: number,
  path?: string,
): LiveTarget | null {
  const opts = previewOptions(res, ports ?? []);
  const want = port ? { port, path: path ?? "/" } : remembered(mid, sid);
  const pick = want ? opts.find((o) => o.port === want.port) : opts.find((o) => o.listening);
  if (want && (pick?.listening ?? true)) return { port: want.port, path: want.path, name: pick?.name ?? `:${want.port}` };
  if (pick?.listening) return { port: pick.port, path: pick.path, name: pick.name };
  return null;
}

/** The headless page's viewport size in CSS pixels: the panel's (desktop) or a phone's. */
export function previewSize(area: { w: number; h: number } | null, phone: boolean, devicePixelRatio: number): PreviewSize | null {
  if (!area) return null;
  const dpr = Math.min(devicePixelRatio || 1, MAX_DPR);
  return phone
    ? { ...PHONE_SIZE, dpr, mobile: true }
    : { w: Math.max(200, Math.floor(area.w)), h: Math.max(200, Math.floor(area.h)), dpr, mobile: false };
}

/** The picture letterboxed into the panel at the page's proportions. */
export function fitViewport(area: { w: number; h: number } | null, size: PreviewSize | null): { w: number; h: number } | null {
  if (!area || !size) return null;
  const s = Math.min(area.w / size.w, area.h / size.h, 1);
  return { w: Math.floor(size.w * s), h: Math.floor(size.h * s) };
}

export function reconnectDelayMs(tries: number): number {
  return Math.min(15_000, 1000 * 2 ** Math.min(tries - 1, 4));
}

export function parsePortInput(value: string): number | null {
  const n = Number(value);
  return Number.isInteger(n) && n > 0 && n < 65536 ? n : null;
}

export function shotFileName(now = new Date()): string {
  return `preview-${now.toISOString().slice(0, 19).replace(/[:T]/g, "-")}.png`;
}
