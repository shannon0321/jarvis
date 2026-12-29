// What the page says about its connection to the hub once it has dropped (App.tsx's pill and its details, the
// sidebar's footer), after the app's ConnectionTitle / ConnectionDetails: which phase, why, since when, the next try.
// Pure: store.ts keeps the facts (`State.link`), the tests drive these directly.
import { formatDate, t } from "../i18n";
import { BUSY_MOTION } from "./busy-motion";
import type { Conn } from "./store";

/** The socket's facts behind the phase. Times in ms, 0: none. */
export interface ConnLink {
  /** When the page was last connected (the drop began); 0: never this page's life. */
  lastOnline: number;
  /** When the next attempt starts. */
  nextTry: number;
  /** Automatic attempts are exhausted until a retry or network recovery. */
  paused: boolean;
  /** The hub said it was restarting (hub_restarting / close 1001): an update or a planned restart. */
  restarting: boolean;
  /** The browser has a network (navigator.onLine). */
  networkUp: boolean;
  /** Why the last attempts failed, as far as the page can tell (`linkCause`). */
  cause: ConnCause;
}

/** Why the hub is out of reach: an attempt or the probe after it took too long (a slow network, or a proxy or tunnel
 *  holding the upgrade), the sign-in in front of the hub has expired, the hub answers ordinary requests but the socket's
 *  upgrade keeps failing (a proxy that does not pass WebSockets), or nothing more is known. No network is the phase's. */
export type ConnCause = "unknown" | "timeout" | "signin" | "handshake";

/** What the health probe after a failed attempt saw (lib/edge-auth.ts probeEdge): the status the hub (or what stands in
 *  front of it) answered, a sign-in layer's answer, no answer within its deadline, or a request that failed outright. */
export type ProbeOutcome = number | "signin" | "timeout" | "failed";

/** What a proxy or tunnel answers when the hub behind it did not answer in time. */
const PROXY_TIMEOUTS = [408, 502, 504, 522, 524];

/** The cause after a failed attempt. `probe`: what the health probe saw (none ran: undefined); `timedOut`: the attempt
 *  hit the handshake deadline; `failures`: attempts failed in a row since the page was last connected. A 401 or 407 on
 *  the health route, which the hub serves to anyone, comes from a layer in front of it; the hub's own 401 for this
 *  browser's credential goes to the sign-in page instead (store.ts probeCredential, App.tsx handleUnauthorized). */
export function linkCause(probe: ProbeOutcome | undefined, timedOut: boolean, failures: number): ConnCause {
  if (probe === "signin" || probe === 401 || probe === 407) return "signin";
  if (probe === "timeout" || PROXY_TIMEOUTS.includes(probe as number)) return "timeout";
  // the hub answers an ordinary request: an upgrade that fails again and again is held up on the way
  if (typeof probe === "number" && probe < 400 && failures > 1) return "handshake";
  return timedOut ? "timeout" : "unknown";
}

/** How long a restart is told as one ("Hub is updating…"): after it the hub is just out of reach (the app's
 *  hubRestartTimeout), so a crash loop or a hub that never comes back does not promise "reconnects when done" forever. */
export const RESTARTING_MS = 300_000;

export const NO_LINK: ConnLink = { lastOnline: 0, nextTry: 0, paused: false, restarting: false, networkUp: true, cause: "unknown" };

/** What the pill says: no network, a hub restarting, still trying, or tried a few times and still nothing. */
export type ConnPhase = "online" | "no_network" | "restarting" | "connecting" | "unreachable" | "paused";

export function connPhase(conn: Conn, link: ConnLink): ConnPhase {
  if (conn === "online") return "online";
  if (link.paused) return "paused";
  if (!link.networkUp) return "no_network";
  if (link.restarting) return "restarting";
  return conn === "connecting" ? "connecting" : "unreachable";
}

/** The dot beside the phase (the pill, its details, the sidebar's footer and rail): red once it gave up for now,
 *  green online, orange otherwise; it breathes while trying. `color` is the dot's classes: its colour, and for a dot that
 *  breathes the busy-motion mark too, so it keeps breathing (slowly) under reduced motion (lib/busy-motion.ts). */
export function phaseTone(p: ConnPhase): { color: string; breathing: boolean } {
  const breathing = p === "connecting" || p === "restarting";
  const color = p === "unreachable" || p === "paused" ? "bg-red" : p === "online" ? "bg-green" : "bg-orange";
  return { color: breathing ? `${color} ${BUSY_MOTION}` : color, breathing };
}

/** The breathing of a dot that is still trying (the `breathe` keyframes in index.css). */
export const BREATHING = { animation: "breathe 1.4s ease-in-out infinite" } as const;

/** The cause the pill tells: only while trying or given up for now (no network and a restart say why themselves). */
function told(p: ConnPhase, cause: ConnCause): ConnCause {
  return p === "connecting" || p === "unreachable" ? cause : "unknown";
}

/** The pill's words (and the sidebar footer's while not online); `cause` (the link's) names why when it is known. */
export function phaseTitle(p: ConnPhase, cause: ConnCause = "unknown"): string {
  switch (told(p, cause)) {
    case "timeout":
      return t("lib-connection.timeout");
    case "signin":
      return t("lib-connection.signin");
    case "handshake":
      return t("lib-connection.handshake");
  }
  switch (p) {
    case "online":
      return t("lib-connection.online");
    case "no_network":
      return t("lib-connection.no_network");
    case "restarting":
      return t("lib-connection.restarting");
    case "connecting":
      return t("lib-connection.connecting");
    case "paused":
      return t("lib-connection.paused");
    case "unreachable":
      return t("app.reconnecting");
  }
}

/** The sidebar's footer and rail: the computers online, or why not ("No network" / "Hub is updating…" as the pill says). */
export function connStatus(p: ConnPhase, online: number, total: number): string {
  switch (p) {
    case "online":
      return t("sidebar.computers_online", { online, total, count: total });
    case "no_network":
    case "restarting":
    case "paused":
      return phaseTitle(p);
    case "connecting":
      return t("sidebar.connecting");
    case "unreachable":
      return t("sidebar.unreachable");
  }
}

/** One sentence on why. */
export function phaseExplanation(p: ConnPhase, cause: ConnCause = "unknown"): string {
  switch (told(p, cause)) {
    case "timeout":
      return t("lib-connection.timeout_detail");
    case "signin":
      return t("lib-connection.signin_detail");
    case "handshake":
      return t("lib-connection.handshake_detail");
  }
  switch (p) {
    case "online":
      return t("lib-connection.online_detail");
    case "no_network":
      return t("lib-connection.no_network_detail");
    case "restarting":
      return t("lib-connection.restarting_detail");
    case "paused":
      return t(cause === "signin" ? "lib-connection.signin_detail" : "lib-connection.paused_detail");
    case "connecting":
    case "unreachable":
      return t("lib-connection.unreachable_detail");
  }
}

/** Short lines under it: when the next try is, and since when the page has been away. */
export function connFacts(p: ConnPhase, link: ConnLink, now: number): string[] {
  if (p === "online") return [];
  const out: string[] = [];
  if (p !== "no_network" && link.nextTry) {
    const s = Math.ceil((link.nextTry - now) / 1000);
    out.push(s > 0 ? t("lib-connection.retry_in", { count: s }) : t("lib-connection.retrying"));
  }
  if (link.lastOnline) out.push(t("lib-connection.last_online", { ago: ago(link.lastOnline, now) }));
  return out;
}

/** "12 s ago", "3 min ago", then the time of day, with the date once it was another day (a laptop shut overnight). */
export function ago(at: number, now: number): string {
  const s = Math.max(0, Math.floor((now - at) / 1000));
  if (s < 60) return t("lib-connection.seconds_ago", { count: s });
  if (s < 3600) return t("lib-connection.minutes_ago", { count: Math.floor(s / 60) });
  const time = formatDate(at, { hour: "2-digit", minute: "2-digit" });
  if (new Date(at).toDateString() === new Date(now).toDateString()) return time;
  return t("lib-format.date_time", { date: formatDate(at, { month: "short", day: "numeric" }), time });
}
