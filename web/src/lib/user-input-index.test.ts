import { describe, expect, it } from "vitest";
import historySamples from "../../../spec/fixtures/wire/items.json";
import { chatRowLocator } from "./chat-search";
import { displayLines, type FeedItem } from "./feed";
import { chatLines } from "./chat-lines";
import type { Item } from "./types";
import { indexedNavTicks, userInputRevision, validUserInputIndex, windowUserInputs, type UserInputIndex } from "./user-input-index";
import { navRailMark } from "./nav-rail";

const index: UserInputIndex = { total: 36, history: "fixture", inputs: Array.from({ length: 36 }, (_, i) => ({ id: `input-${i}#0`, seq: i * 2 + 1 })) };
const items: Item[] = index.inputs.slice(-2).flatMap((input) => [
  { ...input, role: "user" as const, kind: "text" as const, text: "A synthetic input\n<persona-context kind=\"context\" title=\"Fixture\">Context data</persona-context>" },
  { id: `answer-${input.seq}#0`, seq: input.seq + 1, role: "assistant" as const, kind: "text" as const, text: "Synthetic answer" },
]);
const locate = (items: Item[]) => chatRowLocator(chatLines(items, { role: "assistant" }).map((line) => ({ id: line.id, line })));
const EMPTY = chatRowLocator([]);

describe("progressive user-input positions", () => {
  it("accepts the input index emitted by the hub", () => {
    const { input } = historySamples.find((sample) => sample.name === "items_user_input_index")!;
    expect(validUserInputIndex(input)).toBe(true);
  });

  it("starts a 678-input history at its latest 50 positions with global ordinals", () => {
    const long: UserInputIndex = { total: 678, history: "fixture", inputs: Array.from({ length: 678 }, (_, i) => ({ id: `long-${i}#0`, seq: i * 4 + 1 })) };
    const window = windowUserInputs(long);
    const ticks = indexedNavTicks(window, EMPTY, []);
    expect(ticks).toHaveLength(50);
    expect(ticks[0]).toMatchObject({ id: "seg:long-628#0", ordinal: 629 });
    expect(ticks.at(-1)?.ordinal).toBe(678);
    expect(window.total).toBe(678);
    expect(long.inputs).toHaveLength(678);
    const earlier = windowUserInputs(long, long.inputs[578].seq);
    expect(indexedNavTicks(earlier, EMPTY, [])).toHaveLength(100);
    expect(indexedNavTicks(earlier, EMPTY, [])[0].ordinal).toBe(579);
    expect(windowUserInputs(long, 1).inputs).toHaveLength(678);
  });

  it("keeps all inputs in short histories and does not grow for non-input pages within the newest 50", () => {
    for (const total of [0, 1, 2, 36, 49, 50]) {
      const short = { ...index, total, inputs: Array.from({ length: total }, (_, i) => ({ id: `short-${i}`, seq: i + 1 })) };
      expect(windowUserInputs(short).inputs).toHaveLength(total);
    }
    const long = { ...index, total: 300, inputs: Array.from({ length: 300 }, (_, i) => ({ id: `long-${i}`, seq: i * 10 + 1 })) };
    expect(windowUserInputs(long, 2999).inputs).toHaveLength(50);
    expect(windowUserInputs(long, 2800).inputs).toHaveLength(50);
    expect(windowUserInputs(long, 2500).inputs).toHaveLength(50);
    expect(windowUserInputs(long, 2499).inputs).toHaveLength(50);
    expect(windowUserInputs(long, 2491).inputs).toHaveLength(51);
  });

  it("draws the server total with only the newest two input bodies loaded", () => {
    const ticks = indexedNavTicks(index, locate(items), items);
    expect(ticks).toHaveLength(index.total);
    expect(ticks[0]).toMatchObject({ id: "seg:input-0#0", seq: 1, ordinal: 1, preview: "" });
    expect(ticks[0].lineId).toBeUndefined();
    expect(ticks[35].lineId).toBeDefined();
    expect(ticks[35].preview).toBe("A synthetic input");
    expect(ticks.every((_, i) => navRailMark(i, ticks.length, 35, null).width === 6)).toBe(true);
  });
  it("refreshes from raw queued entries without rescanning for tool frames", () => {
    const queued: Item = { id: "queued#0", seq: 80, role: "user", kind: "text", queued: true, text: "Another synthetic input" };
    expect(userInputRevision(items)).toBe("input-35#0");
    expect(userInputRevision([...items, queued])).toBe(queued.id);
    expect(userInputRevision([...items, queued, { id: "tool-image", seq: 81, role: "user", kind: "image", tool_use_id: "tool" }])).toBe(queued.id);
  });

  it("preserves the loaded attachment-only preview while the server sends positions only", () => {
    const image: Item = { id: "picture#0", seq: 1, role: "user", kind: "image", image: { mime: "image/png", lazy: true } };
    const imageIndex: UserInputIndex = { total: 1, history: "fixture", inputs: [{ id: image.id, seq: 1 }] };
    expect(indexedNavTicks(imageIndex, locate([image]), [image])[0]).toMatchObject({ preview: "", attachmentsOnly: 1, lineId: "seg:picture#0" });
  });

  it("uses stable identities rather than text and recognizes unloaded targets", () => {
    expect(locate(items).input(index.inputs[0].id)).toBeUndefined();
    expect(locate(items).input(index.inputs[35].id)?.id).toBe("seg:input-35#0");
    expect(locate([{ ...items[0], id: "input-34#1" }]).input(index.inputs[34].id)?.id).toBe("seg:input-34#1");
  });
  it("never accepts a partial count, duplicate identities or unordered sequences", () => {
    expect(validUserInputIndex(index)).toBe(true);
    expect(validUserInputIndex({ ...index, inputs: index.inputs.slice(-2) })).toBe(false);
    expect(validUserInputIndex({ ...index, total: -1 })).toBe(false);
    expect(validUserInputIndex({ ...index, inputs: index.inputs.map(() => index.inputs[0]) })).toBe(false);
    expect(validUserInputIndex({ ...index, inputs: [...index.inputs].reverse() })).toBe(false);
    expect(validUserInputIndex({ total: 1, inputs: [null], history: "bad" })).toBe(false);
    expect(validUserInputIndex({ total: 0, inputs: [], history: "empty" })).toBe(true);
  });
});

it("indexes the entire segmented rail, keeping repeated block IDs and global ordinals separate", () => {
  const inputs = Array.from({ length: 730 }, (_, i) => ({
    seq: i + 1, id: (i >= 715 ? "segment:new:" : "") + "entry-" + (i % 715) + "#0",
  }));
  const page = windowUserInputs({ inputs, total: inputs.length, history: "logical", logical_segments: 2 });
  const items: Item[] = [0, 7, 599, 704, 715, 722, 729].map((i) => ({
    ...inputs[i], id: inputs[i].id.replace("#0", "#1"), role: "user", kind: "text", text: "same",
  }));
  const locator = locate(items);
  const ticks = indexedNavTicks(page, locator, items);
  for (const item of items) {
    const input = inputs[item.seq - 1];
    expect(locator.input(input.id)?.id).toBe(`seg:${item.id}`);
    expect(locator.item(items, item.id)).toBe(`seg:${item.id}`);
    expect(ticks[item.seq - 1]).toMatchObject({ ordinal: item.seq, lineId: `seg:${item.id}` });
  }
  expect(ticks.filter((tick) => tick.segmentStart)).toEqual([expect.objectContaining({ segmentStart: 2, ordinal: 716 })]);
  expect(ticks[1].lineId).toBeUndefined();
});

it("uses Feed's merged row and lands a supervision wake on its report card's row", () => {
  const initial: Item = { id: "question#0", seq: 1, role: "user", kind: "text", text: "First", ts: "2026-01-01T00:00:00Z" };
  const queued: Item = { ...initial, id: "queued#1", seq: 2, text: "Second", queued: true };
  const picture: Item = { id: "picture#0", seq: 3, role: "user", kind: "image", image: { mime: "image/png", lazy: true } };
  const hidden: Item = { ...initial, id: "hidden#0", seq: 5, source: {
    kind: "supervision", origin: { kind: "supervision", transport: "relay", visibility: "internal", notify: "silent" },
  }, turn_visibility: "archived" };
  const [line] = chatLines([initial, { id: "answer#0", seq: 4, role: "assistant", kind: "text", text: "Answer" }], { role: "assistant" });
  if (line.kind !== "segment" || !line.seg.user) throw new Error("Expected a user segment");
  const merged = { ...line, seg: { ...line.seg, user: { ...line.seg.user, rawInput: [initial, queued, picture], images: [picture] } } };
  const task: FeedItem = { id: "task", conversation: "example", kind: "task", at: "2026-01-01T00:01:00Z", after_seq: 4, body: {} };
  const rows = displayLines([merged, ...chatLines([hidden], { role: "main" })], [task]);
  const locator = chatRowLocator(rows);
  const items = [initial, queued, picture, hidden];
  const positions = [initial, { ...queued, id: "queued#0" }, picture, hidden];
  const ticks = indexedNavTicks({ inputs: positions, total: 4, history: "fixture" }, locator, items);
  expect(locator.input(queued.id)?.line).not.toBe(merged);
  expect(ticks.map(({ lineId }) => lineId)).toEqual([line.id, line.id, line.id, "seg:hidden#0"]);
  expect(ticks[1].preview).toBe("Second");
  expect(ticks[2]).toMatchObject({ preview: "", attachmentsOnly: 1 });
  expect(locator.item(items, queued.id)).toBe(line.id);
  expect(locator.item(items, hidden.id)).toBe("seg:hidden#0");
});

it("exposes all 730 inputs when the activated successor has no genuine inputs", () => {
  const inputs = Array.from({ length: 730 }, (_, i) => ({ id: "old-" + i, seq: i + 1 }));
  const index = { inputs, total: 730, history: "generation", logical_segments: 2 };
  expect(windowUserInputs(index).inputs).toHaveLength(730);
  expect(validUserInputIndex({ ...index, logical_segments: "2" })).toBe(false);
  expect(windowUserInputs({ ...index, logical_segments: undefined, inputs: [...inputs.slice(1), { id: "segment:demo:x", seq: 731 }] }).inputs).toHaveLength(50);
});
