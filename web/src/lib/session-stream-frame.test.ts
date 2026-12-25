import { expect, it } from "vitest";
import { decodeSessionStream } from "./session-stream-frame";
import { SessionTextStreams } from "./session-text-streams";

const address = { machine_id: "mac", session_id: "chat" };
const item = { id: "one", seq: 1, kind: "text", role: "assistant" };

it("keeps the parser's rows and marks coverage partial when the original batch contains a bad row", () => {
  const frame = { ...address, type: "items", from_seq: 0, to_seq: 2, item_cursor: "epoch:2" };
  expect(decodeSessionStream({ ...frame, items: [item, null] })).toMatchObject({
    type: "items", machineID: "mac", sessionID: "chat",
    event: { items: [item], invalidRows: true, partial: true, from_seq: 0, to_seq: 2, item_cursor: "epoch:2" },
  });
  expect(decodeSessionStream({ ...frame, items: null })).toMatchObject({
    type: "items", event: { items: [], from_seq: 0, to_seq: 2 },
  });
  expect(decodeSessionStream({ ...frame, items: [], from_seq: 3 })).toBeUndefined();
  expect(decodeSessionStream({ ...frame, items: "invalid" })).toBeUndefined();
  expect(decodeSessionStream({ ...frame, items: [], to_seq: "2" })).toBeUndefined();
});

it("cancels only the addressed partial text observation and accepts explicit empty text", () => {
  const streams = new SessionTextStreams();
  function receive(frame: Record<string, unknown>) {
    const decoded = decodeSessionStream(frame);
    if (!decoded || (decoded.type !== "text_patch" && decoded.type !== "cancel_patch")) return;
    const key = `${decoded.machineID}/${decoded.sessionID}`;
    if (decoded.type === "cancel_patch") return streams.drop(key);
    return streams.apply(key, decoded.offset, decoded.text, decoded.more);
  }

  const patch = { ...address, type: "text_patch" };
  expect(receive({ ...patch, offset: 0, text: "前", more: true })).toBeUndefined();
  expect(receive({ ...patch, session_id: "other", offset: 0, text: "abc", more: true })).toBeUndefined();
  expect(receive({ ...patch, offset: 3, text: "", more: "false" })).toBeUndefined();
  expect(receive({ ...patch, offset: 3, text: "old" })).toBeUndefined();
  expect(receive({ ...patch, session_id: "other", offset: 3, text: "d" })).toBe("abcd");
  expect(receive({ ...patch, offset: 0, text: "" })).toBe("");
});

it("publishes complete UTF-8 observations and requires a reset after a lost prefix", () => {
  const streams = new SessionTextStreams();
  expect(streams.apply("a", 0, "猫", true)).toBeUndefined();
  expect(streams.apply("a", 3, "!", false)).toBe("猫!");
  expect(streams.apply("a", 4, "a", false)).toBe("猫!a");
  expect(streams.apply("b", 4, "b", false)).toBeUndefined();
  streams.clear();
  expect(streams.apply("a", 5, "b", false)).toBeUndefined();
  expect(streams.apply("a", 0, "rewrite", false)).toBe("rewrite");
  expect(streams.apply("a", 0, "", false)).toBe("");
});

it("decodes legacy full text and recognized turn positions while allowing an unknown phase", () => {
  expect(decodeSessionStream({ ...address, type: "delta", text: "" })).toMatchObject({ type: "delta", text: "" });
  expect(decodeSessionStream({
    ...address, type: "delta", text: "now", turn: 4, rev: 0, phase: "future", native_input_id: "native", input_seq: 2,
  })).toMatchObject({ type: "delta", anchor: { turn: 4, rev: 0, nativeInputID: "native", inputSeq: 2 }, phase: undefined });
  expect(decodeSessionStream({ ...address, type: "turn.ended", turn: 4, client_msg_id: "owner", input_seq: "bad" }))
    .toMatchObject({ type: "turn.ended", turn: 4, input: { clientMessageID: "owner", inputSeq: undefined } });
  expect(decodeSessionStream({ ...address, type: "turn.ended", turn: 1.5 })).toBeUndefined();
  expect(decodeSessionStream({ ...address, type: "delta", text: [] })).toBeUndefined();
  expect(decodeSessionStream({ ...address, type: "turn.future", turn: 4 })).toBeUndefined();
});

it("keeps valid session revisions when others in the same batch are malformed", () => {
  expect(decodeSessionStream({ type: "revs", machine_id: "mac", revs: { chat: 0, next: 7, bad: "7", fraction: 2.5 } }))
    .toEqual({ type: "revs", machineID: "mac", revs: { chat: 0, next: 7 } });
  expect(decodeSessionStream({ type: "revs", machine_id: "mac", revs: [1] })).toBeUndefined();
});
