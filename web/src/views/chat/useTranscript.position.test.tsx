// @vitest-environment jsdom
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ItemsEvent, listenSession } from "../../lib/store";
import { chatLines } from "../../lib/chat-lines";
import type { Item, ItemsPage } from "../../lib/types";
import { toast } from "../../ui/atoms";
import { useChatNavigation } from "./use-chat-navigation";
import { useTranscript, type Transcript } from "./useTranscript";

type Listener = Parameters<typeof listenSession>[2];
type Read = { sid: string; query: URLSearchParams; signal: AbortSignal };
const N = 1200;
const seq = (input: number) => input * 4 + 1;
const entry = (input: number) => `segment:leg-${Math.floor(input / 400)}:entry-${input % 400}`;
const inputID = (input: number) => `${entry(input)}#0`;
const tick = (input: number) => `seg:${inputID(input)}`;
const messages = (input: number): Item[] => [
  { id: inputID(input), seq: seq(input), role: "user", kind: "text", text: "" },
  { id: `${entry(input)}#1`, seq: seq(input), role: "user", kind: "text", text: `Question ${input}` },
  { id: `${entry(input)}-answer`, seq: seq(input) + 2, role: "assistant", kind: "text", text: `Answer ${input}` },
];
const buildItems = (count: number) => Array.from({ length: count }, (_, i) => messages(i)).flat();
const fixture = buildItems(N);
const position = (input: number, history = "original") => ({ id: inputID(input), seq: seq(input), history });
const readIDs = (items: Item[]) => items.map((item) => item.id);
const frame = async () => {};

let source: Item[];
let history: string;
let reads: Read[];
let intercept: ((read: Read, page: ItemsPage) => ItemsPage | Promise<ItemsPage>) | undefined;
let listener: Listener;
let transcript: Transcript;
let navigation: ReturnType<typeof useChatNavigation>;
let host: HTMLDivElement;
let root: Root;
const land = vi.fn<(row: HTMLElement) => void>();
const mount = vi.fn<(id: string) => boolean>();

vi.mock("../../lib/api", async (original) => ({
  ...await original<typeof import("../../lib/api")>(),
  api: vi.fn(async (path: string, { signal }: { signal: AbortSignal }) => {
    const [base, parameters] = path.split("?");
    const query = new URLSearchParams(parameters);
    const read = { sid: base.split("/").at(-2)!, query, signal };
    if (query.has("user_inputs")) {
      const inputs = source.filter((item) => item.role === "user" && item.id.endsWith("#0")).map(({ id, seq }) => ({ id, seq }));
      return { inputs, history, total: inputs.length, logical_segments: 2 };
    }
    reads.push(read);
    const before = Number(query.get("before_seq"));
    const after = Number(query.get("after_seq"));
    let page: ItemsPage;
    if (query.has("after_seq")) {
      const remaining = source.filter((item) => item.seq > after);
      let end = Math.min(500, remaining.length);
      while (end > 0 && remaining[end]?.seq === remaining[end - 1].seq) end++;
      const items = remaining.slice(0, end);
      const more_after = end < remaining.length;
      page = { history, items, from_seq: after, to_seq: more_after ? items.at(-1)!.seq : Math.max(after, source.at(-1)!.seq), more_after };
    } else {
      const eligible = before ? source.filter((item) => item.seq < before) : source;
      const prompts = eligible.filter((item) => item.role === "user" && item.id.endsWith("#0"));
      const first = prompts.at(-Number(query.get("turns")))?.seq ?? 0;
      const items = eligible.filter((item) => item.seq >= first);
      page = { history, items, from_seq: Math.max(0, (items[0]?.seq ?? 1) - 1), to_seq: before ? before - 1 : source.at(-1)!.seq,
        has_more: items.length < eligible.length };
    }
    return intercept?.(read, page) ?? page;
  }),
}));
vi.mock("../../lib/store", async (original) => ({
  ...await original<typeof import("../../lib/store")>(),
  send: vi.fn(),
  listenSession: (_machine: string, _session: string, value: Listener) => { listener = value; return () => {}; },
}));
vi.mock("../../ui/atoms", async (original) => ({ ...await original<typeof import("../../ui/atoms")>(), toast: vi.fn() }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function Probe({ sid, stretch = "current" }: { sid: string; stretch?: string }) {
  transcript = useTranscript("machine", sid);
  const tr = transcript;
  const scroller = useRef<HTMLDivElement>(null);
  const items = tr.items;
  navigation = useChatNavigation({
    mid: "machine", sid, scope: `${sid}/${tr.history}/${tr.replaceEpoch}/${stretch}`, history: tr.history, enabled: true,
    loading: tr.loading, loadingEarlier: tr.loadingEarlier, items, liveItems: items, latestItems: tr.latestItems, hasMore: tr.hasMore,
    hasLater: tr.hasLater, error: tr.error, projectedPage: tr.earlierPage,
    rows: chatLines(items, { role: "assistant" }).map((line) => ({ id: line.id, line })), scroller, load: (waitForRetry) => tr.loadEarlier({ waitForRetry }),
    seekInput: tr.seekInput, reload: tr.reload, begin: () => tr.setFollowing?.(false), land, mount, frame, giveUpMs: 2000,
  });
  return <div ref={scroller}><div data-chat-content><div data-transcript-window="lines" /></div></div>;
}

async function render(sid = "chat", stretch?: string) {
  await act(async () => { root.render(<Probe sid={sid} stretch={stretch} />); });
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

async function select(input: number) {
  let finished!: Promise<void>;
  await act(async () => { finished = Promise.resolve(navigation.source.select(tick(input))); });
  return { finished };
}

function push(event: Omit<ItemsEvent, "machine_id" | "session_id">) {
  act(() => listener.items!({ machine_id: "machine", session_id: "chat", ...event }));
}

beforeEach(async () => {
  vi.clearAllMocks();
  source = fixture;
  history = "original";
  reads = [];
  intercept = undefined;
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  mount.mockImplementation((id) => {
    const window = host.querySelector('[data-transcript-window="lines"]')!;
    const row = document.createElement("div");
    row.dataset.line = id;
    row.appendChild(document.createElement("section"));
    window.replaceChildren(row);
    return true;
  });
  await render();
  expect(reads).toHaveLength(1);
});

afterEach(() => { act(() => root.unmount()); host.remove(); });

it("lands an indexed multi-block input across a segment boundary with two parallel body requests", async () => {
  const pending = deferred<ItemsPage>();
  let after!: ItemsPage;
  intercept = (read, page) => {
    if (!read.query.has("after_seq")) return page;
    after = page;
    return pending.promise;
  };
  const target = 398;
  const initial = transcript.items;
  const { finished } = await select(target);
  expect(reads.slice(1).map(({ query }) => [query.get("before_seq"), query.get("after_seq")])).toEqual([
    [String(seq(target) + 1), null], [null, String(seq(target))],
  ]);
  expect(transcript.items).toBe(initial);
  expect(land).not.toHaveBeenCalled();
  await act(async () => { pending.resolve(after); });
  await finished;

  expect(navigation.source.total).toBe(N);
  expect(transcript.hasLater).toBe(true);
  expect(transcript.latestItems).toBe(initial);
  expect(readIDs(transcript.items)).toEqual(readIDs(source.filter((item) => item.seq >= seq(target - 6) && item.seq <= after.to_seq!)));
  expect(transcript.items).toContainEqual(source.find((item) => item.id === inputID(400)));
  expect(land).toHaveBeenCalledExactlyOnceWith(host.querySelector(`[data-line="seg:${entry(target)}#1"] > section`));
  expect(reads).toHaveLength(3);
});

it("opens around one reply of a long conversation in one step, wherever it is", async () => {
  const reply = messages(398).at(-1)!;
  const open = async (item: Item) => {
    let done!: Promise<boolean>;
    await act(async () => { done = navigation.openMessage(item); });
    return done;
  };
  expect(await open(reply)).toBe(true);
  expect(reads.slice(1).map(({ query }) => [query.get("before_seq"), query.get("after_seq")])).toEqual([[String(reply.seq + 1), null], [null, String(reply.seq)]]);
  expect(navigation.locateItem(transcript.items, reply.id)).toBeDefined();
  // from there it opens another one further down, and says so when it has nothing to open: loaded already, or not found
  expect(await open(messages(1100).at(-1)!)).toBe(true);
  const count = reads.length;
  expect(await open(messages(1100).at(-1)!)).toBe(false);
  expect(reads).toHaveLength(count);
  intercept = (read, page) => read.query.has("after_seq") ? page : { ...page, items: [] };
  expect(await open(messages(12).at(-1)!)).toBe(false);
  expect(toast).not.toHaveBeenCalled();
});

it("extends the target window in both directions while its live watch advances independently", async () => {
  await (await select(398)).finished;
  const window = transcript.items;
  const cursor = listener.watchCursor!();
  source = [...source, ...messages(N)];
  push({ items: messages(N), history, from_seq: cursor, to_seq: source.at(-1)!.seq });
  expect(transcript.items).toBe(window);
  expect(transcript.latestItems?.at(-1)?.id).toBe(source.at(-1)?.id);
  expect(listener.watchCursor!()).toBe(source.at(-1)?.seq);

  await act(async () => { await transcript.loadEarlier(); });
  expect(transcript.items[0].seq).toBeLessThan(window[0].seq);
  const first = transcript.items[0].seq;
  const last = transcript.items.at(-1)!.seq;
  await act(async () => { await transcript.loadLater!(); });
  expect(reads.at(-1)?.query.get("after_seq")).toBe(String(last));
  expect(transcript.items.at(-1)!.seq).toBeGreaterThan(last);
  expect(readIDs(transcript.items)).toEqual(readIDs(source.filter((item) => item.seq >= first && item.seq <= transcript.items.at(-1)!.seq)));

  const latest = transcript.latestItems;
  const count = reads.length;
  act(() => transcript.setFollowing?.(true));
  expect(transcript.items).toBe(latest);
  expect(transcript.hasLater).toBe(false);
  expect(reads).toHaveLength(count);
});

it("joins the live tail when the forward page covers the gap, including a live arrival during that read", async () => {
  await (await select(930)).finished;
  const first = transcript.items[0].seq;
  expect(transcript.hasLater).toBe(true);
  const pending = deferred<ItemsPage>();
  let page!: ItemsPage;
  intercept = (_read, response) => { page = response; return pending.promise; };
  act(() => { void transcript.loadLater!(); });
  const cursor = listener.watchCursor!();
  source = [...source, ...messages(N)];
  push({ items: messages(N), history, from_seq: cursor, to_seq: source.at(-1)!.seq });
  await act(async () => { pending.resolve(page); });
  expect(transcript.hasLater).toBe(false);
  expect(readIDs(transcript.items)).toEqual(readIDs(source.filter((item) => item.seq >= first)));
  expect(listener.watchCursor!()).toBe(source.at(-1)?.seq);
});

it("abandons a forward read when returning to the live tail", async () => {
  await (await select(398)).finished;
  const pending = deferred<ItemsPage>();
  let page!: ItemsPage;
  intercept = (_read, response) => { page = response; return pending.promise; };
  let done!: Promise<symbol | undefined>;
  act(() => { done = transcript.loadLater!(); });
  const { signal } = reads.at(-1)!;
  const latest = transcript.latestItems;
  expect(transcript.loadingLater).toBe(true);

  act(() => transcript.setFollowing?.(true));
  expect(signal.aborted).toBe(true);
  expect(transcript.loadingLater).toBe(false);
  await act(async () => { pending.resolve(page); expect(await done).toBeUndefined(); });
  expect(transcript.items).toBe(latest);
  expect(transcript.hasLater).toBe(false);
});

it("waits for an authoritative newest page when an explicit return would expose a known live gap", async () => {
  await (await select(398)).finished;
  const window = transcript.items;
  const pending = deferred<ItemsPage>();
  let page!: ItemsPage;
  intercept = (_read, response) => { page = response; return pending.promise; };
  source = [...source, ...messages(N), ...messages(N + 1)];
  const missing = messages(N).at(-1)!.seq;
  push({ items: messages(N + 1), history, from_seq: missing, to_seq: source.at(-1)!.seq });
  act(() => transcript.setFollowing?.(true));
  expect(reads.at(-1)?.query.has("after_seq")).toBe(false);
  expect(transcript.items).toBe(window);
  expect(transcript.hasLater).toBe(true);
  await act(async () => { pending.resolve(page); });
  expect(readIDs(transcript.items)).toEqual(readIDs(page.items));
  expect(transcript.hasLater).toBe(false);
});

it("cancels a slow anchor when selecting a newer location in the same conversation", async () => {
  const pending = deferred<ItemsPage>();
  let stale!: ItemsPage;
  intercept = (read, page) => {
    if (read.query.get("after_seq") !== String(seq(398))) return page;
    stale = page;
    return pending.promise;
  };
  const first = await select(398);
  const signal = reads.at(-1)!.signal;
  await (await select(444)).finished;
  expect(signal.aborted).toBe(true);
  await act(async () => { pending.resolve(stale); });
  await first.finished;
  expect(land).toHaveBeenCalledExactlyOnceWith(host.querySelector(`[data-line="seg:${entry(444)}#1"] > section`));
  expect(transcript.items.some((item) => item.id === inputID(398))).toBe(false);
  expect(toast).not.toHaveBeenCalled();
});

it.each([["other-chat", undefined], ["chat", "other stretch"]] as const)("cancels a pending target after the view changes to %s/%s", async (sid, stretch) => {
  const pending = deferred<ItemsPage>();
  let page!: ItemsPage;
  intercept = (read, response) => {
    if (!read.query.has("after_seq")) return response;
    page = response;
    return pending.promise;
  };
  const { finished } = await select(398);
  const signals = reads.slice(1).map((read) => read.signal);
  await render(sid, stretch);
  expect(signals.every((signal) => signal.aborted)).toBe(true);
  await act(async () => { pending.resolve(page); });
  await finished;
  expect(transcript.hasLater).toBeFalsy();
  expect(land).not.toHaveBeenCalled();
  expect(toast).not.toHaveBeenCalled();
});

it("discards a range from a replaced history while the live watch resolves the new generation", async () => {
  const pending = deferred<ItemsPage>();
  let late!: ItemsPage;
  intercept = (read, page) => {
    if (!read.query.has("after_seq")) return page;
    late = page;
    return pending.promise;
  };
  const { finished } = await select(398);
  const signal = reads.at(-1)!.signal;
  history = "replacement";
  source = messages(0);
  push({ items: source, history, has_more: false, from_seq: 0, to_seq: source.at(-1)!.seq });
  await act(async () => { pending.resolve(late); });
  await finished;
  expect(signal.aborted).toBe(true);
  expect(transcript.history).toBe(history);
  expect(readIDs(transcript.items)).toEqual(readIDs(source));
  expect(transcript.hasLater).toBeFalsy();
  expect(land).not.toHaveBeenCalled();
  expect(toast).not.toHaveBeenCalled();
});

it("falls back to committed earlier pages when the old source omits bounded forward metadata", async () => {
  intercept = (read, page) => read.query.has("after_seq") ? { ...page, from_seq: undefined } : page;
  await (await select(N - 8)).finished;
  expect(reads.slice(1).map(({ query }) => [query.get("before_seq"), query.get("after_seq")])).toEqual([
    [String(seq(N - 8) + 1), null], [null, String(seq(N - 8))], [String(seq(N - 6)), null],
  ]);
  expect(transcript.hasLater).toBeFalsy();
  expect(land).toHaveBeenCalledTimes(1);
});

it.each(["partial", "wrong ID", "gap"] as const)("keeps the committed window when an anchor response has %s", async (fault) => {
  intercept = (read, page) => {
    if (fault === "partial") return { ...page, partial: true };
    if (fault === "gap" && read.query.has("after_seq")) return { ...page, from_seq: page.from_seq! + 1 };
    if (fault === "wrong ID") return { ...page, items: page.items.filter((item) => item.id !== position(398).id) };
    return page;
  };
  const initial = transcript.items;
  await (await select(398)).finished;
  expect(transcript.items).toBe(initial);
  expect(mount).not.toHaveBeenCalled();
  expect(land).not.toHaveBeenCalled();
  expect(toast).toHaveBeenCalledTimes(1);
});
