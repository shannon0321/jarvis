import { expect, it } from "vitest";
import { chatLines } from "./chat-lines";
import { projectInputs, type LocalInput } from "./timeline-inputs";
import type { Item } from "./types";

function input(id: string, order: number, seq?: number): LocalInput {
  return { clientMessageID: id, localOrder: order, logicalInputSeq: seq, afterSeq: 13162, delivery: "sent",
    msg: { id: "pending:" + id, text: "Same prompt", contexts: [], images: [] } };
}

it("keeps the first reply between queued inputs and collapses the same operation across rollover", () => {
  const first = input("first", 1, 13163);
  const second = input("second", 2);
  const reply: Item = { id: "segment:next:answer", seq: 13164, role: "assistant", kind: "text", text: "Reply" };
  const local = [second, first];
  const before = chatLines(projectInputs([reply], local), { role: "assistant" });
  expect(before.map((line) => line.id)).toEqual(["input:first", "input:second"]);
  expect(before[0]).toMatchObject({ seg: { answer: reply } });
  const queued: Item = { id: "queued", seq: 13162, role: "user", kind: "text", text: "Same prompt", queued: true, client_msg_id: "first" };
  const applied = { ...queued, id: "segment:next:input", seq: 13163, queued: false };
  const during = chatLines(projectInputs([applied, reply], local), { role: "assistant" });
  expect(during.map((line) => line.id)).toEqual(before.map((line) => line.id));
  expect(during[0]).toMatchObject({ seg: { answer: reply } });
  const next = { ...applied, id: "segment:next:second", seq: 13165, client_msg_id: "second" };
  const after = chatLines(projectInputs([queued, applied, reply, next], local), { role: "assistant" });
  expect(after.map((line) => line.id)).toEqual(before.map((line) => line.id));
  expect(after[0]).toMatchObject({ seg: { user: { id: applied.id, input: { delivery: "recorded" } }, answer: reply } });
});
