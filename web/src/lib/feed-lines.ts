import { formatDate, t } from "../i18n";
import { untold } from "./decision-receipt";
import { drawnFeed, mergeInto } from "./feed-content";
import type { FeedItem, TaskPlan } from "./feed";
import type { ChatLine } from "./timeline-types";
import type { Item } from "./types";
import { bindWorkFeeds, feedTaskPlan, insertWorkFeed, workFeedStep } from "./work-process";

export interface ReceiptFeedEntry {
  item: FeedItem;
  /** True when a later `action: "undone"` receipt in the same window undid this rule change. */
  undone?: boolean;
}

export type DisplayLine =
  | { kind: "chat"; id: string; line: ChatLine }
  | { kind: "feed"; id: string; item: FeedItem; undone?: boolean }
  | { kind: "rule_group"; id: string; receiptKind: "rule" | "memory"; items: ReceiptFeedEntry[] }
  | { kind: "day"; id: string; date: Date };

/** When the user sent the line's message (feed items go before the first message sent after them). */
function inputTime(line: ChatLine): number | undefined {
  if (line.kind === "supervision") return line.lines.map(inputTime).find((at) => at !== undefined);
  if (line.kind !== "segment") return;
  const ts = line.seg.user?.ts ?? line.seg.actionInput?.ts;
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
      if (c.kind === "supervision") return inputTime(c);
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

/** The chat's lines with the feed among them (each item at the end of the exchange it happened in), and a day line over the first line of each day. `from`: while older transcript pages are
 *  not loaded yet, the time of the oldest loaded item. The feed always holds the whole history, so its older items would
 *  stack on top of the newest page, with their day lines, and read as the conversation's start with its messages gone;
 *  they wait for the page that covers them. */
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
  const covered = resolved.filter((item) => {
    if (item.kind === "task" && item.ref && plannedTodos.has(item.ref)) return false;
    if (atStart) return true;
    if (item.after_seq !== undefined) return fromSeq === undefined || item.after_seq >= fromSeq;
    return isWorkCard(item) || from === undefined || Date.parse(item.at) >= from;
  });
  const projected = bindWorkFeeds(lines, covered);
  const unbound = covered.filter((item) => !projected.bound.has(item.id));
  const order = (a: FeedItem, b: FeedItem) => Date.parse(a.at) - Date.parse(b.at) || a.id.localeCompare(b.id);
  const legacy = unbound.filter((item) => item.after_seq === undefined && (!lines.length || !isWorkCard(item))).sort(order);
  const unplacedWork = lines.length ? unbound.filter((item) => item.after_seq === undefined && isWorkCard(item)) : [];
  const anchored = unbound.filter((item) => item.after_seq !== undefined).sort((a, b) => a.after_seq! - b.after_seq! || order(a, b));
  const out: DisplayLine[] = [];
  let next = 0;
  let causal = 0;
  let workLine: number | undefined;
  const pushFeed = (item: FeedItem) => {
    if (isWorkCard(item)) {
      const parent = workLine === undefined ? undefined : out[workLine];
      // A work card without an exact receipt or a published position keeps its own row.
      if (item.after_seq !== undefined && parent?.kind === "chat") {
        const line = insertWorkFeed(parent.line, item);
        if (line !== parent.line) {
          parent.line = line;
          return;
        }
      }
      const id = "feed-" + item.id;
      const seg = { id, start: item.at, steps: [workFeedStep(item, item.after_seq ?? 0)], tools: 0, thoughts: 0, replies: 0, folds: [] };
      out.push({ kind: "chat", id, line: { kind: "segment", id, seg, live: false } });
      return;
    }
    out.push({ kind: "feed", id: "feed-" + item.id, item });
  };
  for (const line of projected.lines) {
    const seq = inputSeq(line);
    if (seq !== undefined) {
      while (causal < anchored.length && anchored[causal].after_seq! < seq) pushFeed(anchored[causal++]);
    }
    const at = inputTime(line);
    if (at !== undefined) {
      while (next < legacy.length && Date.parse(legacy[next].at) < at) {
        pushFeed(legacy[next]);
        next++;
      }
    }
    if (line.kind === "segment" || line.kind === "supervision") workLine = out.length;
    out.push({ kind: "chat", id: line.id, line });
  }
  for (; next < legacy.length; next++) pushFeed(legacy[next]);
  for (; causal < anchored.length; causal++) pushFeed(anchored[causal]);
  for (const item of unplacedWork) pushFeed(item);
  const { lines: folded, undoneIds } = foldRuleUndos(out);
  return groupReceiptFeeds(withDays(folded), undoneIds);
}

function ruleText(item: FeedItem): string | undefined {
  const text = item.body?.rule;
  return typeof text === "string" && text.trim() ? text : undefined;
}

function memoryText(item: FeedItem): string | undefined {
  const summary = typeof item.body?.summary === "string" ? item.body.summary.trim() : "";
  const title = typeof item.body?.title === "string" ? item.body.title.trim() : "";
  return summary || title || undefined;
}

function groupableReceiptKind(item: FeedItem): "rule" | "memory" | undefined {
  if (item.kind === "rule" && item.body?.action !== "undone" && ruleText(item)) return "rule";
  if (item.kind === "memory" && memoryText(item)) return "memory";
  return undefined;
}

/** Fold in-window `action: "undone"` rule lines back into their original rule entry so no second orphaned line renders. */
function foldRuleUndos(lines: DisplayLine[]): { lines: DisplayLine[]; undoneIds: Set<string> } {
  const originals = new Set<string>();
  for (const line of lines) {
    if (line.kind === "feed" && line.item.kind === "rule" && line.item.body?.action !== "undone" && ruleText(line.item)) {
      originals.add(line.item.id);
    }
  }
  const undoneIds = new Set<string>();
  const kept: DisplayLine[] = [];
  for (const line of lines) {
    if (line.kind === "feed" && line.item.kind === "rule" && line.item.body?.action === "undone" && line.item.ref && originals.has(line.item.ref)) {
      undoneIds.add(line.item.ref);
      continue;
    }
    kept.push(line);
  }
  return { lines: kept, undoneIds };
}

/** Merge contiguous runs of >=2 rules or >=2 memories into one collapsible `rule_group`, keeping day boundaries intact. */
function groupReceiptFeeds(lines: DisplayLine[], undoneIds: ReadonlySet<string>): DisplayLine[] {
  const out: DisplayLine[] = [];
  let i = 0;
  while (i < lines.length) {
    const row = lines[i];
    const kind = row.kind === "feed" ? groupableReceiptKind(row.item) : undefined;
    if (!kind) {
      out.push(row);
      i++;
      continue;
    }
    const run: Extract<DisplayLine, { kind: "feed" }>[] = [];
    while (i < lines.length) {
      const next = lines[i];
      if (next.kind !== "feed" || groupableReceiptKind(next.item) !== kind) break;
      run.push(next);
      i++;
    }
    if (run.length === 1) {
      const single = run[0];
      out.push(undoneIds.has(single.item.id) ? { ...single, undone: true } : single);
    } else {
      out.push({
        kind: "rule_group",
        id: `${kind}-group-${run[0].item.id}`,
        receiptKind: kind,
        items: run.map((entry) => ({
          item: entry.item,
          ...(undoneIds.has(entry.item.id) ? { undone: true } : {}),
        })),
      });
    }
  }
  return out;
}

function isWorkCard(item: FeedItem): boolean {
  return item.kind === "plan" || item.kind === "task";
}

function inputSeq(line: ChatLine): number | undefined {
  if (line.kind === "supervision") return line.lines.map(inputSeq).find((seq) => seq !== undefined);
  return line.kind === "segment" ? line.seg.user?.input?.logicalInputSeq ?? (line.seg.user?.rawInput ?? line.seg.actionInput?.rawInput)?.[0]?.seq : undefined;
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
