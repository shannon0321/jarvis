// New agent's folder step (views/NewAgentFolder.tsx), the parts that are not drawn: the recent projects of one computer,
// the crumbs of the folder being browsed, and the filter over the rows shown.
import { repositoryOfTree } from "./format";
import { folderName, projectFolder } from "./session-place";
import type { Session } from "./types";
import { directoryKey } from "./workspace-directory";

/** A folder Recent offers: its path, its name, and when it was last used ("": not known). */
export interface RecentFolder {
  path: string;
  name: string;
  at: string;
}

/** A folder the computer lists in its answer to a listing (proto.RecentDir). */
export interface NodeRecent {
  path: string;
  name?: string;
  last_used?: string;
}

/** As many as the computer itself lists (node recentDirs). */
const MAX_RECENT = 15;

/** Persona's own state (an assistant's folder, a track's) lives under .persona: never a place to start an Agent. */
const stateFolder = (path: string) => /(^|[\\/])\.persona([\\/]|$)/.test(path);

const time = (iso: string) => {
  const at = Date.parse(iso);
  return Number.isFinite(at) ? at : 0;
};

const byUse = (a: RecentFolder, b: RecentFolder) => time(b.at) - time(a.at);

/** The projects the sessions listed for one computer worked in, the latest first, each once: what Recent shows until the
 *  computer answers with its own list. A worktree stands for its repository, and for nothing once git has forgotten which. */
export function sessionFolders(sessions: readonly Pick<Session, "cwd" | "workspace_cwd" | "repo_root" | "assistant" | "activity_at" | "updated_at" | "deleted" | "archived">[]): RecentFolder[] {
  const seen = new Map<string, RecentFolder>();
  for (const s of sessions) {
    const path = projectFolder(s).trim();
    if (!path || s.assistant || s.deleted || s.archived || stateFolder(path) || repositoryOfTree(path)) continue;
    const key = directoryKey(path);
    if (key === null) continue;
    const at = s.activity_at || s.updated_at || "";
    const before = seen.get(key);
    if (!before || time(at) > time(before.at)) seen.set(key, { path, name: folderName(path), at });
  }
  return [...seen.values()].sort(byUse).slice(0, MAX_RECENT);
}

/** Recent as shown: the computer's own list once it has answered (it leaves out folders removed since), else the
 *  sessions'. It lists the worktrees Agents were given too: for those the sessions say which projects they are of.
 *  A running Agent's folder with no transcript yet comes with Go's zero time: no time is said for it. */
export function recentFolders(node: readonly NodeRecent[] | undefined, sessions: RecentFolder[]): RecentFolder[] {
  if (!node) return sessions;
  const own = node.filter((d) => !repositoryOfTree(d.path))
    .map((d) => ({ path: d.path, name: folderName(d.path), at: d.last_used && time(d.last_used) > 86400_000 ? d.last_used : "" }));
  if (own.length === node.length) return own;
  return [...own, ...sessions.filter((s) => !own.some((d) => sameFolder(d.path, s.path)))].sort(byUse).slice(0, MAX_RECENT);
}

/** Where a new Agent starts until somebody says otherwise: where the last one did, else in the project last worked in, else
 *  at home. */
export function startFolder(last: string | null, sessions: Parameters<typeof sessionFolders>[0], home = ""): string {
  const path = last?.trim() ?? "";
  return (repositoryOfTree(path) ? "" : path) || sessionFolders(sessions)[0]?.path || home.trim();
}

/** One step of the folder being browsed: the folder a tap goes to and what it says. `home`: the computer's home
 *  folder, drawn as a house. */
export interface Crumb {
  path: string;
  label: string;
  home?: boolean;
}

/** Where a path starts: "/", a drive ("C:\"), or a Windows share ("\\server\share\"). */
function rootOf(path: string): string {
  const drive = /^[a-z]:[\\/]?/i.exec(path);
  if (drive) return drive[0].length === 2 ? `${drive[0]}\\` : drive[0];
  const share = /^[\\/]{2}[^\\/]+[\\/][^\\/]+[\\/]?/.exec(path);
  return share ? share[0] : "/";
}

/** A path without the separator it may end with (a root keeps its own). */
function trimEnd(path: string): string {
  const root = rootOf(path);
  return path.length > root.length ? path.replace(/[\\/]+$/, "") : path;
}

/** The folder being browsed as crumbs: home first when the folder is in it (or is it), else the root, then one crumb
 *  per folder below, each joined with the separator the path itself uses. */
export function folderCrumbs(path: string, home: string): Crumb[] {
  const target = trimEnd(path.trim());
  if (!target) return [];
  const sep = /^[a-z]:\\|^\\\\/i.test(target) ? "\\" : "/";
  const top = home.trim() ? trimEnd(home.trim()) : "";
  const key = directoryKey(target);
  const homeKey = top ? directoryKey(top) : null;
  const inHome = key !== null && homeKey !== null && homeKey !== "/" && (key === homeKey || key.startsWith(`${homeKey}/`));
  const first: Crumb = inHome ? { path: top, label: "~", home: true } : { path: rootOf(target), label: rootOf(target) };
  const crumbs = [first];
  let at = first.path;
  for (const part of target.slice(first.path.length).split(/[\\/]/).filter(Boolean)) {
    at = /[\\/]$/.test(at) ? at + part : at + sep + part;
    crumbs.push({ path: at, label: part });
  }
  return crumbs;
}

/** The rows whose name holds `query` (with `paths`, or whose path does), ignoring case: those whose name starts with
 *  it first, each group in its own order. */
export function matchFolders<T extends { name: string; path: string }>(rows: readonly T[], query: string, paths = false): T[] {
  const q = query.trim().toLowerCase();
  if (!q) return [...rows];
  const starting: T[] = [];
  const holding: T[] = [];
  for (const row of rows) {
    const name = row.name.toLowerCase();
    if (name.startsWith(q)) starting.push(row);
    else if (name.includes(q) || (paths && row.path.toLowerCase().includes(q))) holding.push(row);
  }
  return [...starting, ...holding];
}

/** The same folder, by the computer's rules (a Windows path in any case, either separator, a trailing one). */
export function sameFolder(a: string, b: string): boolean {
  const ka = directoryKey(a.trim());
  return ka !== null && ka === directoryKey(b.trim());
}

/** A path that names one folder on the computer: absolute (a drive, a share) or from home (~). A bare name only narrows
 *  the rows, and a start never goes to it. */
export function fullPath(text: string): boolean {
  const path = text.trim();
  return directoryKey(path) !== null || /^~([\\/]|$)/.test(path);
}
