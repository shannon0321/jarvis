// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../lib/api";
import type { ItemsEvent, listenSession } from "../../lib/store";
import type { EngineLeg, Item, ItemsPage, LiveAnchor, LiveTextPhase } from "../../lib/types";
import { type Transcript, useTranscript } from "./useTranscript";
import { echoed, taggedSeen } from "../../lib/echo";
import { segments } from "../../lib/turn-segments";
import EarlierStretches from "./EarlierStretches";
import { forgetExpanded } from "./expanded";
import { SegmentView } from "./SegmentView";
import { type Stitched, useEarlierStretches } from "./useEarlierStretches";
import {
  clearConversationDeletions,
  conversationDeleted,
  rememberConversationDeleted,
} from "../../lib/conversation-deleted";
import { liveEntry, receiveLive, resetLive } from "../../lib/live";
import { QUIET_STREAM } from "../../lib/stale-page";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const api = vi.hoisted(() => vi.fn());
const session = vi.hoisted(() => ({
  reconnected: undefined as (() => void) | undefined,
  items: undefined as ((event: ItemsEvent) => void) | undefined,
}));
const { useTranscript: useTranscriptGap } = await import("./useTranscript");
const { api: apiGap } = await import("../../lib/api");
const { api: apiLive } = await import("../../lib/api");
const { useTranscript: useTranscriptLive } = await import("./useTranscript");
const { useTranscript: useTranscriptLogical } = await import("./useTranscript");
vi.mock("../../lib/api", async (importOriginal) => swapped.mock("../../lib/api", await importOriginal<object>(), ["api"]));
vi.mock("../../lib/store", async (importOriginal) => swapped.mock("../../lib/store", await importOriginal<object>(), ["listenSession","send","getState"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// A failed older page is not asked for again on every scroll tick: loadEarlier waits 3 s, then twice as long after each
// failure, up to 30 s; a page that comes back clears the wait.
describe("backoff", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/api")>(), api }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (importOriginal) => ({
      ...await importOriginal<typeof import("../../lib/store")>(),
      listenSession: (_mid: string, _sid: string, handlers: { reconnected?: () => void; items?: (event: ItemsEvent) => void }) => {
        session.reconnected = handlers.reconnected;
        session.items = handlers.items;
        return () => {};
      },
      send: () => {},
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  const newest: ItemsPage = { items: [{ id: "newest#0", seq: 10, role: "user", kind: "text", text: "hi" }], has_more: true, to_seq: 10 };

  const older = () => api.mock.calls.filter(([path]) => String(path).includes("before_seq=")).length;

  let root: Root;

  let host: HTMLDivElement;

  const tr: { current: Transcript } = { current: null! };

  function Probe({ sid = "s1", starting = false }: { sid?: string; starting?: boolean }) {
    tr.current = useTranscript("hub", sid, { starting });
    return null;
  }

  async function loadEarlier() {
    await act(async () => {
      await tr.current.loadEarlier();
    });
  }

  beforeEach(async () => {
    vi.useFakeTimers();
    api.mockReset();
    api.mockImplementation(async (path: string) => {
      if (path.includes("before_seq=")) throw new Error("hub timed out");
      return newest;
    });
    host = document.createElement("div");
    root = createRoot(host);
    await act(async () => root.render(<Probe />));
    expect(tr.current.items).toHaveLength(1);
    expect(tr.current.hasMore).toBe(true);
  });

  afterEach(() => {
    act(() => root.unmount());
    vi.useRealTimers();
  });

  describe("loading an older page that fails", () => {
    it("backs off repeated scroll requests to 30 seconds and clears the delay on success", async () => {
      await loadEarlier();
      expect(tr.current.earlierError).toBe("hub timed out");
      expect(tr.current.error).toBe("");
      for (const delay of [3000, 6000, 12000, 24000, 30000, 30000]) {
        const asked = older();
        await loadEarlier();
        await act(async () => void vi.advanceTimersByTime(delay - 1));
        await loadEarlier();
        expect(older()).toBe(asked);
        await act(async () => void vi.advanceTimersByTime(1));
        await loadEarlier();
        expect(older()).toBe(asked + 1);
      }
      api.mockResolvedValueOnce({ items: [{ ...newest.items[0], seq: 5, id: "older" }], has_more: true });
      await act(async () => void vi.advanceTimersByTime(30000));
      await loadEarlier();
      expect(tr.current.earlierError).toBeUndefined();
      expect(tr.current.items[0].seq).toBe(5);
      await loadEarlier();
      expect(api.mock.calls.at(-1)![0]).toContain("before_seq=5");
    });

    it("joins a retry requested by the rail during backoff", async () => {
      await loadEarlier();
      api.mockImplementation(async (path: string) => path.includes("before_seq=")
        ? { items: [{ id: "older", seq: 5, role: "user", kind: "text", text: "older" }], has_more: false }
        : newest);
      let first!: Promise<symbol | undefined>;
      let second!: Promise<symbol | undefined>;
      act(() => {
        first = tr.current.loadEarlier({ waitForRetry: true });
        second = tr.current.loadEarlier({ waitForRetry: true });
      });
      expect(second).toBe(first);
      vi.advanceTimersByTime(2999);
      expect(older()).toBe(1);
      await act(async () => { await vi.advanceTimersByTimeAsync(1); });
      expect(await first).toBe(tr.current.earlierPage);
      expect(older()).toBe(2);
      expect(tr.current.items[0].seq).toBe(5);
      expect(tr.current.hasMore).toBe(false);
    });

    it("cancels a rail retry when its conversation changes", async () => {
      await loadEarlier();
      let pending!: Promise<symbol | undefined>;
      act(() => { pending = tr.current.loadEarlier({ waitForRetry: true }); });
      await act(async () => root.render(<Probe sid="s2" />));
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      expect(await pending).toBeUndefined();
      expect(older()).toBe(1);
      expect(tr.current.error).toBe("");
      await loadEarlier();
      expect(older()).toBe(2);
    });
  });

  // #11450: once the latest page said its computer can't find this history, no older page is read. The node answers an
  // older page of such a session with an empty one (released apps ask again on an error), which would end paging, draw
  // the chat's start above what is cached and take the error away.
  describe("a history its computer can't find", () => {
    const missingHistory = () => new ApiError(404, "Persona can't find its history", {
      error: "Persona can't find its history", code: "not_found", reason: "no_transcript",
      detail: "transcript for session s1 not found",
    });
    const olderPage = () => ({ items: [{ id: "older#0", seq: 5, role: "user", kind: "text", text: "older" }], has_more: true });

    it("loads an older page while a loaded chat reads its newest page again, and keeps it", async () => {
      let latest!: (page: ItemsPage) => void;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : new Promise<ItemsPage>((resolve) => { latest = resolve; }));
      await act(async () => { tr.current.reload(); await Promise.resolve(); });
      expect(tr.current).toMatchObject({ authoritative: true, loading: false });
      await loadEarlier();
      expect(tr.current.items.map((row) => row.seq)).toEqual([5, 10]);

      await act(async () => { latest(newest); await Promise.resolve(); });
      expect(tr.current.items.map((row) => row.seq)).toEqual([5, 10]);
    });

    it("keeps an in-flight older page fenced during a reconnect until the latest page succeeds", async () => {
      let answerOlder!: (page: ItemsPage) => void;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? new Promise<ItemsPage>((resolve) => { answerOlder = resolve; })
        : Promise.reject(missingHistory()));
      let read!: Promise<symbol | undefined>;
      act(() => { read = tr.current.loadEarlier(); });
      await act(async () => { tr.current.reload(); await Promise.resolve(); });
      const message = tr.current.error;
      expect(message).not.toBe("");

      let latest!: (page: ItemsPage) => void;
      let latestRequested = false;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : new Promise<ItemsPage>((resolve) => { latest = resolve; latestRequested = true; }));
      await act(async () => { session.reconnected?.(); await Promise.resolve(); });
      expect(latestRequested).toBe(true);
      await act(async () => { answerOlder({ items: [], has_more: false }); await read; });
      expect({ error: tr.current.error, hasMore: tr.current.hasMore }).toEqual({ error: message, hasMore: true });
      await loadEarlier();
      expect(older()).toBe(1);

      await act(async () => { latest(newest); await Promise.resolve(); });
      expect(tr.current.error).toBe("");
      await loadEarlier();
      expect(older()).toBe(2);
    });

    it("does not apply an in-flight empty older page after the latest page reports missing history", async () => {
      let answerOlder!: (page: ItemsPage) => void;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? new Promise<ItemsPage>((resolve) => { answerOlder = resolve; })
        : Promise.reject(missingHistory()));
      let read!: Promise<symbol | undefined>;
      act(() => { read = tr.current.loadEarlier(); });
      expect(older()).toBe(1);
      await act(async () => { tr.current.reload(); await Promise.resolve(); });
      const message = tr.current.error;
      expect(message).not.toBe("");

      await act(async () => { answerOlder({ items: [], has_more: false }); await read; });
      expect({ error: tr.current.error, hasMore: tr.current.hasMore }).toEqual({ error: message, hasMore: true });
    });

    it("keeps the missing-history error and older-page fence until a retry succeeds", async () => {
      api.mockImplementation(async () => { throw missingHistory(); });
      await act(async () => { tr.current.reload(); });
      const message = tr.current.error;
      expect(message).not.toBe("");

      let latest!: (page: ItemsPage) => void;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : new Promise<ItemsPage>((resolve) => { latest = resolve; }));
      await act(async () => { tr.current.reload(); await Promise.resolve(); });
      expect({ error: tr.current.error, hasMore: tr.current.hasMore }).toEqual({ error: message, hasMore: true });
      await loadEarlier();
      expect(older()).toBe(0);

      await act(async () => { latest(newest); await Promise.resolve(); });
      expect(tr.current.error).toBe("");
      await loadEarlier();
      expect(older()).toBe(1);
    });

    it("unblocks older pages after an authoritative socket replay", async () => {
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : Promise.reject(new ApiError(404, "runtime away", { code: "not_found", detail: "runtime away" })));
      await act(async () => { tr.current.reload(); });
      expect(tr.current.error).not.toBe("");

      act(() => { session.items?.({ machine_id: "hub", session_id: "s1", items: newest.items, has_more: true, to_seq: 10 } as ItemsEvent); });
      expect(tr.current.error).toBe("");
      await loadEarlier();
      expect(older()).toBe(1);
    });

    it("unblocks older pages when a replacement replay recovers a failed read", async () => {
      api.mockResolvedValue({ ...newest, history: "v1" });
      await act(async () => { tr.current.reload(); });
      let failLatest!: (error: Error) => void;
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : new Promise<ItemsPage>((_resolve, reject) => { failLatest = reject; }));
      act(() => { session.items?.({ machine_id: "hub", session_id: "s1", history: "v2", items: [] } as ItemsEvent); });
      act(() => { session.items?.({ machine_id: "hub", session_id: "s1", history: "v2", items: newest.items, has_more: true, to_seq: 10 } as ItemsEvent); });
      await act(async () => { failLatest(new Error("offline")); await Promise.resolve(); });
      expect(tr.current.error).toBe("");

      await loadEarlier();
      expect(older()).toBe(1);
    });

    it("unblocks older pages after a transient read error while starting", async () => {
      await act(async () => root.render(<Probe sid="s2" starting />));
      api.mockImplementation((path: string) => path.includes("before_seq=")
        ? Promise.resolve(olderPage())
        : Promise.reject(new Error("offline")));
      await act(async () => { tr.current.reload(); });
      await act(async () => root.render(<Probe sid="s2" starting={false} />));

      await loadEarlier();
      expect(older()).toBe(1);
    });

    it.each(["empty", "refused"] as const)("reads the first turn after startup without a push when the early page was %s", async (first) => {
      api.mockImplementation(async () => {
        if (first === "refused") throw new ApiError(404, "Transcript not found", { reason: "no_transcript" });
        return { items: [], has_more: false };
      });
      await act(async () => root.render(<Probe sid="new-agent" starting />));
      expect(tr.current.items).toHaveLength(0);
      expect(tr.current.error).toBe("");

      api.mockClear();
      api.mockResolvedValue(newest);
      await act(async () => root.render(<Probe sid="new-agent" starting={false} />));
      expect(api).toHaveBeenCalledTimes(1);
      expect(tr.current.items).toEqual(newest.items);
      expect(tr.current.error).toBe("");
    });

    it("shows the transcript error if the read after startup also fails", async () => {
      api.mockRejectedValue(new Error("Transcript unavailable"));
      await act(async () => root.render(<Probe sid="new-agent" starting />));
      expect(tr.current.error).toBe("");

      await act(async () => root.render(<Probe sid="new-agent" starting={false} />));
      expect(tr.current.error).toContain("Transcript unavailable");
      expect(tr.current.loading).toBe(false);
    });

    it("reads no older page and keeps the error", async () => {
      api.mockImplementation(async (path: string) => {
        if (path.includes("before_seq=")) return { items: [], has_more: false };
        throw new ApiError(404, "Persona can't find its history", { error: "Persona can't find its history", code: "not_found",
          reason: "no_transcript", detail: "transcript for session s1 not found" });
      });
      await act(async () => { tr.current.reload(); });
      expect(tr.current.error).not.toBe("");
      await loadEarlier();
      expect(older()).toBe(0);
      expect(tr.current.error).not.toBe("");
      expect(tr.current.hasMore).toBe(true);
    });
  });
});

// A lost push is filled even while the agent keeps working (#5355): each gapped push used to restart the 1.5 s fill
// timer, so in a busy turn (a push every second or so) the fill never ran. And a lost push for the last line of a burst
// is asked for by the session's rev, which its updated_at cannot tell (#1179).
describe("gap", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/api")>()),
      api: vi.fn(async (path: string): Promise<ItemsPage> => {
        calls.push(path);
        if (path.includes("after_seq=")) return { items: [item(101), item(102)], to_seq: 140 } as ItemsPage;
        return { items: [item(100)], to_seq: 100 } as ItemsPage;
      }),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/store")>()),
      send: vi.fn(),
      listenSession: (_mid: string, _sid: string, l: Listener) => {
        listener = l;
        return () => (listener = undefined);
      },
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  const calls: string[] = [];

  type Listener = Parameters<typeof listenSession>[2];

  let listener: Listener | undefined;

  function item(seq: number): Item {
    return { id: `i${seq}`, seq, role: "assistant", kind: "text", text: `row ${seq}`, ts: "2026-11-06T00:00:00Z" } as Item;
  }

  let seqs: number[] = [];

  function Probe({ sid, updatedAt, rev }: { sid: string; updatedAt?: string; rev?: number }) {
    seqs = useTranscriptGap("m1", sid, { updatedAt, rev }).items.map((i) => i.seq);
    return null;
  }

  let root: Root;

  beforeEach(() => {
    vi.useFakeTimers();
    calls.length = 0;
    root = createRoot(document.createElement("div"));
  });

  afterEach(() => {
    act(() => root.unmount());
    vi.useRealTimers();
  });

  const push = (e: ItemsEvent) => act(() => listener!.items!(e));

  const fills = () => calls.filter((c) => c.includes("after_seq=")).length;

  async function open(sid: string) {
    act(() => root.render(<Probe sid={sid} />));
    await act(async () => {}); // the first page
    expect(seqs).toEqual([100]);
  }

  describe("a gap in the pushed items", () => {
    it("fills from covered when a pushed batch says more_after", async () => {
      await open("s1");
      push({ from_seq: 100, to_seq: 110, items: [item(110)], more_after: true } as ItemsEvent);
      await act(async () => void vi.advanceTimersByTime(1600));
      expect(fills()).toBe(1);
      expect(calls.find((c) => c.includes("after_seq="))).toContain("after_seq=110");
    });

    it("is filled 1.5 s after it shows, while gapped pushes keep coming", async () => {
      await open("s1");
      // 101-110 were lost; the agent keeps pushing a row every 400 ms.
      for (let n = 0; n < 6; n++) {
        push({ from_seq: 111 + n, to_seq: 111 + n, items: [item(111 + n)] } as ItemsEvent);
        await act(async () => void vi.advanceTimersByTime(400));
      }
      expect(fills()).toBe(1);
      expect(calls.find((c) => c.includes("after_seq="))).toContain("after_seq=100");
      expect(seqs.slice(0, 3)).toEqual([100, 101, 102]);
    });

    it("starts a fresh timer for the next conversation's gap", async () => {
      await open("s1");
      push({ from_seq: 120, to_seq: 120, items: [item(120)] } as ItemsEvent);
      act(() => root.render(<Probe sid="s2" />)); // switched before the fill ran
      await act(async () => {});
      push({ from_seq: 130, to_seq: 130, items: [item(130)] } as ItemsEvent);
      await act(async () => void vi.advanceTimersByTime(1600));
      expect(fills()).toBe(1);
    });
  });

  describe("a lost last line of a burst (#1179)", () => {
    // Every item is written at T; the list's updated_at moves by less than the 1 s slack, so only its rev tells.
    const at = (ms: number) => new Date(Date.parse("2026-11-06T00:00:00Z") + ms).toISOString();
    const list = (sid: string, ms: number, rev: number) => act(async () => root.render(<Probe sid={sid} updatedAt={at(ms)} rev={rev} />));
    const wait = (ms: number) => act(async () => void vi.advanceTimersByTime(ms));
    beforeEach(() => void vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible"));
    afterEach(() => vi.restoreAllMocks());

    // The newest page as the computer has it, and the reads of it since the chat opened.
    const written = (...tail: number[]): ItemsPage => ({ items: [item(100), ...tail.map(item)], from_seq: 99, to_seq: tail.at(-1) ?? 100 });
    const holds = (page: ItemsPage) => vi.mocked(apiGap).mockImplementation(async (path: string) => { calls.push(path); return page; });
    const reads = () => calls.filter((c) => c.includes("turns=")).length - 1;
    const quiet = (n: number) => expect(vi.mocked(performance.mark).mock.calls).toEqual(Array(n).fill([QUIET_STREAM]));
    let served: ReturnType<ReturnType<typeof vi.mocked<typeof apiGap>>["getMockImplementation"]>;
    beforeEach(() => {
      vi.spyOn(performance, "mark");
      served = vi.mocked(apiGap).getMockImplementation();
    });
    afterEach(() => void vi.mocked(apiGap).mockImplementation(served!));

    // From #1193, with the rev the list carries.
    it("reads once quiet when the list moved on and no push came, and not again for a push alone", async () => {
      await list("burst-lost", 0, 100);
      await wait(12_000);
      expect(reads()).toBe(0); // what the first page read is the baseline
      holds(written(101, 102));
      await list("burst-lost", 300, 110); // a newer list, its items push lost
      await wait(8000);
      expect(reads()).toBe(0);
      await wait(4000);
      expect(reads()).toBe(1);
      expect(seqs).toEqual([100, 101, 102]);
      quiet(1);

      push({ from_seq: 102, to_seq: 103, items: [item(103)] } as ItemsEvent); // the stream works, the list stays
      await wait(30_000);
      expect(reads()).toBe(1);
      quiet(1);
    });

    // From #1193: the HTTP read is on its way when the list moves again.
    it("reads again for a rev that moved while a read was on its way", async () => {
      await list("burst-inflight", 0, 100);
      let finish!: (page: ItemsPage) => void;
      vi.mocked(apiGap).mockImplementationOnce((path) => {
        calls.push(path);
        return new Promise<ItemsPage>((resolve) => void (finish = resolve));
      });
      await list("burst-inflight", 300, 110);
      await wait(12_000);
      expect(reads()).toBe(1);
      await list("burst-inflight", 600, 120); // the node read the file before this line was written
      await act(async () => finish(written(101)));
      holds(written(101, 102));
      await wait(12_000);
      expect(reads()).toBe(2);
      expect(seqs).toEqual([100, 101, 102]);
    });

    // From the review of #1193: the list is the node's poll and the push its transcript watch, so a list can come first.
    it("reads for a lost last line when the newer list came before the previous line's push", async () => {
      await list("burst-reordered", 0, 100);
      holds(written(101, 102));
      await list("burst-reordered", 600, 120); // lines 101 and 102 written
      push({ from_seq: 100, to_seq: 101, items: [item(101)] } as ItemsEvent); // 101's push, no gap; 102's is lost
      expect(reads()).toBe(0);
      await wait(12_000);
      expect(reads()).toBe(1);
      expect(seqs).toEqual([100, 101, 102]);
    });

    it("hears the hub's revs event, which moves the rev without a new list", async () => {
      await list("burst-revs", 0, 100);
      push({ from_seq: 100, to_seq: 101, items: [item(101)] } as ItemsEvent);
      holds(written(101, 102));
      act(() => listener!.rev?.(120)); // 101 and 102 written; 102's push is lost
      await wait(12_000);
      expect(reads()).toBe(1);
      expect(seqs).toEqual([100, 101, 102]);
      await wait(30_000);
      expect(reads()).toBe(1); // one read per move
    });

    it("reads nothing while the page is hidden, and at once when it is shown again", async () => {
      await list("burst-hidden", 0, 100);
      const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
      holds(written(101));
      await list("burst-hidden", 300, 110);
      await wait(30_000);
      expect(reads()).toBe(0);
      visibility.mockReturnValue("visible");
      await act(async () => void document.dispatchEvent(new Event("visibilitychange")));
      expect(reads()).toBe(1);
      expect(seqs).toEqual([100, 101]);
    });
  });
});

describe("live", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/api")>()),
      api: vi.fn(async (path: string): Promise<ItemsPage> => {
        if (path.includes("before_seq=")) return { items: earlier, to_seq: 2 } as ItemsPage;
        if (path.includes("through_seq=")) return { items: folded, to_seq: 4 } as ItemsPage;
        return { items: [prompt], to_seq: 5, has_more: true } as ItemsPage;
      }),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/store")>()),
      send: vi.fn(),
      listenSession: (_mid: string, _sid: string, l: Listener) => {
        listener = l;
        return () => (listener = undefined);
      },
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  type Listener = Parameters<typeof listenSession>[2];

  let listener: Listener | undefined;

  const prompt: Item = { id: "u5#0", seq: 5, role: "user", kind: "text", text: "Write about the sea, then list the folder.", ts: "2026-11-07T10:00:00Z" } as Item;

  const said = (seq: number, text: string): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text, ts: "2026-11-07T10:00:05Z" }) as Item;

  const call = (seq: number): Item[] => [
    { id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_use_id: `toolu_${seq}`, tool_name: "Bash", ts: "2026-11-07T10:00:06Z" } as Item,
    { id: `r${seq + 1}#0`, seq: seq + 1, role: "user", kind: "tool_result", tool_use_id: `toolu_${seq}`, text: "ok", ts: "2026-11-07T10:00:08Z" } as Item,
  ];

  // what the fake hub has besides the newest page: the turn before (an older page) and a fold's steps
  const earlier = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "Earlier question", ts: "2026-11-07T09:00:00Z" } as Item, said(2, "Earlier answer.")];

  const folded = [said(3, "Checked the folder first."), ...call(3)];

  let tr: Transcript;

  let renders = 0;

  const previewText = () => tr.preview?.getSnapshot() ?? "";

  function Probe() {
    renders++;
    tr = useTranscriptLive("machine", "session");
    return null;
  }

  let root: Root;

  const mount = async (page?: ItemsPage) => {
    if (page) vi.mocked(apiLive).mockResolvedValueOnce(page);
    root = createRoot(document.createElement("div"));
    act(() => root.render(<Probe />));
    await act(async () => {}); // the first page
  };

  beforeEach(() => {
    vi.useFakeTimers();
    renders = 0;
  });

  afterEach(() => {
    act(() => root.unmount());
    vi.useRealTimers();
  });

  const delta = async (text: string, anchor?: LiveAnchor, phase?: LiveTextPhase) => {
    act(() => listener!.delta!(text, anchor, phase));
    await act(async () => void vi.advanceTimersByTime(500)); // past the throttle
  };

  const items = (list: Item[], from: number) => act(() => listener!.items!({ items: list, from_seq: from, to_seq: list.at(-1)!.seq } as ItemsEvent));

  describe("an agent's live text", () => {
    beforeEach(() => mount());

    it("accepts a matching legacy end after subscribing mid-turn and rejects late older ends", () => {
      items([said(6, "Finished.")], 5);
      act(() => listener!.turn!(false, 5));
      expect(tr.foregroundEnded).toBe(true);
      act(() => listener!.turn!(false, 1));
      expect(tr.foregroundEnded).toBe(true);
      act(() => listener!.turn!(true, 7));
      act(() => listener!.turn!(false, 5));
      expect(tr.foregroundEnded).toBe(false);
    });

    it("settles an end with a client ID when the start was on another connection", () => {
      items([{ ...prompt, seq: 6, id: "u6", client_msg_id: "current" }], 5);
      act(() => listener!.turn!(false, 6, { clientMessageID: "other" }));
      expect(tr.foregroundEnded).toBe(false);
      act(() => listener!.turn!(false, 9, { clientMessageID: "current" }));
      expect(tr.foregroundEnded).toBe(true);
    });

    it("settles a saved turn and fences its completion from the next input", () => {
      const boundary = (started: boolean, turn: number) => act(() => listener!.turn!(started, turn));
      boundary(true, 5);
      items([said(6, "Finished.")], 5);
      boundary(false, 5);
      expect(tr.foregroundEnded).toBe(true);

      items([{ ...prompt, id: "u7", seq: 7, queued: true }], 6);
      expect(tr.foregroundEnded).toBe(true);
      boundary(true, 7);
      boundary(false, 5);
      expect(tr.foregroundEnded).toBe(false);
      items([{ ...prompt, id: "u7", seq: 7 }], 6);
      boundary(false, 7);
      expect(tr.foregroundEnded).toBe(true);
    });

    it("matches a later transcript arrival by client message ID when native and transcript positions differ", () => {
      act(() => listener!.turn!(true, 10, { inputSeq: 10, clientMessageID: "next-message" }));
      act(() => listener!.turn!(false, 10));
      expect(tr.foregroundEnded).toBe(false);
      items([{ ...prompt, id: "u6", seq: 6, client_msg_id: "next-message" }], 5);
      expect(tr.foregroundEnded).toBe(true);
      act(() => listener!.turn!(false, 5));
      expect(tr.foregroundEnded).toBe(true);
    });

    it("retires the thinking preview when its summary lands among tools and ignores a late replay", async () => {
      const live = "**Reviewing changes****Checking tests**";
      await delta(live, undefined, "thinking");
      items(call(6), 5);
      expect(tr.preview?.phase).toBe("thinking");
      expect(previewText()).toBe(live);
      const thought: Item = { ...said(8, "**Reviewing changes**\n\n**Checking tests**"), kind: "thinking" };
      items([thought, ...call(9)], 7);
      expect(tr.preview).toBeNull();
      await delta(live, undefined, "thinking");
      expect(tr.preview).toBeNull();

      await delta("Checks passed.");
      expect(tr.preview?.phase).toBeUndefined();
      expect(previewText()).toBe("Checks passed.");
    });

    it("streams by lines until the transcript has the reply, which replaces it", async () => {
      await delta("Sea 1: waves.\n");
      expect(previewText()).toBe("Sea 1: waves.\n");
      await delta("Sea 1: waves.\nSea 2: tides.");
      expect(previewText()).toBe("Sea 1: waves.\nSea 2: tides.");
      items([said(6, "Sea 1: waves.\nSea 2: tides.")], 5);
      expect(previewText()).toBe("");
    });

    it("publishes steady appends to the same preview without rendering the transcript owner", async () => {
      await delta("Opening text.\n");
      const source = tr.preview!;
      expect(source.getSnapshot()).toBe("Opening text.\n");
      const shown: string[] = [];
      const off = source.subscribe(() => shown.push(source.getSnapshot()));
      const before = renders;
      for (let n = 1; n <= 6; n++) {
        const text = "Opening text.\n" + "More words.\n".repeat(n);
        await delta(text);
        expect(tr.preview).toBe(source);
        expect(shown.at(-1)).toBe(text);
      }
      expect(shown).toHaveLength(6);
      expect(renders).toBe(before);
      off();
    });

    it("commits a persisted prefix and the remaining preview without publishing it to the previous row", async () => {
      await delta("First line.\nSecond line.");
      const source = tr.preview!;
      const oldListener = vi.fn();
      const off = source.subscribe(oldListener);
      items([said(6, "First line.\n")], 5);
      expect(tr.items.at(-1)?.text).toBe("First line.\n");
      expect(previewText()).toBe("Second line.");
      expect(tr.preview).not.toBe(source);
      expect(oldListener).not.toHaveBeenCalled();
      items([said(7, "Second line.")], 6);
      expect(tr.preview).toBeNull();
      expect(tr.items.at(-1)?.text).toBe("Second line.");
      expect(source.getSnapshot()).toBe("First line.\nSecond line.");
      off();
    });

    it("keeps an anchored final reply on its input until the saved item arrives, even after the next turn starts", async () => {
      const emit = (text: string, anchor: LiveAnchor) => act(() => listener!.delta!(text, anchor));
      const prior = { turn: 5, inputSeq: 5, rev: 1 };
      emit("First reply, ", prior);
      expect(tr.previewInput).toBe(prompt.id);
      const followup = { ...prompt, seq: 7, id: "followup", text: "One more question." };
      items([followup], 5);
      expect(previewText()).toBe("First reply, ");
      emit("First reply, with its final words.", { ...prior, rev: 2 });
      emit("", { ...prior, rev: 3 });
      act(() => listener!.turn!(true, 7));
      emit("Full follow-up reply.", { turn: 7, inputSeq: 7, rev: 1 });
      expect(tr.previewInput).toBe(prompt.id);
      expect(previewText()).toBe("First reply, with its final words.");
      items([said(6, "First reply, with its final words.")], 5);
      expect(tr.previewInput).toBe(followup.id);
      await act(async () => void vi.advanceTimersByTime(500));
      expect(previewText()).toBe("Full follow-up reply.");
      items([said(8, "Full follow-up reply.")], 7);
      expect(tr.preview).toBeNull();
      expect(tr.items.map((item) => item.seq)).toEqual([5, 6, 7, 8]);
    });

    it("retires the preview when its reply is saved under a message that came in while it was written", async () => {
      const anchor = { turn: 5, inputSeq: 5, rev: 1 };
      await delta("The sea is wide.", anchor);
      // a report that steers the running turn lands between the live words and their row
      const report = { id: "u6#0", seq: 6, role: "user", kind: "text", text: "A report came in.", ts: "2026-11-07T10:00:04Z" } as Item;
      items([report], 5);
      items([said(7, "The sea is wide. And deep, more than the folder.")], 6);
      expect(previewText()).toBe("The sea is wide."); // another reply that only begins alike is not its row
      items([said(8, "The sea is wide.")], 7);
      expect(previewText()).toBe("");
      expect(tr.preview).toBeNull();
    });

    it("retires it for a long reply too, whose row comes cut", async () => {
      const words = `The sea is wide. ${"It is deep. ".repeat(40)}`.trim();
      await delta(words, { turn: 5, inputSeq: 5, rev: 1 });
      const report = { id: "u6#0", seq: 6, role: "user", kind: "text", text: "A report came in.", ts: "2026-11-07T10:00:04Z" } as Item;
      items([report], 5);
      items([{ ...said(7, `${words.slice(0, 60)}\n…`), full_size: new TextEncoder().encode(words).length - 20 }], 6);
      expect(previewText()).toBe(words); // a shorter cut reply that begins alike is not its row
      items([{ ...said(8, `${words.slice(0, 60)}\n…`), full_size: new TextEncoder().encode(words).length }], 7);
      expect(previewText()).toBe("");
      expect(tr.preview).toBeNull();
    });

    it("commits the pending throttled text and ended state together", () => {
      act(() => listener!.delta!("Opening words."));
      const opening = tr.preview!;
      expect(opening.getSnapshot()).toBe("Opening words.");
      const changes = vi.fn();
      const off = opening.subscribe(changes);

      act(() => listener!.delta!("Opening words. Closing words."));
      expect(tr.preview).toBe(opening);
      expect(previewText()).toBe("Opening words.");
      act(() => listener!.delta!(""));

      expect(tr.streamEnded).toBe(true);
      expect(previewText()).toBe("Opening words. Closing words.");
      expect(tr.preview).not.toBe(opening);
      expect(changes).not.toHaveBeenCalled();
      items([said(6, "Opening words. Closing words.")], 5);
      act(() => vi.advanceTimersByTime(500));
      expect(tr.preview).toBeNull();
      expect(opening.getSnapshot()).toBe("Opening words.");
      off();
    });

    it("drops an ended preview when a new exchange opens", async () => {
      await delta("Unpersisted.");
      await delta("");
      items([{ ...prompt, id: "u6", seq: 6 }], 5);
      expect(previewText()).toBe("");
    });

    it("does not show again what the reply's item already holds", async () => {
      items([said(6, "Mountain 1: peaks.\nMountain 2: snow.")], 5);
      await delta("Mountain 1: peaks.\n"); // late: the transcript was first
      expect(previewText()).toBe("");
      await delta("Mountain 1: peaks.\nMountain 2: snow.");
      expect(previewText()).toBe("");
      items([said(7, "Something else.")], 6);
      expect(previewText()).toBe("");
    });

    it("retires landed live words before a new user message or later tool result arrives", async () => {
      await delta("The previous reply.");
      items([said(6, "The previous reply.")], 5);
      expect(previewText()).toBe("");
      items([{ ...prompt, id: "u7#0", seq: 7, text: "Check the risks." }, ...call(8)], 6);
      expect(previewText()).toBe("");
      await delta("The new reply.");
      expect(previewText()).toBe("The new reply.");
    });

    it("keeps a late replay above a follow-up and accepts identical words anchored to the new input", async () => {
      items([said(6, "The previous reply.")], 5);
      await delta("The previous reply.");
      items([{ ...prompt, id: "u7#0", seq: 7, text: "Check the risks." }], 6);
      expect(previewText()).toBe("");
      await delta("The previous reply.");
      expect(previewText()).toBe("");
      expect(tr.previewInput).toBeUndefined();

      act(() => listener!.delta!("The previous reply.", { turn: 7, inputSeq: 7, rev: 1 }));
      expect(previewText()).toBe("The previous reply.");
      expect(tr.previewInput).toBe("u7#0");
    });

    it("shows what goes past the words it has, and the next message", async () => {
      items([said(6, "Block one.")], 5);
      await delta("Block one.\n\nBlock two.\n");
      expect(previewText()).toBe("Block two.\n");
      await delta("After the tool.\n");
      expect(previewText()).toBe("After the tool.\n");
    });

    it("is none without a delta", async () => {
      items([said(6, "A reply that only the transcript brought.")], 5);
      await act(async () => void vi.advanceTimersByTime(1000));
      expect(previewText()).toBe("");
    });

    it("stays while an older page loads and a fold opens", async () => {
      await delta("Running the tests now.\n");
      await act(() => tr.loadEarlier());
      expect(tr.items.map((i) => i.seq)).toContain(2);
      expect(previewText()).toBe("Running the tests now.\n");
      const fold: Item = { id: "fold:a3#0", seq: 3, role: "assistant", kind: "fold",
        fold: { items: 3, tools: 1, thoughts: 0, through_seq: 4, through_id: "r4#0" } };
      await act(async () => { await expect(tr.expandFold(fold)).resolves.toBe(true); });
      expect(tr.items.map((i) => i.seq)).toEqual([1, 2, 3, 3, 4, 5]);
      expect(previewText()).toBe("Running the tests now.\n");
    });

    it("stays when the message before it lands late, and goes when its own does", async () => {
      // the words before the tool, the call and its result land only once the next message is on screen
      await delta("Running the tests now.\n");
      items([said(6, "I'll update the names first."), ...call(7)], 5);
      expect(previewText()).toBe("Running the tests now.\n");
      items([said(9, "Running the tests now.")], 8);
      expect(previewText()).toBe("");
    });

    it("is not taken by the message before when both begin alike", async () => {
      items([said(6, "I'll update the names.\nThen I'll run the tests."), ...call(7)], 5);
      await delta("I'll update the names.\n");
      expect(previewText()).toBe("I'll update the names.\n");
    });
  });

  const previousPrompt: Item = { id: "u5#0", seq: 5, role: "user", kind: "text", text: "Did the build finish?", ts: "2026-12-01T16:27:54Z" } as Item;

  const previousReply: Item = { id: "a6#text", seq: 6, role: "assistant", kind: "text", text: "The previous turn completed the build.", ts: "2026-12-01T16:29:26Z" } as Item;

  const newMessage: Item = { id: "u7#0", seq: 7, role: "user", kind: "text", text: "Check the test results next.", ts: "2026-12-01T16:29:53Z", client_msg_id: "client-7" } as Item;

  describe("a reload while the next turn works", () => {
    const reload = (...rows: Item[]) => mount({ items: rows, to_seq: rows.at(-1)!.seq, has_more: false });

    it("restores an explicitly anchored reply above a follow-up that landed first", async () => {
      const progress: Item = { ...previousReply, id: "a6#progress", text: "Checking the build.", narration: true };
      await reload(previousPrompt, progress, newMessage);
      expect(tr.items.map((i) => i.id)).toEqual([previousPrompt.id, progress.id, newMessage.id]);

      const anchor = { turn: 2, inputSeq: 5, rev: 4 };
      await delta(previousReply.text!, anchor);
      expect(tr.previewInput).toBe(previousPrompt.id);
      expect(previewText()).toBe(previousReply.text);

      items([previousReply], 5);
      expect(tr.preview).toBeNull();
      expect(tr.items.map((i) => i.id)).toEqual([previousPrompt.id, progress.id, previousReply.id, newMessage.id]);
    });

    it.each([
      previousReply.text!,
      '```persona-view\n{"type":"text","text":"Build completed."}\n```',
    ])("drops a replay for an earlier exchange that already has a saved reply: %s", async (text) => {
      await reload(previousPrompt, { ...previousReply, text }, newMessage);

      await delta("Stale words that differ from the saved reply.", { turn: 2, inputSeq: 5, rev: 4 });
      expect(tr.preview).toBeNull();
      expect(tr.previewInput).toBeUndefined();
    });

    it("drops split card text and delayed updates after a reconnect to a tool-only turn", async () => {
      const card = '```persona-view\n{"type":"text","text":"Build completed."}\n```';
      const splitCard: Item = { ...previousReply, id: "a6#view", text: card.replaceAll(":", ": ") };
      const tool: Item = { id: "a8#tool", seq: 8, role: "assistant", kind: "tool_use", tool_name: "read_file" };
      await reload(previousPrompt, previousReply, splitCard, newMessage, tool);
      expect(tr.items.map((i) => i.id)).toContain(tool.id);
      const old = previousReply.text + "\n\n" + card;
      await delta(old);
      expect(previewText()).toBe("");
      await delta(old, { turn: 5, inputSeq: 5, rev: 4 });
      await delta(old, { turn: 2, nativeInputID: "u5", rev: 5 });
      expect(previewText()).toBe("");
      await delta("The current answer.", { turn: 7, inputSeq: 7, rev: 1 });
      await delta(old, { turn: 5, inputSeq: 5, rev: 6 });
      expect(previewText()).toBe("The current answer.");
    });

    it.each([
      { before: { turn: 5 }, latest: { turn: 7 } },
      { before: { turn: 2, nativeInputID: "u5" }, latest: { turn: 4, nativeInputID: "u7", clientMessageID: "client-7" } },
    ])("keeps replies and delivery on their own input across clock skew and replay ($latest)", async ({ before, latest }) => {
      const at = Date.parse(newMessage.ts!);
      vi.setSystemTime(at - 600_000);
      await reload(previousPrompt, previousReply, newMessage);
      await delta(previousReply.text!);
      expect(tr.preview).toBeNull();
      await delta(previousReply.text!, { ...before, rev: 4 });
      expect(tr.preview).toBeNull();
      await delta("The new reply.", { ...latest, rev: 2 });
      await delta("Older revision.", { ...latest, rev: 1 });
      await delta("An older turn.", { ...before, rev: 6 });
      expect(previewText()).toBe("The new reply.");
      const delivered = tr.items.map((item) => item.id);
      act(() => root.unmount());
      vi.setSystemTime(at + 600_000);
      await reload(previousPrompt, previousReply, newMessage);
      expect(tr.items.map((item) => item.id)).toEqual(delivered);
      await delta(previousReply.text!, { ...before, rev: 7 });
      expect(tr.preview).toBeNull();
      const sent = ["client-elsewhere", "client-7"];
      expect([...echoed(sent, taggedSeen(tr.items), (id) => ({ id, text: newMessage.text!, images: [], at: Date.now() }), new Set())]).toEqual(["client-7"]);
    });
  });
});

// Logical segments preserve the existing integer/history protocol. A boundary
// bridge must not reopen the feed; an actual source rewrite must replace it.
describe("logical", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (original) => ({
      ...(await original<typeof import("../../lib/api")>()),
      api: vi.fn(async (): Promise<ItemsPage> => {
        reads++;
        return phase === 1
          ? { items: [first()], history: "source-h1", from_seq: 0, to_seq: 100, has_more: false }
          : { items: [first("rewritten source"), second], history: "logical-h2", from_seq: 0, to_seq: 101, has_more: false };
      }),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (original) => ({
      ...(await original<typeof import("../../lib/store")>()),
      send: vi.fn(),
      listenSession: (_machine: string, _session: string, value: Listener) => {
        listener = value;
        return () => { listener = undefined; };
      },
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  type Listener = Parameters<typeof listenSession>[2];

  let listener: Listener | undefined;

  let phase = 1;

  let reads = 0;

  const first = (text = "source"): Item => ({ id: "line1#0", seq: 1, kind: "text", role: "user", text });

  const second: Item = { id: "segment:two:line1#0", seq: 101, kind: "text", role: "assistant", text: "target" };

  let root: Root;

  let transcript: Transcript;

  function Probe() { transcript = useTranscriptLogical("public-machine", "logical-conversation"); return null; }

  beforeEach(async () => {
    vi.useFakeTimers(); phase = 1; reads = 0;
    root = createRoot(document.createElement("div"));
    act(() => root.render(<Probe />));
    await act(async () => {});
  });

  afterEach(() => { act(() => root.unmount()); vi.useRealTimers(); });

  const push = (event: Omit<ItemsEvent, "machine_id" | "session_id">) => act(() => listener!.items!({ machine_id: "public-machine", session_id: "logical-conversation", ...event }));

  it("keeps first IDs and continuous integer coverage across a later engine, then reloads a real rewrite", async () => {
    expect(transcript.items.map(item => item.id)).toEqual(["line1#0"]);
    const beforeBridge = reads;
    push({ items: [], history: "source-h1", from_seq: 100, to_seq: 100 });
    push({ items: [second], history: "source-h1", from_seq: 100, to_seq: 101 });
    await act(async () => { await vi.advanceTimersByTimeAsync(1700); });
    expect(reads).toBe(beforeBridge);
    expect(transcript.items.map(item => item.id)).toEqual(["line1#0", "segment:two:line1#0"]);
    phase = 2;
    push({ items: [], history: "logical-h2", from_seq: 0, to_seq: 0 });
    await act(async () => {});
    expect(reads).toBeGreaterThan(beforeBridge);
    expect(transcript.items.map(item => item.text)).toEqual(["rewritten source", "target"]);
    expect(transcript.history).toBe("logical-h2");
  });

  it("orders live deltas and end receipts by projected inputs across the zero-width bridge", async () => {
    const old: Item = { ...first("old prompt"), seq: 1000, client_msg_id: "old" };
    const next: Item = { ...first("new prompt"), id: "segment:two:prompt#0", seq: 1003, client_msg_id: "new" };
    const event = (turn: number, inputSeq: number, clientMessageID: string, rev: number) => ({ turn, inputSeq, clientMessageID, rev });
    const delta = (text: string, anchor: ReturnType<typeof event>) => act(() => listener!.delta!(text, anchor));
    const boundary = (started: boolean, turn: number, inputSeq: number, clientMessageID: string) =>
      act(() => listener!.turn!(started, turn, { inputSeq, clientMessageID }));

    push({ items: [old], history: "source-h1", from_seq: 100, to_seq: 1000 });
    boundary(true, 100, 1000, "old");
    delta("old stream", event(100, 1000, "old", 1));
    expect(transcript.preview?.getSnapshot()).toBe("old stream");
    push({ items: [{ ...second, seq: 1001, text: "old stream" }], history: "source-h1", from_seq: 1000, to_seq: 1001 });
    push({ items: [], history: "source-h1", from_seq: 1001, to_seq: 1001 });
    push({ items: [next], history: "source-h1", from_seq: 1001, to_seq: 1003 });

    boundary(true, 3, 1003, "new");
    delta("new stream", event(3, 1003, "new", 1));
    delta("old stream delayed", event(100, 1000, "old", 2));
    boundary(false, 100, 1000, "old");
    expect(transcript.previewInput).toBe(next.id);
    expect(transcript.preview?.getSnapshot()).toBe("new stream");
    expect(transcript.foregroundEnded).toBe(false);
    delta("new stream continued", event(3, 1003, "new", 2));
    await act(async () => { await vi.advanceTimersByTimeAsync(250); });
    expect(transcript.preview?.getSnapshot()).toBe("new stream continued");
    boundary(false, 3, 1003, "new");
    delta("", event(3, 1003, "new", 3));
    expect(transcript.foregroundEnded).toBe(true);
    expect(transcript.streamEnded).toBe(true);
    expect(reads).toBe(1);
  });

  it("uses logical input 13163 after 13162 even when the native turn restarts at one", () => {
    const old = { turn: 88, inputSeq: 13162, clientMessageID: "prior" };
    const next = { turn: 1, inputSeq: 13163, clientMessageID: "current" };
    push({ items: [{ ...first(), id: "prior", seq: old.inputSeq }], from_seq: 100, to_seq: 13162 });
    act(() => listener!.turn!(true, old.turn, old));
    act(() => listener!.turn!(true, next.turn, next));
    act(() => listener!.delta!("Current reply", { ...next, rev: 1 }));
    expect(transcript.previewInput).toBe("pending:current");
    push({ items: [{ ...first(), id: "segment:next:input", seq: next.inputSeq, client_msg_id: "current" }], from_seq: 13162, to_seq: 13163 });
    act(() => listener!.delta!("Obsolete", { ...old, rev: 9 }));
    expect(transcript.previewInput).toBe("segment:next:input");
    expect(transcript.preview?.getSnapshot()).toBe("Current reply");
  });
});

// An older page or a fold asked for one conversation that comes back after the chat moved to another (or the
// transcript was rewritten) is dropped, and a second ask while one is on its way sends nothing.
describe("race", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/api")>()),
      api: (url: string, options?: { signal?: AbortSignal }) => new Promise((resolve, reject) => calls.push({ url, signal: options?.signal, resolve, reject })),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/store")>()),
      listenSession: () => () => {},
      send: () => {},
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  interface Pending {
    url: string;
    signal?: AbortSignal;
    resolve: (p: ItemsPage) => void;
    reject: (e: unknown) => void;
  }

  const calls: Pending[] = [];

  let host: HTMLDivElement;

  let root: Root;

  let shown: Transcript;

  function Probe({ sid, showWork = false }: { sid: string; showWork?: boolean }) {
    shown = useTranscript("m", sid);
    const segment = showWork && segments(shown.items)[0];
    return segment ? <SegmentView seg={segment} live={false} mid="m" sid={sid} expandFold={shown.expandFold} /> : null;
  }

  let stitched: Stitched;

  const engineHistory: EngineLeg[] = [
    { session_id: "A", agent: "claude", until: "2026-11-15T09:10:00Z" },
    { session_id: "B", agent: "codex", until: "2026-11-15T09:20:00Z" },
  ];

  function StitchedProbe() {
    const tr = useTranscript("m", "A");
    stitched = useEarlierStretches("m", "A", engineHistory, tr);
    return stitched.host && <EarlierStretches {...stitched.host} role="agent" />;
  }

  const render = (sid: string) => act(() => root.render(<Probe sid={sid} />));

  const item = (id: string, seq: number): Item => ({ id, seq, role: "user", kind: "text", text: id });

  /** The one pending request whose URL has all of `parts`, settled with `page`. */
  async function answer(parts: string[], page: ItemsPage) {
    const i = calls.findIndex((c) => parts.every((p) => c.url.includes(p)));
    expect(i, `a pending request for ${parts.join(" ")}`).toBeGreaterThanOrEqual(0);
    const [c] = calls.splice(i, 1);
    await act(async () => c.resolve(page));
  }

  async function fail(parts: string[]) {
    const i = calls.findIndex((c) => parts.every((p) => c.url.includes(p)));
    expect(i).toBeGreaterThanOrEqual(0);
    const [c] = calls.splice(i, 1);
    await act(async () => c.reject(new Error("boom")));
  }

  const ids = () => shown.items.map((i) => i.id);

  beforeEach(() => {
    calls.length = 0;
    forgetExpanded();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  describe("useTranscript older pages", () => {
    it.each(["success", "failure"])("drops an older page's late %s on a session switch", async (outcome) => {
      render("A");
      await answer(["/m/A/items?", "turns=6"], { items: [item("a10", 10)], has_more: true, to_seq: 10 });
      let pending!: Promise<symbol | undefined>;
      act(() => { pending = shown.loadEarlier(); });
      expect(shown.loadingEarlier).toBe(true);
      const old = calls[0];

      render("B");
      expect(old.signal?.aborted).toBe(true);
      await answer(["/m/B/items?", "turns=6"], { items: [item("b50", 50)], has_more: true, to_seq: 50 });
      const request = ["/m/A/items?", "before_seq=10"];
      if (outcome === "success") await answer(request, { items: [item("a1", 1)], has_more: false });
      else await fail(request);
      expect(await pending).toBeUndefined();
      expect(ids()).toEqual(["b50"]);
      expect(shown).toMatchObject({ loadingEarlier: false, hasMore: true, error: "" });
      expect(shown.earlierError).toBeUndefined();
      act(() => void shown.loadEarlier());
      await answer(["/m/B/items?", "before_seq=50"], { items: [item("b40", 40)], has_more: false });
      expect(ids()).toEqual(["b40", "b50"]);
      expect(shown.hasMore).toBe(false);
    });

    it("drops a fold of the last conversation that lands after the switch", async () => {
      render("A");
      const fold: Item = { ...item("f", 3), kind: "fold", fold: { through_seq: 8 } } as Item;
      await answer(["/m/A/items?", "turns=6"], { items: [fold, item("a10", 10)], to_seq: 10 });
      let pending!: Promise<unknown>;
      act(() => void (pending = shown.expandFold(fold)));
      const old = calls.find((call) => call.url.includes("from_seq=3"));
      const expandInA = shown.expandFold;
      render("B");
      expect(old?.signal?.aborted).toBe(true);
      await answer(["/m/B/items?", "turns=6"], { items: [item("b50", 50)], to_seq: 50 });
      await answer(["/m/A/items?", "from_seq=3"], { items: [item("a4", 4)] });
      await act(async () => pending);

      expect(await pending).toBe(false);
      expect(await expandInA(fold)).toBe(false);
      expect(ids()).toEqual(["b50"]);
    });

    it("shows the first fold page, aborts when the group closes and resumes at the unread page", async () => {
      const tool = (seq: number): Item => ({
        id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_name: "Read", tool_use_id: `read-${seq}`,
        usage: [{ model: "case-model", in: 10 }],
      });
      const fold: Item = {
        id: "fold:t3#0", seq: 3, role: "assistant", kind: "fold",
        fold: { items: 3, tools: 3, thoughts: 0, through_seq: 7, through_id: "t7#0", supervision_user: true, usage: [{ model: "case-model", in: 30 }] },
      };
      await act(() => root.render(<Probe sid="A" showWork />));
      await answer(["turns=6"], { items: [item("a1", 1), fold], to_seq: 7 });
      const toggle = () => {
        const button = host.querySelector<HTMLButtonElement>("[data-work-group] button[aria-expanded]");
        expect(button).toBeTruthy();
        return act(() => button?.click());
      };

      await toggle();
      await answer(["from_seq=3"], { items: [tool(3)], more: true });
      expect(ids()).toEqual(["a1", "t3#0", fold.id]);
      expect(shown.items[1].supervisionUser).toBe(true);
      expect(shown.items[2]).toMatchObject({ seq: 4, fold: { items: 2, tools: 2, usage: [{ in: 20 }] } });
      const interrupted = calls.find((call) => call.url.includes("from_seq=4"));
      expect(interrupted?.signal?.aborted).toBe(false);
      await toggle();
      expect(interrupted?.signal?.aborted).toBe(true);
      await answer(["from_seq=4"], { items: [tool(5)], more: true });
      expect(ids()).toEqual(["a1", "t3#0", fold.id]);

      await toggle();
      await answer(["from_seq=4"], { items: [tool(5), tool(7)], more: false });
      expect(ids()).toEqual(["a1", "t3#0", "t5#0", "t7#0"]);
      expect(shown.items.slice(1).every((step) => step.supervisionUser)).toBe(true);
    });

    it("sends one request when asked twice before a render", async () => {
      render("A");
      await answer(["/m/A/items?", "turns=6"], { items: [item("a10", 10)], has_more: true, to_seq: 10 });
      act(() => {
        void shown.loadEarlier();
        void shown.loadEarlier();
      });
      expect(calls.filter((c) => c.url.includes("before_seq="))).toHaveLength(1);

      await answer(["/m/A/items?", "before_seq=10"], { items: [item("a5", 5)], has_more: true });
      expect(ids()).toEqual(["a5", "a10"]);
      expect(shown.loadingEarlier).toBe(false);
      // the next ask goes out once the first is in
      act(() => void shown.loadEarlier());
      expect(calls.filter((c) => c.url.includes("before_seq=5"))).toHaveLength(1);
    });

    it("joins an A → B → A page until the earlier stretch renders, then asks from its new cursor", async () => {
      act(() => root.render(<StitchedProbe />));
      await answer(["/m/A/items?", "turns=6"], {
        items: [{ ...item("live-a", 9), ts: "2026-11-15T09:25:00Z" }], has_more: true,
      });
      act(() => void stitched.loadEarlier());
      await answer(["/m/A/items?", "before_seq=9"], {
        items: [{ ...item("old-a", 3), ts: "2026-11-15T09:06:00Z" }], has_more: true,
      });
      act(() => void stitched.loadEarlier());
      await answer(["/m/B/items?"], {
        items: [{ ...item("middle-b", 2), ts: "2026-11-15T09:15:00Z" }], has_more: false,
      });
      expect(host.querySelector('[data-engine-stretch="A"]')?.textContent).toContain("old-a");

      let joined!: Promise<symbol | undefined>;
      let result: symbol | undefined;
      await act(async () => {
        const first = stitched.loadEarlier();
        const pending = calls.shift()!;
        expect(pending.url).toContain("before_seq=3");
        pending.resolve({ items: [{ ...item("first-a", 1), ts: "2026-11-15T09:01:00Z" }], has_more: true });
        result = await first;
        expect(host.querySelector('[data-engine-stretch="A"]')?.textContent).not.toContain("first-a");
        joined = stitched.loadEarlier();
        expect(calls).toHaveLength(0);
      });
      expect(await joined).toBe(result);
      expect(host.querySelector('[data-engine-stretch="A"]')?.textContent).toContain("first-a");
      act(() => void stitched.loadEarlier());
      await answer(["/m/A/items?", "before_seq=1"], { items: [], has_more: false });
      expect(stitched.hasMore).toBe(false);
    });

    it("reports a fold read cut off by the page cap as incomplete", async () => {
      render("A");
      const fold: Item = { ...item("f", 3), kind: "fold", fold: { through_seq: 100 } } as Item;
      await answer(["/m/A/items?", "turns=6"], { items: [fold], to_seq: 3 });
      let pending!: Promise<unknown>;
      act(() => void (pending = shown.expandFold(fold)));
      for (let n = 0; n < 20; n++) await answer(["from_seq=", "through_seq=100"], { items: [item(`a${n + 4}`, n + 4)], more: true });
      expect(await pending).toBe(false);
      act(() => void (pending = shown.expandFold(fold)));
      await answer(["from_seq=24", "through_seq=100"], { items: [item("a100", 100)], more: false });
      expect(await pending).toBe(true);
      expect(ids()).toContain("a4");
      expect(ids()).toContain("a100");
    });
  });

  it.each(["", "segment:new:"])("retries work via the logical session and replaces the spinner for %s", async (prefix) => {
    const seq = prefix ? 760 : 600;
    const start = prefix + "tool#0";
    const end = prefix + "result#0";
    const fold: Item = { id: "fold:" + start, seq, role: "assistant", kind: "fold",
      fold: { items: 2, tools: 1, thoughts: 0, through_seq: seq + 1, through_id: end } };
    act(() => root.render(<Probe sid="main" showWork />));
    await answer(["turns=6"], { items: [item(prefix + "input#0", seq - 1), fold], history: "logical", to_seq: seq + 1 });
    act(() => host.querySelector<HTMLButtonElement>("[data-work-group] button[aria-expanded]")!.click());
    const query = ["/m/main/items?", "from_seq=" + seq, "through_seq=" + (seq + 1)];
    await fail(query);
    expect(host.textContent).toContain("没能取回这段过程");
    expect(host.textContent).not.toContain("正在取");
    act(() => host.querySelector<HTMLButtonElement>('[role="status"] button')!.click());
    await answer(query, { items: [
      { id: start, seq, role: "assistant", kind: "tool_use", tool_name: "Read", tool_use_id: prefix + "read" },
      { id: end, seq: seq + 1, role: "user", kind: "tool_result", tool_use_id: prefix + "read", text: "Done" },
    ], history: "logical", more: true });
    expect(ids()).toEqual([prefix + "input#0", start, end]);
    expect(host.textContent).not.toMatch(/没能取回|正在取/);
    expect(calls).toHaveLength(0);
  });

  it("refuses a range from a different logical generation and reloads its tail", async () => {
    render("main");
    const fold = { ...item("fold:x", 3), kind: "fold", fold: { through_seq: 4 } } as Item;
    await answer(["turns=6"], { items: [fold], to_seq: 4, history: "logical:a" });
    let read!: Promise<unknown>;
    act(() => void (read = shown.expandFold(fold)));
    await answer(["from_seq=3"], { items: [item("wrong", 4)], history: "logical:b" });
    expect(await read).toBe(false);
    expect(ids()).not.toContain("wrong");
    await answer(["turns=6"], { items: [item("next", 5)], to_seq: 5, history: "logical:b" });
    expect(ids()).toEqual(["next"]);
  });
});

describe("subscribe", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../../lib/api")>()),
      api: (url: string) => new Promise((resolve, reject) => calls.push({ url, resolve, reject })),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (orig) => {
      const real = await orig<typeof import("../../lib/store")>();
      return {
        ...real,
        getState: () => ({ ...real.getState(), features }),
        listenSession: (_mid: string, _sid: string, h: typeof handlers) => {
          handlers = h;
          return () => {};
        },
        send: (msg: Record<string, unknown>) => sent.push(msg),
      };
    })(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  interface Pending {
    url: string;
    resolve: (p: ItemsPage) => void;
    reject: (e: unknown) => void;
  }

  const calls: Pending[] = [];

  const sent: Record<string, unknown>[] = [];

  let features: string[] = [];

  let handlers: { reconnected?: () => void; watching?: () => void; items?: (event: ItemsEvent) => void } = {};

  let host: HTMLDivElement;

  let root: Root;

  let shown: Transcript;

  function Probe() {
    shown = useTranscript("m", "A");
    return null;
  }

  const item = (id: string, seq: number): Item => ({ id, seq, role: "user", kind: "text", text: id });

  const subscribes = () => sent.filter((m) => m.type === "subscribe");

  const hello = () => act(() => handlers.reconnected?.());

  async function settleFirstRead(page: ItemsPage | Error) {
    const i = calls.findIndex((c) => c.url.includes("/m/A/items?") && c.url.includes("turns=6"));
    expect(i, "the first page's request").toBeGreaterThanOrEqual(0);
    const [c] = calls.splice(i, 1);
    await act(async () => (page instanceof Error ? c.reject(page) : c.resolve(page)));
  }

  beforeEach(() => {
    calls.length = 0;
    sent.length = 0;
    handlers = {};
    features = [];
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() => root.render(<Probe />));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    clearConversationDeletions();
    resetLive();
  });

  describe("useTranscript subscribe", () => {
    it("does not subscribe on a hello that comes while the first page is on its way", async () => {
      hello();
      expect(subscribes()).toEqual([]);
      await settleFirstRead({ items: [item("a9", 9), item("a10", 10)], to_seq: 10 });
      // one subscribe, from where the page ends: the hub sends only what came after it
      expect(subscribes()).toEqual([expect.objectContaining({ session_id: "A", since_seq: 10 })]);
    });

    it("resubscribes from what it has on a hello after the first page", async () => {
      await settleFirstRead({ items: [item("a10", 10)], to_seq: 10 });
      sent.length = 0;
      hello();
      expect(subscribes()).toEqual([expect.objectContaining({ session_id: "A", since_seq: 10 })]);
    });

    it("subscribes the replacement socket while a reconnect read is still pending", async () => {
      await settleFirstRead(new ApiError(502, "Bad gateway", {}));
      sent.length = 0;
      hello();
      hello();
      expect(subscribes()).toHaveLength(2);
      expect(calls).toHaveLength(1);
      await act(async () => handlers.items?.({ machine_id: "m", session_id: "A", history: "current",
        items: [item("recovered", 42)], to_seq: 42, has_more: true, backlog: true }));
      await settleFirstRead(new ApiError(502, "Bad gateway", {}));
      expect(shown.items.map((it) => it.id)).toEqual(["recovered"]);
      expect(shown.authoritative).toBe(true);
      expect(shown.error).toBe("");
    });

    it("resumes in-place revisions and retires both cursors on a rewrite discovered by HTTP", async () => {
      features = ["session_item_upserts_v1"];
      await settleFirstRead({ items: [item("old", 3), item("recent", 10)], history: "history", to_seq: 10 });
      await act(async () => handlers.items?.({ machine_id: "m", session_id: "A", history: "history", from_seq: 10,
        to_seq: 10, item_cursor: "epoch:8", items: [{ ...item("old", 3), text: "Revised older item" }] }));
      expect(shown.items.find(i => i.id === "old")?.text).toBe("Revised older item");
      sent.length = 0;
      hello();
      expect(subscribes()).toEqual([expect.objectContaining({ since_seq: 10, item_cursor: "epoch:8" })]);

      // This hub does not say when the stream runs again, so the page reads right after a hello.
      await settleFirstRead({ items: [item("replacement", 1)], history: "next", to_seq: 1 });
      expect(shown.items.map(i => i.id)).toEqual(["replacement"]);
      expect(subscribes().at(-1)).toMatchObject({ since_seq: 1, item_cursor: undefined });
      hello();
      expect(subscribes().at(-1)).toMatchObject({ since_seq: 1, item_cursor: "unconfirmed" });
      expect(subscribes()).toHaveLength(3);
    });

    it("requests a snapshot when a negotiated watch disconnected before its first upsert cursor", async () => {
      features = ["session_item_upserts_v1"];
      await settleFirstRead({ items: [item("recent", 10)], history: "history", to_seq: 10 });
      expect(subscribes()[0].item_cursor).toBeUndefined();
      sent.length = 0;
      hello();
      expect(subscribes()[0]).toMatchObject({ since_seq: 10, item_cursor: "unconfirmed" });
    });

    it("watches again without a cursor when the hub has expired it, and keeps the rows it shows", async () => {
      await settleFirstRead({ items: [item("older", 3), item("recent", 10)], history: "history", to_seq: 10 });
      await act(async () => handlers.items?.({ machine_id: "m", session_id: "A", items: [], item_cursor: "old:4" }));
      sent.length = 0;
      await act(async () => handlers.items?.({ machine_id: "m", session_id: "A", items: [], item_reset: true }));
      expect(subscribes()).toEqual([expect.objectContaining({ since_seq: 10, item_cursor: undefined })]);
      expect(shown).toMatchObject({ authoritative: true, loading: false });
      await settleFirstRead({ items: [{ ...item("recent", 10), text: "Edited while the hub was away" }], history: "history", from_seq: 9, to_seq: 10, has_more: true });
      expect(shown.items.map(i => i.text)).toEqual(["older", "Edited while the hub was away"]);
      expect(subscribes()).toHaveLength(1);
    });

    describe("a hub that says when the stream starts", () => {
      const watching = () => act(async () => handlers.watching?.());
      const pages = () => calls.filter((c) => c.url.includes("turns=6")).length;
      beforeEach(() => { vi.useFakeTimers(); features = ["session_item_upserts_v1", "session_watching_v1"]; });
      afterEach(() => vi.useRealTimers());

      it("opens a chat with one read: the stream that its subscribe started is covered", async () => {
        await settleFirstRead({ items: [item("a10", 10)], history: "h", to_seq: 10 });
        await watching();
        expect(pages()).toBe(0);
      });

      it("reads the newest page once each time the stream starts again, and after a slow start", async () => {
        await settleFirstRead({ items: [item("a10", 10)], history: "h", to_seq: 10 });
        vi.advanceTimersByTime(12_000); // the computer took the first watch late
        await watching();
        expect(pages()).toBe(1);
        await watching(); // it started again while that read was out
        expect(pages()).toBe(1);
        await settleFirstRead({ items: [item("a10", 10), item("a11", 11)], history: "h", from_seq: 9, to_seq: 11 });
        expect(shown.items.map(i => i.id)).toEqual(["a10", "a11"]);
        expect(pages()).toBe(1);
        await settleFirstRead({ items: [item("a11", 11), item("a12", 12)], history: "h", from_seq: 10, to_seq: 12 });
        expect(shown.items.map(i => i.id)).toEqual(["a10", "a11", "a12"]);
        expect(pages()).toBe(0);
        expect(subscribes()).toHaveLength(1);
      });

      it("leaves a reconnect to the stream's start", async () => {
        await settleFirstRead({ items: [item("a10", 10)], history: "h", to_seq: 10 });
        hello();
        expect(subscribes()).toHaveLength(2);
        expect(pages()).toBe(0);
        await watching();
        expect(pages()).toBe(1);
      });

      it("retries a failed read with growing waits, silently, and stops", async () => {
        await settleFirstRead({ items: [item("a10", 10)], history: "h", to_seq: 10 });
        hello();
        await watching();
        let tries = 0;
        for (let waited = 0; waited < 600_000; waited += 1000) {
          if (pages()) {
            tries++;
            await settleFirstRead(new ApiError(503, "restarting", {}));
          }
          expect(shown).toMatchObject({ error: "", authoritative: true, loading: false });
          await act(async () => void vi.advanceTimersByTime(1000));
        }
        expect(tries).toBe(9);
        await watching(); // a new reason starts over
        expect(pages()).toBe(1);
      });

      it("asks a hub that keeps losing its journal less and less often", async () => {
        await settleFirstRead({ items: [item("a10", 10)], history: "h", to_seq: 10 });
        sent.length = 0;
        for (let n = 0; n < 60; n++) {
          await act(async () => handlers.items?.({ machine_id: "m", session_id: "A", items: [], item_reset: true }));
          await act(async () => void vi.advanceTimersByTime(1000));
        }
        expect(subscribes().length).toBeLessThan(8);
      });
    });

    it("still lets the subscription bring the last turns when the first read failed", async () => {
      hello();
      await settleFirstRead(new Error("boom"));
      expect(subscribes()).toHaveLength(1);
      expect(subscribes()[0].since_seq).toBeUndefined();
    });
  });

  it("clears the session's cached live retry on unmount", async () => {
    await settleFirstRead({ items: [item("a10", 10)], to_seq: 10 });
    receiveLive({ machine_id: "m", session_id: "A", live: { retry_error: "429 Synthetic rate limit for retry capture", retry_attempt: 5, retry_max: 10 } }, 1000);
    expect(liveEntry("m", "A")).toBeDefined();
    act(() => root.unmount());
    expect(liveEntry("m", "A")).toBeUndefined();
    root = createRoot(host);
  });

  it("never resubscribes or displays a page that arrives after deletion", async () => {
    await act(async () => rememberConversationDeleted("m", "A"));
    await settleFirstRead({ items: [item("late", 10)], to_seq: 10 });
    hello();
    expect(subscribes()).toEqual([]);
    expect(sent.some((m) => m.type === "unsubscribe" && m.session_id === "A")).toBe(true);
  });

  it("drops an older page that returns after the conversation is deleted", async () => {
    await settleFirstRead({ items: [item("a10", 10)], to_seq: 10, has_more: true });
    let read!: Promise<symbol | undefined>;
    act(() => { read = shown.loadEarlier(); });
    const older = calls.shift()!;
    expect(older.url).toContain("before_seq=10");

    await act(async () => {
      rememberConversationDeleted("m", "A");
      older.resolve({ items: [item("late", 5)], has_more: false });
      expect(await read).toBeUndefined();
      expect(await shown.loadEarlier()).toBeUndefined();
      expect(calls).toHaveLength(0);
    });

    expect(shown.items).toEqual([]);
    expect(shown.loadingEarlier).toBe(false);
  });

  it("recognizes a cold old link's 410 without a prior websocket deletion event", async () => {
    await settleFirstRead(new ApiError(410, "Conversation deleted", { code: "conversation_deleted" }));
    expect(conversationDeleted("m", "A")).toBe(true);
    expect(subscribes()).toEqual([]);
  });
});
