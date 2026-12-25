// Settings › Notifications of this browser (#2971, the app's NotificationSettingsView): what the hub keeps per device (GET / PUT
// /devices/{id}/prefs, hub/notify.go NotifyPrefs), and the browser's system notifications that follow it. While a page is
// open it watches its own session list (lib/attention-signals.ts) and posts a notification when it is not in front, as
// the Mac app does (MacAttention.swift); the hub pushes to a browser only while no page of it is open, once it turned
// Web Push on (lib/web-push.ts, #7459), by the same prefs. The prefs also decide the sounds.
import { useSyncExternalStore } from "react";
import { t } from "../i18n";
import { api, credentialOwner, enc, onCredentialChange } from "./api";
import { deviceId } from "./device-id";
import { sessionTitle } from "./format";
import { interactionAsk } from "./interaction-ask";
import { plainMarkdown } from "./plain-markdown";
import { byTime } from "./times";
import { requestHome } from "./child-sessions";
import type { Interaction, Session } from "./types";

type DonePref = "off" | "long" | "always";

/** The part of a device's prefs this page reads and writes; the rest (preferences managed elsewhere) stays as
 *  the hub has it: a PUT decodes over the device's stored prefs. */
export interface NotifyPrefs {
  input: boolean;
  done: DonePref;
  /** What a long task means, from the hub (notify.go longTurn). */
  long_turn_seconds?: number;
  /** How long a finished turn waits before the phone's push (notify.go doneDelay). */
  done_delay_seconds?: number;
  /** Quiet hours (#5806, hub/quiethours.go): inside the window no "finished" signal, and "Needs you" without sound. */
  quiet?: QuietHours;
  /** The managers whose pushes this device doesn't want (Settings › Managers); this browser's signals leave them out too. */
  muted_managers?: string[];
}

/** "HH:MM" local times; an empty `tz` is this browser's time zone. The window may cross midnight. */
interface QuietHours {
  enabled: boolean;
  start: string;
  end: string;
  tz?: string;
}

/** The times the switch shows before any are set. */
const DEFAULT_QUIET: QuietHours = { enabled: false, start: "23:00", end: "07:00" };

/** The hub's defaults (notify.go defaultPrefs, longTurn). */
export const DEFAULT_PREFS: NotifyPrefs = { input: true, done: "long" };
const DEFAULT_LONG_TURN_SECONDS = 60;

// ── which events speak ───────────────────────────────────

/**
 * Does this browser want a signal (sound, notification) for the event? "Needs you": the "When something needs you" switch. "Done": "Don't notify" never,
 * "Every time" always, "Long tasks only" for a turn of at least long_turn_seconds (`ranMs`; unknown is not long, as on the Mac).
 */
export function wants(kind: "needs" | "finished", prefs: NotifyPrefs, ranMs?: number, now: Date = new Date()): boolean {
  if (kind === "needs") return prefs.input;
  if (inQuietHours(prefs, now)) return false;
  switch (prefs.done) {
    case "always":
      return true;
    case "long":
      return ranMs !== undefined && ranMs >= (prefs.long_turn_seconds ?? DEFAULT_LONG_TURN_SECONDS) * 1000;
    default:
      return false;
  }
}

function clockMinutes(s: string | undefined): number | undefined {
  const m = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(s ?? "");
  return m ? Number(m[1]) * 60 + Number(m[2]) : undefined;
}

/** Is `now` inside the prefs' quiet hours (as the hub reads them: the start is inside, the end is not, start = end is none)? */
export function inQuietHours(prefs: Pick<NotifyPrefs, "quiet">, now: Date = new Date()): boolean {
  const q = prefs.quiet;
  if (!q?.enabled) return false;
  const start = clockMinutes(q.start);
  const end = clockMinutes(q.end);
  if (start === undefined || end === undefined || start === end) return false;
  let minutes = now.getHours() * 60 + now.getMinutes();
  if (q.tz) {
    try {
      const parts = new Intl.DateTimeFormat("en-US", { timeZone: q.tz, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).formatToParts(now);
      const part = (type: string) => Number(parts.find((x) => x.type === type)?.value);
      minutes = part("hour") * 60 + part("minute");
    } catch {
      // a zone this browser doesn't know: its own time
    }
  }
  return start < end ? minutes >= start && minutes < end : minutes >= start || minutes < end;
}

// ── this browser's device id and its prefs ───────────────

const PREFS_KEY = "persona.notifyPrefs";

const randomId = () => crypto.randomUUID?.() ?? Math.random().toString(36).slice(2);

export { deviceId };

function readJSON(key: string, absent?: unknown): unknown {
  try {
    const raw = localStorage.getItem(key);
    return raw === null ? absent : JSON.parse(raw);
  } catch {
    return undefined;
  }
}

const isObject = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === "object" && !Array.isArray(v);
const finite = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);

function readCached(): NotifyPrefs | undefined {
  const raw = readJSON(PREFS_KEY, DEFAULT_PREFS);
  return isObject(raw) ? normalize(raw) : undefined;
}

/** The hub's answer, defaults filled in and an unknown "Done" taken as "Long tasks only" (as the hub does). */
export function normalize(raw: unknown): NotifyPrefs {
  const p = isObject(raw) ? raw : {};
  const done: DonePref = p.done === "off" || p.done === "always" ? p.done : "long";
  const q = isObject(p.quiet) ? p.quiet : undefined;
  const start = typeof q?.start === "string" ? q.start : "";
  return {
    input: typeof p.input === "boolean" ? p.input : DEFAULT_PREFS.input,
    done,
    long_turn_seconds: finite(p.long_turn_seconds) ? p.long_turn_seconds : undefined,
    done_delay_seconds: finite(p.done_delay_seconds) ? p.done_delay_seconds : undefined,
    quiet: q && (q.enabled === true || start) ? {
      enabled: q.enabled === true,
      start: typeof q.start === "string" ? q.start : DEFAULT_QUIET.start,
      end: typeof q.end === "string" ? q.end : DEFAULT_QUIET.end,
      ...(typeof q.tz === "string" ? { tz: q.tz } : {}),
    } : undefined,
    // a hub from before them has none: leave the field out, so Settings › Managers knows not to offer the switch
    ...(Array.isArray(p.muted_managers) ? { muted_managers: p.muted_managers.filter((x): x is string => typeof x === "string") } : {}),
  };
}

/** Whether this device turned off manager's pushes (an item without one is the default manager's: `fallback`). */
export function managerMuted(prefs: NotifyPrefs, manager: string | undefined, fallback: string): boolean {
  return (prefs.muted_managers ?? []).includes(manager || fallback);
}

let prefs = readCached() ?? DEFAULT_PREFS;
const listeners = new Set<() => void>();
// The login the prefs belong to, and the reads on their way for it: another login ends them (its answers are not ours).
let owner = loginOwner();
const loads = new Set<AbortController>();
let loadSeq = 0;
const cancelled = () => new DOMException("Notification preference session ended", "AbortError");

function loginOwner() {
  try { return credentialOwner(); } catch { /* Without storage, preferences remain local to this page. */ }
}

onCredentialChange((next) => {
  if (next === owner) return;
  owner = next;
  loads.forEach((controller) => controller.abort());
  // A previous login's cache is not a baseline for the next login. Its reads will populate this one.
  try { localStorage.removeItem(PREFS_KEY); } catch { /* Storage may be unavailable. */ }
  set(DEFAULT_PREFS, false);
});

// Another tab of the app changed them (its own load): this one follows at once, sounds and notifications too.
if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => {
    if (e.key !== PREFS_KEY) return;
    const next = readCached();
    if (next) set(next, false);
  });
}

function set(next: NotifyPrefs, cache = true) {
  prefs = next;
  if (cache) {
    try {
      localStorage.setItem(PREFS_KEY, JSON.stringify(next));
    } catch {
      // storage unavailable: kept for this page only
    }
  }
  listeners.forEach((l) => l());
}

export function notifyPrefs(): NotifyPrefs {
  return prefs;
}

/** The hub's prefs for this browser; the cached copy until it answers (and if it can't). */
export async function loadNotifyPrefs(): Promise<NotifyPrefs> {
  const mine = loginOwner(); // also observes credentials replaced directly in storage, without setToken()
  const { id, kept } = deviceId();
  if (!kept) return prefs;
  const seq = ++loadSeq;
  const controller = new AbortController();
  loads.add(controller);
  try {
    const p = normalize(await api<unknown>(`/devices/${enc(id)}/prefs`, { signal: controller.signal }));
    if (mine !== owner || loginOwner() !== owner) throw cancelled();
    if (seq === loadSeq) set(p);
    return prefs;
  } catch (e) {
    if (mine !== owner) throw cancelled();
    throw e;
  } finally {
    loads.delete(controller);
  }
}

// ── the browser's system notifications ───────────────────

/** unsupported: this browser has no Notification API (an iPhone's Safari outside a home-screen app, an old browser). */
export type Permission = "unsupported" | "default" | "granted" | "denied";

function permission(): Permission {
  if (typeof window !== "undefined" && window.personaDesktop) return window.personaDesktop.notificationPermission() as Permission;
  if (typeof Notification === "undefined") return "unsupported";
  return Notification.permission;
}

const SYSTEM_KEY = "persona.systemNotify";
const systemListeners = new Set<() => void>();

/** The page's own switch, off until turned on here (turning it on asks the browser). */
function systemNotifyOn(): boolean {
  try {
    return localStorage.getItem(SYSTEM_KEY) === "1";
  } catch {
    return false;
  }
}

function setSystemFlag(on: boolean) {
  try {
    if (on) localStorage.setItem(SYSTEM_KEY, "1");
    else localStorage.removeItem(SYSTEM_KEY);
  } catch {
    // storage unavailable
  }
  systemListeners.forEach((l) => l());
}

/** Turns the switch on (asking the browser first when it has not been asked) or off. Says the permission it ended with. */
export async function setSystemNotify(on: boolean): Promise<Permission> {
  if (!on) {
    setSystemFlag(false);
    return permission();
  }
  let p = permission();
  if (p === "default") {
    if (typeof window !== "undefined" && window.personaDesktop) p = "granted"; // Electron main owns the OS notification permission.
    else p = await Notification.requestPermission();
  }
  setSystemFlag(p === "granted");
  return p;
}

/** Notifications go out: the switch is on and the browser allows them. */
export function systemNotifyActive(): boolean {
  if (typeof window !== "undefined" && window.personaDesktop?.desktopPresence?.().notifies === false) return false;
  return systemNotifyOn() && permission() === "granted";
}

/**
 * May a system notification go out now? Only while they are on (`active`) and no tab of the app is in front (`here`: this
 * one, `other`: another). Which tab posts it is claimNotification's.
 */
export function systemNotifyAllowed(front: { here: boolean; other: boolean }, active = systemNotifyActive()): boolean {
  return active && !front.here && !front.other;
}

function subscribeSystem(l: () => void) {
  systemListeners.add(l);
  window.addEventListener("storage", l);
  // the permission changes in the browser's own settings: look again when the page comes back
  window.addEventListener("focus", l);
  return () => {
    systemListeners.delete(l);
    window.removeEventListener("storage", l);
    window.removeEventListener("focus", l);
  };
}

export function onSystemNotifyChange(listener: () => void): () => void { return subscribeSystem(listener); }

const snapshot = () => `${systemNotifyOn() ? 1 : 0}|${permission()}`;

export function useSystemNotify(): { on: boolean; permission: Permission } {
  const s = useSyncExternalStore(subscribeSystem, snapshot, () => "0|unsupported");
  const [on, p] = s.split("|");
  return { on: on === "1", permission: p as Permission };
}

// ── between the app's tabs ───────────────────────────────
// Every open tab watches the same sessions. A notification is for when the user is not looking at the app at all, so
// none goes out while any tab of it is in front, and one event makes one notification, not one per tab.

const FRONT_KEY = "persona.frontTab";
const NOTIFIED_KEY = "persona.notified";
/** The tab in front says so again this often; a mark older than FRONT_FRESH_MS is a tab that went away without a word. */
export const FRONT_BEAT_MS = 20_000;
export const FRONT_FRESH_MS = 3 * FRONT_BEAT_MS;
/** The tabs see an event within moments of each other: the first to post it within this long is the one that does. */
export const NOTIFIED_WINDOW_MS = 5_000;

let tabId = `tab-${randomId()}`;

/** For tests: this module as another tab of the same browser. */
export function _setTabId(id: string): void {
  tabId = id;
}

function readFront() {
  const mark = readJSON(FRONT_KEY);
  if (isObject(mark) && typeof mark.tab === "string" && finite(mark.at)) return { tab: mark.tab, at: mark.at };
}

/** Records whether this tab is the one in front (on focus, blur, visibility changes and every FRONT_BEAT_MS). */
export function markFront(front: boolean, now = Date.now()): void {
  try {
    if (front) localStorage.setItem(FRONT_KEY, JSON.stringify({ tab: tabId, at: now }));
    else if (readFront()?.tab === tabId) localStorage.removeItem(FRONT_KEY);
  } catch {
    // storage unavailable: each tab decides on its own
  }
}

/** Some other tab of the app is the one in front. */
export function otherTabInFront(now = Date.now()): boolean {
  const mark = readFront();
  return !!mark && mark.tab !== tabId && now - mark.at < FRONT_FRESH_MS;
}

function readClaims(): [string, number][] {
  const value = readJSON(NOTIFIED_KEY);
  return isObject(value) ? Object.entries(value).filter((entry): entry is [string, number] => finite(entry[1])) : [];
}

/** Takes the event (`tag`) for this tab: false when another tab already posted it just now. */
export function claimNotification(tag: string, now = Date.now()): boolean {
  const next: [string, number][] = [[tag, now]];
  for (const claim of readClaims()) {
    const [k, at] = claim;
    if (now - at >= NOTIFIED_WINDOW_MS) continue;
    if (k === tag) return false;
    next.push(claim);
  }
  try {
    localStorage.setItem(NOTIFIED_KEY, JSON.stringify(Object.fromEntries(next)));
  } catch {
    // storage unavailable: this tab posts
  }
  return true;
}

/** Forgets that `tag` was posted just now (its notification was taken back), so the next event for it posts. */
export function releaseClaim(tag: string): void {
  const claims = readClaims();
  const keep = claims.filter(([k]) => k !== tag);
  if (keep.length === claims.length) return;
  try {
    localStorage.setItem(NOTIFIED_KEY, JSON.stringify(Object.fromEntries(keep)));
  } catch {
    // storage unavailable: nothing was kept to forget
  }
}

/** The words a notification is written in; `asks` names what a waiting card wants (the hub's push titles). */
export interface NotificationWords {
  needs: (title: string) => string;
  finished: (title: string) => string;
  needsBody: string;
  finishedBody: string;
  asks?: (kind: Interaction["kind"], title: string) => string;
}

/** What a session waits for you on, for its "Needs you" notification: its oldest pending card, else its host's reason. */
export interface Waiting {
  ix?: Interaction;
  reason?: string;
}

/** The session's card the notification is about: the oldest one pending for it (the one listed first), not
 *  one the assistant is still looking at (nothing is pushed for those). A child session's card is its parent's (#5120). */
export function waitingCard(interactions: readonly Interaction[], s: Pick<Session, "machine_id" | "session_id">): Interaction | undefined {
  return interactions
    .filter((ix) => ix.machine_id === s.machine_id && requestHome(ix) === s.session_id && ix.supervisor_pending !== true && !(ix.kind === "question" && ix.delegating === true))
    .sort((a, b) => byTime(a.created_at, b.created_at) || a.id.localeCompare(b.id))[0];
}

/** What a card asks, as one line: the question or permission's description; empty when it says nothing. */
function cardLine(ix: Interaction): string {
  return plainMarkdown(interactionAsk(ix));
}

const oneLine = (text: string | undefined) => text?.replace(/\s+/g, " ").trim() ?? "";

/**
 * What a notification says (MacAttention.text): the agent and what happened. A "Needs you" one about a card says what kind
 * of card it is and what it asks (as the phone's push does), else why the host says it waits; otherwise, and for a
 * finished turn, its last words are the body.
 */
export function notificationText(s: Pick<Session, "title" | "cwd" | "last_text">, kind: "needs" | "finished", words: NotificationWords, waiting: Waiting = {}): { title: string; body: string } {
  const name = sessionTitle(s);
  const ix = kind === "needs" ? waiting.ix : undefined;
  const title = ix && words.asks ? words.asks(ix.kind, name) : kind === "needs" ? words.needs(name) : words.finished(name);
  const said = (ix && oneLine(cardLine(ix))) || (kind === "needs" ? oneLine(waiting.reason) : "") || oneLine(s.last_text);
  return { title, body: (said || (kind === "needs" ? words.needsBody : words.finishedBody)).slice(0, 200) };
}

/** The browser draws buttons on a notification (Chrome, Edge, Firefox 152+; not Safari) and a service worker controls
 *  this page to show one with them: only the worker's notifications have buttons. Not on a phone or tablet: its lock
 *  screen runs a button without unlocking, and the apps ask to unlock before Allow (NotificationActions), a page can't. */
function buttonsOnNotifications(): boolean {
  if (typeof matchMedia === "undefined" || !matchMedia("(pointer: fine)").matches) return false;
  return ((Notification as { maxActions?: number }).maxActions ?? 0) >= 2 && !!navigator.serviceWorker?.controller;
}

/**
 * Posts one notification; a later one for the same agent and kind replaces it (`tag`). Clicking it brings the page
 * forward and runs `open`. Where the page can't make one itself (Chrome on Android wants the service worker's), the
 * service worker shows it and opens `url` when clicked (sw.ts notificationclick). One about a permission card (`ix`)
 * gets Allow / Deny where the browser can draw them (#4464): the worker shows it and an open page answers a button
 * (lib/notification-answer.ts); elsewhere it is the plain one.
 */
export function postNotification(n: { title: string; body: string; tag: string; url: string; icon?: string; ix?: string; silent?: boolean }, open: () => void): void {
  if (!systemNotifyActive()) return;
  if (typeof window !== "undefined" && !(n.ix && buttonsOnNotifications()) && window.personaDesktop?.notify({ title: n.title, body: n.body, tag: n.tag, route: n.url, silent: n.silent, ix: n.ix })) return;
  if (n.ix && buttonsOnNotifications()) {
    // Chrome doesn't let the worker's notification replace the page's under the same tag: take the page's back first
    closePageNotification(n.tag);
    const actions = [{ action: "allow", title: t("chat-interactions.allow") }, { action: "deny", title: t("chat-interactions.deny") }];
    navigator.serviceWorker.ready
      .then((reg) => reg.showNotification(n.title, { body: n.body, tag: n.tag, icon: n.icon, silent: n.silent, data: { url: n.url, ix: n.ix }, actions } as NotificationOptions))
      .catch(() => postNotification({ ...n, ix: undefined }, open));
    return;
  }
  try {
    const note = new Notification(n.title, { body: n.body, tag: n.tag, icon: n.icon, silent: n.silent });
    posted.set(n.tag, note);
    // nor the page's the worker's (one with buttons, from an earlier permission card of this agent)
    closeWorkerNotifications(n.tag);
    note.onclick = () => {
      window.focus();
      open();
      note.close();
    };
    note.onclose = () => {
      if (posted.get(n.tag) === note) posted.delete(n.tag);
    };
  } catch {
    navigator.serviceWorker
      ?.getRegistration()
      .then((reg) => reg?.showNotification(n.title, { body: n.body, tag: n.tag, icon: n.icon, silent: n.silent, data: { url: n.url } }))
      .catch(() => {});
  }
}

/** The notifications this page made itself, by tag: what closeNotification takes back. */
const posted = new Map<string, Notification>();

/**
 * Takes back the notification for `tag` once its event is over (answered or seen, here or elsewhere, #3458): the one
 * this page made, and one the service worker shows for it. Does nothing where there are no notifications.
 */
export function closeNotification(tag: string): void {
  // its event is over: the next one for the same agent and kind may post at once, not after NOTIFIED_WINDOW_MS
  releaseClaim(tag);
  closePageNotification(tag);
  closeWorkerNotifications(tag);
}

/** Closes this page's notification for `tag` and the worker's, keeping the tabs' claim on it (another tab may hold it). */
export function dismissNotification(tag: string): void {
  closePageNotification(tag);
  closeWorkerNotifications(tag);
}

function closePageNotification(tag: string): void {
  if (typeof window !== "undefined") window.personaDesktop?.closeNotification(tag);
  const note = posted.get(tag);
  if (!note) return;
  posted.delete(tag);
  try {
    note.close();
  } catch {
    // already gone
  }
}

function closeWorkerNotifications(tag: string): void {
  if (typeof navigator === "undefined" || !navigator.serviceWorker) return;
  navigator.serviceWorker
    .getRegistration()
    .then((reg) => reg?.getNotifications({ tag }))
    .then((list) => list?.forEach((n) => n.close()))
    .catch(() => {});
}
