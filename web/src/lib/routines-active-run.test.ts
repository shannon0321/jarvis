import { describe, expect, it } from "vitest";
import sample from "../../../spec/fixtures/schedule-runs/states.json";
import { lastRunText, nextRun, parseTime, runDetail, runOutcome, runStatusWord, type Run, type Task } from "./routines";

// The routes' own answer (TestActiveRunsWire writes it): what a run in each state reads as here.
const tasks = sample.tasks as unknown as Task[];
const runs = sample.runs as unknown as Run[];
const task = (id: string) => tasks.find((row) => row.id === id)!;
const run = (id: string) => runs.find((row) => row.ref_id === id)!;
const now = parseTime(task("running").active_run!.at)!;

describe("a run as the scheduler sends it", () => {
  it("reads as running until it is settled, although its status is already ok", () => {
    expect(run("running").status).toBe("ok");
    expect(runOutcome(run("running"))).toBe("running");
    expect(runStatusWord(run("running"))).toBe("运行中");
    expect(runDetail(run("running"))).toBe("运行中");
    expect(lastRunText(task("running"), now)).toMatchObject({ outcome: "running", reason: "" });
    expect(runOutcome({ status: "ok" })).toBe("ok"); // a manager that does not send the phase
  });

  it("says when a failed run is retried, and why it failed", () => {
    const last = lastRunText(task("retrying"), now)!;
    expect(last).toMatchObject({ outcome: "failed", reason: "example failure" });
    expect(last.text).toContain("重试");
  });

  it("says why a run was skipped", () => {
    expect(runOutcome(run("busy"))).toBe("skipped");
    expect(lastRunText(task("busy"), now)).toMatchObject({ outcome: "skipped", reason: expect.stringContaining("last run is still going") });
  });

  it("has no next run past the end time", () => {
    expect(nextRun(task("ended"))).toBeNull();
    expect(nextRun(task("running"))).not.toBeNull();
  });
});
