// The line of a task: where it stands and the step it is at. A piece of what an Agent said or reported is never on it.
import { expect, it } from "vitest";
import { t } from "../i18n";
import { todoView } from "../test-support/todo-view";
import { taskLine } from "./todo-presentation";
import type { Todo } from "./todos";
import type { Interaction, Session } from "./types";

const at = "2026-11-10T08:00:00Z";
const session = (patch: Partial<Session>): Session => ({ machine_id: "box", session_id: "a", title: "采集器 Agent", cwd: "/code", status: "idle", state: "idle", ...patch });
const task = (patch: Partial<Todo> = {}): Todo => ({ id: "t", title: "Ship it", created_at: at, updated_at: at, view: todoView("agent_running"), agents: [{ machine_id: "box", session_id: "a", linked_at: at }], ...patch });
const said = (todo: Todo, row: Session, cards: Interaction[] = []) => taskLine(todo, () => row, cards).said;

const SAID = "I've got the picture. Next, the code for item 1.";
const report = (kind: string) => ({ supervision: { supervisor: "main", progress: { kind, text: SAID, line: SAID, detail: SAID, at } } }) as unknown as Partial<Todo>;

it.each<[string, Todo, Session]>([
  ["its last words", task(), session({ last_text: SAID })],
  ["its last words while it is at work", task(), session({ status: "working", state: "working", last_text: SAID })],
  ["a report, whatever it reports", task(report("progress")), session({})],
  ["a report that it is done", task(report("done")), session({})],
  ["a report that it is stuck", task(report("blocked")), session({})],
])("says nothing of an Agent's own: %s", (_, todo, row) => expect(said(todo, row)).toBe(""));

it("says that its supervisor passed it on, not what about", () => {
  expect(said(task({ supervision: { supervisor: "box/lead", escalation: { kind: "question", text: SAID, at } } } as unknown as Partial<Todo>), session({}))).toBe(t("todos.escalation_lead"));
});

it("says the step while its Agent is at work, and drops it as that stops", () => {
  const step = { activity: "在跑测试", last_text: SAID };
  expect(said(task(), session({ status: "working", state: "working", ...step }))).toBe("在跑测试");
  expect(said(task(), session(step))).toBe("");
});

it("names the Agent that asks by its title in the sidebar, and leaves the question to its card", () => {
  const card = { id: "ix", kind: "question", machine_id: "box", session_id: "a", created_at: at, questions: [{ question: "先合哪个分支？" }] } as Interaction;
  const asks = task({ view: todoView("agent_asks"), agents: [{ machine_id: "box", session_id: "a", linked_at: at, title: "An earlier title" }] });
  expect(said(asks, session({ status: "blocked", state: "needs_you" }), [card])).toBe("采集器 Agent 等你回复");
});
