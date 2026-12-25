import { describe, expect, it } from "vitest";
import { newestItemAt, RevWatch, STALE_QUIET_MS, streamQuiet, type StaleView } from "./stale-page";

const T0 = Date.parse("2026-11-05T10:00:00Z");
const behind = (over: Partial<StaleView> = {}): StaleView => ({
  updatedAt: new Date(T0 + 60_000).toISOString(),
  lastItemAt: T0 + 20_000,
  lastArrival: T0,
  now: T0 + STALE_QUIET_MS + 1,
  ...over,
});

describe("streamQuiet", () => {
  it("is when the list is newer than the newest item and nothing has come for a while", () => {
    expect(streamQuiet(behind())).toBe(true);
  });

  it("is not while the page is caught up, or the write is the item's own", () => {
    expect(streamQuiet(behind({ lastItemAt: T0 + 60_000 }))).toBe(false);
    expect(streamQuiet(behind({ lastItemAt: T0 + 59_500 }))).toBe(false); // mtime a moment after the line's clock
    expect(streamQuiet(behind({ updatedAt: undefined }))).toBe(false);
    expect(streamQuiet(behind({ updatedAt: "not a time" }))).toBe(false);
  });

  it("waits for the stream, and after a read: something came a moment ago", () => {
    expect(streamQuiet(behind({ now: T0 + STALE_QUIET_MS - 1 }))).toBe(false);
    expect(streamQuiet(behind({ lastArrival: T0 + 3000, now: T0 + 3000 + STALE_QUIET_MS - 1 }))).toBe(false);
  });

  it("does not read twice for a write that added no items", () => {
    const v = behind();
    expect(streamQuiet({ ...v, checkedFor: v.updatedAt })).toBe(false);
    expect(streamQuiet({ ...v, checkedFor: new Date(T0 + 30_000).toISOString() })).toBe(true); // it moved on since
  });

  it("reads once per write for a page with no timed item", () => {
    expect(streamQuiet(behind({ lastItemAt: 0 }))).toBe(true);
  });
});

describe("streamQuiet by rev (#1179)", () => {
  // The last line of a burst, written 0.3 s after the line before, whose push was lost: the list's updated_at is within
  // the slack of the newest line the page holds, but the session's rev moved since the page last read.
  const burst = (over: Partial<StaleView> = {}): StaleView =>
    behind({ updatedAt: new Date(T0 + 20_300).toISOString(), revUnread: true, revMovedAt: T0, ...over });

  it("is when the rev moved since the page last read, though updated_at is within the slack", () => {
    expect(streamQuiet(burst({ revUnread: false }))).toBe(false); // by time alone it is the newest line's own write
    expect(streamQuiet(burst())).toBe(true);
  });

  it("waits until nothing came and the rev did not move for a while", () => {
    const moved = T0 + 1000;
    expect(streamQuiet(burst({ lastArrival: T0 - 10_000, revMovedAt: moved, now: moved + STALE_QUIET_MS - 1 }))).toBe(false);
    expect(streamQuiet(burst({ lastArrival: T0 - 10_000, revMovedAt: moved, now: moved + STALE_QUIET_MS }))).toBe(true);
    expect(streamQuiet(burst({ lastArrival: moved, revMovedAt: T0, now: moved + STALE_QUIET_MS - 1 }))).toBe(false);
  });

  it("is not settled by a read for the same updated_at: a `revs` event moves only the rev", () => {
    const v = burst();
    expect(streamQuiet({ ...v, checkedFor: v.updatedAt })).toBe(true);
    expect(streamQuiet({ ...v, updatedAt: undefined })).toBe(true);
  });
});

describe("RevWatch", () => {
  it("takes the rev the page had when it first read as no move", () => {
    const w = new RevWatch(100);
    w.heard(100, T0);
    w.heard(undefined, T0);
    expect(w.unread).toBe(false);
    expect(w.movedAt).toBe(0);
    w.heard(110, T0 + 5);
    expect(w.unread).toBe(true);
    expect(w.movedAt).toBe(T0 + 5);
  });

  it("without a rev then, counts the first one heard as a move", () => {
    const w = new RevWatch(undefined);
    expect(w.unread).toBe(false);
    w.heard(100, T0);
    expect(w.unread).toBe(true);
  });

  it("is settled by a read sent after the move", () => {
    const w = new RevWatch(100);
    w.heard(110, T0);
    w.answered(w.sending());
    expect(w.unread).toBe(false);
    w.heard(110, T0 + 1); // the list catching up with a `revs` event it already heard
    expect(w.unread).toBe(false);
  });

  it("is not settled by a read sent before the move, however late that read comes back", () => {
    const w = new RevWatch(100);
    const read = w.sending();
    w.heard(110, T0);
    w.answered(read);
    expect(w.unread).toBe(true);
  });

  it("a read that comes back after a later one settles no less", () => {
    const w = new RevWatch(100);
    const early = w.sending();
    w.heard(110, T0);
    const late = w.sending();
    w.answered(late);
    w.answered(early);
    expect(w.unread).toBe(false);
  });
});

describe("newestItemAt", () => {
  it("is the last item that has a time", () => {
    expect(newestItemAt([{ ts: "2026-11-05T10:00:00Z" }, { ts: "2026-11-05T10:00:05Z" }, {}])).toBe(Date.parse("2026-11-05T10:00:05Z"));
    expect(newestItemAt([{}, {}])).toBe(0);
    expect(newestItemAt([])).toBe(0);
  });
});
