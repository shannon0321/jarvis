// A failed start's reason in plain words on the hand-off card and the Needs you row (#8237, iOS StartFailureWords): the
// raw error stays in the task's details.
import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { startFailureCardLine, startFailureCause, startFailurePlain } from "./start-failure";

describe("a failed start's reason", () => {
  it("names the known causes in a raw error", () => {
    expect(startFailureCause("rpc: connection closed")).toBe("connection_lost");
    expect(startFailureCause("和「MacBook」的连接断了，等了一阵也没重连上：rpc: connection closed")).toBe("connection_lost"); // i18n-ignore
    expect(startFailureCause("unexpected EOF")).toBe("connection_lost");
    expect(startFailureCause("context deadline exceeded")).toBe("timed_out");
    expect(startFailureCause("dial tcp: connect: connection refused")).toBe("offline");
    expect(startFailureCause("ssh: handshake failed: permission denied (publickey)")).toBe("not_allowed");
    expect(startFailureCause("rpc: unknown method agent.start")).toBe("needs_update");
    expect(startFailureCause("directory /Users/me/missing does not exist")).toBe("no_folder");
    expect(startFailureCause("session.start: directory /Users/me/missing does not exist")).toBe("no_folder");
    expect(startFailureCause("这台电脑上不存在目录 /Users/me/missing，无法启动 Agent。")).toBe("no_folder"); // i18n-ignore
    expect(startFailureCause("这台电脑上的原工作目录 /Users/me/.herdr/worktrees/app/wt 已被清理或移除，无法恢复该会话。")).toBe("workdir_gone"); // i18n-ignore
    expect(startFailureCause("The original working directory /wt on box has been removed, so this session can't be resumed.")).toBe("workdir_gone");
    expect(startFailureCause("exit status 1")).toBeUndefined();
    expect(startFailureCause("the geoff error")).toBeUndefined(); // "eof" inside a word is no end of file
  });

  it("reads the plan task's code before the words", () => {
    // the hub's sentence for a coded refusal says nothing a word list knows; its code does
    const sentence = "The connection to this computer dropped. Reconnect it, then try again.";
    expect(startFailurePlain(sentence, "node_unreachable")).toBe(t("assistant-tasks.start_cause_connection_lost"));
    expect(startFailureCardLine("exit status 1", true, "timeout")).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_timed_out") }));
    expect(startFailureCardLine("raw error", true, "no_folder")).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_no_folder") }));
    expect(startFailureCardLine("raw error", true, "workdir_gone")).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_workdir_gone") }));
    // raw missing-directory errors from older nodes still display a clear localized cause instead of "see details"
    expect(startFailureCardLine("directory /Users/me/missing does not exist", true)).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_no_folder") }));
    expect(startFailureCardLine("session.start: directory /Users/me/missing does not exist", true)).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_no_folder") }));
    // a code with no cause of its own leaves it to the words
    expect(startFailurePlain("rpc: connection closed", "launcher_missing")).toBe(t("assistant-tasks.start_cause_connection_lost"));
  });

  it("keeps a sentence the hub wrote for people, and says to open the task for any other error", () => {
    expect(startFailurePlain("这台电脑上没装 Claude Code，装好后再试")).toBe("这台电脑上没装 Claude Code，装好后再试"); // i18n-ignore
    const english = "Claude Code isn't installed on this computer. Install it, then retry.";
    expect(startFailurePlain(english)).toBe(english);
    expect(startFailurePlain("exit status 1")).toBeUndefined();
    expect(startFailurePlain("  ")).toBeUndefined();
    expect(startFailureCardLine("rpc: connection closed", false)).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_connection_lost") }));
    expect(startFailureCardLine("exit status 1", true)).toBe(t("assistant-tasks.start_failed_details"));
    expect(startFailureCardLine("exit status 1", false)).toBe(t("assistant-tasks.start_failed_short"));
  });

  it("uses the continuation cause without displaying the internal prefix", () => {
    const stop = "continues: cannot stop agent timeout-computer/session on to-do prior-task:";
    const confirm = "continues: cannot confirm agent example-computer/session stopped:";
    const reasons = [
      "Close the previous session, then try again.",
      "请先关闭之前的会话，然后重试。", // i18n-ignore: synthetic hub text
    ];
    for (const reason of reasons) expect(startFailurePlain(`${stop} ${reason}`)).toBe(reason);
    expect(startFailurePlain(`${confirm} rpc: connection closed`)).toBe(t("assistant-tasks.start_cause_connection_lost"));
    expect(startFailurePlain(`${confirm} its computer is unavailable`)).toBe(t("assistant-tasks.start_cause_offline"));
    expect(startFailurePlain(`${stop} exit status 1`)).toBeUndefined();
    expect(startFailurePlain("continues: unrecognized wrapper with 内部 ID")).toBeUndefined(); // i18n-ignore: synthetic hub text
  });
});
