// What an Agent's row may say beside its name: how it stands, or that your own words wait. Never the Agent's.
import { describe, expect, it } from "vitest";
import { agentLook } from "./agent-look";
import { draftLine, rowEnd, rowReason } from "./row-line";
import type { Session } from "./types";

const s = (o: Partial<Session>): Session => ({ machine_id: "mac", session_id: "s1", title: "补测试", cwd: "/code", status: "idle", ...o });
/** Everything a hub sends of what an Agent said, did or asks. */
const spoken = { last_text: "改好了，测试都过了", asks: "要不要推到 beta？", awaits_reply: true, work: { phase: "done", line: "三段都写好了", just_finished: true } } as Partial<Session>;

describe("why a row's Agent stands as it does", () => {
  it.each<[string, Partial<Session>, string]>([
    ["its host says what it waits for", { status: "blocked", state: "needs_you", attention_reason: "等你在飞书里确认发布", failure_reason: "本轮出错" }, "等你在飞书里确认发布"],
    ["its host stopped it on an error", { state: "idle", failure_reason: "⚠️ 本轮出错" }, "本轮出错"],
    ["the model service cut it off, said in words", { state: "unread", turn_error: 'API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}' }, "模型服务太忙，过载了"],
    ["nothing holds it: a reason that is over", { state: "working", status: "working", attention_reason: "旧的原因", failure_reason: "旧的错" }, ""],
    ["nothing holds it", { state: "idle" }, ""],
  ])("%s", (_, state, reason) => {
    expect(rowReason(s(state))).toBe(reason);
    // and it is the same whatever the Agent said
    expect(rowReason(s({ ...spoken, ...state }))).toBe(reason);
  });
});

describe("the end of its row", () => {
  // from the real clock: what a row waits for is read with it (agentLook), so a fixed day turns a time to come into a past one
  const NOW = Date.now(), ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
  const end = (over: Partial<Session>) => rowEnd(s({ ...spoken, ...over }), agentLook(s({ ...spoken, ...over }), undefined), NOW);
  it("says for how long it has rested, in one unit", () => {
    expect([0.5, 1, 44, 59, 60, 119, 1439, 1440, 9000].map((minutes) => end({ updated_at: ago(minutes) }))).toEqual(["刚刚", "1 分钟", "44 分钟", "59 分钟", "1 小时", "1 小时", "23 小时", "1 天", "6 天"]);
    expect(end({ state: "unread", updated_at: ago(5) })).toBe("5 分钟");
    expect(end({ state: "offline", updated_at: ago(5) })).toBe("5 分钟");
    expect(end({ updated_at: undefined })).toBe("");
  });

  it("says nothing while it works or asks, and when it goes on where a usage limit stopped it", () => {
    expect([end({ state: "working", updated_at: ago(3) }), end({ state: "needs_you", updated_at: ago(3) })]).toEqual(["", ""]);
    const limit = { updated_at: ago(3), turn_error: "limit", turn_error_kind: "usage_limit" };
    expect(end({ ...limit, turn_error_resets_at: ago(-90) })).toMatch(/^\d\d:\d\d 恢复$|^\d\d\/\d\d \d\d:\d\d 恢复$/);
    // when is not known
    expect(end(limit)).toBe("3 分钟");
  });
});

it("keeps one row's worth of your own words that wait unsent", () => {
  expect(draftLine({ text: "  再看\n一眼 ", quoted: false })).toBe("草稿：再看 一眼");
  expect(draftLine({ text: "很长".repeat(200), quoted: false })).toHaveLength(163);
  expect(draftLine({ text: " ", quoted: true })).toBe("草稿");
  expect(draftLine({ text: " ", quoted: false })).toBe("");
});
