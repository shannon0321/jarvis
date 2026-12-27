import { afterEach, describe, expect, it, vi } from "vitest";
import {
  answeredItems,
  dayLabel,
  displayLines,
  drawnFeed,
  feedNotice,
  isLegacyScheduledRunNotice,
  field,
  loadedFrom,
  getFeedState,
  loadFeed,
  mergeInto,
  startFailure,
  startInFlight,
  type FeedItem,
  type TaskPlan,
} from "./feed";
import { markConversationDeleted, reset } from "./store";
import type { Todo } from "./todos";
import type { ChatLine, Segment } from "./timeline-types";
import type { Item } from "./types";

afterEach(() => vi.unstubAllGlobals());

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

function seg(id: string, userMin: number, steps: Segment["steps"] = []): Extract<ChatLine, { kind: "segment" }> {
  const s = { id, user: { id: id + "u", text: "m", images: [], ts: ago(userMin), contexts: [] }, steps, start: ago(userMin), tools: 0, thoughts: 0, replies: 0, folds: [] } as Segment;
  return { kind: "segment", id, seg: s, live: false };
}

const feed = (id: string, min: number, kind: FeedItem["kind"] = "task"): FeedItem => ({ id, conversation: "c1", at: ago(min), kind, ref: "t" });

// Minutes ago of noon `n` days back, `m` minutes later: whatever the time now, never across midnight.
const noon = (n: number, m = 0) => {
  const d = new Date();
  d.setDate(d.getDate() - n);
  d.setHours(12, m, 0, 0);
  return (Date.now() - d.getTime()) / 60_000;
};

describe("the assistant's feed among the chat's lines (docs/assistant/unified-entry.md)", () => {
  it("keeps one copy of each item, oldest first", () => {
    const a = feed("a", 5), b = feed("b", 10);
    expect(mergeInto([a], [b, a]).map((i) => i.id)).toEqual(["b", "a"]);
  });

  it("puts an item at the end of the exchange it happened in, the rest last, with a day line per day", () => {
    // Two days apart at noon: minutes before now crossed midnight between s2 and mid from 00:20 to 00:30 (#3290).
    const lines = [seg("s1", noon(2)), seg("s2", noon(1))];
    const out = displayLines(lines, [feed("early", noon(2, 1), "notice"), feed("mid", noon(1, 10), "notice")]);
    const ids = out.map((l) => l.id);
    expect(ids.filter((i) => i.startsWith("day-"))).toHaveLength(2);
    expect(ids.filter((i) => !i.startsWith("day-"))).toEqual(["s1", "feed-early", "s2", "feed-mid"]);
  });

  it("orders work by logical input or legacy time without binding to an unrelated call", () => {
    const withInput = (id: string, min: number, seq: number): ChatLine => {
      const line = seg(id, min, [{ kind: "tool", id: `use-${id}`, images: [],
        use: { id: `use-${id}`, kind: "tool_use", role: "assistant", seq: seq + 1 } }]);
      if (line.kind === "segment" && line.seg.user) line.seg.user.rawInput = [{ id, kind: "text", role: "user", seq }];
      return line;
    };
    const first = withInput("first", noon(1), 1);
    const second = withInput("second", noon(1, 5), 10);
    const anchored = { ...feed("anchored", noon(1, 8)), after_seq: 2 };
    const unanchored = { ...feed("unanchored", noon(1, 2)), ref: undefined };
    const rows = displayLines([first, second], [unanchored, anchored]).filter((row) => row.kind === "chat");
    expect(rows.map((row) => row.id)).toEqual(["first", "feed-unanchored", "second"]);
    expect(rows.map((row) => row.line.kind === "segment" && row.line.seg.steps.map((step) => step.id))).toEqual([
      ["use-first", "work-feed-anchored"], ["work-feed-unanchored"], ["use-second"],
    ]);
  });

  it("holds back feed items older than the loaded page until that page loads, so the newest page never reads as the start", () => {
    // The main conversation shows its newest page; the feed holds the whole history. Days-old cards and their day lines
    // used to stack on top of that page, as if the conversation began there with its messages gone.
    const lines = [seg("s1", noon(1, 10)), seg("s2", noon(1, 30))];
    const all = [feed("days-ago", noon(3), "notice"), feed("before-page", noon(1), "notice"), feed("in-page", noon(1, 20), "notice")];
    const partial = displayLines(lines, all, Date.parse(ago(noon(1, 10))));
    expect(partial.filter((l) => l.kind !== "day").map((l) => l.id)).toEqual(["s1", "feed-in-page", "s2"]);
    expect(partial.filter((l) => l.kind === "day")).toHaveLength(1);
    const complete = displayLines(lines, all);
    expect(complete.filter((l) => l.kind !== "day").map((l) => l.id)).toEqual(["feed-days-ago", "feed-before-page", "s1", "feed-in-page", "s2"]);
  });

  it("dates the loaded page by its oldest item that has a time", () => {
    const item = (seq: number, ts?: string) => ({ id: `i${seq}#0`, seq, role: "assistant", kind: "text", ts }) as Item;
    expect(loadedFrom([item(1), item(2, "2026-11-11T07:58:14Z"), item(3, "2026-11-11T08:00:00Z")])).toBe(Date.parse("2026-11-11T07:58:14Z"));
    expect(loadedFrom([item(1)])).toBeUndefined();
  });

  it("never puts a day line back in time, nor the same one twice, when the lines are out of order (#1996)", () => {
    // yesterday, then a line from two days ago (a clock that was behind), then yesterday again, then a day later
    const lines = [seg("s1", noon(2)), seg("s2", noon(3)), seg("s3", noon(2, 10)), seg("s4", noon(1))];
    const out = displayLines(lines, []);
    const days = out.filter((l) => l.kind === "day");
    expect(new Set(days.map((d) => d.id)).size).toBe(days.length);
    const dates = days.map((d) => (d.kind === "day" ? d.date.getTime() : 0));
    expect(dates).toEqual([...dates].sort((a, b) => a - b));
    expect(days).toHaveLength(2);
    expect(out.map((l) => l.id).filter((i) => !i.startsWith("day-"))).toEqual(["s1", "s2", "s3", "s4"]);
  });

  it("names today and yesterday", () => {
    const now = new Date();
    expect(dayLabel(now, now)).toMatch(/^今天 · /);
    const y = new Date(now);
    y.setDate(now.getDate() - 1);
    expect(dayLabel(y, now)).toMatch(/^昨天 · /);
  });
});

describe("a task whose agent did not start (#1077, #1142)", () => {
  const todo = (patch: Partial<Todo> = {}): Todo => ({
    id: "t1", title: "设置页按钮对齐", created_at: "2026-11-04T10:00:00Z", updated_at: "2026-11-04T10:00:00Z", origin: "c1", plan_id: "p1", agents: [], ...patch,
  });
  const plans: Record<string, TaskPlan> = {
    p1: { id: "p1", conversation: "c1", state: "started", tasks: [{ title: "设置页按钮对齐", prompt: "", machine: "box", cwd: "/code/app", todo_id: "t1", error: "rpc: connection closed" }] },
  };

  it("says why from the todo, else from its plan while it has no agent", () => {
    expect(startFailure(todo({ start_error: "launcher not found" }), {})).toBe("launcher not found");
    expect(startFailure(todo(), plans)).toBe("rpc: connection closed"); // a hub before #1077 left the todo open
    expect(startFailure(todo({ agents: [{ machine_id: "box", session_id: "s1", linked_at: "" }] }), plans)).toBeUndefined();
    expect(startFailure(todo(), {})).toBeUndefined(); // may still be starting
  });

  it("is starting only while a dispatch is in flight, never for a to-do nobody dispatched (#7552)", () => {
    const own = todo({ origin: undefined, plan_id: undefined });
    expect(startInFlight(own, {})).toBe(false); // todo_create, made by hand: no plan, no start
    expect(startInFlight(todo(), {})).toBe(true); // a plan made it and its start has not failed
    expect(startInFlight(todo(), plans)).toBe(false); // that start failed
    expect(startInFlight(todo({ start_error: "launcher not found" }), {})).toBe(false);
    const taking = { p2: { id: "p2", conversation: "c1", state: "started" as const, tasks: [{ title: "", prompt: "", machine: "box", cwd: "/code/app", todo_id: "t1" }] } };
    expect(startInFlight(own, taking)).toBe(true); // a plan took over the to-do (it keeps no plan_id)
    expect(startInFlight(own, { p2: { ...taking.p2, state: "dismissed" } })).toBe(false);
  });
});

describe("feed notices", () => {
  const notice = (text: unknown): FeedItem => ({ ...feed("notice", 1, "notice"), body: { text } });

  it("requires a notice with nonblank text", () => {
    expect(feedNotice(notice("  \n "))).toBeUndefined();
    expect(feedNotice(feed("empty", 1, "notice"))).toBeUndefined();
    expect(feedNotice(notice(3))).toBeUndefined();
    expect(feedNotice({ ...notice("a message to a task"), kind: "routed" })).toBeUndefined();
  });

  it("keeps instruction sync history out of chat without suppressing unrelated notices", () => {
    const sync = { ...notice("Both versions kept"), id: "instruction-conflict-first" };
    const recovery = notice("Sync resumed");
    expect(feedNotice(sync)).toBeUndefined();
    expect(drawnFeed([sync, recovery, { ...sync, id: "instruction-conflict-second" }])).toEqual([recovery]);
  });

  it("shows a runtime notice, a reply and a manager notice once each, without silencing a later exchange", () => {
    const item: Item = { kind: "notice", role: "system", id: "work", seq: 2, text: "A warning" };
    const first = seg("first", noon(2), [{ kind: "notice", id: item.id, item }]);
    first.seg.answer = { kind: "text", role: "assistant", id: "reply", seq: 3, text: "Ready", ts: ago(noon(2, 4)) };
    const entries = ["A warning", "Ready", "New alert", "New alert", "A warning"].map((text, i) =>
      ({ ...notice(text), at: ago(noon(i === 4 ? 1 : 2, i + 1)), id: String(i) }));
    entries.push({ ...entries[2], id: "copy" });
    const rows = displayLines([first, seg("second", noon(1))], entries);
    expect(rows.filter((r) => r.kind !== "day").map((r) => r.id)).toEqual(["first", "feed-2", "feed-3", "second", "feed-4"]);
  });

  it("shows the hub's recovery text but hides persisted scheduled runs in both languages", () => {
    const legacy = [
      notice("定时任务「消息检查」（工作电脑 · 消息助手）：**New inbox activity**"),
      notice("Scheduled task “DM Patrol” (Work computer · Inbox helper): **New lead detected**\nDetails"),
    ];
    for (const entry of legacy) {
      expect(isLegacyScheduledRunNotice(entry)).toBe(true);
      expect(feedNotice(entry)).toBeUndefined();
    }
    const ready = notice("电脑和模型接好了，定时任务恢复运行，这次是「早报」");
    expect(feedNotice(ready)).toBe("电脑和模型接好了，定时任务恢复运行，这次是「早报」");
    expect(isLegacyScheduledRunNotice(ready)).toBe(false);
    expect(drawnFeed([...legacy, ready])).toEqual([ready]);
    expect(displayLines([], legacy).filter((row) => row.kind === "feed")).toEqual([]);
  });
});

describe("an answered record (#1231)", () => {
  const answered = (body: Record<string, unknown>): FeedItem => ({ id: "a", conversation: "c1", at: ago(1), kind: "answered", ref: "t", body });

  it("has every question with its answer in full, newlines kept", () => {
    const it = answered({
      question: "先补哪一块？",
      answer: "重试；假服务器",
      items: [{ question: "先补哪一块？", answer: "重试\n和超时" }, { question: "请求怎么处理？", answer: "假服务器" }, { question: "", answer: "" }, "x"],
    });
    expect(answeredItems(it)).toEqual([
      { question: "先补哪一块？", answer: "重试\n和超时" },
      { question: "请求怎么处理？", answer: "假服务器" },
    ]);
  });

  it("shows a record from before it by its line, and nothing for an empty one", () => {
    expect(answeredItems(answered({ question: "使用 Bash", answer: "批准了" }))).toEqual([{ question: "使用 Bash", answer: "批准了" }]);
    expect(answeredItems(answered({ items: [] }))).toEqual([]);
  });
});

describe("day lines with a clock ahead (#1996)", () => {
  it("a line from a clock ahead does not hide the day lines after it (#1996)", () => {
    // three days ago, then one from a clock years ahead, then two days ago, then yesterday
    const out = displayLines([seg("s1", noon(3)), seg("s2", -5 * 365 * 24 * 60), seg("s3", noon(2)), seg("s4", noon(1))], []);
    const days = out.filter((l) => l.kind === "day");
    expect(days).toHaveLength(3);
    const dates = days.map((d) => (d.kind === "day" ? d.date.getTime() : 0));
    expect(dates).toEqual([...dates].sort((a, b) => a - b));
  });
});

it("a page holding two copies of one item keeps the later one, and items of another conversation go to their own feed", async () => {
  const at = (s: number) => new Date(Date.parse("2026-01-03T00:00:00Z") + s * 1000).toISOString();
  const items: FeedItem[] = [
    { id: "d1", conversation: "c-dup", at: at(2), kind: "routed", ref: "r", body: { draft: "first" } },
    { id: "o1", conversation: "c-dup-other", at: at(1), kind: "routed", ref: "r" },
    { id: "d0", conversation: "c-dup", at: at(1), kind: "routed", ref: "r" },
    { id: "d1", conversation: "c-dup", at: at(2), kind: "routed", ref: "r", body: { draft: "second" } },
  ];
  vi.stubGlobal("localStorage", { getItem: () => "jd_test" });
  vi.stubGlobal("fetch", vi.fn(async () => ({ ok: true, status: 200, text: async () => JSON.stringify({ items }) })));
  await loadFeed("c-dup");
  const feed = getFeedState().feeds["c-dup"] ?? [];
  expect(feed.map((i) => i.id)).toEqual(["d0", "d1"]);
  expect(field(feed[1], "draft")).toBe("second");
  expect(getFeedState().feeds["c-dup-other"]?.map((i) => i.id)).toEqual(["o1"]);
});

it("discards a feed response arriving after deletion, including its plan", async () => {
  const sid = "deleted-feed-race";
  let release!: (r: Response) => void;
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem() {}, removeItem() {} });
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => { release = r; })));
  const read = loadFeed(sid);
  markConversationDeleted("hub", sid);
  release(Response.json({ items: [{ id: "late", conversation: sid, kind: "plan", at: new Date().toISOString() }], plans: { late: { id: "late", conversation: sid, tasks: [], state: "open" } } }));
  await read;
  expect(getFeedState().feeds[sid]).toBeUndefined();
  expect(getFeedState().plans.late).toBeUndefined();
  reset();
});

it("retains historical started and dismissed plans from feed snapshots without error", async () => {
  const conversation = "legacy-plans-chat";
  const plans: Record<string, TaskPlan> = {
    started: { id: "started", conversation, tasks: [{ title: "Started", prompt: "p", machine: "box", cwd: "/w", todo_id: "t1" }], state: "started" },
    dismissed: { id: "dismissed", conversation, tasks: [{ title: "Historical dismissed", prompt: "p", machine: "box", cwd: "/w" }], state: "dismissed" },
  };
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem() {}, removeItem() {} });
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items: [], plans })));
  await loadFeed(conversation);
  expect(getFeedState().plans.started?.state).toBe("started");
  expect(getFeedState().plans.dismissed?.state).toBe("dismissed");
  reset();
});

describe("rule and memory receipt grouping and in-place undo folding", () => {
  const rule = (id: string, min: number, text: string, action = "added", ref?: string): FeedItem => ({
    id, conversation: "c1", at: ago(min), kind: "rule", ...(ref ? { ref } : {}),
    body: { action, rule: text, applies_to: "global" },
  });
  const memory = (id: string, min: number, title: string): FeedItem => ({
    id, conversation: "c1", at: ago(min), kind: "memory",
    body: { action: "added", title, summary: title, category: "工作偏好", page: `qa:${id}` },
  });

  it("groups >=2 adjacent rules or memories into rule_group and folds in-window undos into the original entry", () => {
    const first = seg("s1", noon(1)), second = seg("s2", noon(1, 10));
    first.seg.end = ago(noon(1, 4));
    second.seg.end = ago(noon(1, 14));
    const out = displayLines(
      [first, second],
      [
        rule("r1", noon(1, 1), "First rule"),
        rule("r2", noon(1, 2), "Second rule"),
        rule("r3", noon(1, 3), "Third rule"),
        memory("m1", noon(1, 11), "First memory"),
        memory("m2", noon(1, 12), "Second memory"),
        rule("u2", noon(1, 15), "Second rule", "undone", "r2"),
      ],
    ).filter((row) => row.kind !== "day");

    expect(out.map((row) => row.kind)).toEqual(["chat", "chat"]);
    const [rules, memories] = out.flatMap((row) => row.kind === "chat" && row.line.kind === "segment" ? row.line.seg.feed ?? [] : []);
    expect(rules.kind === "rule_group" && rules.receiptKind).toBe("rule");
    if (rules.kind === "rule_group") {
      expect(rules.items.map((e) => [e.item.id, Boolean(e.undone)])).toEqual([
        ["r1", false],
        ["r2", true],
        ["r3", false],
      ]);
    }
    expect(memories.kind === "rule_group" && memories.receiptKind).toBe("memory");
    if (memories.kind === "rule_group") {
      expect(memories.items.map((e) => e.item.id)).toEqual(["m1", "m2"]);
    }
  });

  it("keeps a mixed receipt group in the same order when the next exchange arrives", () => {
    const first = seg("first", noon(1)), next = seg("next", noon(1, 10));
    first.seg.user!.rawInput = [{ id: "one", seq: 1, kind: "text", role: "user" }];
    first.seg.answer = { id: "reply", seq: 4, kind: "text", role: "assistant", text: "Saved", ts: ago(noon(1, 3)) };
    next.seg.user!.rawInput = [{ id: "two", seq: 7, kind: "text", role: "user" }];
    const late = { ...memory("late", noon(1, 6), "Second"), after_seq: 5 };
    const older = memory("older", noon(1, 1), "First");
    const live = displayLines([first], [late, older]);
    expect(live.at(-1)).toMatchObject({ line: { seg: { feed: [{ kind: "rule_group", items: [
      { item: { id: "older" } }, { item: { id: "late" } },
    ] }] } } });
    expect(displayLines([first, next], [older, late]).slice(0, -1)).toEqual(live);
    expect(first.seg.feed).toBeUndefined();
  });

  it("keeps an unanchored page receipt with the knowledge work even when its clock is later than the final words", () => {
    const first = seg("first", noon(1), [{ kind: "tool", id: "write", images: [],
      use: { id: "write", seq: 2, kind: "tool_use", role: "assistant", tool_name: "knowledge_patch" } }]);
    first.seg.answer = { id: "reply", seq: 3, kind: "text", role: "assistant", text: "Saved", ts: ago(noon(1, 2)) };
    const page = memory("late", noon(1, 4), "Guide");
    const result = displayLines([first], [page, page]).filter((row) => row.kind !== "day");
    expect(result).toMatchObject([{ kind: "chat", line: { seg: { feed: [{ item: page }] } } }]);
  });

  it("keeps independent events and the next day's receipts in sight outside a folded round", () => {
    const first = seg("first", noon(3));
    first.seg.user!.rawInput = [{ id: "one", seq: 1, kind: "text", role: "user" }];
    first.seg.end = ago(noon(3, 3));
    const hidden = seg("round", noon(1));
    hidden.seg.user!.rawInput = [{ id: "two", seq: 8, kind: "text", role: "user" }];
    const background: ChatLine = { kind: "rollover", id: "folded", live: false, lines: [hidden] };
    const result = displayLines([first, background], [
      { ...memory("tomorrow", noon(2), "Unrelated"), after_seq: 5 },
      rule("outside", noon(3, 6), "Independent rule"),
      feed("morning", noon(3, 7), "brief"),
      rule("visible", noon(1, 1), "A visible rule"),
    ]);
    expect(result.filter((row) => row.kind === "day")).toHaveLength(3);
    expect(result.filter((row) => row.kind !== "day").map((row) => row.id))
      .toEqual(["first", "feed-outside", "feed-morning", "feed-tomorrow", "folded", "feed-visible"]);
  });

  it("keeps a single rule with in-place undo and retains an orphan undo whose original is outside the window", () => {
    const out = displayLines(
      [],
      [
        rule("r1", noon(1, 1), "Solo rule"),
        rule("u1", noon(1, 2), "Solo rule", "undone", "r1"),
        rule("u_orphan", noon(1, 3), "Older rule", "undone", "r_missing"),
      ],
    ).filter((row) => row.kind !== "day");

    expect(out).toHaveLength(2);
    expect(out[0].kind === "feed" && out[0].item.id === "r1" && out[0].undone).toBe(true);
    expect(out[1].kind === "feed" && out[1].item.id === "u_orphan" && !out[1].undone).toBe(true);
  });

  it("keeps a rule and a knowledge page of one turn as two lines, so that the new rule stays open", () => {
    const out = displayLines([], [memory("m1", noon(1, 1), "A page"), rule("r1", noon(1, 2), "A rule")]).filter((row) => row.kind !== "day");
    expect(out.map((row) => row.kind === "feed" && row.item.id)).toEqual(["m1", "r1"]);
  });

  it("does not merge receipts across a day divider", () => {
    const out = displayLines([], [rule("r_y", noon(2), "Yesterday"), rule("r_t", noon(1), "Today")]);
    expect(out.filter((r) => r.kind === "rule_group")).toHaveLength(0);
    expect(out.filter((r) => r.kind === "feed")).toHaveLength(2);
  });
});
