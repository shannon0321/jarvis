import { describe, expect, it } from "vitest";
import { type AgentMutes, awaitsReply, isWaiting, justFinished, sessionHost } from "./agent-groups";
import { byAttention } from "./format";
import type { AgentState, Session, WorkState } from "./types";

const date = (hour: number) => `2026-01-01T${String(hour).padStart(2, "0")}:00:00Z`;
const session = (id: string, state: AgentState, patch: Partial<Session> = {}): Session => ({
  machine_id: "machine-a", session_id: id, title: id, cwd: "/tmp/project", status: state, state, updated_at: date(1), ...patch,
});
const ids = (sessions: Session[]) => sessions.map((s) => s.session_id);
const mutes: AgentMutes = { spaces: ["machine-a/项目"], sessions: ["machine-a/muted-working", "machine-a/muted-needs", "machine-a/muted-idle", "machine-a/muted-waiting"], allowed: ["machine-a/allowed"] };

describe("sessionHost", () => {
  it("names the host from the pane ref; a bare id is herdr's", () => {
    const s = (pane_id?: string) => ({ machine_id: "m", session_id: "s", status: "idle", pane_id }) as never;
    expect(sessionHost(s("w1:p2"))).toBe("herdr");
    expect(sessionHost(s("p2"))).toBe("herdr");
    expect(sessionHost(s("botmux:abc"))).toBe("botmux");
    expect(sessionHost(s())).toBe("");
  });
});

describe("待你回复（#5096）", () => {
  const asking = (id: string, patch: Partial<Session> = {}) => session(id, "idle", { awaits_reply: true, asks: "要不要推到 beta？", ...patch });

  it("已看 + awaits_reply、没屏蔽才算；完成未看、屏蔽的、没标的都不算", () => {
    expect(awaitsReply(asking("a"))).toBe(true);
    expect(awaitsReply(asking("a"), mutes)).toBe(true);
    expect(awaitsReply(session("u", "unread", { awaits_reply: true }))).toBe(false);
    expect(awaitsReply(asking("muted-idle"), mutes)).toBe(false);
    expect(awaitsReply(asking("in-space", { space_name: "项目" }), mutes)).toBe(false);
    expect(awaitsReply(session("plain", "idle"))).toBe(false);
  });

  it("组内排序（byAttention）：待你回复在完成未看之后、工作中之前", () => {
    const all = [session("idle", "idle"), session("working", "working"), asking("reply"), session("unread", "unread"), session("needs", "needs_you")];
    expect(ids(all.sort(byAttention))).toEqual(["needs", "unread", "reply", "working", "idle"]);
  });
});

describe("a wait that ends without the user", () => {
  const waits = (work?: Partial<WorkState>) => isWaiting(session("a", "idle", { work: work && { phase: "blocked", ...work } as WorkState }));
  it("is one the hub wakes, or that wakes itself", () => {
    expect(waits({ on: "external", wait: "部署", wake_at: date(5) })).toBe(true);
    expect(waits({ on: "external", line: "后台 2 个任务在跑" })).toBe(true);
    expect(waits({ on: "external", wait: "部署" })).toBe(false); // nobody will wake it
    expect(waits({ on: "user", wake_at: date(5) })).toBe(false);
    expect(waits({ phase: "done" })).toBe(false);
    expect(waits()).toBe(false);
  });
});

describe("Just finished (#9751)", () => {
  const finished = (id: string, patch: Partial<Session> = {}) => session(id, "idle", { work: { phase: "done", line: "Merged", just_finished: true }, ...patch });

  it("is a seen agent the hub marks just finished, unless muted", () => {
    expect(justFinished(finished("a"))).toBe(true);
    expect(justFinished(finished("a"), mutes)).toBe(true);
    expect(justFinished(session("u", "unread", { work: { phase: "done", just_finished: true } }))).toBe(false);
    expect(justFinished(finished("muted-idle"), mutes)).toBe(false);
    expect(justFinished(finished("in-space", { space_name: "项目" }), mutes)).toBe(false);
    expect(justFinished(session("done", "idle", { work: { phase: "done", line: "Merged" } }))).toBe(false);
  });

  it("ranks after Working and before the seen ones (byAttention)", () => {
    const all = [session("idle", "idle", { updated_at: date(9) }), finished("done"), session("working", "working"), session("unread", "unread")];
    expect(ids(all.sort(byAttention))).toEqual(["unread", "working", "done", "idle"]);
  });
});

describe("Finished, not opened (#14447)", () => {
  // the triage took its turn out of Unread: Seen as far as its state goes, while its host still says done and nobody
  // looked since the turn ended (the hub's zero seen_at: never)
  const unopenedRow = (id: string, patch: Partial<Session> = {}) => session(id, "idle", { status: "done", seen_at: "0001-01-01T00:00:00Z", work: { phase: "done", line: "Merged" }, ...patch });

  it("ranks as Seen: the attention order is Seen's", () => {
    const all = [unopenedRow("old", { updated_at: date(9) }), session("working", "working"), session("unread", "unread")];
    expect(ids(all.sort(byAttention))).toEqual(["unread", "working", "old"]);
  });
});
