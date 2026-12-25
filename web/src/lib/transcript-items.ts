import { hasPlanEntries } from "./agent-plan";
import { blockOrder, blockPart, itemBlock } from "./turn-position";
import type { Item } from "./types";

/** Fold bounds are seq + numeric block, not seq alone: a final answer can share the fold's last line. */
export function insideFold(i: Item, f: Item) {
  if (!f.fold || blockOrder(i, f) < 0 || i.seq > f.fold.through_seq) return false;
  return i.seq < f.fold.through_seq || !f.fold.through_id || blockPart(i.id) <= blockPart(f.fold.through_id);
}

export function sortItems(items: Item[]): Item[] {
  return [...items].sort(blockOrder);
}

interface Position {
  seq: number;
  block: number;
}

function positionOrder(a: Position, b: Position): number {
  if (a.seq !== b.seq) return a.seq - b.seq;
  if (a.block === b.block) return 0;
  return a.block - b.block;
}

function firstAfter<T>(items: T[], before: (item: T) => boolean): number {
  let lo = 0, hi = items.length;
  while (lo < hi) {
    const mid = lo + Math.floor((hi - lo) / 2);
    if (before(items[mid])) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/** The farthest end of any fold starting at or before a position also covers overlapping and nested folds. */
function foldMembership(items: Item[]): (item: Item) => boolean {
  const ranges = items.flatMap((item) => {
    const fold = item.fold;
    if (!fold) return [];
    return [{
      start: { seq: item.seq, block: itemBlock(item) },
      end: { seq: fold.through_seq, block: fold.through_id ? blockPart(fold.through_id) : Infinity },
    }];
  }).sort((a, b) => positionOrder(a.start, b.start));
  for (let i = 1; i < ranges.length; i++) {
    if (positionOrder(ranges[i - 1].end, ranges[i].end) > 0) ranges[i].end = ranges[i - 1].end;
  }
  return (item) => {
    const pos = { seq: item.seq, block: itemBlock(item) };
    const at = firstAfter(ranges, (range) => positionOrder(range.start, pos) <= 0);
    return at > 0 && positionOrder(pos, ranges[at - 1].end) <= 0;
  };
}

const isFoldWork = (i: Item) => i.kind === "tool_use" || i.kind === "tool_result" || i.kind === "thinking" ||
  (i.kind === "text" && i.role === "assistant"); // text inside a fold's range is narration

// Only our own immutable results are known to be sorted, unique and free of unfolded placeholders.
const normalizedThrough = new WeakMap<Item[], number>();

/** A partial canonical update inside a compact range needs its whole projection refreshed. */
export function foldedItemRevisions(have: Item[], batch: Item[]): Map<Item, Item[]> | undefined {
  const through = normalizedThrough.get(have) ?? Infinity;
  if (!batch.some((row) => !row.fold && row.seq <= through)) return;
  const folds = have.filter((row) => row.fold?.activity);
  if (!folds.length) return;
  const revisions = new Map<Item, Item[]>();
  for (const row of batch) {
    if (row.fold || row.seq > through) continue;
    const fold = folds[firstAfter(folds, (f) => blockOrder(f, row) <= 0) - 1];
    if (!fold || !insideFold(row, fold)) continue;
    const rows = revisions.get(fold);
    if (rows) rows.push(row);
    else revisions.set(fold, [row]);
  }
  return revisions.size ? revisions : undefined;
}

/** Leave hidden revisions to the folded projection; an already expanded view still gets the canonical rows. */
export function withoutFoldRevisions(have: Item[], batch: Item[], revisions: Map<Item, Item[]>): Item[] {
  const visibleFolds = new Map(have.filter((row) => row.fold).map((row) => [row.id, row]));
  const hiddenRows = new Set<Item>();
  for (const [fold, rows] of revisions) {
    const current = visibleFolds.get(fold.id);
    if (current) for (const row of rows) if (insideFold(row, current)) hiddenRows.add(row);
  }
  return hiddenRows.size ? batch.filter((row) => !hiddenRows.has(row)) : batch;
}

// Transfer the membership index along an append chain. A second branch
// off the same array gets its own index, so later additions never leak back.
const itemIds = new WeakMap<Item[], Set<string>>();

function appendItems(have: Item[], batch: Item[], through: number): Item[] | undefined {
  const ids = new Set<string>();
  let prev = have.at(-1);
  for (const item of batch) {
    if (item.fold || item.seq <= through || ids.has(item.id) || (prev && (prev.id === item.id || !(blockOrder(prev, item) < 0)))) return;
    ids.add(item.id);
    prev = item;
  }
  const known = itemIds.get(have) ?? new Set(have.map((row) => row.id));
  for (const id of ids) if (known.has(id)) return;
  const items = have.concat(batch);
  itemIds.delete(have);
  for (const id of ids) known.add(id);
  itemIds.set(items, known);
  normalizedThrough.set(items, through);
  return items;
}

// Merge a batch into what we have, by id. A fold stands for a range of work: once any real step of that range
// is here (the fold was expanded, or a later page overlaps it) the fold goes.
export function mergeItems(have: Item[], batch: Item[]): Item[] {
  const normalized = normalizedThrough.get(have);
  if (normalized !== undefined) {
    if (!batch.length) return have;
    const appended = appendItems(have, batch, normalized);
    if (appended) return appended;
  }
  const byId = new Map<string, Item>();
  for (const it of have) byId.set(it.id, it);
  for (const it of batch) {
    const old = byId.get(it.id);
    let next = old?.supervisionUser ? { ...it, supervisionUser: true } : it;
    if (old?.turn_telemetry && !next.turn_telemetry && old.seq === next.seq) next = { ...next, turn_telemetry: old.turn_telemetry };
    if (old?.facets?.plan && next.facets?.plan && old.seq === next.seq && old.tool_use_id === next.tool_use_id &&
      !hasPlanEntries(next.facets.plan.entries) && hasPlanEntries(old.facets.plan.entries)) {
      next = { ...next, facets: { ...next.facets, plan: old.facets.plan } };
    }
    if (old?.fold?.supervision_user && next.fold && old.fold.through_seq === next.fold.through_seq) next = { ...next, fold: { ...next.fold, supervision_user: true } };
    byId.set(it.id, next);
  }
  const all = [...byId.values()].sort(blockOrder);
  const work = all.filter(isFoldWork);
  const promotedFolds = all.filter((i) => i.fold?.supervision_user);
  const promoted = promotedFolds.length ? foldMembership(promotedFolds) : undefined;
  // An overlapping page may replace only part of a fold. Its authoritative promotion must survive that replacement,
  // even if the real visibility tool is on the part that has not arrived yet.
  let through = -Infinity;
  const kept: Item[] = [];
  for (const item of all) {
    if (item.fold) {
      if (item.kind === "fold") {
        const at = firstAfter(work, (i) => blockOrder(i, item) < 0);
        if (at < work.length && insideFold(work[at], item)) continue;
      }
      through = Math.max(through, item.fold.through_seq);
    }
    kept.push(promoted && isFoldWork(item) && promoted(item) ? { ...item, supervisionUser: true } : item);
  }
  normalizedThrough.set(kept, through);
  return kept;
}

/** Replace the fetched prefix with its steps and keep a marker for any unread suffix. */
export function mergeFoldPage(have: Item[], folded: Item, batch: Item[], suffix?: Item): Item[] {
  const current = have.find((i) => i.id === folded.id)?.fold;
  if (current && (current.through_seq !== folded.fold?.through_seq || current.through_id !== folded.fold.through_id)) return have;
  const promoted = folded.fold?.supervision_user || current?.supervision_user;
  const steps = promoted ? batch.map((i) => isFoldWork(i) && insideFold(i, folded) ? { ...i, supervisionUser: true } : i) : batch;
  return suffix ? mergeItems(have, [...steps, suffix]) : mergeItems(have.filter((i) => i.id !== folded.id), steps);
}

/** Commit the full corrected projection in place, leaving any separately expanded view alone. */
export function replaceFoldProjection(have: Item[], fold: Item, replacement: Item[]): Item[] {
  if (!have.some((row) => row.fold?.activity === fold.fold?.activity && row.id === fold.id &&
    row.seq === fold.seq && row.fold?.through_seq === fold.fold?.through_seq && row.fold?.through_id === fold.fold?.through_id)) return have;
  return mergeFoldPage(have.filter((row) => row.id === fold.id || !insideFold(row, fold)), fold, replacement);
}

/** `have` without what a fold of this fresh page now stands for. Left in, a step kept from before the fold existed
 *  would make mergeItems drop the fold as if it had been expanded, and every other step in it would be lost. */
export function withoutFolded(have: Item[], page: Item[]): Item[] {
  if (!page.some((f) => f.fold)) return have;
  const folded = foldMembership(page);
  return have.filter((i) => !((i.kind === "thinking" || (i.kind === "text" && i.role === "assistant") || i.kind === "fold" || i.tool_use_id) && folded(i)));
}


/** The agent's words in a pushed batch that the chat did not have yet: they just came in (their words fade in once). */
export function freshWords(have: Item[], pushed: Item[]): string[] {
  const words = pushed.filter((i) => i.role === "assistant" && i.kind === "text").map((i) => i.id);
  if (!words.length) return words;
  const fresh = new Set(words);
  for (const i of have) fresh.delete(i.id);
  return words.filter((id) => fresh.has(id));
}


export function transcriptAppended(items: Item[], previous: Item[]): boolean {
  return items === previous || items.length >= previous.length && previous.every((item, i) => item === items[i]);
}
