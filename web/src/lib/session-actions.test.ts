import { describe, expect, it } from "vitest";
import { canSwitchToBypass, effortTitle, hasEffortOnly, hasModes, isMuted, listedModesOf, LAUNCHER_DEFAULT, modeTitle, renameBody, shownModeOf, SWITCHABLE_MODES, switchableModes, toggleMute } from "./session-actions";
import type { Session } from "./types";

const s = (over: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: "s1", title: "修登录", cwd: "/home/me/app", status: "idle", space_name: "app", slot_id: "p1", slot_name: "login", ...over });
const none = { spaces: [] as string[], sessions: [] as string[], allowed: [] as string[] };

describe("mutes", () => {
  it("mutes and unmutes an agent on its own", () => {
    const on = toggleMute(s(), none);
    expect(on.sessions).toEqual(["mac/s1"]);
    expect(isMuted(s(), on)).toBe(true);
    const off = toggleMute(s(), on);
    expect(off.sessions).toEqual([]);
    expect(isMuted(s(), off)).toBe(false);
  });

  it("lets one agent of a muted space notify again, and mutes it back", () => {
    const space = { ...none, spaces: ["mac/app"] };
    expect(isMuted(s(), space)).toBe(true);
    const allowed = toggleMute(s(), space);
    expect(allowed.allowed).toEqual(["mac/s1"]);
    expect(isMuted(s(), allowed)).toBe(false);
    const back = toggleMute(s(), allowed);
    expect(back.allowed).toEqual([]);
    expect(back.sessions).toEqual([]);
    expect(isMuted(s(), back)).toBe(true);
  });

  it("keeps everything else as it was", () => {
    const m = { spaces: ["mac/other"], sessions: ["mac/s9"], allowed: ["mac/s8"] };
    const on = toggleMute(s(), m);
    expect(on).toEqual({ spaces: ["mac/other"], sessions: ["mac/s9", "mac/s1"], allowed: ["mac/s8"] });
  });
});

describe("modes", () => {
  it("labels the known ones and keeps unknown ids", () => {
    expect(modeTitle("plan")).toBe("计划模式");
    expect(modeTitle("weird")).toBe("weird");
    expect(modeTitle(undefined)).toBe("");
    expect(effortTitle("xhigh")).toBe("极高");
  });

  it("never offers 完全访问 on a running session that can't reach it", () => {
    expect(SWITCHABLE_MODES.some((m) => m.id === "bypassPermissions")).toBe(false);
    expect(switchableModes(false)).toBe(SWITCHABLE_MODES);
    expect(switchableModes(undefined)).toBe(SWITCHABLE_MODES);
    expect(switchableModes(false, "claude", false)).toBe(SWITCHABLE_MODES);
    expect(canSwitchToBypass(s({ permission_mode: "acceptEdits" }))).toBe(false);
  });

  it("offers 完全访问 to an agent whose Claude was started so it can reach it, or is in it now (#1379)", () => {
    expect(canSwitchToBypass(s({ bypass_available: true, permission_mode: "plan" }))).toBe(true);
    expect(canSwitchToBypass(s({ permission_mode: "bypassPermissions" }))).toBe(true);
    const ids = switchableModes(false, "claude", true).map((m) => m.id);
    expect(ids).toEqual(["default", "acceptEdits", "plan", "auto", "bypassPermissions"]);
    expect(switchableModes(false, "claude", true).find((m) => m.id === "bypassPermissions")?.detail).not.toContain("新开");
  });

  it("lets an assistant conversation switch to every mode, 完全访问 included (#2416)", () => {
    const ids = switchableModes(true).map((m) => m.id);
    expect(ids).toEqual(["default", "acceptEdits", "plan", "auto", "bypassPermissions"]);
    expect(switchableModes(false, "agy").map((m) => m.id)).toEqual(ids);
    expect(switchableModes(true).find((m) => m.id === "bypassPermissions")?.detail).not.toContain("新开");
  });

  it("only Claude Code agents have the chips", () => {
    expect(hasModes(s())).toBe(true);
    expect(hasModes(s({ agent: "claude" }))).toBe(true);
    expect(hasModes(s({ agent: "agy", source_kind: "runtime" }))).toBe(true);
    expect(hasModes(s({ agent: "codex" }))).toBe(false);
    expect(hasModes(s({ assistant: true }))).toBe(false);
    expect(hasModes(s({ source_kind: "runtime" }))).toBe(false);
    expect(hasModes(undefined)).toBe(false);
  });

  it("gives no chips to agy or another CLI in a terminal pane, whose mode is their start's", () => {
    // herdr's agy or another CLI's pane: no source_kind. The node refuses session.modes there (it would press shift+tab at
    // a TUI that is not Claude Code's and answer 502), as iOS and Android already hide them.
    for (const agent of ["agy", "cursor"]) {
      expect(hasModes(s({ agent, pane_id: "w1:p2" }))).toBe(false);
      expect(hasModes(s({ agent, pane_id: "w1:p2", permission_mode: "bypassPermissions", capabilities: { read: true, send: true, interrupt: true, approve: true, terminal: true, modes: false } }))).toBe(false);
      expect(listedModesOf(s({ agent, pane_id: "w1:p2", capabilities: { read: true, send: true, terminal: true, modes: false } }))).toBeUndefined();
    }
    // Antigravity's runtime (the companion conversation) keeps them.
    expect(hasModes(s({ agent: "agy", source_kind: "runtime", capabilities: { read: true, send: true, modes: true } }))).toBe(true);
  });

  it("follows the node's modes capability when it gives one (#1843)", () => {
    // a runtime that applies the modes
    expect(hasModes(s({ agent: "claude", source_kind: "runtime", capabilities: { read: true, send: true, modes: true } }))).toBe(true);
    // a row the node says no for (a runtime that did not declare them), whatever its agent
    expect(hasModes(s({ agent: "agy", source_kind: "runtime", capabilities: { read: true, send: true, modes: false } }))).toBe(false);
    // Claude's desktop app or another terminal: messages only
    for (const source_kind of ["claude_desktop", "claude_cli", "claude_bg"]) {
      expect(hasModes(s({ agent: "claude", source_kind, capabilities: { read: true, send: true, modes: false } }))).toBe(false);
    }
    expect(hasModes(s({ assistant: true, capabilities: { modes: true } }))).toBe(false);
    // an older node says nothing: the agent decides, as before
    expect(hasModes(s({ agent: "claude", source_kind: "runtime", capabilities: { read: true, send: true } }))).toBe(false);
    expect(hasModes(s({ agent: "claude", source_kind: "claude_desktop", capabilities: { read: true, send: true } }))).toBe(false);
  });

  it("gives a Codex thread on its app-server the effort alone, among its own levels", () => {
    const live = s({ agent: "codex", source_kind: "codex_app_server", capabilities: { read: true, send: true }, efforts: ["low", "high", "ultra"], effort: "high" });
    expect(hasModes(live)).toBe(false);
    expect(hasEffortOnly(live)).toBe(true);
    // A herdr pane joined on the app-server: no source, the node's levels say it.
    expect(hasEffortOnly(s({ agent: "codex", efforts: ["medium"] }))).toBe(true);
  });

  it("labels native levels and retains the ID of a future level", () => {
    expect(["minimal", "low", "medium", "high", "xhigh", "max", "ultra", "turbo"].map(effortTitle))
      .toEqual(["极低", "低", "中", "高", "极高", "最高", "超强", "turbo"]);
  });

  it("offers no effort where the node lists none or the phone cannot write", () => {
    expect(hasEffortOnly(s({ agent: "codex" }))).toBe(false); // the terminal route, a compatible CLI
    expect(hasEffortOnly(s({ agent: "codex", source_kind: "codex_app_server", capabilities: { read: true }, efforts: ["low"] }))).toBe(false);
    expect(hasEffortOnly(s({ assistant: true, efforts: ["low"] }))).toBe(false);
    expect(hasEffortOnly(s({ efforts: ["low"] }))).toBe(false); // Claude Code has both chips
    expect(hasEffortOnly(undefined)).toBe(false);
  });
});

describe("the mode an agent runs in, where it cannot be switched too", () => {
  it("names a Codex thread's own approval or Full access, and nothing while it reports none", () => {
    expect(shownModeOf(s({ agent: "codex", permission_mode: "bypassPermissions" }))?.id).toBe("bypassPermissions");
    expect(shownModeOf(s({ agent: "codex", permission_mode: "default" }))).toBe(LAUNCHER_DEFAULT);
    expect(shownModeOf(s({ agent: "codex" }))).toBeUndefined();
  });

  it("names Claude Code's and Antigravity's modes in Claude Code's words", () => {
    expect(shownModeOf(s({ agent: "claude", source_kind: "claude_desktop", permission_mode: "default" }))?.title).toBe(modeTitle("default"));
    expect(shownModeOf(s({ permission_mode: "auto" }))?.title).toBe(modeTitle("auto"));
    expect(shownModeOf(s({ agent: "agy", pane_id: "w1:p2", permission_mode: "plan" }))?.title).toBe(modeTitle("plan"));
    expect(shownModeOf(s({ permission_mode: "dontAsk" }))?.title).toBe("dontAsk");
  });

  it("reads a session that lists its modes as its picker does, and leaves a Persona conversation to its picker", () => {
    const caps = { read: true, send: true, modes: false, permission_modes: ["default", "bypassPermissions"] };
    expect(shownModeOf(s({ agent: "acme", source_kind: "runtime", capabilities: caps }))).toBe(LAUNCHER_DEFAULT);
    expect(shownModeOf(s({ agent: "acme", source_kind: "runtime", capabilities: caps, permission_mode: "bypassPermissions" }))?.id).toBe("bypassPermissions");
    expect(shownModeOf(s({ assistant: true, permission_mode: "bypassPermissions" }))).toBeUndefined();
    expect(shownModeOf(undefined)).toBeUndefined();
  });
});

describe("rename", () => {
  it("sends only what changed", () => {
    expect(renameBody(s(), "login", "修登录")).toBeNull();
    expect(renameBody(s(), "auth", "修登录")).toEqual({ tab_name: "auth" });
    expect(renameBody(s(), "login", "修登录页")).toEqual({ title: "修登录页" });
    expect(renameBody(s(), " auth ", " 新名 ")).toEqual({ tab_name: "auth", title: "新名" });
  });

  it("never renames a tab the agent has not got", () => {
    expect(renameBody(s({ slot_id: undefined }), "auth", "x")).toEqual({ title: "x" });
    expect(renameBody(s({ assistant: true }), "auth", "x")).toEqual({ title: "x" });
  });

  it("ignores empty names", () => {
    expect(renameBody(s(), "", "")).toBeNull();
  });
});
