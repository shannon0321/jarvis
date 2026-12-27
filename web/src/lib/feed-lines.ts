import { formatDate, t } from "../i18n";
import { untold } from "./decision-receipt";
import { drawnFeed, feedNotice, mergeInto } from "./feed-content";
import type { FeedItem, TaskPlan } from "./feed";
import { isRoundLine, stepPosition, type ChatLine } from "./timeline-types";
import { personaCall, personaTool } from "./turn-labels";
import type { Item } from "./types";
import { bindWorkFeeds, feedTaskPlan, insertWorkFeed, workFeedStep } from "./work-process";

export interface ReceiptFeedEntry {
  item: FeedItem;
  /** True when a later `action: "undone"` receipt in the same window undid this rule change. */
  undone?: boolean;
}

export type FeedRow =
  | { kind: "feed"; id: string; item: FeedItem; undone?: boolean }
  | { kind: "rule_group"; id: string; receiptKind: "rule" | "memory"; items: ReceiptFeedEntry[] };

export type DisplayLine =
  | FeedRow
  | { kind: "chat"; id: string; line: ChatLine }
  | { kind: "day"; id: string; date: Date };

/** The start of the exchange, including a continuation without the original input. */
function inputTime(line: ChatLine): number | undefined {
  if (isRoundLine(line)) return line.lines.map(inputTime).find((at) => at !== undefined);
  if (line.kind !== "segment") return;
  const ts = line.seg.user?.ts ?? line.seg.actionInput?.ts ?? line.seg.start;
  return ts ? Date.parse(ts) : undefined;
}

/** When a line happened, for the day lines. */
function lineTime(l: DisplayLine): number | undefined {
  switch (l.kind) {
    case "feed":
      return Date.parse(l.item.at);
    case "rule_group":
      return l.items[0] ? Date.parse(l.items[0].item.at) : undefined;
    case "chat": {
      const c = l.line;
      if (isRoundLine(c)) return inputTime(c);
      if (c.kind === "segment") return Date.parse(c.seg.user?.ts ?? c.seg.start ?? "") || undefined;
      if (c.kind === "notice" || c.kind === "apiError" || c.kind === "compact") return Date.parse(c.item.ts ?? "") || undefined;
      return undefined;
    }
    default:
      return undefined;
  }
}

/** When the oldest loaded transcript item happened (displayLines `from`); undefined when none says. */
export function loadedFrom(items: Item[]): number | undefined {
  for (const it of items) {
    const at = Date.parse(it.ts ?? "");
    if (!Number.isNaN(at)) return at;
  }
  return undefined;
}

/** Combine the loaded transcript with Main's feed. Bind work by identity first. A position orders the
 *  remaining events within an exchange, never associates them with a particular tool call. */
export function displayLines(lines: ChatLine[], all: FeedItem[], from?: number, fromSeq?: number, plans: Record<string, TaskPlan> = {}, atStart = false): DisplayLine[] {
  const feed = untold(drawnFeed(mergeInto([], all)), lines);
  const plannedTodos = new Set<string>();
  const resolved = feed.flatMap((item) => {
    if (item.kind !== "plan") return [item];
    const plan = (item.ref && plans[item.ref]) || feedTaskPlan(item);
    if (!plan) return [];
    for (const task of plan.tasks) if (task.todo_id) plannedTodos.add(task.todo_id);
    return [{ ...item, body: { ...item.body, plan } }];
  });
  const covered = resolved.filter((item) => item.kind !== "task" || !item.ref || !plannedTodos.has(item.ref));
  const projected = bindWorkFeeds(lines, covered);
  const unbound = covered.filter((item) => {
    if (projected.bound.has(item.id)) return false;
    if (atStart) return true;
    return item.after_seq === undefined ? from === undefined || Date.parse(item.at) >= from
      : fromSeq === undefined || item.after_seq >= fromSeq;
  });
  const originals = new Set(unbound.filter((item) => receiptKind(item) === "rule").map((item) => item.id));
  const undone = new Set<string>();
  const pending = unbound.filter((item) => {
    if (item.kind !== "rule" || item.body?.action !== "undone" || !item.ref || !originals.has(item.ref)) return true;
    undone.add(item.ref);
    return false;
  });
  // mergeInto already orders ties by time and id. The manager's sequence takes precedence over the clock.
  const legacy = pending.filter((item) => item.after_seq === undefined);
  const anchored = pending.filter((item) => item.after_seq !== undefined).sort((a, b) => a.after_seq! - b.after_seq!);
  const out: DisplayLine[] = [];
  let next = 0;
  let causal = 0;
  let parent: Extract<DisplayLine, { kind: "chat" }> | undefined;
  const notices = new Map<string, string>();
  const place = (item: FeedItem) => {
    const row: Single = { kind: "feed", id: "feed-" + item.id, item };
    if (undone.has(item.id)) row.undone = true;
    const line = parent?.line;
    const exchange = line?.kind === "segment" && belongsTo(line, item) ? line : undefined;
    if (item.kind === "notice") {
      const text = feedNotice(item);
      if (text) {
        if (notices.get(text) === item.at || (exchange && toldNotice(exchange, text))) return;
        notices.set(text, item.at);
      }
    }
    if (isWorkCard(item)) {
      if (parent && exchange && item.after_seq !== undefined) {
        parent.line = { ...exchange, seg: insertWorkFeed(exchange.seg, item, item.after_seq) };
        return;
      }
      // An independent handoff keeps its own work row at its original position.
      const id = row.id;
      const seg = { id, start: item.at, steps: [workFeedStep(item, item.after_seq ?? 0)], tools: 0, thoughts: 0, replies: 0, folds: [] };
      out.push({ kind: "chat", id, line: { kind: "segment", id, seg, live: false } });
    } else if (parent && exchange && (item.kind === "rule" || item.kind === "memory" ||
      (item.kind === "brief" && exchange.seg.user?.origin?.kind === "schedule"))) {
      const feed = [...(exchange.seg.feed ?? [])];
      appendRow(feed, row);
      parent.line = { ...exchange, seg: { ...exchange.seg, feed } };
    } else appendRow(out, row);
  };
  // Use the same merge at the live edge and before the next input. A replay keeps the group's first id.
  const flush = (seq: number | undefined, time: number | undefined) => {
    while (true) {
      const anchoredDue = seq !== undefined && causal < anchored.length && anchored[causal].after_seq! < seq;
      const legacyDue = time !== undefined && next < legacy.length && Date.parse(legacy[next].at) < time;
      if (!anchoredDue && !legacyDue) return;
      const earlier = legacyDue && (!anchoredDue || Date.parse(legacy[next].at) < Date.parse(anchored[causal].at));
      place(earlier ? legacy[next++] : anchored[causal++]);
    }
  };
  for (const line of projected.lines) {
    const chat = { kind: "chat" as const, id: line.id, line };
    if (line.kind === "segment" || isRoundLine(line)) {
      flush(inputSeq(line), inputTime(line));
      notices.clear();
      // Owner-facing receipts never disappear into a collapsed background round.
      parent = line.kind === "segment" ? chat : undefined;
    } else if (line.kind === "notice" && line.item.text && line.item.ts) notices.set(line.item.text.trim(), line.item.ts);
    out.push(chat);
  }
  flush(Infinity, Infinity);
  return withDays(out);
}

type Single = Extract<FeedRow, { kind: "feed" }>;
type Exchange = Extract<ChatLine, { kind: "segment" }>;

function isWorkCard(item: FeedItem): boolean {
  return item.kind === "plan" || item.kind === "task";
}

function inputSeq(line: ChatLine): number | undefined {
  if (isRoundLine(line)) return line.lines.map(inputSeq).find((seq) => seq !== undefined);
  if (line.kind !== "segment") return;
  const { user, actionInput, steps, answer } = line.seg;
  return user?.input?.logicalInputSeq ?? (user?.rawInput ?? actionInput?.rawInput)?.[0]?.seq
    ?? (steps[0] ? stepPosition(steps[0]).seq : answer?.seq);
}

/** The manager snapshots the current tail even for an independent event the following day.
 *  Keep late receipts with the exchange, but leave later days and events outside a legacy time range independent. */
function belongsTo({ seg, live }: Exchange, item: FeedItem): boolean {
  const end = seg.end ?? seg.answer?.ts ?? seg.start;
  if (!end || live || Date.parse(item.at) <= Date.parse(end)) return true;
  if (item.after_seq !== undefined) return sameDay(item.at, end) || (!!seg.answer && item.after_seq < seg.answer.seq);
  // A legacy page receipt may post after the final text of the exchange that wrote it.
  return (item.kind === "memory" || item.kind === "rule") && sameDay(item.at, end) && seg.steps.some((step) =>
    step.kind === "tool" ? personaCall(step.use)?.tool.did === "knowledge_change"
      : step.kind === "fold" && step.item.fold?.tool_names?.some((name) => personaTool(name)?.did === "knowledge_change"));
}

function toldNotice({ seg }: Exchange, text: string): boolean {
  return seg.answer?.text?.trim() === text ||
    seg.steps.some((s) => (s.kind === "notice" || s.kind === "text") && s.item.text?.trim() === text);
}

const sameDay = (a: string, b: string) => new Date(a).toDateString() === new Date(b).toDateString();

function receiptKind(item: FeedItem): "rule" | "memory" | undefined {
  const words = (v: unknown) => typeof v === "string" && v.trim();
  if (item.kind === "rule" && item.body?.action !== "undone" && words(item.body?.rule)) return "rule";
  if (item.kind === "memory" && (words(item.body?.summary) || words(item.body?.title))) return "memory";
}

/** Only adjacent changes of the same kind on the same day share a disclosure. */
function appendRow(rows: DisplayLine[], row: Single) {
  const kind = receiptKind(row.item);
  const last = rows.at(-1);
  const previous = last?.kind === "rule_group" ? last.items[0].item : last?.kind === "feed" ? last.item : undefined;
  if (kind && previous && sameDay(row.item.at, previous.at)) {
    if (last?.kind === "rule_group" && last.receiptKind === kind) {
      last.items.push(row);
      return;
    }
    if (last?.kind === "feed" && receiptKind(last.item) === kind) {
      rows[rows.length - 1] = { kind: "rule_group", id: `${kind}-group-${last.item.id}`, receiptKind: kind, items: [last, row] };
      return;
    }
  }
  rows.push(row);
}

/** The local day of a time, as a day line takes it (`withDays`). */
export function startOfDay(t: number): Date {
  const d = new Date(t);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

/** A day line over the first line of each later day. The lines keep their order, which is not always the order of their
 *  times (an exchange's feed items, a clock that was behind): a line from a day already passed gets no line of its own,
 *  so the days only go forward and each day line (`day-<date>`) is there once. */
function withDays(lines: DisplayLine[], now = Date.now()): DisplayLine[] {
  const out: DisplayLine[] = [];
  let last = "";
  for (const l of lines) {
    const t = lineTime(l);
    // a day line only forward (a line from a clock that was behind is not a day back, nor the same day twice), and none
    // from a line dated after now (a clock ahead would take every day after it with it)
    if (t !== undefined && !Number.isNaN(t) && t <= now + 60_000) {
      const d = new Date(t);
      // YYYY-MM-DD: compares as a string
      const day = d.toLocaleDateString("sv");
      if (day > last) {
        out.push({ kind: "day", id: "day-" + day, date: new Date(d.getFullYear(), d.getMonth(), d.getDate()) });
        last = day;
      }
    }
    out.push(l);
  }
  return out;
}

/** "Today · Tue, Nov 3", "Yesterday · …", or the date. */
export function dayLabel(date: Date, now = new Date()): string {
  const day = formatDate(date, { month: "long", day: "numeric", weekday: "short" });
  const same = (a: Date, b: Date) => a.toDateString() === b.toDateString();
  if (same(date, now)) return t("lib-feed.today", { day });
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (same(date, y)) return t("lib-feed.yesterday", { day });
  if (date.getFullYear() !== now.getFullYear()) return formatDate(date, { year: "numeric", month: "long", day: "numeric", weekday: "short" });
  return day;
}
