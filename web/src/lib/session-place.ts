// Where an Agent works, in words its owner knows: its project and its branch. A project is a repository, wherever it is checked
// out, else a folder. An Agent in a worktree runs in a folder made up for it, on a branch named after its task's id. Neither says
// anything, so its project stands for the folder and such a branch is left out.
import { t } from "../i18n";
import { baseName, pathSlashes, repositoryOfTree, shortPath } from "./format";
import type { Session } from "./types";

/** `task/todo_3b6a20ef2c36e4d1`: only an id. */
const ID_BRANCH = /(?:^|[/_-])[0-9a-f]{12,}$/i;

type Placed = Pick<Session, "repo_root" | "workspace_cwd" | "cwd">;

/** The folder of the project an Agent works in: its repository, else its own folder; "" where there is none. A home kept in git
 *  is a repository nobody works in. */
export const projectFolder = (s: Placed) => (shortPath(s.repo_root) !== "~" && s.repo_root) || s.workspace_cwd || s.cwd || "";

/** What a folder is called where projects are named. */
export const folderName = (path: string) => shortPath(path) === "~" ? t("newagent.home_folder") : baseName(path);

/** What tells a folder from another of its name: the folder it is in ("" for one that is in none). */
export const folderAbove = (path: string) => folderName(pathSlashes(path).replace(/\/+$/, "").replace(/\/[^/]*$/, ""));

/** Whether the folder an Agent works in, or its workspace, was made up for it: a worktree, which a task's id names. There its project says
 *  where it is; a folder of the owner's says so itself. */
export const inMadeUpFolder = (s: Placed) => [s.cwd, s.workspace_cwd].some((path) => path && repositoryOfTree(path) !== undefined);

/** What the project an Agent works in is called; "" where it works in no folder. */
export function projectName(s: Placed): string {
  const folder = projectFolder(s);
  return repositoryOfTree(folder) ?? folderName(folder);
}

function branchOf({ branch }: Pick<Session, "branch">): string {
  const name = branch?.trim() ?? "";
  return name === "HEAD" || ID_BRANCH.test(name) ? "" : name;
}

/** Persona's own folder, where the main conversation works unless it is given another: no project of its owner's. */
const OWN_FOLDER = /[/\\]\.persona(?:[/\\]|$)/;

/** The computer, the project's directory and the branch; "" for what there is nothing to say of. */
export const placeOf = (s: Placed & Pick<Session, "branch">, computer: string) =>
  ({ computer, directory: OWN_FOLDER.test(projectFolder(s)) ? "" : projectName(s), branch: branchOf(s) });

/** The same in one line: "computer · project · branch". */
export const placeWords = (s: Placed & Pick<Session, "branch">, computer: string) => Object.values(placeOf(s, computer)).filter(Boolean).join(" · ");

/** Its whole paths, home as "~": the project's directory, and the folder it works in where that is another one (a worktree). */
export const placePaths = (s: Placed) => [...new Set([projectFolder(s), s.cwd].map(shortPath))].filter(Boolean);
