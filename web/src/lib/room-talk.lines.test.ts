import { describe, expect, it } from "vitest";
import samples from "../../../spec/fixtures/wire/rooms.json";
import * as talkOf from "./room-talk";
import type { RoomLine, RoomRow } from "./types";

const ROOM = samples.find((one) => one.name === "room_row_open")!.input as unknown as RoomRow;
const ME = ROOM.me, BOB = ROOM.people[1].side;

const said = (seq: number | undefined, text: string, side = BOB, more: Partial<RoomLine> = {}): RoomLine =>
  ({ id: `line_${seq ?? text}`, ...(seq !== undefined && { seq }), kind: "said", side, at: "2026-01-02T03:04:05Z", body: { text }, ...more });
const card = (seq: number, state: string, side = ME, id = "card_1", todo?: string): RoomLine =>
  ({ id: `line_${seq}`, seq, kind: "task", side, assistant: true, at: "2026-01-02T03:04:05Z", body: { card: id, title: "Check", state }, ...(todo && { todo_id: todo }) });

describe("a page of lines", () => {
  it("reads the hub's sample, keeping a kind a newer version writes and leaving out what cannot be read", () => {
    const sample = samples.find((one) => one.name === "room_lines_page")!.input as { lines: unknown[]; more: boolean };
    const page = talkOf.decodeRoomLines({ ...sample, lines: [...sample.lines, { id: "x" }] })!;
    expect([page.more, page.lines.length, page.lines[3].kind, page.lines[4].held]).toEqual([true, 5, "poll_v2", "five_seconds"]);
    expect([page.lines[1].human_mentions, page.lines[4].reply_to]).toEqual([["side_0000000000000000000000a1"], "line_000000000000000000000002"]);
    expect(page.lines[4].body.attachments).toEqual([{ name: "notes.txt", mime: "text/plain; charset=utf-8", size: 2 }]);
    const malformed = { ...page.lines[4], body: { text: "hello", attachments: [null] } };
    expect(talkOf.decodeRoomLines({ lines: [malformed], more: false })?.lines[0].body).toMatchObject({ text: "hello", attachments: undefined });
    expect(talkOf.decodeRoomLines({ lines: [] })).toBeUndefined();
  });

  it("shows a task card where it began, as its newest line says, and takes away one that is gone", () => {
    const lines: talkOf.TalkLine[] = [card(1, "working"), said(2, "hello"), card(3, "waiting"), card(4, "working", BOB), card(5, "done", ME, "card_1", "todo_1"), card(6, "working", ME, "card_2"), card(7, "gone", ME, "card_2")];
    const shown = talkOf.foldCards(lines);
    expect(shown.map((line) => [line.id, talkOf.cardOf(line)?.state ?? talkOf.saidText(line)])).toEqual([["line_1", "done"], ["line_2", "hello"], ["line_4", "working"]]);
    // what did not change is the same object, so that it is drawn once
    expect(shown[1]).toBe(lines[1]);
  });
});

describe("a group's page", () => {
  it("reads the hub's sample: what a question holds and what was agreed", () => {
    const sample = samples.find((one) => one.name === "room_lines_group")!.input as unknown as { lines: object[]; more: boolean; top: object };
    const page = talkOf.decodeRoomLines(sample)!;
    const ask = page.lines.find((line) => line.kind === "ask")!;
    expect(talkOf.questionOf(ask)).toMatchObject({ question: "Can the change start at 22:00?", if_yes: "Start at 22:00" });
    expect([ask.ask?.over, ask.ask?.agreed, ask.ask?.answers.map((one) => one.person), page.top]).toEqual([true, true, [undefined, true], sample.top]);
    // what cannot be read of a question or of what was agreed is left out; the lines stay
    const broken = talkOf.decodeRoomLines({ ...sample, lines: [{ ...sample.lines[1], ask: { answers: "none" } }], top: { ask: 1 } })!;
    expect([broken.lines.length, broken.lines[0].ask, broken.top]).toEqual([1, undefined, undefined]);
  });
});
