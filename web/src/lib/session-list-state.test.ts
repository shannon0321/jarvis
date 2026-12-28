// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { endedUnexpectedly, isAgentListRow, markSessionAlertViewed, resetSessionAlertViews, sessionAlertState, sessionAlertViewedStamp } from "./session-list-state";
import type { Todo } from "./todos";
import type { Session } from "./types";

const at = "2026-12-10T10:00:00Z", later = "2026-12-10T10:05:00Z";
const todo = { id: "release", title: "Release", stage: "" };
const agent = (id: string, over: Partial<Session> = {}): Session => ({ machine_id: "m", session_id: id, title: id, cwd: "/code", status: "offline", state: "offline", updated_at: at, ...over });
/** One that is not running any more while its task is open. */
const off = (over: Partial<Session> = {}) => agent("x", { todo, ...over });

beforeEach(() => { localStorage.clear(); resetSessionAlertViews(); });
afterEach(() => resetSessionAlertViews());

// the red mark of a row: only what broke, only while it matters, and only until it was looked at
describe("sessionAlertState", () => {
  it.each(["user", "idle", "task_completed", "exit", "usage_limit"])("is none for a stop that was meant: %s", (cause) => {
    expect([sessionAlertState(off({ capabilities: { stop_cause: cause } })), endedUnexpectedly(off({ capabilities: { stop_cause: cause } }))]).toEqual(["none", false]);
  });

  it.each(["resume_failed", "compact_failed", "transient_error"])("alerts for one that broke: %s", (cause) => {
    expect([sessionAlertState(off({ capabilities: { stop_cause: cause } })), endedUnexpectedly(off({ capabilities: { stop_cause: cause } }))]).toEqual(["alert", true]);
  });

  it.each<[string, Session, string]>([
    ["nothing says why it is gone, and its task is open", off(), "alert"],
    ["its process went down", off({ turn_error: "process exited with status 1" }), "alert"],
    ["it broke off in a turn", agent("x", { status: "interrupted", state: "idle", todo }), "alert"],
    ["it has no task", agent("x"), "none"],
    ["it works", agent("x", { status: "working", state: "working", todo }), "none"],
    ["it is archived", off({ capabilities: { stop_cause: "transient_error" }, archived: true }), "none"],
    ["a usage limit stopped it", off({ turn_error: "usage limit reached", turn_error_kind: "usage_limit" }), "none"],
    ["Persona stopped it", off({ turn_error: "stopped by Persona", turn_error_kind: "stopped" }), "none"],
    ["the owner stopped it", off({ turn_error: "boom", capabilities: { stop_cause: "user" } }), "none"],
    ["its computer started again", off({ capabilities: { stop_cause: "restart" } }), "interrupted"],
    ["it broke off with no task", agent("x", { status: "interrupted", state: "idle" }), "interrupted"],
    ["its task is done", agent("x", { turn_error: "boom", completed_todo: todo }), "interrupted"],
    ["the owner looked since", off({ turn_error: "boom", seen_at: at }), "interrupted"],
  ])("where %s", (_, row, state) => {
    expect(sessionAlertState(row)).toBe(state);
  });

  it("gives way to a closed task, to somebody who took over, and to a look at it", () => {
    const broken = off({ turn_error: "boom" }), closed: Todo = { id: "release", title: "Release", created_at: at, updated_at: at, done_at: at };
    expect(sessionAlertState(broken, { todos: [closed] })).toBe("interrupted");
    expect(sessionAlertState(broken, { sessions: [agent("y", { status: "working", state: "working", updated_at: later, todo })] })).toBe("interrupted");
    expect(sessionAlertState(broken, { seenHeld: true })).toBe("interrupted");
    expect(sessionAlertState(broken, { active: true })).toBe("interrupted");
  });

  it("keeps in this browser what was looked at, and alerts again when it breaks after that", () => {
    const broken = off({ turn_error: "boom" });
    markSessionAlertViewed(broken);
    expect([sessionAlertViewedStamp("m", "x"), sessionAlertState(broken)]).toEqual([Date.parse(at), "interrupted"]);
    expect(sessionAlertState({ ...broken, updated_at: later })).toBe("alert");
  });
});

describe("an Agents list", () => {
  it("has Agents, an assistant conversation only while its owner is needed, and a shared chat's never", () => {
    const chat = agent("chat", { assistant: true, owner_needs_you: true, origin: "room" });
    expect([agent("a"), agent("b", { assistant: true }), agent("c", { assistant: true, owner_needs_you: true }), chat].map(isAgentListRow)).toEqual([true, false, true, false]);
  });
});
