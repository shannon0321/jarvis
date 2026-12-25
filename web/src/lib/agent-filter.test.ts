import { describe, expect, it } from "vitest";
import { isBotmux, withoutBotmux, unreadOf } from "./agent-filter";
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

describe("筛选栏的「botmux」显示 / 隐藏（#2786）", () => {
  it("隐藏时去掉 botmux 会话，herdr 和没有窗格的留着；显示时原样", () => {
    const all = [session("b", "working", { pane_id: "botmux:oc_1/t1" }), session("h", "working", { pane_id: "w1:p1" }), session("r", "idle")];
    expect(all.filter(isBotmux).map((s) => s.session_id)).toEqual(["b"]);
    expect(ids(withoutBotmux(all, true))).toEqual(["h", "r"]);
    expect(withoutBotmux(all, false)).toBe(all);
  });

});
