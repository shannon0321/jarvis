import { describe, expect, it } from "vitest";
import { isPinned, isSpacePinned, pinsOf, togglePin, toggleSpacePin } from "./pins";
import type { Session } from "./types";

const session = (id: string, patch: Partial<Session> = {}): Session => ({
  machine_id: "m", session_id: id, title: id, cwd: "/home/me/code/app", status: "idle", state: "idle", ...patch,
});

describe("置顶（/pins，iOS PinsStore）", () => {
  it("旧 hub 没有字段时当作没有置顶", () => {
    expect(pinsOf(undefined)).toEqual({ spaces: [], sessions: [] });
    expect(pinsOf({ spaces: ["m/a"] })).toEqual({ spaces: ["m/a"], sessions: [] });
  });

  it("置顶放到最前，再点一次取消；空间按名字", () => {
    let p = pinsOf({});
    p = togglePin(session("a"), p);
    p = togglePin(session("b"), p);
    expect(p.sessions).toEqual(["m/b", "m/a"]);
    expect(isPinned(session("a"), p)).toBe(true);
    p = togglePin(session("a"), p);
    expect(p.sessions).toEqual(["m/b"]);
    p = toggleSpacePin("m", "天气", p);
    expect(isSpacePinned("m", "天气", p)).toBe(true);
    expect(isSpacePinned("m", undefined, p)).toBe(false);
    expect(toggleSpacePin("m", "天气", p).spaces).toEqual([]);
  });

});
