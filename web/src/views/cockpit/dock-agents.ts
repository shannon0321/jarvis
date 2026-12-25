// The Agents on the dock (views/SidebarRail.tsx): who asks you something, then who is at work. It reads the mission as the
// rail's marks do, so the two change in one frame, and nothing here is asked for or counted a second time.
import { useRef } from "react";
import { t } from "../../i18n";
import { useAgentTitles } from "../../lib/agent-title";
import { shortDuration } from "../../lib/format";
import { isQuiet, taskState } from "../../lib/mission";
import { needsYouLabel } from "../../lib/needs-you";
import { useMission, useRailClock } from "./mission-context";
import { piecesOf, useAtWork } from "./rail-rows";

/** `needs`: it asks you something. `live`: at work. `quiet`: at work, and nothing new for a while. `away`: out of reach. */
export type BeatState = "needs" | "live" | "quiet" | "away";
export interface DockAgent { key: string; mid: string; sid: string; name: string; state: BeatState; line: string; movedAt: number }

/** The Agents to list. One at work keeps its place while it is: which moved last changes with every step. */
export function useDockAgents(): (DockAgent & { letter: string })[] {
  const mission = useMission();
  const atWork = useAtWork();
  const now = useRailClock();
  const kept = useRef<ReadonlyMap<string, string>>(new Map());
  // `name`: what it is about, for one whose title is not known
  const all = new Map<string, DockAgent>();
  const add = (agent: Omit<DockAgent, "key">) => {
    const key = `${agent.mid}/${agent.sid}`;
    if (!all.has(key)) all.set(key, { ...agent, key });
  };
  for (const { session, from } of mission.needs) {
    if (session) add({ ...session, name: from, state: "needs", line: needsYouLabel(), movedAt: 0 });
  }
  // taskState as with the hub in reach: without it these are the ones that were at work, and their ring is hollow
  const work = piecesOf(mission).filter((row) => { const state = taskState(row, true); return state === "live" || state === "handed" && row.goesOn || state === "quiet" && row.away; })
    .map((row) => ({ row, at: atWork(row) })).sort((a, b) => b.row.movedAt - a.row.movedAt);
  const place = [...kept.current.keys()];
  const listed = ({ at }: typeof work[number]) => { const i = place.indexOf(`${at.mid}/${at.sid}`); return i < 0 ? place.length : i; };
  for (const { row, at: { mid, sid, step, does } } of work.sort((a, b) => listed(a) - listed(b))) {
    const state = row.away || !mission.online ? "away" : isQuiet(row, now) ? "quiet" : "live";
    const line = state === "away" ? row.line : state === "quiet" ? [t("cockpit.quiet", { duration: shortDuration(now - row.movedAt) }), step ?? does].join(" · ") : step ?? does;
    add({ mid, sid, name: row.title, state, line, movedAt: row.movedAt });
  }
  const listing = [...all.values()];
  const names = useAgentTitles(listing.map(({ mid, sid, name }) => ({ machine_id: mid, session_id: sid, title: name })));
  const agents = listing.map((agent, i) => ({ ...agent, name: names[i] })), letters = lettersOf(agents, kept.current);
  kept.current = letters;
  return agents.map((agent) => ({ ...agent, letter: letters.get(agent.key)! }));
}

// a list's own mark (③) is no letter of what it lists
const chars = (text: string) => [...text].filter((c) => /[\p{L}\p{Nd}]/u.test(c));

/** What two of the names begin with alike says nothing: "Billing page" beside "Billing export" is its "page". In words with
 *  spaces only whole words are alike. */
function ownPart(name: string, others: readonly string[]): string {
  let alike = 0;
  for (const other of others) {
    let n = 0;
    while (n < name.length && name[n] === other[n]) n++;
    if (/[a-z\d]/i.test(name[n] ?? "") || /[a-z\d]/i.test(other[n] ?? "")) n -= /[a-z\d]*$/i.exec(name.slice(0, n))![0].length;
    alike = Math.max(alike, n);
  }
  const own = name.slice(alike);
  return chars(own).length ? own : name;
}

type Named = Pick<DockAgent, "key" | "name">;
/** One letter for each Agent, that no other listed one has while there are enough. An Agent keeps its letter for as long as it is
 *  listed. */
export function lettersOf(agents: readonly Named[], kept: ReadonlyMap<string, string> = new Map()): Map<string, string> {
  const letters = new Map(agents.map(({ key }) => [key, kept.get(key) ?? ""]));
  const taken = new Set(letters.values());
  agents.forEach(({ key, name }) => {
    if (letters.get(key)) return;
    const own = chars(ownPart(name, agents.filter((other) => other.key !== key).map((other) => other.name))).map((c) => c.toUpperCase());
    const letter = own.find((c) => !taken.has(c)) ?? own[0] ?? "·";
    taken.add(letter);
    letters.set(key, letter);
  });
  return letters;
}
