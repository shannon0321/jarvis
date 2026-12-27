// Which sessions the Agents lists leave out, and what a space of them is.
import type { AgentMutes } from "./agent-groups";
import { isSupervisorSession, unseen } from "./seen-outbox";
import type { Session } from "./types";

/** Whether `s` is a to-do supervisor Agent (`todo_role === "leader"` or in the optional legacy to-do index). */
export function isSupervisorRow(s: Session, supervisors?: ReadonlySet<string>): boolean {
  return isSupervisorSession(s) || Boolean(supervisors?.has(`${s.machine_id}/${s.session_id}`));
}

/** The finished ones nobody has seen among these, Unread or Just finished (what "Mark all as seen" marks). */
export function unreadOf(sessions: Session[]): Session[] {
  return sessions.filter(unseen);
}

export interface SpaceLike {
  key: string;
  machineId: string;
  name: string;
  sessions: Session[];
}

export function isSpaceMuted(sp: SpaceLike, mutes: AgentMutes): boolean {
  return mutes.spaces.includes(`${sp.machineId}/${sp.name}`);
}
