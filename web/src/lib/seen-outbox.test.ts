// The seen outbox (lib/seen-outbox.ts): a session this page marked seen stays seen until the hub's own rows say it was
// recorded, a new turn ended, or the agent works or needs you again.
import { describe, expect, it } from "vitest";
import { dueMarks, heldRows, heldSeen, liveMarks, markOver, newMark, nextDue, SEEN_CONFIRM_MS, SEEN_KEEP_MS, SEEN_SETTLE_MS, seenCopy, settleMarks, turnUnseen, unansweredMarks, unopened, unseen, type SeenMark } from "./seen-outbox";
import { runtimeIdentity } from "./runtime-list";
import type { Session } from "./types";

const T0 = Date.parse("2026-01-01T00:00:00Z");
const row = (patch: Partial<Session> = {}): Session => ({
  machine_id: "m", session_id: "s", title: "s", cwd: "/", status: "done", state: "unread",
  updated_at: "2026-01-01T00:00:00Z", seen_at: "0001-01-01T00:00:00Z", ...patch,
});

describe("seen outbox", () => {
  it("keeps the completion unread through an idle reap until the same turn is seen", () => {
    const stopped = row({ status: "offline", capabilities: { stop_cause: "idle" }, completed_at: new Date(T0).toISOString() });
    expect(turnUnseen(stopped)).toBe(true);
    expect(turnUnseen(seenCopy(stopped))).toBe(false);
    expect(turnUnseen({ ...stopped, capabilities: { stop_cause: "restart" } })).toBe(false);
  });

  it("only waits for unread agents", () => {
    expect(newMark(row(), T0)).toBeDefined();
    expect(newMark(row({ state: "idle" }), T0)).toBeUndefined();
    expect(newMark(row({ state: "working", status: "working" }), T0)).toBeUndefined();
  });

  it("waits for Just finished agents too, and shows them seen meanwhile (#9751)", () => {
    const finished = row({ state: "idle", work: { phase: "done", line: "Merged", just_finished: true } });
    const mark = newMark(finished, T0)!;
    expect(mark).toBeDefined();
    const shown = heldSeen(finished, mark, T0 + 1000);
    expect(shown.state).toBe("idle");
    expect(shown.work).toEqual({ phase: "done", line: "Merged", just_finished: false });
    expect(markOver({ ...finished, seen_at: "2026-01-01T00:00:03Z", work: { phase: "done", line: "Merged" } }, mark, T0 + 3000)).toBe(true);
    // a done one seen after its turn ended waits for nothing
    expect(newMark(row({ state: "idle", work: { phase: "done", line: "Merged" }, seen_at: "2026-01-01T00:00:01Z" }), T0)).toBeUndefined();
  });

  it("reads a turn nobody looked at by the hub's own Unread rule (#14447)", () => {
    const done = (patch: Partial<Session> = {}) => row({ state: "idle", work: { phase: "done", line: "Merged" }, ...patch });
    expect(turnUnseen(done())).toBe(true); // never seen: the hub's zero time
    expect(turnUnseen(done({ seen_at: "2025-12-31T23:00:00Z" }))).toBe(true); // seen before this turn ended
    expect(turnUnseen(done({ seen_at: "2025-12-31T23:59:59Z" }))).toBe(false); // within the hub's 2 s slack
    expect(turnUnseen(done({ seen_at: "2026-01-01T00:00:01Z" }))).toBe(false); // seen after
    expect(turnUnseen(done({ status: "idle" }))).toBe(false); // seen in its host (herdr, the desktop app)
    expect(turnUnseen(done({ status: "offline" }))).toBe(false);
    expect(turnUnseen(done({ seen_at: undefined }))).toBe(false); // a hub that sends no seen_at says nothing
    // Finished, not opened: Seen as far as its state goes, out of Unread by the triage
    expect(unopened(done())).toBe(true);
    expect(unopened(done({ work: { phase: "blocked", on: "external", wake_at: "2026-01-01T01:00:00Z" } }))).toBe(true);
    expect(unopened(row())).toBe(false); // Unread is its own state
    expect(unopened(done({ work: undefined }))).toBe(false); // no triage took it out of Unread
    expect(unopened(done({ assistant: true }))).toBe(false); // a Persona chat keeps its own marks
    expect(unopened(done({ todo_role: "leader" }))).toBe(false); // a supervisor never lights unread dots
    expect(unseen(row({ todo_role: "leader" }))).toBe(false);
    expect(newMark(row({ todo_role: "leader" }), T0)).toBeUndefined();
  });

  it("waits for Finished, not opened agents too, and shows them seen meanwhile (#14447)", () => {
    const old = row({ state: "idle", work: { phase: "done", line: "Merged" }, seen_at: "2025-12-31T20:00:00Z" });
    expect(unseen(old)).toBe(true);
    const mark = newMark(old, T0)!;
    expect(mark).toBeDefined();
    const shown = heldSeen(old, mark, T0 + 1000);
    expect(unopened(shown)).toBe(false);
    expect(shown.seen_at).toBe(old.updated_at);
    // the hub recorded it, or another turn ended since: the mark is over
    expect(markOver({ ...old, seen_at: "2026-01-01T00:00:03Z" }, mark, T0 + 3000)).toBe(true);
    expect(markOver({ ...old, updated_at: "2026-01-01T00:05:00Z" }, mark, T0 + 3000)).toBe(true);
    // "Mark all as seen" and an Unread row held seen do not turn into it either
    expect(unopened(seenCopy(row({ work: { phase: "done" } })))).toBe(false);
  });

  it("holds an unread row seen until the hub records it", () => {
    const mark = newMark(row(), T0)!;
    // the hub's next list still says unread (the seen was lost or not taken yet): shown seen
    expect(heldSeen(row(), mark, T0 + 1000).state).toBe("idle");
    expect(markOver(row(), mark, T0 + 1000)).toBe(false);
    // the hub recorded it: the mark is over
    expect(markOver(row({ state: "idle", seen_at: "2026-01-01T00:00:03Z" }), mark, T0 + 3000)).toBe(true);
  });

  it("does not take the page's own seen_at for the hub's record", () => {
    const local = "2026-01-01T00:00:01.000Z";
    const mark = newMark(row(), T0, local)!;
    expect(markOver(row({ state: "idle", seen_at: local }), mark, T0 + 1000)).toBe(false);
  });

  it("lets a new turn, work or a question show again", () => {
    const mark = newMark(row(), T0)!;
    // the transcript touched without a new turn (inside the hub's 2 s): still the same turn
    expect(markOver(row({ updated_at: "2026-01-01T00:00:01Z" }), mark, T0)).toBe(false);
    // another turn ended after the look: unread again
    const next = row({ updated_at: "2026-01-01T00:01:00Z" });
    expect(markOver(next, mark, T0)).toBe(true);
    expect(heldSeen(next, mark, T0).state).toBe("unread");
    expect(markOver(row({ state: "working", status: "working" }), mark, T0)).toBe(true);
    expect(markOver(row({ state: "needs_you", status: "blocked" }), mark, T0)).toBe(true);
  });

  it("gives up after a while", () => {
    const mark = newMark(row(), T0)!;
    expect(markOver(row(), mark, T0 + SEEN_KEEP_MS + 1)).toBe(true);
    expect(liveMarks({ a: mark }, T0 + SEEN_KEEP_MS + 1)).toEqual({});
  });

  it("keeps the same array when nothing is held", () => {
    const rows = [row({ session_id: "a" }), row({ session_id: "b" })];
    expect(heldRows(rows, {}, T0)).toBe(rows);
    const held = heldRows(rows, { [runtimeIdentity(rows[1])]: newMark(rows[1], T0)! }, T0);
    expect(held[0]).toBe(rows[0]);
    expect(held[1].state).toBe("idle");
  });

  it("retries a socket mark over HTTP after SEEN_CONFIRM_MS, and resends what was not answered", () => {
    const socket: SeenMark = { ...newMark(row(), T0)!, route: "socket" };
    const http: SeenMark = { ...socket, route: "http" };
    const answered: SeenMark = { ...http, answered: true };
    const marks = { a: socket, b: http, c: answered };
    expect(dueMarks(marks, T0 + SEEN_CONFIRM_MS - 1)).toEqual([]);
    expect(dueMarks(marks, T0 + SEEN_CONFIRM_MS)).toEqual(["a"]);
    expect(nextDue(marks, T0)).toBe(T0 + SEEN_CONFIRM_MS);
    expect(unansweredMarks(marks, T0)).toEqual(["a", "b"]);
  });
});

describe("seen outbox: settling and counts", () => {

  it("holds a row read before the hub recorded the mark while it settles, and lets go after", () => {
    const stale = row();
    const id = runtimeIdentity(stale);
    const marks = { [id]: newMark(stale, T0)! };
    // one list (the chat's, the store's) shows it recorded
    const settled = settleMarks([row({ state: "idle", seen_at: "2026-01-01T00:00:01Z" })], marks, T0 + 1000);
    expect(settled[id].recordedAt).toBe(T0 + 1000);
    // the sidebar's list has not read since: its row is still the one before the look, and is drawn seen
    expect(heldSeen(stale, settled[id], T0 + 2000).state).toBe("idle");
    // nothing more is sent for it
    expect(dueMarks({ ...settled, [id]: { ...settled[id], sentAt: T0 } }, T0 + SEEN_CONFIRM_MS)).toEqual([]);
    expect(unansweredMarks(settled, T0 + 2000)).toEqual([]);
    expect(nextDue(settled, T0 + 2000)).toBeUndefined();
    // a later row saying recorded again keeps the first time
    expect(settleMarks([row({ state: "idle", seen_at: "2026-01-01T00:00:01Z" })], settled, T0 + 5000)).toBe(settled);
    // settled long enough: gone
    expect(liveMarks(settled, T0 + 1000 + SEEN_SETTLE_MS + 1)).toEqual({});
  });

  it("drops a settling mark at once when the agent moves on", () => {
    const id = runtimeIdentity(row());
    const settled = settleMarks([row({ state: "idle", seen_at: "2026-01-01T00:00:01Z" })], { [id]: newMark(row(), T0)! }, T0 + 1000);
    const next = row({ updated_at: "2026-01-01T00:01:00Z", seen_at: "2026-01-01T00:00:01Z" });
    expect(heldSeen(next, settled[id], T0 + 2000).state).toBe("unread");
    expect(settleMarks([next], settled, T0 + 2000)).toEqual({});
    expect(settleMarks([row({ state: "working", status: "working" })], settled, T0 + 2000)).toEqual({});
  });

  it("keeps the same marks when no row changes them", () => {
    const id = runtimeIdentity(row());
    const marks = { [id]: newMark(row(), T0)! };
    expect(settleMarks([row(), row({ session_id: "other" })], marks, T0 + 1000)).toBe(marks);
  });

});
