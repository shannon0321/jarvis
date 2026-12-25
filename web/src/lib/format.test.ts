import { describe, expect, it } from "vitest";
import { ago, attentionReason, baseName, bytes, clock, externalLink, failureReason, failureText, isoTime, sessionTitle } from "./format";
import { formatRelative } from "../i18n";
import type { Session } from "./types";

const session = (o: Partial<Session>): Session => ({ machine_id: "m", session_id: "s", cwd: "/x", status: "idle", ...o }) as Session;

describe("remote path names", () => {
  it.each([
    ["C:\\Work\\App", "App"],
    ["c:/Work/App/", "App"],
    ["C:\\Work\\App\\", "App"],
    ["\\\\server\\share\\Project", "Project"],
    ["//server/share/Project/", "Project"],
    ["/work/App/", "App"],
    ["/work/a\\b", "a\\b"],
    ["/", "/"],
    ["", ""],
  ])("shows the last component of %s", (path, name) => {
    expect(baseName(path)).toBe(name);
  });
});

describe("sessionTitle", () => {
  const tab = { slot_id: "w1:t1", slot_name: "Export work", space_kind: "herdr" };
  it("uses distinct collaboration titles for Agents linked to the same to-do", () => {
    const todo = { id: "task", title: "Build a pricing ledger" };
    const labels = ["Collaboration 1 · Schema", "Collaboration 2 · HTTP API", "Collaboration 3"];
    const rows = labels.map((title, index) => session({ session_id: `peer-${index}`, todo, title }));
    expect(rows.map((row) => sessionTitle(row))).toEqual(labels);
  });
  it("prefers a named herdr tab when enabled", () => {
    const s = session({ ...tab, title: "CLI session name" });
    expect(sessionTitle(s)).toBe(s.title);
    expect(sessionTitle(s, true)).toBe(tab.slot_name);
  });
  it("uses a tab in place of an empty or shell prompt title with the setting off", () => {
    for (const title of ["", "  ", "user@host: /workspace", "user@host:~/workspace", "user@host: path"]) {
      expect(sessionTitle(session({ ...tab, title }))).toBe(tab.slot_name);
    }
    expect(sessionTitle(session({ ...tab, title: "Contact user@host: about exports" }))).toBe("Contact user@host: about exports");
  });
  it("reads generated context titles in Agent lists without quoting their bodies", () => {
    const first = '<persona-context kind="context" title="Build &amp; test">Quoted note</persona-context>';
    expect(sessionTitle(session({ title: first + "\n\nReview the changes" }))).toBe("Review the changes");
    expect(sessionTitle(session({ title: first }))).toBe("Build & test");
    expect(sessionTitle(session({ ...tab, title: first.slice(0, 36) }))).toBe(tab.slot_name);
    expect(sessionTitle(session({ ...tab, title: first.slice(0, 36), todo: { id: "t", title: "Review deployment" } }))).toBe("Review deployment");
    expect(sessionTitle(session({ title: first.slice(0, 36) }))).toBe("x");
    expect(sessionTitle(session({ title: "<persona-context> examples" }))).toBe("<persona-context> examples");
    expect(sessionTitle(session({ title: first, title_manual: true }))).toBe(first);
    expect(sessionTitle(session({ title: first, title_source: "manual" }))).toBe(first);
    const recovery = '<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">Restore</persona-context>';
    expect(sessionTitle(session({ title: `${recovery}\nFix deploy reload` }))).toBe("Fix deploy reload");
    expect(sessionTitle(session({ ...tab, title: recovery }))).toBe(tab.slot_name);
    expect(sessionTitle(session({ title: `${recovery}\n${first}` }))).toBe("Build & test");
    expect(sessionTitle(session({ ...tab, title: '<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">\nRestore...' }))).toBe(tab.slot_name);
    expect(sessionTitle(session({ ...tab, title: '<persona-context kind="context" title="Conversation continuity">Summary</persona-context>' }))).toBe(tab.slot_name);
  });
  it("keeps the CLI name in other engines and for sessions without a tab", () => {
    for (const s of [session({ ...tab, assistant: true }), session({ ...tab, space_kind: "tmux" }), session({ slot_name: "Workspace" }), session({})]) {
      expect(sessionTitle({ ...s, title: "CLI session name" }, true)).toBe("CLI session name");
    }
  });
});

// The host stopped its turn on an error (failure_reason, iOS listPreview / FailureNote).
describe("failureReason", () => {
  it("is the notice without its warning sign while the session is not working", () => {
    expect(failureReason(session({ state: "idle", failure_reason: "⚠️ 模型接口出错，已停下" }))).toBe("模型接口出错，已停下");
    expect(failureReason(session({ state: "offline", status: "offline", failure_reason: "出错了" }))).toBe("出错了");
  });
  it("is gone while it works again, or when there is none", () => {
    expect(failureReason(session({ state: "working", status: "working", failure_reason: "出错了" }))).toBeUndefined();
    expect(failureReason(session({ failure_reason: " ⚠ " }))).toBeUndefined();
    expect(failureReason(session({}))).toBeUndefined();
    expect(failureReason(undefined)).toBeUndefined();
  });
  it("strips only the leading sign", () => {
    expect(failureText("⚠ 第 ⚠ 步失败")).toBe("第 ⚠ 步失败");
  });
});

// A botmux session's reason for waiting (attention_reason).
describe("attentionReason", () => {
  it("is there only while it needs you", () => {
    expect(attentionReason(session({ status: "blocked", state: "needs_you", attention_reason: " 等你确认 " }))).toBe("等你确认");
    expect(attentionReason(session({ status: "offline", state: "offline", attention_reason: "等你确认" }))).toBeUndefined();
    expect(attentionReason(session({ status: "blocked", state: "needs_you" }))).toBeUndefined();
  });
});

describe("externalLink", () => {
  it("takes an https link", () => {
    expect(externalLink(session({ external_url: "https://applink.example.com/thread?x=1" }))).toBe("https://applink.example.com/thread?x=1");
  });
  it("drops anything else", () => {
    for (const url of ["http://applink.example.com/t", "javascript:alert(1)", "lark://open", "not a url", ""]) {
      expect(externalLink(session({ external_url: url })), url).toBeUndefined();
    }
    expect(externalLink(undefined)).toBeUndefined();
  });
});

describe("ago", () => {
  it("degrades out-of-range dates and accepts valid epoch milliseconds", () => {
    const at = Date.UTC(2026, 0, 2, 10);
    expect(ago(at, at + 120_000)).toBe(ago(new Date(at).toISOString(), at + 120_000));
    expect(clock(at)).toBe(clock(new Date(at).toISOString()));
    expect(isoTime(at)).toBe(new Date(at).toISOString());
    for (const invalid of [NaN, Infinity, 8.64e15 + 1]) {
      expect(ago(invalid)).toBe("");
      expect(clock(invalid)).toBe("");
      expect(isoTime(invalid)).toBeUndefined();
    }
    expect(formatRelative(NaN, "day")).toBe("");
    expect(formatRelative(Infinity, "day")).toBe("");
  });

  const at = (d: number, h: number) => new Date(2026, 10, d, h, 0).getTime();
  const iso = (ms: number) => new Date(ms).toISOString();

  it("counts days by the calendar, not by 24 hour spans (#4281)", () => {
    // yesterday morning seen late tonight: 40 h, still yesterday
    expect(ago(iso(at(4, 7)), at(5, 23))).toBe(formatRelative(-1, "day"));
    // the evening before yesterday seen just past midnight: 30 h, two days ago
    expect(ago(iso(at(3, 19)), at(5, 1))).toBe(formatRelative(-2, "day"));
    // six calendar days back still reads as days; seven is a date
    expect(ago(iso(at(1, 23)), at(7, 1))).toBe(formatRelative(-6, "day"));
    expect(ago(iso(at(1, 1)), at(8, 23))).not.toBe(formatRelative(-7, "day"));
  });

  it("keeps minutes and hours as they were", () => {
    expect(ago(iso(at(5, 1)), at(5, 3))).toBe(formatRelative(-2, "hour"));
    expect(ago(iso(at(4, 23)), at(5, 1))).toBe(formatRelative(-2, "hour"));
  });

  it("steps up a unit once rounding reaches it, not 60 minutes or 24 hours ago", () => {
    const now = at(5, 23);
    expect(ago(iso(now - 3540_000), now)).toBe(formatRelative(-59, "minute"));
    expect(ago(iso(now - 3570_000), now)).toBe(formatRelative(-1, "hour"));
    expect(ago(iso(now - 3599_000), now)).toBe(formatRelative(-1, "hour"));
    expect(ago(iso(now - 84_600_000), now)).toBe(formatRelative(-1, "day"));
    // 23.5 hours back within one calendar day still reads as a day ago, not "today"
    const late = new Date(2026, 10, 5, 23, 50).getTime();
    expect(ago(iso(late - 84_600_000), late)).toBe(formatRelative(-1, "day"));
  });
});

describe("baseName", () => {
  it("names the last folder of a path, without a trailing separator", () => {
    expect(baseName("/home/me/code/app")).toBe("app");
    expect(baseName("/home/me/code/app/")).toBe("app");
    expect(baseName("app")).toBe("app");
    expect(baseName("")).toBe("");
    expect(baseName(undefined)).toBe("");
  });

  it("reads a Windows computer's path by its own separator", () => {
    expect(baseName("C:\\Users\\me\\code\\app")).toBe("app");
    expect(baseName("C:\\Users\\me\\code\\app\\")).toBe("app");
    expect(baseName("d:/code/app")).toBe("app");
    expect(baseName("C:\\code/mixed\\app")).toBe("app");
    expect(baseName("\\\\server\\share\\app")).toBe("app");
  });

  it("keeps a backslash that is part of a name anywhere else", () => {
    expect(baseName("/home/me/odd\\name")).toBe("odd\\name");
  });
});

// File sizes (the Files panel, the file viewer, chat file cards…): the unit and the decimals follow the figure as it is
// shown, after rounding, as the machine pages' bytesBin does (#9969; Android #9900, #9917).
describe("bytes", () => {
  it("moves up a unit once the rounded figure reaches 1024", () => {
    expect(bytes(1_047_551)).toBe("1023 KB");
    expect(bytes(1_048_064)).toBe("1.0 MB");
    expect(bytes(1_048_575)).toBe("1.0 MB");
    expect(bytes(1023)).toBe("1023 B");
    expect(bytes(1023.5)).toBe("1.0 KB");
    expect(bytes(1023.5 * 1024 ** 2)).toBe("1.0 GB");
  });

  it("drops the decimal once the figure rounds to 100", () => {
    expect(bytes(102_348)).toBe("99.9 KB");
    expect(bytes(102_350)).toBe("100 KB");
    expect(bytes(99.96 * 1024 ** 2)).toBe("100 MB");
  });

  it("reads every other size as before", () => {
    expect(bytes(undefined)).toBe("—");
    expect(bytes(Number.NaN)).toBe("—");
    expect(bytes(0)).toBe("0 B");
    expect(bytes(512)).toBe("512 B");
    expect(bytes(1024)).toBe("1.0 KB");
    expect(bytes(1536)).toBe("1.5 KB");
    expect(bytes(10 * 1024 ** 2)).toBe("10.0 MB");
    expect(bytes(250 * 1024 ** 2)).toBe("250 MB");
    expect(bytes(3 * 1024 ** 5)).toBe("3072 TB");
  });
});
