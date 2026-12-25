import { insideFold } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";
import { isFold, readFoldRange, type FoldItem } from "./fold-range";

interface FoldRead {
  fold: FoldItem;
  history: string;
  dirty: boolean;
  keys: string[];
}

/** Coalesces in-place pushes while the server rebuilds each hidden range. */
export class FoldRevisions {
  private controller = new AbortController();
  private readonly active = new Map<string, FoldRead>();
  private readonly seen = new Set<string>();

  constructor(private readonly path: string) {}

  clear() {
    this.controller.abort();
    this.controller = new AbortController();
    this.active.clear();
    this.seen.clear();
  }

  async refresh(fold: Item, revisions: Item[], history: string, cursor: string | undefined, apply: (fold: Item, rows: Item[]) => void) {
    if (!isFold(fold)) return;
    const keys = cursor ? revisions.map((row) => JSON.stringify([cursor, row.id])).filter((key) => !this.seen.has(key)) : [];
    if (cursor && !keys.length) return;
    for (const key of keys) this.seen.add(key);
    while (this.seen.size > 128) this.seen.delete(this.seen.values().next().value!);
    const running = this.active.get(fold.id);
    if (running) {
      running.dirty = true;
      running.fold = fold;
      running.history = history;
      for (const key of keys) running.keys.push(key);
      return;
    }
    const read = { fold, history, keys, dirty: true };
    this.active.set(fold.id, read);
    const { signal } = this.controller;
    try {
      while (read.dirty && !signal.aborted) {
        read.dirty = false;
        const source = read.fold;
        const rows: Item[] = [];
        let outcome;
        try {
          outcome = await readFoldRange({
            path: this.path, fold: source, history: read.history, signal, projection: true,
            onPage: (batch) => { for (const row of batch) if (insideFold(row, source)) rows.push(row); },
          });
        } catch {
          // A newer push received during this failure still needs its projection.
          continue;
        }
        if (outcome === "complete" && !read.dirty && !signal.aborted) {
          apply(source, rows);
          read.keys = [];
        }
      }
    } finally {
      if (!signal.aborted) {
        for (const key of read.keys) this.seen.delete(key);
        this.active.delete(fold.id);
      }
    }
  }
}
