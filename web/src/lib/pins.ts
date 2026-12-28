// Pinned spaces and agents (GET / PUT /api/v1/pins, the same shape as /mutes; iOS PinsStore): the hub keeps them, so
// the phone and every browser see the same. Keys are the hub's: "machine/space name" (herdr workspace ids change when
// herdr restarts, names do not) and "machine/session id". The newest pin comes first.
import type { Session } from "./types";

export interface AgentPins {
  spaces: string[];
  sessions: string[];
}

export const NO_PINS: AgentPins = { spaces: [], sessions: [] };
/** The store has yet to receive the hub's pins. A confirmed empty list is a different value. */
export const UNREAD_PINS: AgentPins = { spaces: [], sessions: [] };

export const agentKey = (s: Pick<Session, "machine_id" | "session_id">) => `${s.machine_id}/${s.session_id}`;
export const spaceKey = (machineId: string, spaceName: string) => `${machineId}/${spaceName}`;

/** The pins as the hub sent them (an older hub, or a missing list, is no pins). */
export function pinsOf(p: Partial<AgentPins> | null | undefined): AgentPins {
  return { spaces: p?.spaces ?? [], sessions: p?.sessions ?? [] };
}

export function isPinned(s: Pick<Session, "machine_id" | "session_id">, p: AgentPins): boolean {
  return p.sessions.includes(agentKey(s));
}

/** Split the sidebar's rows once, in the order set by the hub (newest pin first). */
export function partitionPinnedSessions(rows: readonly Session[], pins: AgentPins) {
  const pinned = new Map(pins.sessions.map((key): [string, Session | undefined] => [key, undefined]));
  const unpinned = rows.filter((s) => {
    const key = agentKey(s);
    if (!pinned.has(key)) return true;
    pinned.set(key, s);
    return false;
  });
  return { pinned: [...pinned.values()].filter((s): s is Session => s !== undefined), unpinned };
}

/** Unknown until the hub has provided the list this action would replace. */
export function sessionPinChoice(s: Pick<Session, "machine_id" | "session_id">, pins: AgentPins): boolean | undefined {
  return pins === UNREAD_PINS ? undefined : isPinned(s, pins);
}

export function isSpacePinned(machineId: string, spaceName: string | undefined, p: AgentPins): boolean {
  return Boolean(spaceName && p.spaces.includes(spaceKey(machineId, spaceName)));
}

/** A key taken out of the list, or put first (iOS PinsStore.toggle). */
export function toggled(list: string[], key: string): string[] {
  return list.includes(key) ? list.filter((k) => k !== key) : [key, ...list];
}

export function togglePin(s: Pick<Session, "machine_id" | "session_id">, p: AgentPins): AgentPins {
  return { ...p, sessions: toggled(p.sessions, agentKey(s)) };
}

export function toggleSpacePin(machineId: string, spaceName: string, p: AgentPins): AgentPins {
  return { ...p, spaces: toggled(p.spaces, spaceKey(machineId, spaceName)) };
}
