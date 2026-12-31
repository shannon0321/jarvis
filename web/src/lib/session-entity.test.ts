import { describe, expect, it } from "vitest";
import sessions from "../../../spec/fixtures/wire/sessions.json";
import { compatibleEnvelope } from "./compatibility";
import { isSessionSummary, sessionFromPatch, sessionFromSnapshot, sessionFromSummary } from "./session-entity";
import type { Session } from "./types";

const row: Session = { machine_id: "box", session_id: "agent", title: "Agent", cwd: "/code", status: "idle" };

describe("session row updates", () => {
  it("uses the full shape for a snapshot, including omitted optional values", () => {
    const previous: Session = { ...row, waiting: true, background_tasks_count: 1, todo_role: "leader", queued: ["next"] };
    expect(sessionFromSnapshot(previous, row)).toBe(row);
    expect(sessionFromSnapshot(row, { ...row })).toBe(row);
  });

  it("clears an ended summary's run metadata while keeping work details", () => {
    const previous: Session = {
      ...row, background: [{ id: "monitor", kind: "shell" }], running_workflows: 1,
      workflow_progress: { task_id: "workflow", status: "running", running: true }, pending_interactions: 1,
      start_error_args: { device: "box" }, turn_error: "Interrupted", facets: { turn_phase: "responding", timers: [] },
    };
    const current = sessionFromSummary(previous, { ...row, waiting: false });

    expect(current).toEqual({ ...row, waiting: false, background: previous.background, facets: { timers: [] } });
  });

  it("takes how far the turn is from the summary, and leaves the other facets to the chat", () => {
    const previous: Session = { ...row, status: "working", facets: { turn_phase: "executing", timers: [] } };
    const summary: Session = { ...row, status: "working", waiting: false };
    expect(sessionFromSummary(previous, { ...summary, facets: { turn_phase: "thinking" } }).facets).toEqual({ turn_phase: "thinking", timers: [] });
    expect(sessionFromSummary(previous, summary).facets).toEqual(previous.facets); // a hub that does not say
  });

  it("clears the Hub's populated projection when its sparse row arrives", () => {
    const fixture = sessions.find(({ name }) => name === "sessions_summary_ownership")!;
    const [populated, cleared] = fixture.input.sessions as Session[];
    const chatDetail = {
      queued: ["next input"],
      background: [{ id: "job", kind: "shell" }],
      permission_mode: "plan",
      model: "current-model",
      facets: { timers: [] },
    } satisfies Partial<Session>;
    const previous = { ...populated, ...chatDetail };

    expect(populated).toMatchObject({ last_read_seq: 7, last_read_history: "history-a" });
    expect(populated.session_id).toBe(cleared.session_id);
    expect(isSessionSummary(cleared)).toBe(true);
    expect(sessionFromSummary(previous, cleared)).toEqual({ ...cleared, ...chatDetail });
  });

  it("retains the chat's loop prompt for a compact update and clears a stopped loop", () => {
    const previous: Session = { ...row, loop: { kind: "wakeup", prompt: "Check again", interval_seconds: 120 } };
    const running: Session = { ...row, waiting: true, loop: { kind: "wakeup", interval_seconds: 180 } };
    const current = sessionFromSummary(previous, running);
    expect(current.loop).toEqual({ ...running.loop, prompt: "Check again" });
    expect(sessionFromSummary(current, { ...row, waiting: false })).not.toHaveProperty("loop");
  });

  it("uses a complete snapshot for a v1 row with the legacy start flag", () => {
    const { sessions: [legacy] } = compatibleEnvelope({ sessions: [{ ...row, started_by_jarvis: true }] });
    const previous: Session = { ...row, waiting: true, pane_source: "terminal", background_tasks_count: 1, queued: ["old input"] };

    expect(isSessionSummary(legacy)).toBe(false);
    expect(sessionFromSnapshot(previous, legacy)).toEqual({ ...row, started_by_jarvis: true, started_by_persona: true });
  });

  it("keeps omitted fields on a local update and applies explicit clears", () => {
    const todo = { id: "work", title: "Release" };
    const previous: Session = { ...row, todo, owner_needs_you: true, turn_error: "Old error" };
    expect(sessionFromPatch(previous, { ...row, title: "Renamed", turn_error: undefined }, false)).toEqual({
      ...row, title: "Renamed", todo, owner_needs_you: true, turn_error: undefined,
    });
  });
});
