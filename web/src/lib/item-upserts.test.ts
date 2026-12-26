import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import historySamples from "../../../spec/fixtures/wire/items.json";
import { setToken } from "./api";
import { readItemsPage, transcriptItems } from "./item-upserts";

function reply(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function parts(body: unknown) {
  const bytes = new TextEncoder().encode(JSON.stringify(body));
  const split = bytes.indexOf(0xf0) + 2;
  return [bytes.slice(0, split), bytes.slice(split)].map((data, index) => ({
    item_fragment: { index, total: 2, digest: "same-page", data: btoa(String.fromCharCode(...data)) },
  }));
}

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => { storage.set(key, value); },
    removeItem: (key: string) => { storage.delete(key); },
  });
});
afterEach(() => vi.unstubAllGlobals());

describe("bounded transcript pages", () => {
  const path = "/sessions/m/chat/items?turns=2";
  const page = { items: [{ id: "large", seq: 10, role: "assistant", kind: "text", text: "UTF-8 前😀 preserved" }],
    to_seq: 20, has_more: true, history: "fixture", partial: true };

  it.each(["items_continuity", "items_http_partial", "items_http_after", "items_fold_range", "items_folded_activity_range"])(
    "keeps the hub's metadata and rows in %s", async (name) => {
      const { input } = historySamples.find((sample) => sample.name === name)!;
      vi.stubGlobal("fetch", vi.fn(async () => reply(input)));
      expect(await readItemsPage(path)).toEqual(input);
    },
  );

  it("normalizes null legacy items while preserving absent metadata and unknown fields", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => reply({ items: null, extra: true })));
    expect(await readItemsPage(path)).toEqual({ items: [], extra: true });
  });

  it("keeps decision-only receipts and invalidates positions when echo identifiers are malformed", async () => {
    const accepted = { id: "a", seq: 1, role: "user", kind: "text", receipt: { decisions: [{ id: "choice" }] } };
    const invalid = { ...accepted, id: "b", seq: 2, client_msg_id: [] };
    vi.stubGlobal("fetch", vi.fn(async () => reply({ items: [accepted, invalid], from_seq: 0, to_seq: 2 })));
    expect(await readItemsPage(path)).toMatchObject({ items: [accepted], partial: true, invalidRows: true });
  });

  it.each([{ items: [], from_seq: 4, to_seq: 2 }, { items: [], partial: "no" }])("rejects malformed page metadata %j", async body => {
    vi.stubGlobal("fetch", vi.fn(async () => reply(body)));
    await expect(readItemsPage(path)).rejects.toThrow();
  });

  it("negotiates fragments and exposes a page only when all parts are read", async () => {
    setToken("synthetic-token");
    const requests: string[] = [];
    const replies = parts(page);
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
      expect(new Headers(init.headers).get("X-Persona-Features")).toBe("session_item_upserts_v1");
      requests.push(url);
      return reply(replies[requests.length - 1]);
    }));
    expect(await readItemsPage(path)).toEqual(page);
    expect(requests).toEqual([`/api/v1${path}`, `/api/v1${path}&item_part=1&item_digest=same-page`]);
  });

  it("restarts from the page when a source changes before the next part", async () => {
    const [first] = parts(page);
    const replacement = { ...page, history: "replacement", items: [] };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(reply(first))
      .mockResolvedValueOnce(reply({ code: "item_page_changed", error: "Page changed" }, 409))
      .mockResolvedValueOnce(reply(replacement));
    vi.stubGlobal("fetch", fetcher);
    expect(await readItemsPage(path)).toEqual(replacement);
    expect(fetcher).toHaveBeenCalledTimes(3);
  });
});

it("drops invalid row identities and safely projects adjacent fold data", () => {
  const text = { id: "reply", seq: 1, role: "assistant", kind: "text" };
  const fold = { id: "fold:2", seq: 2, role: "assistant", kind: "fold",
    fold: { through_seq: 3, tool_names: [null, "Read"], images: [null], usage: [null], changes: null, tasks: false } };
  const projected = transcriptItems([null, text, { ...fold, fold: null }, fold]);
  expect(projected).toHaveLength(2);
  expect(projected[0]).toBe(text);
  expect(projected[1].fold).toEqual({ through_seq: 3, tool_names: ["Read"], images: [], usage: [], changes: null, tasks: undefined, sources: undefined });
});
