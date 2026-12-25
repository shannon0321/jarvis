// @vitest-environment jsdom
import type { ConversationRole } from "../../lib/conversation-role";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { EngineLeg, Item, ItemsPage } from "../../lib/types";
import { type LiveTranscript, type Stitched, type StretchesReport, useEarlierStretches } from "./useEarlierStretches";
import EarlierStretches from "./EarlierStretches";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const { default: EarlierStretchesBasics } = await import("./EarlierStretches");
vi.mock("./Lines", () => swapped.mock("./Lines", {}, ["ChatLineView"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("basics", () => {
  isolateBlock({ swapped });

  // The divider wiring is what these cases cover: the full chat row subtree (SegmentView and its hooks) is mounted
  // through ChatView's own tests, and needs providers this direct harness does not provide.
  beforeAll(async () => {
    swapped.current.set("./Lines", await (() => ({ ChatLineView: ({ line }: { line: { id: string; kind: string } }) => <div data-line={line.id} data-line-kind={line.kind} /> }))());
  });

  const T0 = Date.parse("2026-11-12T09:00:00Z");

  const at = (m: number) => new Date(T0 + m * 60_000).toISOString();

  const item = (seq: number, m: number): Item => ({ id: `i${seq}#0`, seq, role: "assistant", kind: "text", text: `at ${m}`, ts: at(m) });

  const noop = async () => {};

  const live = (items: Item[]): LiveTranscript => ({ items, hasMore: false, loading: false, loadingEarlier: false, loadEarlier: async () => undefined, expandFold: noop });

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    host = document.createElement("div");
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  });

  describe("EarlierStretches", () => {
    it("waits for an earlier engine's backoff and shares its next page", async () => {
      vi.useFakeTimers();
      const get = vi.fn()
        .mockResolvedValueOnce(new Response("offline", { status: 503 }))
        .mockResolvedValueOnce(Response.json({ items: [item(1, 1)], has_more: false }));
      vi.stubGlobal("fetch", get);
      try {
        let latest!: StretchesReport;
        const history = [{ session_id: "a", agent: "claude", until: at(10) }];
        await act(() => root.render(
          <EarlierStretchesBasics role="agent" mid="m" sid="b" scope="m/b" history={history} live={live([item(2, 11)])}
            report={(_scope, report) => { latest = report; }} />,
        ));
        await act(async () => { await latest.loadEarlier(); });
        let first!: Promise<symbol | undefined>;
        let second!: Promise<symbol | undefined>;
        act(() => {
          first = latest.loadEarlier({ waitForRetry: true });
          second = latest.loadEarlier({ waitForRetry: true });
        });
        expect(get).toHaveBeenCalledTimes(1);
        await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
        const page = await first;
        expect(typeof page).toBe("symbol");
        expect(await second).toBe(page);
        expect(get).toHaveBeenCalledTimes(2);
      } finally {
        vi.useRealTimers();
        vi.unstubAllGlobals();
      }
    });

    // #11450: an earlier stretch whose computer can't find its history (404 not_found, with a reason or detail) ends
    // there, as an empty page did: no error and no retry, and the older stretches still load.
    it.each([
      ["reason", { error: "Persona can't find its history", code: "not_found", reason: "no_transcript" }],
      ["detail only", { error: "Persona can't find its history", code: "not_found", detail: "transcript for session b not found" }],
    ])("ends an earlier stretch its computer can't find (%s) and loads the older ones", async (_kind, missing) => {
      const asked: string[] = [];
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
        const sid = /\/sessions\/m\/([^/]+)\/items\?/.exec(String(input))?.[1] ?? "";
        asked.push(sid);
        if (sid === "b") return Response.json(missing, { status: 404 });
        return Response.json({ items: [item(1, 1)], has_more: false });
      }));
      try {
        const reports: StretchesReport[] = [];
        const history = [{ session_id: "a", agent: "claude", until: at(10) }, { session_id: "b", agent: "codex", until: at(20) }];
        await act(() => root.render(
          <EarlierStretchesBasics role="agent" mid="m" sid="c" scope="m/c" history={history} live={live([item(2, 21)])} report={(_s, r) => { reports.push(r); }} />,
        ));
        for (let n = 0; n < history.length && reports.at(-1)?.hasMore; n++) {
          await act(async () => { await reports.at(-1)?.loadEarlier(); });
        }
        expect(asked.filter((sid) => sid === "b")).toHaveLength(1);
        expect(asked).toContain("a");
        expect(reports.at(-1)?.hasMore).toBe(false);
        expect(host.querySelector("[data-engine-stretch-error]")).toBeNull();
        expect(host.querySelector('[data-engine-stretch="a"] [data-line]')).not.toBeNull();
      } finally {
        vi.unstubAllGlobals();
      }
    });

    // The hub's own 404 (a computer it does not know any more) says nothing about the stretch: it is retried as any
    // failure, and the older stretches wait (#11450).
    it("keeps retrying an earlier stretch on the hub's own 404", async () => {
      const asked: string[] = [];
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
        const sid = /\/sessions\/m\/([^/]+)\/items\?/.exec(String(input))?.[1] ?? "";
        asked.push(sid);
        if (sid === "b" && asked.length === 1) return Response.json({ error: "No such computer", code: "not_found" }, { status: 404 });
        return Response.json({ items: [item(1, 1)], has_more: false });
      }));
      try {
        const reports: StretchesReport[] = [];
        const history = [{ session_id: "a", agent: "claude", until: at(10) }, { session_id: "b", agent: "codex", until: at(20) }];
        await act(() => root.render(
          <EarlierStretchesBasics role="agent" mid="m" sid="c" scope="m/c" history={history} live={live([item(2, 21)])} report={(_s, r) => { reports.push(r); }} />,
        ));
        for (let n = 0; n < 3; n++) {
          await act(async () => { await reports.at(-1)?.loadEarlier(); });
        }
        expect(asked).toEqual(["b"]);
        expect(reports.at(-1)?.hasMore).toBe(true);
        const retry = host.querySelector<HTMLButtonElement>("[data-engine-stretch-error] button")!;
        await act(async () => retry.click());
        expect(asked).toEqual(["b", "b"]);
        expect(host.querySelector("[data-engine-stretch-error]")).toBeNull();
      } finally {
        vi.unstubAllGlobals();
      }
    });

    // #8160: an earlier stretch gets a divider over the first line of each day it covers, day-only keys, and a day split
    // across an engine switch is labelled once.
    const drawWithFetch = async (sid: string, history: EngineLeg[], items: Item[], pages: Record<string, Item[]>, role: ConversationRole = "agent") => {
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        const m = /\/sessions\/m\/([^/]+)\/items\?/.exec(url);
        const body = m && pages[m[1]] ? { items: pages[m[1]], has_more: false } : { items: [] };
        return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      }));
      const reports: StretchesReport[] = [];
      await act(() => root.render(
        <EarlierStretchesBasics mid="m" sid={sid} scope={`m/${sid}`} history={history} live={live(items)} report={(_s, r) => { reports.push(r); }} role={role} />,
      ));
      for (let n = 0; n < history.length && reports.at(-1)?.hasMore; n++) {
        await act(async () => { await reports.at(-1)?.loadEarlier(); });
      }
      return reports;
    };
    const dayAt = (m: number) => new Date(T0 + m * 60_000).toLocaleDateString("sv");
    const dividerIds = () => [...host.querySelectorAll("[data-day-divider]")].map((el) => el.getAttribute("data-day-divider"));
    // a full exchange: user and reply make their own segment, so each carries its own day
    const exchange = (qSeq: number, qM: number, aSeq: number, aM: number): Item[] => [
      { id: `u${qSeq}#0`, seq: qSeq, role: "user", kind: "text", text: `q${qSeq}`, ts: at(qM) },
      { id: `a${aSeq}#0`, seq: aSeq, role: "assistant", kind: "text", text: `r${aSeq}`, ts: at(aM) },
    ];

    it("puts one divider per day boundary inside a loaded earlier stretch", async () => {
      const history = [{ session_id: "a", agent: "claude", until: at(10) }];
      const pages = { a: [...exchange(1, 1, 2, 2), ...exchange(3, 60 * 24 + 5, 4, 60 * 24 + 6)] };
      const reports = await drawWithFetch("b", history, [item(5, 60 * 24 + 11)], pages);
      expect(dividerIds()).toEqual([`day-${dayAt(1)}`, `day-${dayAt(60 * 24 + 5)}`]);
      // the days the stretch covers are reported for the live transcript's own divider guard
      expect(reports.at(-1)!.dayKeys).toEqual([dayAt(1), dayAt(60 * 24 + 5)]);
    });

    it("labels a day split across two stretches once: the later stretch's opening divider is skipped", async () => {
      const history = [
        { session_id: "a", agent: "claude", until: at(10) },
        { session_id: "b", agent: "codex", until: at(60 * 48 + 10) },
      ];
      // a's first stretch (from the live session's items) and the live one; b's page opens on a's day then crosses one
      const liveItems = [...exchange(1, 1, 2, 2), ...exchange(9, 60 * 48 + 21, 10, 60 * 48 + 22)];
      const pages = { b: [...exchange(3, 20, 4, 21), ...exchange(5, 60 * 24 + 11, 6, 60 * 24 + 12)] };
      await drawWithFetch("a", history, liveItems, pages);
      const ids = dividerIds();
      expect(new Set(ids).size).toBe(ids.length); // no day twice
      // day 0 from a, day 1 from b's boundary; b opens on day 0 and adds no second divider for it
      expect(ids).toEqual([`day-${dayAt(1)}`, `day-${dayAt(60 * 24 + 11)}`]);
    });

    it("never reports a day a stretch meets only inside a folded item, so it cannot suppress the live divider (#8160)", async () => {
      const history = [{ session_id: "a", agent: "claude", until: at(10) }];
      // stretch a: a day-0 exchange, then a folded tool run whose recorded time crosses midnight into day 1. The fold is
      // a step inside the day-0 segment, not a line of its own, so the stretch draws no day-1 divider.
      const folded: Item = {
        id: "fold:f3#0", seq: 3, role: "assistant", kind: "fold", ts: at(60 * 24),
        fold: { items: 4, tools: 2, thoughts: 0, through_seq: 4, until: at(60 * 24) },
      };
      const pages = { a: [...exchange(1, 1, 2, 2), folded] };
      // the live stretch opens on the day the fold only reached: its divider must survive the guard
      const liveItems = exchange(9, 60 * 24 + 120, 10, 60 * 24 + 121);
      const reports = await drawWithFetch("b", history, liveItems, pages);
      // the stretch itself draws the day-0 divider only
      expect(dividerIds()).toEqual([`day-${dayAt(1)}`]);
      // the reported guard days equal the dividers drawn: the fold's midnight day is not among them
      expect(reports.at(-1)!.dayKeys).toEqual([dayAt(1)]);
    });

    it("keeps supervision rounds top-level in earlier stretches only for supervisor sessions while preserving non-supervisor folding", async () => {
      const history = [{ session_id: "a", agent: "claude", until: at(10) }];
      const ordinarySupervision = [
        "📋 Supervision: 1 of the tasks you handed out need you",
        '<persona-supervision level="triage" />',
        "This is a supervision message from Persona",
        "1. Task “Example build” (todo_1, signal=worker_stopped): the worker ended its turn",
      ].join("\n");
      const pages = {
        a: [
          { id: "sup1#0", seq: 1, role: "user", kind: "text", text: ordinarySupervision, ts: at(1) } as Item,
          { id: "ans2#0", seq: 2, role: "assistant", kind: "text", text: "Reviewed earlier stretch output.", ts: at(2) } as Item,
        ],
      };
      await drawWithFetch("b", history, [item(5, 20)], pages, "supervisor");
      const supLines = [...host.querySelectorAll("[data-line-kind]")].map((el) => el.getAttribute("data-line-kind"));
      expect(supLines).toEqual(["segment"]);

      // Non-supervisor Agent session receiving a non-worker_supervise supervision round preserves existing folding.
      await drawWithFetch("c", history, [item(5, 20)], pages, "agent");
      const workerLines = [...host.querySelectorAll("[data-line-kind]")].map((el) => el.getAttribute("data-line-kind"));
      expect(workerLines).toEqual(["supervision"]);
    });
  });
});

describe("reads", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("./Lines", await (() => ({ ChatLineView: () => null }))());
  });

  const earlier = "2026-01-01T00:00:00Z";

  const tail = "2026-01-03T00:00:00Z";

  const history: EngineLeg[] = [
    { session_id: "a", agent: "claude", until: "2026-01-01T23:59:59Z" },
    { session_id: "b", agent: "codex", until: "2026-01-02T23:59:59Z" },
  ];

  const text = (id: string, seq: number, ts = earlier): Item => ({ id, seq, ts, role: "user", kind: "text", text: id });

  const work = (seq: number): Item => ({ id: `tool-${seq}`, seq, ts: earlier, role: "assistant", kind: "thinking", text: `Step ${seq}` });

  const fold: Item = {
    id: "fold:tool-10", seq: 10, ts: earlier, kind: "fold", role: "assistant",
    fold: { items: 21, tools: 0, thoughts: 21, through_seq: 30, through_id: "tool-30" },
  };

  const live: LiveTranscript = {
    items: [text("live-a", 100, tail)], hasMore: false, loading: false, loadingEarlier: false,
    loadEarlier: async () => undefined, expandFold: async () => false,
  };

  interface Request {
    url: URL;
    signal?: AbortSignal | null;
    resolve: (response: Response) => void;
  }

  let root: Root;

  let stitched: Stitched;

  let requests: Request[];

  function Probe({ transcript, windowEpoch }: { transcript: LiveTranscript; windowEpoch: number }) {
    stitched = useEarlierStretches("machine", "a", history, transcript, windowEpoch);
    return stitched.host && <EarlierStretches {...stitched.host} role="agent" />;
  }

  beforeEach(() => {
    root = createRoot(document.createElement("div"));
    requests = [];
    vi.stubGlobal("fetch", (url: string, init: RequestInit) => new Promise<Response>((resolve) => {
      requests.push({ url: new URL(url, "https://example.com"), signal: init.signal, resolve });
    }));
  });

  afterEach(() => {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  });

  function draw(transcript = live, windowEpoch = 0) {
    act(() => root.render(<Probe transcript={transcript} windowEpoch={windowEpoch} />));
  }

  function readEarlier() {
    let result!: ReturnType<Stitched["loadEarlier"]>;
    act(() => { result = stitched.loadEarlier(); });
    return result;
  }

  function take() {
    const request = requests.shift();
    expect(request?.url.pathname).toMatch(/\/sessions\/machine\/b\/items$/);
    return request!;
  }

  async function answer(request: Request, page: ItemsPage) {
    await act(async () => request.resolve(Response.json(page)));
  }

  const earlierB = () => stitched.stretches.find((stretch) => stretch.sid === "b")!;

  async function showFold(hasMore = false) {
    const loaded = readEarlier();
    const request = take();
    expect(request.url.searchParams.get("before_seq")).toBeNull();
    await answer(request, { items: [text("early-b", 9), fold], has_more: hasMore });
    expect(typeof await loaded).toBe("symbol");
  }

  it("pauses an earlier fold at the interactive batch limit and resumes at its unread suffix", async () => {
    draw();
    await showFold();
    const { expandFold } = earlierB();
    const onMore = vi.fn();
    const first = expandFold(fold, undefined, { onMore, resume: false });

    for (let seq = 10; seq < 30; seq++) {
      const request = take();
      expect(request.url.searchParams.get("from_seq")).toBe(String(seq));
      await answer(request, { items: [work(seq)], more: true });
    }
    expect(await first).toBe(false);
    expect(onMore).toHaveBeenCalledTimes(1);
    expect(earlierB().items.at(-1)).toMatchObject({ id: fold.id, seq: 30, fold: { items: 1 } });

    expect(await expandFold(fold, undefined, { onMore, resume: false })).toBe(false);
    expect(requests).toHaveLength(0);
    expect(onMore).toHaveBeenCalledTimes(2);

    const resumed = expandFold(fold, undefined, { onMore, resume: true });
    const request = take();
    expect(request.url.searchParams.get("from_seq")).toBe("30");
    await answer(request, { items: [work(30)], more: false });
    expect(await resumed).toBe(true);
    expect(earlierB().items.map((row) => row.id)).toEqual(["early-b", ...Array.from({ length: 21 }, (_, i) => `tool-${i + 10}`)]);
  });

  it("cancels an earlier fold reader without discarding its accepted prefix", async () => {
    draw();
    await showFold();
    const { expandFold } = earlierB();
    const controller = new AbortController();
    const opened = expandFold(fold, controller.signal);
    await answer(take(), { items: [work(10)], more: true });
    const interrupted = take();
    controller.abort();
    expect(interrupted.signal?.aborted).toBe(true);
    await answer(interrupted, { items: [work(11)], more: true });
    expect(await opened).toBe(false);
    expect(earlierB().items.map((row) => row.id)).toEqual(["early-b", "tool-10", fold.id]);

    const resumed = expandFold(fold);
    const request = take();
    expect(request.url.searchParams.get("from_seq")).toBe("11");
    await answer(request, { items: [work(30)], more: false });
    expect(await resumed).toBe(true);
    expect(earlierB().items.map((row) => row.id)).toEqual(["early-b", "tool-10", "tool-30"]);
  });

  it("reads through the batch boundary for a full earlier-fold expansion", async () => {
    draw();
    await showFold();
    const result = earlierB().expandFold(fold, undefined, { throughEnd: true });
    for (let seq = 10; seq <= 30; seq++) {
      const request = take();
      expect(request.url.searchParams.get("from_seq")).toBe(String(seq));
      await answer(request, { items: [work(seq)], more: seq < 30 });
    }
    expect(await result).toBe(true);
    expect(earlierB().items.at(-1)).toMatchObject({ id: "tool-30" });
    expect(requests).toHaveLength(0);
  });

  it("gives overlapping readers the same physical page receipt", async () => {
    draw();
    const written = readEarlier();
    const request = take();
    const joined = readEarlier();
    expect(requests).toHaveLength(0);
    await answer(request, { items: [text("early-b", 9)], has_more: true });
    expect(typeof await written).toBe("symbol");
    expect(await joined).toBe(await written);
    const next = readEarlier();
    const older = take();
    expect(older.url.searchParams.get("before_seq")).toBe("9");
    await answer(older, { items: [], has_more: false });
    expect(await next).toBeUndefined();
  });

  it.each([
    ["returning to the tail", live, 1],
    ["a rewritten history", { ...live, history: "replacement", items: [text("replacement", 105, tail)] }, 0],
    ["a replacement without a generation", { ...live, replaceEpoch: 1 }, 0],
  ] satisfies [string, LiveTranscript, number][])("cancels physical page and fold reads after %s", async (_reason, transcript, windowEpoch) => {
    draw();
    await showFold(true);
    const expand = earlierB().expandFold;
    const expansion = expand(fold);
    const previousFold = take();
    const paging = readEarlier();
    const previousPage = take();
    expect(previousPage.url.searchParams.get("before_seq")).toBe("9");

    draw(transcript, windowEpoch);
    expect(previousFold.signal?.aborted).toBe(true);
    expect(previousPage.signal?.aborted).toBe(true);
    await answer(previousFold, { items: [work(30)], more: false });
    await answer(previousPage, { items: [text("discarded", 2)], has_more: false });
    expect(await expansion).toBe(false);
    expect(await paging).toBeUndefined();
    expect(await expand(fold)).toBe(false);

    const newest = readEarlier();
    const request = take();
    expect(request.url.searchParams.get("before_seq")).toBeNull();
    await answer(request, { items: [text("fresh-b", 11)], has_more: false });
    expect(typeof await newest).toBe("symbol");
    expect(earlierB().items.map((row) => row.id)).toEqual(["fresh-b"]);
  });

  it("keeps a Manager projection intact when stale terminal engine history is still present", async () => {
    draw();
    const paging = readEarlier();
    const physical = take();
    const items = [text("first", 9), text("segment:next:second", 30, tail)];
    const page = Symbol();
    const loadEarlier = vi.fn(async () => page);
    draw({ ...live, items, history: "logical:generation", hasMore: true, earlierPage: page, loadEarlier });
    expect(physical.signal?.aborted).toBe(true);
    await answer(physical, { items: [text("physical-b", 9)], has_more: false });
    expect(await paging).toBeUndefined();
    expect(stitched.host).toBeNull();
    expect(stitched.liveItems).toBe(items);
    expect(stitched.liveHasMore).toBe(true);
    expect(stitched.projectedLivePage).toBe(page);
    expect(await stitched.loadEarlier()).toBe(page);
    expect(loadEarlier).toHaveBeenCalledOnce();
    expect(requests).toHaveLength(0);
  });
});
