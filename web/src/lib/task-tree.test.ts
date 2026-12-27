import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { todoView } from "../test-support/todo-view";
import { agentLabel } from "./agent-role";
import { agentNodes, sameWait } from "./task-tree";
import type { TodoPlace } from "./todo-place";
import type { SessionLookup, Todo, TodoAgent } from "./todos";
import type { Session } from "./types";

const at = "2026-11-10T08:00:00Z";
const agent = (id: string, patch: Partial<TodoAgent> = {}) => ({ machine_id: "box", session_id: id, linked_at: at, title: "1.0.0.746 release", ...patch }) as TodoAgent;
const task = (agents: TodoAgent[], patch: Partial<Todo> = {}) => ({ id: "t", title: "Ship it", created_at: at, updated_at: at, agents, view: todoView("agent_running"), ...patch }) as Todo;
const keys = (todo: Todo) => agentNodes(todo, [todo], { asking: false, live: true, lookup: () => undefined }).map(({ agent: { session_id } }) => session_id);

beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date("2026-11-10T10:00:00Z")); });
afterEach(() => { vi.useRealTimers(); });

it("says what an Agent is to its task, beside its title: the part it was given, else its role, and its computer", () => {
  const roles = ([undefined, "spawned", "leader"] as const).map((source) => agentLabel(agent("a", { source }), "Devbox"));
  expect(roles).toEqual(["cockpit.role_worker", "cockpit.role_collaborator", "cockpit.role_supervisor"].map((role) => `${t(role)} · Devbox`));
  expect(agentLabel(agent("a", { assignment: { title: "Write the notes" } as TodoAgent["assignment"] }), "Devbox")).toBe("Write the notes · Devbox");
});

it("stands them in one order, whichever joined last: who does the work, who was brought in to help, who checks it", () => {
  const joined = (id: string, minute: number, source?: TodoAgent["source"]) => agent(id, { source, linked_at: `2026-11-10T08:${String(minute).padStart(2, "0")}:00Z` });
  // the hub lists whoever joined last first
  const hub = [joined("helper-2", 9, "spawned"), joined("lead", 7, "leader"), joined("helper-1", 5, "spawned"), joined("second", 3), joined("first", 1)];
  const order = ["first", "second", "helper-1", "helper-2", "lead"];
  expect(keys(task(hub))).toEqual(order);
  expect(keys(task([...hub].reverse()))).toEqual(order);
});

it("lists who is on an open task, its supervisor last, and nobody who left or did not start", () => {
  const agents = [agent("lead", { source: "leader" }), agent("work"), agent("gone", { released_at: at }), agent("put-off", { dismissed_at: at }), agent("no-start", { start_error: "No such folder" }), agent("check", { source: "review" })];
  expect(keys(task(agents))).toEqual(["work", "lead"]);
  expect(keys(task([agent("review", { source: "review" })], { done_at: at, view: todoView("completed") }))).toEqual([]);
});

it("knows a wait of its goal's for the part's own", () => {
  const place = { gate: { label: "Security review", actor: "Security team" }, since: Date.parse(at) } as TodoPlace;
  expect(sameWait(place, { ...place, gate: { ...place.gate! } })).toBe(true);
  expect(sameWait(place, { ...place, since: 1 })).toBe(false);
  expect(sameWait(place, undefined)).toBe(false);
});

describe("the baton", () => {
  const working = (...ids: string[]): SessionLookup => (_, id) => ({ session_id: id, state: ids.includes(id) ? "working" : "idle" }) as Session;
  const lead = agent("lead", { source: "leader" });
  const has = (todo: Todo, lookup: SessionLookup, { others = [], asking = false, live = true }: { others?: Todo[]; asking?: boolean; live?: boolean } = {}) =>
    Object.fromEntries(agentNodes(todo, [todo, ...others], { asking, live, lookup }).map(({ agent: { session_id }, at, checks }) => [session_id, `${checks ? "checks" : "works"}:${at}`]));
  const sup = (patch: object) => ({ supervision: { supervisor: "box/lead", ...patch } }) as Partial<Todo>;

  it.each<[string, Partial<Todo>, string[], Record<string, string>]>([
    ["is the worker's while it builds", sup({ state: "" }), ["work"], { work: "works:works", lead: "checks:waits" }],
    ["goes to the supervisor with the work, whose worker is through", sup({ state: "pending_review" }), ["lead"], { work: "works:handed", lead: "checks:works" }],
    ["is the supervisor's though the worker still writes its last words", sup({ state: "pending_review" }), ["work", "lead"], { work: "works:handed", lead: "checks:works" }],
    ["comes back with what was sent back", sup({ state: "rework", round: 1 }), ["work"], { work: "works:works", lead: "checks:waits" }],
    ["is nobody's here once all is checked", sup({ state: "ready_for_main_closeout" }), [], { work: "works:handed", lead: "checks:handed" }],
  ])("%s", (_, patch, busy, want) => expect(has(task([agent("work"), lead], patch), working(...busy))).toEqual(want));

  it("is nobody's while the owner is asked, or while nobody is at work", () => {
    const todo = task([agent("work"), lead], sup({ state: "" }));
    expect(Object.values(has(todo, working("work"), { asking: true }))).toEqual(["works:waits", "checks:waits"]);
    expect(Object.values(has(todo, working("work"), { live: false }))).toEqual(["works:waits", "checks:waits"]);
  });

  it("is each of several workers' that is at work, and one supervisor stands last", () => {
    const team = task([lead, agent("a"), agent("b"), agent("c", { assignment: { title: "Notes", state: "done" } as TodoAgent["assignment"] })], sup({ state: "" }));
    expect(has(team, working("a"))).toEqual({ a: "works:works", b: "works:waits", c: "works:handed", lead: "checks:waits" });
    expect(Object.keys(has(team, working("a"))).at(-1)).toBe("lead");
  });

  // The owner's report of 2026-12-25: two helpers of a task still under way had been archived, the hub had no row of them, and the tree
  // took that for work of theirs.
  it("is never that of one that is not there any more: archived, deleted or no longer listed", () => {
    const there = (rows: Record<string, string>): SessionLookup =>
      Object.assign((_: string, id: string) => rows[id] ? { session_id: id, state: rows[id] } as Session : undefined, { gone: (_: string, id: string) => !rows[id] });
    const helper = agent("web", { source: "spawned", via: "box/work" });
    expect(has(task([agent("work"), helper]), there({ work: "working" }))).toEqual({ work: "works:works", web: "works:waits" });
    // the only Agent of a task that is listed as running, and the one that checks it
    expect(has(task([agent("work")]), there({}))).toEqual({ work: "works:waits" });
    expect(has(task([agent("work"), lead], sup({ state: "pending_review" })), there({}))).toEqual({ work: "works:handed", lead: "checks:waits" });
    // one the page has not read yet is not known to be gone
    expect(has(task([agent("work"), helper]), (_, id) => id === "work" ? { session_id: id, state: "working" } as Session : undefined)).toEqual({ work: "works:works", web: "works:works" });
  });

  it("over a task with parts, is the supervisor's while it checks one of them, and the leader's only while it is seen at work", () => {
    const part = { ...task([agent("work")], sup({ state: "pending_review" })), id: "part", part_of: "t" } as Todo;
    const goal = task([agent("main-worker"), lead]);
    expect(has(goal, working("lead"), { others: [part] })).toEqual({ "main-worker": "works:waits", lead: "checks:works" });
    expect(has(goal, working("main-worker"), { others: [{ ...part, supervision: { supervisor: "box/lead", state: "" } } as Todo] })).toEqual({ "main-worker": "works:works", lead: "checks:waits" });
  });

  it("is seen with one that goes on after its task was closed or given to another, and only while it has no new one", () => {
    const closed = task([agent("work"), lead], { done_at: at, ...sup({ state: "accepted" }) });
    const says = (todo: Todo, lookup: SessionLookup, others: Todo[] = []) => agentNodes(todo, [todo, ...others], { asking: false, live: false, lookup }).filter((node) => node.at === "works").map((node) => [node.agent.session_id, node.does]);
    expect(says(closed, working("work"))).toEqual([["work", t("cockpit.turn_goes_on")]]);
    expect(says(closed, working())).toEqual([]);
    const passedOn = task([agent("work", { released_at: at }), agent("next")]);
    expect(says(passedOn, working("work"))).toEqual([["work", t("cockpit.turn_goes_on")]]);
    // it has gone on to another task: by the list, or by its own row before the list has it
    expect(says(closed, working("work"), [{ ...task([agent("work")]), id: "new" } as Todo])).toEqual([]);
    expect(says(closed, (_, id) => ({ session_id: id, state: "working", todo: { id: "new", title: "New" } }) as Session)).toEqual([]);
    // of two closed ones it stands on the last
    const later = { ...closed, id: "later", done_at: "2026-11-10T09:00:00Z" } as Todo;
    expect([says(closed, working("work"), [later]), says(later, working("work"), [closed])]).toEqual([[], [["work", t("cockpit.turn_goes_on")]]]);
  });

  it("of finished work, names who did it and who checked it, and nobody has it", () => {
    const released = { released_at: at };
    expect(has(task([agent("work", released), agent("lead", { source: "leader", ...released })], { done_at: at, ...sup({ state: "accepted" }) }), working())).toEqual({ work: "works:handed", lead: "checks:handed" });
  });

  it("keeps the recorded reviewer across a changed seat and the assigned supervisor during a wait", () => {
    const parent = task([agent("next", { source: "leader" }), { ...lead, released_at: at }], { id: "parent" });
    const piece = (patch: object) => task([agent("work", { source: "worker", via: parent.id })], { part_of: parent.id, ...sup(patch) });
    const on = (todo: Todo) => has(todo, working(), { others: [parent], live: false });
    const accepted = { ...piece({ state: "accepted", supervisor: "box/next", reviews: [{ at, verdict: "accepted", reviewer: "box/lead" }] }), done_at: at };
    expect(on(accepted)).toEqual({ work: "works:handed", lead: "checks:handed" });
    expect(on({ ...piece({ state: "accepted", reviews: [{ at, verdict: "accepted", reviewer: "main" }] }), done_at: at }))
      .toEqual({ work: "works:handed", lead: "checks:handed" });
    expect(on(piece({ state: "parked", parked: { until: at } }))).toEqual({ work: "works:waits", lead: "checks:waits" });
    expect(on(piece({ supervisor: "main" }))).toEqual({ work: "works:waits" });
    expect(on(task([], sup({})))).toEqual({ lead: "checks:waits" });
  });
});

it("has a goal's supervisor Agent checking what a part of a topic handed in, and nobody else's work", () => {
  const lead = agent("lead", { source: "leader" });
  const supervised = (supervisor: string, state: string) => ({ supervision: { supervisor, state, round: 0, done_when: ["It ships"] } }) as Partial<Todo>;
  const goal = task([lead]);
  const topic = task([], { id: "polish", part_of: "t" });
  const slice = (supervisor: string) => task([agent("work")], { id: "vc1", part_of: "polish", ...supervised(supervisor, "pending_review") });
  const lookup: SessionLookup = (_, id) => ({ session_id: id, state: id === "lead" ? "working" : "idle" }) as Session;
  const at = (supervisor: string) => agentNodes(goal, [goal, topic, slice(supervisor)], { asking: false, live: false, lookup }).map(({ agent: { session_id }, at }) => `${session_id}:${at}`);
  expect(at("box/lead")).toEqual(["lead:works"]);
  expect(at("box/other")).toEqual(["lead:waits"]);
});
