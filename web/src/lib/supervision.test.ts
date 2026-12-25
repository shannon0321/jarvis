import { describe, expect, it } from "vitest";
import { acceptanceStands, checklist, checkStanding, latestReview, parkedLine, reviewState, type Supervision } from "./supervision";
import { acceptedBy, checkKindLabel, checkKindOf, criterionRows, recorderLabel, recorderOf } from "./todo-acceptance";
import { todoLook, type Todo, type TodoAgent } from "./todos";

const base: Todo = { id: "todo_1", title: "部署 hub", created_at: "2026-11-05T08:00:00Z", updated_at: "2026-11-05T08:00:00Z" };
const sup = (s: Partial<Supervision>): Supervision => ({ supervisor: "main", done_when: ["PR 合并到 master", "截图贴进 PR"], ...s });

describe("supervision", () => {
  it("clears pending review after completion and restores it when reopened", () => {
    const supervision = sup({ state: "pending_review" });
    expect(reviewState({ ...base, supervision })).toBe("pending_review");
    expect(reviewState({ ...base, supervision, done_at: "2026-11-12T09:00:00Z" })).toBe("");
    expect(reviewState({ ...base, supervision, done_at: null })).toBe("pending_review");
  });

  it("uses live per-criterion state ahead of stale reviews, in done_when order", () => {
    const s = sup({
      criteria: [
        { criterion: "截图贴进 PR", state: "not_met", evidence: "dark screenshot missing", at: "2026-11-10T10:00:00Z", by: "supervisor:main" },
        { criterion: "PR 合并到 master", state: "met", evidence: "pull/7 merged", at: "2026-11-10T09:00:00Z", by: "agent:box/s1" },
      ],
      reviews: [{ at: "old", verdict: "rework", checks: [{ criterion: "PR 合并到 master", met: false }] }],
    });
    expect(checklist(s).map((c) => [c.criterion, c.mark])).toEqual([["PR 合并到 master", "claimed"], ["截图贴进 PR", "missing"]]);
    expect(checklist(s)[0]).toMatchObject({ evidence: "pull/7 merged", at: "2026-11-10T09:00:00Z", by: "agent:box/s1" });
    expect(checkStanding(s)?.count).toBe("0/2");
    s.criteria![1].by = "supervisor:main";
    expect(checkStanding(s)?.count).toBe("1/2");
    expect(checklist(sup({ criteria: [] })).map((c) => c.mark)).toEqual(["open", "open"]);
    // Reviews may describe what a task was for when no done_when was defined.
    expect(checkStanding(sup({ done_when: [], criteria: [], reviews: [
      { at: "old", verdict: "accepted", checks: [{ criterion: "answer delivered", met: true, evidence: "posted" }] },
    ] }))?.count).toBe("1/1");
  });
  it("says a parked task is parked, until when and why (#3804)", () => {
    const parked = { reason: "设计组要先定图标", until: "2026-11-14T09:00:00Z", waiting_on: "someone_else" as const, count: 1 };
    const todo = { ...base, supervision: sup({ state: "parked", parked }) };
    expect(reviewState(todo)).toBe("parked");
    expect(parkedLine(todo)).toMatch(/^等到 .*2026.* · 设计组要先定图标$/);
    // closed, or without what it waits for (its agent works again): not parked
    expect(reviewState({ ...todo, done_at: "2026-11-12T09:00:00Z" })).toBe("");
    expect(parkedLine({ ...todo, done_at: "2026-11-12T09:00:00Z" })).toBeUndefined();
    expect(reviewState({ ...base, supervision: sup({ state: "parked" }) })).toBe("");
    expect(parkedLine({ ...base, supervision: sup({}) })).toBeUndefined();
    expect(parkedLine(undefined)).toBeUndefined();
    // a time that cannot be read: the reason alone
    expect(parkedLine({ ...base, supervision: sup({ state: "parked", parked: { ...parked, until: "" } }) })).toBe("在等 · 设计组要先定图标");
  });

  it("a supervisor’s open report to Main ends the park it was made under", () => {
    const escalation = { kind: "question", text: "Only the owner's go-live approval is missing", at: "2026-11-05T09:00:00Z" };
    const parked = { reason: "Main confirms", until: "2026-11-06T09:00:00Z", waiting_on: "external_event" as const, count: 1 };
    const legacyPark = { ...base, supervision: sup({ state: "parked", parked, escalation }) };
    expect(reviewState(legacyPark)).toBe("");
    expect(parkedLine(legacyPark)).toBeUndefined();
  });

  it("names a continuation's new round, not the acceptance in its history (#11553)", () => {
    const earlier = { at: "2026-11-20T02:23:57Z", verdict: "accepted" as const, checks: [{ criterion: "PR 合并到 master", met: true }] };
    // task_plan continues reopened the accepted to-do with a new Agent: the hub keeps the acceptance in the reviews and
    // puts the ledger back to going on, so the history alone never makes it accepted
    const continued = { ...base, done_at: null, reopened_at: "2026-11-20T02:35:24Z", supervision: sup({ state: "", round: 0, reviews: [earlier] }) };
    expect(acceptanceStands(continued)).toBe(false);
    expect(acceptedBy(continued)).toBeUndefined();
    expect(reviewState(continued)).toBe("");
    const standing = { ...continued, done_at: earlier.at, supervision: sup({ state: "accepted", reviews: [earlier] }) };
    expect(acceptanceStands(standing)).toBe(true);
    expect(acceptedBy(standing)).toBe("conversation");
  });

  it("marks each criterion as its latest review found it", () => {
    const s = sup({
      reviews: [
        { at: "1", verdict: "rework", round: 1, checks: [{ criterion: "PR 合并到 master", met: true }, { criterion: "截图贴进 PR", met: false, evidence: "只有浅色" }] },
        { at: "2", verdict: "rework", round: 2, checks: [{ criterion: "截图贴进 PR", met: false, evidence: "深色的也糊了" }, { criterion: "另外的", met: true }] },
      ],
    });
    expect(checklist(s)).toEqual([
      { criterion: "PR 合并到 master", mark: "met", evidence: undefined },
      { criterion: "截图贴进 PR", mark: "missing", evidence: "深色的也糊了" },
      { criterion: "另外的", mark: "met", evidence: undefined },
    ]);
    expect(checkStanding(s)?.count).toBe("2/3");
    expect(latestReview(s)?.round).toBe(2);
    expect(checklist(sup({}))[0].mark).toBe("open");
    expect(checkStanding(sup({ done_when: [] }))).toBeUndefined();
  });

  it("labels a todo its supervisor closed", () => {
    const done = { ...base, done_at: "2026-11-05T09:00:00Z", done_by: "review" };
    expect(todoLook({ ...done, supervision: sup({ state: "accepted" }) }, "done").label).toBe("已验收");
    expect(todoLook({ ...done, supervision: sup({ state: "cancelled" }) }, "done").label).toBe("已取消");
    expect(todoLook({ ...base, done_at: "2026-11-05T09:00:00Z", done_by: "auto" }, "done").label).toBe("自动完成");
  });
});

const agent = (sid: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "m", session_id: sid, linked_at: "2026-11-28T08:00:00Z", ...patch });
const todo = (supervision?: Supervision, agents: TodoAgent[] = []): Todo => ({ ...base, agents, supervision });

describe("who recorded a criterion", () => {
  const t = todo(undefined, [agent("a", { assignment: { title: "Server side" } }), agent("b")]);

  it("maps hub checks and named or missing agents to the right recorder and label", () => {
    expect(recorderOf(t, "hub")).toEqual({ kind: "hub" });
    expect(recorderOf(t, "judge")).toEqual({ kind: "hub" });
    expect(recorderOf(t, "supervisor:m/lead")).toEqual({ kind: "supervisor" });
    expect(recorderOf(t, "supervisor:conversation-1")).toEqual({ kind: "main" });
    expect(recorderOf(t, "agent:m/a")).toEqual({ kind: "agent", name: "Server side" });
    expect(recorderOf(t, "agent:m/b")).toEqual({ kind: "agent", name: undefined });
    expect(recorderOf(t, "agent:m/gone")).toEqual({ kind: "agent", name: undefined });

    expect(recorderLabel(recorderOf(t, "hub")!)).toBe("Persona 核实");
    expect(recorderLabel(recorderOf(t, "supervisor:m/lead")!)).toBe("督办核实");
    expect(recorderLabel(recorderOf(t, "supervisor:main")!)).toBe("主对话核实");
    expect(recorderLabel(recorderOf(t, "agent:m/b")!)).toBe("自报");
    expect(recorderLabel(recorderOf(t, "agent:m/a")!)).toBe("Server side 自报");
  });

  it("calls a helper by its title, as the task's tree does, and one without by its number", () => {
    const team = todo(undefined, [agent("work"), agent("h1", { source: "spawned", title: "Pictures" }), agent("h2", { source: "spawned", title: "" })]);
    expect(["work", "h1", "h2"].map((id) => recorderLabel(recorderOf(team, `agent:m/${id}`)!))).toEqual(["自报", "Pictures 自报", "协作 2 自报"]);
  });

  it("says nothing for an older ledger", () => {
    expect(recorderOf(t, undefined)).toBeUndefined();
    expect(recorderOf(t, "")).toBeUndefined();
    expect(recorderOf(t, "something-new")).toBeUndefined();
  });
});

describe("criterion rows", () => {
  const sup: Supervision = {
    supervisor: "m/lead",
    done_when: ["PR merged", "Docs updated", "Looks right"],
    checks: [{ criterion: "PR merged", kind: "pr_merged" }, { criterion: "Docs updated", kind: "http", arg: "https://x.test" }],
    criteria: [
      { criterion: "PR merged", state: "met", evidence: "PR #4 merged", at: "2026-11-28T09:00:00Z", by: "hub" },
      { criterion: "Docs updated", state: "pending" },
      { criterion: "Looks right", state: "met", evidence: "read the diff", at: "2026-11-28T09:30:00Z", by: "agent:m/a" },
    ],
  };
  const t = todo(sup, [agent("a", { assignment: { title: "Web side" } })]);

  it("numbers each, with its recorder and its declared check", () => {
    const rows = criterionRows(t);
    expect(rows.map((r) => [r.number, r.mark, r.recorder?.kind, r.check])).toEqual([
      [1, "met", "hub", "pr_merged"],
      [2, "open", undefined, "http"],
      [3, "claimed", "agent", undefined],
    ]);
    expect(checkKindOf(t, " PR merged ")).toBe("pr_merged");
    expect(checkKindLabel("ci_green")).toBe("CI 通过");
  });

  it("supports absent supervision and ledgers without recorder or check fields", () => {
    expect(checklist(undefined)).toEqual([]);
    expect(criterionRows(todo())).toEqual([]);
    const old = todo({ supervisor: "main", done_when: ["A"], criteria: [{ criterion: "A", state: "met", evidence: "ok" }] });
    expect(criterionRows(old)).toEqual([{ criterion: "A", mark: "met", evidence: "ok", at: undefined, by: undefined, number: 1, recorder: undefined, check: undefined }]);
  });
});

describe("who accepted", () => {
  const accepted = (by: string | undefined, supervisor: string): Todo =>
    todo({ supervisor, state: "accepted", reviews: [{ at: "2026-11-28T10:00:00Z", verdict: "accepted", by }] }, [agent("lead", { source: "leader", released_at: "2026-11-28T11:00:00Z" })]);

  it("names the hub's checks, its supervisor Agent or a conversation", () => {
    expect(acceptedBy(accepted("hub", "m/lead"))).toBe("hub");
    expect(acceptedBy(accepted("judge", "main"))).toBe("hub");
    expect(acceptedBy(accepted(undefined, "m/lead"))).toBe("supervisor_agent");
    expect(acceptedBy(accepted(undefined, "main"))).toBe("conversation");
  });

  it("names nobody while no acceptance stands", () => {
    expect(acceptedBy(todo({ supervisor: "main", state: "rework", reviews: [{ at: "2026-11-28T10:00:00Z", verdict: "rework" }] }))).toBeUndefined();
    expect(acceptedBy(todo(undefined))).toBeUndefined();
  });
});

describe("how far the checking is, in the one wording every place says", () => {
  const by = (...who: (string | undefined)[]) => sup({ done_when: ["one", "two", "three"], criteria: ["one", "two", "three"].map((criterion, i) => ({
    criterion, state: who[i] === "no" ? "not_met" as const : who[i] === "" ? "pending" as const : "met" as const, evidence: "seen", by: who[i] || undefined })) });
  const AGENT = "agent:box/s1", SUPERVISOR = "supervisor:box/lead";
  const read = (s: Supervision) => { const { is, words } = checkStanding(s)!; return [is, words, checklist(s).map((c) => c.mark)]; };

  it("tells an Agent's own word, a rework, a supervisor's proof and an acceptance apart", () => {
    expect(read({ ...by(AGENT, AGENT, AGENT), state: "pending_review" })).toEqual(["claimed", "Agent 自报 3/3 · 待核对", ["claimed", "claimed", "claimed"]]);
    expect(read({ ...by(SUPERVISOR, SUPERVISOR, "no"), state: "rework", round: 2 })).toEqual(["rework", "已核对 2/3 · 第 2 轮返工", ["met", "met", "missing"]]);
    expect(read({ ...by(SUPERVISOR, SUPERVISOR, SUPERVISOR), state: "ready_for_main_closeout" })).toEqual(["verified", "已核对 3/3 · 等主对话验收", ["met", "met", "met"]]);
    // what Main accepts it takes the Agent's word for too
    expect(read({ ...by(SUPERVISOR, SUPERVISOR, AGENT), state: "accepted" })).toEqual(["accepted", "已验收", ["met", "met", "met"]]);
  });

  it("reads a ledger that names nobody as it always did", () => {
    expect(read({ ...by(undefined, undefined, ""), state: "" })).toEqual(["checked", "已核对 2/3", ["met", "met", "open"]]);
  });

  it("shows what was sent back and handed in again as waiting, with the round its note is from", () => {
    const again = { ...by(SUPERVISOR, "no", ""), state: "pending_review" as const, round: 1, reviews: [{ at: "x", verdict: "rework" as const, round: 1 }] };
    expect(checklist(again)[1]).toMatchObject({ mark: "recheck", round: 1, evidence: "seen" });
    expect(checklist({ ...again, state: "rework" })[1]).toMatchObject({ mark: "missing" });
  });
});
