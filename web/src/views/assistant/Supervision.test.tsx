import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { Todo } from "../../lib/todos";
import { FeedLineView } from "./Tasks";
import { ReviewChecklist } from "../todos/ReviewChecklist";

const todo: Todo = {
  id: "todo_1",
  title: "部署 hub",
  created_at: "2026-11-05T08:00:00Z",
  updated_at: "2026-11-05T08:00:00Z",
  supervision: {
    supervisor: "main",
    done_when: ["PR 合并到 master", "浅色 / 深色截图贴进 PR"],
    expect_minutes: 30,
    state: "rework",
    round: 1,
    reviews: [{ at: "2026-11-05T09:00:00Z", verdict: "rework", round: 1, note: "补深色截图",
      checks: [{ criterion: "PR 合并到 master", met: true, evidence: "pull/901 merged" }, { criterion: "浅色 / 深色截图贴进 PR", met: false, evidence: "只有浅色" }] }],
  },
};

describe("a supervised task", () => {
  it("shows criterion marks, timestamp and reporter before a review, and that there is evidence", () => {
    const live: Todo = { ...todo, supervision: {
      supervisor: "main", done_when: todo.supervision!.done_when,
      criteria: [
        { criterion: "PR 合并到 master", state: "met", evidence: "pull/7 merged", at: "2026-11-10T09:00:00Z", by: "agent:box/s1" },
        { criterion: "浅色 / 深色截图贴进 PR", state: "pending" },
      ],
    } };
    const html = renderToStaticMarkup(<ReviewChecklist todo={live} />);
    expect(html).toContain('data-mark="claimed"'); // the Agent's word, which nobody checked
    expect(html).toContain('data-mark="open"');
    expect(html).toContain('dateTime="2026-11-10T09:00:00Z"');
    expect(html).toContain("自报");
    expect(html).toContain('aria-label="还没验收"');
    expect([html.match(/data-criterion-toggle/g)?.length, html.includes("pull/7 merged")]).toEqual([1, false]);
  });
  it.each([
    ["agent:box/s1", "自报"], ["supervisor:main", "Persona 核实"], ["supervisor:box/lead", "督办核实"], ["judge", "Persona 核实"],
  ])("says who recorded the evidence of %s in the task detail, not the raw reference", (by, words) => {
    const detail: Todo = { ...todo, supervision: {
      supervisor: "main", done_when: ["Tests pass"],
      criteria: [{ criterion: "Tests pass", state: "met", evidence: "go test: PASS", at: "2026-11-11T01:00:00Z", by }],
    }, // the hub names the conversation behind a reference; the reference alone does not say that it is Main
    ...(by === "supervisor:main" && { supervision_log: { log: [], criterion_conversations: { "Tests pass": { conversation_id: "main", is_main: true } } } }) };
    const html = renderToStaticMarkup(<ReviewChecklist todo={detail} />);
    expect(html).toContain(words);
    expect(html).not.toContain(by);
    expect(html).toContain('dateTime="2026-11-11T01:00:00Z"');
  });
  it("leaves the parked explanation to the page's own wait panel, keeping the persisted criterion", () => {
    const html = renderToStaticMarkup(<ReviewChecklist todo={{ ...todo, supervision: {
      supervisor: "main", done_when: ["Tests pass"], state: "parked",
      parked: { reason: "Waiting for the external release", until: "2026-11-14T09:00:00Z", waiting_on: "external_event", count: 1 },
      criteria: [{ criterion: "Tests pass", state: "met", evidence: "go test: PASS", by: "agent:box/s1", at: "2026-11-11T01:00:00Z" }],
    } }} />);
    expect(html).not.toContain('data-testid="review-parked"');
    expect(html).not.toContain("Waiting for the external release");
    expect(html).toContain('data-mark="claimed"');
    expect(html).toContain("自报");
    expect(html).toContain('dateTime="2026-11-11T01:00:00Z"');
  });
  it("does not display stale parked metadata while the task's Agent is working", () => {
    const live: Todo = { ...todo, agents: [{ machine_id: "demo", session_id: "worker", linked_at: "2026-11-11T00:00:00Z" }],
      supervision: { supervisor: "main", state: "parked", done_when: ["Tests pass"],
        parked: { reason: "Earlier external wait", until: "2026-11-18T09:00:00Z", waiting_on: "someone_else", count: 1 } } };
    const html = renderToStaticMarkup(<ReviewChecklist todo={live} />);
    expect(html).toContain('data-testid="review-checklist"');
    expect(html).not.toContain('data-task-wait-info=');
    expect(html).not.toContain("Earlier external wait");
  });

  it("lists each criterion with its evidence or gap on its page", () => {
    const html = renderToStaticMarkup(<ReviewChecklist todo={todo} />);
    expect(html).toContain('aria-label="达成"');
    expect(html).toContain('aria-label="缺口"');
    expect(html).toContain("只有浅色");
    expect(html).not.toContain("督办说明：补深色截图");
  });

  it("keeps a criterion added after the acceptance apart from those that were checked", () => {
    const html = renderToStaticMarkup(<ReviewChecklist todo={{ ...todo, supervision: {
      ...todo.supervision!, state: "accepted",
      reviews: [{ at: "2026-11-05T09:00:00Z", verdict: "accepted", checks: [{ criterion: todo.supervision!.done_when![0], met: true }] }],
    } }} />);
    expect(html).toContain('aria-label="验收后追加，未单独核对"');
    expect(html.match(/data-mark="\w+"/g)).toEqual(['data-mark="met"', 'data-mark="unchecked"']);
  });

  it("marks a line to a task that cut its turn short", () => {
    const say = (body: Record<string, unknown>): string =>
      renderToStaticMarkup(<FeedLineView item={{ id: "f3", conversation: "main", at: "2026-11-05T09:00:00Z", kind: "routed", ref: "todo_1", body }} />);
    expect(say({ text: "先修测试", interrupted: true })).toContain("打断「");
    expect(say({ text: "先修测试" })).not.toContain("打断「");
    expect(say({ text: "先修测试" })).toContain("对「");
  });


});
