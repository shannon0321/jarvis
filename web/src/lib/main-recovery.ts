// The main chat's way back (GET /assistant/recovery): the setup it runs on now, the last one it answered on, a change not
// yet confirmed to work, and the revert to that last working setup (POST /assistant/recovery/revert). A manager from
// before the route answers 404: nothing here is offered then. Answers are decoded here, once, for every view, and a
// turn error's card reads the current assistant's through useMainRevertOffer.
import { useEffect, useSyncExternalStore } from "react";
import { api, ApiError } from "./api";
import { chosenManager, MANAGER_HEADER, otherManager, useChosenManager } from "./manager-choice";
import type { MainModelSnapshot, MainRecovery } from "./types";
import { record, string } from "./wire-guards";

const RECOVERY_PATH = "/assistant/recovery";

const text = (v: unknown) => (string(v) ? v : "");

function snapshot(v: Record<string, unknown>): MainModelSnapshot {
  return { launcher: text(v.launcher), model: text(v.model), effort: text(v.effort), machine_id: text(v.machine_id) };
}

/** The hub's answer as the views read it; null when it is not one (no `current`). Unknown fields are left out. */
export function decodeMainRecovery(v: unknown): MainRecovery | null {
  if (!record(v) || !record(v.current)) return null;
  const good = v.last_known_good;
  const probation = v.probation;
  return {
    current: snapshot(v.current),
    last_known_good: record(good) ? { ...snapshot(good), at: text(good.at) } : null,
    probation: record(probation) ? { key: text(probation.key), since: text(probation.since) } : null,
    can_revert: v.can_revert === true,
  };
}

/** The header naming `manager` (a settings page's own, as the model configuration's); none: the current assistant's,
 *  which api() names on an /assistant route itself. */
const headersOf = (manager?: string) => (manager ? { [MANAGER_HEADER]: manager } : undefined);

/** The main chat's recovery; null from a manager without the route (404) or with an answer that is not one. */
export async function mainRecovery(manager?: string): Promise<MainRecovery | null> {
  try {
    const r = decodeMainRecovery(await api<unknown>(RECOVERY_PATH, { headers: headersOf(manager) }));
    if (r) publish(manager, r);
    return r;
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) {
      publish(manager, null);
      return null;
    }
    throw e;
  }
}

/** The revert refused because there is no earlier working setup to go back to (409 nothing_to_revert). */
export function nothingToRevert(e: unknown): boolean {
  return e instanceof ApiError && e.status === 409 && e.code === "nothing_to_revert";
}

/** Puts the main chat back on its last working setup; resolves with the recovery after it (null when the answer carries
 *  none), rejects with the hub's error (nothingToRevert for a 409). */
export async function revertMainModel(manager?: string): Promise<MainRecovery | null> {
  const body = await api<unknown>(`${RECOVERY_PATH}/revert`, { method: "POST", json: {}, headers: headersOf(manager) });
  const r = record(body) ? decodeMainRecovery(body.recovery) : null;
  if (r) publish(manager, r);
  else forget(manager);
  return r;
}

// ── what the turn error cards read ──────────────────────

/** The last answer for one assistant: its manager when another than the default ("": the default's). */
interface Known {
  manager: string;
  recovery: MainRecovery | null;
  at: number;
}

let known: Known | null = null;
let inflight: { manager: string; done: Promise<unknown> } | null = null;
const listeners = new Set<() => void>();

/** How long an answer is good for before a card on screen asks again (as the readiness's). */
const FRESH_MS = 5_000;

/** Whose answer a request gets: the named manager, else the current assistant (api() names the switcher's pick). */
const keyOf = (manager?: string) => (manager === undefined ? chosenManager() : otherManager(manager)) ?? "";

function publish(manager: string | undefined, recovery: MainRecovery | null) {
  known = { manager: keyOf(manager), recovery, at: Date.now() };
  listeners.forEach((l) => l());
}

function forget(manager: string | undefined) {
  if (known?.manager !== keyOf(manager)) return;
  known = null;
  listeners.forEach((l) => l());
}

/** Asks for the current assistant's (`chosen`: the switcher's pick, "" for the default) unless a fresh answer is here or
 *  on its way; a failed ask keeps what was known. */
function refreshFor(chosen: string): Promise<unknown> {
  if (known?.manager === chosen && Date.now() - known.at < FRESH_MS) return Promise.resolve();
  if (inflight?.manager === chosen) return inflight.done;
  const done: Promise<unknown> = mainRecovery(chosen || undefined).catch(() => {}).finally(() => {
    if (inflight?.done === done) inflight = null;
  });
  inflight = { manager: chosen, done };
  return done;
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => void listeners.delete(l);
}

const read = () => known;

/**
 * Whether a turn error's card offers "Revert to last working" (`on`: its error is one a working setup fixes): asked while
 * such a card is on screen. True only when the current assistant's main chat has a setup to go back to and the failed
 * turn's launcher, when named, is the one the main chat runs now (a chat's own pick is not undone by it).
 */
export function useMainRevertOffer(on: boolean, launcher?: string): boolean {
  const chosen = useChosenManager() ?? "";
  const k = useSyncExternalStore(subscribe, read, read);
  useEffect(() => {
    if (on) void refreshFor(chosen);
  }, [on, chosen]);
  if (!on || k?.manager !== chosen || !k.recovery?.can_revert) return false;
  const now = k.recovery.current.launcher;
  return !launcher || !now || now === launcher;
}

/** For tests: forget every answer. */
export function resetMainRecovery() {
  known = null;
  inflight = null;
  listeners.forEach((l) => l());
}
