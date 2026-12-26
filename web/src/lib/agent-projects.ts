// The sidebar's Agents by the computer they are on and the project they work in (lib/session-place.ts): which of them stand in the
// list, and in what order. A row is where it was whatever its Agent does, and none leaves under the eyes.
import { agentKey, type AgentPins } from "./pins";
import { sessionListState } from "./session-list-state";
import { repositoryOfTree } from "./format";
import { folderAbove, projectFolder, projectName } from "./session-place";
import type { Session } from "./types";
import { usageLimitAgent } from "./usage-limit";
import { moves } from "./waits";
import { directoryKey } from "./workspace-directory";

const firstSeen = new Map<string, number>();
/** When an Agent was started. Where its computer does not know, when it was last at work as this page first saw it: either way
 *  its place in the list stands still, whatever it does. */
export function startedAt(s: Pick<Session, "machine_id" | "session_id" | "started_at" | "updated_at">): number {
  const known = Date.parse(s.started_at ?? "");
  if (known > 0) return known;
  const key = agentKey(s);
  if (!firstSeen.has(key)) firstSeen.set(key, Date.parse(s.updated_at ?? "") || 0);
  return firstSeen.get(key)!;
}

interface Placed {
  /** Its project's folder, on its computer, as its fold has always been remembered; "" where git knows no more than the
   *  repository's name. */
  folder: string;
  named: string;
  started: number;
}
// Read once for each row: a push brings a new one for whoever changed, and leaves all the others the objects they were.
const read = new WeakMap<Session, Placed>();
function placedAt(s: Session): Placed {
  let at = read.get(s);
  if (!at) {
    const path = projectFolder(s), folder = repositoryOfTree(path) === undefined ? directoryKey(path) : null;
    read.set(s, at = { folder: folder ? `directory:${JSON.stringify([s.machine_id, folder])}` : "", named: `${s.machine_id}/${projectName(s).toLowerCase()}`, started: startedAt(s) });
  }
  return at;
}

/** Which project each Agent is listed under (`AgentProject.key`): the folder it is in, on its computer. One whose worktree is gone, so
 *  that only the name of its repository is known, goes to the project of that name there. */
export function projectKeys(sessions: readonly Session[]): (s: Session) => string {
  const known = new Map<string, string>();
  for (const s of sessions) { const { folder, named } = placedAt(s); if (folder && !known.has(named)) known.set(named, folder); }
  return (s) => { const { folder, named } = placedAt(s); return folder || (known.get(named) ?? named); };
}

/** Whether an Agent is at something: it works, asks or starts, or goes on by itself once what it waits for is there. */
function atWork(s: Session): boolean {
  const state = sessionListState(s);
  return state === "needs_you" || state === "working" || Boolean(s.starting || s.wait) || moves(s);
}

/** Whether an Agent is under way: it works, asks or starts, or goes on by itself once what it waits for is there. `away`: its computer
 *  is out of reach, and what it was doing there says nothing of now. */
export function underWay(s: Session, now: number, away = false): boolean {
  return !away && atWork(s) || usageLimitAgent(s, now);
}

const DAY_MS = 86_400_000;
/** Why an Agent stands in the list by itself, if it does. `true`: it is under way or pinned, or has a task that is open, also one that
 *  waits. "lately": it only did something within the last day, and a crowded folder keeps just the last of those (`standing`).
 *  Finished and never opened is no reason: most Agents were started by the assistant, and it has told what came of them. */
export type Sight = boolean | "lately";
export const inSight = (s: Session, pins: AgentPins, now: number, away = false): Sight =>
  underWay(s, now, away) || Boolean(s.todo) || pins.sessions.includes(agentKey(s)) || (now - Date.parse(s.updated_at ?? "") < DAY_MS && "lately");

/** A folder with more than CROWD in sight hides who is at work: of those there only "lately" it shows the KEPT that did something
 *  last. */
const CROWD = 12, KEPT = 6;

/** The Agents (`agentKey`) that stand in the list: everybody with a reason to, but for those a crowded folder has no room for.
 *  `before`: who stood there. While somebody is at the list nobody goes (`watched`), and one that is on the screen under an opened
 *  line (`unfolded`) stays under the pointer. */
export function standing(sessions: readonly Session[], before: ReadonlySet<string>, reason: (s: Session) => Sight, watched: boolean, unfolded: (s: Session) => boolean): ReadonlySet<string> {
  const why = new Map(sessions.map((s) => [s, reason(s)])), out = noRoom(sessions, why, before, watched);
  const now = new Set<string>();
  for (const s of sessions) {
    const key = agentKey(s), stands = Boolean(why.get(s)) && !out.has(s);
    if (before.has(key) ? watched || stands : stands && !unfolded(s)) now.add(key);
  }
  return now.size === before.size && [...now].every((key) => before.has(key)) ? before : now;
}

/** Those a folder leaves out. Of its Agents that are there only "lately", a crowded one shows the KEPT that did something last. And
 *  while somebody is at the list (`watched`), none of them comes into a folder that already stands there, or rows would move under
 *  the pointer. */
function noRoom(sessions: readonly Session[], why: ReadonlyMap<Session, Sight>, before: ReadonlySet<string>, watched: boolean): ReadonlySet<Session> {
  const keyOf = projectKeys(sessions), folders = new Map<string, Session[]>(), out = new Set<Session>();
  for (const s of sessions) {
    const key = keyOf(s), folder = folders.get(key);
    if (folder) folder.push(s); else folders.set(key, [s]);
  }
  for (const folder of folders.values()) {
    const seen = folder.filter((s) => why.get(s));
    const crowded = seen.length > CROWD, lookedAt = watched && folder.some((s) => before.has(agentKey(s)));
    if (!crowded && !lookedAt) continue;
    // what was at work on a computer out of reach is not a thing of the past: one that only blinks moves nothing
    const lately = seen.filter((s) => why.get(s) === "lately" && !atWork(s)).sort((a, b) => Date.parse(b.updated_at ?? "") - Date.parse(a.updated_at ?? "") || byName(a, b));
    if (crowded) for (const s of lately.slice(KEPT)) out.add(s);
    if (lookedAt) for (const s of lately) if (!before.has(agentKey(s))) out.add(s);
  }
  return out;
}

export interface AgentProject {
  key: string;
  /** "" for those in no folder. */
  name: string;
  /** The folder it is in, where another one on its computer has its name; else "". */
  above: string;
  /** The computer its Agents are on. */
  machine: string;
  /** Pinned ones first, then the one started last. */
  rows: Session[];
  /** Its Agents out of sight, in the same order. */
  earlier: Session[];
}

export interface AgentComputer {
  id: string;
  /** Its projects with somebody in sight, and those with nobody. */
  projects: AgentProject[];
  old: AgentProject[];
}

/** "v2" before "v10". One for all of them: `localeCompare` with options makes one for each comparison, and a push compares thousands. */
const names = new Intl.Collator(undefined, { numeric: true });
/** By name, so that Agents sent out together, maybe in the same moment, always stand in one order. */
export const byName = (a: Session, b: Session) => names.compare(a.title ?? "", b.title ?? "") || agentKey(a).localeCompare(agentKey(b));

/** The computers, and on each its projects. Both keep their place whoever works there, so that a heading is found where it was: the
 *  computers in the hub's order (`order`; one it does not name yet, as its first Agent comes), the projects by name, and last those in
 *  no folder. `keyOf`: projectKeys of all of them. `shown`: who stands in the list. */
export function agentComputers(sessions: readonly Session[], keyOf: (s: Session) => string, shown: ReadonlySet<string>, pins: AgentPins, order: readonly string[] = []): AgentComputer[] {
  const computers = new Map<string, AgentComputer>(), all = new Map<string, AgentProject>();
  for (const { machine_id: id } of sessions) if (!computers.has(id)) computers.set(id, { id, projects: [], old: [] });
  for (const { s } of sessions.map((s) => ({ s, at: placedAt(s).started })).sort((a, b) => b.at - a.at || byName(a.s, b.s))) {
    const key = keyOf(s);
    let project = all.get(key);
    if (!project) all.set(key, project = { key, name: projectName(s), above: "", machine: s.machine_id, rows: [], earlier: [] });
    if (!project.above && placedAt(s).folder) project.above = folderAbove(projectFolder(s));
    (shown.has(agentKey(s)) ? project.rows : project.earlier).push(s);
  }
  const list = [...all.values()], pinned = (s: Session) => { const i = pins.sessions.indexOf(agentKey(s)); return i < 0 ? pins.sessions.length : i; };
  for (const p of list) if (!list.some((o) => o !== p && o.machine === p.machine && o.name === p.name)) p.above = "";
  list.sort((a, b) => Number(!a.name) - Number(!b.name) || names.compare(a.name, b.name) || a.above.localeCompare(b.above) || a.key.localeCompare(b.key));
  for (const project of list) {
    if (pins.sessions.length) project.rows.sort((a, b) => pinned(a) - pinned(b)); // the sort is stable
    const { projects, old } = computers.get(project.machine)!;
    (project.rows.length ? projects : old).push(project);
  }
  const rank = new Map(order.map((id, i) => [id, i])), at = ({ id }: AgentComputer) => rank.get(id) ?? order.length;
  return [...computers.values()].sort((a, b) => at(a) - at(b));
}
