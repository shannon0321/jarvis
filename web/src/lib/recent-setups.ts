// New agent's recent setups (#2134): each setup that started an agent (computer, folder, launcher, model, permission mode,
// effort), newest first. Once a computer is picked, its setups are offered as presets: a tap puts that launcher, model,
// mode and effort back, never the computer or the folder, which the steps before it chose. The rules are in
// AGENTS/fixtures/recents.md, checked against recent_setups.json; the list stays in this browser, for this hub (the
// page is the hub's own, so its localStorage is too), and holds ids only, never a message.
import { BASE } from "./base";
import { storedValue, storeValue } from "./compatibility";
import type { RecentSetup } from "./recents-wire";

export type { RecentSetup };

export const MAX_RECENT_SETUPS = 20;
export const MAX_RECENT_PRESETS = 3;

const FIELDS = ["machine", "cwd", "launcher", "model", "agent_type", "mode", "effort"] as const;
/** What a preset puts back. */
const CONFIGURATION = ["launcher", "model", "agent_type", "mode", "effort", "speed"] as const;

/** The same setup: every field but `at`. */
const sameSetup = (a: RecentSetup, b: RecentSetup) => a.speed === b.speed && FIELDS.every((f) => a[f] === b[f]);

/** A setup that started an agent goes first; the same one met again moves there with its new time; the first 20 stay. */
export function recordSetup(before: RecentSetup[], setup: RecentSetup): RecentSetup[] {
  return [setup, ...before.filter((e) => !sameSetup(e, setup))].slice(0, MAX_RECENT_SETUPS);
}

/** The presets New agent offers once `machine` is picked: the configurations of its entries that it can still run
 *  (`usable`), in order, each once whatever the folder, at most 3. */
export function recentPresets(entries: RecentSetup[], machine: string, usable: (setup: RecentSetup) => boolean = () => true): RecentSetup[] {
  const presets: RecentSetup[] = [];
  for (const setup of entries) {
    if (presets.length === MAX_RECENT_PRESETS) break;
    if (setup.machine === machine && usable(setup) && !presets.some((p) => CONFIGURATION.every((f) => p[f] === setup[f]))) presets.push(setup);
  }
  return presets;
}

/** The model New agent picks with a machine and the launcher it restores there: that of the machine's latest entry with the
 *  same launcher; none, "" (the default). */
export function machineModel(entries: RecentSetup[], machine: string, launcher: string): string {
  return entries.find((e) => e.machine === machine && e.launcher === launcher)?.model ?? "";
}

/** The form holds the preset: its launcher and model, effort for Claude Code or Codex, and Claude Code's mode. */
export function presetHolds(setup: RecentSetup, form: { launcher: string; model: string; mode: string; effort: string; speed?: string }): boolean {
  if (setup.speed !== form.speed || setup.launcher !== form.launcher || setup.model !== form.model) return false;
  if (setup.agent_type === "claude") return setup.mode === form.mode && setup.effort === form.effort;
  return setup.agent_type !== "codex" || setup.effort === form.effort;
}

/** A preset's identity among the presets. */
export const presetKey = (s: RecentSetup) => JSON.stringify(CONFIGURATION.map((f) => s[f]));

// ── this browser's list ─────────────────────────────────

/** One list per hub: a hub served under a sub-path of an origin another one shares keeps its own. */
export const recentSetupsKey = (base = BASE) => (base ? `persona.recentSetups.${base}` : "persona.recentSetups");

const isSetup = (v: unknown): v is RecentSetup =>
  Boolean(v) && typeof v === "object" && [...FIELDS, "at" as const].every((f) => typeof (v as Record<string, unknown>)[f] === "string") && Boolean((v as RecentSetup).machine);

export function loadRecentSetups(store: Storage = localStorage): RecentSetup[] {
  try {
    const raw = storedValue(recentSetupsKey(), store);
    const list: unknown = raw ? JSON.parse(raw) : [];
    if (!Array.isArray(list)) return [];
    // only the fields of a setup: whatever else an entry carries is never kept
    return list.filter(isSetup).slice(0, MAX_RECENT_SETUPS).map((e) => ({ machine: e.machine, cwd: e.cwd, launcher: e.launcher, model: e.model, agent_type: e.agent_type, mode: e.mode, effort: e.effort, ...(typeof e.speed === "string" && { speed: e.speed }), at: e.at }));
  } catch {
    return [];
  }
}

/** Remembers a setup that started an agent; returns the list as it is now. */
export function rememberSetup(setup: RecentSetup, store: Storage = localStorage): RecentSetup[] {
  const entries = recordSetup(loadRecentSetups(store), setup);
  try {
    storeValue(recentSetupsKey(), JSON.stringify(entries), store);
  } catch {
    // storage full or blocked: the list is a convenience, the start goes on
  }
  return entries;
}

/** `at` as the fixtures write it (RFC 3339 to the second). */
export const setupTime = (now = new Date()) => now.toISOString().replace(/\.\d{3}Z$/, "Z");
