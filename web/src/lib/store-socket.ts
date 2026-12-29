import { currentLanguage } from "../i18n";
import { api, CLIENT_FEATURES, CLIENT_PLATFORM, CLIENT_PONG_TIMEOUT, CLIENT_VERSION, credentialOwner, getToken } from "./api";
import { BASE } from "./base";
import { setCompatibilityFeatures } from "./compatibility";
import { linkCause, RESTARTING_MS, type ConnLink } from "./connection";
import { helloDeviceId } from "./device-id";
import { probeEdge } from "./edge-auth";
import { setOfflineProbe } from "./feedback";
import { ItemFragmentReader, ITEM_UPSERTS_FEATURE, VISIBLE_EXCHANGES_FEATURE } from "./item-upserts";
import { afterEvent, afterHello, graceUntil, MAX_ATTEMPTS, NO_CURSOR, RESTART_FAST_MS, retryDelay, shownConn, wsQuery, type Drop, type EventCursor } from "./reconnect";
import { ROWS_FEATURE, SESSION_WATCHING_FEATURE, TODOS_RECENT_FEATURE } from "./rows/wire";
import { SESSIONS_LIST_CHANGES_FEATURE, SESSIONS_LIST_FEATURE } from "./session-list";
import { SESSIONS_DELTA_FEATURE } from "./sessions-delta";
import { isHubFrame, itemFragment, readSocketFrame, type HubFrame } from "./socket-frame";
import { batchPush, networkUp, set, state } from "./store-state";
import { helloLanguage } from "./ui-language";

/** The web reads working Claudes' status lines (`live` pushes, lib/live.ts; AGENTS/protocol/protocol.md "Live status"). */
export const SESSION_LIVE_FEATURE = "session_live";
/** The hub answers a client's {"type":"ping","id"} with a pong carrying the id (AGENTS/protocol/protocol.md). */
export const APP_PING_FEATURE = "app_ping";

interface SocketConsumer {
  receive(frame: HubFrame): void;
  opening(): void;
  coldStart(): void;
  visible(): void;
}

let consumer: SocketConsumer;
export function configureAppSocket(next: SocketConsumer) {
  consumer = next;
}

// Private UI trees retain their original JSON for strict numeric and schema validation.
const privateStreamListeners = new Set<(raw: string) => void>();
const socketListeners = new Set<(connected: boolean) => void>();
export function onPrivateUIStream(listener: (raw: string) => void) {
  privateStreamListeners.add(listener);
  return () => { privateStreamListeners.delete(listener); };
}
export function onAppSocket(listener: (connected: boolean) => void) {
  socketListeners.add(listener);
  return () => { socketListeners.delete(listener); };
}
let hasSendReceipts = false;
function socketChanged(connected: boolean) {
  if (!connected) {
    authenticatedSocket = null;
    hasSendReceipts = false;
  }
  socketListeners.forEach((listener) => listener(connected));
}
/** appSocketReady reports readiness after the current credential's socket receives its authenticated hello. */
export function appSocketReady() {
  return authenticatedSocket !== null && authenticatedSocket === ws && isOpen();
}

/** When the hub last said anything on the live connection (ms). */
export const lastHeard = () => lastMessage;

/** isOpen reports whether the current credential's socket can send. */
export function isOpen() {
  return ws?.readyState === WebSocket.OPEN && socketOwner === credentialOwner();
}

// ── WebSocket ───────────────────────────────────────────

let ws: WebSocket | null = null;
let authenticatedSocket: WebSocket | null = null;
let socketOwner: string | undefined;
// Count actual opens, including attempts replaced on resume. Only the delay restarts on visibility changes.
let attempts = 0;
let backoff = 0;
let retryTimer: number | undefined;
let sidebarTimer: ReturnType<typeof setTimeout> | undefined;
let lastMessage = 0;
let lastPing = 0;
let stopped = true;
// A reconnect after a drop is invisible until the grace ends (lib/reconnect.ts).
let drop: Drop | null = null;
let graceTimer: number | undefined;
// The hub said hub_restarting on this socket: its close is a restart whatever the close code.
let restartNotice = false;
let cursor: EventCursor = NO_CURSOR;
// The attempt now (or last) out: when it started and whether it hit the handshake deadline; the attempts failed since
// the last hello and the hellos so far (a probe's answer that comes after the page got back belongs to no outage); the
// deadline's timer and a resume probe's.
let attemptAt = 0;
let timedOut = false;
let failures = 0;
let hellos = 0;
let handshakeTimer: number | undefined;
let resumeTimer: number | undefined;

/** A WebSocket still opening, or open without a hello, after this long is given up as a timeout: a proxy or tunnel can
 *  hold the upgrade, or take it and say nothing. */
export const HANDSHAKE_MS = 12_000;

export function send(msg: Record<string, unknown>) {
  const sock = ws;
  if (sock && isOpen()) sock.send(JSON.stringify(msg));
}

// What client_hello declares beyond CLIENT_FEATURES now: lib/attention-signals.ts asks for the hub's `notify` events
// (`ws_notify`) while this page can alert (#8145). Read at every hello.
let helloExtras: () => string[] = () => [];

function sendHello(sock: WebSocket) {
  // the interface language: this connection's text, and the user's language for pushes and the assistant (AGENTS/protocol/i18n.md)
  // and what it can render: MCP forms and links come only to a socket that says so
  // device_id: this browser's (lib/device-id.ts), so the hub pushes nothing to it while a page is open (#7459)
  // locale_scope and user_locale: whether that language follows the user's or is this device's own (lib/ui-language.ts)
  sock.send(JSON.stringify({ type: "client_hello", platform: CLIENT_PLATFORM, version: CLIENT_VERSION, features: [...CLIENT_FEATURES, ITEM_UPSERTS_FEATURE, VISIBLE_EXCHANGES_FEATURE, ...helloExtras()], locale: currentLanguage(), ...helloLanguage(), device_id: helloDeviceId(), heartbeat: { pong_timeout: CLIENT_PONG_TIMEOUT } }));
}

/** Sets what client_hello declares beyond CLIENT_FEATURES, from the next hello on. */
export function setHelloExtras(extras: () => string[]) {
  helloExtras = extras;
}

/** Says client_hello again on the open socket: the hub takes a later one's features in place of the earlier one's. */
export function sayHello() {
  const sock = ws;
  if (sock && isOpen()) sendHello(sock);
}

export function connect() {
  const owner = credentialOwner();
  const newOwner = owner !== socketOwner;
  if (newOwner) {
    resetReconnect();
    socketOwner = owner;
    cursor = NO_CURSOR;
    clearTimeout(sidebarTimer);
  }
  if (attempts >= MAX_ATTEMPTS) return;
  setCompatibilityFeatures([]);
  if (state.link.paused) set({ link: { ...state.link, paused: false } });
  const cold = (stopped || newOwner) && !state.loaded;
  stopped = false;
  clearTimeout(retryTimer);
  clearTimeout(handshakeTimer);
  clearTimeout(resumeTimer);
  resumeTimer = undefined;
  const previous = ws;
  ws = null;
  previous?.close();
  socketChanged(false);
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const token = getToken();
  if (cold && token) {
    // Give a fast hello the only read. If it takes longer, show the main conversation from its REST snapshot while waiting for
    // the socket; the hello's refresh still covers what changed since. The lists wait: only the hello says how they come.
    sidebarTimer = setTimeout(() => {
      if (owner !== credentialOwner()) return;
      consumer.coldStart();
    }, 250);
  }
  consumer.opening();
  const sock = new WebSocket(`${proto}//${location.host}${BASE}/api/v1/ws?${wsQuery(token, cursor, [SESSIONS_LIST_FEATURE, SESSIONS_LIST_CHANGES_FEATURE, SESSIONS_DELTA_FEATURE, SESSION_LIVE_FEATURE, "session_stream_v1", SESSION_WATCHING_FEATURE, "session_thinking_stream_v1", "session_turns_v1", "extension_ui_stream_v1", "persona_contracts_v1", ROWS_FEATURE, TODOS_RECENT_FEATURE])}`);
  ws = sock;
  const current = () => ws === sock && owner === credentialOwner();
  attemptAt = Date.now();
  if (!drop?.restart || attemptAt - drop.at >= RESTART_FAST_MS) attempts++;
  timedOut = false;
  // it has this long to open, and as long again to say hello
  const deadline = () => {
    clearTimeout(handshakeTimer);
    handshakeTimer = window.setTimeout(() => {
      if (ws !== sock || authenticatedSocket === sock) return;
      timedOut = true;
      sock.close();
      closed(sock, 1006); // a close event may come late or never for a socket the hub never spoke on
    }, HANDSHAKE_MS);
  };
  deadline();
  const itemFragments = new Map<string, ItemFragmentReader>();
  restartNotice = false;
  // an attempt does not move offline back to connecting: the pill stays on one phase while the hub is down instead of
  // flipping at every backoff tick (the app's ConnectionTitle); shownConn decides it when the attempt fails
  sock.onopen = () => {
    if (!current()) return;
    deadline();
    sendHello(sock);
    lastMessage = Date.now();
    lastPing = Date.now();
  };
  sock.onmessage = (ev) => {
    if (!current()) return;
    const raw: unknown = ev.data;
    if (typeof raw !== "string") return;
    const frame = readSocketFrame(raw);
    if (!frame) return;
    let msg = frame;
    lastMessage = Date.now();
    if (msg.type === "item_fragment") {
      const fragment = itemFragment(msg);
      if (!fragment) {
        sock.close(4000, "invalid item fragment");
        return;
      }
      const { machineID, sessionID, part } = fragment;
      const address = JSON.stringify([machineID, sessionID]);
      try {
        if (part.index === 0) itemFragments.set(address, new ItemFragmentReader());
        const reader = itemFragments.get(address);
        if (!reader) throw new Error("Unexpected item fragment");
        if (!reader.append(part)) return;
        itemFragments.delete(address);
        const event = reader.value();
        if (!isHubFrame(event) || event.type !== "items" || event.machine_id !== machineID || event.session_id !== sessionID) {
          throw new Error("Transcript item fragment address mismatch");
        }
        msg = event;
      } catch {
        sock.close(4000, "invalid item fragment");
        return;
      }
    }
    if (msg.type === "extension_ui_stream") {
      if (appSocketReady()) privateStreamListeners.forEach((listener) => listener(raw));
      return; // Private trees never enter the global replay cursor or store.
    }
    const hello = msg.type === "hello";
    cursor = hello ? afterHello(cursor, msg) : afterEvent(cursor, msg);
    if (msg.type === "hub_restarting") restartNotice = true;
    batchPush(() => {
      if (hello) {
        authenticatedSocket = sock;
        hasSendReceipts = msg.message_send_state === 1;
        clearTimeout(sidebarTimer);
        clearTimeout(handshakeTimer);
        // only now is it a good connection: a proxy can take the socket and say nothing, or drop it at once
        resetReconnect();
        hellos++;
        set({ conn: "online", link: { ...state.link, nextTry: 0, restarting: false, networkUp: true, cause: "unknown" } });
      }
      consumer.receive(msg);
      if (hello && current()) socketChanged(true);
    });
  };
  sock.onclose = (ev) => closed(sock, ev.code);
}

// The socket went (its close event, or the handshake deadline gave it up): show it once the grace is over, and retry.
function closed(sock: WebSocket, code: number) {
  if (ws !== sock) return;
  clearTimeout(handshakeTimer);
  const wasLive = authenticatedSocket === sock;
  ws = null;
  setCompatibilityFeatures([]);
  socketChanged(false);
  if (stopped) return;
  if (!wasLive) failures++;
  // an attempt that never got a hello carries no status: ask the hub once whether a sign-in layer in front of it has
  // expired (lib/edge-auth.ts); a socket that was live just dropped, and its reconnect attempt is the one to ask about.
  // What the probe saw names the cause the pill tells (lib/connection.ts linkCause).
  const owner = socketOwner;
  if (!wasLive && !restartNotice && code !== 1001 && owner === credentialOwner()) {
    const at = hellos, late = timedOut, n = failures;
    void probeEdge(undefined, probeCredential, (seen) => {
      if (!stopped && at === hellos && owner === credentialOwner()) set({ link: { ...state.link, cause: linkCause(seen, late, n) } });
    });
  }
  const now = Date.now();
  const restart = restartNotice || code === 1001;
  // the drop starts while online; a restart announced on a later attempt stretches its grace
  const next = !drop && state.conn === "online" ? { at: now, restart } : drop && restart && !drop.restart ? { ...drop, restart } : null;
  if (next) {
    drop = next;
    clearTimeout(graceTimer);
    graceTimer = window.setTimeout(showDrop, Math.max(0, graceUntil(next) - now));
  }
  const since = drop ? now - drop.at : Infinity;
  const paused = attempts >= MAX_ATTEMPTS;
  const fast = drop?.restart && since < RESTART_FAST_MS;
  const wait = paused ? 0 : retryDelay(fast ? failures : backoff++, Boolean(drop?.restart), since, Math.random());
  const conn = shownConn(drop, drop ? failures : failures - 1, now, paused);
  // what the pill's details say (the facts change on every attempt; only the pill and its details read them)
  // a timed-out attempt says so at once; otherwise the cause stays until the probe tells another
  const link: ConnLink = {
    ...state.link, lastOnline: drop?.at ?? state.link.lastOnline, paused, nextTry: paused ? 0 : now + wait,
    restarting: !paused && !!drop?.restart && since < RESTARTING_MS,
    cause: timedOut ? "timeout" : state.link.cause,
  };
  set({ conn, link });
  if (!paused) retryTimer = window.setTimeout(connect, wait);
}

// The hub answered while it refused the socket: a browser can't read why a WebSocket handshake failed, so one ordinary
// read asks. A credential it no longer takes (removed in Settings › Devices, or the hub forgot it) answers 401, which
// api() hands to the sign-in page with "signed out" (App.tsx handleUnauthorized) instead of retrying as if the hub were
// out of reach. The read's own failures leave the retry schedule alone.
const probeCredential = () => api("/machines", { timeout: 15_000 }).catch(() => {});

// The grace is over and the socket is still not back: show it as before.
function showDrop() {
  if (!drop || stopped || state.conn !== "online") return;
  set({ conn: shownConn(drop, failures, Date.now(), state.link.paused) });
}

function resetReconnect() {
  attempts = backoff = failures = 0;
  drop = null;
  clearTimeout(graceTimer);
}

/** "Reconnect now" (the pill and its details): try now instead of waiting, and back off from the first step again. */
export function reconnectNow() {
  if (stopped) return;
  attempts = backoff = 0;
  connect();
}

// An action that failed while the hub is out of reach says so once, calmly (lib/feedback.ts, ui/atoms toast).
setOfflineProbe(() => (!networkUp() ? "network" : state.conn !== "online" || drop ? "hub" : null));

export function disconnect() {
  setCompatibilityFeatures([]);
  stopped = true;
  // a reconnect scheduled after a drop would otherwise fire connect(), which clears stopped (signed out: an empty token)
  clearTimeout(retryTimer);
  clearTimeout(sidebarTimer);
  clearTimeout(handshakeTimer);
  clearTimeout(resumeTimer);
  resumeTimer = undefined;
  resetReconnect();
  const previous = ws;
  ws = null;
  previous?.close();
  socketChanged(false);
}

// A socket that went quiet (sleep, network change) is reconnected. The hub's own pings are WebSocket control frames
// the page never sees, and an idle hub pushes nothing, so a hub that has app_ping is asked: every APP_PING_EVERY a
// {"type":"ping"} goes out and its pong counts as hearing from the hub (AGENTS/protocol/protocol.md). A hub without it is left
// as before: the quiet limit alone, so a hub with nothing to say is reconnected now and then. Checked every 5 s, so a
// ping goes out every 25 to 30 s while timers run normally; background tabs can delay it further.
const APP_PING_EVERY = 25_000;
let pingSeq = 0;

/** One look at the socket (every 5 s): reconnect a quiet one, or ask a hub with app_ping whether it is there. */
export function checkSocket() {
  const now = Date.now();
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  if (socketOwner !== credentialOwner() || now - lastMessage > 70_000) {
    connect();
    return;
  }
  if (state.features.includes(APP_PING_FEATURE) && now - lastPing >= APP_PING_EVERY) {
    lastPing = now;
    send({ type: "ping", id: `web-${++pingSeq}` });
  }
}
setInterval(() => checkSocket(), 5_000);

// Back in front, or the network is back (a phone after a network switch or a while in the background): a socket can
// still look open long after the network under it went away. RESUME_PROBE_MS is how long it gets to say something
// (a pong, for a hub with app_ping); a hub without app_ping cannot be asked, so only a socket quiet for RESUME_QUIET_MS
// is checked. An attempt younger than FRESH_ATTEMPT_MS is left to finish rather than stacking another.
const RESUME_PROBE_MS = 4_500;
const RESUME_QUIET_MS = 10_000;
const FRESH_ATTEMPT_MS = 3_000;

/** The page came back to the front or the network came back: end a half-open socket, and retry a stalled attempt or a
 *  wait for the backoff now, backing off from the first step again. */
export function resumeSocket() {
  if (stopped) return;
  if (socketOwner !== credentialOwner()) return connect();
  if (state.link.paused) return;
  const now = Date.now();
  const sock = ws;
  if (sock?.readyState === WebSocket.OPEN) {
    const ping = state.features.includes(APP_PING_FEATURE);
    if (resumeTimer !== undefined || (!ping && now - lastMessage < RESUME_QUIET_MS)) return;
    if (ping) {
      lastPing = now;
      send({ type: "ping", id: `web-${++pingSeq}` });
    }
    resumeTimer = window.setTimeout(() => {
      resumeTimer = undefined;
      if (ws === sock && lastMessage < now) connect(); // nothing came back: the socket is gone
    }, RESUME_PROBE_MS);
    return;
  }
  backoff = 0;
  if (now - attemptAt >= FRESH_ATTEMPT_MS) return connect();
  // an attempt fresh enough: let it finish, or let one that just failed retry after the first step's wait
  if (!sock) {
    const wait = retryDelay(0, false, Infinity, Math.random());
    clearTimeout(retryTimer);
    retryTimer = window.setTimeout(connect, wait);
    set({ link: { ...state.link, nextTry: now + wait } });
  }
}

if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || stopped) return;
    consumer.visible();
    resumeSocket();
  });
}
if (typeof window !== "undefined") {
  window.addEventListener("online", () => {
    // The network can return during the last handshake, before the failed attempt would pause retries.
    if (!state.link.networkUp) {
      attempts = 0;
      set({ link: { ...state.link, networkUp: true, paused: false } });
    }
    resumeSocket();
  });
  window.addEventListener("offline", () => set({ link: { ...state.link, networkUp: false } }));
}

export function resetAppSocket() {
  disconnect();
  cursor = NO_CURSOR;
}

export function receiptsAllowed() {
  return appSocketReady() && hasSendReceipts;
}
