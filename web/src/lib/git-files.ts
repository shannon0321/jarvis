// What the Git panel and the file tree say of a changed file: its letter, its place against the index and the upstream,
// and a whole diff cut into its files. Pure, and loaded with those panels.
import { below, type GitCommit, type GitFile } from "./files";

export interface GitStatus {
  is_repo: boolean;
  root?: string;
  branch?: string;
  head?: GitCommit;
  upstream?: string;
  ahead?: number;
  behind?: number;
  files: GitFile[];
  stashes?: number;
  commits: GitCommit[];
  /** The upstream was deleted on the remote: ahead / behind are 0 and mean nothing, a push publishes the branch again. */
  gone?: boolean;
}

const isUntracked = (f: GitFile) => f.index === "?";
const isConflicted = (f: GitFile) => f.index === "U" || f.worktree === "U";
export const isStaged = (f: GitFile) => !isUntracked(f) && f.index !== ".";
export const hasUnstaged = (f: GitFile) => !isUntracked(f) && f.worktree !== ".";

/** The one letter in the change list: untracked U, conflict !, then the staged change, then the working tree's. */
export function gitLetter(f: GitFile): string {
  if (isUntracked(f)) return "U";
  if (isConflicted(f)) return "!";
  return f.index !== "." ? f.index : f.worktree;
}

/** The letter of a file, or for a folder the letter of the first change inside it; null when unchanged. */
export function gitMark(status: GitStatus | null | undefined, full: string, dir: boolean): string | null {
  if (!status?.is_repo || !status.root || !status.files.length) return null;
  const rel = below(status.root, full);
  if (!rel || !rel.length) return null;
  const r = rel.join("/");
  const f = dir ? status.files.find((x) => x.path.startsWith(r + "/")) : status.files.find((x) => x.path === r);
  return f ? gitLetter(f) : null;
}

/** "↑2 ↓1": commits ahead of and behind the upstream, "" when level (or not a repository). */
export function aheadBehind(status: GitStatus | null | undefined): string {
  if (!status?.is_repo) return "";
  const parts: string[] = [];
  if ((status.ahead ?? 0) > 0) parts.push(`↑${status.ahead}`);
  if ((status.behind ?? 0) > 0) parts.push(`↓${status.behind}`);
  return parts.join(" ");
}

/** Branch / tag names pointing at a commit ("HEAD -> main, origin/main" → ["main", "origin/main"]). */
export function refNames(refs?: string): string[] {
  return (refs ?? "")
    .split(",")
    .map((r) => r.trim())
    .map((r) => (r.startsWith("HEAD -> ") ? r.slice(8) : r))
    .filter((r) => r && r !== "HEAD");
}

export function diffTotals(files: GitFile[]): { added: number; deleted: number } {
  return files.reduce((t, f) => ({ added: t.added + (f.added || 0), deleted: t.deleted + (f.deleted || 0) }), { added: 0, deleted: 0 });
}

/** Git C-quotes special path bytes even with core.quotepath off (node gitCmd / gitQuote). */
function unquoteGitPath(path: string): string | null {
  const escapes: Record<string, number> = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13, '"': 34, "\\": 92 };
  const bytes: number[] = [];
  for (const token of path.match(/\\(?:[0-7]{1,3}|.)|[^\\]+/g) ?? []) {
    if (!token.startsWith("\\")) bytes.push(...new TextEncoder().encode(token));
    else {
      const byte = /^[0-7]/.test(token[1]) ? parseInt(token.slice(1), 8) : escapes[token[1]];
      if (byte === undefined || byte > 255) return null;
      bytes.push(byte);
    }
  }
  return new TextDecoder("utf-8", { ignoreBOM: true }).decode(new Uint8Array(bytes));
}

/** A multi-file diff (git show) cut into one diff per file, keyed by the new path. */
export function splitDiff(diff: string): Record<string, string> {
  const res: Record<string, string> = {};
  let path: string | null = null;
  let buf: string[] = [];
  const flush = () => {
    if (path !== null) res[path] = buf.join("\n");
  };
  for (const line of diff.split("\n")) {
    if (line.startsWith("diff --git ")) {
      flush();
      buf = [];
      // The -z file list uses raw paths; the diff headers may quote the same names.
      const quoted = / "b\/((?:[^"\\]|\\.)*)"$/.exec(line);
      const i = line.lastIndexOf(" b/");
      path = quoted ? unquoteGitPath(quoted[1]) : i >= 0 ? line.slice(i + 3) : null;
    }
    buf.push(line);
  }
  flush();
  return res;
}
