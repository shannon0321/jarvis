// In which group the sidebar has an Agent by time, in what order, and when it goes from one to another.
import { describe, expect, it } from "vitest";
import { agentTimes, type TimeStand } from "./agent-times";
import { agentKey, NO_PINS } from "./pins";
import type { Session } from "./types";

// by this computer's calendar, wherever the test runs
const NOW = new Date(2026, 11, 25, 10, 0).getTime(), HOUR = 3600_000;
const ago = (hours: number) => new Date(NOW - hours * HOUR).toISOString();
const agent = (id: string, hours: number, over: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: id, title: id, cwd: "/work/app", status: "idle", state: "idle", started_at: ago(hours + 1), updated_at: ago(hours), ...over });
const nobody: ReadonlyMap<string, TimeStand> = new Map();
const list = (rows: Session[], over: Partial<Parameters<typeof agentTimes>[1]> = {}) => {
  const { groups, stands } = agentTimes(rows, { pins: NO_PINS, now: NOW, away: new Set(), before: nobody, watched: false, ...over });
  return { stands, read: groups.map(({ time, rows }) => `${time}: ${rows.map((s) => s.session_id).join()}`) };
};

describe("the list by time", () => {
  it("has who is under way, then the days by the calendar, each only when it holds somebody", () => {
    expect(list([agent("w", 50, { state: "working", status: "working" }), agent("morning", 3), agent("midnight", 10), agent("late", 10.1), agent("yesterday", 33), agent("wed", 34.1), agent("week", 153), agent("old", 154.1), agent("unsaid", 0, { updated_at: undefined })]).read)
      .toEqual(["active: w", "today: morning,midnight", "yesterday: late,yesterday", "week: wed,week", "earlier: old,unsaid"]);
    expect(list([agent("old", 900)]).read).toEqual(["earlier: old"]);
    expect(list([]).read).toEqual([]);
  });

  it("has first who asks, then who was started last; and in a day who came to rest last, as the time at a row's end says", () => {
    const rows = [agent("a", 0, { state: "working", status: "working", started_at: ago(9) }), agent("b", 0, { state: "working", status: "working", started_at: ago(2) }), agent("asks", 1, { state: "needs_you", status: "needs_you", started_at: ago(20) }), agent("starts", 1, { starting: true, started_at: ago(0) }),
      agent("early", 5, { started_at: ago(6) }), agent("just", 1, { started_at: ago(90) })];
    expect(list(rows).read).toEqual(["active: asks,starts,b,a", "today: just,early"]);
  });

  it("does not take an Agent for one at work on a computer that is out of reach", () => {
    expect(list([agent("w", 30, { state: "working", status: "working" })], { away: new Set(["m1"]) }).read).toEqual(["yesterday: w"]);
  });

  it("has the pinned ones at hand however long ago they did something, the last one pinned first; at work they stand with those at work", () => {
    const pins = { spaces: [], sessions: ["m1/b", "m1/a", "m1/w"] };
    expect(list([agent("a", 900), agent("b", 400), agent("w", 0, { state: "working", status: "working" }), agent("c", 1)], { pins }).read).toEqual(["active: w", "pinned: b,a", "today: c"]);
  });

  it("moves nobody at rest for news of them, only for another day", () => {
    const rows = [agent("a", 1), agent("b", 3), agent("y", 26)], first = list(rows);
    expect(first.read).toEqual(["today: a,b", "yesterday: y"]);
    const news = [rows[0]!, { ...rows[1]!, updated_at: ago(0), title: "b" }, rows[2]!], then = list(news, { before: first.stands });
    expect(then.read).toEqual(first.read);
    // the page that is opened next has them by the times it says
    expect(list(news).read).toEqual(["today: b,a", "yesterday: y"]);
    expect(list([rows[0]!, rows[1]!, { ...rows[2]!, updated_at: ago(0.5) }], { before: first.stands }).read).toEqual(["today: y,a,b"]);
    expect(list(rows, { before: first.stands, now: NOW + 24 * HOUR }).read).toEqual(["yesterday: a,b", "week: y"]);
  });

  it("follows the pins", () => {
    const rows = [agent("a", 1), agent("b", 2)], first = list(rows, { pins: { spaces: [], sessions: ["m1/a", "m1/b"] } });
    expect(first.read).toEqual(["pinned: a,b"]);
    expect(list(rows, { before: first.stands, pins: { spaces: [], sessions: ["m1/b", "m1/a"] } }).read).toEqual(["pinned: b,a"]);
  });

  it("moves nobody while somebody is at the list, and has a new one there at once", () => {
    const works = agent("w", 0, { state: "working", status: "working" }), rests = agent("r", 4), first = list([works, rests]);
    expect(first.read).toEqual(["active: w", "today: r"]);
    const now = [{ ...works, state: "idle", status: "idle" } as Session, { ...rests, state: "working", status: "working", updated_at: ago(0) } as Session, agent("new", 0, { state: "working", status: "working", started_at: ago(0) })];
    const watched = list(now, { before: first.stands, watched: true });
    expect(watched.read).toEqual(["active: new,w", "today: r"]);
    expect(list(now, { before: watched.stands }).read).toEqual(["active: new,r", "today: w"]);
    expect([...watched.stands.keys()]).toEqual(now.map(agentKey));
  });
});
