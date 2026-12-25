import { describe, expect, it } from "vitest";
import { displayLines, drawnFeed, sentByPersona, type FeedItem } from "./feed";
import { chatLines } from "./chat-lines";
import type { Item } from "./types";

// a local noon, so a few minutes either way stay the same day in any time zone
const t0 = new Date(2026, 10, 8, 12, 0, 0).getTime();
const at = (ms: number) => new Date(t0 + ms).toISOString();
const persona = (id: string, ref: string, ms: number, extra: Record<string, unknown> = {}, conversation = "c1"): FeedItem => ({
  id, conversation, at: at(ms), kind: "routed", ref, body: { text: "把内存降下来\n背景：…", from: "assistant", ...extra },
});
const user = (id: string, ref: string, ms: number): FeedItem => ({ id, conversation: "c1", at: at(ms), kind: "routed", ref, body: { text: "顺便看看日志" } });

describe("sent to agents (#1542)", () => {
  it("is Persona's only when the hub marked it", () => {
    expect(sentByPersona(persona("a", "t", 0))).toBe(true);
    expect(sentByPersona(user("b", "t", 0))).toBe(false);
    // an interrupt from a hub before #1542 has no from: drawn as it was
    expect(sentByPersona({ ...user("c", "t", 0), body: { text: "先停", interrupted: true } })).toBe(false);
    expect(sentByPersona({ id: "d", conversation: "c1", at: at(0), kind: "report", ref: "t", body: { from: "assistant" } })).toBe(false);
  });

  it("keeps direct messages while suppressing assistant routed echoes", () => {
    const feed = [
      persona("echo", "t1", 1),
      { ...persona("anchored", "t1", 2), after_seq: 10 },
      user("said", "t1", 3),
      persona("handoff", "t1", 4, { new_agent: "w1" }),
    ];
    const ids = displayLines([], feed).filter((line) => line.kind === "feed").map((line) => line.item.id);
    expect(ids).toEqual(["said"]);
  });
});

// A task's card comes once, when it is handed out (#8237): its receipts, its Agent's reports and its reviews stay in the
// feed for the trays and are not among the chat's lines; everything else is, in order.
describe("what a Persona conversation draws of its feed", () => {
  it("leaves out how a task goes on", () => {
    const kinds = ["plan", "task", "receipt", "answered", "report", "routed", "review", "message", "today"];
    const items = kinds.map((kind, i): FeedItem => ({ id: `f${i}`, conversation: "c1", at: at(i * 1000), kind, ref: "t1" } as FeedItem));
    expect(drawnFeed(items).map((i) => i.kind)).toEqual(["plan", "task", "answered", "routed"]);
    expect(displayLines([], items).map((l) => (l.kind === "feed" ? l.item.kind : l.kind))).not.toContain("receipt");
  });

  it("shows the Main supervision reply while suppressing its routed echoes", () => {
    // i18n-ignore: wire markers for supervision round
    const supIn: Item = { id: "s1#0", seq: 1, role: "user", kind: "text", ts: at(10_000), text: '📋 督办：你派出去的任务有 1 个要你处理\n<persona-supervision level="triage" />\n这是 Persona 的督办消息\ncheck' };
    const supRead: Item = { id: "s2#0", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "f1", tool_name: "Read", tool_input: { file_path: "/tmp/fictional.txt" } };
    const supRes: Item = { id: "s3#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "f1", text: "Fictional text" };
    const supSilent: Item = { id: "s4#0", seq: 4, role: "assistant", kind: "text", text: "Nothing to change." };
    const userTurn: Item = { id: "u1#0", seq: 5, role: "user", kind: "text", ts: at(60_000), text: "Real user request" };
    const userReply: Item = { id: "a1#0", seq: 6, role: "assistant", kind: "text", text: "Done." };

    const lines = chatLines([supIn, supRead, supRes, supSilent, userTurn, userReply], { role: "main" });
    expect(lines[0]).toMatchObject({ kind: "segment", seg: { answer: { text: "Nothing to change." } } });

    const feed = [
      persona("during-silent-sup", "t1", 20_000),
      user("user-card-msg", "t1", 25_000),
      persona("during-user-turn", "t2", 70_000),
    ];
    const displayed = displayLines(lines, feed);
    // Main shows the report and reply as a normal conversation segment.
    expect(displayed.some((r) => r.kind === "chat" && r.line.kind === "supervision")).toBe(false);
    // Assistant routed echo emitted inside the silent supervision round does not escape to top level.
    expect(displayed.some((r) => r.kind === "feed" && r.item.id === "during-silent-sup")).toBe(false);
    // The user's own card message remains visible.
    expect(displayed.some((r) => r.kind === "feed" && r.item.id === "user-card-msg")).toBe(true);
    expect(displayed.some((r) => r.kind === "feed" && r.item.id === "during-user-turn")).toBe(false);
  });
});

it("does not replay child tool approvals as task decisions in the main chat", () => {
  const answered = (id: string, question: string, answer: string): FeedItem => ({
    id, conversation: "c1", at: at(2000), ref: "t1", kind: "answered", body: { items: [{ question, answer }] },
  });
  const en = answered("tool-en", "Use Bash\nRead a file", "Approved");
  const zh = answered("tool-zh", "使用 Bash", "批准了");
  const plan = answered("plan", "Approve the plan", "Approved");
  const decision = answered("decision", "Use the other branch?", "Use it");
  expect(drawnFeed([en, zh, plan, decision])).toEqual([plan, decision]);
});
