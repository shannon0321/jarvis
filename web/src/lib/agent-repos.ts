import { pathSlashes } from "./format";
import type { Session } from "./types";
import { type HostWorkspace } from "./workspace-catalog";
import { sessionHost } from "./agent-groups";
import { directoryKey } from "./workspace-directory";

// The layouts a working tree commonly lives in (herdr, Claude Code, a home-level collection): the parts before the
// last one name the repository, everything from there on is the tree.
const WORKTREE_SEGMENTS = [["/.worktrees/"], ["/.claude/worktrees/"], ["/.herdr/worktrees/"]];

const trimmed = (value?: string) => {
  const path = pathSlashes(value ?? "");
  if (/^[a-z]:\/+$/i.test(path)) return `${path.slice(0, 2)}/`;
  return path.replace(/\/+$/, "") || (path.startsWith("/") ? "/" : "");
};
// Keep display spelling, but compare Windows directory identities without case or separator differences.
const pathKey = (value?: string) => {
  const path = trimmed(value);
  return /^(?:[a-z]:\/|\/\/)/i.test(path) ? path.toLowerCase() : path;
};
const withinPath = (path: string, root: string) => path === root || path.startsWith(root.endsWith("/") ? root : `${root}/`);

/** How many folders below the top of its Git working tree a session runs, when the node says. The top is its reported
 *  tree, else the main checkout for a cwd inside repo_root, else the cwd itself (0: a linked tree kept outside the
 *  repository, such as a desktop app's worktree folder). Git reports physical paths, so this counts from the
 *  node-verified physical cwd when there is one; a count, unlike a path, also holds for the cwd as given when a
 *  symlinked folder leads to it. Undefined without Git metadata. */
function gitTreeDepth(s: Pick<Session, "repo_root" | "worktree" | "cwd" | "workspace_cwd">): number | undefined {
  const tree = catalogPath(s.worktree) || catalogPath(s.repo_root);
  if (!tree) return undefined;
  const cwd = catalogPath(s.workspace_cwd) || catalogPath(s.cwd);
  return cwd && within(cwd, tree) ? depthOf(cwd) - depthOf(tree) : 0;
}

/** Exact runtime placement always wins. Directory inference is allowed only for an unbound Agent and a unique
 *  deepest containing directory, inside its Git working tree when the node reports one: a folder above that tree (the
 *  home folder, a folder of repositories) holds it on disk but is not where it works. Host-owned bindings never fall
 *  through to a different runtime at the same path. */
export function sessionWorkspace(s: Session, catalog: readonly HostWorkspace[], manager?: string): HostWorkspace | undefined {
  if (manager && s.manager && s.manager !== manager) return undefined;
  let local = catalog.filter((w) => w.machine_id === s.machine_id);
  const host = s.space_kind || s.host || sessionHost(s);
  const bound = s.workspace_id || s.space_id;
  let inferredProjectRoot: string | undefined;
  if (bound) {
    const exact = local.filter((w) => w.source_id === bound && (!host || w.source === host));
    if (exact.length === 1) return exact[0];
    if (exact.length > 1) {
      // An explicit desktop project may own several roots. Only those roots can resolve its current directory or Git root.
      return host === "codex_app" ? directoryWorkspace([s.cwd, s.workspace_cwd, s.repo_root], exact, true) : undefined;
    }
    // Desktop project ids describe an editor project, not a terminal workspace binding.
    if (s.workspace_id || host !== "codex_app") return undefined;
    const directoryPrefix = "codex-project:";
    const directoryRoot = bound.startsWith(directoryPrefix) ? bound.slice(directoryPrefix.length) : "";
    if (directoryKey(directoryRoot) !== null) inferredProjectRoot = directoryRoot;
    // An unavailable saved project may use a generic directory, never another host's workspace at the same path.
    // Older, directory-derived desktop placement has no saved identity and can still resolve a unique matching project.
    if (!inferredProjectRoot) local = local.filter((w) => w.source === "directory");
  }
  if (["herdr", "botmux"].includes(host)) return undefined;
  const depth = gitTreeDepth(s);
  return directoryWorkspace([s.cwd, s.workspace_cwd, inferredProjectRoot], local, false, [depth, depth, depth === undefined ? undefined : 0]);
}
function directoryWorkspace(paths: readonly (string | undefined)[], workspaces: readonly HostWorkspace[], boundProject = false, depths?: readonly (number | undefined)[]): HostWorkspace | undefined {
  for (const [index, raw] of paths.entries()) {
    const cwd = catalogPath(raw);
    if (!cwd) continue;
    const depth = depths?.[index];
    const candidates = workspaces.filter((w) => {
      const path = catalogPath(w.cwd);
      if (!path || !within(cwd, path)) return false;
      if (boundProject) return true;
      if (depth !== undefined && depthOf(cwd) - depthOf(path) > depth) return false;
      const below = cwd === path ? "" : cwd.slice(path.length + (path.endsWith("/") ? 0 : 1));
      return !WORKTREE_SEGMENTS.some(([marker]) => below.startsWith(marker.slice(1)));
    });
    const length = Math.max(0, ...candidates.map((w) => catalogPath(w.cwd).length));
    const deepest = candidates.filter((w) => catalogPath(w.cwd).length === length);
    if (deepest.length === 1) return deepest[0];
    if (deepest.length > 1) return undefined;
  }
  return undefined;
}

const catalogPath = (value?: string) => directoryKey(value ?? "") ?? pathKey(value);
/** Whether `path` is `dir` or below it, both already normalized by catalogPath. */
const within = withinPath;
/** How many folders deep a path normalized by catalogPath is: 0 at the root. */
const depthOf = (path: string) => (path === "/" ? 0 : path.split("/").length - 1);
