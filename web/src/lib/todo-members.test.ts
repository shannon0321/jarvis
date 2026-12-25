import { describe, expect, it } from "vitest";
import { criterionOwners, memberAgents, ownerAgent, teamMembers } from "./todo-members";
import type { Todo, TodoAgent } from "./todos";

const at = "2026-11-28T08:00:00Z";
const agent = (sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "mac", session_id: sid, linked_at: at, ...patch });
const todo = (id: string, agents: TodoAgent[], patch: Partial<Todo> = {}): Todo => ({ id, title: id, created_at: at, updated_at: at, agents, ...patch });

describe("a task several Agents share", () => {
  const team = todo("team", [
    agent("lead", { source: "leader" }),
    agent("app", { assignment: { title: "App", criteria: ["App PR merged", "Reviewed"] } }),
    agent("web", { assignment: { title: "Web", criteria: ["Web PR merged", "Reviewed"] } }),
    agent("gone", { released_at: at, assignment: { title: "Old", criteria: ["Reviewed"] } }),
  ]);

  it("is its working members with parts, never its supervisor or an Agent that left", () => {
    expect(teamMembers(team).map((a) => a.session_id)).toEqual(["app", "web"]);
    expect(teamMembers(todo("solo", [agent("one", { assignment: { title: "All" } })]))).toEqual([]);
    expect(teamMembers(todo("pair", [agent("a"), agent("b")]))).toEqual([]); // two Agents without parts: as before
  });

  it("names the members that answer for a criterion, in the to-do's order", () => {
    expect(criterionOwners(team, "Reviewed")).toEqual(["App", "Web"]);
    expect(criterionOwners(team, " Web PR merged ")).toEqual(["Web"]);
    expect(criterionOwners(team, "Nobody's")).toEqual([]);
  });

});

describe("the order of a task's Agents", () => {
  const joined = (sid: string, minute: number, patch: Partial<TodoAgent> = {}) => agent(sid, { linked_at: `2026-11-28T08:${String(minute).padStart(2, "0")}:00Z`, ...patch });
  const left = (minute: number) => ({ released_at: `2026-11-28T09:${String(minute).padStart(2, "0")}:00Z` });
  const helper = joined("helper", 2, { source: "spawned" });
  const lead = joined("lead", 1, { source: "leader" });
  const either = (agents: TodoAgent[]) => [todo("t", agents), todo("t", [...agents].reverse())];

  it("starts with who does the work, whichever way the hub lists them", () => {
    for (const task of either([joined("second", 9), helper, joined("first", 5), lead])) {
      expect(memberAgents(task).map((a) => a.session_id)).toEqual(["first", "second", "helper"]);
      expect(ownerAgent(task)!.session_id).toBe("first");
    }
  });

  it("names who has the task now, not a helper who joined before them, nor who had it earlier", () => {
    for (const task of either([joined("now", 9), helper, joined("earlier", 1, left(5))])) expect(ownerAgent(task)!.session_id).toBe("now");
  });

  it("names of finished work who had it at the end", () => {
    const end = left(30);
    for (const task of either([joined("now", 9, end), { ...helper, ...end }, joined("earlier", 1, left(5)), { ...lead, ...end }])) expect(ownerAgent(task)!.session_id).toBe("now");
    expect(ownerAgent(todo("t", [lead]))).toBeUndefined();
  });
});
