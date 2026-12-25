import { describe, expect, it } from "vitest";
import { agentPath, assignSection, blockView, emptyPrefs, mergeMessages, normalizePrefs, pendingOutgoing, setupHints, type AgentMessage, type Outgoing } from "./agents";
const m = (id: string, pos: number, role = "assistant", text = id, t = pos * 1000): AgentMessage => ({ externalId: id, role, blocks: [{ type: "text", text }], createTimeMs: t, position: pos });

describe("agentPath", () => {
  it("encodes the whole id, '/' and ':' included", () => {
    expect(agentPath("lark-bridge:agent:grok_bot:a1:u-1/")).toBe("/agents/sessions/lark-bridge%3Aagent%3Agrok_bot%3Aa1%3Au-1%2F");
  });
});

describe("mergeMessages", () => {
  it("dedupes by externalId and sorts out-of-order positions", () => {
    const older = [m("x100", 100), m("x102", 102), m("x101", 101)];
    const cur = [m("x102", 102, "assistant", "edited"), m("x103", 103)];
    const r = mergeMessages(older, cur);
    expect(r.map((x) => x.externalId)).toEqual(["x100", "x101", "x102", "x103"]);
    expect(r[2].blocks[0].text).toBe("edited");
  });
});

describe("blockView", () => {
  it("knows text and tool calls and shows anything else raw", () => {
    expect(blockView({ type: "text", text: "hi" })).toEqual({ kind: "text", text: "hi" });
    expect(blockView({ type: "tool-call", name: "Bash" })).toEqual({ kind: "tool", name: "Bash", detail: "" });
    expect(blockView({ type: "tool-call", name: "Bash", input: { cmd: "ls" } }).kind).toBe("tool");
    expect(blockView({ type: "reaction", from: "assistant", emoji: "👍" })).toEqual({ kind: "reaction", emoji: "👍" });
    expect(blockView({ type: "reaction" }).kind).toBe("raw");
    const raw = blockView({ type: "image", url: "u" });
    expect(raw.kind === "raw" && JSON.parse(raw.json)).toEqual({ type: "image", url: "u" });
  });
});

describe("pendingOutgoing", () => {
  const o = (clientId: string, text: string, status: Outgoing["status"], at = 10_000): Outgoing => ({ clientId, text, at, updatedAt: at, status });
  it("drops a sent bubble once the persisted user message shows up, keeps failed / unmatched ones", () => {
    const out = [o("1", "hello", "sent"), o("2", "hello", "sent"), o("3", "x", "failed"), o("4", "later", "sent")];
    const msgs = [m("t1", 1, "user", "hello", 11_000), m("t2", 2, "assistant", "later", 12_000)];
    expect(pendingOutgoing(out, msgs).map((x) => x.clientId)).toEqual(["2", "3", "4"]);
  });
  it("ignores an identical message from long before", () => {
    expect(pendingOutgoing([o("1", "ok", "sent", 1_000_000)], [m("t", 1, "user", "ok", 1000)])).toHaveLength(1);
  });
});

describe("view preferences", () => {
  it("files a session under a section, and takes it out", () => {
    let p = assignSection(assignSection(emptyPrefs(), "c", "w"), "d", "w");
    expect(p.assign).toEqual({ c: "w", d: "w" });
    p = assignSection(p, "d", null);
    expect(p.assign).toEqual({ c: "w" });
  });
  it("normalizes whatever the hub or storage returns", () => {
    expect(normalizePrefs(null)).toEqual(emptyPrefs());
    expect(normalizePrefs({ pins: ["x"] } as never).sections).toEqual([]);
  });
});

describe("setupHints", () => {
  it("gives a failing source's own reason, and prefers a setup hint", () => {
    expect(setupHints([{ source: "a", enabled: true, error: "Not configured yet" }])).toEqual(["Not configured yet"]);
    expect(setupHints([{ source: "b", enabled: true, setup: "no_accounts", error: "x" }])).not.toContain("x");
  });

  it("says what to do for each source that is not set up, nothing for a ready one", () => {
    const h = setupHints([
      { source: "a", enabled: false, setup: "disabled" },
      { source: "b", enabled: true, setup: "no_accounts" },
      { source: "c", enabled: true },
      { source: "d", enabled: true, setup: "later" },
    ]);
    expect(h).toHaveLength(2);
    expect(h[0]).toContain("扩展");
    expect(h[1]).toContain("账号");
  });
});
