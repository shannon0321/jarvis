// The shared chat as its owner reads it: the room's lines and, merged in by time, the owner's own conversation with their
// assistant about it (server/internal/assistant/rooms/roomagent), which only they see. Pure, so it is tested without a DOM.
import { cardOf, foldCards, questionOf, type RoomCard, type TalkLine } from "../../lib/room-talk";
import type { ChatLine, Step } from "../../lib/timeline-types";
import { workToolFailed } from "../../lib/tool-outcome";
import { personaCall } from "../../lib/turn-labels";
import type { Item } from "../../lib/types";
import { workBlocks, type WorkGroupNode, type WorkNode } from "../../lib/work-groups";

/** The source of the messages that only bring the room's lines into the assistant's conversation (proto.SourceRoom): the
 *  lines themselves are on screen already. */
const ROOM_SOURCE = "room";
/** Assistants that go on among themselves longer than this fold into one line, in a chat of two. */
const CHATTER = 3;
/** In a group: this many lines in a row by two or more assistants. */
const GROUP_CHATTER = 3;
/** The same speaker within this goes on under the same name. */
const JOINS_MS = 180_000;
/** Lines held for the owner to decide about (assistantwire.RoomHeld…): shown with the reason, only to them. */
const KEPT = new Set(["for_assistant", "private", "secret"]);

/** Words only the owner sees: their own, their assistant's, or a notice or an error of that conversation. */
export interface Words { id: string; by: "owner" | "assistant" | "note"; text: string; ts?: string; images?: Item[] }
export type Block = { kind: "words"; words: Words } | { kind: "work"; id: string; ts?: string; group: WorkGroupNode };

export type Row =
  | { kind: "event"; key: string; line: TalkLine }
  /** A line somebody said, or a task's card. */
  | { kind: "said"; key: string; line: TalkLine; mine: boolean; joins: boolean; card?: RoomCard }
  /** A question an assistant asks for a yes from some: the roll call. */
  | { kind: "ask"; key: string; line: TalkLine; mine: boolean }
  /** A line of a kind a newer version writes. */
  | { kind: "newer"; key: string; line: TalkLine; mine: boolean }
  /** A line of ours held for the owner to decide about. */
  | { kind: "kept"; key: string; line: TalkLine }
  /** Assistants sorting something out, in one line that opens. */
  | { kind: "fold"; key: string; rows: Row[]; sides: string[]; count: number }
  | { kind: "private"; key: string; words: Words[] }
  | { kind: "work"; key: string; group: WorkGroupNode };

const firstTs = (node: WorkNode): string | undefined =>
  node.kind === "group" ? node.children.map(firstTs).find(Boolean) : "item" in node.step ? node.step.item.ts : "use" in node.step ? node.step.use.ts : undefined;

/** A call that put words into the chat: they stand in it as the assistant's line, so no step says it again. */
const saidInChat = (step: Step) => step.kind === "tool" && Boolean(step.result) && !workToolFailed(step.result) && personaCall(step.use)?.tool.did === "chat_change";

/** The assistant's private conversation as blocks: what the owner wrote there, what the assistant did and wrote. */
export function privateBlocks(lines: readonly ChatLine[]): Block[] {
  return lines.flatMap((line): Block[] => {
    if (line.kind === "supervision" || line.kind === "rollover") return privateBlocks(line.lines);
    if (line.kind === "apiError" || line.kind === "notice") return line.item.text ? [{ kind: "words", words: { id: line.item.id, by: "note", text: line.item.text, ts: line.item.ts } }] : [];
    if (line.kind !== "segment") return [];
    const { seg, live } = line, user = seg.user, out: Block[] = [];
    // what Persona itself typed in, as a note about a task, is not for the reader of a shared chat
    if (user && !user.injected && user.source?.kind !== ROOM_SOURCE && (user.text || user.images.length)) {
      out.push({ kind: "words", words: { id: user.id, by: "owner", text: user.text, ts: user.ts, images: user.images } });
    }
    for (const node of workBlocks(seg.steps.filter((step) => !saidInChat(step)), { live, turnStart: seg.start })) {
      if (node.kind === "group") out.push({ kind: "work", id: node.id, ts: firstTs(node), group: node });
      else if (node.step.kind === "text" && node.step.item.text) out.push({ kind: "words", words: { id: node.step.id, by: "assistant", text: node.step.item.text, ts: node.step.item.ts } });
    }
    if (seg.answer?.text) out.push({ kind: "words", words: { id: seg.answer.id, by: "assistant", text: seg.answer.text, ts: seg.answer.ts } });
    return out;
  });
}

function rowOf(line: TalkLine, me: string): Row | undefined {
  // words that wait for the owner's pick stand on their card over the box, and once is enough
  if (line.held === "owner") return undefined;
  const mine = line.side === me;
  // that a question is over is said by the question itself
  if (line.kind === "event") return line.body.what === "closed" ? undefined : { kind: "event", key: line.id, line };
  if (questionOf(line)) return { kind: "ask", key: line.id, line, mine };
  if (mine && line.held && KEPT.has(line.held)) return { kind: "kept", key: line.id, line };
  if (line.kind === "said") return { kind: "said", key: line.id, line, mine, joins: false };
  const card = cardOf(line);
  if (card) return { kind: "said", key: line.id, line, mine, joins: false, card };
  return line.kind === "task" ? undefined : { kind: "newer", key: line.id, line, mine };
}

/** A line of an assistant's chatter: said by one, to nobody in particular, and nothing the owner decided or holds. */
const chatter = (row: Row) => row.kind === "said" && !row.card && Boolean(row.line.assistant) && !row.line.held && !row.line.sending && row.line.body.decided !== true;

/** Folds a run of such lines into one, the last of them left in sight; what the owner's assistant did between them folds
 *  with them. In a chat of two, more than CHATTER lines. In a group, GROUP_CHATTER or more by two or more assistants, and
 *  their cards between them fold too: the strip over the chat shows the open ones. */
function fold(rows: Row[], group: boolean): Row[] {
  const goesOn = (row: Row) => chatter(row) || row.kind === "work" || group && row.kind === "said" && Boolean(row.card);
  const out: Row[] = [];
  for (let i = 0; i < rows.length;) {
    if (!chatter(rows[i])) { out.push(rows[i++]); continue; }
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

/** A speaker who goes on within three minutes has no second name over their words. */
function joined(rows: Row[]): Row[] {
  return rows.map((row, i): Row => {
    const before = rows[i - 1];
    if (row.kind === "fold") return { ...row, rows: joined(row.rows) };
    if (row.kind !== "said" || before?.kind !== "said" || speaker(before) !== speaker(row)) return row;
    return Date.parse(row.line.at) - Date.parse(before.line.at) < JOINS_MS ? { ...row, joins: true } : row;
  });
}

/** The chat's rows: the lines of the room, and the owner's private ones where their time puts them. `older`: the room has lines
 *  before these, so what came before the first of them waits with them. */
export function timeline(lines: readonly TalkLine[], blocks: readonly Block[], me: string, older: boolean, group = false): Row[] {
  const from = older && lines.length ? Date.parse(lines[0].at) : -Infinity;
  const at = (block: Block) => Date.parse((block.kind === "words" ? block.words.ts : block.ts) ?? "") || Infinity;
  const waiting = blocks.filter((block) => at(block) >= from).map((block, order) => ({ block, order })).sort((a, b) => at(a.block) - at(b.block) || a.order - b.order);
  const rows: Row[] = [];
  let next = 0;
  const place = ({ block }: { block: Block }) => {
    if (block.kind === "work") return void rows.push({ kind: "work", key: `work:${block.id}`, group: block.group });
    const last = rows.at(-1);
    if (last?.kind === "private") rows[rows.length - 1] = { ...last, words: [...last.words, block.words] };
    else rows.push({ kind: "private", key: `private:${block.words.id}`, words: [block.words] });
  };
  for (const line of foldCards(lines)) {
    const row = rowOf(line, me);
    if (!row) continue;
    for (; next < waiting.length && at(waiting[next].block) <= Date.parse(line.at); next++) place(waiting[next]);
    rows.push(row);
  }
  for (; next < waiting.length; next++) place(waiting[next]);
  return joined(fold(rows, group));
}
