// New agent in the Codex App (#5726): the same rules as iOS's DesktopStartTests.
import { describe, expect, it } from "vitest";
import { desktopLauncherSource, isCodexChatFolder, newFolderPath, projectsFolder, startsInDesktopApp } from "./desktop-start";
import type { Session } from "./types";

const row = (cwd: string, agent = "codex", agent_surface: string | undefined = "desktop"): Session =>
  ({ machine_id: "mac", session_id: cwd, title: "", cwd, status: "idle", agent, agent_surface }) as Session;

describe("startsInDesktopApp", () => {
  it("is the launcher by its source", () => {
    expect(startsInDesktopApp({ source: "codex_app" })).toBe(true);
    expect(startsInDesktopApp({ source: "claude_desktop" })).toBe(false); // an older computer's Claude desktop launcher
    expect(startsInDesktopApp({ source: "runtime" })).toBe(false);
    expect(startsInDesktopApp({})).toBe(false);
    expect(startsInDesktopApp(undefined)).toBe(false);
  });

  it("knows the Codex App launcher a preset names", () => {
    expect(desktopLauncherSource("codex-app")).toBe("codex_app");
    expect(desktopLauncherSource("claude-desktop")).toBeUndefined();
    expect(desktopLauncherSource(undefined)).toBeUndefined();
  });
});

describe("projectsFolder", () => {
  it("is the folder holding most of the Codex App's sessions' folders", () => {
    const list = [row("/Users/me/code/a"), row("/Users/me/code/b"), row("/Users/me/notes/c")];
    expect(projectsFolder(list, "codex")).toBe("/Users/me/code");
  });
  it("counts the Codex App's desktop sessions only, not the terminal's or another agent's", () => {
    const list = [row("/Users/me/notes/a"), row("/Users/me/code/b", "codex", "cli"), row("/Users/me/code/c", "codex", ""), row("/Users/me/code/d", "claude")];
    expect(projectsFolder(list, "codex")).toBe("/Users/me/notes");
  });
  it("breaks a tie by name", () => {
    expect(projectsFolder([row("/Users/me/zeta/a"), row("/Users/me/alpha/b")], "codex")).toBe("/Users/me/alpha");
  });
  it("leaves out the root and paths that are not absolute", () => {
    expect(projectsFolder([row("/a"), row("relative/b"), row("")], "codex")).toBeUndefined();
  });
  it("counts the Codex App's projects, not its chats in no project", () => {
    const list = [row("/Users/me/Documents/Codex/2026-10-27/pei-z"), row("/Users/me/Documents/Codex/2026-10-28/x"), row("/Users/me/code/app"), row("/Users/me/notes/a", "claude")];
    expect(projectsFolder(list, "codex")).toBe("/Users/me/code");
  });
  it("groups Windows drive and UNC project parents without case or separator differences", () => {
    expect(projectsFolder([row("C:\\Projects\\App"), row("c:/projects/Docs/"), row("D:\\Other\\Notes")], "codex")).toBe("c:/Projects");
    expect(projectsFolder([row("\\\\Server\\Share\\Projects\\App"), row("//server/share/projects/Docs")], "codex")).toBe("//server/share/Projects");
    expect(projectsFolder([row("C:\\"), row("C:\\App"), row("\\\\Server\\Share"), row("\\\\Server\\Share\\App")], "codex")).toBeUndefined();
  });
  it("keeps Windows scratch chats out of the projects folder regardless of path case", () => {
    expect(projectsFolder([row("C:\\Users\\User\\documents\\codex\\2026-10-27\\chat"), row("C:\\Projects\\App")], "codex")).toBe("c:/Projects");
  });
});

describe("isCodexChatFolder", () => {
  it("is <home>/Documents/Codex/<date>/<name>", () => {
    expect(isCodexChatFolder("/Users/me/Documents/Codex/2026-10-27/pei-z")).toBe(true);
    expect(isCodexChatFolder("C:\\Users\\me\\Documents\\Codex\\2026-10-27\\pei-z")).toBe(true);
    expect(isCodexChatFolder("/Users/me/Documents/Codex/notes/pei-z")).toBe(false);
    expect(isCodexChatFolder("/Codex/2026-10-27/x")).toBe(false);
  });
});

describe("newFolderPath", () => {
  it("is one folder's name in the folder browsed", () => {
    expect(newFolderPath(" web ", "/Users/me/code")).toBe("/Users/me/code/web");
    expect(newFolderPath("web", "/Users/me/code/")).toBe("/Users/me/code/web");
  });
  it("refuses what is not one name", () => {
    for (const bad of ["", "  ", ".", "..", "a/b"]) expect(newFolderPath(bad, "/Users/me/code")).toBeUndefined();
    expect(newFolderPath("web", "relative")).toBeUndefined();
  });
  it("creates paths in Windows drive roots and UNC shares", () => {
    expect(newFolderPath(" web ", "C:\\Projects\\")).toBe("c:/Projects/web");
    expect(newFolderPath("web", "C:\\")).toBe("c:/web");
    expect(newFolderPath("web", "\\\\Server\\Share\\Projects")).toBe("//server/share/Projects/web");
    expect(newFolderPath("web", "\\\\Server\\Share")).toBe("//server/share/web");
  });
  it("refuses Windows separators and reserved names without changing POSIX names", () => {
    for (const bad of ["..\\escape", "a\\b", "a:b", "con", "NUL.txt", "COM1", "name.", "a?b", "a\0b"]) expect(newFolderPath(bad, "C:\\Projects")).toBeUndefined();
    expect(newFolderPath("a\\b", "/projects")).toBe("/projects/a\\b");
    expect(newFolderPath("con", "/projects")).toBe("/projects/con");
  });
});
