// The shared chat as its owner reads it: the room's lines and, merged in by time, the owner's own conversation with their
// assistant about it (server/internal/assistant/rooms/roomagent), which only they see. Pure, so it is tested without a DOM.
import { cardOf, foldCards, questionOf, type RoomCard, type TalkLine } from "../../lib/room-talk";
import type { OutboxEntry } from "../../lib/outbox";
import type { AnsweredCard } from "../../lib/store";
import { stepPosition, type ChatLine, type Step } from "../../lib/timeline-types";
import { roomActivity, type RoomActivity } from "../../lib/room-activity";
import { exchangeSteps } from "../../lib/turn-segments";
import { reconcileDispatchSteps, type WorkCallOutcomes } from "../../lib/work-actions";
import { workToolFailed } from "../../lib/tool-outcome";
import { isOwnMessage } from "../../lib/turn-input";
import { personaCall } from "../../lib/turn-labels";
import type { Item, RoomTaskSummary } from "../../lib/types";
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
interface RoomTurn { id: string; steps: Step[]; start?: string; live: boolean; calls: WorkCallOutcomes }
type PrivateBlock = { id: string; ts?: string } & (
  | { kind: "words"; words: Words }
  | { kind: "work"; group: WorkGroupNode }
  | { kind: "kept"; line: TalkLine }
  | { kind: "question"; need: string }
  | { kind: "answered"; card: AnsweredCard }
  | { kind: "unsent"; entry: OutboxEntry }
);

type ActivityStep = { kind: "activity"; id: string; ts?: string; turn: RoomTurn; step: Step };
export type Block = PrivateBlock | ActivityStep;

export type Row =
  | { kind: "activity"; key: string; turn: string; group: WorkGroupNode; activity: RoomActivity; calls: WorkCallOutcomes; adjacent?: boolean }
  | { kind: "event"; key: string; line: TalkLine }
  | { kind: "goal"; key: string; task: RoomTaskSummary }
  /** A line somebody said, or a task's card. */
  | { kind: "said"; key: string; line: TalkLine; mine: boolean; joins: boolean; card?: RoomCard }
  /** A question an assistant asks for a yes from some: the roll call. */
  | { kind: "ask"; key: string; line: TalkLine; mine: boolean }
  /** A line of a kind a newer version writes. */
  | { kind: "newer"; key: string; line: TalkLine; mine: boolean }
  /** Assistants sorting something out, in one line that opens. */
  | { kind: "fold"; key: string; rows: Row[]; sides: string[]; count: number }
  | { kind: "private"; key: string; blocks: PrivateBlock[] };

const firstTs = (node: WorkNode): string | undefined =>
  node.kind === "group" ? node.children.map(firstTs).find(Boolean) : stepPosition(node.step).ts;

/** A call that put words into the chat: they stand in it as the assistant's line, so no step says it again. */
const saidInChat = (step: Step) => step.kind === "tool" && Boolean(step.result) && !workToolFailed(step.result) && personaCall(step.use)?.tool.did === "chat_change";

/** Keep public-turn steps in order until we know where other speakers and owner decisions break the run. */
export function privateBlocks(lines: readonly ChatLine[]): Block[] {
  return lines.flatMap((line): Block[] => {
    if (line.kind !== "segment") return [];
    const { seg, live } = line, user = seg.user, out: Block[] = [];
    if (!user) return [];
    const roomTurn = user.source?.kind === ROOM_SOURCE && user.source.turn_id;
    if (roomTurn) {
      const steps = exchangeSteps(seg).filter((step) => !saidInChat(step));
      const turn = { id: roomTurn, steps, start: seg.start, live, calls: reconcileDispatchSteps(steps) };
      return steps.map((step) => ({ kind: "activity", id: step.id, ts: stepPosition(step).ts, step, turn }));
    }
    if (!isOwnMessage(user) || !user.text && !user.images.length) return [];
    out.push({ kind: "words", id: user.id, ts: user.ts, words: { by: "owner", text: user.text, images: user.images } });
    for (const node of workBlocks(seg.steps.filter((step) => !saidInChat(step)), { live, turnStart: seg.start })) {
      if (node.kind === "group") out.push({ kind: "work", id: node.id, ts: firstTs(node), group: node });
      else if (node.step.kind === "text" && node.step.item.text) out.push({ kind: "words", id: node.step.id, ts: node.step.item.ts, words: { by: "assistant", text: node.step.item.text } });
    }
    if (seg.answer?.text) out.push({ kind: "words", id: seg.answer.id, ts: seg.answer.ts, words: { by: "assistant", text: seg.answer.text } });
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
  const goesOn = (row: Row) => chatter(row) || row.kind === "activity" && !row.group.live && !row.activity.attention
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
    if (row.kind === "activity") {
      const next = rows[i + 1];
      return { ...row, adjacent: next?.kind === "said" && next.mine && next.line.assistant && !next.card };
    }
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
    || block.kind === "work" && block.group.live || block.kind === "activity" && block.turn.live).sort((a, b) => at(a) - at(b));
  const rows: Row[] = [];
  let next = 0;
  const run: ActivityStep[] = [];
  const flush = () => {
    if (!run.length) return;
    const { turn } = run[0];
    const live = turn.live && run.at(-1)!.step === turn.steps.at(-1);
    const turnStart = run[0].step === turn.steps[0] ? turn.start : run[0].ts;
    for (const node of workBlocks(run.map(({ step }) => step), { live, turnStart })) {
      if (node.kind !== "group") continue;
      const activity = roomActivity(node, turn.calls);
      rows.push({ kind: "activity", key: `activity:${turn.id}:${node.id}`, turn: turn.id, group: node, activity, calls: turn.calls });
    }
    run.length = 0;
  };
  const place = (block: Block) => {
    if (block.kind === "activity") {
      if (run[0]?.turn !== block.turn) flush();
      run.push(block);
      return;
    }
    flush();
    const last = rows.at(-1);
    if (last?.kind === "private") last.blocks.push(block);
    else rows.push({ kind: "private", key: `private:${block.id}`, blocks: [block] });
  };
  for (const line of foldCards(lines)) {
    const row = rowOf(line, me);
    if (!row) continue;
    for (; next < waiting.length && at(waiting[next]) <= Date.parse(line.at); next++) place(waiting[next]);
    if (row.kind === "kept") place(row);
    else { flush(); rows.push(row); }
  }
  for (; next < waiting.length; next++) place(waiting[next]);
  flush();
  return joined(fold(rows, group));
}
