import { describe, expect, it } from "vitest";
import { retryable } from "./api-errors";
import { lineItemIds, lineOfItem } from "./chat-search";
import { mergeInto } from "./feed";
import { displayLines } from "./feed-lines";
import type { FeedItem, TaskPlan } from "./feed";
import { transcriptItems } from "./item-upserts";
import { projectTasks, subagentFor } from "./tasks";
import { chatLines, presentChat, presentSegments } from "./chat-lines";
import { mergeItems } from "./transcript-items";
import { segments } from "./turn-segments";
import type { ChatLine, Step } from "./timeline-types";
import type { Item } from "./types";
import { dispatchedTodoId, processCardAction, workReceipt } from "./work-actions";

const at = "2026-11-20T09:00:00Z";
const input = (seq: number): Item => ({ id: `input-${seq}`, seq, ts: at, kind: "text", role: "user", text: "Go ahead" });
const answer = (seq: number): Item => ({ id: `answer-${seq}`, seq, kind: "text", role: "assistant", text: "Done." });
const call = (seq: number, id: string, name = "task_plan"): Item => ({
  id: `use-${id}`, seq, kind: "tool_use", role: "assistant", tool_name: name, tool_use_id: id,
});
const result = (seq: number, id: string, text?: string): Item => ({
  id: `result-${id}`, seq, kind: "tool_result", role: "user", tool_use_id: id, text,
});
const planResult = (seq: number, id: string, plan_id: string, todo_ids: string[], count = todo_ids.length): Item => ({
  ...result(seq, id), work_receipt: { v: 1, tool: "task_plan", plan_id, todo_ids, count },
});
const notice = (seq: number, code: string, text?: string, error?: string): Item => ({
  id: `notice-${seq}`, seq, kind: "notice", role: "system", text,
  facets: { notice: { code, severity: "error", ...(error ? { args: { error } } : {}) } },
});
const planFeed = (ref: string, after_seq: number, todo: string): FeedItem => {
  const plan: TaskPlan = { id: ref, conversation: "chat", state: "started", tasks: [{ title: "Review", prompt: "", machine: "box", cwd: "/", todo_id: todo }] };
  return { id: `feed-${ref}`, ref, kind: "plan", at, conversation: plan.conversation, after_seq, body: { plan } };
};
const steps = (lines: ChatLine[]): Step[] => lines.flatMap((line) => line.kind === "segment"
  ? line.seg.steps : line.kind === "supervision" ? steps(line.lines) : []);
const work = (lines: ChatLine[], feed: FeedItem[]) =>
  steps(displayLines(lines, feed).flatMap((row) => row.kind === "chat" ? [row.line] : []));

describe("timeline receipts", () => {
  it("binds repeated plan calls by receipt identity across exchanges and arrival orders", () => {
    const first = planFeed("plan_a", 4, "todo_a"), second = planFeed("plan_b", 2, "todo_b");
    const history = [input(1), call(2, "a"), input(3), call(4, "b"),
      planResult(5, "b", "plan_b", ["todo_b"]), planResult(6, "a", "plan_a", ["todo_a"])];
    let items = mergeItems([], transcriptItems(history.slice(0, 4)));
    let projection = presentChat(items, { role: "assistant" });
    // The feed can be present before any native receipt, including a retransmit.
    expect(work(projection.lines, [first, first, second]).filter((step) => step.kind === "work_feed")).toHaveLength(2);
    items = mergeItems(items, transcriptItems([history[5]]));
    projection = presentChat(items, { role: "assistant" }, projection);
    items = mergeItems(items, transcriptItems([history[4]]));
    projection = presentChat(items, { role: "assistant" }, projection);

    const live = work(projection.lines, [first, first, second]);
    const full = work(chatLines(transcriptItems(history), { role: "assistant" }), [second, first]);
    expect(live).toEqual(full);
    expect(live.map((step) => [step.id, step.kind === "tool" && step.workFeed?.ref])).toEqual([
      ["use-a", first.ref], ["use-b", second.ref],
    ]);
  });

  it("keeps an unidentifiable plan in the feed and retains a missing-ID tool result as unbound", () => {
    const feed = planFeed("plan_only", 2, "todo_new");
    const unbound = { ...result(3, "broken", "Plan plan_only recorded."), tool_use_id: undefined };
    const projected = work(chatLines([input(1), call(2, "a"), unbound], { role: "assistant" }), [feed]);
    expect(projected).toMatchObject([
      { kind: "tool", id: "use-a" }, { kind: "work_feed", feed }, { kind: "tool_result", id: unbound.id, item: unbound },
    ]);
    expect(projected[0]).not.toHaveProperty("workFeed");
    expect(projected[0]).toMatchObject({ result: undefined });
  });

  it("preserves a published feed anchor through duplicates from a reader without the field", () => {
    const anchored = planFeed("plan_a", 7, "todo_a");
    const { after_seq: _, ...older } = anchored;
    expect(mergeInto([], [older, anchored, older])).toEqual([anchored]);
    expect(mergeInto([anchored], [older])).toEqual([anchored]);
  });

  it("keeps receipts with an ambiguous legacy to-do separate across repeated calls", () => {
    const feed = planFeed("plan_reused", 4, "todo_reused");
    const legacy = "Queued 1 task for dispatch:\n- Review → todo todo_reused on box";
    const items = [input(1), call(2, "a"), result(3, "a", legacy), call(4, "b"), result(5, "b", legacy)];
    expect(work(chatLines(items, { role: "assistant" }), [feed]).map((step) => step.kind === "tool" ? step.workFeed : step.kind)).toEqual([
      undefined, undefined, "work_feed",
    ]);
  });

  it("keeps a feed with another plan ID separate even when the plan contains the same to-do", () => {
    const feed = planFeed("plan_other", 2, "todo_shared");
    const output = planResult(3, "a", "plan_returned", ["todo_shared"], 2);
    const projected = work(chatLines([input(1), call(2, "a"), output], { role: "assistant" }), [feed]);
    expect(projected).toMatchObject([{ kind: "tool", id: "use-a" }, { kind: "work_feed", feed }]);
    expect(projected[0]).not.toHaveProperty("workFeed");
    expect(processCardAction(projected[0])).toEqual({ kind: "dispatch", count: 2 });
  });

  it("keeps a plan feed separate when distinct tool calls claim the same plan ID", () => {
    const feed = planFeed("plan_shared", 4, "todo_a");
    const items = [input(1), call(2, "a"), planResult(3, "a", "plan_shared", ["todo_a"]),
      call(4, "b"), planResult(5, "b", "plan_shared", ["todo_a"])];
    expect(work(chatLines(items, { role: "assistant" }), [feed, feed]).map((step) => step.kind === "tool" ? step.workFeed : step.kind))
      .toEqual([undefined, undefined, "work_feed"]);
  });

  it("uses typed call references within their own history segment", () => {
    const a = call(2, "shared", "agent_send");
    const b = { ...call(4, "segment:next:shared", "agent_send"), id: "segment:next:use-shared" };
    const typed = (seq: number, id: string) => ({
      ...result(seq, id), id, tool_use_id: undefined, facets: { parent_id: "shared" },
    });
    const earlier = typed(3, "result-first"), later = typed(5, "segment:next:result-second");
    expect(steps(chatLines([input(1), a, earlier, input(3), b, later], { role: "assistant" }))).toMatchObject([
      { id: a.id, result: earlier }, { id: b.id, result: later },
    ]);
  });

  it("uses the native turn when two calls reuse an ID and leaves ambiguous receipts unbound", () => {
    const a: Item = { ...call(2, "shared"), id: "use-a", facets: { turn_id: "turn-a" } };
    const b: Item = { ...call(4, "shared"), id: "use-b", facets: { turn_id: "turn-b" } };
    const linked: Item = { ...result(5, "shared"), facets: { turn_id: "turn-a" } };
    const unbound: Item = { ...result(6, "shared"), id: "unbound" };
    expect(steps(chatLines([input(1), a, input(3), b, linked, unbound], { role: "assistant" }))).toMatchObject([
      { id: a.id, result: linked }, { id: b.id, result: undefined },
      { kind: "tool_result", id: unbound.id, item: unbound },
    ]);
  });

  it("moves a paged result to its original call and moves its navigation target with it", () => {
    const earlier = { ...call(2, "shared", "Bash"), facets: { turn_id: "native-turn" } };
    const original = { ...earlier, id: "segment:next:use#0", seq: 5 };
    const output = { ...result(8, "shared", "The command finished."), id: "segment:next:out#0", facets: earlier.facets };
    const partial = [input(1), earlier, answer(3), input(7), output];
    const before = presentChat(partial, { role: "assistant" });
    expect(steps(before.lines)).toMatchObject([
      { id: earlier.id, result: undefined },
      { kind: "tool_result", id: output.id, item: output },
    ]);
    expect(lineOfItem(before.lines, partial, output.id)).toBe("seg:input-7");

    const loaded = mergeItems(partial, [input(4), original, answer(6)]);
    const after = presentChat(loaded, { role: "assistant" }, before);
    expect(after.lines).toEqual(chatLines(loaded, { role: "assistant" }));
    expect(presentSegments(loaded, presentSegments(partial)).segments).toEqual(segments(loaded));
    expect(steps(after.lines)).toMatchObject([{ id: earlier.id, result: undefined }, { id: original.id, result: output }]);
    expect(after.lines.flatMap(lineItemIds).filter((id) => id === output.id)).toEqual([output.id]);
    expect(lineOfItem(after.lines, loaded, output.id)).toBe("seg:input-4");
  });

  it("reprojects an earlier exchange on append when the receipt uses an unqualified native ID", () => {
    const original = { ...call(2, "segment:next:shared", "Bash"), id: "segment:next:use#0" };
    const output = { ...result(5, "shared", "Done"), id: "segment:next:out#0" };
    const initial = [input(1), original, answer(3), input(4)];
    const appended = [...initial, output];
    const before = presentChat(initial, { role: "assistant" });
    const priorSegments = presentSegments(initial);
    expect(before.checkpoint).toBeDefined();
    expect(priorSegments.checkpoint).toBeDefined();
    const after = presentChat(appended, { role: "assistant" }, before);
    expect(after.lines).toEqual(chatLines(appended, { role: "assistant" }));
    expect(presentSegments(appended, priorSegments).segments).toEqual(segments(appended));
    expect(steps(after.lines)).toMatchObject([{ id: original.id, result: output }]);
  });

  it("prefers the exact parent item and leaves an ambiguous native turn reference unbound", () => {
    const first = { ...call(2, "shared"), id: "first#0", facets: { turn_id: "same" } };
    const second = { ...first, id: "second#0", seq: 3 };
    const typed = { ...result(4, "shared"), facets: { parent_id: first.id, turn_id: "same" } };
    const ambiguous = { ...result(5, "shared"), id: "ambiguous#0", facets: { turn_id: "same" } };
    expect(steps(chatLines([input(1), first, second, typed, ambiguous], { role: "assistant" }))).toMatchObject([
      { id: first.id, result: typed }, { id: second.id, result: undefined },
      { kind: "tool_result", id: ambiguous.id, item: ambiguous },
    ]);
  });

  it("does not attach a result to a known different native turn when its own call is outside the page", () => {
    const other = { ...call(2, "shared"), id: "other#0", facets: { turn_id: "other-turn" } };
    const output = { ...result(5, "shared"), facets: { turn_id: "original-turn" }, usage: [{ id: "agent:one", out: 7 }] };
    const lines = chatLines([input(1), other, input(3), output], { role: "assistant" });
    expect(steps(lines)).toMatchObject([
      { id: other.id, result: undefined }, { kind: "tool_result", id: output.id, item: output },
    ]);
    expect(lines[0]).not.toHaveProperty("seg.usage");
    expect(lines[1]).toMatchObject({ seg: { usage: { entries: [{ id: "agent:one", out: 7 }] } } });
    const legacy = { ...other, facets: undefined };
    expect(steps(chatLines([input(3), legacy, output], { role: "assistant" }))).toMatchObject([{ id: legacy.id, result: output }]);
  });

  it("projects a late task report with only a typed parent in history and on append", () => {
    const launch = call(2, "child", "Agent");
    const before = [input(1), launch, input(3)];
    const done: Item = { ...result(4, "child", "Review complete."), tool_use_id: undefined, facets: { parent_id: "child" } };
    const items = [...before, done];
    const full = projectTasks(items);
    expect(projectTasks(items, projectTasks(before)).index).toEqual(full.index);
    expect(full.index.reports.get("child")).toEqual([done]);
  });

  it("associates reports by the paired public address and keeps ambiguous native reports separate", () => {
    const spawn = (seq: number, id: string): Item => ({ ...call(seq, id, "Agent"),
      facets: { subagent: { id: "shared", relation: "spawn", session_id: id } } });
    const receipt = { ...result(3, "initial"), facets: { subagent: { id: "shared", relation: "result", session_id: "confirmed" } } };
    const before = [input(1), spawn(2, "initial"), receipt, spawn(4, "other"), answer(5), input(6)];
    const done = { ...notice(7, "task_update", "Done"), id: "segment:next:report",
      facets: { subagent: { id: "different", relation: "result", session_id: "confirmed" } } };
    const ambiguous = { ...notice(8, "task_update", "Finished"), facets: { subagent: { id: "shared", relation: "result" } } };
    const items = [...before, done, ambiguous];
    const opts = { role: "agent" as const };
    const full = chatLines(items, opts);
    expect(presentChat(items, opts, presentChat(before, opts)).lines).toEqual(full);
    const associated = steps(full);
    expect(associated).toMatchObject([
      { id: "use-initial", child: { sid: "confirmed" }, result: done },
      { id: "use-other", child: { sid: "other" }, result: undefined },
      { id: ambiguous.id, result: ambiguous },
    ]);
    const [first] = associated;
    const children = [{ id: "shared", session_id: "other" }, { id: "different", session_id: "confirmed" }];
    expect(first.kind === "tool" && subagentFor(children, first)).toBe(children[1]);
    const index = projectTasks(items).index;
    expect(index.calls.get(done.id)).toBe("initial");
    expect(index.calls.has(ambiguous.id)).toBe(false);
  });

  it("keeps reports with the launch when another call messages the same child", () => {
    const facet = (relation: string) => ({ subagent: { id: "native", session_id: "helper", relation } });
    const launch = { ...call(2, "launch", "Agent"), facets: facet("spawn") };
    const follow = { ...call(3, "follow", "send_input"), facets: facet("message_to") };
    const ack = { ...result(4, "follow"), facets: facet("result") };
    const done = { ...notice(5, "task_update", "Done"), facets: facet("result") };
    const items = [input(1), launch, follow, ack, done];
    expect(steps(chatLines(items, { role: "agent" }))).toMatchObject([
      { id: launch.id, result: done }, { id: follow.id, result: ack },
    ]);
    expect(projectTasks(items).index.calls.get(done.id)).toBe("launch");
  });

  it("keeps repeated local calls, metadata and reports with their own segments", () => {
    const pair = (segment: string, seq: number) => [
      { ...call(seq, "local", "Agent"), id: `segment:${segment}:use`, facets: { subagent: { id: "same", relation: "spawn" } } },
      { ...notice(seq + 1, "task_update"), id: `segment:${segment}:done`,
        facets: { subagent: { id: "same", relation: "result", summary: segment } } },
    ];
    const items = [input(1), ...pair("a", 2), ...pair("b", 4)];
    const reports = projectTasks(items).index.reports;
    const agents = ["a", "b"].map((s) => ({ id: "same", session_id: s, tool_use_id: `segment:${s}:local` }));
    const shown = steps(chatLines(items, { role: "agent" }));
    expect(shown.map((step) => step.kind === "tool" && subagentFor(agents, step))).toEqual(agents);
    expect(reports.get("segment:a:local")).toEqual([items[2]]);
    expect(reports.get("segment:b:local")).toEqual([items[4]]);
  });

  it("joins a typed report to a legacy launch receipt within its segment", () => {
    const launch = call(2, "agent", "Agent");
    const receipt = result(3, "agent", "Async agent launched.\nagentId: helper");
    const report: Item = { ...notice(4, "task_update"), task: { kind: "agent", status: "completed", detail: "Done" },
      facets: { subagent: { id: "helper", relation: "result", summary: "Done" } } };
    const before = [input(1), launch, receipt, answer(4), input(5)];
    const items = [...before, { ...report, seq: 6 }];
    const opts = { role: "agent" as const };
    const full = chatLines(items, opts);
    expect(presentChat(items, opts, presentChat(before, opts)).lines).toEqual(full);
    expect(projectTasks(items).index.reports.get("agent")).toEqual([items.at(-1)]);
    expect(steps(full)).toMatchObject([{ id: launch.id, result: items.at(-1) }]);
  });

  it("keeps a JSON agent_id launch and its late report together across a checkpoint", () => {
    const launch = { ...call(2, "launch", "spawn_agent"), id: "segment:first:launch" };
    const receipt = { ...result(3, "launch", '{"agent_id":"helper"}'), id: "segment:first:receipt" };
    const before = [input(1), launch, receipt, answer(4), input(5)];
    const report: Item = { ...notice(6, "task_update"), id: "segment:first:done",
      facets: { subagent: { id: "helper", relation: "result", summary: "Done" } } };
    const opts = { role: "agent" as const };
    const prior = presentChat(before, opts);
    const raw = presentSegments(before);
    expect(prior.checkpoint).toBeDefined();
    expect(raw.checkpoint).toBeDefined();
    const unrelated = [...before, { ...report, id: "segment:other:done" }];
    expect(presentChat(unrelated, opts, prior).lines[0]).toBe(prior.lines[0]);
    const items = [...before, report];
    const full = chatLines(items, opts);
    expect(presentChat(items, opts, prior).lines).toEqual(full);
    expect(presentSegments(items, raw).segments).toEqual(segments(items));
    expect(steps(full)).toMatchObject([{ id: launch.id, result: report }]);
  });

  it("keeps a late typed subagent result on its launch after a cached exchange", () => {
    const launch: Item = { ...call(2, "agent", "spawn_agent"), facets: { subagent: { id: "child", relation: "spawn" } } };
    const before = mergeItems([], [input(1), launch, result(3, "agent", "Started"), answer(4), input(5)]);
    const previous = presentChat(before, { role: "assistant" });
    const done: Item = { ...notice(6, "task_update"), text: "Agent report", facets: { subagent: { id: "child", relation: "result", status: "completed" } } };
    const items = mergeItems(before, transcriptItems([done]));
    const full = chatLines(items, { role: "assistant" });
    expect(presentChat(items, { role: "assistant" }, previous).lines).toEqual(full);
    expect(steps(full)).toMatchObject([{ kind: "tool", id: launch.id, result: done }]);
  });
});

describe("timeline failures", () => {
  it("uses typed API notices and leaves typed retries and unrelated notices out of error cards", () => {
    const raw = "401 authentication_error";
    const terminal = notice(4, "api_error", "Connection reset (try again)", raw);
    const lines = chatLines([input(1), notice(2, "retrying", "API Error: 503 temporary"), notice(3, "runtime_error", "API Error: 500"),
      terminal], { role: "assistant" });
    const errors = lines.filter((line) => line.kind === "apiError");
    expect(errors).toMatchObject([{ item: terminal, info: { status: 401, raw, transient: false } }]);
    expect(retryable(errors[0].info)).toBe(false);
  });

  it("does not turn a Claude stream error into a terminal error card before the final result", () => {
    const error = notice(2, "api_error", "API Error: 503 temporary");
    error.facets = { ...error.facets, native: { agent: "claude", type: "stream_event.error" } };
    expect(chatLines([input(1), error, answer(3)], { role: "assistant" }).filter((line) => line.kind === "apiError")).toEqual([]);
  });

  it("uses terminal tool status before an obsolete is_error flag", () => {
    const use = call(1, "plan");
    const asStep = (item: Item): Step => ({ id: use.id, kind: "tool", use, result: item, images: [] });
    const failed = { ...result(2, "plan"), facets: { tool: { kind: "task", name: "task_plan", status: "denied" } } };
    expect(processCardAction(asStep(failed))).toEqual({ kind: "dispatch_failed", count: 1 });
    expect(processCardAction(asStep({ ...failed, outcome: { status: "ok" }, is_error: true }))).toEqual({ kind: "dispatch", count: 1 });
  });
});

describe("structured dispatch results", () => {
  const sent = { v: 1, tool: "agent_send", delivery: "accepted", machine_id: "box", session_id: "worker", input_id: "i1", todo_id: "todo_abcd" };
  const oldProse = 'Sent. It is now your task todo_abcd ("Task").';
  const sendResult = (seq: number, id: string, text = oldProse): Item => ({ ...result(seq, id, text), work_receipt: sent });
  const task: FeedItem = { kind: "task", conversation: "chat", id: "assigned", ref: sent.todo_id, at, after_seq: 2 };

  it("binds a Claude plan result with bare JSON display text to its dispatch and to-dos", () => {
    const planId = "plan_claude";
    const plan = planFeed(planId, 2, "todo_claude");
    const done = planResult(3, "native-plan", planId, ["todo_claude"], 2);
    done.text = JSON.stringify({ persona_work_receipt: done.work_receipt });
    const rows = chatLines([input(1), call(2, "native-plan", "mcp__persona__task_plan"), done], { role: "assistant" });
    const [step] = steps(rows);
    if (step.kind !== "tool") throw new Error("missing plan step");
    expect(workReceipt(step)).toEqual({ kind: "plan", plan: planId, todos: ["todo_claude"], count: 2 });
    expect(processCardAction(step)).toEqual({ kind: "dispatch", count: 2 });
    expect(work(rows, [plan])).toMatchObject([{ id: "use-native-plan", workFeed: { ref: planId } }]);
  });

  it("binds the returned entity ID regardless of prose, order or duplicate feed delivery", () => {
    const plan = planFeed("plan_new", 2, "todo_new");
    const rows = chatLines([input(1), call(2, "p"), call(3, "a", "agent_send"),
      sendResult(4, "a", 'Sent. It is now your task todo_ffff ("Other").'),
      { ...planResult(5, "p", "plan_new", ["todo_new"], 2), text: "Plan plan_other recorded." }], { role: "assistant" });
    const projected = work(rows, [task, plan, task]);
    expect(projected).toMatchObject([
      { id: "use-p", workFeed: { ref: "plan_new" } },
      { id: "use-a", kind: "tool" },
    ]);
    const send = projected[1];
    if (send.kind !== "tool") throw new Error("missing task send");
    expect(dispatchedTodoId(send)).toBe(sent.todo_id);
  });

  it.each([
    { is_error: true }, { full_size: 2000 }, { stored: { complete: false } },
    { outcome: { status: "background" } },
    { work_receipt: { ...sent, delivery: "unconfirmed" } },
    { work_receipt: { ...sent, todo_id: undefined } },
    { work_receipt: { ...sent, tool: "task_plan" } },
    { work_receipt: { ...sent, v: 2 } },
    { work_receipt: { ...sent, input_id: "" } },
  ])("keeps failed, incomplete and unconfirmed results from claiming the task (%j)", (patch) => {
    const rows = chatLines([input(1), call(2, "a", "agent_send"), { ...sendResult(3, "a"), ...patch }], { role: "assistant" });
    const projected = work(rows, [task]);
    const operation = projected.find((step) => step.kind === "tool");
    if (!operation) throw new Error("missing task send");
    expect(dispatchedTodoId(operation)).toBeUndefined();
    expect(projected).toContainEqual(expect.objectContaining({ kind: "work_feed", feed: task }));
  });

  it("requires a matched tool result and rejects terminal wrappers and arbitrary transcript text", () => {
    const use = call(2, "a", "agent_send");
    const output = sendResult(3, "a");
    const step = { kind: "tool" as const, id: use.id, use, result: output, images: [] };
    expect(workReceipt(step)).toMatchObject({ kind: "send", todoId: "todo_abcd" });
    expect(workReceipt({ ...step, result: { ...output, tool_use_id: "other" } })).toBeNull();
    expect(workReceipt({ ...step, result: { ...output, kind: "text" } })).toBeNull();
    const shell = { ...use, tool_name: "Bash", tool_input: { command: "personad tool agent_send '{}'" } };
    expect(workReceipt({ ...step, use: shell })).toBeNull();
    expect(workReceipt({ ...step, use: { ...shell, tool_input: { command: shell.tool_input.command + "; personad tool task_plan '{}'" } } })).toBeUndefined();
  });

  it("keeps replayed old Mac receipts bound alongside structured results", () => {
    const old = result(3, "a", JSON.stringify([{ type: "text", text: oldProse }]));
    const plan = planFeed("plan_b", 2, "todo_b");
    const rows = work(chatLines([input(1), call(2, "a", "mcp__jarvis__agent_send"), old,
      call(4, "b"), planResult(5, "b", "plan_b", ["todo_b"])], { role: "assistant" }), [task, plan]);
    expect(rows).toMatchObject([{ kind: "tool", id: "use-a" }, { kind: "tool", id: "use-b", workFeed: { id: plan.id } }]);
  });
});
