import { exitsPlay } from "./busy-motion";
import { FeedbackGate, offlineNow, type Tone } from "./feedback";

export const TOAST_EXIT_MS = 150;

/** A toast's action dismisses it after running. A sticky toast stays until closed or acted on. */
export type ToastAction = { label: string; run: () => void; sticky?: boolean };
/** `unseen`: for a screen reader alone, where the page shows it some other way. `leaving`: timed out or closed, playing its
 *  exit before it is gone (the stack removes it when that ends). */
type Toast = { id: number; text: string; tone: Tone; action?: ToastAction; unseen?: boolean; leaving?: boolean };
let toasts: readonly Toast[] = [];
const toastListeners = new Set<() => void>();
let toastId = 0;
/** Each toast's timer: what is left of its time, since when that has been running, and the pending timeout. */
const toastTimers = new Map<number, { left: number; since: number; handle?: ReturnType<typeof setTimeout> }>();
let toastsPaused = false;

export const getToasts = () => toasts;

export function subscribeToasts(listener: () => void): () => void {
  toastListeners.add(listener);
  return () => {
    toastListeners.delete(listener);
  };
}

const toastsChanged = () => toastListeners.forEach((l) => l());

export function removeToast(id: number) {
  if (!toasts.some((t) => t.id === id)) return;
  toasts = toasts.filter((t) => t.id !== id);
  toastsChanged();
}

export function dropToast(id: number) {
  clearTimeout(toastTimers.get(id)?.handle);
  toastTimers.delete(id);
  const item = toasts.find((t) => t.id === id);
  if (!item || item.leaving) return;
  if (!exitsPlay() || !toastListeners.size) return removeToast(id);
  toasts = toasts.map((t) => (t.id === id ? { ...t, leaving: true } : t));
  toastsChanged();
  setTimeout(() => removeToast(id), TOAST_EXIT_MS + 120); // the exit's end may never come (a hidden tab)
}

/** Holds every toast's time while a mouse pointer or the focus is on one (WCAG 2.2.1), and lets it run on after. */
export function pauseToasts(on: boolean) {
  if (toastsPaused === on) return;
  toastsPaused = on;
  const now = Date.now();
  for (const [id, timer] of toastTimers) {
    if (on) {
      clearTimeout(timer.handle);
      timer.handle = undefined;
      timer.left -= now - timer.since;
    } else {
      timer.since = now;
      timer.handle = setTimeout(() => dropToast(id), Math.max(0, timer.left));
    }
  }
}

const gate = new FeedbackGate();

/** Shows a line at the bottom. While the hub is out of reach an error that is about it (lib/feedback.ts
 *  isOfflineError) is one calm "didn't go through" at most every few seconds; any other error keeps its words. The
 *  same line again within a few seconds is folded; one with a button always shows, and one that is
 *  unseen folds none. At most three at a time: a fourth sends the oldest away. */
export function toast(text: string, tone: Tone = "info", action?: ToastAction, unseen?: boolean) {
  const shown = action || unseen ? { text, tone } : gate.pass(text, tone, offlineNow(), Date.now());
  if (!shown) return;
  const id = ++toastId;
  toasts.filter((t) => !t.leaving).slice(0, -2).forEach((t) => dropToast(t.id));
  toasts = [...toasts, { id, text: shown.text, tone: shown.tone, action, unseen }];
  // One with a button stays long enough to reach it.
  const ms = action ? 6000 : shown.tone === "error" ? 5200 : 2800;
  if (!action?.sticky) toastTimers.set(id, { left: ms, since: Date.now(), handle: toastsPaused ? undefined : setTimeout(() => dropToast(id), ms) });
  toastsChanged();
}
