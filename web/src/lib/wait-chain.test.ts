// What a task waits for from upstream (lib/wait-chain.ts), read from what the manager said, over the mission as it is. The
// data is made up.
import { describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { todoView } from "../test-support/todo-view";
import { missionOf, type MissionNeed } from "./mission";
import { makeSessionLookup, type Todo, type TodoAgent } from "./todos";
import type { Machine, Session } from "./types";
import { waitChainOf, type WaitTask } from "./wait-chain";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia ??= () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const at = "2026-12-01T10:00:00.000Z", later = "2026-12-01T11:00:00.000Z";
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: `Task ${id}`, origin: "main", created_at: at, updated_at: at, view: todoView("rest"), ...patch }) as Todo;
const session = (sid: string, state: string, patch: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: sid, title: `Title of ${sid}`, cwd: "/w", status: state, state, updated_at: at, ...patch }) as Session;
const link = (sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "mac", session_id: sid, linked_at: at, ...patch }) as TodoAgent;
const waitsFor = (sid: string, turn?: string): Partial<Session> => ({ wait: { kind: "agent" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: sid }, turn_at: turn } });
const macs = [{ id: "mac", name: "MacBook", online: true }] as Machine[];

function chainOf(todos: Todo[], sessions: Session[] = [], { needs = [], online = true, machines = macs, asking = [] }: { needs?: MissionNeed[]; online?: boolean; machines?: Machine[]; asking?: string[] } = {}) {
  const lookup = makeSessionLookup(sessions);
  const tasks = new Map(missionOf({ loaded: true, todos, needsYou: { actions: [], entries: { needsYou: [], agents: [] } }, lookup, interactions: [], now: Date.now() }).tasks);
  for (const id of asking) tasks.set(id, { ...tasks.get(id)!, asking: true });
  return waitChainOf(todos[0]!, tasks.get(todos[0]!.id)!, tasks, lookup, machines, needs, online);
}
const seen = (chain: ReturnType<typeof chainOf>) => chain.waitingOn.map(({ key, state }) => [key, state]);

describe("what a task waits for", () => {
  it("is nothing for one that is over, or that waits for nothing", () => {
    expect(chainOf([task("t")])).toEqual({ waitingOn: [] });
    const done = task("t", { done_at: at, view: todoView("completed", { waiting_on: [{ id: "a", title: "A" }] }) });
    expect(chainOf([done, task("a")])).toEqual({ waitingOn: [] });
  });

  it("is the tasks its view names and the one a park hands over to, once each, as each stands now, the worst first", () => {
    const todo = task("t", {
      view: todoView("parked", { waiting_on: ["over", "queued", "busy", "asks", "off"].map((id) => ({ id, title: `said ${id}`, ended: id === "off" })) }),
      supervision: { supervisor: "main", state: "parked", parked: { reason: "r", until: later, waiting_on: "todo_handoff", count: 1, handoff: { todo_id: "busy", title: "said busy", check: "c" } } },
    });
    const chain = chainOf([todo,
      task("busy", { agents: [link("work")], view: todoView("agent_running") }),
      task("asks", { view: todoView("agent_asks") }),
      task("queued"),
      task("over", { done_at: at, view: todoView("completed") }),
      task("off", { done_at: at, cancelled_at: at, done_by: "cancelled", view: todoView("canceled") }),
    ], [session("work", "working")], { asking: ["asks"] });
    expect(seen(chain)).toEqual([["task:off", "failed"], ["task:asks", "needs"], ["task:busy", "live"], ["task:queued", "waits"], ["task:over", "done"]]);
    const [off, , busy] = chain.waitingOn as WaitTask[];
    expect([off!.broken, off!.ending, off!.worker, busy!.broken, busy!.title, busy!.worker?.title]).toEqual([true, t("lib-todos.review_cancelled"), undefined, false, "Task busy", "Title of work"]);
  });

  it("says a prerequisite of another goal with that goal's name, and one it was told of by id by what the list calls it", () => {
    const todo = task("t", { part_of: "here", prerequisite_blockers: ["far", "near", "nowhere"], view: undefined });
    const chain = chainOf([todo, task("here"), task("there"), task("far", { part_of: "there" }), task("near", { part_of: "here" })]);
    const by = Object.fromEntries((chain.waitingOn as WaitTask[]).map((w) => [w.todoId, [w.title, w.parent, w.state]]));
    expect(by).toEqual({ far: ["Task far", "Task there", "waits"], near: ["Task near", undefined, "waits"], nowhere: [t("assistant-tasks.task_fallback"), undefined, "unknown"] });
    // one this page has no row of stands with those that wait, after nothing at work
    expect(chain.waitingOn.at(-1)!.key).toBe("task:nowhere");
  });

  it("is the Agents its own runs are blocked on, by what each does now: two that wait for one are one", () => {
    const chain = chainOf([task("t", { agents: [link("a"), link("b"), link("c"), link("gone", { released_at: at }), link("put-aside", { dismissed_at: at })] })], [
      session("a", "idle", waitsFor("x")), session("b", "idle", waitsFor("x")), session("c", "idle", waitsFor("y")),
      session("gone", "idle", waitsFor("z")), session("put-aside", "idle", waitsFor("z")),
      session("x", "working"), session("y", "idle"),
    ]);
    expect(seen(chain)).toEqual([["agent:mac/x", "live"], ["agent:mac/y", "agent"]]);
    expect(chain.waitingOn.map((w) => [w.title, w.kind === "agent" && w.agent])).toEqual([["Title of x", { mid: "mac", sid: "x" }], ["Title of y", { mid: "mac", sid: "y" }]]);
  });

  it("says of an Agent that it asks the owner, or is out of reach, and names the other task it is on", () => {
    const todos = [task("t", { agents: [link("a"), link("b"), link("c")] }), task("other", { title: "The audit" })];
    const sessions = [session("a", "idle", waitsFor("asks")), session("b", "idle", waitsFor("offline")), session("c", "idle", waitsFor("busy")),
      session("asks", "idle"), session("offline", "idle", { machine_id: "laptop" }), session("busy", "working", { todo: { id: "other" } as Session["todo"] })];
    sessions[1] = session("b", "idle", { wait: { kind: "agent" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "laptop", session_id: "offline" } } });
    const chain = chainOf(todos, sessions, { needs: [{ session: { mid: "mac", sid: "asks" } } as MissionNeed], machines: [...macs, { id: "laptop", name: "Laptop", online: false } as Machine] });
    expect(seen(chain)).toEqual([["agent:mac/asks", "needs"], ["agent:mac/busy", "live"], ["agent:laptop/offline", "away"]]);
    expect(chain.waitingOn.map((w) => w.kind === "agent" && w.on?.title)).toEqual([undefined, "The audit", undefined]);
    // without the hub nobody is known to be at anything
    expect(seen(chainOf(todos, sessions, { online: false })).map(([, state]) => state)).toEqual(["away", "away", "away"]);
  });

  it("reads a supervisor's wait only where the task has no worker, as its status and counts do", () => {
    const sessions = [session("boss", "idle", waitsFor("work")), session("work", "working")];
    expect(chainOf([task("t", { agents: [link("work"), link("boss", { source: "leader" })] })], sessions)).toEqual({ waitingOn: [] });
    expect(seen(chainOf([task("t", { agents: [link("boss", { source: "leader" })] })], sessions))).toEqual([["agent:mac/work", "live"]]);
  });

  it("names whom the manager says it waits for, with no address, where no run says which session that is", () => {
    const view = todoView("someone_else", { wait: { kind: "agent", who: "Release bot" } });
    const [only, ...rest] = chainOf([task("t", { view })]).waitingOn;
    expect([only, rest]).toEqual([{ kind: "agent", key: "agent:Release bot", title: "Release bot", state: "unknown" }, []]);
    // a run that says which one is believed instead
    expect(seen(chainOf([task("t", { view, agents: [link("a")] })], [session("a", "idle", waitsFor("x")), session("x", "idle")]))).toEqual([["agent:mac/x", "agent"]]);
  });

  it("does not say twice an Agent that does one of the tasks it waits for", () => {
    const todo = task("t", { agents: [link("a")], view: todoView("parked", { waiting_on: [{ id: "busy", title: "B" }] }) });
    const chain = chainOf([todo, task("busy", { agents: [link("work")], view: todoView("agent_running") })], [session("a", "idle", waitsFor("work")), session("work", "working")]);
    expect(seen(chain)).toEqual([["task:busy", "live"]]);
  });

  it("has waited since the manager says, else since its row came to Waiting, else since the turn that waits ended", () => {
    const waiting_on = [{ id: "a", title: "A" }];
    expect(chainOf([task("t", { view: todoView("parked", { waiting_on, since: at, wait: { kind: "task", since: later } }) }), task("a")]).since).toBe(later);
    expect(chainOf([task("t", { view: todoView("parked", { waiting_on, since: at }) }), task("a")]).since).toBe(at);
    const working = task("t", { view: todoView("agent_running"), agents: [link("w"), link("h")] });
    expect(chainOf([working], [session("w", "working"), session("h", "idle", waitsFor("x", later)), session("x", "idle")]).since).toBe(later);
    expect(chainOf([task("t", { view: todoView("agent_running"), agents: [link("h")] })], [session("h", "idle", waitsFor("x")), session("x", "idle")]).since).toBeUndefined();
  });

  it("words an Agent nobody has a title of by what was said of it, else as untitled", () => {
    const todo = task("t", { agents: [link("a"), link("b")] });
    const chain = chainOf([todo], [
      session("a", "idle", { wait: { kind: "agent" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: "gone", label: "Deploy helper" } } }),
      session("b", "idle", { wait: { kind: "agent" }, work: { phase: "blocked", on: "agent", agent: { machine_id: "mac", session_id: "nameless" } } }),
    ]);
    expect(chain.waitingOn.map((w) => w.title)).toEqual(["Deploy helper", t("lib-format.untitled_session")]);
    expect(chain.waitingOn.map((w) => w.state)).toEqual(["unknown", "unknown"]);
  });
});
