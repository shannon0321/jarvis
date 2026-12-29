// The People page's rows, from what the page knows already: the chats, what waits for the owner about them (the mission's
// needs) and their tasks. How things stand in a chat is said here and only here, and never by quoting a line of it.
import { dayStart } from "../../lib/agent-times";
import type { MissionNeed, MissionRow } from "../../lib/mission";
import { peerOf } from "../../lib/room-task";
import { isGroup, partnerOf, readersOf, roomName, roomNeeds, wantsToConnect } from "../../lib/rooms";
import { closedUndone } from "../../lib/todos";
import type { RoomRow } from "../../lib/types";

export type Standing =
  /** A colleague took the invitation and waits for the owner to compare the words. */
  | { kind: "connect"; person: string }
  /** A question or a permission card for the owner, in a line. */
  | { kind: "question"; text: string }
  /** An invitation nobody took, or words they have not said are the same yet. */
  | { kind: "invited" }
  | { kind: "closed" }
  /** A task of ours that is with their side: their assistant, or themselves. */
  | { kind: "waiting"; who: string; what: string }
  | { kind: "doing"; title: string }
  | { kind: "done"; title: string }
  | { kind: "quiet" };

export interface ChatRow {
  room: RoomRow;
  /** How many things of it wait for the owner. */
  needs: number;
  standing: Standing;
  /** What a search looks in: the names, the assistants, the teams and a group's name, folded. */
  words: string;
}

export interface Known {
  needs: readonly Pick<MissionNeed, "chat" | "ask">[];
  /** The tasks under way and waiting, in the order the column lists them. */
  open: readonly MissionRow[];
  /** What was closed today, the newest first. */
  done: readonly MissionRow[];
}

/** Letters that differ only in case or width are the same to a search. */
const fold = (text: string) => text.normalize("NFKC").toLocaleLowerCase();

function byRoom(rows: readonly MissionRow[]): ReadonlyMap<string, MissionRow[]> {
  const rooms = new Map<string, MissionRow[]>();
  for (const row of rows) {
    const id = row.todo?.room_id;
    if (!id) continue;
    const held = rooms.get(id);
    if (held) held.push(row);
    else rooms.set(id, [row]);
  }
  return rooms;
}

/** The question for the owner; else whom they wait for and for what; else the title of their open task there; else the last thing
 *  done there today; else nothing but since when it is quiet. */
function standingOf(room: RoomRow, asks: string | undefined, open: readonly MissionRow[], done: readonly MissionRow[]): Standing {
  const them = partnerOf(room);
  if (them && wantsToConnect(room)) return { kind: "connect", person: them.name };
  if (asks !== undefined) return { kind: "question", text: asks };
  if (room.state === "invited" || room.state === "comparing") return { kind: "invited" };
  if (room.state === "closed") return { kind: "closed" };
  for (const row of open) {
    const peer = peerOf(row.todo, room);
    if (peer?.asks) return { kind: "waiting", who: peer.asks === "assistant" ? peer.person.assistant : peer.person.name, what: row.title };
  }
  if (open[0]) return { kind: "doing", title: open[0].title };
  const finished = done.find((row) => row.todo && !closedUndone(row.todo));
  return finished ? { kind: "done", title: finished.title } : { kind: "quiet" };
}

export function chatRows(rooms: readonly RoomRow[], known: Known): ChatRow[] {
  const asks = new Map<string, string>();
  for (const need of known.needs) if (need.chat !== undefined && !asks.has(need.chat)) asks.set(need.chat, need.ask);
  const open = byRoom(known.open), done = byRoom(known.done);
  return rooms.map((room) => {
    const them = partnerOf(room), people = isGroup(room) ? readersOf(room) : them ? [them] : [];
    return {
      room,
      needs: roomNeeds(room, known.needs),
      standing: standingOf(room, asks.get(room.id), open.get(room.id) ?? [], done.get(room.id) ?? []),
      words: fold([roomName(room), ...people.flatMap((person) => [person.name, person.assistant, person.team ?? ""])].join("\n")),
    };
  });
}

export const FILTERS = ["all", "needs", "waiting", "people", "groups"] as const;
export type Filter = (typeof FILTERS)[number];

export function inFilter({ room, needs, standing }: ChatRow, filter: Filter): boolean {
  switch (filter) {
    case "all": return true;
    case "needs": return needs > 0;
    case "waiting": return standing.kind === "waiting" || standing.kind === "invited";
    case "people": return !isGroup(room);
    case "groups": return isGroup(room);
  }
}

/** Every word of the query is somewhere in the row's words. */
export function matches(row: ChatRow, query: string): boolean {
  return fold(query).split(/\s+/).every((word) => row.words.includes(word));
}

export type Section = "needs" | "today" | "week" | "earlier";

/** What waits for the owner first, then by when the chat last moved; the order within each is the rows' own (newest first). */
export function sectionsOf(rows: readonly ChatRow[], now: number): { section: Section; rows: ChatRow[] }[] {
  const today = dayStart(now, 0), week = dayStart(now, 6);
  const of = (row: ChatRow): Section => {
    if (row.needs > 0) return "needs";
    const at = Date.parse(row.room.at);
    return at >= today ? "today" : at >= week ? "week" : "earlier";
  };
  return (["needs", "today", "week", "earlier"] as const).flatMap((section) => {
    const held = rows.filter((row) => of(row) === section);
    return held.length ? [{ section, rows: held }] : [];
  });
}

/** How a row's time reads: the clock today, "Yesterday", the weekday this week, else the date. */
export type When = "clock" | "yesterday" | "weekday" | "date";
export function whenOf(at: string, now: number): When {
  const ms = Date.parse(at);
  return ms >= dayStart(now, 0) ? "clock" : ms >= dayStart(now, 1) ? "yesterday" : ms >= dayStart(now, 6) ? "weekday" : "date";
}
