import { describe, expect, it } from "vitest";
import { waitingSuccessor, waitsForFirstMessage } from "./codex-waiting";
import { SessionDelta, sessionRefreshed, sessionSnapshot } from "./sessions-delta";
import { rowReason } from "./row-line";
import type { Session } from "./types";

const s = (o: Partial<Session>): Session => ({ machine_id: "mac", session_id: "s1", title: "proj", cwd: "/code/proj", status: "idle", agent: "codex", ...o });
const waiting = s({ session_id: "c0de0000-1111-4222-8333-444455556666", pane_id: "w1:p2", awaiting_first_message: true });

describe("waitingSuccessor", () => {
  it("is the Codex the same pane lists once the row went", () => {
    const thread = s({ session_id: "019a0000-0000-7000-8000-000000000001", pane_id: "w1:p2", status: "working" });
    expect(waitingSuccessor([thread], waiting)).toBe(thread);
  });

  it("follows only a unique same-machine successor, even when the pane was reused", () => {
    const alias = s({ session_id: "thread", agent: "example", aliases: [waiting.session_id] });
    const other = { ...alias, session_id: "other", machine_id: "elsewhere" };
    const reused = s({ pane_id: waiting.pane_id });
    expect(waitingSuccessor([reused, alias, other], waiting)).toBe(alias);
    expect(waitingSuccessor([other], waiting)).toBeUndefined();
    expect(waitingSuccessor([alias, waiting], waiting)).toBeUndefined();
    expect(waitingSuccessor([reused, alias, { ...alias, session_id: "two" }], waiting)).toBeUndefined();
    expect(waitingSuccessor([reused, { ...reused, session_id: "two" }], waiting)).toBeUndefined();
    expect(waitingSuccessor([{ ...reused, aliases: ["unrelated"] }], waiting)).toBeUndefined();
    const current = { ...waiting, session_id: "stable" };
    expect(waitingSuccessor([reused], current)).toBeUndefined();
    expect(waitingSuccessor([reused, { ...current, awaiting_first_message: false }], current)).toBeUndefined();
  });

  it("waits for coverage or removal before following a replacement", () => {
    const alias = s({ aliases: [waiting.session_id] });
    const partial = sessionRefreshed([alias], [waiting], false, false);
    expect(waitingSuccessor(partial, waiting)).toBeUndefined();
    const delta = new SessionDelta();
    delta.add([alias], []);
    expect(waitingSuccessor(delta.apply([waiting]), waiting)).toBeUndefined();
    delta.add([], [waiting.session_id]);
    expect(waitingSuccessor(delta.apply([waiting]), waiting)).toBe(alias);
    expect(waitingSuccessor(sessionSnapshot([alias], partial, true), waiting)).toBe(alias);
  });

  it("is nothing while the row waits, for another pane, or an agent that stopped", () => {
    expect(waitingSuccessor([waiting], waiting)).toBeUndefined();
    expect(waitingSuccessor([s({ session_id: "t2", pane_id: "w1:p3" })], waiting)).toBeUndefined();
    expect(waitingSuccessor([s({ session_id: "t3", pane_id: "w1:p2", status: "offline" })], waiting)).toBeUndefined();
    expect(waitingSuccessor([s({ session_id: "t4", pane_id: "w1:p2", agent: "claude" })], waiting)).toBeUndefined();
    expect(waitingSuccessor([s({ session_id: "t5", pane_id: "w1:p2" })], { ...waiting, pane_id: undefined })).toBeUndefined();
  });
});

describe("a waiting Codex's row", () => {
  it("says it waits for its first message", () => {
    expect(waitsForFirstMessage(waiting)).toBe(true);
    expect(waitsForFirstMessage(s({}))).toBe(false);
    expect(rowReason(waiting)).toBe("等第一条消息");
  });
});
