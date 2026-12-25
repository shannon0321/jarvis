import { describe, expect, it } from "vitest";
import { assistantInfoText, conversationKey, effectiveLauncher, launcherOffered, NEW_CONVERSATION, pickedLauncher, pickLauncher, shortModel } from "./assistant-chat";
import { resumeCommand } from "./format";
import type { Session } from "./types";

describe("the assistant's launchers", () => {
  it("drops picks only against a loaded list, an empty one included", () => {
    expect(launcherOffered(null, "codex-gw")).toBe(true);
    expect(launcherOffered([], "codex-gw")).toBe(false);
    expect(launcherOffered([], "claude")).toBe(true);
    expect(launcherOffered([{ name: "gw" }], "gw")).toBe(true);
    expect(launcherOffered([{ name: "gw" }], "codex-gw")).toBe(false);
  });

  it("follows 设置 on the main conversation, the conversation's own elsewhere, a pick over both", () => {
    expect(effectiveLauncher({ isMain: true, session: "old", config: "claude-fast" })).toBe("claude-fast");
    expect(effectiveLauncher({ isMain: true, picked: "codex", session: "old", config: "claude-fast" })).toBe("codex");
    expect(effectiveLauncher({ session: "old", config: "claude-fast" })).toBe("old");
    expect(effectiveLauncher({ picked: "codex", session: "old", config: "claude-fast" })).toBe("codex");
    expect(effectiveLauncher({ config: "claude-fast" })).toBe("claude-fast");
    expect(effectiveLauncher({})).toBe("claude");
    expect(effectiveLauncher({ isNew: true, session: "x", config: "c" })).toBe("c");
    expect(effectiveLauncher({ isNew: true, picked: "p", config: "c" })).toBe("p");
  });

  it("keeps a pick per conversation until it is cleared", () => {
    const k = conversationKey("hub", "s1");
    expect(pickedLauncher(k)).toBeUndefined();
    pickLauncher(k, "codex");
    pickLauncher(NEW_CONVERSATION, "claude-fast");
    expect(pickedLauncher(k)).toBe("codex");
    expect(pickedLauncher(conversationKey("hub", "s2"))).toBeUndefined();
    pickLauncher(k, undefined);
    expect(pickedLauncher(k)).toBeUndefined();
    expect(pickedLauncher(NEW_CONVERSATION)).toBe("claude-fast");
  });

  it("shortens a model to its last part and makes GPT variants readable", () => {
    expect(shortModel("vendor/model-x")).toBe("model-x");
    expect(shortModel("vendor/gpt-6.1-sol")).toBe("6.1 Sol");
    expect(shortModel("gpt-6.1")).toBe("6.1");
    expect(shortModel("gpt-4o-mini")).toBe("4o Mini");
    expect(shortModel("claude-opus-5-5")).toBe("claude-opus-5-5");
    expect(shortModel("unknown-name")).toBe("unknown-name");
    expect(shortModel("gpt-")).toBe("gpt-");
    expect(shortModel("")).toBe("");
    expect(shortModel(undefined)).toBe("");
    expect(shortModel("默认")).toBe(""); // i18n-ignore: legacy wire value, never displayed
  });
});

describe("复制信息", () => {
  it("says which conversation, where and how to go on with it", () => {
    const t = assistantInfoText({ title: "周报", isMain: true, sessionId: "s1", machine: "服务器", machineId: "srv", cwd: "~/.persona/assistant", launcher: "claude", model: "model-x", resume: "cd ~/.persona/assistant && claude --resume s1" });
    expect(t.split("\n")).toEqual([
      "Persona 助手的对话 主对话 「周报」",
      "会话 ID：s1",
      "所在机器：服务器（srv）",
      "工作目录：~/.persona/assistant",
      "启动器：claude · 模型：model-x",
      "在那台机器上接着聊：cd ~/.persona/assistant && claude --resume s1",
    ]);
    const plain = assistantInfoText({ isMain: false, sessionId: "s2", machine: "srv", machineId: "srv", cwd: "/a", launcher: "codex", resume: "cd /a && codex resume thread-2" });
    expect(plain.split("\n").slice(0, 3)).toEqual(["Persona 助手的对话", "会话 ID：s2", "所在机器：srv"]);
    expect(plain).toContain("启动器：codex\n");
    expect(plain.split("\n").pop()).toBe("在那台机器上接着聊：cd /a && codex resume thread-2");
  });

  // The resume line is the command of the CLI the conversation runs in (format.ts resumeCommand), never Claude's for every
  // one, with that CLI's own thread id; a runtime keeps its session, so no line.
  it("resumes in the CLI that runs the conversation, and leaves the line out without one", () => {
    const base: Session = { machine_id: "srv", session_id: "s3", title: "", cwd: "/Users/me/My Assistant; x", status: "idle", assistant: true };
    const info = (s: Session, launcher: string) => assistantInfoText({ isMain: false, sessionId: s.session_id, machine: "srv", machineId: "srv", cwd: s.cwd ?? "", launcher, resume: resumeCommand(s) });
    expect(info({ ...base, agent: "claude" }, "claude").split("\n").pop()).toBe("在那台机器上接着聊：cd '/Users/me/My Assistant; x' && claude --resume s3");
    expect(info({ ...base, agent: "codex", source_thread_id: "thread-3" }, "codex").split("\n").pop()).toBe("在那台机器上接着聊：cd '/Users/me/My Assistant; x' && codex resume thread-3");
    const runtime = info({ ...base, agent: "codex", source_kind: "runtime" }, "codex");
    expect(runtime).not.toContain("resume");
    expect(runtime.split("\n").pop()).toBe("启动器：codex");
  });
});
