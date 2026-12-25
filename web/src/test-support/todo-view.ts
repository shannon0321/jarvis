// The manager's view of a test's to-do (`todo.view`, server/internal/assistant/todo/projection), by its reason: the
// phase, the section and the next actor the projection gives that reason. The web draws the view and works none out, so
// a test says which one its to-do came with.
import type { TodoListSection, TodoNextActor, TodoPhase, TodoSummary } from "../lib/todo-view-wire";

const SHAPE = {
  failed_start: ["needs_you", "needs_you", "owner"],
  agent_asks: ["needs_you", "needs_you", "owner"],
  interrupted: ["needs_you", "needs_you", "owner"],
  owner_decides: ["needs_you", "needs_you", "owner"],
  awaits_reply: ["needs_you", "can_wait", "owner"],
  persona_working: ["working", "working", "main"],
  agent_running: ["working", "working", "system"],
  background: ["working", "working", "system"],
  parked: ["waiting", "waiting", "external"],
  someone_else: ["waiting", "waiting", "external"],
  delivering: ["waiting", "waiting", "external"],
  usage_limit: ["waiting", "waiting", "system"],
  timer: ["waiting", "waiting", "system"],
  command: ["waiting", "waiting", "system"],
  check_ahead: ["waiting", "waiting", "supervisor"],
  finished_unseen: ["ready", "just_finished", "main"],
  rest: ["todo", "todo", "main"],
  closed_unseen: ["done", "just_finished", undefined],
  completed: ["done", "done", undefined],
  canceled: ["done", "done", undefined],
} satisfies Record<string, [TodoPhase, TodoListSection, TodoNextActor | undefined]>;

export function todoView(reason: keyof typeof SHAPE, patch: Partial<TodoSummary> = {}): TodoSummary {
  const [phase, section, next_actor] = SHAPE[reason];
  return { phase, section, reason, rank: 0, ...(next_actor && { next_actor }), ...patch };
}
