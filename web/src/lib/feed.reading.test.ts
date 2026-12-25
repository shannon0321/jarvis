import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setPairedToken } from "./api";
import { conversationCards } from "./assistant-views";
import { conversationHeaders, getFeedState, handledLater, loadFeed, type FeedItem } from "./feed";
import { chooseManager, noteConversation, resetManagerChoice, setRosterDefault } from "./manager-choice";
import { getState, reset } from "./store";
import type { Session } from "./types";

await vi.hoisted(async () => (await import("../test-support/memory-storage")).installMemoryStorage());

const conversation = "demo-cursor-conversation";
const oldAt = Date.parse("2026-11-01T00:00:00Z");
const card = (id: string, at: number, old = false): FeedItem => ({ id, conversation, at: new Date(at).toISOString(), kind: "routed", ref: "demo-cursor-inbox", body: { text: old ? "Older progress" : "Synthetic progress" } });
const fullPage = Array.from({ length: 500 }, (_, i) => card("old-" + i, oldAt + i * 1000, true));
const query = (url: string) => new URL(url, "http://example.test").searchParams;

beforeEach(() => {
  setPairedToken("demo");
  setRosterDefault("assistant");
});
afterEach(() => {
  reset();
  resetManagerChoice();
  vi.unstubAllGlobals();
});

describe("feed snapshot cursors", () => {
  it("passes a full updated-old page and reaches newer progress instead of repeating its old timestamps", async () => {
    const previous = card("demo-previous", oldAt + 86_400_000);
    const next = card("demo-next-progress", oldAt + 2 * 86_400_000);
    const urls: URL[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const u = new URL(url, "http://example.test");
      if (!u.pathname.endsWith("/feed")) return Response.json({});
      urls.push(u);
      if (urls.length === 1) return Response.json({ items: [previous], next_cursor: "" });
      return Response.json(u.searchParams.has("cursor") ? { items: [next], next_cursor: "" } : { items: fullPage, next_cursor: "demo/opaque+cursor=" });
    }));
    await loadFeed(conversation);
    await loadFeed(conversation);
    expect(urls).toHaveLength(3);
    expect(urls[1].searchParams.get("paginate")).toBe("1");
    expect(Date.parse(urls[1].searchParams.get("since") ?? "")).toBeLessThan(Date.parse(previous.at));
    expect(urls[2].searchParams.get("cursor")).toBe("demo/opaque+cursor=");
    expect(urls[2].searchParams.has("since")).toBe(false);
    const feed = getFeedState().feeds[conversation];
    expect(feed).toHaveLength(502);
    expect(feed.map((it) => it.id)).toContain(previous.id);
    expect(feed.map((it) => it.id)).toContain(next.id);
  });

  it("follows a cursor across equal timestamps and across a page without any known items", async () => {
    const unknown = { ...card("unknown", oldAt), kind: "future-card" };
    const pages = [
      { items: [card("same-time-a", oldAt)], next_cursor: "second" },
      { items: [unknown, { ...card("malformed", oldAt), after_seq: -1 }], next_cursor: "third" },
      { items: [card("same-time-b", oldAt)], next_cursor: "" },
    ];
    const fetcher = vi.fn(async (_url: string) => Response.json(pages.shift()));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher.mock.calls.map(([url]) => query(url).get("cursor"))).toEqual([null, "second", "third"]);
    expect(getFeedState().feeds[conversation]?.map((item) => item.id)).toEqual(["same-time-a", "same-time-b"]);
  });

  it.each([{}, { next_cursor: null }, { next_cursor: 5 }])("discards an invalid continuation without switching to timestamp paging (%j)", async (cursor) => {
    // A missing cursor on a full page would trigger timestamp paging if the reader forgot the snapshot mode.
    const rows = "next_cursor" in cursor ? [card("invalid", oldAt)] : fullPage;
    const pages = [{ items: [card("accepted", oldAt)], next_cursor: "second" }, { items: rows, ...cursor }];
    const fetcher = vi.fn(async () => Response.json(pages.shift()));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(getFeedState().feeds[conversation]?.map((item) => item.id)).toEqual(["accepted"]);
  });

  it("rejects an invalid cursor on the opening page before publishing anything", async () => {
    const fetcher = vi.fn(async () => Response.json({ items: [card("untrusted", oldAt)], next_cursor: null }));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(getFeedState().feeds[conversation]).toBeUndefined();
  });

  it("uses timestamps only for a legacy feed and keeps its action map through consecutive full pages", async () => {
    const rows = Array.from({ length: 1001 }, (_, i) => card("legacy-" + i, oldAt + i));
    const answer = { key: "item-1/0", action: "b", client_msg_id: "cid-1", status: "sent", revision: 1, at: rows[0].at };
    const fetcher = vi.fn(async (url: string) => {
      const since = query(url).get("since");
      const items = rows.filter((row) => !since || row.at > since).slice(0, 500);
      return Response.json({ items, plans: {}, views: {}, view_actions: since ? {} : { [answer.key]: answer }, view_blocks: [answer.key] });
    });
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher.mock.calls.map(([url]) => query(url).toString())).toEqual([
      "paginate=1", "since=" + encodeURIComponent(rows[499].at), "since=" + encodeURIComponent(rows[999].at),
    ]);
    expect(getFeedState().feeds[conversation].map((item) => item.id)).toEqual(rows.map((row) => row.id));
    const cards = conversationCards(conversation);
    expect(cards.actions[answer.key]?.client_msg_id).toBe(answer.client_msg_id);
    expect(cards.blocks[answer.key]).toBe(true);
  });

  it("stops at an explicit empty cursor even on an exact full page", async () => {
    const fetcher = vi.fn(async () => Response.json({ items: fullPage, next_cursor: "" }));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("rejects a repeated cursor rather than requesting the same page forever", async () => {
    const fetcher = vi.fn(async () => Response.json({ items: [card("demo-repeat", oldAt)], next_cursor: "demo-repeated" }));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed(conversation);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });
});

describe("a reconnect while a feed read is pending", () => {
  function pendingRead() {
    let release!: (response: Response) => void;
    const first = new Promise<Response>((resolve) => { release = resolve; });
    const fetcher = vi.fn<typeof fetch>().mockReturnValueOnce(first);
    vi.stubGlobal("fetch", fetcher);
    const reads = Promise.all([loadFeed(conversation), loadFeed(conversation)]);
    expect(fetcher).toHaveBeenCalledOnce();
    return { fetcher, release, reads };
  }

  it("reads again from the first page's timestamp to recover missed progress", async () => {
    const { fetcher, release, reads } = pendingRead();
    const first = card("a", oldAt);
    fetcher.mockResolvedValueOnce(Response.json({ items: [card("b", oldAt + 1000)] }));
    release(Response.json({ items: [first] }));
    await reads;
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(query(String(fetcher.mock.calls[1][0])).get("since")).toBe(first.at);
    expect(getFeedState().feeds[conversation].map((item) => item.id)).toEqual(["a", "b"]);
  });

  it("drops the queued read on a 404 and allows the next explicit read", async () => {
    const { fetcher, release, reads } = pendingRead();
    release(new Response("not found", { status: 404 }));
    await reads;
    expect(fetcher).toHaveBeenCalledOnce();
    fetcher.mockResolvedValueOnce(new Response("not found", { status: 404 }));
    await loadFeed(conversation);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });
});

describe("a feed and its briefing actions share the conversation's manager", () => {
  function listed(manager: string) {
    const row = { machine_id: "hub", session_id: "c1", manager, assistant: true } as Session;
    Object.assign(getState(), { sessions: { hub: [row] } });
  }

  async function expectOwner(owner: string | null) {
    const fetcher = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({ items: [] }));
    vi.stubGlobal("fetch", fetcher);
    await loadFeed("c1");
    await handledLater("q-1", "c1");
    const requests = fetcher.mock.calls.map(([url, init]) => [
      init?.method ?? "GET", new URL(url, "https://example.com").pathname, new Headers(init?.headers).get("X-Persona-Manager"),
    ]);
    expect(requests).toContainEqual(["GET", "/api/v1/assistant/conversations/c1/feed", owner]);
    expect(requests).toContainEqual(["POST", "/api/v1/later/q-1/handled", owner]);
  }

  it("keeps the original owner on every page after selecting a different assistant", async () => {
    noteConversation(conversation, "demo-page-owner");
    const owners: (string | null)[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      const u = new URL(url, "http://example.test");
      if (!u.pathname.endsWith("/feed")) return Response.json({});
      owners.push(new Headers(init?.headers).get("X-Persona-Manager"));
      if (owners.length === 1) {
        chooseManager("demo-another-assistant");
        return Response.json({ items: [card("demo-owned-first", oldAt)], next_cursor: "demo-owned-cursor" });
      }
      return Response.json({ items: [card("demo-owned-last", oldAt + 1000)], next_cursor: "" });
    }));
    await loadFeed(conversation);
    expect(owners).toEqual(["demo-page-owner", "demo-page-owner"]);
  });

  it("uses the manager noted by the page", async () => {
    chooseManager("m-work");
    noteConversation("c1", "m-work");
    await expectOwner("m-work");
  });

  it("uses the listed manager for a conversation opened from a link", async () => {
    listed("m-home");
    await expectOwner("m-home");
  });

  it("omits the default manager even after switching to another assistant", async () => {
    listed("assistant");
    await expectOwner(null);
    chooseManager("m-work");
    await expectOwner(null);
    expect(conversationHeaders("unknown")).toBeUndefined();
  });
});
