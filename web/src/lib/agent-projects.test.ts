// In what order the sidebar has its Agents by folder, and which of them stand in it.
import { describe, expect, it } from "vitest";
import { agentComputers as computersOf, inSight, projectKeys, standing, startedAt, type AgentProject } from "./agent-projects";
import { agentKey, NO_PINS } from "./pins";
import type { Session } from "./types";

const NOW = Date.parse("2026-12-25T08:00:00Z");
const ago = (hours: number) => new Date(NOW - hours * 3600_000).toISOString();
const agent = (id: string, over: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: id, title: id, cwd: "/work/app", repo_root: "/work/app", status: "idle", state: "idle", started_at: ago(10), updated_at: ago(2), ...over });
const ids = (rows: Session[]) => rows.map((s) => s.session_id).join();
const project = ({ name, above, rows, earlier }: AgentProject) => `${[name, above].filter(Boolean).join(" · ")}: ${ids(rows)}${earlier.length ? ` | ${ids(earlier)}` : ""}`;
const all = (...rows: Session[]) => new Set(rows.map(agentKey));
/** Each computer, its projects, and behind them those with nobody in sight. */
const list = (rows: Session[], { shown = all(...rows), pins = NO_PINS, order = ["m1", "m2"] } = {}) =>
  computersOf(rows, projectKeys(rows), shown, pins, order).map(({ id, projects, old }) => [id, projects.map(project), old.map(project)]);

describe("the list by folder", () => {
  it("has the computers in the hub's order and on each its projects by name; the Agent started last is first in its own", () => {
    const rows = [agent("n", { repo_root: "/n/notes", started_at: ago(1) }), agent("else", { machine_id: "m2", started_at: ago(0) }), agent("old", { started_at: ago(30) }), agent("tree", { cwd: "/x/.herdr/worktrees/app/t1", started_at: ago(3) }), agent("ten", { repo_root: "/n/v10" }), agent("two", { repo_root: "/n/v2" })];
    expect(list(rows)).toEqual([["m1", ["app: tree,old", "notes: n", "v2: two", "v10: ten"], []], ["m2", ["app: else"], []]]);
    expect(list(rows, { order: ["m2", "m1"] }).map(([id]) => id)).toEqual(["m2", "m1"]);
    // before the hub has named its computers: as their first Agents come
    expect(list(rows, { order: [] }).map(([id]) => id)).toEqual(["m1", "m2"]);
  });

  it("tells two folders of one name apart by what they are in, and has one whose worktree is gone under the name git knew", () => {
    const rows = [agent("a", { repo_root: "/data/u/src/app" }), agent("b", { repo_root: "/data/u/app", started_at: ago(20) }), agent("gone", { repo_root: undefined, cwd: "/x/.herdr/worktrees/app/t9", started_at: ago(30) }),
      agent("m", { machine_id: "m2", repo_root: "/srv/app", started_at: ago(40) }), agent("lost", { machine_id: "m2", repo_root: undefined, cwd: "/x/.herdr/worktrees/tools/t1", started_at: ago(50) })];
    expect(list(rows)).toEqual([["m1", ["app · src: a,gone", "app · u: b"], []], ["m2", ["app: m", "tools: lost"], []]]);
  });

  it("has those in no folder last", () => {
    expect(list([agent("loose", { cwd: "", repo_root: undefined }), agent("z", { repo_root: "/n/zebra" })])).toEqual([["m1", ["zebra: z", ": loose"], []]]);
  });

  it("knows a project by the key its fold was kept under before", () => {
    const rows = [agent("a", { repo_root: undefined, cwd: "/data/u/work_dev/" })];
    expect(computersOf(rows, projectKeys(rows), all(...rows), NO_PINS)[0]!.projects[0]!.key).toBe('directory:["m1","/data/u/work_dev"]');
  });

  it("stands still whatever an Agent does: works, asks, ends, or is opened; and no project moves for a new one", () => {
    const rows = [agent("a", { started_at: ago(1) }), agent("b", { started_at: ago(2) }), agent("n", { repo_root: "/n/notes", started_at: ago(3) })];
    const order = list(rows);
    for (const patch of [{ state: "working", updated_at: ago(0) }, { state: "needs_you", updated_at: ago(0) }, { state: "unread", updated_at: ago(0) }, { state: "offline" }] as Partial<Session>[])
      expect(list(rows.map((s) => s.session_id === "b" ? { ...s, ...patch } : s))).toEqual(order);
    expect(list([...rows, agent("n2", { repo_root: "/n/notes", started_at: ago(0) })])).toEqual([["m1", ["app: a,b", "notes: n2,n"], []]]);
  });

  it("stands still too where a computer does not say when its Agent was started", () => {
    const row = agent("unsaid", { started_at: undefined, updated_at: ago(6) });
    const first = startedAt(row);
    expect(startedAt({ ...row, updated_at: ago(0) })).toBe(first);
    expect(startedAt({ ...row, started_at: "0001-01-01T00:00:00Z" })).toBe(first); // Go's zero time says nothing
    expect(startedAt({ ...row, started_at: ago(9) })).toBe(NOW - 9 * 3600_000);
  });

  it("has a pinned Agent first in its project, the last one pinned before the others, and moves no project for it", () => {
    const rows = [agent("a", { started_at: ago(1) }), agent("b", { started_at: ago(2) }), agent("c", { started_at: ago(3) }), agent("n", { repo_root: "/n/notes", started_at: ago(9) })];
    expect(list(rows, { pins: { spaces: [], sessions: ["m1/n", "m1/c", "m1/b"] } })).toEqual([["m1", ["app: c,b,a", "notes: n"], []]]);
  });

  it("puts what is out of sight behind its project, and a project with nobody in sight behind those of its computer", () => {
    const rows = [agent("now"), agent("then", { started_at: ago(90) }), agent("gone", { repo_root: "/n/a", started_at: ago(200) }), agent("gone2", { repo_root: "/n/a", started_at: ago(100) }), agent("far", { machine_id: "m2" })];
    expect(list(rows, { shown: all(rows[0]!) })).toEqual([["m1", ["app: now | then"], ["a:  | gone2,gone"]], ["m2", [], ["app:  | far"]]]);
  });
});

describe("who stands in the list", () => {
  const sees = (over: Partial<Session>, pins = NO_PINS) => inSight(agent("a", { updated_at: ago(50), ...over }), pins, NOW);
  it("is who works, asks, goes on by itself, is pinned or did something within the day", () => {
    expect(sees({})).toBe(false);
    expect([sees({ state: "working" }), sees({ state: "needs_you" }), sees({ owner_needs_you: true }), sees({ starting: true })]).toEqual([true, true, true, true]);
    expect(sees({}, { spaces: [], sessions: ["m1/a"] })).toBe(true);
    expect([sees({ updated_at: ago(23) }), sees({ updated_at: ago(25) }), sees({ updated_at: undefined })]).toEqual(["lately", false, false]);
    expect(sees({ turn_error: "limit", turn_error_kind: "usage_limit", turn_error_resets_at: ago(-3) })).toBe(true);
  });

  it("is not who was at work on a computer that is out of reach, once a day has gone by", () => {
    for (const hours of [2, 50]) expect(inSight(agent("a", { state: "working", updated_at: ago(hours) }), NO_PINS, NOW, true)).toBe(hours === 2 && "lately");
  });

  it("is not who finished days ago and was never opened: the assistant started most of them, and told what came of them", () => {
    expect(sees({ state: "unread" })).toBe(false);
    expect(sees({ state: "unread", updated_at: ago(3) })).toBe("lately");
  });
});

describe("a crowded folder", () => {
  /** As the sidebar asks who stands. */
  const look = (rows: Session[], before: ReadonlySet<string> = new Set(), { watched = false, open = "", pins = NO_PINS, away = false } = {}) =>
    standing(rows, before, (s) => agentKey(s) === open || inSight(s, pins, NOW, away), watched, () => false);
  const folder = (rows: Session[], shown: ReadonlySet<string>) => computersOf(rows, projectKeys(rows), shown, NO_PINS)[0]!.projects[0]!;
  // forty started one after the other: two ask, fifteen work, six were done a short while ago and seventeen earlier in the day
  const ASKS = [4, 31], WORKS = [0, 3, 6, 8, 10, 13, 16, 18, 20, 23, 26, 29, 32, 35, 38], JUST = [1, 9, 15, 22, 30, 37];
  const forty = () => Array.from({ length: 40 }, (_, i) => agent(`a${i}`, { started_at: ago(i / 10), ...(ASKS.includes(i) ? { state: "needs_you" as const } : WORKS.includes(i) ? { state: "working" as const } : { updated_at: ago(JUST.includes(i) ? 1 + i / 100 : 5) }) }));

  it("shows who asks or works and the six done last, all where they were; the others are under Earlier", () => {
    const rows = forty(), app = folder(rows, look(rows)), stays = [...ASKS, ...WORKS, ...JUST];
    expect([app.rows.length, app.earlier.length]).toEqual([23, 17]);
    expect(ids(app.rows)).toBe(ids(rows.filter((_, i) => stays.includes(i))));
    expect(ids(app.earlier)).toBe(ids(rows.filter((_, i) => !stays.includes(i))));
  });

  it("moves no row when one is done, and lets none go under the pointer", () => {
    const rows = forty(), before = look(rows), done = rows.map((s) => s.session_id === "a0" ? { ...s, state: "unread" as const, updated_at: ago(0) } : s);
    expect(look(done, before, { watched: true })).toBe(before);
    // nobody there: of the six the one done longest ago makes room, and every other row keeps its place
    expect(ids(folder(done, look(done, before)).rows)).toBe(ids(folder(rows, before).rows.filter((s) => s.session_id !== "a37")));
  });

  it("brings none back under the pointer when there is room again", () => {
    const rows = Array.from({ length: 14 }, (_, i) => agent(`r${i}`, { updated_at: ago(1 + i / 10) })), before = look(rows), left = rows.slice(2);
    expect([...before]).toEqual(["m1/r0", "m1/r1", "m1/r2", "m1/r3", "m1/r4", "m1/r5"]);
    expect([...look(left, before, { watched: true })]).toEqual(["m1/r2", "m1/r3", "m1/r4", "m1/r5"]);
    expect(look(left, before).size).toBe(12);
  });

  it("is counted folder by folder and computer by computer, and one of twelve shows everybody", () => {
    const rows = [...Array.from({ length: 12 }, (_, i) => agent(`a${i}`)), ...Array.from({ length: 12 }, (_, i) => agent(`b${i}`, { machine_id: "m2" }))];
    expect(look(rows).size).toBe(24);
    expect(look([...rows, agent("a12")]).size).toBe(6 + 12);
  });

  it("keeps who is at something, pinned, open or on an open task, on a computer out of reach too", () => {
    const at = (id: string, over: Partial<Session> = {}) => agent(id, { updated_at: ago(20), ...over });
    const kept = [at("starting", { starting: true }), at("waits", { wait: { kind: "timer" } }), at("moves", { background_working: true }), at("owner", { owner_needs_you: true }),
      at("limit", { turn_error: "limit", turn_error_kind: "usage_limit", turn_error_resets_at: ago(-3) }), at("task", { todo: { id: "t", title: "t" } }), at("pinned"), at("open")];
    const rows = [...Array.from({ length: 10 }, (_, i) => agent(`r${i}`)), ...kept];
    for (const away of [false, true])
      expect([...look(rows, new Set(), { away, open: "m1/open", pins: { spaces: [], sessions: ["m1/pinned"] } })].join()).toBe([...rows.slice(0, 6), ...kept].map(agentKey).join());
  });
});

describe("who leaves the list, and when", () => {
  const a = agent("a"), b = agent("b"), rows = [a, b], none = () => false, only = (...who: Session[]) => (s: Session) => who.includes(s);
  const keys = (set: ReadonlySet<string>) => [...set].join();

  it("lets one in at once, and out only while nobody is at the list", () => {
    const first = standing(rows, new Set(), only(a), true, none);
    expect(keys(first)).toBe("m1/a");
    const both = standing(rows, first, only(b), true, none);
    expect(keys(both)).toBe("m1/a,m1/b");
    expect(keys(standing(rows, both, only(b), false, none))).toBe("m1/b");
    // one that was deleted is gone whoever looks
    expect(keys(standing([b], both, only(b), true, none))).toBe("m1/b");
    // nothing has changed: the list need not be worked out again
    expect(standing(rows, both, only(a, b), false, none)).toBe(both);
  });

  it("leaves one that was picked from an opened line where it was pressed, until that line is closed", () => {
    const first = standing(rows, new Set(), only(a), false, none), keyOf = projectKeys(rows), seen = (s: Session) => keyOf(s) === keyOf(b);
    expect(keys(standing(rows, first, only(a, b), false, seen))).toBe("m1/a");
    expect(keys(standing(rows, first, only(a, b), false, none))).toBe("m1/a,m1/b");
  });
});
