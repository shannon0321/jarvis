// The chat as its owner reads it: the room's lines, the owner's private conversation merged in by time, the assistants'
// long exchanges folded, and speakers who go on under one name.
import { describe, expect, it } from "vitest";
import { chatLines } from "../../lib/chat-lines";
import type { TalkLine } from "../../lib/room-talk";
import type { Item } from "../../lib/types";
import { privateBlocks, timeline, type Block, type Row } from "./timeline";

const ME = "side_a", BOB = "side_b";
const at = (minute: number) => new Date(Date.UTC(2030, 0, 1, 12, minute)).toISOString();
let seq = 0;
const line = (minute: number, side: string, patch: Partial<TalkLine> = {}): TalkLine =>
  ({ id: `line_${++seq}`, seq, kind: "said", side, at: at(minute), body: { text: `t${seq}` }, ...patch });
const bot = (minute: number, side: string, patch: Partial<TalkLine> = {}) => line(minute, side, { assistant: true, ...patch });
const reply = (minute: number) => {
  const message = bot(minute, ME);
  message.body.answers = "earlier";
  return message;
};
const words = (minute: number, text: string): Block => ({ kind: "words", id: text, ts: at(minute), words: { by: "owner", text } });

const shape = (rows: Row[]): string[] => rows.map((row) =>
  row.kind === "said" ? `${row.card ? "card" : row.line.body.text}${row.joins ? "+" : ""}`
  : row.kind === "private" ? `private(${row.blocks.map((block) => block.kind === "words" ? block.words.text : block.kind).join(",")})`
  : row.kind === "fold" ? `fold(${shape(row.rows).join(",")};${row.count})`
  : row.kind);

describe("the owner's private conversation", () => {
  const item = (n: number, role: string, kind: string, more: Partial<Item> = {}) => ({ id: `i${n}`, seq: n, ts: at(n), role, kind, ...more }) as Item;

  it("shows only the private exchange alongside public messages", () => {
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
    expect(shape(rows)).toEqual(["private(Can we promise it?,Yes.)"]);
    expect(rows[0].kind === "private" && rows[0].blocks.map((block) => block.kind === "words" && block.words.by)).toEqual(["owner", "assistant"]);
  });

  it("drops live, failed and completed calls and thinking without hiding private text", () => {
    const privateInput = item(1, "user", "text", { text: "When?" });
    const work = [
      item(2, "assistant", "thinking", { text: "Hidden summary" }),
      item(3, "assistant", "tool_use", { tool_name: "mcp__persona__room_read", tool_use_id: "read", tool_input: {} }),
      item(4, "user", "tool_result", { tool_use_id: "read", text: "Error", outcome: { status: "failed" } as Item["outcome"] }),
      item(5, "assistant", "tool_use", { tool_name: "mcp__persona__room_send", tool_use_id: "send", tool_input: {} }),
    ];
    const fromRoom = { ...privateInput, source: { kind: "room", turn_id: "room:test:call" } as Item["source"] };
    for (const input of [privateInput, fromRoom]) {
      const items = [input, ...work];
      const blocks = (live: boolean) => privateBlocks(chatLines(items, { live, role: "assistant" }));
      expect(blocks(true).map((b) => b.kind)).toEqual(input === privateInput ? ["words", "working"] : []);
      items.push(item(6, "user", "tool_result", { tool_use_id: "send", text: "Sent" }), item(7, "assistant", "text", { text: "At noon." }));
      expect(blocks(false).map((b) => b.id)).toEqual(input === privateInput ? ["i1", "i7"] : []);
    }
  });

  it("keeps private answers but omits commentary, legacy narration and quiet heartbeats live and on replay", () => {
    const items = [
      item(1, "user", "text", { text: "Check the plan." }),
      item(2, "assistant", "text", { text: "Starting", narration: true }),
      item(3, "assistant", "text", { text: "Tick", codex_heartbeat_quiet: true }),
      item(4, "assistant", "text", { text: "Checking", facets: { progress: { phase: "commentary" } } }),
    ];
    const visible = (live: boolean) => privateBlocks(chatLines(items, { live, role: "assistant" })).map((b) => b.id);
    expect(visible(true)).toEqual(["i1", "i1:working"]);
    items.push(item(5, "assistant", "text", { text: "Ready." }));
    // words that are there say for themselves that it is at it
    expect([visible(true), visible(false)]).toEqual([["i1", "i5"], ["i1", "i5"]]);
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

  it("keeps live working and settled private replies attached to their owner prompt across an interleaved public reply", () => {
    seq = 0;
    const call = line(0, BOB, { body: { text: "@Friday investigate" } });
    const publicReply = bot(2, ME, { body: { text: "Public investigation reply", answers: call.id } });
    const privateItems = [
      item(0, "user", "text", { text: "Room call", source: { kind: "room", turn_id: `room:test:${call.id}` } as Item["source"] }),
      item(1, "assistant", "text", { text: "Public investigation reply" }),
      // Owner sent this private follow-up at minute 1 before the public reply landed at minute 2.
      item(2, "user", "text", { ts: at(1), text: "Report this to Main chat too" }),
    ];

    const liveRows = timeline([call, publicReply], privateBlocks(chatLines(privateItems, { live: true, role: "assistant" })), ME, false);
    expect(shape(liveRows)).toEqual([
      "@Friday investigate",
      "private(Report this to Main chat too,working)",
      "Public investigation reply",
    ]);

    const settledItems = [
      ...privateItems,
      item(3, "assistant", "text", { ts: at(3), text: "Reported to Main chat." }),
    ];
    const settledRows = timeline([call, publicReply], privateBlocks(chatLines(settledItems, { live: false, role: "assistant" })), ME, false);
    expect(shape(settledRows)).toEqual([
      "@Friday investigate",
      "private(Report this to Main chat too,Reported to Main chat.)",
      "Public investigation reply",
    ]);
  });

  it("keeps queued exchanges paired in order and tolerates earlier reply timestamps or unread dividers", () => {
    seq = 0;
    const lines = [line(0, BOB), line(4, BOB)];
    const queuedItems = [
      item(1, "user", "text", { ts: at(1), text: "First question" }),
      item(2, "assistant", "text", { ts: at(5), text: "First answer" }),
      item(3, "user", "text", { ts: at(2), text: "Second question" }),
      item(4, "assistant", "text", { ts: at(6), text: "Second answer" }),
    ];
    const queuedRows = timeline(lines, privateBlocks(chatLines(queuedItems, { role: "assistant" })), ME, false, false, lines[1].id);
    expect(shape(queuedRows)).toEqual([
      "t1",
      "private(First question,First answer,Second question,Second answer)",
      "unread",
      "t2",
    ]);

    const skewedItems = [
      item(1, "user", "text", { ts: at(3), text: "Skewed question" }),
      item(2, "assistant", "text", { ts: at(2), text: "Skewed answer" }),
    ];
    const skewedRows = timeline([line(0, BOB), line(4, BOB)], privateBlocks(chatLines(skewedItems, { role: "assistant" })), ME, false);
    expect(shape(skewedRows)).toEqual(["t3", "private(Skewed question,Skewed answer)", "t4"]);
  });

  it("keeps separate private exchanges across a public line in separate boxes and preserves pagination boundaries", () => {
    seq = 0;
    const lines = [line(0, BOB), line(3, BOB)];
    const twoExchanges = [
      item(1, "user", "text", { ts: at(1), text: "Before update" }),
      item(2, "assistant", "text", { ts: at(4), text: "Reply to first" }),
      item(3, "user", "text", { ts: at(5), text: "After update" }),
      item(4, "assistant", "text", { ts: at(6), text: "Reply to second" }),
    ];
    expect(shape(timeline(lines, privateBlocks(chatLines(twoExchanges, { role: "assistant" })), ME, false))).toEqual([
      "t1",
      "private(Before update,Reply to first)",
      "t2",
      "private(After update,Reply to second)",
    ]);

    // When older room lines are not loaded yet, an exchange whose owner prompt predates the loaded window
    // still shows its reply that falls inside the loaded window.
    const paged = [
      item(1, "user", "text", { ts: at(1), text: "Older question" }),
      item(2, "assistant", "text", { ts: at(5), text: "Newer answer" }),
    ];
    expect(shape(timeline([line(3, BOB)], privateBlocks(chatLines(paged, { role: "assistant" })), ME, true))).toEqual([
      "t3",
      "private(Newer answer)",
    ]);
  });
});

describe("the chat's rows", () => {
  it("keeps the shared create anchor between two runs of chatter, never showing internal moves or folding it", () => {
    const anchor = bot(4, ME, { id: "line_goal", kind: "room_task", body: { op: "create" }, room_task: {
      room_task_id: "line_goal", creator_side: ME, title: "Check", goal: "Verify rollout", acceptance: "Passed",
      state: "in_progress", rev: 4, updated_seq: 10, steps: [],
    } });
    const run = [reply(1), bot(2, BOB), reply(3)];
    const rows = timeline([...run, anchor, bot(5, ME, { kind: "room_task", body: { op: "step", room_task_id: anchor.id } }),
      bot(6, BOB), reply(7), bot(8, BOB)], [], ME, false, true);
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
    const lines = [line(1, BOB), reply(2), bot(3, BOB), reply(4), bot(5, BOB), line(6, ME), reply(7), bot(8, BOB), reply(9)];
    expect(shape(timeline(lines, [], ME, false))).toEqual(["t1", "fold(t2,t3,t4;3)", "t5", "t6", "t7", "t8", "t9"]);
  });

  it.each([false, true])("keeps each standalone local post under its own profile even with a quote (group=%s)", (group) => {
    seq = 0;
    const lines = [
      reply(1),
      bot(2, ME, { body: { text: "Update" } }),
      bot(3, ME, { body: { text: "Checked", outcome: "conclusion" }, reply_to: "line_1" }),
      bot(4, BOB), reply(5),
    ];
    expect(shape(timeline(lines, [], ME, false, group))).toEqual(["t1", "Update", "Checked", "t4", "t5"]);
  });

  it("never fold away a person, a card, a decision, a line that waits or the owner's private words", () => {
    seq = 0;
    const lines = [reply(1), bot(2, BOB), bot(3, ME, { body: { text: "go", answers: "earlier", decided: true } }), bot(4, BOB), reply(5), bot(6, BOB, { kind: "task", body: { card: "c", title: "x", state: "done" } }),
      reply(7), bot(8, BOB), bot(9, ME, { seq: undefined, held: "five_seconds" }), bot(10, BOB), reply(12)];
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
    const lines = [line(1, BOB), reply(2), bot(3, ME, { kind: "task", body: { card: "c", title: "Run", state: "waiting" } }), bot(4, BOB), bot(5, DAN),
      line(6, ME), reply(7), reply(8), reply(9), reply(10), line(11, BOB), bot(12, DAN), bot(13, BOB)];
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

it("keeps the first unread assistant message separate from the neighboring folds", () => {
  const lines = Array.from({ length: 11 }, (_, i) => bot(i, BOB));
  const rows = timeline(lines, [], ME, false, false, lines[5].id);
  expect(rows.map((r) => r.kind)).toEqual(["fold", "said", "unread", "said", "fold", "said"]);
  expect(rows[3]).toMatchObject({ key: lines[5].id, joins: false });
});
