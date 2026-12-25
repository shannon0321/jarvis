import { describe, expect, it } from "vitest";
import { agentTasks, conversationTasks, taskOfAgent } from "./agent-tasks";
import type { Todo } from "./todos";

function task(id: string, fields: Partial<Todo>): Todo {
  return { id, title: id, created_at: "", updated_at: "", ...fields };
}

describe("conversation tasks", () => {
  it("includes tasks dispatched by the main chat and tasks supervised by it, once each", () => {
    const supervised: NonNullable<Todo["supervision"]> = { supervisor: "main", done_when: [], round: 0, reviews: [] };
    const todos = [
      task("dispatched", { origin: "main", supervision: { ...supervised, supervisor: "background" } }),
      task("supervised", { origin: "other", supervision: supervised }),
      task("both", { origin: "main", supervision: supervised }),
      task("unrelated", { origin: "other" }),
      task("other-manager", { origin: "main", manager: "another" }),
    ];
    expect(conversationTasks(todos, "main", "home", "home").map((todo) => todo.id))
      .toEqual(["dispatched", "supervised", "both"]);
  });

  it("includes todos linked to an agent conversation via todo.agents, responsible, or session todo links", () => {
    const todos = [
      task("linked-agent", {
        agents: [{ machine_id: "mac", session_id: "agent-1", linked_at: "2026-11-27T00:00:00Z" }],
      }),
      task("dismissed-agent", {
        agents: [{ machine_id: "mac", session_id: "agent-1", linked_at: "2026-11-27T00:00:00Z", dismissed_at: "2026-11-27T01:00:00Z" }],
      }),
      task("other-machine", {
        agents: [{ machine_id: "pc", session_id: "agent-1", linked_at: "2026-11-27T00:00:00Z" }],
      }),
      task("responsible-agent", {
        responsible: { kind: "session", name: "Agent 1", machine_id: "mac", session_id: "agent-1" },
      }),
      task("session-link-only", { manager: "other-mgr" }),
      task("unrelated", { origin: "main" }),
    ];
    expect(
      conversationTasks(todos, "agent-1", "home", "home", {
        mid: "mac",
        linkedTodoIds: new Set(["session-link-only"]),
      }).map((todo) => todo.id),
    ).toEqual(["linked-agent", "responsible-agent", "session-link-only"]);
  });
});

describe("the tasks of the Agent on the page", () => {
  const on = { agents: [{ machine_id: "mac", session_id: "a1", linked_at: "2026-11-27T00:00:00Z" }] };
  const read = (todos: Todo[], session?: Parameters<typeof agentTasks>[2]["session"], asking: string[] = [], running: string[] = []) => {
    const { open, closed } = agentTasks(todos, { mid: "mac", sid: "a1" }, { manager: "home", fallbackManager: "home", session, asking: (id) => asking.includes(id), running: (id) => running.includes(id) });
    return [open.map((todo) => todo.id), closed.map((todo) => todo.id)];
  };

  it("puts what needs you first, then what runs, then the newest, and the last closed at the head of the rest", () => {
    const todos = [
      task("old", { ...on, created_at: "2026-11-01T00:00:00Z" }),
      task("new", { ...on, created_at: "2026-11-05T00:00:00Z" }),
      task("runs", { ...on, created_at: "2026-11-02T00:00:00Z" }),
      task("asks", { ...on, created_at: "2026-11-01T00:00:00Z" }),
      task("closed-first", { ...on, done_at: "2026-11-03T00:00:00Z" }),
      task("closed-last", { ...on, done_at: "2026-11-04T00:00:00Z" }),
    ];
    expect(read(todos, undefined, ["asks"], ["runs"])).toEqual([["asks", "runs", "new", "old"], ["closed-last", "closed-first"]]);
  });

  it("counts a task it handed on among the past ones, with who has it now", () => {
    const [first] = on.agents, at = "2026-11-28T00:00:00Z";
    const next = { machine_id: "pc", session_id: "a2", linked_at: at };
    const agent = { mid: "mac", sid: "a1" }, options = { manager: "home", fallbackManager: "home", asking: () => false, running: () => true };
    const passed = task("passed", { agents: [{ ...first, released_at: at }, next] });
    const { open, closed, handed } = agentTasks([task("own", on), passed, task("done", { ...on, done_at: at })], agent, options);
    expect([open, closed].map((list) => list.map((todo) => todo.id))).toEqual([["own"], ["passed", "done"]]);
    expect(handed.get("passed")).toEqual(next);
    // let go with nobody after it, or given back to it: still its own
    expect(read([task("alone", { agents: [{ ...first, released_at: at }] })])).toEqual([["alone"], []]);
    expect(read([task("back", { agents: [{ ...first, released_at: at }, next, { ...first, linked_at: at }] })])).toEqual([["back"], []]);
    expect(read([passed], { todo: { id: "passed", title: "passed" } })).toEqual([["passed"], []]);
  });

  it("has none for an Agent nobody gave a task", () => {
    expect(read([task("other", {})])).toEqual([[], []]);
  });

  it("keeps a task only the Agent's own row names, open or finished", () => {
    expect(read([], { todo: { id: "t1", title: "Now" }, completed_todo: { id: "t0", title: "Before" } })).toEqual([["t1"], ["t0"]]);
  });
});

describe("the task an Agent's work belongs to", () => {
  const link = (patch: object = {}) => ({ machine_id: "mac", session_id: "a1", linked_at: "2026-11-27T00:00:00Z", ...patch });
  const has = (...todos: Todo[]) => taskOfAgent(todos, { machine_id: "mac", session_id: "a1" })?.id;
  const early = "2026-11-28T00:00:00Z", late = "2026-11-29T00:00:00Z";

  it.each<[string, Todo[], string | undefined]>([
    ["is the open one it is on", [task("closed", { agents: [link()], done_at: late }), task("open", { agents: [link()] })], "open"],
    ["is the one that closed last once none is open, let go from it or not", [task("before", { agents: [link()], done_at: early }), task("last", { agents: [link({ released_at: late })], done_at: late })], "last"],
    ["is what it handed on, while that is open", [task("closed", { agents: [link()], done_at: late }), task("handed", { agents: [link({ released_at: early }), { ...link(), session_id: "a2" }] })], "handed"],
    ["is none it was taken off", [task("taken-off", { agents: [link({ dismissed_at: early })] })], undefined],
    ["is none it only dispatched, supervises or shares a name with on another computer", [task("sent", { origin: "a1", supervision: { supervisor: "a1" } as Todo["supervision"], agents: [{ ...link(), machine_id: "pc" }] })], undefined],
  ])("%s", (_, todos, want) => expect(has(...todos)).toBe(want));

  it("is the one its page shows first, so a list and the page beside it name one goal", () => {
    const todos = [task("a", { agents: [link()], done_at: early }), task("b", { agents: [link({ released_at: late })], done_at: late }), task("c", { agents: [link({ released_at: early }), { ...link(), session_id: "a2" }] })];
    for (let n = 1; n <= todos.length; n++) {
      const { open, closed } = agentTasks(todos.slice(0, n), { mid: "mac", sid: "a1" }, { manager: "home", fallbackManager: "home", asking: () => false, running: () => false });
      expect(has(...todos.slice(0, n))).toBe([...open, ...closed][0].id);
    }
  });
});
