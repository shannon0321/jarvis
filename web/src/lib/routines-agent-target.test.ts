import { describe, expect, it } from "vitest";
import {
  agentTargetLabel,
  blankTask,
  cleanAgentTarget,
  ruleText,
  sameAgentTarget,
  sameTask,
  taskBody,
  taskBoundAgent,
  taskTargetMode,
  validateTask,
  withTargetMode,
  type Task,
} from "./routines";

const now = new Date("2026-11-29T09:00:00Z");

describe("scheduled task direct Agent target helpers", () => {
  it("switches modes cleanly and validates reuse_agent vs new_agent", () => {
    const base: Task = { ...blankTask(), title: "DM Patrol", prompt: "Check DMs", repeat: "interval", every_minutes: 30 };
    expect(taskTargetMode(base)).toBe("assistant");

    const reuse = withTargetMode(base, "reuse_agent", "workbox");
    expect(taskTargetMode(reuse)).toBe("reuse_agent");
    expect(reuse.agent_target?.machine_id).toBe("workbox");
    expect(reuse.agent_target?.if_busy).toBe("skip");
    expect(validateTask(reuse, now)).toBeTruthy(); // missing session_id

    const validReuse: Task = {
      ...reuse,
      agent_target: { ...reuse.agent_target!, session_id: "sess-ops" },
    };
    expect(validateTask(validReuse, now)).toBeNull();

    const freshNew = withTargetMode(base, "new_agent", "workbox");
    expect(taskTargetMode(freshNew)).toBe("new_agent");
    expect(validateTask(freshNew, now)).toBeTruthy(); // missing cwd

    const validNew: Task = {
      ...freshNew,
      agent_target: { ...freshNew.agent_target!, cwd: "~/work/app" },
    };
    expect(validateTask(validNew, now)).toBeNull();
  });

  it("serializes taskBody cleanly and clears agent_target when switching back to assistant", () => {
    const saved: Task = {
      ...blankTask(),
      id: "fu_1",
      title: "DM Patrol",
      prompt: "Check DMs",
      repeat: "interval",
      every_minutes: 30,
      push: "asked",
      agent_target: {
        mode: "reuse_agent",
        machine_id: "workbox",
        session_id: "sess-ops",
        if_busy: "skip",
        machine_name: "Work Box",
        session_title: "Ops Bot",
      },
    };
    // View-only enrichment fields are stripped in cleanAgentTarget and ignored in sameAgentTarget/sameTask.
    const clean = cleanAgentTarget(saved.agent_target);
    expect(clean).toEqual({ mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops", if_busy: "skip" });
    expect(sameAgentTarget(saved.agent_target, { mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops" })).toBe(true);
    expect(sameTask(saved, { ...saved, agent_target: { mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops" } })).toBe(true);

    // Switching back to Assistant sends explicit agent_target: null.
    const back = withTargetMode(saved, "assistant");
    expect(sameTask(saved, back)).toBe(false);
    expect(taskBody(back, saved).agent_target).toBeNull();

    // Creating a new reuse_agent task omits Assistant-only execution fields.
    const postBody = taskBody({ ...saved, id: "" }, null);
    expect(postBody.agent_target).toEqual({ mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops", if_busy: "skip" });
    expect(postBody).not.toHaveProperty("launcher");
    expect(postBody).not.toHaveProperty("model_revision");
    expect(postBody.permission_mode).toBe("");
  });

  it("formats clear list labels and bound Agent targets for reuse, new-once-then-reuse, and fresh-each-run", () => {
    const machines = [{ id: "workbox", name: "Work Box" }];
    const sessions = [{ machine_id: "workbox", session_id: "sess-ops", title: "Ops Bot", cwd: "/repo/ops" }];

    const reuseTask: Task = {
      ...blankTask(),
      repeat: "once",
      at: "2026-11-29T12:00:00Z",
      agent_target: { mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops" },
    };
    expect(ruleText(reuseTask)).toBe("一次");
    expect(agentTargetLabel(reuseTask, machines, sessions)).toBe("复用 Agent · Work Box / Ops Bot");
    expect(taskBoundAgent(reuseTask)).toEqual({ mid: "workbox", sid: "sess-ops" });

    const newPending: Task = {
      ...blankTask(),
      agent_target: { mode: "new_agent", machine_id: "workbox", cwd: "/home/u/work/ops" },
    };
    expect(agentTargetLabel(newPending, machines, sessions)).toContain("首次新建，后续复用");
    expect(taskBoundAgent(newPending)).toBeNull();

    const newBound: Task = {
      ...newPending,
      run_machine_id: "workbox",
      run_session_id: "sess-ops",
    };
    expect(agentTargetLabel(newBound, machines, sessions)).toBe("新开 Agent（持续复用）· Work Box / Ops Bot");
    expect(taskBoundAgent(newBound)).toEqual({ mid: "workbox", sid: "sess-ops" });

    const freshTask: Task = {
      ...newBound,
      fresh_each_run: true,
    };
    expect(agentTargetLabel(freshTask, machines, sessions)).toContain("每次新建 Agent");
    expect(taskBoundAgent(freshTask)).toBeNull();
  });
});
