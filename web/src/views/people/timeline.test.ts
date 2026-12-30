// The chat as its owner reads it: the room's lines, the owner's private conversation merged in by time, the assistants'
// long exchanges folded, and speakers who go on under one name.
import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import { chatLines } from "../../lib/chat-lines";
import type { TalkLine } from "../../lib/room-talk";
import type { Item } from "../../lib/types";
import type { WorkNode } from "../../lib/work-groups";
import { privateBlocks, timeline, type Block, type Row } from "./timeline";

const ME = "side_a", BOB = "side_b";
const at = (minute: number) => new Date(Date.UTC(2030, 0, 1, 12, minute)).toISOString();
let seq = 0;
const line = (minute: number, side: string, patch: Partial<TalkLine> = {}): TalkLine =>
  ({ id: `line_${++seq}`, seq, kind: "said", side, at: at(minute), body: { text: `t${seq}` }, ...patch });
const bot = (minute: number, side: string, patch: Partial<TalkLine> = {}) => line(minute, side, { assistant: true, ...patch });
const words = (minute: number, text: string): Block => ({ kind: "words", id: text, ts: at(minute), words: { by: "owner", text } });

const shape = (rows: Row[]): string[] => rows.map((row) =>
  row.kind === "said" ? `${row.card ? "card" : row.line.body.text}${row.joins ? "+" : ""}`
  : row.kind === "private" ? `private(${row.blocks.map((block) => block.kind === "words" ? block.words.text : block.kind).join(",")})`
  : row.kind === "fold" ? `fold(${shape(row.rows).join(",")};${row.count})`
  : row.kind);

describe("the owner's private conversation", () => {
  const item = (n: number, role: string, kind: string, more: Partial<Item> = {}) => ({ id: `i${n}`, seq: n, ts: at(n), role, kind, ...more }) as Item;

  it("keeps room work without repeating public words alongside a private exchange", () => {
    const items = [
      item(1, "user", "text", { text: "the room's lines", source: { kind: "room", turn_id: "room:test:call" } as Item["source"] }),
      item(2, "assistant", "tool_use", { tool_name: "mcp__persona__knowledge_search", tool_use_id: "t1", tool_input: { query: "x" } }),
      item(3, "user", "tool_result", { tool_use_id: "t1", text: "one page" }),
      item(4, "assistant", "text", { text: "Looked it up." }),
      item(5, "user", "text", { text: "Can we promise it?" }),
      item(6, "assistant", "text", { text: "Yes." }),
      // Persona's own note about a task, and the answer it got
      item(7, "user", "text", { text: "1 task needs you", injected: { kind: "system", state: "supervise", line: "1 task needs you" } as Item["injected"] }),
      item(8, "assistant", "text", { text: "I have seen to it." }),
    ];
    const blocks = privateBlocks(chatLines(items, { role: "assistant" }));
    const rows = timeline([], blocks, ME, false);
    expect(shape(rows)).toEqual(["activity", "private(Can we promise it?,Yes.)"]);
    expect(rows[1].kind === "private" && rows[1].blocks.map((block) => block.kind === "words" && block.words.by)).toEqual(["owner", "assistant"]);
  });

  it("does not say again as a step what the assistant wrote into the chat; what it read and what failed stay", () => {
    const used = (n: number, id: string, tool: string, result: Partial<Item> = {}) => [
      item(n, "assistant", "tool_use", { tool_name: `mcp__persona__${tool}`, tool_use_id: id, tool_input: { text: "Both done." } }),
      item(n + 1, "user", "tool_result", { tool_use_id: id, text: "ok", ...result }),
    ];
    const items = [
      item(1, "user", "text", { text: "the room's lines", source: { kind: "room", turn_id: "room:test:call" } as Item["source"] }),
      ...used(2, "r1", "room_read"),
      ...used(4, "s1", "room_send", { outcome: { status: "failed" } as Item["outcome"] }),
      ...used(6, "s2", "room_send"),
    ];
    const names = (node: WorkNode): string[] => node.kind === "group" ? node.children.flatMap(names) : node.step.kind === "tool" ? [node.step.use.tool_use_id!] : [];
    const blocks = privateBlocks(chatLines(items, { role: "assistant" }));
    const rows = timeline([], blocks, ME, false);
    expect(rows.flatMap((row) => row.kind === "activity" ? names(row.group) : [row.kind])).toEqual(["r1", "s1"]);
    expect(rows[0]).toMatchObject({ activity: { label: t("rooms.message_failed") } });
  });

  const turn = item(1, "user", "text", { text: "Input", source: { kind: "room", turn_id: "room:test:call" } as Item["source"] });
  const thought = (n: number) => item(n, "assistant", "thinking", { text: "Private summary" });
  const notice = (n: number, delivery: string, patch: Partial<Item["work_receipt"]> = {}) => [
    item(n, "assistant", "tool_use", { tool_name: "mcp__persona__agent_send", tool_use_id: "call" + n, tool_input: { text: "Private", session_id: "main" } }),
    item(n + 1, "user", "tool_result", { tool_use_id: "call" + n, text: "ok",
      work_receipt: { v: 1, tool: "agent_send", delivery, input_id: "input", machine_id: "server", session_id: "main", ...patch } }),
  ];
  const work = (items: Item[], live = false) => privateBlocks(chatLines([turn, ...items], { role: "assistant", live }));

  it("breaks stretches at other speakers, decisions, goals and prose, leaving only the tail live", () => {
    const goal = bot(7, ME, { id: "goal", kind: "room_task", room_task: {
      room_task_id: "goal", creator_side: ME, title: "Test", goal: "Verify", acceptance: "Passed",
      state: "in_progress", rev: 1, updated_seq: 2, steps: [],
    } });
    const steps = [thought(2), thought(4), thought(6), thought(8), item(9, "assistant", "text", { text: "Draft" }), thought(10)];
    const blocks = [...work(steps, true), { kind: "question", id: "question", need: "decision", ts: at(5) } as const];
    const rows = timeline([line(3, BOB), goal], blocks, ME, false);
    expect(rows.map((row) => row.kind)).toEqual(["activity", "said", "activity", "private", "activity", "goal", "activity", "activity"]);
    expect(rows.flatMap((row) => row.kind === "activity" ? [row.group.live] : [])).toEqual([false, false, false, false, true]);
    expect(new Set(rows.map((row) => row.key)).size).toBe(rows.length);
    expect(timeline([line(11, BOB)], work(steps), ME, true)).toHaveLength(1);
    expect(timeline([], work([item(2, "assistant", "text", { text: "Only words" })]), ME, false)).toEqual([]);
  });

  it("keeps one silent stretch in chatter without counting it and keeps failed and live sends outside", () => {
    const lines = [bot(0, BOB), bot(4, ME), bot(5, BOB), bot(6, ME)];
    const rows = timeline(lines, work([thought(2)]), ME, false);
    expect(rows[0]).toMatchObject({ kind: "fold", count: 3, sides: [BOB, ME] });
    expect(rows[0].kind === "fold" && rows[0].rows[1].kind).toBe("activity");
    for (const blocks of [work([thought(2)], true), work(notice(2, "failed"))]) {
      expect(timeline(lines, blocks, ME, false)[1].kind).toBe("activity");
    }
  });

  it.each([
    ["delivered", {}, "rooms.notified_main"],
    ["visible", { session_id: "other" }, "rooms.message_sent"],
    ["accepted", {}, "chat-a2acard.delivery_unconfirmed"],
    ["waiting", {}, "rooms.message_queued"],
    ["delivered", { machine_id: undefined }, "chat-a2acard.delivery_unconfirmed"],
    ["visible", { input_id: undefined }, "chat-a2acard.delivery_unconfirmed"],
    ["failed", {}, "rooms.message_failed"],
  ] as const)("describes %s from its receipt, never the intended target alone (%j)", (delivery, patch, key) => {
    expect(timeline([], work(notice(2, delivery, patch)), ME, false)[0]).toMatchObject({ activity: { label: t(key) } });
  });

  it("keeps historical errors visible even when their steps have not loaded", () => {
    const fold = item(2, "assistant", "fold", { fold: {
      items: 2, tools: 1, thoughts: 0, errors: 1, through_seq: 3, through_id: "i3", until: at(3),
      changes: null, tool_names: ["mcp__persona__room_send"],
    } });
    const rows = timeline([bot(0, BOB), bot(4, ME), bot(5, BOB), bot(6, ME)], work([fold]), ME, false);
    expect(rows[1]).toMatchObject({ kind: "activity", activity: { attention: "failed" } });
  });

  it("recognizes peer delivery only with a complete, associated result and an input anchor", () => {
    const use = item(2, "assistant", "tool_use", { tool_name: "mcp__persona__a2a_send", tool_use_id: "peer", tool_input: { text: "Private", session_id: "peer" } });
    const result = (input?: string, full_size?: number) => item(3, "user", "tool_result", { tool_use_id: "peer", full_size,
      text: JSON.stringify({ delivery: "delivered", session_id: "peer", input_id: input }) });
    const status = (response: Item) => timeline([], work([use, response]), ME, false)[0];
    expect(status(result("received"))).toMatchObject({ activity: { label: t("rooms.message_sent") } });
    expect(status(result())).toMatchObject({ activity: { attention: "waiting" } });
    expect(status(result("received", 2000))).toMatchObject({ activity: { attention: "waiting" } });
  });

  it("reconciles a healed retry across posts and keeps every public reply once", () => {
    const lines = [bot(4, ME), bot(5, ME), bot(8, ME)];
    const rows = timeline(lines, work([...notice(2, "failed"), ...notice(6, "visible")]), ME, false);
    expect(rows.map((row) => row.kind)).toEqual(["activity", "said", "said", "activity", "said"]);
    expect(rows[0].kind === "activity" && rows[0].calls.healedIds.size).toBe(1);
    expect(rows[0].kind === "activity" && rows[0].activity.attention).toBeUndefined();
    expect(rows[3]).toMatchObject({ activity: { label: t("rooms.notified_main") } });
  });

  it("omits an internal continuation with no private owner input", () => {
    const receipt = { kind: "system", state: "decision_resumed", line: "Decision resolved",
      decisions: [{ id: "odc_example", question: "Keep the draft?", answer: "Yes" }] } as const;
    const items = [
      item(1, "assistant", "text", { text: "Keep the draft?" }),
      item(2, "user", "text", { text: "Internal continuation", injected: { ...receipt, decisions: [...receipt.decisions] } }),
      item(3, "assistant", "text", { text: "I kept it." }),
    ];
    expect(shape(timeline([], privateBlocks(chatLines(items, { role: "assistant" })), ME, false))).toEqual([]);
  });

  it("respects Persona, peer and owner authorship independently of input delivery", () => {
    const marker = '<persona-context kind="message-source">{"kind":"system","author":"persona"}</persona-context>\n';
    const items = [
      item(1, "user", "text", { text: marker + "Internal record", client_msg_id: "delivery", facets: { input: { via: "queued" } } }),
      item(2, "assistant", "text", { text: "Internal reply" }),
      item(3, "user", "text", { text: "Peer request", from: "peer" }),
      item(4, "user", "text", { text: "🔔 The task “Check export” that this conversation handed out was cancelled (todo_check)" }),
      item(5, "assistant", "text", { text: "Noted." }),
    ];
    const blocks = privateBlocks(chatLines(items, { role: "assistant" }));
    expect(blocks.map((block) => block.id)).toEqual(["i4", "i5"]);
  });
});

describe("the chat's rows", () => {
  it("keeps the shared create anchor between two runs of chatter, never showing internal moves or folding it", () => {
    const anchor = bot(4, ME, { id: "line_goal", kind: "room_task", body: { op: "create" }, room_task: {
      room_task_id: "line_goal", creator_side: ME, title: "Check", goal: "Verify rollout", acceptance: "Passed",
      state: "in_progress", rev: 4, updated_seq: 10, steps: [],
    } });
    const run = [bot(1, ME), bot(2, BOB), bot(3, ME)];
    const rows = timeline([...run, anchor, bot(5, ME, { kind: "room_task", body: { op: "step", room_task_id: anchor.id } }),
      bot(6, BOB), bot(7, ME), bot(8, BOB)], [], ME, false, true);
    expect(rows.map((row) => row.kind)).toEqual(["fold", "said", "goal", "fold", "said"]);
    expect(rows[2].key).toBe(anchor.id);
  });

  it("put the private words where their time is, those next to each other in one frame", () => {
    seq = 0;
    const lines = [line(1, BOB), line(5, BOB), line(9, ME)];
    const rows = timeline(lines, [words(3, "a"), words(4, "b"), words(20, "c")], ME, false);
    expect(shape(rows)).toEqual(["t1", "private(a,b)", "t2", "t3", "private(c)"]);
  });

  it("keep older private words with the older lines while those are not loaded", () => {
    seq = 0;
    expect(shape(timeline([line(5, BOB)], [words(1, "old"), words(6, "new")], ME, true))).toEqual(["t1", "private(new)"]);
  });

  it("fold what assistants settle among themselves beyond three lines, the last left in sight", () => {
    seq = 0;
    const lines = [line(1, BOB), bot(2, ME), bot(3, BOB), bot(4, ME), bot(5, BOB), line(6, ME), bot(7, ME), bot(8, BOB), bot(9, ME)];
    expect(shape(timeline(lines, [], ME, false))).toEqual(["t1", "fold(t2,t3,t4;3)", "t5", "t6", "t7", "t8", "t9"]);
  });

  it("never fold away a person, a card, a decision, a line that waits or the owner's private words", () => {
    seq = 0;
    const lines = [bot(1, ME), bot(2, BOB), bot(3, ME, { body: { text: "go", decided: true } }), bot(4, BOB), bot(5, ME), bot(6, BOB, { kind: "task", body: { card: "c", title: "x", state: "done" } }),
      bot(7, ME), bot(8, BOB), bot(9, ME, { seq: undefined, held: "five_seconds" }), bot(10, BOB), bot(12, ME)];
    expect(shape(timeline(lines, [words(11, "hm")], ME, false)).some((row) => row.startsWith("fold"))).toBe(false);
  });

  it("go on under one name within three minutes of the same speaker, and not beyond", () => {
    seq = 0;
    const lines = [line(1, BOB), line(3, BOB), line(10, BOB), bot(11, BOB), line(12, ME)];
    expect(shape(timeline(lines, [], ME, false))).toEqual(["t1", "t2+", "t3", "t4", "t5"]);
  });

  it("in a group, fold three or more lines in a row by two or more assistants, their cards with them, the last left in sight", () => {
    seq = 0;
    const DAN = "side_d";
    const lines = [line(1, BOB), bot(2, ME), bot(3, ME, { kind: "task", body: { card: "c", title: "Run", state: "waiting" } }), bot(4, BOB), bot(5, DAN),
      line(6, ME), bot(7, ME), bot(8, ME), bot(9, ME), bot(10, ME), line(11, BOB), bot(12, DAN), bot(13, BOB)];
    // three by three assistants fold; one assistant alone, or two lines, do not
    expect(shape(timeline(lines, [], ME, false, true))).toEqual(["t1", "fold(t2,card+,t4;2)", "t5", "t6", "t7", "t8+", "t9+", "t10+", "t11", "t12", "t13"]);
    // a chat of two folds as before: more than three lines, cards breaking the run
    expect(shape(timeline(lines, [], ME, false)).filter((row) => row.startsWith("fold"))).toEqual(["fold(t7,t8+,t9+;3)"]);
  });

  it("show a question as its roll call, and say that it is over only on it", () => {
    seq = 0;
    const lines = [bot(1, ME, { kind: "ask", body: { question: "At 22:00?", people: [BOB] } }), line(2, ME, { kind: "event", body: { what: "closed", ask: "line_1" } }),
      line(3, ME, { kind: "event", body: { what: "started" } }), bot(4, ME, { kind: "ask", body: {} })];
    expect(timeline(lines, [], ME, false, true).map((row) => row.kind)).toEqual(["ask", "event", "newer"]);
  });

  it("show a kept line of ours with the choice, a card as it reads now, and a kind from a newer version", () => {
    seq = 0;
    const lines = [bot(1, ME, { kind: "task", body: { card: "c", title: "Check", state: "working" } }), line(2, BOB, { kind: "poll_v2" }),
      line(3, ME, { seq: undefined, held: "for_assistant" }), bot(4, ME, { kind: "task", body: { card: "c", title: "Check", state: "done" } })];
    const rows = timeline(lines, [], ME, false);
    expect(shape(rows)).toEqual(["card", "newer", "private(kept)"]);
    expect(rows[0].kind === "said" && rows[0].card?.state).toBe("done");
  });
});
