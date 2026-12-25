// The sidebar's Agents by when they last did something: who is under way, then the days. An Agent changes its group only when it starts
// or comes to rest, or a day ends, and never while somebody is at the list.
import { byName, startedAt, underWay } from "./agent-projects";
import { agentKey, type AgentPins } from "./pins";
import { sessionListState } from "./session-list-state";
import type { Session } from "./types";

export const AGENT_TIMES = ["active", "pinned", "today", "yesterday", "week", "earlier"] as const;
export type AgentTime = (typeof AGENT_TIMES)[number];

/** Where an Agent stands: in which group, and there who asks the owner first, then the highest `at`. */
export interface TimeStand { time: AgentTime; asks: boolean; at: number }

/** The first moment of the day `back` days ago, by this computer's calendar. */
function dayStart(now: number, back: number): number {
  const day = new Date(now);
  day.setHours(0, 0, 0, 0);
  return day.setDate(day.getDate() - back);
}

/** The groups that hold somebody. `before`: where they stood, which is where they stay while somebody is at the list (`watched`). One at rest
 *  keeps its place in its group too when its row says something new: only to start and to come to rest moves anybody. */
export function agentTimes(sessions: readonly Session[], { pins, now, away, before, watched }: {
  pins: AgentPins; now: number; /** The computers out of reach. */ away: ReadonlySet<string>; before: ReadonlyMap<string, TimeStand>; watched: boolean;
}): { groups: { time: AgentTime; rows: Session[] }[]; stands: ReadonlyMap<string, TimeStand> } {
  const today = dayStart(now, 0), yesterday = dayStart(now, 1), week = dayStart(now, 6);
  const standOf = (s: Session): TimeStand => {
    if (underWay(s, now, away.has(s.machine_id))) return { time: "active", asks: sessionListState(s) === "needs_you", at: startedAt(s) };
    const pin = pins.sessions.indexOf(agentKey(s)), at = Date.parse(s.updated_at ?? "") || 0;
    if (pin >= 0) return { time: "pinned", asks: false, at: -pin };
    return { time: at >= today ? "today" : at >= yesterday ? "yesterday" : at >= week ? "week" : "earlier", asks: false, at };
  };
  const stands = new Map<string, TimeStand>(), held = new Map<AgentTime, { s: Session; stand: TimeStand }[]>();
  for (const s of sessions) {
    const key = agentKey(s), was = before.get(key), is = standOf(s), stand = was && (watched || was.time === is.time && is.time !== "active" && is.time !== "pinned") ? was : is, group = held.get(stand.time);
    stands.set(key, stand);
    if (group) group.push({ s, stand });
    else held.set(stand.time, [{ s, stand }]);
  }
  const groups = AGENT_TIMES.flatMap((time) => {
    const rows = held.get(time)?.sort((a, b) => Number(b.stand.asks) - Number(a.stand.asks) || b.stand.at - a.stand.at || byName(a.s, b.s));
    return rows ? [{ time, rows: rows.map(({ s }) => s) }] : [];
  });
  return { groups, stands };
}
