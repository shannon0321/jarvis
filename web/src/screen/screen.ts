// The live screen's page, /screen/<machine id>: which machine, and the socket that carries its screen.
import { BASE, stripBase } from "../lib/base";
import { decodeURIComponentSafe } from "../lib/uri";
import { getToken } from "../lib/api";

export type ScreenTarget = { mid: string; token: string };

/** /screen/<mid> → that machine, with this browser's token; anything else is not the live screen. */
export function screenTarget(pathname: string, token: () => string = getToken): ScreenTarget | null {
  const p = stripBase(pathname).split("/").filter(Boolean);
  return p[0] === "screen" && p[1] ? { mid: decodeURIComponentSafe(p[1]), token: token() } : null;
}

/** The WebSocket that carries the Mac's VNC (its port 5900) through the hub's port relay. */
export function screenSocket(location: { protocol: string; host: string }, mid: string, token: string): string {
  const scheme = location.protocol === "https:" ? "wss" : "ws";
  return `${scheme}://${location.host}${BASE}/api/v1/machines/${encodeURIComponent(mid)}/ports/5900/connect?token=${encodeURIComponent(token)}`;
}

/** The Mac account's short name, from its home directory (/Users/<name>): what Screen Sharing's sign-in asks for. */
export function accountOf(home: string | undefined): string {
  const m = /^\/Users\/([^/]+)\/?$/.exec(home ?? "");
  return m ? m[1] : "";
}
