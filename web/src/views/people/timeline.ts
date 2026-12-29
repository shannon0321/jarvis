// The shared chat as its owner reads it: the room's lines and, merged in by time, the owner's own conversation with their
// assistant about it (server/internal/assistant/rooms/roomagent), which only they see. Pure, so it is tested without a DOM.
import { cardOf, foldCards, questionOf, type RoomCard, type TalkLine } from "../../lib/room-talk";
import type { ResumedDecision } from "../../lib/continuity-wire";
import type { Echo } from "../../lib/decision-echo";
import type { OutboxEntry } from "../../lib/outbox";
import type { AnsweredCard } from "../../lib/store";
import { stepPosition, type ChatLine, type Step } from "../../lib/timeline-types";
import { workToolFailed } from "../../lib/tool-outcome";
import { personaCall } from "../../lib/turn-labels";
import type { ExternalDecision, Item } from "../../lib/types";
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
export interface Words { by: "owner" | "assistant" | "note"; text: string; images?: Item[] }
export type Block = { id: string; ts?: string } & (
  | { kind: "words"; words: Words }
  | { kind: "work"; group: WorkGroupNode }
  | { kind: "kept"; line: TalkLine }
  | { kind: "question"; need: string }
  | { kind: "decision"; decisions: readonly ResumedDecision[]; line?: string; echo?: Echo["state"] }
  | { kind: "answered"; card: AnsweredCard }
  | { kind: "unsent"; entry: OutboxEntry }
);

export type Row =
  | { kind: "event"; key: string; line: TalkLine }
  /** A line somebody said, or a task's card. */
  | { kind: "said"; key: string; line: TalkLine; mine: boolean; joins: boolean; card?: RoomCard }
  /** A question an assistant asks for a yes from some: the roll call. */
  | { kind: "ask"; key: string; line: TalkLine; mine: boolean }
  /** A line of a kind a newer version writes. */
  | { kind: "newer"; key: string; line: TalkLine; mine: boolean }
  /** Assistants sorting something out, in one line that opens. */
  | { kind: "fold"; key: string; rows: Row[]; sides: string[]; count: number }
  | { kind: "private"; key: string; blocks: Block[] };

const firstTs = (node: WorkNode): string | undefined =>
  node.kind === "group" ? node.children.map(firstTs).find(Boolean) : stepPosition(node.step).ts;

/** A call that put words into the chat: they stand in it as the assistant's line, so no step says it again. */
const saidInChat = (step: Step) => step.kind === "tool" && Boolean(step.result) && !workToolFailed(step.result) && personaCall(step.use)?.tool.did === "chat_change";

/** The assistant's private conversation as blocks: what the owner wrote there, what the assistant did and wrote. */
export function privateBlocks(lines: readonly ChatLine[]): Block[] {
  return lines.flatMap((line): Block[] => {
    if (line.kind !== "segment") return [];
    const { seg, live } = line, user = seg.user, out: Block[] = [];
    if (!user || user.injected || user.source || !user.text && !user.images.length) return [];
    out.push({ kind: "words", id: user.id, ts: user.ts, words: { by: "owner", text: user.text, images: user.images } });
    for (const node of workBlocks(seg.steps.filter((step) => !saidInChat(step)), { live, turnStart: seg.start })) {
      if (node.kind === "group") out.push({ kind: "work", id: node.id, ts: firstTs(node), group: node });
      else if (node.step.kind === "text" && node.step.item.text) out.push({ kind: "words", id: node.step.id, ts: node.step.item.ts, words: { by: "assistant", text: node.step.item.text } });
    }
    if (seg.answer?.text) out.push({ kind: "words", id: seg.answer.id, ts: seg.answer.ts, words: { by: "assistant", text: seg.answer.text } });
    return out;
  });
}

/** Room steps belong to the call that started the turn. Private answers never enter this index. */
export function callWork(lines: readonly ChatLine[]): Map<string, WorkGroupNode[]> {
  const work = new Map<string, WorkGroupNode[]>();
  for (const line of lines) {
    if (line.kind !== "segment") continue;
    const { seg, live } = line;
    const source = seg.user?.source;
    if (source?.kind !== ROOM_SOURCE || !source.turn_id) continue;
    const id = source.turn_id.slice(source.turn_id.lastIndexOf(":") + 1);
    const groups = workBlocks(seg.steps.filter((step) => !saidInChat(step)), { live, turnStart: seg.start })
      .filter((node) => node.kind === "group");
    if (groups.length) work.set(id, [...work.get(id) ?? [], ...groups]);
  }
  return work;
}

/** A release card's answer belongs at the original question, including when the owner kept the words private. */
export function releaseReceipts(room: string, decisions: readonly ExternalDecision[], echoes: readonly Echo[],
  away: (question: { id: string; revision: string }) => boolean): Block[] {
  const sending = new Map(echoes.flatMap(({ decisions, state }) => decisions.map((answer) => [answer.id, { answer, state }] as const)));
  return decisions.flatMap((decision): Block[] => {
    if (decision.room_id !== room || !decision.message) return [];
    const { id, created_at: ts, resolved_at } = decision;
    const base = { kind: "decision" as const, id: `question:${id}`, ts };
    const action = decision.card.actions.find((action) => action.id === decision.action_id);
    if ((decision.state === "completed" || decision.state === "dismissed") && resolved_at && action) return [{
      ...base, decisions: [{ id, question: decision.card.title, action_id: action.id, answer: action.label, resolved_at }],
    }];
    const echo = away({ id, revision: decision.state_hash }) && sending.get(id);
    return echo ? [{ ...base, decisions: [echo.answer], echo: echo.state }] : [];
  });
}

function rowOf(line: TalkLine, me: string): Row | Extract<Block, { kind: "kept" }> | undefined {
  // The owner's approval card shows the held words once.
  if (line.held === "owner" || line.kind === "continue") return undefined;
  const mine = line.side === me;
  // that a question is over is said by the question itself
  if (line.kind === "event") return line.body.what === "closed" ? undefined : { kind: "event", key: line.id, line };
  if (questionOf(line)) return { kind: "ask", key: line.id, line, mine };
  if (mine && line.held && KEPT.has(line.held)) return { kind: "kept", id: line.id, ts: line.at, line };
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
  const goesOn = (row: Row) => chatter(row) || row.kind === "private" && row.blocks.every((block) => block.kind === "work" && !block.group.live)
    || group && row.kind === "said" && Boolean(row.card);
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
  const at = (block: Block) => Date.parse(block.ts ?? "") || Infinity;
  const waiting = blocks.filter((block) => at(block) >= from || block.kind === "question" || block.kind === "unsent"
    || block.kind === "decision" && (block.echo || block.decisions.some(({ resolved_at }) => Date.parse(resolved_at ?? "") >= from))
    || block.kind === "work" && block.group.live).sort((a, b) => at(a) - at(b));
  const rows: Row[] = [];
  let next = 0;
  const place = (block: Block) => {
    const last = rows.at(-1);
    if (last?.kind === "private") last.blocks.push(block);
    else rows.push({ kind: "private", key: `private:${block.id}`, blocks: [block] });
  };
  for (const line of foldCards(lines)) {
    const row = rowOf(line, me);
    if (!row) continue;
    for (; next < waiting.length && at(waiting[next]) <= Date.parse(line.at); next++) place(waiting[next]);
    if (row.kind === "kept") place(row);
    else rows.push(row);
  }
  for (; next < waiting.length; next++) place(waiting[next]);
  return joined(fold(rows, group));
}
