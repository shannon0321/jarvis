// In-conversation search (Android ChatSearch.kt, parity N26): where a hit sits in the
// chat's lines, for going to it; paging back and fetching the folded work for the search. The matching itself is
// chat-search-match.ts, which only the search panel loads (off the first screen).
import type { Item } from "./types";
import { isRoundLine, type ChatLine, type Step } from "./timeline-types";
import type { WorkNode } from "./work-groups";

export type SearchCategory = "text" | "quoted" | "thinking" | "tool_name" | "tool_input" | "tool_output" | "event";

/** One match: the item, what of it matched, the text around the first match. */
export interface ChatSearchHit {
  itemId: string;
  category: SearchCategory;
  snippet: string;
  /** [start, end) offsets of every match in the snippet (UTF-16, as the DOM counts). */
  ranges: [number, number][];
}

export interface ChatSearchResults {
  hits: ChatSearchHit[];
  /** More matched than SEARCH_LIMIT. */
  truncated: boolean;
}

/** The items a step draws (a tool call: its call, result and pictures). */
function stepItemIds(step: Step): string[] {
  return step.kind === "tool" ? [step.use.id, ...(step.result ? [step.result.id] : []), ...step.images.map((i) => i.id)] : [step.id];
}

/** The items under work nodes, nested groups included. */
export function nodeItemIds(nodes: WorkNode[]): string[] {
  return nodes.flatMap((n) => (n.kind === "group" ? nodeItemIds(n.children) : stepItemIds(n.step)));
}

function segmentInputIds(line: Extract<ChatLine, { kind: "segment" }>): string[] {
  const input = line.seg.user ?? line.seg.actionInput;
  return input ? [input.id, ...(input.rawInput ?? line.seg.user?.images ?? []).map((item) => item.id)] : [];
}

export function lineItemIds(line: ChatLine): string[] {
  switch (line.kind) {
    case "supervision":
    case "rollover":
      return line.lines.flatMap(lineItemIds);
    case "segment": {
      const s = line.seg;
      return [...segmentInputIds(line), ...s.steps.flatMap(stepItemIds), ...(s.answer ? [s.answer.id] : []), ...s.folds.map((f) => f.id)];
    }
    case "recaps":
      return line.items.map((i) => i.id);
    default:
      return [line.item.id];
  }
}

export const inputEntryId = (id: string) => id.split("#", 1)[0];

type ChatRow = { id: string; line: ChatLine };

function inputIds(line: ChatLine): string[] {
  if (isRoundLine(line)) return line.lines.flatMap(inputIds);
  return line.kind === "segment" ? segmentInputIds(line) : [];
}

/** The row keys passed to the transcript window. Folded children belong to their visible outer row. */
export function chatRowLocator(rows: readonly ({ id: string; line?: ChatLine })[]) {
  const visible = rows.filter((row): row is ChatRow => Boolean(row.line));
  const inputs = new Map<string, ChatRow>();
  const entries = new Map<string, ChatRow>();
  for (const row of visible) {
    for (const id of inputIds(row.line)) {
      if (!inputs.has(id)) inputs.set(id, row);
      const entry = inputEntryId(id);
      if (!entries.has(entry)) entries.set(entry, row);
    }
  }
  const input = (id: string) => inputs.get(id) ?? entries.get(inputEntryId(id));
  let owners: Map<string, string> | undefined;
  return {
    rows: visible,
    input,
    item(items: Item[], id: string): string | undefined {
      if (!owners) {
        owners = new Map();
        for (const row of visible) for (const item of lineItemIds(row.line)) {
          if (!owners.has(item)) owners.set(item, row.id);
        }
      }
      return owners.get(id) ?? (items.some((item) => item.id === id) ? input(id)?.id : undefined);
    },
  };
}

export function lineOfItem(lines: ChatLine[], items: Item[], itemId: string): string | undefined {
  return chatRowLocator(lines.map((line) => ({ id: line.id, line }))).item(items, itemId);
}

/** The maximum number of pages started by one search batch. */
export const SEARCH_PAGES = 20;

/** How a run of loading earlier history ended: `start` reached the start of the chat; the others say why it stopped. */
export type SearchLoadOutcome = "start" | "stopped" | "busy" | "load_failed" | "no_progress" | "page_cap";

/** What of the transcript the run looks at between pages. */
export interface SearchLoadState {
  items: Item[];
  hasMore: boolean;
  loading: boolean;
  loadingEarlier: boolean;
  error: string;
}

/** Pages back through the history for the search. Each load settles before the next cursor is read. */
export async function loadEarlierForSearch(o: {
  get: () => SearchLoadState;
  load: () => Promise<void>;
  stopped: () => boolean;
  onPage: (n: number) => void;
}): Promise<SearchLoadOutcome> {
  for (let page = 0; page < SEARCH_PAGES; page++) {
    if (o.stopped()) return "stopped";
    const now = o.get();
    if (!now.hasMore) return "start";
    if (now.loading || now.loadingEarlier) return "busy";
    const firstSeq = now.items[0]?.seq ?? Infinity;
    await o.load();
    if (o.stopped()) return "stopped";
    const after = o.get();
    // nothing older came: failed if an error stands (the same text as an earlier failure counts), else just nothing
    if ((after.items[0]?.seq ?? Infinity) >= firstSeq) return after.error ? "load_failed" : "no_progress";
    o.onPage(page + 1);
    if (!after.hasMore) return "start";
  }
  return "page_cap";
}

/** Where something is while the rows around it open or close: its y in the scrolled content, and what was found. */
export interface Located<T> {
  y: number;
  value: T;
}

/** Calls `locate` every frame until what it finds holds its y for `stillFrames` frames (the rows above it have stopped
 *  opening or closing), or `giveUpMs` passes. Gives what was found last; `missing` if nothing ever was; `cancelled` once
 *  `cancelled()` (another go started). `locate` may move the view each frame (the way back keeps its line in place). */
export async function untilStill<T>(o: {
  locate: (waited: number) => Located<T> | null;
  frame: () => Promise<void>;
  now: () => number;
  cancelled: () => boolean;
  giveUpMs: number;
  stillFrames?: number;
}): Promise<{ value: T } | "missing" | "cancelled"> {
  const need = o.stillFrames ?? 3;
  const started = o.now();
  let last: Located<T> | null = null;
  let still = 0;
  for (;;) {
    await o.frame();
    if (o.cancelled()) return "cancelled";
    const waited = o.now() - started;
    const at = o.locate(waited);
    if (at) {
      still = last && Math.abs(at.y - last.y) < 0.5 ? still + 1 : 0;
      last = at;
      if (still >= need) return { value: at.value };
    }
    if (waited >= o.giveUpMs) return last ? { value: last.value } : "missing";
  }
}

/** Stop starting pages once one search batch has accepted this many UTF-8 bytes of text and tool input. */
export const FOLD_SEARCH_BUDGET = 4 << 20;

const utf8 = new TextEncoder();
/** The size a page of a fold's items counts against the budget. */
export function foldItemsSize(items: readonly Item[]): number {
  let bytes = 0;
  for (const item of items) {
    if (item.text) bytes += utf8.encode(item.text).byteLength;
    if (item.tool_input !== undefined) bytes += utf8.encode(JSON.stringify(item.tool_input)).byteLength;
  }
  return bytes;
}

interface SearchPage {
  bytes: number;
  more: boolean;
}

/** Read the newest ranges first, with at most two pages in flight. In-flight pages may finish over the byte budget. */
export async function fetchFoldsForSearch<T extends Item>(
  folds: readonly T[], loadPage: (fold: T) => Promise<SearchPage | undefined>, signal: AbortSignal,
): Promise<void> {
  const queue = [...folds].sort((a, b) => b.seq - a.seq);
  let pages = 0;
  let bytes = 0;
  const canRead = () => !signal.aborted && pages < SEARCH_PAGES && bytes < FOLD_SEARCH_BUDGET;
  const worker = async () => {
    while (canRead()) {
      const fold = queue.shift();
      if (!fold) return;
      while (canRead()) {
        pages++;
        const page = await loadPage(fold);
        if (!page) break;
        bytes += page.bytes;
        if (!page.more) break;
      }
    }
  };
  await Promise.all([worker(), worker()]);
}

/** The fold `itemId` came from, among the folds fetched for the search. */
export function foldHolding(fetched: ReadonlyMap<string, { fold: Item; items: Item[] }>, itemId: string): Item | undefined {
  for (const { fold, items } of fetched.values()) if (items.some((i) => i.id === itemId)) return fold;
  return undefined;
}
