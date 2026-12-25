import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { resultExtras, resultOf, type BriefCriterion, type TaskBrief } from "../../lib/brief";
import type { Todo } from "../../lib/todos";
import { ReviewChecklist } from "../todos/ReviewChecklist";
import { BriefResultExtras } from "./TaskBrief";

const at = "2026-11-03T12:00:00Z";
const brief: TaskBrief = {
  id: "brief_1",
  created_at: at,
  started_by: "owner",
  request: { text: "Please fix the sign-in crash before Friday", at, conversation: "main", message_id: "m1" },
  done_when: ["The fix is merged", "A test covers landscape"],
  criteria: ["The fix is merged", "A test covers landscape"],
  expect_minutes: 30,
  log: [],
};
const todo: Todo = { id: "todo_3", title: "Retry the sign-in fix", created_at: at, updated_at: at, brief };
const criteria: BriefCriterion[] = [
  { criterion: "The fix is merged", state: "met", evidence: "merged in the example change" },
  { criterion: "A test covers landscape", state: "not_met" },
  { criterion: "Screenshots attached", state: "dropped", change: "No screen changed after all", changed_at: at },
  { criterion: "The changelog has a line", state: "unchecked" },
];

describe("what a finished task's result adds to its criteria (#3822)", () => {
  it("lists only the dropped criteria, with the change, and what else was done", () => {
    const extras = resultExtras({ ...todo, brief: { ...brief, result: { at, todo_id: "todo_3", criteria, also_done: ["Removed a dead flag"] } } })!;
    expect(extras.dropped.map((c) => c.criterion)).toEqual(["Screenshots attached"]);
    const html = renderToStaticMarkup(<BriefResultExtras dropped={extras.dropped} alsoDone={extras.alsoDone} />);
    expect(html.match(/data-criterion-state=/g)).toHaveLength(1);
    expect(html).toContain('data-criterion-state="dropped"');
    expect(html).toContain("已去掉：No screen changed after all");
    expect(html).toContain("另外做了");
    expect(html).toContain("Removed a dead flag");
    // met, not met and not checked are the criteria list's own (the supervision ledger's): not said a second time
    expect(html).not.toContain("The fix is merged");
    expect(html).not.toContain("The changelog has a line");
  });
  it("is nothing when no criterion was dropped and nothing else was done", () => {
    const kept = criteria.filter((c) => c.state !== "dropped");
    expect(resultExtras({ ...todo, brief: { ...brief, result: { at, todo_id: "todo_3", criteria: kept } } })).toBeUndefined();
    expect(resultExtras(todo)).toBeUndefined();
    expect(renderToStaticMarkup(<BriefResultExtras dropped={[]} alsoDone={[]} />)).toBe("");
  });
  it("leaves the review box's own list as the one list of criteria", () => {
    const supervision = { supervisor: "main", done_when: brief.done_when, state: "accepted" as const };
    const result = { at, todo_id: "todo_3", criteria, also_done: ["Removed a dead flag"] };
    const done: Todo = { ...todo, done_at: at, supervision, brief: { ...brief, result } };
    const html = renderToStaticMarkup(<ReviewChecklist todo={done} />);
    expect(html).toContain('data-testid="review-checklist"');
    for (const c of brief.done_when!) expect(html.split(c).length - 1).toBe(1); // each criterion once
    // while the task is open, or without a result, the box is as it was
    const open = renderToStaticMarkup(<ReviewChecklist todo={{ ...done, done_at: undefined }} />);
    expect(open).toBe(renderToStaticMarkup(<ReviewChecklist todo={{ ...done, done_at: undefined, brief: undefined }} />));
    expect(renderToStaticMarkup(<ReviewChecklist todo={{ ...done, brief }} />)).toBe(renderToStaticMarkup(<ReviewChecklist todo={{ ...done, brief: undefined }} />));
  });
  it("is the to-do's own result only", () => {
    const result = { at, todo_id: "todo_3", criteria };
    expect(resultOf({ ...todo, brief: { ...brief, result } })).toBe(result);
    expect(resultOf({ ...todo, id: "todo_1", brief: { ...brief, result } })).toBeUndefined(); // another to-do took the work over
    expect(resultOf(todo)).toBeUndefined();
  });
});
