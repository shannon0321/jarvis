import { describe, expect, it } from "vitest";
import { wrapUiActionPrompt } from "./card-action-input";
import { buildBlocks, chatLines } from "./chat-lines";
import { parseUserText, segmentInput } from "./turn-input";
import { segments } from "./turn-segments";
import { type Segment } from "./timeline-types";
import type { Item } from "./types";

const owner: Item = { id: "request#0", seq: 1, role: "user", kind: "text", text: "Check the example", client_msg_id: "example-input" };

describe("segment input presentation", () => {
  it.each([
    ["bubble", owner],
    ["source", { ...owner, source: { kind: "future_source" } }],
    ["peer", { ...owner, from: "Example agent" }],
    ["loop", { ...owner, text: "/loop check the example" }],
    ["injected", { ...owner, injected: { kind: "system", state: "decision_resumed", line: "The decision resumed" } }],
    ["source", { ...owner, source: { kind: "supervision" }, injected: { kind: "system", state: "supervise", line: "Review the task" } }],
  ] satisfies [string, Item][])("projects %s for the same input in history and live", (kind, item) => {
    const [segment] = segments([item]);
    expect(segmentInput(segment).kind).toBe(kind);
    expect(segmentInput(segment, true)).toEqual({ kind: "trace", items: [item] });
  });

  it("keeps a scheduled origin on its card inside a trace", () => {
    const [scheduled] = segments([{ ...owner, source: { kind: "scheduled_task", title: "Weekly checks" } }]);
    expect(segmentInput(scheduled, true).kind).toBe("source");

    const [wake] = segments([{ ...owner, source: { kind: "followup" }, injected: { kind: "followup", state: "wake", line: "Follow-up" } }]);
    expect(segmentInput(wake, true).kind).toBe("trace");
  });

  it("shows synthetic input only in a trace and gives a merged bubble precedence over loop text", () => {
    const action = { ...owner, text: wrapUiActionPrompt("Approve the example") };
    const [segment] = segments([action]);
    expect(segmentInput(segment).kind).toBe("none");
    expect(segmentInput(segment, true)).toEqual({ kind: "trace", items: [action] });

    const [loop] = segments([{ ...owner, text: "/loop check the example" }]);
    const merged: Segment = { ...loop, user: { ...loop.user!, parts: ["/loop check the example", "And report"] } };
    expect(segmentInput(merged).kind).toBe("merged");
  });
});

it("keeps repeated sends and independent image blocks alongside saved photos", () => {
  const first = { ...owner, text: "<attached_images>\n/uploads/a.jpg\n</attached_images>" };
  const second = { ...first, id: "next#0", client_msg_id: "next", seq: 2 };
  const photo: Item = { ...owner, id: "request#media0", kind: "image", image: { mime: "image/jpeg", lazy: true } };
  const separate = { ...photo, id: "request#1" };
  const inline = { ...photo, id: "next#media0", seq: 2, client_msg_id: "next", image: { mime: "image/jpeg", data: "AA==" } };
  const rows = segments([first, photo, separate, second, inline]);
  expect(rows.map((s) => s.user?.photos)).toEqual([["/uploads/a.jpg"], ["/uploads/a.jpg"]]);
  expect(rows.map((s) => s.user?.images)).toEqual([[separate], [inline]]);
});

describe("model-only view feedback in legacy input", () => {
  const feedback = "<persona-view-errors>\nThe view v1 failed its check.\n</persona-view-errors>";
  const response: Item = { id: "reply#0", seq: 2, role: "assistant", kind: "text", text: "Bakery stop added." };

  it("strips an inline prefix and leaves no bubble for feedback alone", () => {
    expect(parseUserText(`${feedback}\nAdd a bakery stop.`).text).toBe("Add a bakery stop.");
    const alone: Item = { id: owner.id, seq: 1, role: "user", kind: "text", text: feedback };
    expect(segments([alone, response]).filter((segment) => segment.user)).toHaveLength(0);
  });

  it("retains only the actual input block and its reply throughout projection", () => {
    const message = { ...owner, id: "request#1", text: "Add a bakery stop." };
    const items = [{ ...owner, text: feedback }, message, response];
    expect(buildBlocks(items)).toMatchObject([{ kind: "turn", turn: { users: [message], answer: response } }]);
    expect(segments(items)).toMatchObject([{ user: { text: message.text }, answer: response }]);
    const lines = chatLines(items, { role: "assistant" });
    expect(lines).toMatchObject([{ kind: "segment", seg: { user: { text: message.text }, answer: response } }]);
    expect(JSON.stringify(lines)).not.toContain("persona-view-errors");
  });
});
