import { api, enc } from "./api";
import { decodeFeedPage } from "./feed-wire";

const FEED_PAGES = 40;

export type FeedContinuation =
  | { mode: "snapshot"; cursor: string; seen: Set<string> }
  | { mode: "legacy"; since: string };

interface ReadOptions {
  headers?: Record<string, string>;
  signal: AbortSignal;
  isAuthContextCurrent: () => boolean;
}

function readQuery(since: string | undefined, continuation: FeedContinuation | undefined): string {
  if (continuation?.mode === "snapshot") return `?cursor=${enc(continuation.cursor)}`;
  if (continuation?.mode === "legacy") return `?since=${enc(continuation.since)}`;
  return `?paginate=1${since ? `&since=${enc(since)}` : ""}`;
}

export async function* readFeedPages(endpoint: string, since: string | undefined, options: ReadOptions, resume?: FeedContinuation) {
  let position = resume;
  const seen = resume?.mode === "snapshot" ? resume.seen : new Set<string>();
  for (let n = 0; n < FEED_PAGES && options.isAuthContextCurrent(); n++) {
    const raw = await api<unknown>(endpoint + readQuery(since, position), options);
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
    yield { page, snapshot, complete: !position, resume: n === FEED_PAGES - 1 ? position : undefined };
    if (!position) return;
  }
}
