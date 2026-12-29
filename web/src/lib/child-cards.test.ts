// Child sessions as cards in their parent's chat (#5120): the exchange a card goes in and where among its steps, and that
// the placement holds still while nothing moves it.
import { describe, expect, it } from "vitest";
import { childCall, childCardKey, childPlaces, childSessionOf, childTarget, exchangeStarts, isChildSessionStep, placeChildren, withChildSessions, type ChildPlace } from "./child-cards";
import { sameValue } from "./stable-lines";
import { chatLines } from "./chat-lines";
import { exchangeSteps, segments } from "./turn-segments";
import { type ChatLine, type Step } from "./timeline-types";
import type { Item, Session } from "./types";
import { workBlocks, workTime, type WorkGroupNode } from "./work-groups";

const T0 = Date.parse("2026-11-12T10:00:00Z");
const ts = (s: number) => new Date(T0 + s * 1000).toISOString();
const row = (sid: string, extra: Partial<Session> = {}): Session => ({ machine_id: "m", session_id: sid, title: sid, cwd: "/w", status: "idle", state: "idle", folded_under: "p", ...extra });
const step = (id: string, seq: number, s?: number): Step => ({ kind: "tool", id, use: { id, seq, ...(s !== undefined ? { ts: ts(s) } : {}), role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${id}` }, images: [] });
const ids = (steps: Step[]) => steps.map((s) => s.id);

describe("childPlaces", () => {
  it("places a child by its start, else by when it was first seen updated, and keeps that time", () => {
    const seen = new Map<string, string>();
    expect(childPlaces([row("a", { started_at: ts(5), updated_at: ts(50) }), row("b", { updated_at: ts(20) })], seen)).toEqual([
      { sid: "a", at: ts(5) },
      { sid: "b", at: ts(20) },
    ]);
    // b works on: its updates do not move its card
    expect(childPlaces([row("b", { updated_at: ts(90) })], seen)).toEqual([{ sid: "b", at: ts(20) }]);
  });
});

describe("placeChildren", () => {
  const ex = [{ id: "e1", start: ts(0) }, { id: "e2", start: ts(100) }, { id: "e3", start: ts(200) }];
  const kid = (sid: string, s: number): ChildPlace => ({ sid, at: ts(s) });

  it("puts each child in the exchange going on when it started, oldest first", () => {
    const out = placeChildren(ex, [kid("b", 150), kid("a", 120), kid("c", 10)], false);
    expect(out.get("e1")?.cards.map((c) => c.sid)).toEqual(["c"]);
    expect(out.get("e2")?.cards.map((c) => c.sid)).toEqual(["a", "b"]);
    expect(out.has("e3")).toBe(false);
  });

  it("one that started after the last exchange started is in the latest one", () => {
    expect(placeChildren(ex, [kid("late", 9000)], false).get("e3")?.cards.map((c) => c.sid)).toEqual(["late"]);
  });

  it("one that started before the loaded history waits for it, then goes in the first exchange", () => {
    expect(placeChildren(ex, [kid("old", -500)], false).size).toBe(0);
    expect(placeChildren(ex, [kid("old", -500)], true).get("e1")?.cards.map((c) => c.sid)).toEqual(["old"]);
  });

  it("one without a time goes in the latest exchange; an empty chat draws none", () => {
    expect(placeChildren(ex, [{ sid: "x", at: "" }], false).get("e3")?.cards.map((c) => c.sid)).toEqual(["x"]);
    expect(placeChildren([], [kid("a", 5)], true).size).toBe(0);
  });

  it("an exchange without a known start is passed over", () => {
    expect(placeChildren([{ id: "e1", start: ts(0) }, { id: "e2" }], [kid("a", 50)], false).get("e1")?.cards.map((c) => c.sid)).toEqual(["a"]);
  });

  it("holds the same while nothing moved, in whatever order the children come", () => {
    const a = placeChildren(ex, [kid("a", 120), kid("b", 10)], false);
    const b = placeChildren(ex, [kid("b", 10), kid("a", 120)], false);
    expect(sameValue(a, b)).toBe(true);
    expect(sameValue(placeChildren(ex, [kid("a", 220), kid("b", 10)], false), a)).toBe(false);
  });
});

function placeSteps(steps: Step[], children: ChildPlace[] = []) {
  return withChildSessions(steps, placeChildren([{ id: "e", steps }], children, true).get("e"));
}

describe("withChildSessions", () => {
  const steps = [step("a", 1, 0), step("b", 2, 10), step("c", 3, 30)];

  it("puts each card after the last step that started before it, in the order the children started", () => {
    const out = placeSteps(steps, [{ sid: "k1", at: ts(5) }, { sid: "k2", at: ts(20) }, { sid: "k3", at: ts(25) }]);
    expect(ids(out)).toEqual(["a", "child:k1", "b", "child:k2", "child:k3", "c"]);
    const card = out[1] as Extract<Step, { kind: "child_session" }>;
    expect(isChildSessionStep(card)).toBe(true);
    expect(childSessionOf(card)).toBe("k1");
    // a card the chat's tool rows never draw, known by its own call (what a link brings into view)
    expect(card).toMatchObject({ id: childCall("k1"), sid: "k1", seq: 1, ts: ts(0) });
    expect(isChildSessionStep(steps[0])).toBe(false);
  });

  it("before every step, at the start; after them, at the end; nothing placed, the same array", () => {
    expect(ids(placeSteps(steps, [{ sid: "k", at: ts(-5) }]))).toEqual(["child:k", "a", "b", "c"]);
    expect(ids(placeSteps(steps, [{ sid: "k", at: ts(99) }]))).toEqual(["a", "b", "c", "child:k"]);
    expect(ids(placeSteps([], [{ sid: "k", at: ts(1) }]))).toEqual(["child:k"]);
    expect(placeSteps(steps, undefined)).toBe(steps);
    expect(placeSteps(steps, [])).toBe(steps);
  });

  it("steps without a time are passed over: the card follows the last step known to have started before it", () => {
    expect(ids(placeSteps([step("a", 1, 0), step("x", 2), step("c", 3, 30)], [{ sid: "k", at: ts(10) }]))).toEqual(["a", "child:k", "x", "c"]);
  });

  it("a card at the start of the work leaves the group's key, and so what the reader opened, as it was", () => {
    const without = workBlocks(steps, { live: false });
    const withKid = workBlocks(placeSteps(steps, [{ sid: "k", at: ts(-5) }]), { live: false });
    const g = (n: typeof without) => n.find((x): x is WorkGroupNode => x.kind === "group");
    expect(g(withKid)?.id).toBe(g(without)?.id);
    expect(g(withKid)?.children.length).toBe(4);
  });

  it("a child that started long after the exchange's steps neither splits its work nor lengthens it", () => {
    const group = (n: ReturnType<typeof workBlocks>) => n.filter((x): x is WorkGroupNode => x.kind === "group");
    const without = group(workBlocks(steps, { live: false }));
    const lateSteps = placeSteps(steps, [{ sid: "k", at: ts(9000) }]);
    const late = group(workBlocks(lateSteps, { live: false }));
    expect(late.length).toBe(1);
    expect(late[0].id).toBe(without[0].id);
    expect(workTime(lateSteps).ms).toBe(workTime(steps).ms);
  });

  it("a nested child (a child's own child, folded under the same session) is a card of its own, by its start", () => {
    const out = placeSteps(steps, [{ sid: "kid", at: ts(5) }, { sid: "grandkid", at: ts(12) }]);
    expect(ids(out)).toEqual(["a", "child:kid", "b", "child:grandkid", "c"]);
  });
});

describe("childCardKey", () => {
  it("is the chat's scope and the child", () => {
    expect(childCardKey("m/p:", "k")).toBe("m/p:child:k");
  });
});

describe("exchangeStarts", () => {
  const it_ = (id: string, seq: number, role: Item["role"], kind: Item["kind"], s: number, extra: Partial<Item> = {}): Item => ({ id: `${id}#0`, seq, role, kind, ts: ts(s), ...extra });
  it("lists the exchanges the chat draws with their starts, a quiet round's too", () => {
    const items = [
      it_("u1", 1, "user", "text", 0, { text: "first" }),
      it_("a1", 2, "assistant", "text", 5, { text: "done" }),
      it_("u2", 3, "user", "text", 100, { text: "second" }),
      it_("a2", 4, "assistant", "text", 110, { text: "done too" }),
    ];
    const lines = chatLines(items, { role: "assistant" });
    const starts = exchangeStarts(lines);
    expect(starts.map((e) => e.start)).toEqual([ts(0), ts(100)]);
    const segs = segments(items);
    expect(starts.map((e) => e.id)).toEqual(segs.map((s) => s.id));
    expect(exchangeSteps(segs[0]).length).toBeGreaterThan(0);
    const nested: ChatLine[] = [{ kind: "supervision", id: "r", live: false, lines }];
    expect(exchangeStarts(nested)).toEqual(starts.map((s) => ({ ...s, line: "r", trace: true })));
  });
});

it("uses the Codex launch at its native position and removes later activity for the same thread", () => {
  const ts = "2026-01-01T00:00:00Z";
  const use = (event: string, id: string) => segments([{
    id, seq: 8, ts, role: "assistant", kind: "tool_use", tool_name: "Agent",
    tool_input: { event, agent_thread_id: "native-thread", message: "Verify the release" },
  }])[0].steps[0];
  const child = { sid: "codex:native-thread", thread: "native-thread", at: ts };
  expect(placeSteps([use("started", "native-start")], [child])).toEqual([
    { kind: "child_session", id: "child:codex:native-thread", sid: child.sid, seq: 8, ts, prompt: "Verify the release" },
  ]);
  const end = [use("completed", "native-end")];
  const places = placeChildren([{ id: "first", start: ts }, { id: "later", steps: end }], [child], true);
  expect(withChildSessions(end, places.get("later"))).toEqual([]);
});

it("folds a legacy Codex receipt by its path basename without keeping the encrypted message", () => {
  const time = ts(5);
  const launch = segments([
    { id: "spawn", tool_use_id: "call", seq: 8, ts: time, role: "assistant", kind: "tool_use", tool_name: "spawn_agent",
      tool_input: { message: "gAAAAAB" + "A_".repeat(60) + "=", task_name: "verify_release" } },
    { id: "receipt", tool_use_id: "call", seq: 9, ts: time, role: "user", kind: "tool_result",
      text: '{"task_name":"/root/verify_release"}' },
  ])[0].steps[0];
  const child = { sid: "codex:child", thread: "native-child", taskName: "verify_release", at: time };
  expect(placeSteps([launch], [child])).toEqual([
    { kind: "child_session", id: "child:codex:child", sid: child.sid, seq: 8, ts: time },
  ]);
});

describe("addressed child launches", () => {
  const start = (segment: string, sid?: string): Item => ({
    id: `segment:${segment}:use`, seq: 2, ts: ts(1), role: "assistant", kind: "tool_use", tool_name: "Agent",
    tool_use_id: `segment:${segment}:call`, tool_input: { message: `Review ${segment}` },
    facets: { subagent: { id: "shared", relation: "spawn", name: "review", session_id: sid } },
  });
  const input = (seq: number): Item => ({ id: `ask-${seq}`, seq, ts: ts(seq), role: "user", kind: "text", text: "Review" });
  const child = (sid: string, thread = "shared") =>
    row(sid, { title: "review", agent: "codex", source_thread_id: thread, started_at: ts(90) });
  function replay(items: Item[], rows: Session[]) {
    const lines = chatLines(items, { role: "agent" });
    const places = placeChildren(exchangeStarts(lines), childPlaces(rows, new Map()), true);
    const steps = lines.flatMap((l) => l.kind === "segment" ? [withChildSessions(l.seg.steps, places.get(l.seg.id))] : []);
    return { places, steps, order: steps.map(ids) };
  }

  it("keeps reused native ids local and links each addressed card to its visible line", () => {
    const first = { ...input(1), client_msg_id: "original" };
    const items = [first, start("a", "left"), input(3), { ...start("b", "right"), seq: 4 }];
    const late = replay(items, [child("right")]);
    expect(late.order).toEqual([["segment:a:use"], ["child:right"]]);
    const both = replay(items, [child("right"), child("left")]);
    expect(both.order).toEqual([["child:left"], ["child:right"]]);
    expect(both.steps[0][0]).toMatchObject({ prompt: "Review a", seq: 2 });
    expect(childTarget(both.places, "child:left")).toEqual({ call: "child:left", launch: "segment:a:use", line: "input:original" });
    expect(childTarget(both.places, "segment:b:call")).toEqual(childTarget(both.places, "child:right"));
    const end = { ...start("b", "right"), seq: 4, facets: { subagent: { id: "shared", relation: "result" } } };
    expect(replay([first, start("a", "left"), input(3), end], [child("left")]).order)
      .toEqual([["child:left"], ["segment:b:use"]]);
    const local = { ...end, id: "segment:b:end", seq: 5, tool_use_id: "finish" };
    expect(replay([...items, local], [child("right"), child("left")]).order).toEqual(both.order);
  });

  it("leaves both unaddressed launches visible if a native id recurs across segments", () => {
    const items = [input(1), start("a"), input(3), { ...start("b"), seq: 4 }];
    expect(replay(items, [child("late")]).order).toEqual([["segment:a:use"], ["segment:b:use", "child:late"]]);
  });

  it("never consumes a same-name launch or its prompt without a unique pair", () => {
    const legacy = { ...start("a"), tool_name: "spawn_agent", facets: undefined, tool_input: { task_name: "/root/review", message: "Unrelated" } };
    const refused: Item = { id: "segment:a:error", kind: "tool_result", role: "user", seq: 3, tool_use_id: legacy.tool_use_id, is_error: true };
    expect(replay([input(1), legacy, refused], [child("right")]).order).toEqual([["segment:a:use", "child:right"]]);
    const pair = [input(1), legacy, { ...start("b", "right"), seq: 3 }];
    const out = replay(pair, [child("right")]);
    expect(out.order).toEqual([["segment:a:use", "child:right"]]);
    expect(out.steps[0][1]).toMatchObject({ prompt: "Review b" });
    const rows = [child("left", "x"), child("right", "y")];
    for (const order of [rows, rows.toReversed()]) {
      expect(replay([input(1), legacy], order).order).toEqual([["segment:a:use", "child:left", "child:right"]]);
    }
    expect(replay([input(1), legacy, input(3), { ...legacy, id: "other", seq: 4 }], [child("late")]).order)
      .toEqual([["segment:a:use"], ["other", "child:late"]]);
  });
});
