// What the Agents list's menus do (iOS AgentRowMenu / SpaceMenuItems): pin and mute. Each change shows at
// once and is put back if the hub refuses it.
import { t } from "../i18n";
import { toast } from "./toast";
import { errorText } from "./api";
import { isPinned, isSpacePinned, spaceKey, togglePin, toggleSpacePin, toggled, UNREAD_PINS, type AgentPins } from "./pins";
import { isMuted, toggleMute } from "./session-actions";
import { getState, saveMutes, savePins } from "./store";
import type { Session } from "./types";

async function putPins(next: AgentPins, done: string, beforeRollback?: () => void) {
  try {
    await savePins(next, beforeRollback);
    toast(done, "ok");
  } catch (e) {
    toast(t("lib-agent-actions.save_failed", { error: errorText(e) }), "error");
  }
}

export function flipPin(s: Session, beforeRollback?: () => void) {
  const pins = getState().pins;
  if (pins === UNREAD_PINS) return;
  return putPins(togglePin(s, pins), isPinned(s, pins) ? t("lib-agent-actions.unpinned") : t("lib-agent-actions.pinned"), beforeRollback);
}

export function flipSpacePin(machineId: string, spaceName: string) {
  const pins = getState().pins;
  if (pins === UNREAD_PINS) return;
  return putPins(toggleSpacePin(machineId, spaceName, pins), isSpacePinned(machineId, spaceName, pins) ? t("lib-agent-actions.space_unpinned") : t("lib-agent-actions.space_pinned"));
}

/** Its live link, whose code loads with the press (lib/attach-live.ts), off the first screen. */
export const openLiveLink = (s: Session) => import("./attach-live").then((m) => m.attachLive(s), (e: unknown) => toast(errorText(e), "error"));

async function putMutes(next: ReturnType<typeof getState>["mutes"], done: string) {
  try {
    await saveMutes(next);
    toast(done, "ok");
  } catch (e) {
    toast(t("lib-agent-actions.save_failed", { error: errorText(e) }), "error");
  }
}

/** One agent's notifications: its own switch sits on top of its space's. */
export function flipMute(s: Session) {
  const next = toggleMute(s, getState().mutes);
  return putMutes(next, isMuted(s, next) ? t("lib-agent-actions.muted") : t("lib-agent-actions.unmuted"));
}

/** A space's notifications (the agents turned back on inside it keep theirs). */
export function flipSpaceMute(machineId: string, spaceName: string) {
  const m = getState().mutes;
  const key = spaceKey(machineId, spaceName);
  return putMutes({ ...m, spaces: toggled(m.spaces, key) }, m.spaces.includes(key) ? t("lib-agent-actions.space_unmuted") : t("lib-agent-actions.space_muted"));
}
