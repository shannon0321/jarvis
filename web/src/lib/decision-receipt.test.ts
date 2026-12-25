// What the hub says of a decision, from its own samples (spec/fixtures/wire): the record in Main's feed and the message Main hears it by. Main shows
// it once, in the message's place as soon as that is there.
import { expect, it } from "vitest";
import feedSamples from "../../../spec/fixtures/wire/feed.json";
import itemSamples from "../../../spec/fixtures/wire/items.json";
import { chatLines } from "./chat-lines";
import { ownersAnswers, recordedAnswers } from "./decision-receipt";
import { displayLines, type FeedItem } from "./feed";
import type { Item } from "./types";

const sample = <T>(samples: readonly { name: string; input: unknown }[], name: string) => (samples.find((s) => s.name === name)!.input as { items: T[] }).items;
const records = sample<FeedItem>(feedSamples, "feed_answered_items"), messages = sample<Item>(itemSamples, "items_answered_decisions");
const [asked, summed, decided] = records, [relayed, resumed] = messages;
const said = (seq: number, text: string): Item => ({ id: `said-${seq}#0`, seq, role: "user", kind: "text", text, ts: "2026-01-02T03:04:05Z" });
/** Main, top to bottom: what the hub's records and messages of decisions tell, and the words between them. */
const main = (items: Item[], feed: FeedItem[]) => displayLines(chatLines(items, { role: "assistant" }), feed).flatMap((row): string[] => {
  if (row.kind === "feed") return [`record ${recordedAnswers(row.item).map(({ id }) => id).join()}`];
  const user = row.kind === "chat" && row.line.kind === "segment" ? row.line.seg.user : undefined;
  return user ? [user.injected?.decisions ? `message ${user.injected.decisions.map(({ id }) => id).join()}` : user.text] : [];
});

it("reads every question of a record with its answer, and one from before they were kept by its summary", () => {
  expect(recordedAnswers(asked)).toMatchObject([{ id: "ix_example", question: "第一步放在哪里？", answer: "放到独立仓库（推荐）\n先只迁一个", todo_id: "todo_example" }, { id: "ix_example", answer: "example-plugin" }]);
  expect(recordedAnswers(summed)).toMatchObject([{ id: "feed_2", question: "使用 Bash", answer: "批准了", todo_id: "todo_example" }]);
  expect(recordedAnswers(decided)).toMatchObject([{ id: "odc_port", action_id: "o1", note: "Behind the proxy", todo_id: "todo_example" }, { id: "odc_day", action_id: "__custom__", todo_id: undefined }]);
  expect(recordedAnswers({ ...summed, body: {} })).toEqual([]);
});

it("shows a record from the moment it is there, and the message in its place once Main has it", () => {
  const feed = [{ ...decided, after_seq: 18 }];
  const before = [said(18, "Go on")];
  expect(main(before, feed)).toEqual(["Go on", "record odc_port,odc_day"]);
  expect(main([...before, resumed], feed)).toEqual(["Go on", "message odc_port,odc_day"]);
});

it("keeps what no message tells: an answer to an Agent, the rest of what was sent together, and one given anew", () => {
  const rest = { ...resumed, injected: { ...resumed.injected!, decisions: resumed.injected!.decisions!.slice(0, 1) } };
  expect(main([rest], [{ ...decided, after_seq: 18 }]).filter((row) => row.startsWith("record"))).toEqual(["record odc_day"]);
  expect(main([relayed, resumed], [{ ...asked, after_seq: 11 }])).toContain("record ix_example,ix_example");
  // asked and answered again after the message: it says nothing of that
  expect(main([resumed], [{ ...decided, after_seq: 25 }])).toEqual(["message odc_port,odc_day", "record odc_port,odc_day"]);
});

it("tells the owner's answers from what somebody else settled", () => {
  expect([ownersAnswers(relayed.injected!.decisions!), ownersAnswers(resumed.injected!.decisions!)]).toEqual([true, true]);
  expect([ownersAnswers([{ id: "a", status: "cancelled" }]), ownersAnswers([{ id: "a", answer: "Yes", status: "resolved_externally" }]), ownersAnswers([])]).toEqual([false, false, false]);
});
