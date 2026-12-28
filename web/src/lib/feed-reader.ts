import { api, enc } from "./api";
import { decodeFeedPage } from "./feed-wire";

const FEED_PAGES = 40;

export type FeedContinuation =
  | { mode: "snapshot"; cursor: string; seen: Set<string> }
  | { mode: "legacy"; since: string };

export interface FeedReadFilter {
  order?: "desc";
  kinds?: readonly string[];
  limit?: number;
  slim?: boolean;
  maxPages?: number;
}

interface ReadOptions {
  headers?: Record<string, string>;
  signal: AbortSignal;
  isAuthContextCurrent: () => boolean;
  filter?: FeedReadFilter;
}

function readQuery(since: string | undefined, continuation: FeedContinuation | undefined, filter?: FeedReadFilter): string {
  const slim = filter?.slim ? "&slim=1" : "";
  if (continuation?.mode === "snapshot") return `?cursor=${enc(continuation.cursor)}${slim}`;
  if (continuation?.mode === "legacy") return `?since=${enc(continuation.since)}`;
  const parts = ["paginate=1"];
  if (since) parts.push(`since=${enc(since)}`);
  if (filter?.order) parts.push(`order=${filter.order}`);
  if (filter?.kinds?.length) parts.push(`kinds=${enc(filter.kinds.join(","))}`);
  if (filter?.limit) parts.push(`limit=${filter.limit}`);
  if (filter?.slim) parts.push("slim=1");
  return `?${parts.join("&")}`;
}

export async function* readFeedPages(endpoint: string, since: string | undefined, options: ReadOptions, resume?: FeedContinuation) {
  let position = resume;
  const seen = resume?.mode === "snapshot" ? resume.seen : new Set<string>();
  const maxPages = options.filter?.maxPages ?? FEED_PAGES;
  for (let n = 0; n < maxPages && options.isAuthContextCurrent(); n++) {
    const raw = await api<unknown>(endpoint + readQuery(since, position, options.filter), options);
    if (!options.isAuthContextCurrent()) return;
    const page = decodeFeedPage(raw);
    if (!page) return;

    const cursor = page.nextCursor;
    const snapshot = cursor !== undefined;
    if (position && snapshot !== (position.mode === "snapshot")) return;
    if (snapshot) {
      if (seen.has(cursor)) return;
      if (cursor) seen.add(cursor);
      position = cursor ? { mode: "snapshot", cursor, seen } : undefined;
    } else {
      const after = position?.mode === "legacy" ? position.since : since;
      const next = page.legacyTail;
      position = next !== undefined && (after === undefined || Date.parse(next) > Date.parse(after))
        ? { mode: "legacy", since: next } : undefined;
    }
    yield { page, snapshot, complete: !position, resume: n === maxPages - 1 ? position : undefined };
    if (!position) return;
  }
}
