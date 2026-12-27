import { describe, expect, it } from "vitest";
import { unreadOf } from "./agent-filter";
import type { AgentState, Session } from "./types";

const date = (min: number) => `2026-01-01T10:${String(min).padStart(2, "0")}:00Z`;
const session = (id: string, state: AgentState, patch: Partial<Session> = {}): Session => ({
  machine_id: "m", session_id: id, title: id, cwd: "/tmp/p", status: state, state, updated_at: date(1), ...patch,
});
const ids = (list: Session[]) => list.map((s) => s.session_id);

describe("快速筛选（iOS AgentFilter）", () => {

  it("全部标为已读只标完成未看的", () => {
    expect(ids(unreadOf([session("a", "unread"), session("b", "idle"), session("c", "needs_you"), session("d", "unread")]))).toEqual(["a", "d"]);
  });

  it("Mark all as seen marks the Just finished ones too (#9751)", () => {
    const finished = { ...session("e", "idle"), work: { phase: "done" as const, just_finished: true } };
    const done = { ...session("f", "idle"), work: { phase: "done" as const } };
    expect(ids(unreadOf([session("a", "unread"), finished, done]))).toEqual(["a", "e"]);
  });
});
