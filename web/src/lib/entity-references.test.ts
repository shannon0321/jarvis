import { describe, expect, it } from "vitest";
import {
  findEntityRefs,
  parseCodeEntityRef,
  resolveLocalEntityRef,
  type LocalEntitySnapshot,
} from "./entity-references";
import { resetManagerChoice, setRosterDefault } from "./manager-choice";
import { matchMachineRef, matchSessionPrefix } from "./session-link";
import type { TaskPlan } from "./feed";
import type { Todo } from "./todos";
import type { ExternalDecision, Machine, Session } from "./types";

function makeSession(overrides: Partial<Session> & { machine_id: string; session_id: string }): Session {
  return {
    title: "Worker session",
    cwd: "/repo",
    assistant: false,
    started_by_persona: true,
    pending_interactions: 0,
    seen_at: "",
    state: "idle",
    state_since: "",
    status: "idle",
    updated_at: "2026-12-17T08:00:00Z",
    ...overrides,
  };
}

function makeTodo(overrides: Partial<Todo> & { id: string; title: string }): Todo {
  return {
    created_at: "2026-12-17T07:00:00Z",
    updated_at: "2026-12-17T08:00:00Z",
    done_at: null,
    ...overrides,
  };
}

const MACHINES: Machine[] = [
  { id: "box-a", name: "Alpha", hostname: "alpha.example", online: true },
  { id: "box-b", name: "Beta", hostname: "beta.example", online: true },
];

describe("findEntityRefs & parseCodeEntityRef", () => {
  it("recognizes typed todo, decision, plan, prefixed agent, and machine/session references", () => {
    const text =
      "Check todo_1312a951a1ad634d, prefix todo_1312a951, decision odc_a1b2c3d4e5f6, plan plan_010203040506, " +
      "agent agy-550e8400-e29b-41d4-a716-446655440000, codex-deadbeef, claude-cafe0001-1234, and box-a/deadbeef.";
    const refs = findEntityRefs(text);
    expect(refs.map((r) => [r.kind, r.raw, r.machine ?? "", r.id])).toEqual([
      ["todo", "todo_1312a951a1ad634d", "", "todo_1312a951a1ad634d"],
      ["todo", "todo_1312a951", "", "todo_1312a951"],
      ["decision", "odc_a1b2c3d4e5f6", "", "odc_a1b2c3d4e5f6"],
      ["plan", "plan_010203040506", "", "plan_010203040506"],
      ["agent", "agy-550e8400-e29b-41d4-a716-446655440000", "", "agy-550e8400-e29b-41d4-a716-446655440000"],
      ["agent", "codex-deadbeef", "", "codex-deadbeef"],
      ["agent", "claude-cafe0001-1234", "", "claude-cafe0001-1234"],
      ["agent", "box-a/deadbeef", "box-a", "deadbeef"],
    ]);
  });

  it("rejects too-short/too-long todo prefixes, non-hex model/tool names, URLs, file paths, and inline commands", () => {
    expect(findEntityRefs("todo_1234567 todo_1234567890abcdef1 odc_123456 plan_1234567")).toEqual([]);
    expect(findEntityRefs("claude-sonnet-4-5 claude-code codex-cli agy-release-health")).toEqual([]);
    expect(findEntityRefs("https://example.com/todos/todo_1312a951a1ad634d persona://session/box-a/agy-deadbeef")).toEqual([]);
    expect(findEntityRefs("src/todo_1312a951a1ad634d.ts /tmp/deadbeef ./src/deadbeef origin/deadbeef commit/deadbeef")).toEqual([]);
    expect(parseCodeEntityRef("rg todo_1312a951a1ad634d")).toBeNull();
    expect(parseCodeEntityRef("git show deadbeef")).toBeNull();
    expect(parseCodeEntityRef("src/deadbeef")).toBeNull();
    expect(parseCodeEntityRef("todo_1312a951")).toMatchObject({ kind: "todo", id: "todo_1312a951" });
    expect(parseCodeEntityRef("wrong-box/agy-550e8400")).toMatchObject({ kind: "agent", machine: "wrong-box", id: "agy-550e8400" });
  });

  it("allows bare 8-char hex only in explicit agent context and strictly excludes git SHA, commit, MR, and versions", () => {
    expect(findEntityRefs("Worker agent deadbeef finished")).toEqual([
      expect.objectContaining({ kind: "agent", raw: "deadbeef", id: "deadbeef", bareHex: true }),
    ]);
    expect(parseCodeEntityRef("deadbeef", { beforeText: "会话 " })).toMatchObject({
      kind: "agent",
      raw: "deadbeef",
      bareHex: true,
    });
    expect(parseCodeEntityRef("deadbeef", { beforeText: "Agent ", afterText: " 已提交 commit aeeb2fc1" })).toMatchObject({
      kind: "agent",
      raw: "deadbeef",
      bareHex: true,
    });
    // Strictly rejected: git SHA, commit, MR, PR, version, date, range, and negative context even with agent words.
    expect(findEntityRefs("Based on commit aeeb2fc1 on main")).toEqual([]);
    expect(findEntityRefs("Agent committed commit deadbeef")).toEqual([]);
    expect(findEntityRefs("Git SHA deadbeef in MR !42")).toEqual([]);
    expect(findEntityRefs("Release v2.1.0 build cafe0001")).toEqual([]);
    expect(findEntityRefs("Compare a1b2c3d4..e5f60708")).toEqual([]);
    expect(findEntityRefs("Agent 20261217 date")).toEqual([]);
    expect(parseCodeEntityRef("aeeb2fc1", { beforeText: "Commit " })).toBeNull();
    expect(parseCodeEntityRef("deadbeef", { beforeText: "Agent 刚提交了 commit " })).toBeNull();
    expect(parseCodeEntityRef("deadbeef", { contextText: "No context here" })).toBeNull();
  });

  it("skips trailing partial IDs while streaming but keeps completed earlier IDs", () => {
    const refs = findEntityRefs("Done todo_1312a951a1ad634d and checking todo_abcdef12", { streamingOpenTail: true });
    expect(refs.map((r) => r.raw)).toEqual(["todo_1312a951a1ad634d"]);
    expect(parseCodeEntityRef("todo_abcdef12", { streamingOpenTail: true })).toBeNull();
  });
});

describe("resolveLocalEntityRef & session-link helpers", () => {
  const closedTodo = makeTodo({
    id: "todo_1312a951a1ad634d",
    title: "Closed survey",
    done_at: "2026-12-17T06:00:00Z",
    plan_id: "plan_010203040506",
  });
  const sharedTodo1 = makeTodo({ id: "todo_abcdef0111111111", title: "Task A", updated_at: "2026-12-17T07:00:00Z" });
  const sharedTodo2 = makeTodo({ id: "todo_abcdef0122222222", title: "Task B", updated_at: "2026-12-17T09:00:00Z" });
  const alphaAgent = makeSession({ machine_id: "box-a", session_id: "shared99-aaaa-1111-2222-333333333333", title: "Alpha worker", state: "working", status: "working" });
  const betaAgent = makeSession({ machine_id: "box-b", session_id: "shared99-bbbb-1111-2222-333333333333", title: "Beta worker", state: "idle", status: "idle", updated_at: "2026-12-17T09:00:00Z" });
  const archivedAgent = makeSession({ machine_id: "box-b", session_id: "agy-arch1234-1111-2222-333333333333", title: "Archived worker", archived: true, state: "offline", status: "offline" });
  const decision: ExternalDecision = {
    id: "odc_a1b2c3d4e5f6",
    source: "ci.radar",
    dedupe_key: "k1",
    state_hash: "h1",
    state: "pending",
    resume_policy: "auto",
    todo_id: closedTodo.id,
    card: { title: "Approve deploy", actions: [{ id: "ok", label: "Approve", on_pick: "relay_main" }] },
    created_at: "2026-12-17T08:00:00Z",
    updated_at: "2026-12-17T08:00:00Z",
  };
  const plan: TaskPlan = {
    id: "plan_010203040506",
    conversation: "conv-main",
    state: "started",
    tasks: [{ title: "Closed survey", prompt: "go", machine: "box-a", cwd: "/repo", todo_id: closedTodo.id }],
  };

  const baseSnapshot: LocalEntitySnapshot = {
    todos: [closedTodo, sharedTodo1, sharedTodo2],
    sessions: [alphaAgent, betaAgent],
    archivedSessions: [archivedAgent],
    machines: MACHINES,
    decisions: [decision],
    plans: { [plan.id]: plan },
    todosLoaded: true,
    sessionsLoaded: true,
    sessionsPaged: false,
    manager: "assistant",
  };

  it.each([
    { state: "idle", online: true, status: "idle" },
    { state: "unread", online: true, status: "unread" },
    { state: "unread", online: false, status: "offline" },
    { state: undefined, online: true, status: "offline" },
  ] as const)("resolves a stopped Agent with state $state and machine online=$online as $status", ({ state, online, status }) => {
    const agent = { ...alphaAgent, state, status: "offline" as const };
    const snapshot = { ...baseSnapshot, sessions: [agent], machines: [{ ...MACHINES[0], online }] };
    const ref = { kind: "agent", raw: agent.session_id, id: agent.session_id } as const;
    expect(resolveLocalEntityRef(ref, snapshot).candidate).toMatchObject({ status, offline: status === "offline" });
  });

  it("reads a replaced list afresh: what a push added or renamed is found", () => {
    const todo = { kind: "todo" as const, raw: sharedTodo1.id, id: sharedTodo1.id };
    const agent = { kind: "agent" as const, raw: "shared99-cccc", id: "shared99-cccc" };
    expect(resolveLocalEntityRef(todo, baseSnapshot).candidate?.title).toBe("Task A");
    expect(resolveLocalEntityRef(agent, baseSnapshot).status).toBe("unresolved");
    const added = makeSession({ machine_id: "box-a", session_id: "shared99-cccc-1111-2222-333333333333", title: "Later worker" });
    const later = { ...baseSnapshot, todos: [{ ...sharedTodo1, title: "Renamed" }], sessions: [...baseSnapshot.sessions, added] };
    expect(resolveLocalEntityRef(todo, later).candidate?.title).toBe("Renamed");
    expect(resolveLocalEntityRef(agent, later).candidate?.title).toBe("Later worker");
  });

  it("finds a row by its alias too, by the front or the whole of it, in any case", () => {
    const moved = makeSession({ machine_id: "box-a", session_id: "11111111-2222-3333-4444-555555555555", aliases: ["AGY-FEEDF00D-aaaa"], title: "Moved worker" });
    const snapshot = { ...baseSnapshot, sessions: [...baseSnapshot.sessions, moved] };
    for (const id of ["agy-feedf00d", "agy-feedf00d-aaaa", "AGY-FEEDF00D"]) {
      expect(resolveLocalEntityRef({ kind: "agent", raw: id, id }, snapshot).candidate?.title).toBe("Moved worker");
    }
  });

  it("asks again which rows are the manager's once the roster names another default", () => {
    const unnamed = makeTodo({ id: "todo_fedcba9876543210", title: "No manager named", manager: undefined });
    const ref = { kind: "todo" as const, raw: unnamed.id, id: unnamed.id };
    const snapshot = { ...baseSnapshot, todos: [unnamed], manager: "second" };
    expect(resolveLocalEntityRef(ref, snapshot).status).toBe("unresolved");
    setRosterDefault("second");
    try {
      expect(resolveLocalEntityRef(ref, snapshot).status).toBe("unique");
    } finally {
      resetManagerChoice();
    }
  });

  it("resolves closed todos by full ID and unique prefix, and flags same-prefix collisions as ambiguous", () => {
    const closedHit = resolveLocalEntityRef({ kind: "todo", raw: "todo_1312a951", id: "todo_1312a951" }, baseSnapshot);
    expect(closedHit.status).toBe("unique");
    expect(closedHit.candidate?.id).toBe(closedTodo.id);
    expect(closedHit.candidate?.done).toBe(true);
    expect(closedHit.needsRemote).toBe(false);

    const amb = resolveLocalEntityRef({ kind: "todo", raw: "todo_abcdef01", id: "todo_abcdef01" }, baseSnapshot);
    expect(amb.status).toBe("ambiguous");
    expect(amb.candidates?.map((c) => c.id)).toEqual([sharedTodo2.id, sharedTodo1.id]);
  });

  it("takes a start that failed for a task still to be done", () => {
    const failed = makeTodo({ id: "todo_abcdef0133333333", title: "Task C", start_failed_at: "2026-12-17T10:00:00Z", updated_at: "2026-12-17T10:00:00Z", start_error: "The port is taken",
      view: { phase: "needs_you", section: "needs_you", reason: "failed_start", rank: 0 } as Todo["view"] });
    const found = resolveLocalEntityRef({ kind: "todo", raw: "todo_abcdef01", id: "todo_abcdef01" }, { ...baseSnapshot, todos: [...baseSnapshot.todos, failed] });
    expect(found.candidates?.map((c) => [c.title, c.status, c.done])).toEqual([["Task C", "failed", false], ["Task B", "open", false], ["Task A", "open", false]]);
  });

  it("disambiguates cross-machine agent collisions by machine name and refuses cross-machine fallback on wrong machine", () => {
    expect(matchMachineRef(MACHINES, "alpha")?.id).toBe("box-a");
    expect(matchSessionPrefix([alphaAgent, betaAgent], "shared99").kind).toBe("ambiguous");

    const cross = resolveLocalEntityRef({ kind: "agent", raw: "shared99", id: "shared99", bareHex: true }, baseSnapshot);
    expect(cross.status).toBe("ambiguous");
    expect(cross.candidates).toHaveLength(2);

    const scoped = resolveLocalEntityRef({ kind: "agent", raw: "alpha/shared99", id: "shared99", machine: "alpha" }, baseSnapshot);
    expect(scoped.status).toBe("unique");
    expect(scoped.candidate?.machine_id).toBe("box-a");
    expect(scoped.needsRemote).toBe(false);

    const wrong = resolveLocalEntityRef({ kind: "agent", raw: "wrong-box/shared99", id: "shared99", machine: "wrong-box" }, baseSnapshot);
    expect(wrong.status).toBe("wrong_machine");
    expect(wrong.candidate).toBeUndefined();
  });

  it("marks archived or paged agent prefix matches as needing P1 verification and resolves decisions & plans", () => {
    const arch = resolveLocalEntityRef({ kind: "agent", raw: "agy-arch1234", id: "agy-arch1234" }, baseSnapshot);
    expect(arch.status).toBe("unique");
    expect(arch.candidate?.archived).toBe(true);
    expect(arch.needsRemote).toBe(true);

    const paged = resolveLocalEntityRef(
      { kind: "agent", raw: "alpha/shared99", id: "shared99", machine: "alpha" },
      { ...baseSnapshot, sessionsPaged: true },
    );
    expect(paged.status).toBe("unique");
    expect(paged.needsRemote).toBe(true);

    const dec = resolveLocalEntityRef({ kind: "decision", raw: decision.id, id: decision.id }, baseSnapshot);
    expect(dec.status).toBe("unique");
    expect(dec.candidate?.title).toBe("Approve deploy");

    const pl = resolveLocalEntityRef({ kind: "plan", raw: plan.id, id: plan.id }, baseSnapshot);
    expect(pl.status).toBe("unique");
    expect(pl.candidate?.todo_ids).toEqual([closedTodo.id]);
  });
});
