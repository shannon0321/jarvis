// An exchange as one continuous answer: the agent's words in order, each stretch of work between them one group (C),
// nothing replaced while it works (B); the time worked is the exchange's, said once (C).
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { exchangeSteps, segments } from "./turn-segments";
import historySamples from "../../../spec/fixtures/wire/items.json";
import type { Step } from "./timeline-types";
import type { Item } from "./types";
import { presentWorkStep } from "./work-step";
import { reconcileDispatchSteps, sendAction } from "./work-actions";
import {
  failedSubagentSteps,
  groupSummary,
  workLineStyle,
  groupsHolding,
  groupOpens,
  groupHeading,
  namedCalls,
  onlyCommand,
  agentPlanCard,
  planProgress,
  shareNodes,
  workBlocks,
  workDuration,
  workTime,
  toolDurationMs,
  toolDurationLabel,
  toolCalls,
  type AgentStatus,
  type ToolStep,
  type WorkGroupNode,
  type WorkNode,
} from "./work-groups";

const T0 = Date.parse("2026-07-01T00:00:00.000Z");
const iso = (offsetMs: number) => new Date(T0 + offsetMs).toISOString();
let seq = 0;
const mk = (role: Item["role"], kind: Item["kind"], at: number | undefined, extra: Partial<Item> = {}): Item => {
  seq++;
  return { id: `${extra.id ?? `i${seq}`}#0`, seq, role, kind, ...(at !== undefined ? { ts: iso(at) } : {}), ...extra, ...(extra.id ? { id: `${extra.id}#0` } : {}) };
};
const user = (id: string, at?: number, text = "检查待放行的 PR，给一份产品决策简报") => mk("user", "text", at, { id, text });
const say = (id: string, text: string, at?: number) => mk("assistant", "text", at, { id, text });
const think = (id: string, at?: number, text = "Reviewing the repository structure…") => mk("assistant", "thinking", at, { id, text });
const tool = (id: string, name = "Bash", at?: number, resultAt?: number, input: Record<string, unknown> = { command: "gh pr diff 1111" }, result = "ok"): Item[] => [
  mk("assistant", "tool_use", at, { id, tool_name: name, tool_use_id: `tu-${id}`, tool_input: input }),
  mk("user", "tool_result", resultAt ?? at, { id: `${id}-r`, tool_use_id: `tu-${id}`, text: result }),
];

function blocks(items: Item[], live = false, agentStatus?: (s: ToolStep) => AgentStatus): WorkNode[] {
  const seg = segments(items)[0];
  void agentStatus;
  return workBlocks(exchangeSteps(seg), { live, turnStart: seg.user?.ts ?? seg.start });
}

const idOf = (n: WorkNode) => (n.kind === "step" ? n.step.id.replace(/#\d+$/, "") : n.id);
/** The exchange as drawn: a piece of words (or a step in the open) by its id, a stretch as the ids of its steps. */
const shape = (ns: WorkNode[]) => ns.map((n): string | string[] => (n.kind === "step" ? idOf(n) : n.children.map(idOf)));
const groups = (ns: WorkNode[]) => ns.filter((n): n is WorkGroupNode => n.kind === "group");
const S = 1000;
const MIN = 60 * S;

describe("one answer: the words in the order they were written, each stretch of work between them a group", () => {
  it("keeps every piece of words in the open, intermediate ones too, however long or shaped", () => {
    const long = `本轮 7 条有活动，3 条首次亮相。${"逐条核对了改动落在哪些产品面。".repeat(50)}`;
    for (const body of [long, "## 产品决策简报\n\n本轮 7 条有活动。", "我已经读完所有必要信息，现在写简报。"]) {
      const b = blocks([user("u1"), think("th1"), ...tool("diff"), say("brief", body), ...tool("notify", "mcp__scheduler__notify"), say("wrap", "已触发通知。")]);
      expect(shape(b)).toEqual([["th1", "diff"], "brief", ["notify"], "wrap"]);
    }
  });

  it("a finished exchange: each stretch keeps the steps of its own run, keyed by its first step", () => {
    const b = blocks([user("u1", 0), think("th1", 1000), ...tool("t1", "Read", 2000, 2500, { file_path: "/a.ts" }), say("n1", "Found it.", 3000),
      ...tool("t2", "Bash", 4000, 6000), think("th2", 6500), ...tool("t3", "Bash", 7000, 9000), say("final", "All done.", 10_000)]);
    expect(shape(b)).toEqual([["th1", "t1"], "n1", ["t2", "th2", "t3"], "final"]);
    expect(groups(b).map((g) => g.live)).toEqual([false, false]);
    expect(new Set(groups(b).map((g) => g.id)).size).toBe(2);
    expect(groups(b).every((g) => g.id.startsWith("work-"))).toBe(true);
  });

  it("words one after another are each in the open; text without words is no boundary", () => {
    expect(shape(blocks([user("u1", 0), say("n1", "First part.", 1000), say("n2", "Second part.", 2000)]))).toEqual(["n1", "n2"]);
    const seg = segments([user("u1", 0), ...tool("t1", "Bash", 1000), ...tool("t2", "Bash", 2000), say("final", "Done.", 5000)])[0];
    const steps = exchangeSteps(seg);
    const blank = say("blank", "", 1500);
    steps.splice(1, 0, { kind: "text", id: blank.id, item: blank });
    expect(shape(workBlocks(steps, { live: false }))).toEqual([["t1", "blank", "t2"], "final"]);
  });

  it("thoughts without words are no steps: no stretch of them alone, and they split no stretch", () => {
    expect(shape(blocks([user("u1", 0), think("blank", 1000, ""), say("final", "Done.", 3000)]))).toEqual(["final"]);
    expect(blocks([user("u1", 0), think("blank", 1000, "  ")], true)).toEqual([]);
    const b = blocks([user("u1", 0), ...tool("t1", "Read", 1000), think("x1", 1500, ""), ...tool("t2", "Grep", 2000, undefined, { pattern: "x" }),
      say("n1", "First.", 3000), think("x2", 3500, ""), say("n2", "Second.", 4000), ...tool("t3", "Bash", 5000), say("final", "Done.", 6000)]);
    expect(shape(b)).toEqual([["t1", "t2"], "n1", "n2", ["t3"], "final"]);
    expect(groupsHolding(b, "tu-t2")).toEqual([groups(b)[0].id]);
  });

  it("what a runtime tells its model of a setting is no step either: the answer says which model wrote it", () => {
    const remark = (id: string, code: string, at: number) => mk("system", "notice", at, { id, text: "The setting was changed.", facets: { notice: { code, severity: "info" } } } as Partial<Item>);
    expect(shape(blocks([user("u1", 0), remark("m1", "model_switched", 1000), say("n1", "First.", 3000), remark("m2", "mode_switched", 3500), ...tool("t1", "Read", 4000), say("final", "Done.", 6000)]))).toEqual(["n1", ["t1"], "final"]);
    expect(shape(blocks([user("u1", 0), remark("m3", "usage_limit_warning", 1000), say("final", "Done.", 3000)]))).toEqual([["m3"], "final"]);
  });

  it("a compaction divider stands in the open between stretches", () => {
    const compact = mk("system", "notice", 9500, { id: "cmp", text: "Compacted", compact: { trigger: "auto" } });
    const b = blocks([user("u1", 0), ...tool("t1", "Bash", 1000), say("n1", "Saved.", 9200), compact, ...tool("t2", "Bash", 10_000), say("final", "Done.", 12_000)]);
    expect(shape(b)).toEqual([["t1"], "n1", "cmp", ["t2"], "final"]);
  });

  it("a subagent, a plan update and a workflow call stay in the stretch they ran in", () => {
    const todos = { todos: [{ content: "Read", status: "completed" }, { content: "Edit", status: "in_progress" }] };
    const b = blocks([user("u1", 0), ...tool("pre", "Bash", 500), ...tool("task1", "Agent", 1000, 9000, { description: "回归", prompt: "跑回归" }),
      ...tool("p", "TodoWrite", 9500, undefined, todos), ...tool("wf", "Workflow", 9600, 9600, { name: "audit" }), say("final", "都做完了。", 10_000)], false, () => "running");
    expect(shape(b)).toEqual([["pre", "task1", "p", "wf"], "final"]);
  });
});

describe("Codex: every message stays its own paragraph, while it works and after (#5853)", () => {
  // a Codex rollout's shape: commentary between commands, then the final answer, each message its own item
  const codex = () => [user("u1", 0, "Merge the fix into main."), say("c1", "I'll check the branch first.", 1000), ...tool("git", "Bash", 1500, 2000),
    say("c2", "The branch is clean; running the focused tests.", 3000), ...tool("test", "Bash", 3500, 60_000), say("c3", "217 tests pass; the build is next.", 61_000), ...tool("build", "Bash", 62_000)];

  it("while working: the earlier messages stay, in order, with the commands between them", () => {
    const b = blocks(codex(), true);
    expect(shape(b)).toEqual(["c1", ["git"], "c2", ["test"], "c3", ["build"]]);
    expect(groups(b).map((g) => g.live)).toEqual([false, false, true]);
  });

  it("a new message is added after the others, nothing is replaced, and each stretch keeps its key", () => {
    const base = codex();
    const running = blocks(base, true);
    const more = blocks([...base, say("c4", "Built; merging.", 90_000), ...tool("merge", "Bash", 91_000)], true);
    expect(shape(more)).toEqual(["c1", ["git"], "c2", ["test"], "c3", ["build"], "c4", ["merge"]]);
    expect(groups(more).slice(0, 3).map((g) => g.id)).toEqual(groups(running).map((g) => g.id));
    const done = blocks([...base, say("final", "Merged into main.", 95_000)]);
    expect(shape(done)).toEqual(["c1", ["git"], "c2", ["test"], "c3", ["build"], "final"]);
    expect(groups(done).map((g) => g.id)).toEqual(groups(running).map((g) => g.id));
  });
});

describe("Codex visualization fragments stand in the open where they were written (#10321)", () => {
  const viz = (id: string, at?: number) =>
    mk("assistant", "visualization", at, { id, visualization: { path: `/home/me/.codex/visualizations/2026/10/28/thread/${id}.html`, mode: "wide" } });

  it("after the words, before them, or alone: never inside a stretch", () => {
    expect(shape(blocks([user("u1", 0), ...tool("b1", "Bash", 1000, 1500), say("a1", "Done.", 2000), viz("v1", 2000)]))).toEqual([["b1"], "a1", "v1"]);
    expect(shape(blocks([user("u1", 0), ...tool("b1", "Bash", 1000, 1500), viz("v1", 2000), viz("v2", 2001)]))).toEqual([["b1"], "v1", "v2"]);
  });
});

describe("the live indicator", () => {
  it("is the tail stretch while the agent works, its clock from the words before it, as its row will read once done", () => {
    const b = blocks([user("u1", 0), ...tool("t1", "Bash", 1000), say("a1", "Progress.", 2000), ...tool("t2", "Bash", 3000)], true);
    expect(groups(b).map((g) => g.live)).toEqual([false, true]);
    expect(groups(b)[1].startedAt).toBe(T0 + 2000);
    const items = [user("u1", 0), ...tool("t1", "Bash", 1000), say("a1", "Progress.", 2000), ...tool("t2", "Bash", 3000, 9000)];
    expect(groups(blocks([...items, say("a2", "Done.", 10_000)]))[1].ms).toBe(T0 + 10_000 - groups(blocks(items, true))[1].startedAt!);
    expect(groupHeading(groups(b)[1])).toBe("运行了命令"); // its spinner says it is at it
  });

  it("is no stretch when words came after the last one, or are streaming after it", () => {
    expect(groups(blocks([user("u1", 0), ...tool("t1", "Bash", 1000), say("a1", "Progress.", 2000)], true)).map((g) => g.live)).toEqual([false]);
    const seg = segments([user("u1", 0), ...tool("t1", "Bash", 1000)])[0];
    expect(groups(workBlocks(exchangeSteps(seg), { live: true, streaming: true, turnStart: seg.user?.ts })).map((g) => g.live)).toEqual([false]);
  });

  it("stays the tail stretch between its calls: a finished call, a thought, a blank message or a wordless thought end nothing", () => {
    const ran = [user("u1", 0), ...tool("t1", "Bash", 1000, 2000)];
    for (const gap of [[], [think("th", 2500)], [say("blank", "  \n", 2600)], [think("quiet", 2700, " ")]]) {
      const b = blocks([...ran, ...gap], true);
      expect(b.at(-1)?.kind).toBe("group");
      expect(groups(b).map((g) => g.live)).toEqual([true]);
    }
  });

  it("alternates with the words: the stretch before them is done, the work after them a new live stretch under them", () => {
    const ran = [user("u1", 0), ...tool("t1", "Bash", 1000, 2000)];
    const said = [...ran, say("a1", "Tests pass; now the fix.", 3000)];
    expect(shape(blocks(said, true))).toEqual([["t1"], "a1"]);
    expect(groups(blocks(said, true)).map((g) => g.live)).toEqual([false]);
    const next = blocks([...said, ...tool("e1", "Edit", 4000, 4500, { file_path: "src/a.ts" })], true);
    expect(shape(next)).toEqual([["t1"], "a1", ["e1"]]);
    expect(groups(next).map((g) => g.live)).toEqual([false, true]);
    expect(groupHeading(groups(next)[1])).toBe("修改了文件");
    // the first stretch keeps its key from live to done
    expect(groups(next)[0].id).toBe(groups(blocks(ran, true))[0].id);
  });

  it("the first running tool can be opened", () => {
    const [g] = groups(blocks([user("u1", 0), ...tool("t1", "Bash", 1000)], true));
    expect(groupOpens(g)).toBe(true);
    expect(groupOpens({ ...g, children: [] })).toBe(false);
  });

  it("after a wake its clock counts from the wake, not from the message hours before", () => {
    const items = [user("u1", 0), ...tool("t1", "Bash", 1000, 2000), say("a1", "Started the build.", 3000)];
    items.push(mk("system", "notice", 3 * 3600 * S, { id: "wake", text: "后台命令完成 · build", wake: true }), ...tool("t2", "Bash", 3 * 3600 * S + 1000));
    const b = blocks(items, true);
    expect(shape(b)).toEqual([["t1"], "a1", ["wake", "t2"]]);
    expect(groups(b)[1].startedAt).toBe(T0 + 3 * 3600 * S);
  });
});

describe("a wake is part of the answer, never a row of its own", () => {
  it("a wake alone between two pieces of words draws nothing; with work after it, it is a quiet step of that stretch", () => {
    const alone = [user("u1", 0), say("a", "The check runs in the background.", 500)];
    alone.push(mk("system", "notice", 60_000, { id: "w", text: "后台任务有更新", wake: true }), say("b", "The check is complete.", 61_000));
    expect(shape(blocks(alone))).toEqual(["a", "b"]);
    const worked = [user("u1", 0), say("a", "The check runs in the background.", 500)];
    worked.push(mk("system", "notice", 60_000, { id: "w", text: "后台任务有更新", wake: true }), ...tool("t", "Bash", 60_500), say("b", "The check is complete.", 61_000));
    const b = blocks(worked);
    expect(shape(b)).toEqual(["a", ["w", "t"], "b"]);
    expect(groupHeading(groups(b)[0])).toBe("运行了命令");

    // A non-wake generic "后台任务有更新" notice never creates a standalone empty shell group either.
    const standaloneGeneric = [
      user("u2", 0),
      say("a2", "Checking status.", 500),
      mk("system", "notice", 10_000, { id: "g1", text: "后台任务有更新" }),
      say("b2", "All green.", 12_000),
    ];
    expect(shape(blocks(standaloneGeneric))).toEqual(["a2", "b2"]);
  });
});

describe("P0-1 dispatch reconciliation inside a work group", () => {
  it("drops self-healed task_plan validation failures from the collapsed heading while pinning truly unresolved ones", () => {
    const planFail = (id: string, at: number, err = "Task plan rejected.\n- task 1.done_when[1]: should be at most 300 characters"): Item[] => [
      mk("assistant", "tool_use", at, { id, tool_name: "mcp__persona__task_plan", tool_use_id: `tu-${id}`, tool_input: { tasks: [{ title: "T", prompt: "P", todo_id: "todo_1" }] } }),
      mk("user", "tool_result", at + 500, { id: `${id}-r`, tool_use_id: `tu-${id}`, is_error: true, text: err }),
    ];
    const planOk = (id: string, at: number): Item[] => [
      mk("assistant", "tool_use", at, { id, tool_name: "mcp__persona__task_plan", tool_use_id: `tu-${id}`, tool_input: { tasks: [{ title: "T", prompt: "P1" }, { title: "T2", prompt: "P2" }] } }),
      mk("user", "tool_result", at + 500, { id: `${id}-r`, tool_use_id: `tu-${id}`, text: "Queued 2 tasks", work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_1", count: 2, todo_ids: ["todo_1", "todo_2"] } }),
    ];

    // Self-healed: failed attempt followed by a successful dispatch of the same task in the same group -> heading omits failure completely.
    const [healed] = groups(blocks([user("u1", 0), ...tool("r1", "Read", 500, 600, { file_path: "a.ts" }), ...planFail("p1", 1000), ...planOk("p2", 2000), say("done", "已派发。", 3000)]));
    expect(groupHeading(healed)).toBe("派发 2 项 · T、T2 · 查看了文件");
    expect(groupHeading(healed)).not.toContain("没派出去");
    expect(groupHeading(healed)).not.toContain("失败");

    // Unresolved: failed attempt with no later success -> first in the heading, and the warning is its mark.
    const [unresolved] = groups(blocks([user("u2", 0), ...tool("r2", "Read", 500, 600, { file_path: "a.ts" }), ...planFail("p3", 1000), say("err", "派发受阻。", 2000)]));
    expect(groupHeading(unresolved)).toBe("1 项任务没派出去 · 查看了文件");

    // Later failure after an earlier success is NOT self-healed.
    const [lateFail] = groups(blocks([user("u3", 0), ...planOk("p4", 1000), ...planFail("p5", 2000), say("err2", "第二次没派出去。", 3000)]));
    expect(groupHeading(lateFail)).toBe("1 项任务没派出去 · 派发 2 项 · T、T2");
  });
});

describe("a turn's failed agent_send and task_plan calls heal only by a later success to the same target", () => {
  const send = (id: string, at: number, input: Record<string, unknown>, error?: string): Item[] => [
    mk("assistant", "tool_use", at, { id, tool_name: "mcp__persona__agent_send", tool_use_id: `tu-${id}`, tool_input: input }),
    mk("user", "tool_result", at + 500, { id: `${id}-r`, tool_use_id: `tu-${id}`, ...(error ? { is_error: true, text: error } : {
      text: "Sent.", work_receipt: { v: 1, tool: "agent_send", delivery: "accepted", machine_id: "box", session_id: String(input.session_id), input_id: `in-${id}` } }) }),
  ];
  const plan = (id: string, at: number, titles: string[], error?: string): Item[] => [
    mk("assistant", "tool_use", at, { id, tool_name: "mcp__persona__task_plan", tool_use_id: `tu-${id}`, tool_input: { tasks: titles.map((title) => ({ title, prompt: "Do it", todo_id: "todo_" + title.toLowerCase() })) } }),
    mk("user", "tool_result", at + 500, { id: `${id}-r`, tool_use_id: `tu-${id}`, ...(error ? { is_error: true, text: error } : {
      text: "Queued", work_receipt: { v: 1, tool: "task_plan", plan_id: `plan_${id}`, count: titles.length, todo_ids: titles.map((title) => "todo_" + title.toLowerCase()) } }) }),
  ];
  const turn = (items: Item[]) => {
    const seg = segments([user("u", 0), ...items])[0];
    const steps = exchangeSteps(seg);
    return { steps, outcomes: reconcileDispatchSteps(steps), groups: groups(workBlocks(steps, { live: false, turnStart: seg.user?.ts })) };
  };
  const stepOf = (steps: ReturnType<typeof exchangeSteps>, id: string) => steps.find((s) => s.id === `${id}#0`)!.id;

  it("heals a failed dispatch by a later message to the same Agent, also across the words between them", () => {
    const { steps, outcomes, groups: [first, second] } = turn([
      ...send("s1", 1000, { session_id: "box/worker-1", text: "Next step", task: { title: "Review" } }, "An Agent with an open task already has an assignment."),
      say("w", "Sending it as a plain message instead.", 2000),
      ...send("s2", 3000, { session_id: "worker-1", text: "Next step" }),
    ]);
    expect(outcomes.healedIds).toEqual(new Set([stepOf(steps, "s1")]));
    expect(outcomes.unresolvedIds.size).toBe(0);
    const summary = groupSummary(first, outcomes);
    expect(summary.heading).not.toContain("没派出去");
    expect(summary.unresolvedFailures).toBe(0);
    expect(summary.lead).not.toBe("warning");
    expect(groupSummary(second, outcomes).heading).toBe("发送了 1 条协作消息");
    // judged within its own stretch alone, the failure stays: the turn is what heals it
    expect(groupSummary(first).heading).toBe("1 项任务没派出去");
  });

  it("keeps a task_plan failure with no retry as a new dispatch that was not sent", () => {
    const { outcomes, groups: [g] } = turn(plan("p1", 1000, ["Ship"], "Task plan rejected.\n- task 1: unknown machine"));
    expect(outcomes.unresolvedIds.size).toBe(1);
    expect(groupSummary(g, outcomes).heading).toBe("1 项任务没派出去");
    expect(groupSummary(g, outcomes).lead).toBe("warning");
  });

  // Somebody knows the subject, so the assistant is asked who should do it: a question, not a failure, whether the result
  // kept its code or, as Claude Code's does, its words alone.
  it.each([["its code", { work_receipt: { v: 1, tool: "task_plan", error_code: "agent_offered" } }], ["its words", {}]])("reports no failure when a plan was held to offer an agent, known by %s", (_, receipt) => {
    const offer = readFileSync(new URL("../../../server/internal/assistant/testdata/prompts/plan_offers.golden", import.meta.url), "utf8");
    const fresh = { tasks: [{ title: "Check the live gateway", prompt: "Is it quiet?" }] };
    const held: Item[] = [
      mk("assistant", "tool_use", 1000, { id: "p1", tool_name: "mcp__persona__task_plan", tool_use_id: "tu-p1", tool_input: fresh }),
      mk("user", "tool_result", 1500, { id: "p1-r", tool_use_id: "tu-p1", is_error: true, text: offer, ...receipt }),
    ];
    const alone = turn(held);
    expect(alone.outcomes).toEqual({ healedIds: new Set([stepOf(alone.steps, "p1")]), unresolvedIds: new Set() });
    expect(groupSummary(alone.groups[0], alone.outcomes)).toMatchObject({ heading: "1 次工具调用", unresolvedFailures: 0 });
    const chosen = turn([...held, ...plan("p2", 2000, ["Ship"])]);
    expect(groupSummary(chosen.groups[0], chosen.outcomes)).toMatchObject({ heading: "派发 · Ship", unresolvedFailures: 0 });
    expect(groupSummary(chosen.groups[0], chosen.outcomes).lead).not.toBe("warning");
  });

  it("says a follow-up about an existing task failed to send, never that a task was not dispatched", () => {
    expect(sendAction({ session_id: "worker-1", text: "Status?", task: { todo_id: "todo_1", supervisor: false } })).toBe("send");
    expect(sendAction({ session_id: "worker-1", text: "Take part B", task: { todo_id: "todo_1", title: "Part B" } })).toBe("dispatch");
    const { outcomes, groups: [g] } = turn(send("s1", 1000, { session_id: "worker-1", text: "Status?", task: { todo_id: "todo_1" } }, "dialog_open"));
    expect(outcomes.unresolvedIds.size).toBe(0);
    expect(outcomes.healedIds.size).toBe(0);
    expect(groupSummary(g, outcomes).heading).toBe("1 次发送消息失败");
  });

  it("does not let a success to another Agent or another task heal a failure", () => {
    const sends = turn([
      ...send("s1", 1000, { session_id: "worker-1", text: "Go", task: { title: "Review" } }, "dialog_open"),
      ...send("s2", 2000, { session_id: "worker-2", text: "Go" }),
    ]);
    expect(sends.outcomes.healedIds.size).toBe(0);
    expect(groupSummary(sends.groups[0], sends.outcomes).heading).toBe("1 项任务没派出去 · 发送了 1 条协作消息");
    const plans = turn([...plan("p1", 1000, ["Ship", "Docs"], "Task plan rejected."), ...plan("p2", 2000, ["Ship"]), ...plan("p3", 3000, ["Other"])]);
    expect(plans.outcomes.healedIds.size).toBe(0);
    expect(plans.outcomes.unresolvedIds.size).toBe(1);
    // each task of the failed plan dispatched again later, in one call or several: healed
    const split = turn([...plan("p1", 1000, ["Ship", "Docs"], "Task plan rejected."), ...plan("p2", 2000, ["Ship"]), ...plan("p3", 3000, ["Docs"])]);
    expect(split.outcomes.healedIds).toEqual(new Set([stepOf(split.steps, "p1")]));
  });

  it("heals a failed follow-up by a later message to the same Agent and leaves it out of the count", () => {
    const { outcomes, groups: [g] } = turn([
      ...send("s1", 1000, { session_id: "worker-1", text: "Go", attachments: [3] }, "attachment 3: no such file"),
      ...send("s2", 2000, { session_id: "worker-1", text: "Go" }),
    ]);
    expect(outcomes.healedIds.size).toBe(1);
    expect(groupSummary(g, outcomes).heading).toBe("发送了 1 条协作消息");
  });
});

/** A finished stretch as a reloaded page has it: a compact range with nothing but the names of the tools it called. */
const called = (...names: string[]) => {
  const fold = mk("assistant", "fold", undefined, { id: "fold:names" });
  fold.fold = { items: names.length * 2, tools: names.length, thoughts: 0, through_seq: fold.seq, tool_names: names };
  return groupHeading(groups(blocks([user("u"), fold]))[0]);
};

describe("a stretch's row says what it did by kind, the same for every agent (Codex's \"Read files, ran commands\")", () => {
  it("names each kind once, in the order it first did it, and no file, command or step; the count is kept for the title", () => {
    const g = groups(blocks([user("u1", 0), ...tool("r1", "Read", 1000, undefined, { file_path: "/a.ts" }), ...tool("r2", "Read", 2000, undefined, { file_path: "/a.ts" }),
      ...tool("b", "Bash", 3000), ...tool("e", "Edit", 4000, undefined, { file_path: "/b.ts" }), say("a", "好。", 65_000)]))[0];
    expect(groupHeading(g)).toBe("查看了文件、运行了命令和修改了文件");
    expect(toolCalls(g)).toBe(4);
  });

  it("reads the same for each agent's tool names: Claude's, Codex's and Antigravity's", () => {
    const calls = (name: string, facets?: Item["facets"]) => {
      const [use, result] = tool(`${name}-call`, name, 1000, 1500, { command: "npm test" });
      return [facets ? { ...use, facets } : use, result];
    };
    const runs: [Item[], string][] = [
      [calls("Bash"), "运行了命令"],
      [calls("exec_command"), "运行了命令"],
      [calls("run_command", { tool: { kind: "execute", name: "run_command" } }), "运行了命令"],
      [calls("Glob", { tool: { kind: "search", name: "Glob" } }), "查看了文件"],
      [calls("view_file"), "查看了文件"],
      [calls("mcp__persona__agent_send", { tool: { kind: "mcp", name: "mcp__persona__agent_send", title: "Send the review", mcp: { server: "persona", tool: "agent_send" } } }), "给 Agent 发消息"], // no receipt says that it went
    ];
    for (const [run, did] of runs) {
      expect(groupHeading(groups(blocks([user("u1", 0), ...run], true))[0])).toBe(did);
      expect(groupHeading(groups(blocks([user("u1", 0), ...run, say("a", "好。", 2000)]))[0])).toBe(did);
    }
  });

  it("counts reading or stopping a background command as running commands, not as handing work to an agent", () => {
    const g = groups(blocks([user("u1", 0), ...tool("bg", "Bash", 1000, 1200, { command: "npm test", run_in_background: true }),
      ...tool("poll", "TaskOutput", 2000, 2100, { task_id: "bg1" }), ...tool("stop", "TaskStop", 3000, 3100, { task_id: "bg1" }),
      ...tool("e", "Edit", 4000, 4100, { file_path: "/b.ts" }), say("a", "好。", 5000)]))[0];
    expect(groupHeading(g)).toBe("运行了命令和修改了文件");
  });

  it("puts the kinds in the reader's language, the first word of the line capitalized", () => {
    expect(called("Read")).toBe("查看了文件");
    expect(called("WebSearch", "Agent", "TodoWrite", "Novel")).toBe("查了网页、交给了子 Agent 和更新了计划");
    // a Latin word keeps its space before the joiner's Chinese
    expect(called("Agent", "Bash")).toBe("交给了子 Agent 和运行了命令");
  });

  it("without tool calls: a background task's notice, that it thought, else Work details, live or not (never Working)", () => {
    const released = [user("u1", 0), say("a", "Waiting.", 500)];
    released.push(mk("system", "notice", 1000, { id: "n", text: "后台命令完成 · Release", task: { kind: "shell", status: "completed", title: "Release" } }), say("b", "Released.", 2000));
    expect(groupHeading(groups(blocks(released))[0])).toBe("后台命令完成 · Release");
    expect(groupHeading(groups(blocks([user("u1", 0), think("th", 1000), say("a", "好。", 2000)]))[0])).toBe("思考");
    expect(groupHeading(groups(blocks([user("u1", 0), think("th", 1000)], true))[0])).toBe("思考");
    expect(groupHeading({ kind: "group", id: "g", children: [], live: false })).toBe("工作过程");
    expect(groupHeading({ kind: "group", id: "g", children: [], live: true })).toBe("工作过程");
  });

  it("adds what a compact range did to the calls after it; a refused call did nothing, though it is counted", () => {
    const start = user("u");
    const compact = mk("assistant", "fold", undefined, { id: "fold:read" });
    compact.fold = { items: 4, tools: 2, thoughts: 0, through_seq: compact.seq,
      activity: { read_files: 1, edited_files: 0, read_paths: ["src/sample.ts"], latest: { kind: "read", tool: "Read" } } };
    const [read, readResult] = tool("same", "Read", 1000, undefined, { file_path: "./src/./sample.ts" });
    const [edit, editResult] = tool("new", "Edit", 2000, undefined, { file_path: "src/new.ts" });
    const active = groups(blocks([start, compact, read, readResult, edit, { ...editResult, outcome: { status: "denied" } }], true))[0];
    expect(groupHeading(active)).toBe("查看了文件");
    expect(toolCalls(active)).toBe(4);
    expect(groupHeading(groups(blocks([start, compact]))[0])).toBe("查看了文件");
    // a range ending in a command, or a thought, after calls it names no kind of
    const range = (latest?: string) => {
      const f = mk("assistant", "fold", undefined, { id: `fold:${latest}` });
      f.fold = { items: 3, tools: 2, thoughts: 1, through_seq: f.seq, activity: { read_files: 0, edited_files: 0, ...(latest ? { latest: { kind: latest } } : {}) } };
      return groupHeading(groups(blocks([start, f]))[0]);
    };
    expect(range("execute")).toBe("运行了命令");
    expect(range("thinking")).toBe("用了工具");
    expect(range()).toBe("用了工具");
    // the tools a range called, in the order first called, say it best, whatever its last step
    const named = mk("assistant", "fold", undefined, { id: "fold:named" });
    named.fold = { items: 6, tools: 4, thoughts: 0, through_seq: named.seq, tool_names: ["TodoWrite", "Read", "Bash", "Edit", "Read"],
      activity: { read_files: 1, edited_files: 1, latest: { kind: "read" } } };
    expect(groupHeading(groups(blocks([start, named]))[0])).toBe("更新了计划、查看了文件和运行了命令");
    // a list of names at its cap may leave later tools out: what the range edited and did last add to it
    const capped = mk("assistant", "fold", undefined, { id: "fold:capped" });
    capped.fold = { items: 40, tools: 30, thoughts: 0, through_seq: capped.seq,
      tool_names: Array.from({ length: 10 }, (_, i) => `mcp__playwright__browser_step_${i}`),
      activity: { read_files: 0, edited_files: 2, latest: { kind: "execute" } } };
    expect(groupHeading(groups(blocks([start, capped]))[0])).toBe("用了工具、修改了文件和运行了命令");
    // an older producer's range says nothing of what it did: the heading counts its calls
    const silent = mk("assistant", "fold", undefined, { id: "fold:silent" });
    silent.fold = { items: 2, tools: 2, thoughts: 0, through_seq: silent.seq };
    expect(groupHeading(groups(blocks([start, silent]))[0])).toBe("2 次工具调用");
    expect(groupHeading(groups(blocks([start, silent, read, readResult]))[0])).toBe("查看了文件");
    const thought = mk("assistant", "fold", undefined, { id: "fold:thought" });
    thought.fold = { items: 1, tools: 0, thoughts: 1, through_seq: thought.seq };
    expect(groupHeading(groups(blocks([start, thought]))[0])).toBe("思考");
  });

  it("includes nested work and does not count a repeated call", () => {
    const [read, result] = tool("read", "Read", 1000, undefined, { file_path: "src/example.ts" });
    const [inner] = groups(blocks([user("u"), read, result]));
    const parent: WorkGroupNode = { kind: "group", id: "outer", live: false, children: [inner, ...inner.children] };
    expect(toolCalls(parent)).toBe(1);
    expect(groupHeading(parent)).toBe("查看了文件");
  });
});

describe("what a stretch did with Persona's own tools", () => {
  const persona = (tool: string) => `mcp__persona__${tool}`;
  type Call = [tool: string, input?: Record<string, unknown>, outcome?: "failed" | "denied"];
  const stretch = (...calls: Call[]) => groups(blocks([user("u", 0), ...calls.flatMap(([name, input = {}, outcome], i) => {
    const [use, result] = tool(`p${i}`, name, (i + 1) * S, undefined, input);
    return [use, outcome ? { ...result, is_error: outcome === "failed", outcome: { status: outcome } } : result];
  }), say("a", "好。", MIN)]))[0];
  const read = (...calls: Call[]) => groupHeading(stretch(...calls));

  it("says the kind of work, the same while the page has the calls and once it has only their names", () => {
    const runs: [string[], string][] = [
      [["agent_read"], "看了 Agent 进展"],
      [["agents_list", "agent_read", "task_review"], "看了 Agent 进展和审了任务"],
      [["machine_exec", "knowledge_search", "knowledge_read"], "运行了命令和查了知识库"],
      [["decision_request"], "问了你"],
      [["machines_list", "report_to_supervisor"], "看了电脑和汇报了进展"],
    ];
    for (const [names, heading] of runs) {
      expect(read(...names.map((name): Call => [persona(name)]))).toBe(heading);
      expect(called(...names.map(persona))).toBe(heading);
    }
    expect(read(["Bash", { command: "ls" }], [persona("agent_read")])).toBe("运行了命令和看了 Agent 进展");
  });

  it("says one thing once: a look goes without saying beside what was done to it", () => {
    expect(read([persona("todo_get")], [persona("task_review")])).toBe("审了任务");
    expect(read([persona("knowledge_read")], [persona("knowledge_patch")])).toBe("更新了知识库");
    expect(read([persona("agents_list")], [persona("agent_archive"), {}])).toBe("整理了 Agent");
    expect(read([persona("todo_get")], [persona("agent_read")])).toBe("看了任务和看了 Agent 进展");
  });

  it("tells reading a setting from changing one by the call, and says neither of a name alone", () => {
    const settings = persona("persona_settings");
    expect(read([settings, { action: "get", key: "a.b" }])).toBe("看了设置");
    expect(read([settings, { action: "set", key: "a.b", value: 1, dry_run: true }])).toBe("看了设置");
    expect(read([settings, { action: "get", key: "a.b" }], [settings, { action: "set", key: "a.b", value: 1 }])).toBe("改了设置");
    expect(called(settings)).toBe("Persona 设置");
  });

  it("takes a call through persona_call for the tool it called", () => {
    const wrapped = (name: string, args: unknown): Call => [persona("persona_call"), { name, arguments: args }];
    expect(read(wrapped("todo_get", { id: "todo_1" }))).toBe("看了任务");
    expect(read(wrapped("persona_settings", JSON.stringify({ action: "set", key: "a.b" })))).toBe("改了设置");
  });

  it("says a tool without a kind of its own by its row's words, never that tools were used", () => {
    expect(read([persona("inbox_list")])).toBe("看收件箱");
    expect(read([persona("agent_read")], [persona("notify_user"), { message: "好了" }], [persona("notify_user"), { message: "又好了" }])).toBe("看了 Agent 进展 · 通知你");
    // a send without a receipt did not provably go
    expect(read([persona("agent_send"), { session_id: "s" }])).toBe("给 Agent 发消息");
  });

  it("does not tell of loading tools, run notes and resource locks: no step, and no stretch of nothing else", () => {
    const load: Call[] = [["ToolSearch", { query: "select:todo_get" }], [persona("persona_call"), { load: ["todo_get"] }]];
    const work = stretch(...load, [persona("todo_get")], [persona("schedule_state_set")]);
    expect([groupHeading(work), work.children.length]).toEqual(["看了任务", 1]);
    expect(stretch(...load)).toBeUndefined();
    const range = (...names: string[]) => {
      const fold = mk("assistant", "fold", undefined, { id: "fold:asides" });
      fold.fold = { items: names.length * 2, tools: names.length, thoughts: 0, through_seq: fold.seq, tool_names: names };
      return groups(blocks([user("u"), fold]))[0];
    };
    expect(range("ToolSearch", persona("lease_acquire"))).toBeUndefined();
    // a compact range names the wrapper alone: what was called through it nobody can say before it is opened
    expect(groupHeading(range("ToolSearch", persona("persona_call")))).toBe("2 次工具调用");
  });

  it("tells one of the machine's own steps that failed, in words that say so", () => {
    const failed: Call = ["ToolSearch", { query: "select:todo_get" }, "failed"];
    expect(read(failed)).toBe("没拿到要用的工具");
    expect(stretch(failed, [persona("todo_get")]).children).toHaveLength(2);
    expect(read(failed, [persona("todo_get")])).toBe("看了任务");
  });

  it("names three kinds of doing at the most, those there were most of, in the order they were first done, under the mark of the first", () => {
    const many = (name: string, n: number): Call[] => Array.from({ length: n }, () => [name]);
    const g = stretch(["WebFetch"], ...many("Read", 2), [persona("knowledge_search")], ...many("Bash", 4), ...many("Edit", 3));
    expect([groupHeading(g), groupSummary(g).lead]).toEqual(["查看了文件、运行了命令和修改了文件", "read"]);
    // what nothing was done of is never cut off from its end
    expect(read(["Read", {}, "denied"], ["Bash", {}, "denied"], ["Edit", {}, "denied"], ["WebFetch", {}, "denied"])).toMatch(/ · 未成功$/);
  });

  it("says what a stretch tried when none of it was done, and only what was done otherwise", () => {
    const failed: Call = [persona("task_review"), { todo_id: "todo_1", accept: "ok" }, "failed"];
    expect(read(failed)).toBe("审任务 · 未成功");
    expect(read(["Bash", { command: "rm -r build" }, "denied"])).toBe("运行 · 未成功");
    expect(read(failed, [persona("agent_read")])).toBe("看了 Agent 进展");
    expect(read(["Bash", { command: "npm test" }, "failed"])).toBe("运行了命令"); // a command that failed ran
    expect(groupSummary(stretch(failed)).lead).toBe("tasks_review"); // the mark its row has
  });

  it("a live line can name any call, a failed one too, but none of the machine's own", () => {
    const names = (...calls: Call[]) => namedCalls(stretch(...calls)).map((call) => call.use.tool_name);
    expect(names([persona("agent_read")], ["ToolSearch"], [persona("task_review"), {}, "failed"])).toEqual([persona("agent_read"), persona("task_review")]);
  });

  it("names the subagents that have a conversation of their own by their number", () => {
    const child = (sid: string) => ({ kind: "child_session" as const, id: `child:${sid}`, sid, seq: 1 });
    const said = (...steps: Step[]) => { const [g] = groups(workBlocks(steps, { live: false })); return [groupHeading(g), groupSummary(g).lead]; };
    expect(said(child("a"))).toEqual(["1 个子 Agent", "agent"]);
    const thought: Step = { kind: "thinking", id: "th", item: think("th") };
    expect(said(thought, child("a"), child("b"), child("c"))).toEqual(["3 个子 Agent", "agent"]);
    const [ran] = exchangeSteps(segments([user("u"), ...tool("t1")])[0]);
    expect(said(ran, child("a"), child("b"))).toEqual(["2 个子 Agent · 运行了命令", "run"]);
  });

  it("does not take a runtime's remark to its model for what a stretch did", () => {
    const remark = mk("system", "notice", 1000, { text: "The user changed a setting from A to B.", facets: { notice: { severity: "info" } } } as Partial<Item>);
    const fault = mk("system", "notice", 1000, { text: "The model is overloaded.", facets: { notice: { severity: "error" } } } as Partial<Item>);
    expect(groupHeading(groups(blocks([user("u", 0), remark, think("t", 2000), say("a", "好。", 3000)]))[0])).toBe("思考");
    expect(groupHeading(groups(blocks([user("u", 0), fault, say("a", "好。", 3000)]))[0])).toBe("The model is overloaded.");
  });
});

describe("a stretch whose only call ran a command, on an Agent's page", () => {
  const only = (...items: Item[]) => onlyCommand(groups(blocks([user("u", 0), ...items, say("a", "好。", MIN)]))[0]);
  const command = (id: string, line: string) => tool(id, "Bash", 1000, 10_000, { command: line });

  it("says that command by its name, with the time the call took; thoughts do not count", () => {
    expect(only(...command("t", "cd /w && npm test 2>&1 | tail"))).toEqual({ words: "npm test", ms: 9000 });
    expect(only(think("x", 500), ...command("t", "npm test"), think("y", 30_000))).toEqual({ words: "npm test", ms: 9000 });
    const [use, result] = command("t", "npm test");
    expect(only(use, { ...result, outcome: { status: "ok", duration_ms: 7400 } })).toEqual({ words: "npm test", ms: 7400 });
  });

  it("says that a refused one did not get done", () => {
    const [use, result] = command("t", "npm run deploy");
    expect(only(use, { ...result, outcome: { status: "denied" } })?.words).toBe("npm run deploy · 未成功");
  });

  it("leaves the line to the kinds of work with a second call of any kind, another tool, or a command without a name", () => {
    expect(only(...command("t", "npm test"), ...command("s", "git status"))).toBeUndefined();
    expect(only(...command("t", "npm test"), ...tool("r", "Read", 2000, 2100, { file_path: "/a.ts" }))).toBeUndefined();
    expect(only(...tool("r", "Read", 1000, 1100, { file_path: "/a.ts" }))).toBeUndefined();
    expect(only(...command("t", '"$BIN" check'))).toBeUndefined();
    expect(only(think("x", 500))).toBeUndefined();
  });

  it("says the same from a compact range, as the server really folds one", () => {
    const { input } = historySamples.find((sample) => sample.name === "items_folded_command")!;
    const fold = (input.items as unknown as Item[]).find(({ kind }) => kind === "fold")!;
    const command = { line: "cd example && npm test", duration_ms: 0 };
    expect(fold.fold).toMatchObject({ tools: 1, command });
    expect(only(fold)).toEqual({ words: "npm test", ms: 0 });
    expect(only({ ...fold, fold: { ...fold.fold!, command: { ...command, status: "denied" } } })?.words).toBe("npm test · 未成功");
    // an older server does not send it
    expect(only({ ...fold, fold: { ...fold.fold!, command: undefined } })).toBeUndefined();
  });
});

describe("a finished stretch's clock", () => {
  it("runs from the words before it to the words after it, where its live clock stopped", () => {
    const running = [user("u1", 0), ...tool("a", "Bash", 2 * S, 492 * S)];
    const [live] = groups(blocks(running, true));
    const [done] = groups(blocks([...running, say("done", "Done.", 497 * S)]));
    expect(done.ms).toBe(T0 + 497 * S - live.startedAt!);
    expect(workDuration(done.ms!)).toBe("8m 17s");
  });

  it("splits the exchange's time between its stretches, idle time before a wake not counted", () => {
    const items = [user("u1", 0), ...tool("t1", "Bash", 1000, 10 * S), say("a1", "Started.", 20 * S)];
    items.push(mk("system", "notice", 3600 * S, { id: "wake", text: "后台命令完成 · build", wake: true }), ...tool("t2", "Bash", 3600 * S, 3630 * S), say("a2", "Built.", 3640 * S));
    const b = blocks(items);
    expect(groups(b).map((g) => g.ms)).toEqual([20 * S, 40 * S]);
    expect(workTime(exchangeSteps(segments(items)[0]), iso(0)).ms).toBe(60 * S);
  });

  it("has none without times", () => {
    expect(groups(blocks([user("u1"), ...tool("t1", "Bash"), say("a", "好。")]))[0].ms).toBeUndefined();
  });
});

describe("the time an exchange worked, said once", () => {
  it("runs from your message to the latest end of any step, its answer included (#5119)", () => {
    const steps = (items: Item[]) => exchangeSteps(segments(items)[0]);
    const items = [user("u1", 0), ...tool("a", "Bash", 2 * S, 492 * S), say("done", "It was closed by the merge.", 497 * S)];
    expect(workTime(steps(items), iso(0))).toEqual({ ms: 497 * S, since: T0 });
    // a tool that ran 40 minutes is work, not a gap
    expect(workTime(steps([user("u1", 0), ...tool("long", "Bash", MIN, 41 * MIN), say("a", "构建好了。", 42 * MIN)]), iso(0)).ms).toBe(42 * MIN);
    // without your message it counts from its first step; parallel calls end at the latest result
    expect(workTime(steps([...tool("long", "Bash", 0, 40 * MIN), ...tool("short", "Bash", MIN, 2 * MIN)])).ms).toBe(40 * MIN);
  });

  it("the finished time is never shorter than the live clock showed", () => {
    const running = [user("u1", 0), ...tool("a", "Bash", 2 * S, 492 * S)];
    const [g] = groups(blocks(running, true));
    const shown = T0 + 497 * S - g.startedAt!;
    const done = workTime(exchangeSteps(segments([...running, say("done", "Done.", 497 * S)])[0]), iso(0)).ms!;
    expect(done).toBe(shown);
    expect(workDuration(done)).toBe("8m 17s");
  });

  it("idle time before a wake, or a gap of over 30 minutes, is not counted; a compaction is not work", () => {
    const steps = (items: Item[]) => exchangeSteps(segments(items)[0]);
    const woken = [user("u1", 0), ...tool("t1", "Bash", 1000, 10 * S), say("a1", "Started.", 20 * S)];
    woken.push(mk("system", "notice", 3600 * S, { id: "wake", text: "后台命令完成 · build", wake: true }), ...tool("t2", "Bash", 3600 * S, 3630 * S), say("a2", "Built.", 3640 * S));
    expect(workTime(steps(woken), iso(0)).ms).toBe(20 * S + 40 * S);
    expect(workTime(steps([user("u1", 0), ...tool("t1", "Read", MIN), say("n", "Earlier.", 2 * MIN), ...tool("t2", "Read", 50 * MIN), say("a", "好了。", 52 * MIN)]), iso(0)).ms).toBe(4 * MIN);
    const idle = mk("system", "notice", 3600 * S, { id: "idle", text: "上下文已压缩", compact: { trigger: "idle" } });
    expect(workTime(steps([user("u1", 0), ...tool("a", "Bash", 2 * S, 492 * S), say("done", "Done.", 497 * S), idle]), iso(0)).ms).toBe(497 * S);
  });
});

describe("plans", () => {
  it("draws one plan card at the first update and keeps its tool rows out of the summary", () => {
    const plan = (id: string, ms: number, titles: string[]) => mk("assistant", "notice", ms, {
      id, facets: { plan: { mode: "replace", entries: titles.map((title, i) => ({ title, status: ["completed", "in_progress", "pending"][i] })) } },
    });
    const items = [user("u1", 0), plan("p1", 1000, ["Read"]), ...tool("t", "Bash", 2000), plan("p2", 3000, ["Read", "Edit", "Test"])];
    const steps = exchangeSteps(segments(items)[0]);
    const card = agentPlanCard(steps);
    expect(card?.id).toBe("p1#0");
    expect(shape(workBlocks(steps, { live: false, agentPlan: card?.id }))).toEqual(["p1", ["t"]]);
    expect(planProgress(card!.todos)).toEqual({ done: 1, total: 3, current: "Edit", step: 2, allDone: false });
  });
});

describe("durations", () => {
  it("formats durations like cindy's formatSessionDuration: short units under an hour, the language's from one", () => {
    expect(workDuration(0)).toBe("1s");
    expect(workDuration(Number.NaN)).toBe("1s");
    expect(workDuration(6062)).toBe("6s");
    expect(workDuration(59_499)).toBe("59s");
    expect(workDuration(65_000)).toBe("1m 5s");
    expect(workDuration(120_000)).toBe("2m");
    expect(workDuration(3_599_000)).toBe("59m 59s");
    expect(workDuration(3_600_000)).toBe("1 小时 0 分");
    expect(workDuration(3_900_000)).toBe("1 小时 5 分");
    expect(workDuration(93_900_000)).toBe("1 天 2 小时 5 分");
    expect(workDuration(86_400_000)).toBe("1 天 0 小时 0 分");
  });

  it("with its options reads from 0s, the seconds always kept under an hour", () => {
    const read = (ms: number) => workDuration(ms, { minimumSeconds: 0, alwaysShowRemainder: true });
    expect([0, 59_000, 60_000, 65_000, 3_600_000].map(read)).toEqual(["0s", "59s", "1m 0s", "1m 5s", "1 小时 0 分"]);
  });
});

describe("planProgress", () => {
  it("names the next pending step when none is in progress, the same one step points at", () => {
    const p = planProgress([
      { content: "A", status: "completed" },
      { content: "B", status: "pending" },
      { content: "C", status: "pending" },
    ]);
    expect(p).toMatchObject({ done: 1, total: 3, step: 2, current: "B", allDone: false });
  });
  it("names the one in progress, else the last when all are done", () => {
    expect(planProgress([{ content: "A", status: "completed" }, { content: "B", status: "in_progress" }]).current).toBe("B");
    expect(planProgress([{ content: "A", status: "completed" }, { content: "B", status: "completed" }])).toMatchObject({ current: "B", step: 2, allDone: true });
  });
});

describe("groupsHolding (#2719: a background task's notice → the call that started it)", () => {
  const items = () => [
    user("u1", 0),
    think("th", 1000),
    ...tool("grep", "Grep", 2000, 2500, { pattern: "x" }),
    ...tool("bg", "Bash", 3000, 3500, { command: "npm test", run_in_background: true }, "Command running in background with ID: b1"),
    ...tool("read", "Read", 4000, 4500, { file_path: "/a.ts" }),
    say("a", "测试在后台跑，跑完我再看。", 5000),
  ];

  it("names the groups to open, outer first, down to the call", () => {
    const b = blocks(items());
    const path = groupsHolding(b, "tu-bg");
    expect(path).not.toBeNull();
    expect(path!.length).toBeGreaterThan(0);
    // every id on the path is a group, each one inside the one before it
    let level: WorkNode[] = b;
    for (const id of path!) {
      const g = groups(level).find((x) => x.id === id);
      expect(g, id).toBeTruthy();
      level = g!.children;
    }
    expect(level.some((n) => n.kind === "step" && n.step.kind === "tool" && n.step.use.tool_use_id === "tu-bg")).toBe(true);
  });

  it("is empty for a call left in the open, null for one not there", () => {
    const b = blocks([user("u1", 0), ...tool("bg", "Bash", 1000, 1500, { command: "npm test" }), say("a", "好了", 2000)], true);
    const open = b.find((n) => n.kind === "step" && n.step.kind === "tool");
    if (open) expect(groupsHolding(b, "tu-bg")).toEqual([]);
    expect(groupsHolding(blocks(items()), "tu-nope")).toBeNull();
    expect(groupsHolding([], "tu-bg")).toBeNull();
  });

  it("looks in the open timeline's inner groups too", () => {
    const g = (id: string, children: WorkNode[]): WorkGroupNode => ({ kind: "group", id, children, live: false });
    const step = blocks(items()).flatMap(function all(n): WorkNode[] { return n.kind === "group" ? n.children.flatMap(all) : [n]; })
      .find((n) => n.kind === "step" && n.step.kind === "tool" && n.step.use.tool_use_id === "tu-bg")!;
    const tree = [g("outer", [g("inner-1", []), g("inner-2", [step])])];
    expect(groupsHolding(tree, "tu-bg")).toEqual(["outer", "inner-2"]);
  });
});

// #3434: a Workflow call is its run's card, not a row; it stays in the stretch it ran in
describe("workflow calls", () => {
  it("is not an ordinary row, and stays in its stretch, live or completed", () => {
    const items = [user("u1", 0), ...tool("grep", "Grep", 1000, 2000, { pattern: "x" }), ...tool("wf", "Workflow", 3000, 3000, { name: "parity-audit" }, "Workflow launched in background"), say("ans", "Started it in the background.", 4000)];
    const [seg] = segments(items);
    const steps = exchangeSteps(seg);
    const wf = steps.find((s) => s.kind === "tool" && s.use.tool_name === "Workflow")!;
    const workflowCalls = { known: new Set(["tu-wf"]) };
    expect(presentWorkStep(wf, { workflowCalls })).toEqual({ kind: "workflow", step: wf });
    expect(presentWorkStep(wf, {})).toEqual({ kind: "action", step: wf });
    expect(presentWorkStep(wf, { workflowCalls, trace: true })).toEqual({ kind: "action", step: wf });
    for (const live of [true, false]) expect(shape(workBlocks(steps, { live, turnStart: seg.user?.ts }))).toEqual([["grep", "wf"], "ans"]);
  });
});


describe("workLineStyle (#1614)", () => {
  it("a Persona conversation is assistant style and an Agent's is not", () => {
    expect(workLineStyle(true)).toBe("assistant");
    expect(workLineStyle(false)).toBe("agents");
  });
});

describe("shareNodes", () => {
  const turn = (...calls: string[]) => [mk("user", "text", 0, { id: "ask", text: "Go" }), mk("assistant", "text", 1, { id: "plan", text: "Reading first." }), ...calls.flatMap((id, i) => tool(id, "Bash", 2 + i))];

  it("keeps the nodes that say the same and, in the stretch that grew, the steps it had", () => {
    const items = [...turn("a"), mk("assistant", "text", 3, { id: "found", text: "Found it." }), ...tool("b", "Bash", 4)];
    const first = blocks(items, true);
    const next = blocks([...items, ...tool("c", "Bash", 5)], true);
    const shared = shareNodes(first, next);
    expect(shared).toEqual(next);
    expect(shared.map((node, i) => node === first[i])).toEqual([true, true, true, false]);
    const [was, now] = [first[3], shared[3]] as WorkGroupNode[];
    expect(now.children[0]).toBe(was.children[0]);
    expect(now.children).toHaveLength(2);
  });

  it("takes a stretch that ended as new, though its steps are the same", () => {
    const items = turn("a");
    const live = blocks(items, true);
    const done = shareNodes(live, blocks(items, false));
    expect((done.at(-1) as WorkGroupNode).live).toBe(false);
    expect(done.at(-1)).not.toBe(live.at(-1));
  });
});

describe("a tool call's own elapsed time (#8163)", () => {
  const stepOf = (startAt?: number, endAt?: number): ToolStep => {
    const use = mk("assistant", "tool_use", startAt, { id: "c1", tool_name: "Bash", tool_use_id: "tu-c1", tool_input: { command: "npm test" } });
    const result = endAt !== undefined ? mk("user", "tool_result", endAt, { id: "c1-r", tool_use_id: "tu-c1", text: "ok" }) : undefined;
    return { kind: "tool", id: use.id, use, ...(result ? { result } : {}), images: [] };
  };

  it("measures the span purely from the call and result timestamps", () => {
    expect(toolDurationMs(stepOf(1000, 5000))).toBe(4000);
    expect(toolDurationLabel(stepOf(1000, 5000))).toBeNull();
    expect(toolDurationLabel(stepOf(0, 29_999))).toBeNull();
    expect(toolDurationLabel(stepOf(0, 30_000))).toBe("30s");
    expect(toolDurationLabel(stepOf(0, 252_000))).toBe("4m 12s");
    // the same formatter as the group total, including its rounding to whole seconds
    expect(toolDurationLabel(stepOf(0, 65_400))).toBe("1m 5s");
  });

  it("omits a sub-second span and a call without a reliable end", () => {
    expect(toolDurationMs(stepOf(1000, 1400))).toBe(400);
    expect(toolDurationLabel(stepOf(1000, 1400))).toBeNull();
    expect(toolDurationMs(stepOf(1000))).toBeNull();
    expect(toolDurationLabel(stepOf(1000))).toBeNull();
  });

  it("treats an inverted or unparseable pair as no duration, never as a guessed span", () => {
    expect(toolDurationMs(stepOf(5000, 1000))).toBeNull();
    expect(toolDurationLabel(stepOf(5000, 1000))).toBeNull();
    const noStart = stepOf(undefined, 5000);
    expect(toolDurationMs(noStart)).toBeNull();
    expect(toolDurationLabel(noStart)).toBeNull();
  });
});

describe("a heading names what was handed over", () => {
  const plan = (...titles: string[]) => [
    mk("assistant", "tool_use", 1000, { id: "p", tool_name: "mcp__persona__task_plan", tool_use_id: "tu-p", tool_input: { tasks: titles.map((title) => ({ title, prompt: "P" })) } }),
    mk("user", "tool_result", 1500, { id: "p-r", tool_use_id: "tu-p", text: "Queued", work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_1", count: titles.length, todo_ids: titles.map((_, i) => `todo_${i}`) } }),
  ];
  const heading = (items: Item[]) => groupHeading(groups(blocks([user("u1", 0), ...items, say("done", "好。", 9000)]))[0]);

  it("one dispatch, three, and more than three", () => {
    expect(heading(plan("Fix export"))).toBe("派发 · Fix export");
    expect(heading(plan("A", "B", "C"))).toBe("派发 3 项 · A、B、C");
    expect(heading(plan("A", "B", "C", "D", "E"))).toBe("派发 5 项 · A、B、C +2");
  });

  it("a subagent by its name, and a failed one of three on the closed heading", () => {
    const call = (id: string, at: number, failed = false) => tool(id, "Agent", at, at + 100, { description: `Task ${id}`, prompt: "p" })
      .map((item) => (failed && item.kind === "tool_result" ? { ...item, is_error: true } : item));
    expect(heading(call("a", 1000))).toBe("子 Agent · Task a");
    const items = [user("u1", 0), ...call("a", 1000), ...call("b", 2000, true), ...call("c", 3000), say("done", "好。", 9000)];
    const steps = segments(items).flatMap((seg) => exchangeSteps(seg));
    const summary = groupSummary(groups(blocks(items))[0], undefined, failedSubagentSteps(steps, [], new Map()));
    expect(summary.heading).toBe("3 个子 Agent · 1 失败");
    expect(summary).toMatchObject({ lead: "warning", unresolvedFailures: 1 });
  });
});
