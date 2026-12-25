// An open page picks up a new web build (#4331). The service worker already serves a
// fresh index.html to every navigation, but a page that stays open never navigates again, so it kept the old build for
// days. The page asks the hub for its shell now and then (on a reconnect, when it comes back to the front, every few
// minutes) and compares the entry script the shell loads with the one this page runs; the build's file names carry
// their content hash, so a new build always names another one. That covers a web-only deploy, which leaves the hub's
// own version (hello `server_version`, /api/v1/health) unchanged.
//
// Sooner still, every API answer names the build the hub serves (lib/served-build.ts, the X-Persona-Build header): one
// that is not this page's starts the same wait at once, without asking for the shell. A hub that sends no such header
// (older, or serving no web shell) leaves the shell checks alone to find it.
//
// A new build reloads the page by itself when nothing would be lost: the page is idle (no key or pointer for a while,
// or hidden), no text field has a draft and no dialog or menu is open. Otherwise a toast that stays says so, with a
// button that reloads at once; the check keeps waiting for a quiet moment and reloads then.
import { fetchWebShell, hasDraft, hasOverlay, runningEntry, shellEntry, shellFingerprint } from "./web-shell";
export { hasDraft, hasOverlay, runningEntry, shellEntry, shellFingerprint } from "./web-shell";
import { onHello } from "./store";
import { reserveWebReload } from "./chunk-recovery";
import { onServedBuild } from "./served-build";

/** How long the page has to be left alone before it reloads by itself. */
export const QUIET_MS = 60_000;
/** How often an open page asks for the shell. */
const CHECK_EVERY_MS = 5 * 60_000;
/** A check asked for within this long of the last one is skipped (focus flapping, several reconnects). */
export const CHECK_GAP_MS = 20_000;
/** While a new build waits for a quiet moment, how often the page looks again. */
export const WAIT_TICK_MS = 15_000;

/** Whether `served` is another build than `running` (unknown on either side is no). */
export function isNewBuild(running: string | null, served: string | null): boolean {
  return !!running && !!served && running !== served;
}

export interface Calm {
  /** The page is in the background (another tab, minimized). */
  hidden: boolean;
  /** A text field holds something typed and not sent, or has the focus. */
  draft: boolean;
  /** A dialog, sheet or menu is open. */
  overlay: boolean;
  /** Milliseconds since the last key, pointer or wheel. */
  quietMs: number;
}

/** Whether the page may reload itself now: never over a draft or an open dialog; else when hidden or left alone. */
export function mayReload(c: Calm): boolean {
  if (c.draft || c.overlay) return false;
  return c.hidden || c.quietMs >= QUIET_MS;
}

let lastInput: number | undefined;

/** Milliseconds since the page's last key, pointer or wheel; the first call starts counting, from then. */
export function quietMs(): number {
  if (lastInput === undefined) {
    lastInput = Date.now();
    for (const ev of ["keydown", "pointerdown", "wheel", "touchstart"]) addEventListener(ev, () => (lastInput = Date.now()), { capture: true, passive: true });
  }
  return Date.now() - lastInput;
}

/** This page's calm now: whether it may reload itself (mayReload) for a new build or a language another tab picked
 *  (lib/language-sync.ts). */
export function pageCalm(): Calm {
  return { hidden: document.visibilityState === "hidden", draft: hasDraft(document), overlay: hasOverlay(document), quietMs: quietMs() };
}

/** What the checker needs from the world; tests swap it. */
export interface NewVersionDeps {
  running: () => string | null;
  fetchShell: () => Promise<string>;
  calm: () => Calm;
  reserveAutomaticReload: () => boolean;
  reload: () => void;
  notify: (reloadNow: () => void) => void;
  now: () => number;
}

/** One page's checker: `check` asks for the shell, `served` takes the build an API answer names, `tick` reloads a
 *  waiting build once the page is calm. */
export function newVersionChecker(deps: NewVersionDeps) {
  let last = -Infinity;
  // the shell of this page's own build as the hub first served it: what a later shell is compared with in full
  let baseline = "";
  let waiting = false;
  let told = false;
  let gone = false;
  const reloadNow = () => {
    if (gone) return;
    gone = true;
    deps.reload();
  };
  const tick = () => {
    if (!waiting || gone) return;
    if (mayReload(deps.calm()) && deps.reserveAutomaticReload()) return reloadNow();
    if (!told) {
      told = true;
      deps.notify(reloadNow);
    }
  };
  const check = async (force = false) => {
    const now = deps.now();
    if (waiting || gone || (!force && now - last < CHECK_GAP_MS)) return tick();
    last = now;
    let html: string;
    try {
      html = await deps.fetchShell();
    } catch {
      return; // the hub out of reach: the next check asks again
    }
    const entry = shellEntry(html);
    const print = shellFingerprint(html);
    if (isNewBuild(deps.running(), entry)) waiting = true;
    else if (entry && entry === deps.running()) {
      if (!baseline) baseline = print;
      else if (print !== baseline) waiting = true;
    }
    tick();
  };
  // The answer's build is the shell's entry, so another one is what a shell check would find. It does not see a build
  // that changed only a stylesheet (the entry keeps its name): the shell checks still do. A burst of answers acts once:
  // the first marks the build waiting and the rest find it so, leaving the reload or the one notice to `tick`.
  const served = (build: string | null) => {
    if (waiting || gone || !isNewBuild(deps.running(), build)) return;
    waiting = true;
    tick();
  };
  return { check, served, tick, waiting: () => waiting };
}

function begin(notify: (reloadNow: () => void) => void) {
  if (!import.meta.env.PROD || typeof document === "undefined") return;
  const running = runningEntry(document);
  if (!running) return;
  quietMs(); // the page's quiet counts from here
  const checker = newVersionChecker({
    running: () => running,
    fetchShell: fetchWebShell,
    calm: pageCalm,
    reserveAutomaticReload: reserveWebReload,
    reload: () => {
      // the worker fetches the new shell and its files first, so the reload is quick and the next start offline is new too
      const sw = navigator.serviceWorker;
      const update = sw ? sw.getRegistration().then((reg) => reg?.update()).catch(() => {}) : Promise.resolve();
      void Promise.race([update, new Promise((r) => setTimeout(r, 3000))]).then(() => location.reload());
    },
    notify,
    now: () => Date.now(),
  });
  document.addEventListener("visibilitychange", () => void (document.visibilityState === "hidden" ? checker.tick() : checker.check()));
  addEventListener("online", () => void checker.check());
  setInterval(() => void checker.check(), CHECK_EVERY_MS);
  setInterval(() => checker.waiting() && checker.tick(), WAIT_TICK_MS);
  onServedBuild(checker.served);
  // at once too: a hello that came before this module loaded would otherwise leave the first check to the interval
  void checker.check(true);
  return checker;
}

/** From main.tsx: starts checking in a built page (never under Vite's dev server, whose modules aren't a build). */
export function startNewVersion(notify: (reloadNow: () => void) => void) {
  const checker = begin(notify);
  // a hub that came back (a restart, a deploy) is asked at once
  if (checker) onHello(() => void checker.check(true));
}
