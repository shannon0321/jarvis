// Where a to-do goes (lib/todo-place.ts): the manager's view decides the zone, a wait outside long past its check is
// nudged into Needs you, rows keep a stable order, and a goal carries its steps and takes the most urgent of their
// zones. Invented data.
import { describe, expect, it } from "vitest";
import { comparePlaced, NUDGE_GRACE_MS, placeOf, type TodoPlace } from "./todo-place";
import type { TodoSummary } from "./todo-view-wire";
import type { Todo } from "./todos";

const NOW = Date.parse("2026-11-20T12:00:00Z");
const iso = (agoMs: number) => new Date(NOW - agoMs).toISOString();
const HOUR = 3_600_000;
const todo = (id: string, patch: Partial<Todo> = {}): Todo => ({ id, title: id, created_at: iso(10 * HOUR), updated_at: iso(HOUR), ...patch }) as Todo;
const view = (patch: Partial<TodoSummary>): TodoSummary => ({ phase: "working", section: "working", reason: "agent_running", rank: 0, ...patch });
const at = (td: Todo) => placeOf(td, NOW);

describe("placeOf", () => {
  it("files the manager's sections into the three zones and Done, by whose move it is", () => {
    expect(at(todo("ask", { view: view({ phase: "needs_you", section: "needs_you", reason: "agent_asks" }) }))).toMatchObject({ zone: "needs_you", tier: "now" });
    expect(at(todo("later", { view: view({ phase: "needs_you", section: "can_wait", reason: "awaits_reply" }) }))).toMatchObject({ zone: "needs_you", tier: "later" });
    expect(at(todo("run", { view: view({}) }))).toMatchObject({ zone: "active" });
    expect(at(todo("limit", { view: view({ phase: "waiting", section: "waiting", reason: "usage_limit", next_actor: "system" }) }))).toMatchObject({ zone: "parked", tier: "waits" });
    const gate = { label: "Approval", summary: "The database team approves", until: iso(-HOUR) };
    const parked = at(todo("park", { view: view({ phase: "waiting", section: "waiting", reason: "parked", next_actor: "external", since: iso(2 * HOUR), gate }) }));
    expect(parked).toMatchObject({ zone: "parked", tier: "waits", nudge: false, gate, since: NOW - 2 * HOUR });
    expect(at(todo("idle", { view: view({ phase: "todo", section: "todo", reason: "rest", inactive: iso(50 * HOUR) }) }))).toMatchObject({ zone: "parked", tier: "aside" });
    expect(at(todo("own", { view: view({ phase: "todo", section: "todo", reason: "rest", next_actor: "owner" }) }))).toMatchObject({ zone: "needs_you", tier: "later" });
    expect(at(todo("fresh", { done_at: iso(HOUR), view: view({ phase: "done", section: "just_finished", reason: "closed_unseen" }) }))).toMatchObject({ zone: "done", tier: "fresh" });
    expect(at(todo("odd", { view: view({ section: "from_a_newer_hub" }) }))).toMatchObject({ zone: "active" });
  });

  it("files closed work under Done even when an older manager sends it as a delivery still waiting", () => {
    const held = (patch: Partial<Todo>) => at(todo("held", { done_at: iso(HOUR), view: view({ phase: "done", section: "waiting", reason: "delivering" }), ...patch }));
    expect(held({})).toMatchObject({ zone: "done", tier: "fresh" });
    expect(held({ seen_at: iso(0) })).toMatchObject({ zone: "done", tier: "past" });
    expect(held({ done_at: iso(25 * HOUR) })).toMatchObject({ zone: "done", tier: "past" });
  });

  it("nudges a wait outside an hour past its check, or parked three times in a row, into Needs you", () => {
    const wait = (gate: TodoSummary["gate"]) => todo("w", { view: view({ phase: "waiting", section: "waiting", reason: "parked", next_actor: "external", gate }) });
    expect(at(wait({ until: iso(NUDGE_GRACE_MS - 60_000) }))).toMatchObject({ zone: "parked", nudge: false });
    expect(at(wait({ until: iso(NUDGE_GRACE_MS) }))).toMatchObject({ zone: "needs_you", tier: "now", nudge: true });
    expect(at(wait({ until: iso(-HOUR), count: 3 }))).toMatchObject({ zone: "needs_you", nudge: true });
  });

  it("knows only open and closed for a row without a view", () => {
    expect(at(todo("open"))).toMatchObject({ zone: "active", tier: "work" });
    expect(at(todo("closed", { done_at: iso(HOUR) }))).toMatchObject({ zone: "done", tier: "past" });
  });
});

describe("comparePlaced", () => {
  const place = (patch: Partial<TodoPlace>): TodoPlace => ({ zone: "active", tier: "work", nudge: false, since: 0, ...patch });
  it("orders In progress by due, priority, then the earliest started, whatever moved last", () => {
    const rows = [
      // the manager still sends the date of an old pin: it moves nothing
      { todo: { ...todo("latest", { created_at: iso(HOUR / 2) }), pinned_at: iso(0) }, place: place({}) },
      { todo: todo("late", { created_at: iso(HOUR) }), place: place({}) },
      { todo: todo("early", { created_at: iso(5 * HOUR) }), place: place({}) },
      { todo: todo("high", { created_at: iso(2 * HOUR), priority: "high" }), place: place({}) },
      { todo: todo("due", { created_at: iso(HOUR / 4), due_at: iso(-HOUR) }), place: place({}) },
    ];
    expect([...rows].sort(comparePlaced).map((r) => r.todo.id)).toEqual(["due", "high", "early", "late", "latest"]);
  });

  it("orders completed rows by closure even after later edits", () => {
    const rows = [
      todo("closed", { done_at: iso(6 * HOUR), updated_at: iso(1) }),
      todo("closed-again", { done_at: iso(3 * HOUR), updated_at: iso(2 * HOUR) }),
    ].map((todo) => ({ todo, place: place({ zone: "done", tier: "past" }) }));
    expect(rows.sort(comparePlaced).map(({ todo }) => todo.id)).toEqual(["closed-again", "closed"]);
  });

  it("orders Parked's waits longest first, above what was set aside", () => {
    const rows = [
      { todo: todo("aside"), place: place({ zone: "parked", tier: "aside", since: NOW - 90 * HOUR }) },
      { todo: todo("newer"), place: place({ zone: "parked", tier: "waits", since: NOW - HOUR }) },
      { todo: todo("older"), place: place({ zone: "parked", tier: "waits", since: NOW - 30 * HOUR }) },
    ];
    expect([...rows].sort(comparePlaced).map((r) => r.todo.id)).toEqual(["older", "newer", "aside"]);
  });
});
