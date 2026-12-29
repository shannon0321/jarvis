import { isPlanItem, planSnapshots, type PlanSnapshot } from "./agent-plan";
import { errorSignature, isRetryText, itemAPIError, type APIErrorInfo } from "./api-errors";
import { foldCompactions, isCompaction } from "./compaction";
import type { ConversationRole } from "./conversation-role";
import { isWorkerSuperviseDigest } from "./injected";
import { sourceKey } from "./message-source";
import { markModelChanges, replyModel } from "./model-change";
import { attachedAgentNotices, taskCalls } from "./task-association";
import { isRoundLine, stepPosition, type ChatLine, type ChatLinesOptions, type Segment } from "./timeline-types";
import { segmentRef, toolAssociations, toolReferences, type ToolAssociations } from "./tool-association";
import { isAnswerText, noticeNeedsOwnLine } from "./turn-content";
import { aboutTasks, inputOrigin, isOwnMessage, isOwnerSupervisionInput, isRolloverBriefInput, isSupervisionInput, isUserInput } from "./turn-input";
import { exchangeSteps, groupSourceLabels, segmentIdentity, projectSegments, segments, taskInventoryPulse, viewFeedbackOnly } from "./turn-segments";
import { supervisionVisible } from "./turn-supervision";
import { interruptNotice, isTransparentAnswer, runtimeRestartPresentation } from "./turn-upcast";
import { addUsage, countUsage, itemUsage, markFirstUsage } from "./turn-usage";
import type { Item, TokenUsage } from "./types";
import { isVisibleExchange } from "./visible-exchanges";

interface Turn {
  id: string;
  /** Your messages and their pictures. */
  users: Item[];
  /** Everything the agent did (no input of yours), the answer included. */
  process: Item[];
  answer?: Item;
  /** Notices that close the exchange visibly ("Interrupted"). */
  trailing: Item[];
  /** Messages and steps in arrival order (how the exchange is drawn). */
  ordered: Item[];
}

export type Block = { kind: "turn"; turn: Turn } | { kind: "row"; item: Item };

/** What woke the idle agent (AGENTS/protocol/protocol.md `wake`): a background task's notice, or a subagent's report as
 *  its call's result. Its work goes on in the exchange it belongs to. */
const isWake = (i: Item) => i.wake === true;

function newTurn(id: string): Turn {
  return { id, users: [], process: [], trailing: [], ordered: [] };
}

/** `relays`: another conversation's message opens a round of its own, as a supervision one does (a queued real message never joins it). */
export function buildBlocks(items: Item[], relays = false): Block[] {
  const blocks: Block[] = [];
  let cur: Turn | null = null;
  let lastUserEntry = "";
  let supervisionRound = false;

  const close = () => {
    if (!cur) return;
    // the answer is the exchange's latest words
    cur.answer = [...cur.process].reverse().find(isAnswerText);
    blocks.push({ kind: "turn", turn: cur });
    cur = null;
  };
  const add = (t: Turn, it: Item, process = true) => {
    if (process) t.process.push(it);
    t.ordered.push(it);
  };

  for (const [i, it] of items.entries()) {
    if (viewFeedbackOnly(it) || taskInventoryPulse(it)) continue;
    if (isUserInput(it)) {
      const entry = it.id.split("#")[0];
      const prev: Item | undefined = cur ? cur.ordered[cur.ordered.length - 1] : undefined;
      // Supervision is a separate round even when queued. A later real message must never join its fold.
      const sameMessage = prev && isUserInput(prev) && entry === lastUserEntry;
      const { origin, supervision: isSupervision, rolloverBrief } = inputOrigin(it);
      const supervision = isSupervision || rolloverBrief ||
        origin.kind === "schedule" || (relays && origin.transport === "relay");
      const supervising = supervisionRound;
      if (cur && (sameMessage || (it.queued && !supervision && !supervising))) {
        cur.users.push(it);
        add(cur, it, false);
      } else {
        close();
        cur = newTurn(it.id);
        cur.users.push(it);
        add(cur, it, false);
      }
      if (!sameMessage) supervisionRound = supervision;
      lastUserEntry = entry;
      continue;
    }
    if (isWake(it)) {
      // The agent's own background work reported back: the same answer goes on (its earlier words stay where they
      // are, the notice is a quiet step of the work that follows). After an interruption, or a recap or a compaction
      // between, the work it woke is an exchange of its own that opens with the notice.
      if (!cur || cur.trailing.length) {
        close();
        cur = newTurn(it.id);
      }
      add(cur, it);
      continue;
    }
    // a compaction is a divider of its own after the exchange; in the middle of work (more of it follows) it stays a
    // step of that work, so an auto-compaction does not split the exchange
    if (isCompaction(it)) {
      const next = items[i + 1];
      if (cur && next && !isUserInput(next)) {
        add(cur, it);
        continue;
      }
      close();
      blocks.push({ kind: "row", item: it });
      continue;
    }
    if (it.kind === "recap") {
      close();
      blocks.push({ kind: "row", item: it });
      continue;
    }
    if (it.kind === "notice" && noticeNeedsOwnLine(it)) {
      // Refusals and diagnostic warnings need their own lines so they stay visible when the work row is collapsed.
      if (!cur) cur = newTurn(it.id);
      cur.trailing.push(it);
      continue;
    }
    if (it.kind === "notice") {
      if (!cur) {
        // e.g. a background command finishing after a recap: part of the (next) work, never its own line
        cur = newTurn(it.id);
        add(cur, it);
      } else if (interruptNotice(it)) {
        cur.trailing.push(it);
      } else {
        add(cur, it);
      }
      continue;
    }
    if (!cur) cur = newTurn(it.id);
    add(cur, it);
  }
  close();
  return blocks;
}

function turnLines(t: Turn, live: boolean, links: ToolAssociations, plans: ReadonlyMap<string, PlanSnapshot>): ChatLine[] {
  const out: ChatLine[] = [];
  // work a wake opened (no message before it): its notice is the first step of that work, and the exchange keeps the
  // wake's key from before its first step to its last (a subagent's report that woke it is drawn under its call)
  const woke = t.ordered[0] && isWake(t.ordered[0]) ? t.ordered[0] : undefined;
  const segs = projectSegments(t.ordered, links, plans);
  // stopped after everything it did (not an exchange that went on after it): its last words are not a finished reply
  const end = segs.at(-1), at = t.ordered.at(-1)?.seq ?? 0;
  if (end && !live && t.trailing.some((n) => interruptNotice(n) && n.seq > at)) end.cut = true;
  // what a stopped turn's notice carries (a Codex turn's total) is its last exchange's
  if (end) for (const n of t.trailing) countUsage(end, n);
  segs.forEach((seg, k) => {
    const opening = k === 0 && !seg.user && woke;
    const id = seg.user?.input ? "input:" + seg.user.input.clientMessageID
      : opening ? `exchange-${woke.seq}` : segmentIdentity(seg);
    out.push({ kind: "segment", id, seg, live: live && k === segs.length - 1 });
  });
  for (const n of t.trailing) out.push({ kind: "notice", id: n.id, item: n });
  return out;
}

/** The chat as lines (iOS ChatLines.lines): exchanges, the notices that opened or closed them, recaps, API errors as cards. */
export function chatLines(items: Item[], opts: ChatLinesOptions): ChatLine[] {
  return renderChatLines(items, opts);
}

/** Where a supervision round goes. `inline`: an ordinary exchange. `fold`: one line that opens on request. `quiet`: out
 *  of the timeline, until it ends with words of its own. A round that reached the owner is an ordinary exchange wherever
 *  it would have gone. */
type SupervisionPlacement = "inline" | "fold" | "quiet";

const supervisionPlacement: Record<ConversationRole, (input: Item[]) => SupervisionPlacement> = {
  // Main draws every round, internal ones too, running or finished: the supervision-report card stands for its input
  main: () => "inline",
  assistant: () => "fold",
  supervisor: () => "inline",
  agent: (input) => input.some(isWorkerSuperviseDigest) ? "inline" : "fold",
  persona: () => "quiet",
  unresolved: () => "inline", // until it is known: it may be Main, and a turn once drawn stays
};

/** Whether a finished round ends with something to read: a reply, or the notice of what stopped it. */
const leavesWords = (round: ChatLine[]) => round.at(-1)?.kind === "notice" ||
  round.some((line) => line.kind === "segment" && line.seg.answer && !isTransparentAnswer(line.seg.answer));

function renderChatLines(items: Item[], opts: ChatLinesOptions, prefix?: ChatCheckpoint): ChatLine[] {
  const links = toolAssociations(items);
  const attached = attachedAgentNotices(items, links);
  let restartShown = false;
  const feed = items.filter((i) => {
    if (attached.has(i.id)) return false;
    const restart = runtimeRestartPresentation(i);
    if (restart === "hide") return false;
    if (restart === "show") {
      if (restartShown) return false;
      restartShown = true;
    } else if (isUserInput(i) || i.facets?.task?.status === "running" || i.facets?.task?.status === "scheduled" || i.facets?.subagent?.relation === "spawn") {
      restartShown = false;
    }
    return true;
  });
  const blocks = buildBlocks(foldCompactions(feed), opts.role === "main");
  const source = opts.liveInput ?? feed.at(-1)?.id;
  const active = opts.live && source ? blocks.find((b) => b.kind === "turn" &&
    (b.turn.ordered.some((i) => i.id === source) || b.turn.trailing.some((i) => i.id === source))) : undefined;
  const liveId = active && active.kind === "turn" ? active.turn.id : undefined;
  const out: ChatLine[] = [];
  // A result can land after another segment or user input; associate it with its original call, not its position.
  const plans = planSnapshots(items, prefix?.from, links);
  // A recap or compaction can split one round into several blocks. Supervision or rollover housekeeping lasts until the
  // next actual input, not merely until one Turn closes; orphan continuation segments and live prose still belong to it.
  let round: { kind: "supervision" | "rollover"; lines: ChatLine[]; ordered: Item[]; live: boolean; placement: SupervisionPlacement } | undefined;
  const flush = () => {
    if (!round) return;
    const { kind, lines: folded, ordered, live, placement } = round;
    if (kind === "rollover") {
      for (const line of folded) {
        if (line.kind === "segment") line.seg.supervision = "hide-input";
      }
      if (folded.length) out.push({ kind: "rollover", id: folded[0].id, lines: folded, live });
      round = undefined;
      return;
    }
    const shown = opts.role === "agent" ? ordered.some(isOwnerSupervisionInput) : supervisionVisible(ordered, (use) => links.results.get(use.id), live);
    const showClosing = placement === "quiet" && !live && leavesWords(folded);
    // A closing reply can surface on its own. Keep the input's identity for anchors and work association.
    for (const line of folded) {
      if (line.kind === "segment") line.seg.supervision = !shown && showClosing ? "hide-input" : "show-input";
    }
    if (shown || showClosing) for (const line of folded) out.push(line);
    else if (placement === "fold" && folded.length) out.push({ kind: "supervision", id: folded[0].id, lines: folded, live });
    round = undefined;
  };
  const append = (lines: ChatLine[], ordered: Item[], live: boolean) => {
    if (!round) {
      for (const line of lines) out.push(line);
      return;
    }
    for (const line of lines) round.lines.push(line);
    for (const item of ordered) round.ordered.push(item);
    round.live ||= live;
  };
  for (const b of blocks) {
    if (b.kind === "turn" && b.turn.users.length) {
      flush();
      if (b.turn.users.some(isRolloverBriefInput)) {
        round = { kind: "rollover", lines: [], ordered: [], live: false, placement: "fold" };
      } else if (b.turn.users.some(isSupervisionInput)) {
        const placement = supervisionPlacement[opts.role](b.turn.users);
        if (placement !== "inline") round = { kind: "supervision", lines: [], ordered: [], live: false, placement };
      }
    }
    if (b.kind === "row") {
      append([isCompaction(b.item) ? { kind: "compact", id: b.item.id, item: b.item } : { kind: "recaps", id: b.item.id, items: [b.item] }], [b.item], false);
    } else {
      const live = b.turn.id === liveId;
      append(turnLines(b.turn, live, links, plans), round ? [...b.turn.ordered, ...b.turn.trailing] : b.turn.ordered, live);
    }
  }
  // Working with nothing of this run yet (the last thing is a recap): retain the supervision round's visibility.
  if (opts.live && !liveId) append([{ kind: "segment", id: "live", seg: { id: "live", steps: [], tools: 0, thoughts: 0, replies: 0, folds: [] }, live: true }], [], true);
  flush();
  lineUsage(out, items, links, !prefix?.countedUsage);
  const lines = markModelChanges(foldRecaps(foldAPIErrors(out)), prefix?.model);
  let previous: string | undefined;
  for (const line of lines) {
    if (isRoundLine(line)) {
      groupSourceLabels(line.lines.filter((child): child is Extract<ChatLine, { kind: "segment" }> => child.kind === "segment").map((child) => child.seg));
    }
    if (line.kind !== "segment" || line.seg.supervision === "hide-input" || !line.seg.user?.source) { previous = undefined; continue; }
    const key = sourceKey(line.seg.user.source);
    line.seg.user.continuedSource = previous === key;
    previous = line.seg.steps.length || line.seg.answer ? undefined : key;
  }
  let said: string | undefined;
  for (const line of lines) {
    const seg = line.kind === "segment" ? line.seg : undefined;
    const tasks = seg?.user && isOwnMessage(seg.user) ? aboutTasks(seg.user) : [];
    const about = tasks.length === 1 ? tasks[0].id : undefined;
    if (seg?.user && about) seg.user.continuedTask = about === said;
    said = seg && !seg.steps.length && !seg.answer ? about : undefined;
  }
  return lines;
}

interface TranscriptCheckpoint {
  from: number;
  calls: ReadonlySet<string>;
  plan: boolean;
}

interface ChatCheckpoint extends TranscriptCheckpoint {
  lines: ChatLine[];
  countedUsage: boolean;
  model?: string;
}

export interface ChatPresentation {
  items: Item[];
  opts: ChatLinesOptions;
  lines: ChatLine[];
  checkpoint?: ChatCheckpoint;
}

export interface SegmentPresentation {
  items: Item[];
  segments: Segment[];
  checkpoint?: TranscriptCheckpoint & { segments: Segment[] };
}

function lastExchange(items: Item[]): number {
  let at = items.findLastIndex(isVisibleExchange);
  while (at > 0 && items[at - 1].seq === items[at].seq) at--;
  return at;
}

function closedBeforeInput(segment: Segment | undefined, last: Item): boolean {
  if (!segment) return false;
  if (segment.answer === last) return true;
  if (last.kind !== "tool_result" && last.kind !== "fold") return false;
  return segment.steps.length > 0 && segment.steps.every((step) => step.kind !== "tool" || Boolean(step.result));
}

function checkpointAt(items: Item[], from: number, prefix: readonly Segment[]): TranscriptCheckpoint {
  const calls = new Set<string>();
  let plan = false;
  for (let i = 0; i < from; i++) {
    const item = items[i];
    for (const ref of toolReferences(item)) calls.add(ref);
    if (item.kind === "tool_use") calls.add(item.id);
    plan ||= isPlanItem(item);
  }
  // A paired receipt can identify a launch even when neither item has a child facet.
  for (const segment of prefix) {
    for (const step of segment.steps) {
      if (step.kind === "tool" && step.child?.event === "started" && step.child.thread) {
        calls.add(segmentRef(step.use, step.child.thread));
      }
    }
  }
  return { from, calls, plan };
}

function separable(checkpoint: TranscriptCheckpoint, tail: Item[]): boolean {
  // A later plan mutation can depend on tasks created in the retained prefix.
  return tail.every((item) =>
    (!checkpoint.plan || !isPlanItem(item)) &&
    !item.usage?.some((u) => u.id) &&
    !item.fold?.usage?.some((u) => u.id) &&
    !toolReferences(item).some((ref) => checkpoint.calls.has(ref)));
}

function unchangedPrefix(items: Item[], previous: Item[], end: number): boolean {
  if (items.length <= end) return false;
  for (let i = 0; i < end; i++) if (items[i] !== previous[i]) return false;
  return true;
}

/** Reuse the settled projection while only the active exchange changes. A late result can invalidate its original
 * exchange, so references from the tail into the settled prefix use the full projection. */
export function presentChat(items: Item[], opts: ChatLinesOptions, previous?: ChatPresentation): ChatPresentation {
  const saved = previous?.checkpoint;
  const tail = saved && previous.opts.role === opts.role && unchangedPrefix(items, previous.items, saved.from) ? items.slice(saved.from) : undefined;
  if (saved && tail && (!opts.liveInput || tail.some((item) => item.id === opts.liveInput)) &&
      previous.opts.liveInput === opts.liveInput && separable(saved, tail)) {
    const rendered = renderChatLines(tail, opts, saved);
    const lines = saved.lines.concat(rendered);
    if (lastExchange(items) === saved.from) return { items, opts, lines, checkpoint: saved };
    return { items, opts, lines, checkpoint: chatCheckpoint(items, lines) };
  }
  const lines = chatLines(items, opts);
  return { items, opts, lines, checkpoint: chatCheckpoint(items, lines) };
}

function chatCheckpoint(items: Item[], lines: ChatLine[]): ChatCheckpoint | undefined {
  const from = lastExchange(items);
  if (from <= 0) return;
  const at = lines.findIndex((line) => (line.kind === "segment" ? line.seg.user : undefined)?.id === items[from].id);
  const last = lines[at - 1];
  // Answer, settled tool results and folded work all break recap and error aggregation.
  if (last?.kind !== "segment" || !closedBeforeInput(last.seg, items[from - 1])) return;
  const prefix = lines.slice(0, at);
  if (prefix.some((line) => "live" in line && line.live)) return;
  const prior = prefix.flatMap((line) => line.kind === "segment" ? [line.seg] :
    isRoundLine(line) ? line.lines.flatMap((child) => child.kind === "segment" ? [child.seg] : []) : []);
  const countedUsage = prior.some((seg) => seg.usage?.first);
  if (!countedUsage && items.slice(0, from).some((item) => item.usage?.length || item.fold?.usage?.length)) return;
  let model: string | undefined;
  for (let i = prefix.length - 1; i >= 0 && !model; i--) {
    const exchange = prefix[i];
    if (exchange?.kind === "segment") model = replyModel(exchange.seg);
  }
  return { ...checkpointAt(items, from, prior), lines: prefix, countedUsage, model };
}

/** The raw segments the composer, plan and message receipts read, with the same safe append boundary. */
export function presentSegments(items: Item[], previous?: SegmentPresentation): SegmentPresentation {
  const saved = previous?.checkpoint;
  const tail = saved && unchangedPrefix(items, previous.items, saved.from) ? items.slice(saved.from) : undefined;
  let shown: Segment[];
  if (saved && tail && separable(saved, tail)) {
    shown = saved.segments.concat(segments(tail, saved.from));
    if (lastExchange(items) === saved.from) return { items, segments: shown, checkpoint: saved };
  } else {
    shown = segments(items);
  }
  const from = lastExchange(items);
  const at = from > 0 ? shown.findIndex((seg) => seg.user?.id === items[from].id) : -1;
  if (at <= 0 || !closedBeforeInput(shown[at - 1], items[from - 1])) return { items, segments: shown };
  const prefix = shown.slice(0, at);
  return { items, segments: shown, checkpoint: { ...checkpointAt(items, from, prefix), segments: prefix } };
}

const KINDS = ["in", "out", "cache_read", "cache_write", "cache_write_1h"] as const;

/** What the exchanges' subagents used, across the chat (lib/turn-usage.ts): each subagent (an entry's `id`, its model and
 *  speed) once, at the largest count of each kind any of its reports gives (a later report includes the work it did
 *  after being resumed), in the earliest exchange that launched an item carrying it (the item's call, its task's, or
 *  the call taskCalls finds); with none of those on the page, where its first report is. Then only the chat's first
 *  exchange that used tokens is its first round. */
function lineUsage(lines: ChatLine[], items: Item[], links: ToolAssociations, markFirst: boolean) {
  const segs = lines.flatMap((l) => (l.kind === "segment" ? [l.seg] : isRoundLine(l) ? l.lines.flatMap((c) => (c.kind === "segment" ? [c.seg] : [])) : []));
  if (items.some((it) => itemUsage(it, true).length)) {
    // each item's exchange, and each call's: the first exchange that has it
    const at = new Map<string, number>();
    const own = (id: string | undefined, k: number) => id && !at.has(id) && at.set(id, k);
    segs.forEach((s, k) => {
      for (const i of s.user?.rawInput ?? s.actionInput?.rawInput ?? []) own(i.id, k);
      for (const st of s.steps) {
        own(stepPosition(st).id, k);
        if (st.kind === "tool") {
          if (st.use.tool_use_id) own(`call:${st.use.tool_use_id}`, k);
        }
      }
      own(s.answer?.id, k);
    });
    const calls = taskCalls(items, links);
    const reports = new Map<string, { u: TokenUsage; k: number; launched?: boolean }>();
    let here = 0; // the exchange the walk is in: an item none draws (a result, a notice on a card) lands in the one before
    for (const it of items) {
      here = at.get(it.id) ?? here;
      const list = itemUsage(it, true);
      if (!list.length) continue;
      const owner = links.owners.get(it.id);
      const call = calls.get(it.id);
      const taskLaunch = call ? at.get(`call:${call}`) : undefined;
      const toolOwner = owner ? at.get(owner) : undefined;
      const launch = it.task?.tool_use_id ? taskLaunch ?? toolOwner : toolOwner ?? (it.kind === "tool_result" ? undefined : taskLaunch);
      for (const u of list) {
        const key = `${u.id}\n${u.model ?? ""}\n${u.fast ? 1 : 0}`;
        const r = reports.get(key) ?? reports.set(key, { u: { id: u.id, ...(u.model ? { model: u.model } : {}), ...(u.fast ? { fast: true } : {}) }, k: here }).get(key)!;
        for (const kind of KINDS) if ((u[kind] ?? 0) > (r.u[kind] ?? 0)) r.u[kind] = u[kind];
        if (launch !== undefined && (!r.launched || launch < r.k)) Object.assign(r, { k: launch, launched: true });
      }
    }
    for (const { u, k } of reports.values()) if (segs[k]) addUsage(segs[k], [u]);
  }
  if (markFirst) markFirstUsage(segs);
}

/** The API error a line ends in: an answer, or a notice of its own line. `rest`: the line without it (null: nothing). */
function lineError(l: ChatLine): { item: Item; info: APIErrorInfo; rest: ChatLine | null } | null {
  if (l.kind === "notice") {
    const info = itemAPIError(l.item);
    return info ? { item: l.item, info, rest: null } : null;
  }
  if (l.kind !== "segment" || !l.seg.answer) return null;
  const info = itemAPIError(l.seg.answer);
  if (!info) return null;
  const seg: Segment = { ...l.seg, answer: undefined };
  // the error came after everything else the exchange did: the words before it are cut short (Segment.cut)
  if (!l.live && exchangeSteps(l.seg).at(-1)?.id === l.seg.answer.id) seg.cut = true;
  const empty = !seg.user && !seg.actionInput && !seg.steps.length && !l.live;
  return { item: l.seg.answer, info, rest: empty ? null : { ...l, seg } };
}

/** A line that only asked to try again: "continue" with nothing else. */
function isRetryLine(l: ChatLine): boolean {
  if (l.kind !== "segment" || l.live || l.seg.steps.length || l.seg.answer) return false;
  const user = l.seg.user;
  return Boolean(user && !user.source && !user.injected && !user.from && !user.images.length &&
    !user.files?.length && !user.photos?.length && !user.contexts.length && isRetryText(user.text));
}

/** Model API errors become cards; the same error again right after, with nothing but a retry between, folds into the
 *  first with a count (iOS ChatLines.foldAPIErrors). */
function foldAPIErrors(lines: ChatLine[]): ChatLine[] {
  const out: ChatLine[] = [];
  for (const line of lines) {
    if (isRoundLine(line)) {
      out.push({ ...line, lines: foldAPIErrors(line.lines) });
      continue;
    }
    const e = lineError(line);
    if (!e) {
      out.push(line);
      continue;
    }
    if (e.rest) out.push(e.rest);
    let last = -1;
    for (let i = out.length - 1; i >= 0; i--) if (out[i].kind === "apiError") { last = i; break; }
    const prev = last >= 0 ? out[last] : undefined;
    if (prev?.kind === "apiError" && errorSignature(prev.info) === errorSignature(e.info) && out.slice(last + 1).every(isRetryLine)) {
      out.splice(last + 1);
      out[last] = { ...prev, info: e.info, count: prev.count + 1 };
      continue;
    }
    out.push({ kind: "apiError", id: `err-${e.item.id}`, item: e.item, info: e.info, count: 1 });
  }
  return out;
}

/** Several recaps in a row (nothing else between) are one line, keeping the first one's id. */
function foldRecaps(lines: ChatLine[]): ChatLine[] {
  const out: ChatLine[] = [];
  for (const l of lines) {
    const prev = out[out.length - 1];
    if (l.kind === "recaps" && prev?.kind === "recaps") out[out.length - 1] = { ...prev, items: [...prev.items, ...l.items] };
    else out.push(l);
  }
  return out;
}

/** The newest recap shown open, in full, as the chat's last line (#1360): in the flow with the agent's words, so it
 *  scrolls with them and never covers them. Only while it is the last line and `pending` (not closed); the older
 *  recaps folded into the same line stay a one-line chip above it. */
export type OpenRecap = { line: string; earlier: Item[]; newest: Item };

export function openRecap(lines: ChatLine[], pending?: Item): OpenRecap | undefined {
  const last = lines[lines.length - 1];
  if (!pending || last?.kind !== "recaps" || last.items[last.items.length - 1]?.id !== pending.id) return undefined;
  return { line: last.id, earlier: last.items.slice(0, -1), newest: pending };
}
