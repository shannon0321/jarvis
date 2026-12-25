// New agent's folder step without drawing it: Recent's folders, the crumbs of the folder browsed, the filter.
import { describe, expect, it } from "vitest";
import { folderCrumbs, fullPath, matchFolders, recentFolders, sameFolder, sessionFolders, startFolder } from "./new-agent-folders";
import type { Session } from "./types";

const session = (cwd: string, at: string, over: Partial<Session> = {}) =>
  ({ cwd, activity_at: at, ...over }) as Session;
// where the assistant puts the Agents it starts: a worktree each, named after a task
const TREE = "/home/me/.herdr/worktrees/app/task-todo-3b6a20ef2c364344";

describe("sessionFolders", () => {
  it("is each folder the sessions ran in once, the latest first, by the computer's own path rules", () => {
    expect(sessionFolders([
      session("/srv/app", "2026-11-28T10:00:00Z"),
      session("/srv/site", "2026-11-30T09:00:00Z"),
      session("/srv/app/", "2026-11-30T08:00:00Z"), // the same folder with a trailing slash: its newer time wins
      session("C:\\Work\\Tool", "2026-11-29T08:00:00Z"),
      session("c:/work/tool", "2026-11-27T08:00:00Z"), // the same Windows folder in another case and separator
    ])).toEqual([
      { path: "/srv/site", name: "site", at: "2026-11-30T09:00:00Z" },
      { path: "/srv/app/", name: "app", at: "2026-11-30T08:00:00Z" },
      { path: "C:\\Work\\Tool", name: "Tool", at: "2026-11-29T08:00:00Z" },
    ]);
  });

  it("leaves out the assistant's conversations, Persona's own state folders and paths that name no folder", () => {
    expect(sessionFolders([
      session("/home/me/.persona/assistant", "2026-11-30T09:00:00Z"),
      session("/srv/removed", "2026-11-30T09:00:00Z", { deleted: true }),
      session("/srv/archived", "2026-11-30T09:00:00Z", { archived: true }),
      session("/srv/team", "2026-11-30T09:00:00Z", { assistant: true }),
      session("relative/place", "2026-11-30T09:00:00Z"),
      session("", "2026-11-30T09:00:00Z"),
      session("/srv/kept", "", { updated_at: "2026-11-30T07:00:00Z" }),
    ])).toEqual([{ path: "/srv/kept", name: "kept", at: "2026-11-30T07:00:00Z" }]);
  });

  it("is the project once for all the worktrees Agents work on it in, and nothing for one git has forgotten", () => {
    expect(sessionFolders([
      session(TREE, "2026-11-30T09:00:00Z", { repo_root: "/srv/app" }),
      session("/srv/app/web/src", "2026-11-28T10:00:00Z", { repo_root: "/srv/app" }),
      session("/home/me/.herdr/worktrees/site/task-1", "2026-11-30T10:00:00Z"), // deleted since: git says nothing of it
      session("/home/me", "2026-11-27T10:00:00Z", { repo_root: "/home/me" }),
      session("/home/me/notes", "2026-11-26T10:00:00Z", { repo_root: "/home/me" }), // a home kept in git is no project of its folders
    ])).toEqual([
      { path: "/srv/app", name: "app", at: "2026-11-30T09:00:00Z" },
      { path: "/home/me", name: "主目录", at: "2026-11-27T10:00:00Z" },
      { path: "/home/me/notes", name: "notes", at: "2026-11-26T10:00:00Z" },
    ]);
  });

  it("keeps as many as the computer lists itself", () => {
    const many = Array.from({ length: 20 }, (_, i) => session(`/srv/p${i}`, `2026-11-${String(10 + i).padStart(2, "0")}T00:00:00Z`));
    expect(sessionFolders(many)).toHaveLength(15);
  });
});

describe("recentFolders", () => {
  const fromSessions = [{ path: "/srv/site", name: "site", at: "2026-11-30T09:00:00Z" }];
  it("is the sessions' until the computer answers, then the computer's own list", () => {
    expect(recentFolders(undefined, fromSessions)).toBe(fromSessions);
    expect(recentFolders([], fromSessions)).toEqual([]); // an answer with none is none
    expect(recentFolders([
      { path: "/srv/app", name: "app", last_used: "2026-11-30T10:00:00Z" },
      { path: "/srv/running", last_used: "0001-01-01T00:00:00Z" }, // a running agent with no transcript yet
    ], fromSessions)).toEqual([
      { path: "/srv/app", name: "app", at: "2026-11-30T10:00:00Z" },
      { path: "/srv/running", name: "running", at: "" },
    ]);
  });
});

describe("recentFolders, where the computer lists worktrees", () => {
  it("has the projects they are of in their place, each once, and no worktree", () => {
    const projects = [{ path: "/srv/app", name: "app", at: "2026-11-30T09:00:00Z" }, { path: "/srv/site/", name: "site", at: "2026-11-29T09:00:00Z" }];
    expect(recentFolders([{ path: TREE, last_used: "2026-11-30T09:00:00Z" }, { path: "/srv/notes", last_used: "2026-11-29T12:00:00Z" }, { path: "/srv/site", last_used: "2026-11-29T09:00:00Z" }], projects))
      .toEqual([projects[0], { path: "/srv/notes", name: "notes", at: "2026-11-29T12:00:00Z" }, { path: "/srv/site", name: "site", at: "2026-11-29T09:00:00Z" }]);
  });
});

describe("startFolder", () => {
  const sessions = [session("/srv/site", "2026-11-28T09:00:00Z"), session(TREE, "2026-11-30T09:00:00Z", { repo_root: "/srv/app" })];
  it("is where the last one started, else the project worked in last, else home; never a worktree", () => {
    expect(startFolder(" /srv/other ", sessions, "/home/me")).toBe("/srv/other");
    expect(startFolder(TREE, sessions, "/home/me")).toBe("/srv/app");
    expect(startFolder(null, sessions, "/home/me")).toBe("/srv/app");
    expect(startFolder(null, [], " /home/me ")).toBe("/home/me");
    expect(startFolder(null, [])).toBe("");
  });
});

describe("folderCrumbs", () => {
  it("starts at home for a folder in it", () => {
    expect(folderCrumbs("/home/me/code/app", "/home/me")).toEqual([
      { path: "/home/me", label: "~", home: true },
      { path: "/home/me/code", label: "code" },
      { path: "/home/me/code/app", label: "app" },
    ]);
    expect(folderCrumbs("/home/me/", "/home/me")).toEqual([{ path: "/home/me", label: "~", home: true }]);
  });

  it("starts at the root for one outside home, or when home is not known", () => {
    expect(folderCrumbs("/srv/work", "/home/me")).toEqual([
      { path: "/", label: "/" },
      { path: "/srv", label: "srv" },
      { path: "/srv/work", label: "work" },
    ]);
    expect(folderCrumbs("/home/meow/x", "/home/me")[0]).toEqual({ path: "/", label: "/" }); // a prefix is not a parent
    expect(folderCrumbs("/srv", "")).toEqual([{ path: "/", label: "/" }, { path: "/srv", label: "srv" }]);
    expect(folderCrumbs("/", "/home/me")).toEqual([{ path: "/", label: "/" }]);
  });

  it("joins a Windows path with its own separator, home in any case", () => {
    expect(folderCrumbs("C:\\Users\\Me\\code", "c:\\users\\me")).toEqual([
      { path: "c:\\users\\me", label: "~", home: true },
      { path: "c:\\users\\me\\code", label: "code" },
    ]);
    expect(folderCrumbs("D:\\data\\logs", "C:\\Users\\Me")).toEqual([
      { path: "D:\\", label: "D:\\" },
      { path: "D:\\data", label: "data" },
      { path: "D:\\data\\logs", label: "logs" },
    ]);
    expect(folderCrumbs("\\\\nas\\share\\team", "")).toEqual([
      { path: "\\\\nas\\share\\", label: "\\\\nas\\share\\" },
      { path: "\\\\nas\\share\\team", label: "team" },
    ]);
  });

  it("has none for no folder", () => {
    expect(folderCrumbs("  ", "/home/me")).toEqual([]);
  });
});

describe("matchFolders", () => {
  const rows = [
    { name: "web-app", path: "/srv/web-app" },
    { name: "Api", path: "/srv/api" },
    { name: "notes", path: "/srv/api-notes" },
    { name: "apps", path: "/srv/apps" },
  ];
  it("keeps the names holding the words, those starting with them first, ignoring case", () => {
    expect(matchFolders(rows, " AP ").map((r) => r.name)).toEqual(["Api", "apps", "web-app"]);
    expect(matchFolders(rows, "").map((r) => r.name)).toEqual(["web-app", "Api", "notes", "apps"]);
  });
  it("looks in the paths too when asked", () => {
    expect(matchFolders(rows, "api-n").map((r) => r.name)).toEqual([]);
    expect(matchFolders(rows, "api-n", true).map((r) => r.name)).toEqual(["notes"]);
  });
});

describe("sameFolder", () => {
  it("compares by the computer's rules", () => {
    expect(sameFolder("/srv/app/", "/srv/app")).toBe(true);
    expect(sameFolder("C:\\Work", "c:/work")).toBe(true);
    expect(sameFolder("/srv/App", "/srv/app")).toBe(false);
    expect(sameFolder("relative", "relative")).toBe(false);
  });
});

describe("fullPath", () => {
  it("is a path that names one folder: absolute, a drive, a share, or from home", () => {
    for (const p of ["/srv/app", " /srv/app ", "C:\\Work", "d:/data", "\\\\nas\\share\\team", "~", "~/code", "~\\code"]) expect(fullPath(p)).toBe(true);
    for (const p of ["", "app", "code/app", "~code", "./app", "C:relative"]) expect(fullPath(p)).toBe(false);
  });
});
