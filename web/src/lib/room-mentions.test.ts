import { describe, expect, it } from "vitest";
import { addressRanges, matchAddresses } from "./inline-mentions";
import { findRoomMentions, roomMentionTargets } from "./room-mentions";
import type { RoomRow } from "./types";

const ME = "side_a", BOB = "side_b", CAROL = "side_c";
const room = (people: RoomRow["people"]): Pick<RoomRow, "me" | "people"> => ({ me: ME, people });

describe("roomMentionTargets and findRoomMentions", () => {
  const base = room([
    { side: ME, name: "Alice", assistant: "Friday", hue: "orange", human_mention: "@Alice" },
    { side: BOB, name: "林小满", assistant: "Kira", hue: "teal", human_mention: "@林小满" },
  ]);

  it("highlights both human and assistant mentions, marking local owner mentions with me", () => {
    const targets = roomMentionTargets(base);
    const hits = findRoomMentions("@林小满 请看一下，顺便叫 @Kira 和 ＠Alice 一起核对", targets);
    expect(hits.map((h) => [h.target.label, h.target.kind, Boolean(h.target.me)])).toEqual([
      ["@林小满", "person", false],
      ["@Kira", "assistant", false],
      ["@Alice", "person", true],
    ]);
  });

  it("resolves exact-tie @Name to assistant and @ Name to person, and prefers longest qualified match", () => {
    const clash = room([
      { side: ME, name: "Alice", assistant: "Friday", hue: "orange", human_mention: "@Alice" },
      { side: BOB, name: "Bob", assistant: "Kira", hue: "teal", human_mention: "@Bob" },
      { side: CAROL, name: "Kira", assistant: "Otto", hue: "purple", human_mention: "@ Kira" },
    ]);
    const hits = findRoomMentions("@ Kira please ask @Kira and @Kira (Bob) to check", roomMentionTargets(clash));
    expect(hits.map((h) => [h.target.label, h.target.kind])).toEqual([
      ["@ Kira", "person"],
      ["@Kira", "assistant"],
      ["@Kira (Bob)", "assistant"],
    ]);
  });

  it("ignores emails and partial word tokens", () => {
    const targets = roomMentionTargets(base);
    expect(findRoomMentions("Email me@example.com or word@Alice or @Alice2 without hitting", targets)).toEqual([]);
  });

  it("respects server-supplied human_mentions side IDs when present", () => {
    const targets = roomMentionTargets(base, [ME]);
    const hits = findRoomMentions("@林小满 and @Alice and @Kira", targets);
    expect(hits.map((h) => [h.target.label, h.target.kind])).toEqual([
      ["@Alice", "person"],
      ["@Kira", "assistant"],
    ]);
  });
});

describe("matchAddresses and addressRanges", () => {
  const rows = [
    { id: ME, group: "Assistants", name: "Friday", detail: "your assistant", insert: "@Friday " },
    { id: BOB, group: "Assistants", name: "Kira", detail: "林小满's assistant", insert: "@Kira " },
    { id: "person-" + BOB, group: "People", name: "林小满", detail: "Member", insert: "@林小满 " },
    { id: "person-" + ME, group: "People", name: "Alice", detail: "you", insert: "@Alice " },
    { id: "person-" + CAROL, group: "People", name: "Kira", detail: "Member", insert: "@ Kira " },
  ];

  it("matches CJK substrings, leading-space namesake queries, and ranks name matches ahead of detail matches without splitting groups", () => {
    expect(matchAddresses(rows, "小满").map((r) => r.id)).toEqual(["person-" + BOB, BOB]);
    expect(matchAddresses(rows, " K").map((r) => r.id)).toEqual(["person-" + CAROL, BOB]);
    expect(matchAddresses(rows, "Kira").map((r) => r.group)).toEqual(["Assistants", "People"]);
  });

  it("never produces overlapping addressRanges when an address contains an internal @", () => {
    const qualified = [
      { insert: "@Blue (Bob @Studio) " },
      { insert: "@Studio " },
    ];
    const ranges = addressRanges("@Blue (Bob @Studio) hello @Studio", qualified);
    expect(ranges.map((r) => [r.start, r.end])).toEqual([[0, 19], [26, 33]]);
  });
});
