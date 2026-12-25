// The safety net under a chat's live stream (#3139). The page follows a session by WebSocket pushes, the hub says when
// that stream has started again (`watching`), and the page then reads the newest page once. Should both be lost, the
// session list still says the transcript grew: its `rev` moved since the page's newest read was sent, or its
// `updated_at` is newer than the newest item the page holds. Once nothing has come for a while the page reads the
// newest page by itself, silently. QUIET_STREAM counts how often it did; most find nothing new, as below.
//
// The rev catches the last line of a burst whose push was lost (#1179): its `updated_at` is within `STALE_SLACK_MS` of
// the line before, which the page holds. A push never settles a moved rev, as nothing says which lines the rev was
// for: the list comes from the node's poll and the push from its transcript watch, so a list can come before the push
// for an earlier line, and the lost line behind it. Only a read sent after the move does.

/** No items for this long before a page that looks behind reads. */
export const STALE_QUIET_MS = 10_000;
/** The list's `updated_at` is the file's mtime and an item's `ts` the line's own clock: closer than this is the same write. */
const STALE_SLACK_MS = 1000;
/** The user-timing mark left for each read this net made (`performance.getEntriesByName`). */
export const QUIET_STREAM = "persona:quiet-stream";

export interface StaleView {
  /** The session's `updated_at` as the list has it now. */
  updatedAt?: string;
  /** The newest item the page holds, in ms (0: none, or none with a time). */
  lastItemAt: number;
  /** The session's rev moved since the page's newest read that came back was sent (`RevWatch.unread`). */
  revUnread?: boolean;
  /** When the rev last moved, in ms (0: not since the page opened): the lines it was for may still be on their way. */
  revMovedAt?: number;
  /** When items last came (a push or a read), in ms. */
  lastArrival: number;
  /** The `updated_at` the last read was for: a write that added no items (a title, a mode) is not read for twice. */
  checkedFor?: string;
  now: number;
}

/** Whether the transcript is ahead of the page and nothing has come of it for a while. */
export function streamQuiet(v: StaleView): boolean {
  if (!v.revUnread && !newerThanItems(v)) return false;
  return v.now - Math.max(v.lastArrival, v.revMovedAt ?? 0) >= STALE_QUIET_MS;
}

/** The list's `updated_at` is past the page's newest item, and no read was for it yet. */
function newerThanItems(v: StaleView): boolean {
  if (!v.updatedAt || v.updatedAt === v.checkedFor) return false;
  const updated = Date.parse(v.updatedAt);
  return Number.isFinite(updated) && updated > v.lastItemAt + STALE_SLACK_MS;
}

/** A session's `rev` (its transcript's size) as an open page hears it, from the list and from the hub's `revs` event,
 *  and whether a read was sent since it last moved. */
export class RevWatch {
  private rev?: number;
  private moves = 0;
  /** `moves` when the newest read that came back was sent. */
  private read = 0;
  /** When the rev last moved, in ms (0: not since the page opened). */
  movedAt = 0;

  /** `rev`: what the page has when its first read is sent, which that read covers. Without one, the first rev heard is
   *  a move: the page cannot tell whether its first read covered it. */
  constructor(rev: number | undefined) {
    this.rev = rev;
  }

  heard(rev: number | undefined, now: number): void {
    if (rev === undefined || rev === this.rev) return;
    this.rev = rev;
    this.moves++;
    this.movedAt = now;
  }

  /** A read is being sent; give what this returns to `answered` once it came back. */
  sending(): number {
    return this.moves;
  }

  /** A read came back: it holds every line written before it was sent, which the moves heard by then were for. */
  answered(sent: number): void {
    this.read = Math.max(this.read, sent);
  }

  /** The rev moved since the newest read that came back was sent. */
  get unread(): boolean {
    return this.moves > this.read;
  }
}

/** The time of the newest item with one, in ms (0 when none has). */
export function newestItemAt(items: readonly { ts?: string }[]): number {
  for (let i = items.length - 1; i >= 0; i--) {
    const at = Date.parse(items[i].ts ?? "");
    if (Number.isFinite(at)) return at;
  }
  return 0;
}
