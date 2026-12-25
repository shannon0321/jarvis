import { describe, expect, it } from "vitest";
import { repositoryOfTree } from "./format";
import { inMadeUpFolder, placeOf, placePaths, placeWords, projectName } from "./session-place";

const ID = "3b6a20ef2c36e4d1";

describe("where an Agent works, in words", () => {
  it("is its computer, its project and its branch", () => {
    expect(placeWords({ cwd: "/home/u/app/web", repo_root: "/home/u/app", branch: "feat/marks" }, "Dev box")).toBe("Dev box · app · feat/marks");
    expect(placeWords({ cwd: "C:\\work\\app" }, "Laptop")).toBe("Laptop · app");
    expect(placeWords({ cwd: "" }, "Laptop")).toBe("Laptop");
    expect(placeOf({ cwd: "/home/u/app", branch: "main" }, "Laptop")).toEqual({ computer: "Laptop", directory: "app", branch: "main" });
  });

  it("has its whole paths too: the project's, and that of the worktree or the folder in it", () => {
    expect(placePaths({ cwd: "/home/u/src/app" })).toEqual(["~/src/app"]);
    expect(placePaths({ cwd: "/home/u/.herdr/worktrees/app/fix-login", repo_root: "/home/u/src/app" })).toEqual(["~/src/app", "~/.herdr/worktrees/app/fix-login"]);
    expect(placePaths({ cwd: "" })).toEqual([]);
  });

  it("is the computer alone in Persona's own folder, where the main conversation works", () => {
    for (const cwd of ["/home/u/.persona/assistant", "/home/u/.persona", "C:\\Users\\u\\.persona\\assistant"]) expect(placeWords({ cwd }, "Laptop")).toBe("Laptop");
    expect(placeWords({ cwd: "/home/u/persona" }, "Laptop")).toBe("Laptop · persona");
  });

  it("never is a folder made up for a worktree: the project stands for it, where git no longer says which it is too", () => {
    for (const cwd of [`/home/u/.herdr/worktrees/app/task-todo-${ID}`, `/home/u/.herdr/worktrees/app/task-1/web/src`, `/home/u/projects/.worktrees/app/task-todo-${ID}`, "/home/u/projects/.worktrees/app/fix-login/",
      "/home/u/app/.worktrees/fix-login", "/home/u/app/.claude/worktrees/calm-river", "/home/u/app/.claude/worktrees/calm-river/web"]) {
      expect(placeWords({ cwd, repo_root: "/home/u/app" }, "Dev box")).toBe("Dev box · app");
      expect([cwd, placeWords({ cwd }, "Dev box")]).toEqual([cwd, "Dev box · app"]);
    }
    for (const cwd of ["/home/u/app", "/home/u/worktrees/app"]) expect(repositoryOfTree(cwd)).toBeUndefined();
  });

  it("is the owner's own folder as it stands, unless it or its workspace was made up", () => {
    const tree = `/home/u/.herdr/worktrees/app/task-todo-${ID}`;
    expect([{ cwd: tree }, { cwd: `${tree}/web` }, { cwd: "/tmp", workspace_cwd: tree }].map(inMadeUpFolder)).toEqual([true, true, true]);
    expect([{ cwd: "/home/u/app/web", repo_root: "/home/u/app" }, { cwd: "/home/u" }, { cwd: "" }].map(inMadeUpFolder)).toEqual([false, false, false]);
  });

  it("is a word for a home folder, and a home kept in git is no project of what is in it", () => {
    expect(projectName({ cwd: "/home/u", repo_root: "/home/u" })).toBe("主目录");
    expect(projectName({ cwd: "/home/u/notes", repo_root: "/home/u" })).toBe("notes");
    expect(projectName({ cwd: "/link/notes", workspace_cwd: "/data/notes" })).toBe("notes");
  });

  it("leaves out a branch that is only an id, or none", () => {
    for (const branch of [`task/todo_${ID}`, `task-todo-${ID}`, ID, "HEAD", " ", undefined]) {
      expect(placeWords({ cwd: "/home/u/app", branch }, "Dev box")).toBe("Dev box · app");
    }
    // a word is a name, however long
    for (const branch of ["task/leap3-message-box", "main", "release-20261224"]) {
      expect(placeWords({ cwd: "/home/u/app", branch }, "Dev box")).toBe(`Dev box · app · ${branch}`);
    }
  });
});
