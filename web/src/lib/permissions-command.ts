// `/permissions` in the composer's "/" palette (#6476): it opens the modes over the row under the box, as a press on the mode
// there does (views/chat/conversation-permission.tsx), instead of sending the words, wherever that can be pressed (an Agent with
// modes while it runs, a Persona conversation). Picking a mode switches the running session (POST …/modes): at once where the
// agent takes it while it runs; Full access for a terminal Claude Code started without a bypass flag restarts the session in it
// once its turn is over (node/mode_restart.go), which its row says before it is picked; a Persona conversation's Full access
// takes effect with its next message.
import { t } from "../i18n";
import { hasModes } from "./session-actions";
import { stateOf } from "./format";
import type { Session } from "./types";

export const PERMISSIONS_COMMAND = "/permissions";

/** The palette's row for it (Persona's own command: no agent name beside it). */
export const permissionsCommand = () => ({ word: PERMISSIONS_COMMAND, desc: t("chat-composer.cmd_permissions_desc"), text: PERMISSIONS_COMMAND });

/** `/permissions` alone in the box (what the palette fills in). */
export const isPermissionsCommand = (draft: string) => draft.trim().toLowerCase() === PERMISSIONS_COMMAND;

/** A shared chat's conversation (origin "room"): a colleague's words may be behind anything it does, so it always asks
 *  first and its mode is nobody's to pick. */
export const modeFixed = (s: Pick<Session, "origin">) => s.origin === "room";

/** Where the mode can be pressed, and so the box offers `/permissions`: a Persona conversation whatever its state,
 *  an agent with modes while it runs (Codex, a compatible CLI and read-only sources have none). */
export function canPickPermissions(s: Session | undefined, assistant?: boolean): boolean {
  if (!s || modeFixed(s)) return false;
  return Boolean(assistant || s.assistant) || (hasModes(s) && stateOf(s) !== "offline");
}

// ── opening the picker from the composer ─────────────────────────────────────

type Opener = () => void;
const openers = new Map<string, Opener>();

/** The permission picker of the conversation `key` answers `/permissions` with its full menu; returns the unsubscribe. */
export function onPermissionPicker(key: string, open: Opener): () => void {
  openers.set(key, open);
  return () => {
    if (openers.get(key) === open) openers.delete(key);
  };
}

/** Opens the conversation's permission menu; false when it has no picker (the composer then sends the words). */
export function requestPermissionPicker(key: string): boolean {
  const open = openers.get(key);
  if (!open) return false;
  open();
  return true;
}
