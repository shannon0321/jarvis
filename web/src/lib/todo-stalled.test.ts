// Pillar 4 (zero silent stalls): the to-do UI tells three situations apart that used to read alike — a task legitimately
// parked on something outside (blue, Waiting), a running task whose supervisor only set its next check
// (plain Working, never parked), and a task the hub found stalled (Lost contact / Stalled, ahead of any park, in red but
// while its supervisor is only being asked for the next step). An interrupted Agent its owner can continue is never hidden
// by a park. The data is made up.
import { afterAll, describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import type { Supervision } from "./supervision";
import { placeOf } from "./todo-place";
import { stalledLine, TODO_STATUS_INFO, todoLook, todoStatus, type Todo } from "./todos";
import { todoView } from "../test-support/todo-view";

const at = "2026-12-10T08:00:00Z";
const NOW = Date.parse("2026-12-10T09:00:00Z");

const park = (waiting_on: NonNullable<Supervision["parked"]>["waiting_on"] = "someone_else"): Supervision => ({
  supervisor: "main", state: "parked", updated_at: at, reviews: [],
  parked: { reason: "The design team has to approve the icons", until: "2026-12-11T09:00:00Z", waiting_on, count: 1 },
});

const task = (patch: Partial<Todo> = {}): Todo => ({
  id: "t1", title: "Ship the release", origin: "main", created_at: at, updated_at: at,
  agents: [{ machine_id: "box", session_id: "w", linked_at: at }], view: todoView("rest"), ...patch,
});

/** Everything a list draws for one to-do: its status, word, tone, zone and the lines under it. */
function read(todo: Todo) {
  const status = todoStatus(todo);
  return {
    status,
    look: todoLook(todo, status),
    zone: placeOf(todo, NOW).zone,
    stalled: stalledLine(todo, status),
  };
}

afterAll(async () => {
  await initI18n("zh-Hans");
});

describe("an interrupted Agent is never hidden by a park (Pillar 4)", () => {
  it("reports a parked to-do whose Agent was cut off as Interrupted, in red and Needs you, while the move is the owner's", () => {
    const got = read(task({ supervision: park(), view: todoView("interrupted") }));
    expect(got.status).toBe("interrupted");
    expect(got.look).toEqual({ label: TODO_STATUS_INFO.interrupted.label, tone: "red" });
    expect(got.zone).toBe("needs_you");
  });
});

describe("a to-do the hub found stalled", () => {
  const offline = { reason: "worker_offline", since: at } as const;

  it("reads Lost contact in red with why, never Parked", () => {
    const got = read(task({ supervision: park(), stalled: offline }));
    expect(got.status).toBe("follow_up");
    expect(got.look).toEqual({ label: "已失联", tone: "red" });
    expect(got.stalled).toEqual({ lead: "已失联", reason: "执行 Agent 离线了", failed: true });
  });

  it("says Lost contact when its worker or supervisor dropped out, Stalled when nothing picked it up", () => {
    const lead = (reason: string) => stalledLine(task({ stalled: { reason } }))?.lead;
    expect(["worker_offline", "worker_interrupted", "supervisor_gone"].map(lead)).toEqual(["已失联", "已失联", "已失联"]);
    expect(["no_worker", "supervisor_idle", "wait_overdue"].map(lead)).toEqual(["异常搁置", "异常搁置", "异常搁置"]);
    expect(stalledLine(task({ stalled: { reason: "wait_overdue" } }))?.reason).toBe("等待已超时");
    // a reason this page does not know leaves the lead alone
    expect(stalledLine(task({ stalled: { reason: "something_new" } }))).toEqual({ lead: "异常搁置", reason: "", failed: true });
  });

  it("has not failed while nobody set the next step and its supervisor is being asked, until that changed nothing", () => {
    const failed = (escalated: boolean) => ["no_worker", "supervisor_idle", "wait_overdue", "worker_offline", "worker_interrupted", "supervisor_gone"]
      .filter((reason) => stalledLine(task({ stalled: { reason, escalated } }))?.failed);
    expect(failed(false)).toEqual(["wait_overdue", "worker_offline", "worker_interrupted", "supervisor_gone"]);
    expect(failed(true)).toHaveLength(6);
    expect(read(task({ stalled: { reason: "supervisor_idle", since: at } })).look).toEqual({ label: "异常搁置", tone: "idle" }); // still said, not in red
  });

  // The hub's side of this payload: TestSupervisionStopsWakingAfterRunsThatChangeNothingAndResumesOnProgress.
  it("says supervision stopped, even while an Agent of the to-do is still at work", () => {
    const todo = task({ stalled: { reason: "supervision_stopped", since: at, escalated: true } });
    const stopped = { lead: "异常搁置", reason: "督办连续多次没有进展，已暂停", failed: true };
    expect(read(todo).stalled).toEqual(stopped);
    expect(stalledLine(todo, "working")).toEqual(stopped);
    expect(stalledLine(todo, "needs_you")).toBeUndefined();
  });

  it("yields to an Agent the view says is at work, and says nothing once closed", () => {
    const todo = task({ supervision: park(), stalled: offline });
    const working = read({ ...todo, view: todoView("agent_running") });
    expect([working.status, working.look.label, working.zone]).toEqual(["working", TODO_STATUS_INFO.working.label, "active"]);
    expect(working.stalled).toBeUndefined();
    expect(stalledLine({ ...todo, done_at: at })).toBeUndefined();
  });
});

describe("a legitimately parked to-do", () => {
  const gate = { summary: "The design team has to approve the icons", until: "2026-12-11T09:00:00Z" };
  it("reads Waiting in blue, in the Parked zone", () => {
    const got = read(task({ supervision: park("external_event"), view: todoView("parked", { gate }) }));
    expect(got.status).toBe("follow_up");
    expect(got.look).toEqual({ label: "等待中", tone: "blue" });
    expect(got.zone).toBe("parked");
    expect(got.stalled).toBeUndefined();
  });

  it("is the same word for one that waits only for a date", () => {
    const got = read(task({ supervision: park("date"), view: todoView("parked", { gate }) }));
    expect([got.look, got.zone]).toEqual([{ label: "等待中", tone: "blue" }, "parked"]);
  });
});

describe("a running to-do whose supervisor set its next check", () => {
  it("is plain Working, never parked or waiting", () => {
    const sup: Supervision = { supervisor: "main", state: "", updated_at: at, reviews: [], next_check_at: "2026-12-10T09:30:00Z" };
    const got = read(task({ supervision: sup, view: todoView("agent_running") }));
    expect(got.status).toBe("working");
    expect(got.look).toEqual({ label: TODO_STATUS_INFO.working.label, tone: TODO_STATUS_INFO.working.tone });
    expect(got.zone).toBe("active");
    expect(got.stalled).toBeUndefined();
  });
});

describe("the English words", () => {
  it("say Lost contact, Stalled and Waiting", async () => {
    await initI18n("en");
    expect(stalledLine(task({ stalled: { reason: "worker_interrupted" } }))).toEqual({ lead: "Lost contact", reason: "its Agent was interrupted", failed: true });
    expect(stalledLine(task({ stalled: { reason: "no_worker" } }))).toEqual({ lead: "Stalled", reason: "no Agent is on it", failed: false });
    expect(todoLook(task({ supervision: park() }), "follow_up").label).toBe("Waiting");
  });
});
