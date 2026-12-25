// Back (the browser's button, a phone's back gesture) closes what is open over the page before it leaves the page
// (#1996): the drawer, a full-screen side panel, the picture viewer, a bottom sheet. Opening one pushes an entry with
// the same URL; going back pops it and closes the overlay; closing it from the page takes its entry back off.
import { useEffect, useRef } from "react";

const KEY = "personaOverlay";
const DEPTH = "personaOverlayDepth";
/** The address the overlay opened on: the entry under its own has it (see settleOverlayEntry). */
const AT = "personaOverlayAt";
let next = 0;
// A close takes its entry off a tick later: an overlay that opens again before then (React's StrictMode runs every
// effect twice in development; a sheet swapped for another) reuses the entry instead of racing an async history.back()
// that would pop the new one and close it at once.
let pending: { id: string; timer: ReturnType<typeof setTimeout> } | null = null;
// a page is on its way (ui/page-turn.ts): what opens with it takes over the entry of what closed for it
let coming = false;
export const pageComes = (on: boolean) => { coming = on; };

/** For a navigation: whether the current entry is an open overlay's, which the new page should replace instead of
 *  stacking on (else Back from the new page lands on a dead copy of the old one). The navigation's replaceState takes
 *  the overlay's marker with it, so the overlay's close finds nothing of it to take off. */
export function takeOverlayEntry(): boolean {
  const st = history.state as Record<string, unknown> | null;
  const id = st && typeof st === "object" ? st[KEY] : undefined;
  if (typeof id !== "string") return false;
  if (pending?.id === id) {
    clearTimeout(pending.timer);
    pending = null;
  }
  return true;
}

/** The state an overlay's entry carries (kept apart from whatever the page's state is). */
export function overlayState(base: unknown, id: string): Record<string, unknown> {
  return { ...(base && typeof base === "object" ? (base as Record<string, unknown>) : {}), [KEY]: id };
}

/** Whether `state` is an open overlay's entry (any overlay's). */
export function onOverlayEntry(state: unknown = typeof history !== "undefined" ? history.state : null): boolean {
  return Boolean(state && typeof state === "object" && typeof (state as Record<string, unknown>)[KEY] === "string");
}

/** How many overlay entries are stacked at `state`; entries written before the depth field count as one. */
export function overlayDepth(state: unknown = typeof history !== "undefined" ? history.state : null): number {
  if (!onOverlayEntry(state)) return 0;
  const n = (state as Record<string, unknown>)[DEPTH];
  return typeof n === "number" && Number.isSafeInteger(n) && n > 0 ? n : 1;
}

/** Whether `state` is the entry the overlay `id` pushed. */
export function isOverlayEntry(state: unknown, id: string): boolean {
  return Boolean(state && typeof state === "object" && (state as Record<string, unknown>)[KEY] === id);
}

/** What an entry says of its page, without the overlay's marks. */
export function pageState(state: unknown): Record<string, unknown> {
  const { [KEY]: _key, [AT]: _at, [DEPTH]: _depth, ...rest } = overlayState(state, "");
  return rest;
}
/** Removes only overlay metadata, preserving the page's other history state. */
function clearOverlayMarkers(state: Record<string, unknown>) {
  const rest = pageState(state);
  history.replaceState(Object.keys(rest).length ? rest : null, "", location.href);
}

/** The overlays that are open, by their entries' ids. */
const open = new Set<string>();
/** The entries left behind that Back went past: the next time one comes up it is Forward's. */
const passed = new Set<string>();
let asked = false, shown = false;
/** The browser's own Back, asked for by a button. While one is on its way, pressing again asks for nothing more. */
export function goBack(steps = 1) {
  if (asked) return;
  asked = true;
  afterBack(() => { asked = false; });
  history.go(-steps);
}
/** Whether the browser has just shown a Back by itself, as a swipe from the edge does. One that cannot say is taken to. */
export const shownByBrowser = () => shown;
if (typeof addEventListener !== "undefined") {
  // A page opened from one overlay over another takes the upper one's entry and leaves the lower one's behind. Back past
  // it comes to a copy of the page under it, and so does Forward from there: it goes on at once the same way, before
  // anything draws for it.
  addEventListener("popstate", (e) => {
    const id: unknown = onOverlayEntry() ? (history.state as Record<string, unknown>)[KEY] : undefined;
    if (typeof id !== "string" || open.has(id)) {
      shown = !asked && e.hasUAVisualTransition !== false;
      setTimeout(() => { shown = false; });
      return;
    }
    e.stopImmediatePropagation();
    history.go(passed.delete(id) ? 1 : (passed.add(id), -1));
  }, true);
}

// Overlays closed while another's entry still stood over theirs, by depth: such an entry goes with the one over it, or
// Back would come to it and do nothing.
const buried = new Set<number>();
/** Leaves `steps` entries from the one at `depth`, and the ones right under them whose overlays have closed. */
function takeOff(depth: number, steps: number) {
  while (buried.delete(depth - steps)) steps++;
  if (steps) history.go(-steps);
}

/** Opens one overlay's history entry: Back calls `onClose`. Returns the close (from the page) that takes it off. */
export function openOverlay(onClose: () => void): () => void {
  const id = `o${++next}`;
  if (pending && isOverlayEntry(history.state, pending.id)) {
    clearTimeout(pending.timer);
    pending = null;
    history.replaceState(overlayState(history.state, id), "", location.href);
  } else {
    const depth = overlayDepth(history.state) + 1;
    history.pushState({ ...overlayState(history.state, id), [AT]: location.href, [DEPTH]: depth }, "", location.href);
  }
  // where it opened: a replace that moves the page under it (an old link turned into its new one, a delete going
  // home) keeps the marker, so Back still closes it; closing it from the page then must not go back from the new page
  const at = location.href;
  const depth = overlayDepth(history.state);
  open.add(id);
  buried.delete(depth);
  let popped = false;
  const onPop = () => {
    // the entry under ours came back: ours is gone, the overlay goes with it. One still over ours is not that: only what
    // stood on top of it has closed.
    if (!isOverlayEntry(history.state, id) && overlayDepth(history.state) <= depth) {
      popped = true;
      open.delete(id);
      removeEventListener("popstate", onPop);
      takeOff(overlayDepth(history.state), 0);
      onClose();
    }
  };
  addEventListener("popstate", onPop);
  return () => {
    removeEventListener("popstate", onPop);
    open.delete(id);
    if (popped) return;
    if (!isOverlayEntry(history.state, id)) {
      // another overlay's entry is over it: it goes with that one. A navigation went on top: leave it.
      if (overlayDepth(history.state) > depth) buried.add(depth);
      return;
    }
    if (location.href !== at) {
      // the page moved under it: take its marker off this entry and stay on the new page
      clearOverlayMarkers(history.state);
      return;
    }
    const take = () => {
      if (pending !== p) return;
      if (coming || asked) return void (p.timer = setTimeout(take, 0)); // a Back on its way may take it along
      pending = null;
      if (isOverlayEntry(history.state, id)) takeOff(depth, 1);
    };
    const p = { id, timer: setTimeout(take, 0) };
    pending = p;
  };
}

/** How long one Back may take to land (its popstate) before what waits for it goes on anyway. */
const BACK_MS = 500;

/** Runs `then` once the next Back lands (its popstate: true), or after `ms` without one (false). */
export function afterBack(then: (popped: boolean) => void, ms = BACK_MS): void {
  const timer = setTimeout(() => (removeEventListener("popstate", pop), then(false)), ms);
  const pop = () => (clearTimeout(timer), removeEventListener("popstate", pop), then(true));
  addEventListener("popstate", pop);
}

/** For the page's first load, before anything draws: an entry that still carries an overlay's marker is one the last
 *  load left behind (a reload with the side panel open, #5134). The overlay is gone, so its entry would only make the
 *  first Back do nothing. On the address it opened on, go back off it (more than once for overlays stacked on each
 *  other); on another (the page moved under it), take the marker off and stay. `ms`: how long one Back may take. */
export async function settleOverlayEntry(ms = BACK_MS): Promise<void> {
  const marked = () => {
    const st = history.state as Record<string, unknown> | null;
    return onOverlayEntry(st) ? st : null;
  };
  for (let i = 0; i < 5; i++) {
    const st = marked();
    if (!st) return;
    if (st[AT] !== location.href) break;
    const popped = await new Promise<boolean>((done) => {
      afterBack(done, ms);
      history.back();
    });
    if (!popped) break; // nothing under it (a new tab's only entry): keep the entry, without the marker
  }
  const st = marked();
  if (!st) return;
  clearOverlayMarkers(st);
}

/** While `open` (and `enabled`, e.g. only on a narrow screen), Back closes it through `onClose`. A navigation away while
 *  it is open leaves its entry under the new page; closing then does not go back (that would undo the navigation). */
export function useCloseOnBack(open: boolean, onClose: () => void, enabled = true, revision = 0): void {
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => (open && enabled ? openOverlay(() => close.current()) : undefined), [open, enabled, revision]);
}

const light = new Set<() => void>();
/** The same for what stands lightly over a page: a menu, a picker, a dialog. On a phone it goes when the page under it does. */
export function useLightLayer(open: boolean, onClose: () => void, enabled = true, revision = 0): void {
  const close = useRef(onClose);
  close.current = onClose;
  useCloseOnBack(open, onClose, enabled, revision);
  useEffect(() => {
    if (!open || !enabled) return;
    const go = () => close.current();
    light.add(go);
    return () => void light.delete(go);
  }, [open, enabled]);
}
export const closeLight = () => [...light].forEach((close) => close());
