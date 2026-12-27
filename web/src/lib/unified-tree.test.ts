import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import finish from "../../../spec/fixtures/session-rows/finish.json";
import { todoView } from "../test-support/todo-view";
import { rowAlone } from "./mission";
import type { SessionLookup, Todo, TodoAgent } from "./todos";
import type { Machine, Session } from "./types";
import { dotsOf, dotsRoom, staticRunsLine, subtaskMembers, type DotState } from "./unified-tree";

const at = (minsAgo: number) => new Date(Date.now() - minsAgo * 60_000).toISOString();
const agent = (id: string, patch: Partial<TodoAgent> = {}): TodoAgent =>
  ({ machine_id: "box", session_id: id, linked_at: at(60), cwd: "/work/persona", ...patch }) as TodoAgent;
const helper = (id: string, minsAgo: number, patch: Partial<TodoAgent> = {}): TodoAgent =>
  agent(id, { source: "spawned", via: "box/work", linked_at: at(minsAgo), ...patch });
const session = (id: string, patch: Partial<Session> = {}): Session =>
  ({ machine_id: "box", session_id: id, title: id, cwd: "/work/persona", agent: "claude", model: "claude-sonnet-5-6", effort: "max", state: "working", status: "working", updated_at: at(1), ...patch }) as Session;

const MACHINES: Machine[] = [
  { id: "box", name: "dev-linux-01", online: true },
  { id: "mac", name: "dev-mac-02", online: true },
  { id: "off", name: "offline-box", online: false },
];

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => { storage.set(key, value); },
    removeItem: (key: string) => { storage.delete(key); },
  });
});
afterEach(() => vi.unstubAllGlobals());

describe("unified-tree projection", () => {
  it("groups recursive collaborating sub-agents into strict 3-tier order (running -> waiting -> done) with static metadata only", () => {
    const todo: Todo = {
      id: "t1", title: "Wait & terminal v2", origin: "main", created_at: at(120), updated_at: at(1),
      view: todoView("agent_running"),
      agents: [
        agent("work"),
        helper("probe-idle", 40, { title: "probe: self-wake order", agent: "agy", cwd: "/work/probe-lab" }),
        helper("verify-run", 30, { title: "verify: codex telemetry", agent: "codex" }),
        helper("deep-run", 20, { via: "box/verify-run", title: "deep: trace child", machine_id: "mac" }),
        helper("old-done", 50, { title: "baseline: old diff", released_at: at(10) }),
        helper("broken", 15, { start_error: "Launcher missing" }),
      ],
    } as Todo;

    const sessions = new Map<string, Session>([
      ["box/work", session("work", { activity: "Running go test ./..." })],
      ["box/probe-idle", session("probe-idle", { agent: "agy", cwd: "/work/probe-lab", model: "Gemini Neon (XHigh)", effort: "xhigh", state: "idle", status: "idle" })],
      ["box/verify-run", session("verify-run", { agent: "codex", model: "gpt-5.4", effort: "high", state: "working", status: "working", activity: "Calling a2a_send" })],
      ["mac/deep-run", session("deep-run", { machine_id: "mac", state: "working", status: "working", activity: "Reading file" })],
    ]);
    const lookup: SessionLookup = (mid, sid) => sessions.get(`${mid}/${sid}`);
    const task = rowAlone(todo, lookup, Date.now());
    const m = subtaskMembers(todo, [todo], task, { asking: false, live: true, lookup, online: true }, MACHINES);

    expect(m.workers.map((w) => w.key)).toEqual(["box/work"]);
    // Urgent (failed) pins before live within Running helpers
    expect(m.runningHelpers.map((h) => [h.key, h.mark, h.nestedDepth])).toEqual([
      ["box/broken", "failed", 0],
      ["box/verify-run", "live", 0],
      ["mac/deep-run", "live", 1],
    ]);
    expect(m.waitingHelpers.map((h) => [h.key, h.mark])).toEqual([["box/probe-idle", "agent"]]);
    expect(m.doneHelpers.map((h) => [h.key, h.mark])).toEqual([["box/old-done", "done"]]);

    // Static metadata never includes session.activity; remote machine includes computer name
    expect(m.workers[0].staticMeta).not.toContain("go test");
    expect(m.workers[0].staticMeta).toContain("persona");
    expect(m.runningHelpers[1].staticMeta).not.toContain("a2a_send");
    expect(m.runningHelpers[2].staticMeta).toContain("dev-mac-02");
  });

  it("only marks a reachable collaborator standing by after a clean turn as ready", () => {
    const todo = { id: "t", title: "Review", agents: [agent("work"), helper("review", 10)], view: todoView("agent_running") } as Todo;
    const mark = (patch: Partial<Session>, online = true, machines = MACHINES) => {
      const lookup: SessionLookup = (_, id) => session(id, id === "work" ? {} : { state: "idle", status: "idle", ...patch });
      const members = subtaskMembers(todo, [todo], rowAlone(todo, lookup, Date.now()), { asking: false, live: true, lookup, online }, machines);
      return members.waitingHelpers[0]?.mark;
    };
    for (const row of finish) expect(mark(row.session as Partial<Session>), row.session.session_id).toBe(row.mark);
    const reaped = { status: "offline", capabilities: { stop_cause: "idle" }, completed_at: at(2) };
    expect(mark({ ...reaped, state: "unread" })).toBe("agent");
    expect(mark(reaped, true, [{ ...MACHINES[0], online: false }])).toBe("away");
    expect(mark({ ...reaped, state: "offline" })).toBe("away");
    expect(mark({ ...reaped, status: "interrupted" })).toBe("away");
    expect(mark({ ...reaped, capabilities: { stop_cause: "user" } })).toBe("away");
    expect(mark({ ...reaped, turn_error: "Turn failed" })).toBe("away");
    expect(mark({ state: "unread", status: "done" })).toBe("agent");
    expect(mark({ starting: true })).toBe("not_started");
    expect(mark({ state: "unknown", status: "unknown" })).toBe("unknown");
    expect(mark({ turn_error: "Interrupted" })).toBe("unknown");
    expect(mark({ completed_at: at(2) }, false)).toBe("away");
  });

  it("preserves #45 lookup.gone: an Agent with no pushed hub row is classified as waiting/away, never running", () => {
    const todo: Todo = {
      id: "t2", title: "Release", origin: "main", created_at: at(60), updated_at: at(1),
      view: todoView("agent_running"),
      agents: [agent("work"), helper("gone-helper", 20), helper("off-helper", 10, { machine_id: "off" })],
    } as Todo;
    const lookup: SessionLookup = Object.assign(
      (mid: string, sid: string) => (mid === "box" && sid === "work" ? session("work") : undefined),
      { gone: (mid: string, sid: string) => mid === "box" && sid === "gone-helper" },
    );
    const task = rowAlone(todo, lookup, Date.now());
    const m = subtaskMembers(todo, [todo], task, { asking: false, live: true, lookup, online: true }, MACHINES);

    expect(m.runningHelpers).toEqual([]);
    expect(m.waitingHelpers.map((h) => [h.key, h.mark, h.gone, h.away])).toEqual([
      ["box/gone-helper", "away", true, false],
      ["off/off-helper", "away", false, true],
    ]);
  });

  it("formats staticRunsLine cleanly with and without computer name", () => {
    expect(staticRunsLine(["dev-linux-01", "persona", "Sonnet 5.6", "最高"], false)).toBe("persona · Sonnet 5.6 · 最高");
    expect(staticRunsLine(["dev-mac-02", "persona", "Sonnet 5.6", "最高"], true)).toBe("dev-mac-02 · persona · Sonnet 5.6 · 最高");
    expect(staticRunsLine(["dev-linux-01", "", "", ""], false)).toBe("dev-linux-01");
  });
});

describe("the dots of a fold", () => {
  const many = (state: DotState, n: number) => Array<DotState>(n).fill(state);

  it("draws one for each up to five, most urgent first: needs, failed, live, waits, away, done, then idle and called off", () => {
    expect(dotsOf(["agent", "done", "away", "waits", "live"])).toEqual({ dots: ["live", "waits", "away", "done", "agent"], more: 0 });
    expect(dotsOf(["undone", "done", "failed", "needs", "handed"])).toEqual({ dots: ["needs", "failed", "live", "done", "undone"], more: 0 });
    // an idle Agent and a called-off subtask weigh the same: as they came
    expect([dotsOf(["undone", "agent"]).dots, dotsOf(["agent", "undone"]).dots]).toEqual([["undone", "agent"], ["agent", "undone"]]);
  });

  it("past five draws four, one at least of each state there is, and counts the rest", () => {
    expect(dotsOf([...many("done", 18), ...many("waits", 2)])).toEqual({ dots: ["waits", "waits", "done", "done"], more: 16 });
    expect(dotsOf([...many("done", 30), "agent", "away"])).toEqual({ dots: ["away", "done", "done", "agent"], more: 28 });
    // more states than room: the four most urgent
    expect(dotsOf(["agent", "done", "away", "waits", "live", ...many("done", 3)])).toEqual({ dots: ["live", "waits", "away", "done"], more: 4 });
    expect(dotsOf(many("done", 20))).toEqual({ dots: many("done", 4), more: 16 });
  });

  it("asks for the room of what it draws, not of how many it holds", () => {
    expect([[], ["done"], many("done", 2), many("done", 3), many("done", 5), many("done", 6), many("done", 100)].map((marks) => dotsRoom(marks as DotState[])))
      .toEqual([undefined, "1", "2", "3-5", "3-5", "many", "many"]);
  });
});
