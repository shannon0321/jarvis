// Switching a running Agent's model (issue #2434, now through the row under its box and the model panel, #5032): which sessions
// can, the launcher whose list the panel shows, which row is the one it runs, and the small event bus that lets the
// composer open the panel when `/model` is entered. Applying sends POST …/modes {model} and then {effort}
// (lib/session-panel.ts pickPlan), and the node types `/model <id>` into Claude Code through the same guards as a
// message (server/internal/node/model_switch.go).
import { t } from "../i18n";
import { defaultSessionLauncher, harnessCapabilities, sessionHarnessBehavior, stagesModelChange } from "./harness-capabilities";
import { sessionCan, stateOf } from "./format";
import type { AgentModel } from "./launcher-models";
import type { Session } from "./types";

/** Explicit runtime capability takes precedence. Older sources retain the Claude Code terminal heuristic.
 * Persona conversations use their own model controls. */
export function canSwitchModel(s: Session | undefined): boolean {
  if (!s || s.assistant) return false;
  const policy = harnessCapabilities(s).model_switch_policy;
  return (policy === "live" || policy === "next_turn") && sessionCan(s, "send") && stateOf(s) !== "offline";
}

/** Why the model cannot be switched right now, "" when it can (the node refuses the same cases). Codex applies model
 *  and effort changes to the next turn without interrupting a running one; background work after an ended turn leaves
 *  the prompt idle too. */
export function modelBusy(s: Session): string {
  if (stagesModelChange(s)) return "";
  if (s.capabilities?.model && !s.pane_id && s.capabilities.plugin_input) return "";
  const st = stateOf(s);
  return (st === "working" && !s.background_working) || st === "needs_you" ? t("composer.busy") : "";
}

/** Whether a thinking effort pick on `s` opts into node-side queuing while the Claude Code terminal turn runs. */
export function canQueueTerminalEffort(s: Session): boolean {
  return !s.assistant && !s.source_kind && sessionHarnessBehavior(s).terminalModel === true && Boolean(s.pane_id);
}

/** The launcher whose list the panel shows first. */
export const sessionLauncher = defaultSessionLauncher;

/** The id without its 1M marker, lower case: the model both spellings name. */
const bareModel = (v: string | undefined): string => (v ?? "").trim().toLowerCase().replace(/\[1m\]$/, "");

export const rowModelIds = (m: Pick<AgentModel, "id" | "resolved" | "aliases">) => [m.id, m.resolved, ...(m.aliases ?? [])];

/** Whether `m` names `model` without folding away a gateway routing prefix: equal after trimming and ignoring `[1m]`. */
export const namesWholeModel = (m: Pick<AgentModel, "id" | "resolved" | "aliases">, model: string | undefined): boolean => {
  const target = bareModel(model);
  return !target || rowModelIds(m).some((v) => bareModel(v) === target);
};

/** Whether two ids name one model: equal after trimming, ignoring case and the 1M marker, or one is the other's "/"
 *  suffix at a boundary (a gateway routing the model under a prefix, or a launcher's vendored id against the bare
 *  echo). Empty ids never match. Mirrors the hub's rule (proto.SameLauncherModel). */
function sameLauncherModel(a: string | undefined, b: string | undefined): boolean {
  const x = bareModel(a);
  const y = bareModel(b);
  if (!x || !y) return false;
  if (x === y) return true;
  return (x.includes("/") && x.endsWith("/" + y)) || (y.includes("/") && y.endsWith("/" + x));
}

/** Whether `m` is the model the session runs now: `current` is what the transcript shows (a concrete model id), or
 *  the id the app switched to; the list has the alias (`opus`), what it stands for (`resolved`) and the spellings the hub
 *  folded into the row (`aliases`, #10365), any case. A gateway may echo a routed name or the other 1M spelling, which
 *  sameLauncherModel folds. The model panel matches its rows and saved setups by the same rule. */
export function isCurrentModel(m: Pick<AgentModel, "id" | "resolved" | "aliases"> & { name?: string }, current: string | undefined): boolean {
  return Boolean(current) && rowModelIds(m).some((v) => sameLauncherModel(current, v));
}

/** `/model` alone (what the slash menu fills in, with or without the space) in the box. */
export const isModelCommand = (draft: string) => draft.trim() === "/model";

// ── opening the panel from the composer ──────────────────────────────────────

type Opener = () => void;
const openers = new Map<string, Opener>();

/** The title of the conversation `key` answers `/model` Enter with the model panel; returns the unsubscribe. */
export function onModelPicker(key: string, open: Opener): () => void {
  openers.set(key, open);
  return () => {
    if (openers.get(key) === open) openers.delete(key);
  };
}

/** Opens the conversation's model panel; false when it has none (the agent has no model switch): the composer then sends
 *  the text as it always did. */
export function requestModelPicker(key: string): boolean {
  const open = openers.get(key);
  if (!open) return false;
  open();
  return true;
}
