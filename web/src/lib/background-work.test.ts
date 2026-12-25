import { describe, expect, it } from "vitest";
import { backgroundTurn, backgroundWork, helpersAtWork, helpersWords, waitingOnSubagents } from "./background-work";
import type { Session } from "./types";

const session: Session = { machine_id: "fixture-device", session_id: "worker", title: "Fixture", cwd: "/demo", state: "working", status: "working" };
const flow = { task_id: "wf", status: "running", running: true, phase: "Review", agents_done: 5, agents_started: 6 };

describe("background work projections", () => {
  it("summary zeros override stale detail arrays instead of resurrecting completed work", () => {
    expect(backgroundWork({ ...session, waiting: false, background_tasks_count: 0, background_count: 7,
      workflows: [flow], subagents: [{ id: "sub", session_id: "worker@sub", running: true }], background: [{ id: "shell", kind: "shell" }] })).toBeUndefined();
  });

  it("old raw summary counts preserve active work without guessing an independent job count", () => {
    expect(backgroundWork({ ...session, waiting: true, background_count: 7 })?.tasks).toBe(0);
    expect(backgroundWork({ ...session, waiting: true, background_count: 7 })).toBeDefined();
  });

  it("legacy full details classify workflow and subagent entries without inventing shell jobs", () => {
    expect(backgroundWork({ ...session, background: [{ id: "wf", kind: "workflow" }, { id: "sub", kind: "agent" }, { id: "mon", kind: "monitor" }] }))
      .toEqual({ tasks: 1, subagents: 1, workflows: 1, workflow: undefined });
  });
});

describe("waitingOnSubagents (#5030)", () => {
  const sub = { id: "a", session_id: "worker@a", running: true, background: true };
  it("the turn is over and a background subagent still runs", () => {
    expect(waitingOnSubagents({ ...session, background_working: true, subagents: [sub] })).toBe(true);
    expect(waitingOnSubagents({ ...session, background_working: true }, [sub])).toBe(true);
  });
  it("not while the turn runs, not for a foreground or finished one, not when a workflow says it first", () => {
    expect(waitingOnSubagents({ ...session, subagents: [sub] })).toBe(false);
    expect(waitingOnSubagents({ ...session, background_working: true, subagents: [{ ...sub, background: false }] })).toBe(false);
    expect(waitingOnSubagents({ ...session, background_working: true, subagents: [{ ...sub, running: false }] })).toBe(false);
    expect(waitingOnSubagents({ ...session, background_working: true, subagents: [sub], workflows: [flow] })).toBe(false);
    expect(waitingOnSubagents(undefined)).toBe(false);
  });
});

describe("backgroundTurn (#7341)", () => {
  const quiet = { streaming: false, outgoing: false, awaiting: false };
  const shell = { id: "build", kind: "shell", description: "Build release", command: "make release\nmake sign", started_at: "2026-11-13T01:02:03Z" };
  const sub = { id: "a", session_id: "worker@a", running: true, background: true };

  it("a real background command with the turn over returns the command kind and its own line", () => {
    const s = { ...session, background_working: true, state_since: "2026-11-13T01:00:00Z",
      background: [shell, { id: "watch", kind: "monitor", command: "watch logs", started_at: "2026-11-13T01:03:00Z" }] };
    expect(backgroundTurn(s, undefined, quiet)).toEqual({ kind: "command", line: { what: "Build release", more: 1, since: shell.started_at } });
  });

  it("the flag alone still returns the command kind with an empty line for an older hub or runtime", () => {
    expect(backgroundTurn({ ...session, background_working: true }, undefined, quiet)).toEqual({ kind: "command", line: { what: "", more: 0 } });
  });

  it("agent or workflow-only background payloads do not become a shell-command fallback", () => {
    expect(backgroundTurn({ ...session, background_working: true, background: [{ id: "wf", kind: "workflow" }] }, undefined, quiet)).toBeNull();
    // listed agents with no details are subtasks, once the turn is over
    expect(backgroundTurn({ ...session, background_working: true, background: [{ id: "a", kind: "agent" }] }, undefined, quiet)).toEqual({ kind: "subtasks" });
    expect(backgroundTurn({ ...session, background: [{ id: "a", kind: "agent" }] }, undefined, quiet)).toBeNull();
  });

  it("orders workflow, subagents, wait, then command, and leaves a wait for the model to its banner", () => {
    const base = { ...session, background_working: true, background_waiting: true, wait: { kind: "command" as const, what: "Build release" }, background: [shell], subagents: [sub] };
    expect(backgroundTurn({ ...base, workflows: [flow] }, [sub], quiet)).toEqual({ kind: "workflow" });
    expect(backgroundTurn(base, [sub], quiet)).toEqual({ kind: "subtasks" });
    expect(backgroundTurn(base, [], quiet)).toEqual({ kind: "waiting" });
    // also one with nothing in the background: a timer it set itself
    expect(backgroundTurn({ ...session, wait: { kind: "timer", until: "2026-11-13T01:05:00Z" } }, [], quiet)).toEqual({ kind: "waiting" });
    expect(backgroundTurn({ ...session, wait: { kind: "model", until: "2026-11-13T05:00:00Z" } }, [], quiet)).toBeNull();
  });

  it("streaming, an outgoing message and awaiting each make it a live turn again", () => {
    const s = { ...session, background_working: true, background: [shell] };
    expect(backgroundTurn(s, undefined, { ...quiet, streaming: true })).toBeNull();
    expect(backgroundTurn(s, undefined, { ...quiet, outgoing: true })).toBeNull();
    expect(backgroundTurn(s, undefined, { ...quiet, awaiting: true })).toBeNull();
  });

  it("a foreground turn with a listed command, false background_working and an older hub stay live", () => {
    expect(backgroundTurn({ ...session, background: [shell] }, undefined, quiet)).toBeNull();
    expect(backgroundTurn({ ...session, background_working: false, background: [shell] }, undefined, quiet)).toBeNull();
    expect(backgroundTurn(undefined, undefined, quiet)).toBeNull();
  });
});

describe("the helpers at work", () => {
  const at = (time: string) => `2026-11-13T01:${time}Z`;
  const agent = (id: string, extra = {}) => ({ id, session_id: `worker@${id}`, running: true, description: `Task ${id}`, updated_at: at("10:00"), ...extra });
  const now = (time: string) => Date.parse(at(time));

  it("counts this turn's finished and failed ones and names the running one that moved last", () => {
    const h = helpersAtWork({ ...session, subagents: [
      agent("a", { updated_at: at("09:00") }),
      agent("b", { steps: 4, tool_use_id: "call-b" }),
      agent("done", { running: false, status: "completed" }),
      agent("bad", { running: false, status: "failed" }),
      agent("old", { running: false, status: "failed", updated_at: at("00:00") }),
    ] }, at("05:00"))!;
    expect(h).toMatchObject({ running: 2, done: 1, failed: 1, name: "Task b", steps: 4, listed: false, call: "call-b" });
    expect(helpersWords(h).text).toBe("4 个子 Agent · 1 完成 · 1 失败 · 当前：Task b");
  });

  it("says one by its name and steps, and that it is quiet only after 90 s without a word", () => {
    const h = helpersAtWork({ ...session, subagents: [agent("a", { steps: 23 })] })!;
    expect(helpersWords(h, now("11:30"))).toEqual({ text: "1 个子 Agent · Task a · 23 步", quiet: false });
    expect(helpersWords(h, now("13:00"))).toEqual({ text: "1 个子 Agent · Task a · 23 步 · 3 分钟没有新动静", quiet: true });
  });

  it("never says quiet when the time of one of them is unknown", () => {
    for (const updated_at of [undefined, "0001-01-01T00:00:00Z"]) {
      const h = helpersAtWork({ ...session, subagents: [agent("a"), agent("b", { updated_at })] })!;
      expect(helpersWords(h, now("59:00")).quiet).toBe(false);
    }
    const listed = helpersAtWork({ ...session, subagents: [agent("a")], background: [{ id: "bare", kind: "agent" }] })!;
    expect(listed).toMatchObject({ running: 2, listed: true, movedAt: undefined });
  });

  it("takes a listed agent the session says nothing more of, once, and none when nothing runs", () => {
    const background = [{ id: "a", kind: "agent", description: "Listed task" }];
    expect(helpersAtWork({ ...session, background })).toMatchObject({ running: 1, name: "Listed task", listed: true });
    expect(helpersAtWork({ ...session, background, subagents: [agent("a")] })).toMatchObject({ running: 1, name: "Task a", listed: true });
    expect(helpersAtWork({ ...session, subagents: [agent("a", { running: false })] })).toBeUndefined();
  });
});
