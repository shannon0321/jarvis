// A task that did not start: its card reads the plan task's coded refusal before the hub's words.
import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import type { TaskPlan } from "../../lib/feed";
import { startFailureCardLine } from "../../lib/start-failure";
import type { Todo } from "../../lib/todos";
import { taskHandoffs } from "./Handoff";

describe("a task that did not start", () => {
  it("carries its plan task's code to the card's line", () => {
    const sentence = "The connection to this computer dropped. Reconnect it, then try again.";
    const task = { title: "Review", prompt: "Review the change", machine: "box", cwd: "/w", todo_id: "t1", error: sentence, error_code: "node_unreachable" };
    const todo: Todo = { id: "t1", title: "Review", created_at: "2026-11-04T10:00:00Z", updated_at: "2026-11-04T10:00:00Z", origin: "c1", agents: [], plan_id: "p1" };
    const plans: Record<string, TaskPlan> = { p1: { id: "p1", conversation: "c1", state: "started", tasks: [task] } };
    const [card] = taskHandoffs(todo, undefined, "created", plans);
    expect(card).toMatchObject({ failure: sentence, failureCode: "node_unreachable" });
    expect(startFailureCardLine(card.failure!, false, card.failureCode)).toBe(t("assistant-tasks.start_failed", { error: t("assistant-tasks.start_cause_connection_lost") }));
  });
});
