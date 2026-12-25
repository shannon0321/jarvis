// A parent task's place follows the manager's roll-up of its steps (server/internal/assistant/todo/projection/view.go
// leadingStep): while one of its steps works it is in progress, and a step that asks the owner is in Needs you on its
// own row. The web reads the rolled-up view and decides nothing of its own about the parent. Invented data.
import { describe, expect, it } from "vitest";
import { assistantEntries } from "./assistant-entries";
import { placeOf } from "./todo-place";
import { todoStatus, type Todo } from "./todos";
import type { TodoSummary } from "./todo-view-wire";
import type { Interaction, Session } from "./types";

const NOW = Date.parse("2026-11-10T12:00:00Z");
const ago = (h: number) => new Date(NOW - h * 3600_000).toISOString();
const session = (sid: string, state: Session["state"]): Session =>
  ({ machine_id: "m", session_id: sid, state, status: state === "working" ? "working" : "idle", updated_at: ago(1), state_since: ago(1) }) as Session;
const card = { id: "card-1", machine_id: "m", session_id: "ask", kind: "permission", created_at: ago(1) } as unknown as Interaction;
const agent = (sid: string) => ({ machine_id: "m", session_id: sid, linked_at: ago(5) });

const view = (patch: Partial<TodoSummary>): TodoSummary => ({ phase: "working", section: "working", reason: "agent_running", rank: 0, ...patch });
const parent = (patch: Partial<Todo> = {}): Todo => ({ id: "plan", title: "Plan the trip", created_at: ago(10), updated_at: ago(2), done_at: null, agents: [], origin: "main", ...patch });
const running = { id: "s1", title: "Find a dinner place", created_at: ago(9), updated_at: ago(1), done_at: null, origin: "main", part_of: "plan", agents: [agent("run")], view: view({}) } satisfies Todo;
const asking = { id: "s2", title: "Pick the hotel", created_at: ago(8), updated_at: ago(1), done_at: null, origin: "main", part_of: "plan", agents: [agent("ask")],
  view: view({ phase: "needs_you", section: "needs_you", reason: "agent_asks", next_actor: "owner", asks: [{ id: "run:m/ask", kind: "tool", home: "run", interaction: card.id }] }) } satisfies Todo;
const atWork = parent({ view: view({ next_actor: "system", line: { key: "working", args: { step: running.title } }, steps: { done: 0, total: 2 } }) });

describe("a parent task with a working step", () => {
  it("is in progress while another step asks the owner, and the asking step stays in Needs you", () => {
    expect(todoStatus(atWork)).toBe("working");
    expect(placeOf(atWork, NOW).zone).toBe("active");
    expect(placeOf(asking, NOW).zone).toBe("needs_you");
  });

  it("asks nothing itself: its asking step does", () => {
    const got = assistantEntries({ todos: [atWork, running, asking], sessions: [session("run", "working"), session("ask", "needs_you")], interactions: [card], now: NOW });
    expect(got.needsYou.map((item) => item.key)).toEqual(["task:s2"]);
  });

  it("still needs the owner when its own wait holds it, or when no step works", () => {
    const ownAsk = parent({ view: view({ phase: "needs_you", section: "needs_you", reason: "agent_asks", next_actor: "owner", steps: { done: 0, total: 2 },
      asks: [{ id: "step:s2/run:m/ask", kind: "tool", home: "run", interaction: card.id }] }) });
    expect(todoStatus(ownAsk)).toBe("needs_you");
    expect(placeOf(ownAsk, NOW).zone).toBe("needs_you");
  });

  it("is not started without steps", () => {
    const plain = parent({ view: view({ phase: "todo", section: "todo", reason: "rest" }) });
    expect(todoStatus(plain)).toBe("not_started");
  });
});
