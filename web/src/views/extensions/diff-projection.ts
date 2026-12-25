import { gapRows, ignoreWhitespace, type Gap, type LineCache, type Shown, type Spot } from "../../lib/code-review";
import { splitRows, type DiffRow, type Thread } from "../../lib/code-view";

export const HIDDEN_GAP: Shown = { top: 0, bottom: 0 };
export type GapDirection = "up" | "down" | "all";

export function projectGaps(gaps: readonly Gap[], shown: Readonly<Record<number, Shown>>, cache: LineCache) {
  return gaps.map((gap) => ({ gap, ...gapRows(gap, shown[gap.at] ?? HIDDEN_GAP, cache) }));
}
export type VisibleGap = ReturnType<typeof projectGaps>[number];

export function projectHunks(hunks: DiffRow[][], whitespace: boolean) {
  const rows = whitespace ? hunks.map(ignoreWhitespace) : hunks;
  const allWhitespace = whitespace && rows.every((hunk) => hunk.every((row) => row.kind === "context" || row.kind === "note"));
  return { rows, allWhitespace };
}

type IndexedLine = { row: DiffRow; index: number };
type VisibleRow =
  | { kind: "note"; text: string }
  | { kind: "unified"; line: IndexedLine; change: boolean }
  | { kind: "split"; old?: IndexedLine; new?: IndexedLine; change: boolean };

export function projectRows(rows: readonly DiffRow[], split: boolean): VisibleRow[] {
  if (!split) {
    return rows.map((row, index) => row.kind === "note"
      ? { kind: "note", text: row.text }
      : { kind: "unified", line: { row, index }, change: row.kind !== "context" && (index === 0 || rows[index - 1].kind === "context") });
  }

  const byRow = new Map(rows.map((row, index) => [row, { row, index }]));
  return splitRows(rows).map((pair, i, all) => {
    if (pair.note !== undefined) return { kind: "note", text: pair.note };
    const previous = all[i - 1];
    const previousChanged = previous && previous.old?.kind !== "context" && previous.note === undefined;
    return {
      kind: "split",
      old: pair.old && byRow.get(pair.old),
      new: pair.new && byRow.get(pair.new),
      change: pair.old?.kind !== "context" && !previousChanged,
    };
  });
}

function lineSpots(row: DiffRow): Spot[] {
  const spots: Spot[] = [];
  if (row.new !== undefined) spots.push({ side: "new", line: row.new });
  if (row.old !== undefined) spots.push({ side: "old", line: row.old });
  return spots;
}

export function rowSpots(row: Exclude<VisibleRow, { kind: "note" }>): Spot[] {
  if (row.kind === "unified") return lineSpots(row.line.row);
  const { old, new: current } = row;
  if (old && old.row === current?.row) return lineSpots(old.row);
  return [...(old ? lineSpots(old.row) : []), ...(current ? lineSpots(current.row) : [])];
}

export function projectThreads(threads: readonly Thread[], hunks: readonly DiffRow[][], gaps: readonly VisibleGap[]) {
  const old = new Set<number>();
  const current = new Map<number, string>();
  for (const hunk of hunks) {
    for (const row of hunk) {
      if (row.old !== undefined) old.add(row.old);
      if (row.new !== undefined) current.set(row.new, row.text);
    }
  }

  const visibleOld = new Set<number>();
  const visibleNew = new Set<number>();
  if (threads.length) {
    for (const { top, bottom } of gaps) {
      for (const rows of [top, bottom]) {
        for (const row of rows) {
          if (row.old !== undefined) visibleOld.add(row.old);
          if (row.new !== undefined) visibleNew.add(row.new);
        }
      }
    }
  }
  const at = new Map<string, Thread[]>();
  const rest: Thread[] = [];
  for (const thread of threads) {
    const onOld = thread.side === "old";
    const isVisible = onOld
      ? old.has(thread.line) || visibleOld.has(thread.line)
      : current.has(thread.line) || visibleNew.has(thread.line);
    if (thread.outdated || !isVisible) {
      rest.push(thread);
      continue;
    }
    const key = `${onOld ? "old" : "new"}:${thread.line}`;
    const placed = at.get(key);
    if (placed) placed.push(thread);
    else at.set(key, [thread]);
  }
  return { at, rest, current };
}

export function suggestionSource(
  { side, line, start_line }: Pick<Thread, "side" | "line" | "start_line">,
  current: ReadonlyMap<number, string>,
  cache: LineCache,
): string[] {
  if (side !== "new") return [];
  const original: string[] = [];
  for (let n = start_line ?? line; n <= line; n++) {
    const text = current.get(n) ?? cache.get(n);
    if (text === undefined) return [];
    original.push(text);
  }
  return original;
}
