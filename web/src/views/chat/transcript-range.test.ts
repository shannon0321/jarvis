import { afterEach, describe, expect, it, vi } from "vitest";
import { setPairedToken } from "../../lib/api";
import type { Item, ItemsPage } from "../../lib/types";
import { transcriptRange } from "./transcript-range";

await vi.hoisted(async () => (await import("../../test-support/memory-storage")).installMemoryStorage());

describe("transcriptRange seq-only seek", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function makeRange(opened: { before: ItemsPage; after: ItemsPage }[]) {
    const token = Symbol("opened");
    return {
      token,
      range: transcriptRange("/sessions/box/main/items", {
        history: () => "h1",
        laterCursor: () => undefined,
        acceptHistory: () => true,
        open: (before, after) => {
          opened.push({ before, after });
          return token;
        },
        append: () => token,
        publish: () => {},
      }),
    };
  }

  it("accepts a seq-only anchor matching an exact item or folded range, and rejects a missing seq", async () => {
    setPairedToken("demo");
    const pageFor = (beforeItems: Item[], toSeq: number) =>
      vi.fn(async (url: string) => {
        const u = new URL(url, "http://example.test");
        if (u.searchParams.has("before_seq")) {
          return Response.json({ items: beforeItems, from_seq: 0, to_seq: toSeq, has_more: false, history: "h1" });
        }
        return Response.json({ items: [], from_seq: toSeq, to_seq: toSeq, has_more: false, more_after: false, history: "h1" });
      });

    // Exact seq match with empty id (dispatch feed after_seq jump).
    const opened: { before: ItemsPage; after: ItemsPage }[] = [];
    vi.stubGlobal("fetch", pageFor([{ id: "msg-42#0", seq: 42, role: "assistant", kind: "text", text: "Dispatched" }], 42));
    const { token, range } = makeRange(opened);
    expect(await range.seek({ id: "", seq: 42, history: "h1" }, new AbortController().signal)).toBe(token);
    expect(opened).toHaveLength(1);

    // Folded work range whose fold covers target.seq.
    const foldItem: Item = { id: "fold-40", seq: 40, role: "assistant", kind: "tool_use", fold: { through_seq: 42, items: 3, tools: 3, thoughts: 0 } };
    vi.stubGlobal("fetch", pageFor([foldItem], 42));
    expect(await range.seek({ id: "", seq: 42, history: "h1" }, new AbortController().signal)).toBe(token);
    expect(opened).toHaveLength(2);

    // Missing seq still fails cleanly.
    vi.stubGlobal("fetch", pageFor([{ id: "msg-41#0", seq: 41, role: "assistant", kind: "text", text: "Earlier" }], 42));
    expect(await range.seek({ id: "", seq: 42, history: "h1" }, new AbortController().signal)).toBe("failed");
  });
});
