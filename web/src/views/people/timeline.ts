// The shared chat as its owner reads it: the room's lines and, merged in by time, the owner's own conversation with their
// assistant about it (server/internal/assistant/rooms/roomagent), which only they see. Pure, so it is tested without a DOM.
import { cardOf, foldCards, questionOf, type RoomCard, type TalkLine } from "../../lib/room-talk";
import type { OutboxEntry } from "../../lib/outbox";
import type { AnsweredCard } from "../../lib/store";
import type { ChatLine } from "../../lib/timeline-types";
import { exchangeSteps } from "../../lib/turn-segments";
import { isOwnMessage } from "../../lib/turn-input";
import { isTransparentAnswer } from "../../lib/turn-upcast";
import type { Item, RoomTaskSummary } from "../../lib/types";

/** Assistants that go on among themselves longer than this fold into one line, in a chat of two. */
const CHATTER = 3;
/** In a group: this many lines in a row by two or more assistants. */
const GROUP_CHATTER = 3;
/** The same speaker within this goes on under the same name. */
const JOINS_MS = 180_000;
/** Lines held for the owner to decide about (assistantwire.RoomHeld…): shown with the reason, only to them. */
const KEPT = new Set(["for_assistant", "private", "secret"]);

/** Words only the owner sees: their own, their assistant's, or a notice or an error of that conversation. */
export interface Words { by: "owner" | "assistant" | "note"; text: string; images?: Item[] }
export type Block = { id: string; ts?: string; exchange?: string } & (
  | { kind: "words"; words: Words }
  /** The assistant is at the owner's private question. */
  | { kind: "working" }
  | { kind: "kept"; line: TalkLine }
  | { kind: "question"; need: string }
  | { kind: "answered"; card: AnsweredCard }
  | { kind: "unsent"; entry: OutboxEntry }
);

export type Row =
  | { kind: "unread"; key: string }
  | { kind: "event"; key: string; line: TalkLine }
  | { kind: "goal"; key: string; task: RoomTaskSummary }
  /** A line somebody said, or a task's card. */
  | { kind: "said"; key: string; line: TalkLine; mine: boolean; joins: boolean; standalone: boolean; card?: RoomCard }
  /** A question an assistant asks for a yes from some: the roll call. */
  | { kind: "ask"; key: string; line: TalkLine; mine: boolean }
  /** A line of a kind a newer version writes. */
  | { kind: "newer"; key: string; line: TalkLine; mine: boolean }
  /** Assistants sorting something out, in one line that opens. */
  | { kind: "fold"; key: string; rows: Row[]; sides: string[]; count: number }
  | { kind: "private"; key: string; blocks: Block[] };

/** Public turns already have a room line. Only text from an owner's own exchange belongs in the private well. */
export function privateBlocks(lines: readonly ChatLine[]): Block[] {
  return lines.flatMap((line): Block[] => {
    if (line.kind !== "segment") return [];
    const { seg } = line, { user } = seg;
    if (!user || !isOwnMessage(user) || !user.text && !user.images.length) return [];
    const out: Block[] = [{ kind: "words", id: user.id, ts: user.ts, words: { by: "owner", text: user.text, images: user.images } }];
    const steps = exchangeSteps(seg);
    for (const step of steps) {
      if (step.kind === "text" && step.item.text && !isTransparentAnswer(step.item)) out.push({ kind: "words", id: step.id, ts: step.item.ts, exchange: user.id, words: { by: "assistant", text: step.item.text } });
    }
    // words that are being written say it themselves
    if (line.live && out.at(-1)!.id !== steps.at(-1)?.id) out.push({ kind: "working", id: `${user.id}:working`, exchange: user.id });
    return out;
  });
}

function rowOf(line: TalkLine, me: string): Row | Extract<Block, { kind: "kept" }> | undefined {
  if (line.kind === "continue") return undefined;
  if (line.kind === "room_task") {
    const task = line.room_task;
    return task?.room_task_id === line.id ? { kind: "goal", key: line.id, task } : undefined;
  }
  const mine = line.side === me;
  // that a question is over is said by the question itself
  if (line.kind === "event") return line.body.what === "closed" ? undefined : { kind: "event", key: line.id, line };
  if (questionOf(line)) return { kind: "ask", key: line.id, line, mine };
  if (mine && line.held && KEPT.has(line.held)) return { kind: "kept", id: line.id, ts: line.at, line };
  const card = cardOf(line);
  if (line.kind === "said" || card) {
    // Main posts outside a room turn. A quote (reply_to) does not make one a turn reply.
    const standalone = mine && !card && Boolean(line.assistant) && !line.body.answers;
    return { kind: "said", key: line.id, line, mine, joins: false, standalone, card };
  }
  return line.kind === "task" ? undefined : { kind: "newer", key: line.id, line, mine };
}

/** Keep standalone posts visible even after more assistants reply. */
const chatter = (row: Row) => row.kind === "said" && !row.card && !row.standalone && Boolean(row.line.assistant)
  && !row.line.held && !row.line.sending && row.line.body.decided !== true;

/** In a group, the strip keeps ordinary task cards in sight when they fold with the discussion. */
function fold(rows: Row[], group: boolean): Row[] {
  const goesOn = (row: Row) => chatter(row) || group && row.kind === "said" && Boolean(row.card);
  const out: Row[] = [];
  for (let i = 0; i < rows.length;) {
    if (rows[i - 1]?.kind === "unread" || !chatter(rows[i])) { out.push(rows[i++]); continue; }
    let end = i, last = i, said = 0;
    const speakers = new Set<string>();
    for (; end < rows.length && goesOn(rows[end]); end++) {
      const row = rows[end];
      if (row.kind === "said" && chatter(row)) { last = end; said++; speakers.add(row.line.side); }
    }
    if (group ? said >= GROUP_CHATTER && speakers.size > 1 : said > CHATTER) {
      const inside = rows.slice(i, last);
      const sides = [...new Set(inside.flatMap((row) => row.kind === "said" ? [row.line.side] : []))];
      out.push({ kind: "fold", key: `fold:${rows[i].key}`, rows: inside, sides, count: said - 1 });
      out.push(...rows.slice(last, end));
    } else out.push(...rows.slice(i, end));
    i = end;
  }
  return out;
}

const speaker = (row: Row | undefined) => row?.kind === "said" ? `${row.line.side}\n${Boolean(row.line.assistant)}` : undefined;

/** Whether the assistant of `side`, at work, stands under its own last message. After a standalone post it starts anew, as a line does. */
export const underItsOwn = (last: Row | undefined, side: string): boolean =>
  last?.kind === "said" && !last.standalone && last.line.side === side && Boolean(last.line.assistant);

/** A standalone post always starts with its profile. Group continuations within three minutes. */
function joined(rows: Row[]): Row[] {
  return rows.map((row, i): Row => {
    const before = rows[i - 1];
    if (row.kind === "fold") return { ...row, rows: joined(row.rows) };
    if (row.kind !== "said" || row.standalone || before?.kind !== "said" || speaker(before) !== speaker(row)) return row;
    return Date.parse(row.line.at) - Date.parse(before.line.at) < JOINS_MS ? { ...row, joins: true } : row;
  });
}

const startsExchange = (block: Block) =>
  block.kind === "kept" || block.kind === "unsent" || (block.kind === "words" && block.words.by === "owner");

/** The chat's rows: the lines of the room, and the owner's private ones where their time puts them. `older`: the room has lines
 *  before these, so what came before the first of them waits with them. */
export function timeline(lines: readonly TalkLine[], blocks: readonly Block[], me: string, older: boolean, group = false, unread?: string): Row[] {
  const from = older && lines.length ? Date.parse(lines[0].at) : -Infinity;
  const at = (block: Block) => Date.parse(block.ts ?? "") || Infinity;
  const visible = blocks.filter((block) => at(block) >= from || block.kind === "question" || block.kind === "unsent");
  const anchorAt = new Map<string, number>();
  for (const block of visible) {
    if (block.kind === "words" && block.words.by === "owner") anchorAt.set(block.id, at(block));
  }
  const sortAt = (block: Block) => {
    const t = at(block);
    const ownerAt = block.exchange ? anchorAt.get(block.exchange) : undefined;
    return ownerAt === undefined ? t : Math.max(t, ownerAt);
  };
  const waiting = visible.sort((a, b) => sortAt(a) - sortAt(b) || (a.exchange ? 1 : 0) - (b.exchange ? 1 : 0));
  const rows: Row[] = [];
  const exchanges = new Map<string, Extract<Row, { kind: "private" }>>();
  let next = 0;
  const place = (block: Block) => {
    const owner = block.exchange ? exchanges.get(block.exchange) : undefined;
    if (owner) {
      const start = owner.blocks.findIndex((item) => item.id === block.exchange);
      let insert = owner.blocks.length;
      if (start >= 0) {
        for (let i = start + 1; i < owner.blocks.length; i++) {
          if (startsExchange(owner.blocks[i])) { insert = i; break; }
        }
      }
      owner.blocks.splice(insert, 0, block);
      return;
    }
    const last = rows.at(-1);
    const box = last?.kind === "private" ? last : (() => {
      const created: Extract<Row, { kind: "private" }> = { kind: "private", key: `private:${block.id}`, blocks: [] };
      rows.push(created);
      return created;
    })();
    box.blocks.push(block);
    if (block.kind === "words" && block.words.by === "owner") exchanges.set(block.id, box);
  };
  for (const line of foldCards(lines)) {
    const row = rowOf(line, me);
    if (!row) continue;
    for (; next < waiting.length && sortAt(waiting[next]) <= Date.parse(line.at); next++) place(waiting[next]);
    // Break both the speaker run and the private group before the first unread line.
    if (line.id === unread) rows.push({ kind: "unread", key: `unread:${line.id}` });
    if (row.kind === "kept") place(row);
    else rows.push(row);
  }
  for (; next < waiting.length; next++) place(waiting[next]);
  return joined(fold(rows, group));
}
