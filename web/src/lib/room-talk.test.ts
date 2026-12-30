// @vitest-environment jsdom
// What is in a shared chat: its lines a page at a time and again when the room's rev grows, the owner's own lines, which are
// the same line however often they are sent, the invitations, and a task card that changes in place.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import samples from "../../../spec/fixtures/wire/rooms.json";
import * as talkOf from "./room-talk";
import * as store from "./store-state";
import * as socket from "./store-socket";
import { setPairedToken } from "./credentials";
import { keepChoice, storedValue } from "./compatibility";
import { renewCredentialEpoch } from "./credential-epoch";
import type { RoomLine, RoomRow } from "./types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ROOM = samples.find((one) => one.name === "room_row_open")!.input as unknown as RoomRow;
const ME = ROOM.me, BOB = ROOM.people[1].side;

const said = (seq: number | undefined, text: string, side = BOB, more: Partial<RoomLine> = {}): RoomLine =>
  ({ id: `line_${seq ?? text}`, ...(seq !== undefined && { seq }), kind: "said", side, at: "2026-01-02T03:04:05Z", body: { text }, ...more });

type Call = { method: string; url: string; body?: Record<string, unknown> };
let calls: Call[];
let answer: (call: Call) => Response | Promise<Response>;
let root: Root | undefined, host: HTMLDivElement, talk: ReturnType<typeof import("./room-talk")["useRoomTalk"]>;

const posted = (path: string) => calls.filter((call) => call.method === "POST" && call.url.endsWith(path));
// a body is read in a few steps of its own: a little more than the time asked
const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms + 50));
const json = (body: unknown, status = 200) => Response.json(body, { status });
const refused = (code: string, status = 409) => json({ error: "no", code }, status);

function deferred() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((done) => { resolve = done; });
  return { promise, resolve };
}

/** A page loaded anew: the one before is gone, its timers with it. */
async function load() {
  vi.clearAllTimers();
  vi.resetModules();
  await import("./room-talk");
}

async function show(room: RoomRow | undefined) {
  function Probe({ room }: { room: RoomRow | undefined }) {
    talk = talkOf.useRoomTalk(room);
    return null;
  }
  if (!root) {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
  }
  await act(async () => root!.render(createElement(Probe, { room })));
  await settle();
}
const texts = () => talk.lines.map((line) => talkOf.saidText(line));

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T00:00:00Z") });
  localStorage.clear();
  // A new owner resets the room cache and pending sends without reloading the page.
  setPairedToken("owner");
  store.set({ conn: "connecting" });
  calls = [];
  answer = () => json({});
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const call = { method: init.method ?? "GET", url, ...(typeof init.body === "string" && { body: JSON.parse(init.body) as Record<string, unknown> }) };
    calls.push(call);
    return answer(call);
  }));
});
afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  host?.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("refreshes an older shared goal at its original position when progress never reaches the newest page", async () => {
  const anchor = { ...said(1, ""), kind: "room_task", assistant: true, body: { op: "create" }, room_task: {
    room_task_id: "line_1", creator_side: BOB, title: "Check", goal: "Run checks", acceptance: "Green",
    state: "open", rev: 1, updated_seq: 1, steps: [],
  } };
  const page = { lines: [said(51, "after")], more: true };
  answer = (call) => json(call.url.includes("before=51") ? { lines: [anchor, said(2, "before", BOB, { exchange_repeated: true })], more: false } : page);
  await show(ROOM);
  await act(async () => { await talkOf.readOlder(ROOM.id); });
  const done = { ...anchor, room_task: { ...anchor.room_task, state: "done", result: "Passed", rev: 52, updated_seq: 52 } };
  answer = (call) => json(call.url.includes("before=2&limit=1") ? { lines: [done], more: false } : page);
  await show({ ...ROOM, rev: ROOM.rev + 1 });
  expect(talk.lines.map((line) => line.id)).toEqual(["line_1", "line_2", "line_51"]);
  expect(talk.lines[0].room_task?.result).toBe("Passed");
  const synced = { ...done, room_task: { ...done.room_task, sync_status: "synced" } };
  const stopped = said(2, "before", BOB, { exchange_stopped: true });
  answer = ({ url }) => json(url.includes("before=2") ? { lines: [synced], more: false }
    : url.includes("before=3") ? { lines: [stopped], more: true } : page);
  await show({ ...ROOM, rev: ROOM.rev + 2 });
  expect([talk.lines[0].room_task?.sync_status, talk.lines[1].exchange_stopped]).toEqual(["synced", true]);
});

describe("a group's page", () => {
  const asking = (seq: number, patch: Partial<RoomLine["ask"]> = {}): RoomLine => ({ ...said(seq, ""), kind: "ask", assistant: true,
    body: { question: "At 22:00?", people: [BOB] }, ask: { answers: [], missing: [BOB], over: false, agreed: false, ...patch } });
  const top = { ask: "line_1", text: "Start at 22:00", at: "2026-01-02T03:04:05Z", cards: [], done: 0, all: 0 };

  it("keeps what was agreed with the newest page, and reads an open question further back with its own line", async () => {
    const answered = { answers: [{ side: BOB, yes: true, at: "2026-01-02T03:05:00Z" }], missing: [], over: true, agreed: true };
    let newest: unknown = { lines: [asking(1), said(2, "two")], more: false, top };
    answer = (call) => json(call.url.includes("before=2") ? { lines: [asking(1, answered)], more: false } : newest);
    await show(ROOM);
    expect([talk.top, calls.length]).toEqual([top, 1]);
    const first = talk.top;
    newest = { lines: [said(2, "two"), said(3, "three")], more: true, top };
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    expect(calls.at(-1)!.url).toBe(`/api/v1/rooms/${ROOM.id}/lines?before=2&limit=1`);
    expect([talk.lines[0].ask?.over, talk.lines.length, talk.top === first]).toEqual([true, 3, true]);
    // once over it is not asked for again; what was agreed goes when the newest page no longer says it
    calls = [];
    newest = { lines: [said(3, "three"), said(4, "four")], more: true };
    await show({ ...ROOM, rev: ROOM.rev + 2 });
    expect([calls.length, talk.top]).toEqual([1, undefined]);
  });

  it("is started under one id until the server answers, and under another after it refused", async () => {
    let fails = true;
    answer = (call) => { if (fails) throw new TypeError("Failed to fetch"); return json({ id: call.body!.id }); };
    await expect(talkOf.startGroup({ name: "Rollout", people: [BOB, "side_c"] })).rejects.toThrow();
    fails = false;
    const first = await talkOf.startGroup({ name: "Rollout", people: ["side_c", BOB] });
    expect(posted("/rooms/groups").map((call) => call.body)).toEqual([{ id: first, name: "Rollout", people: [BOB, "side_c"] }, { id: first, name: "Rollout", people: ["side_c", BOB] }]);
    expect(first).toMatch(/^room_[0-9a-f]{24}$/);
    answer = () => refused("room_people");
    await expect(talkOf.startGroup({ name: "Rollout", people: [BOB, "side_c"] })).rejects.toThrow();
    answer = (call) => json({ id: call.body!.id });
    const again = await talkOf.startGroup({ name: "Rollout", people: [BOB, "side_c"] });
    expect(new Set([first, posted("/rooms/groups").at(-2)!.body!.id, again]).size).toBe(3);
  });
});

describe("a chat's lines", () => {
  it("are read when it is shown and again when its rev grows, older ones staying and unchanged ones the same", async () => {
    let page: { lines: RoomLine[]; more: boolean } = { lines: [said(3, "three"), said(4, "four")], more: true };
    answer = (call) => json(call.url.includes("before=3") ? { lines: [said(1, "one"), said(2, "two")], more: false } : page);
    await show(ROOM);
    expect(calls.map((call) => call.url)).toEqual([`/api/v1/rooms/${ROOM.id}/lines?limit=50`]);
    expect([texts(), talk.more]).toEqual([["three", "four"], true]);
    await act(async () => talk.older());
    await settle();
    expect([texts(), talk.more]).toEqual([["one", "two", "three", "four"], false]);
    const kept = talk.lines;
    // the same rev: nothing is read; unread and who is at work change without one
    await show({ ...ROOM, unread: 3, now: [] });
    expect(calls).toHaveLength(2);
    page = { lines: [said(4, "four"), said(5, "five")], more: true };
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    expect([texts(), talk.more]).toEqual([["one", "two", "three", "four", "five"], false]);
    expect(talk.lines[3]).toBe(kept[3]);
    // more came than a page holds: the page stands alone, and older ones are read again on the way up
    page = { lines: [said(60, "sixty")], more: true };
    await show({ ...ROOM, rev: ROOM.rev + 2 });
    expect([texts(), talk.more]).toEqual([["sixty"], true]);
  });

  const page = (start: number, end: number) => json({
    lines: Array.from({ length: end - start + 1 }, (_, i) => said(start + i, String(start + i))), more: start > 1,
  });

  it.each([61, 29])("keeps a pending prepend across a tail starting at %i", async (start) => {
    const older = deferred();
    answer = (call) => call.url.includes("before=11") ? older.promise : page(11, 60);
    await show(ROOM);
    await act(async () => talk.older());
    answer = () => page(start, start + 49);
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    older.resolve(page(1, 10));
    await settle();
    expect(texts()).toEqual(Array.from({ length: start + 49 }, (_, i) => String(i + 1)));
    expect([talk.more, talk.loadingOlder, calls.length]).toEqual([false, false, 3]);
  });

  it("uses a queued revision's predecessor to connect the history", async () => {
    const bridge = deferred(), prepend = deferred();
    answer = (call) => call.url.includes("before=11") ? prepend.promise : page(11, 60);
    await show(ROOM);
    await act(async () => talk.older());
    answer = () => bridge.promise;
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    answer = () => page(62, 111);
    await show({ ...ROOM, rev: ROOM.rev + 2 });
    bridge.resolve(page(60, 109));
    await settle();
    prepend.resolve(page(1, 10));
    await settle();
    expect(texts()).toEqual(Array.from({ length: 111 }, (_, i) => String(i + 1)));
  });

  it("does not extend coverage with an isolated numbered receipt", async () => {
    const prepend = deferred();
    answer = (call) => call.url.includes("before=11") ? prepend.promise : page(11, 60);
    await show(ROOM);
    await act(async () => talk.older());
    answer = (call) => call.method === "GET" ? page(66, 115) : json(said(65, "Mine", ME, { id: String(call.body!.id) }));
    await act(async () => talkOf.say(ROOM.id, "Mine"));
    await settle();
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    prepend.resolve(page(1, 10));
    await settle();
    expect([texts()[0], texts().length, talk.more]).toEqual(["66", 50, true]);
  });

  it("cannot finish a replacement window with the previous prepend", async () => {
    const late = deferred(), bridge = deferred();
    answer = (call) => call.url.includes("before=51") ? late.promise : page(51, 100);
    await show(ROOM);
    await act(async () => talk.older());
    answer = (call) => call.url.includes("before=151") ? bridge.promise : page(151, 200);
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    await act(async () => talk.older());
    late.resolve(page(1, 50));
    await settle();
    expect([texts()[0], talk.more, talk.loadingOlder]).toEqual(["151", true, true]);
    bridge.resolve(page(101, 150));
    await settle();
    expect([texts()[0], texts().length, talk.more, talk.loadingOlder]).toEqual(["101", 100, true, false]);
  });

  it("retries a failed prepend at its own boundary after a successful refresh", async () => {
    answer = (call) => call.url.includes("before=") ? refused("offline", 503) : page(11, 60);
    await show(ROOM);
    await act(async () => talk.older());
    await settle();
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    expect(talk.error).toBeTruthy();
    answer = () => page(1, 10);
    await act(async () => talk.retry());
    await settle();
    expect(calls.at(-1)?.url).toContain("before=11");
    expect([talk.error, texts().length]).toEqual([undefined, 60]);
  });

  it("readOlder awaits an in-flight older fetch and reports false on failure", async () => {
    const older = deferred();
    answer = (call) => call.url.includes("before=11") ? older.promise : page(11, 60);
    await show(ROOM);
    let first!: Promise<boolean>, second!: Promise<boolean>;
    await act(async () => {
      first = talkOf.readOlder(ROOM.id);
      second = talkOf.readOlder(ROOM.id);
    });
    expect(calls.filter((c) => c.url.includes("before=11"))).toHaveLength(1);
    older.resolve(page(1, 10));
    await settle();
    expect(await Promise.all([first, second])).toEqual([true, true]);
    // Exhausted (more === false) resolves false without issuing another request.
    expect(await talkOf.readOlder(ROOM.id)).toBe(false);
    // Transient failure resolves false cleanly.
    answer = (call) => call.url.includes("before=51") ? refused("offline", 503) : page(51, 100);
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    let failed!: boolean;
    await act(async () => { failed = await talkOf.readOlder(ROOM.id); });
    expect(failed).toBe(false);
  });

  it("retries just the failed revision on authenticated hello, even inside the online grace period", async () => {
    let notify: (connected: boolean) => void;
    vi.spyOn(socket, "onAppSocket").mockImplementation((listener) => { notify = listener; return () => {}; });
    store.set({ conn: "online" });
    answer = () => refused("offline", 503);
    await show(ROOM);
    expect(talk.error).toBeTruthy();
    answer = () => page(1, 1);
    await act(async () => notify(false));
    expect(calls).toHaveLength(1);
    await act(async () => notify(true));
    await settle();
    expect([talk.error, texts()]).toEqual([undefined, ["1"]]);
    await act(async () => notify(true));
    expect(calls).toHaveLength(2);
  });

  it("says what went wrong and reads again when asked", async () => {
    answer = () => refused("room_unknown", 404);
    await show(ROOM);
    expect([talk.error !== undefined, talk.loading]).toEqual([true, false]);
    answer = () => json({ lines: [said(1, "one")], more: false });
    await act(async () => talk.retry());
    await settle();
    expect([talk.error, texts()]).toEqual([undefined, ["one"]]);
  });
});

describe("the owner's own line", () => {
  const offline = () => { throw new TypeError("Failed to fetch"); };

  it("is on screen at once, sent again under the same id while the server cannot be reached, and then says why", async () => {
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : offline();
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "See you then."));
    expect([texts(), talk.lines[0].side, talk.lines[0].sending?.busy]).toEqual([["See you then."], ME, false]);
    await settle(1_000);
    await settle(3_000);
    await settle(9_000);
    await settle(60_000);
    const tries = posted("/lines");
    expect(tries).toHaveLength(4);
    expect(new Set(tries.map((call) => call.body!.id)).size).toBe(1);
    expect(tries[0].body!.id).toMatch(/^line_[0-9a-f]{24}$/);
    expect(talk.lines[0].sending?.failed).toBeTruthy();
    // asked for again: the same line, and on screen as the server's once it has it
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : json({ ...said(undefined, "See you then.", ME, { held: "five_seconds" }), id: call.body!.id });
    await act(async () => talkOf.sayAgain(talk.lines[0].id));
    await settle();
    expect(posted("/lines").at(-1)!.body!.id).toBe(tries[0].body!.id);
    expect([talk.lines.length, talk.lines[0].held, talk.lines[0].sending]).toEqual([1, "five_seconds", undefined]);
  });

  it("retires a scheduled retry while take-back waits, including across reload", async () => {
    const taking = deferred();
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : call.body?.do ? taking.promise : offline();
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "Wait"));
    const id = talk.lines[0].id;
    let result: Promise<boolean>;
    await act(async () => { result = talkOf.takeBack(ROOM.id, id); });
    await settle(15_000);
    await load();
    await settle();
    expect(posted("/lines")).toHaveLength(1);
    taking.resolve(refused("room_unknown", 404));
    await act(async () => { expect(await result).toBe(true); });
    expect(texts()).toEqual([]);
  });

  it.each(["before", "after"])("keeps the words when a held echo arrives %s the withdrawal response is lost", async (order) => {
    const taking = deferred(), reading = deferred();
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : offline();
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "Wait"));
    const id = talk.lines[0].id;
    const echo = said(undefined, "Wait", ME, { id, held: "five_seconds" });
    answer = (call) => call.method === "GET" ? reading.promise : taking.promise;
    let result: Promise<boolean>;
    await act(async () => { result = talkOf.takeBack(ROOM.id, id); });
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    const deliver = async () => {
      reading.resolve(json({ lines: [echo], more: false }));
      await settle();
    };
    if (order === "before") await deliver();
    const saved = () => JSON.parse(storedValue("persona.roomSending") ?? "[]");
    expect(saved()).toMatchObject([{ text: "Wait", failed: expect.stringMatching(/./) }]);
    taking.resolve(refused("offline", 503));
    await act(async () => { await expect(result).rejects.toMatchObject({ status: 503 }); });
    if (order === "after") await deliver();
    expect(saved()).toMatchObject([{ text: "Wait", failed: expect.stringMatching(/./) }]);
    answer = () => json({ lines: [], more: false });
    await show({ ...ROOM, rev: ROOM.rev + 2 });
    expect([texts(), talk.lines[0].sending?.uncertain]).toEqual([["Wait"], true]);
    await load();
    await settle(15_000);
    expect(posted("/lines")).toHaveLength(1);
  });

  it("reports a sent refusal separately and reconciles the delivered line without a retry", async () => {
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : offline();
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "Wait"));
    const id = talk.lines[0].id;
    answer = (call) => call.method === "GET" ? json({ lines: [said(1, "Wait", ME, { id })], more: false }) : refused("room_line_sent");
    await act(async () => { await expect(talkOf.takeBack(ROOM.id, id)).rejects.toMatchObject({ code: "room_line_sent" }); });
    await settle(15_000);
    expect([texts(), posted("/lines").length]).toEqual([["Wait"], 1]);
    expect([talk.lines[0].seq, talk.lines[0].sending]).toEqual([1, undefined]);
  });

  it("keeps a withdrawn line out of a page requested before the withdrawal", async () => {
    const held = said(undefined, "Wait", ME, { held: "five_seconds" }), delayed = deferred();
    answer = () => json({ lines: [held], more: false });
    await show(ROOM);
    answer = (call) => call.method === "GET" ? delayed.promise : json({});
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    await act(async () => { await talkOf.takeBack(ROOM.id, held.id); });
    delayed.resolve(json({ lines: [said(1, "New"), held], more: false }));
    await settle();
    expect(texts()).toEqual(["New"]);
  });

  it("does not place a late send after the page confirmed it and the owner took it back", async () => {
    const ack = deferred();
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : ack.promise;
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "Wait"));
    const line = said(undefined, "Wait", ME, { id: talk.lines[0].id, held: "five_seconds" });
    answer = () => json({ lines: [line], more: false });
    await show({ ...ROOM, rev: ROOM.rev + 1 });
    expect(talk.lines[0].sending).toBeUndefined();
    await act(async () => { await talkOf.takeBack(ROOM.id, line.id); });
    ack.resolve(json(line));
    await settle(6_000);
    expect(texts()).toEqual([]);
  });

  it("keeps sends, older reads and withdrawal effects out of the next login", async () => {
    const ack = deferred(), taking = deferred(), older = deferred();
    const current = said(3, "Current");
    answer = (call) => call.method === "POST" ? call.body?.do ? taking.promise : ack.promise
      : call.url.includes("before=") ? older.promise : json({ lines: [current], more: true });
    await show(ROOM);
    await act(async () => { talk.older(); talkOf.say(ROOM.id, "Previous"); });
    const pending = talk.lines.at(-1)!;
    let taken!: Promise<boolean>;
    await act(async () => { taken = talkOf.takeBack(ROOM.id, current.id); });
    await act(async () => setPairedToken("owner"));
    const next = deferred();
    answer = (call) => call.url.includes("before=") ? next.promise : json({ lines: [current], more: true });
    await show(ROOM);
    await act(async () => talk.older());
    ack.resolve(json(pending));
    taking.resolve(json({}));
    older.resolve(json({ lines: [said(1, "Previous")], more: false }));
    await settle();
    expect([await taken, texts(), talk.loadingOlder]).toEqual([false, ["Current"], true]);
    next.resolve(json({ lines: [said(2, "Older")], more: false }));
    await settle();
    expect(texts()).toEqual(["Older", "Current"]);
  });

  it("keeps unscoped legacy words for recovery without posting them under a new login", async () => {
    keepChoice("persona.roomSending", JSON.stringify([{ id: "legacy", room: ROOM.id, text: "Keep", at: ROOM.at }]));
    renewCredentialEpoch();
    await load();
    await settle(15_000);
    expect(posted("/lines")).toEqual([]);
    expect(storedValue("persona.roomSending")).toContain("Keep");
  });

  it("does not restore a previous login's send on a fresh page", async () => {
    answer = offline;
    talkOf.say(ROOM.id, "Previous");
    await settle();
    renewCredentialEpoch();
    await load();
    await settle(15_000);
    expect(posted("/lines")).toHaveLength(1);
  });

  it("is kept across a reload until the server has it", async () => {
    answer = offline;
    talkOf.say(ROOM.id, "Later.");
    await settle();
    const id = posted("/lines")[0].body!.id;
    answer = (call) => json({ ...said(undefined, "Later.", ME), id: call.body!.id });
    calls = [];
    await load();
    await settle();
    expect(posted("/lines").map((call) => call.body!.id)).toEqual([id]);
    calls = [];
    await load();
    await settle(60_000);
    expect(calls).toEqual([]);
  });

  it("is not sent again once the server refused it", async () => {
    answer = (call) => call.method === "GET" ? json({ lines: [], more: false }) : refused("room_closed");
    await show(ROOM);
    await act(async () => talkOf.say(ROOM.id, "Hi"));
    await settle(60_000);
    expect(posted("/lines")).toHaveLength(1);
    expect(talk.lines[0].sending?.failed).toBeTruthy();
  });

  it("is taken back: from the server, or from here when the server never got it", async () => {
    answer = (call) => call.method === "GET" ? json({ lines: [said(1, "one"), said(undefined, "mine", ME, { held: "five_seconds" })], more: false }) : json({});
    await show(ROOM);
    await act(async () => talkOf.takeBack(ROOM.id, "line_mine"));
    expect(posted("/lines/line_mine")[0].body).toEqual({ do: "take_back" });
    expect(texts()).toEqual(["one"]);
    answer = (call) => call.url.includes("/lines/") ? refused("room_unknown", 404) : offline();
    await act(async () => talkOf.say(ROOM.id, "never arrived"));
    await act(async () => talkOf.takeBack(ROOM.id, talk.lines.at(-1)!.id));
    expect(texts()).toEqual(["one"]);
    await settle(60_000);
    expect(posted("/lines")).toHaveLength(1);
  });
});

describe("an invitation", () => {
  const issued = (call: Call) => json({ id: "dev_1", token: "secret", role: "scoped", scopes: call.body!.scopes });

  it("is a chat's id, a credential for that chat alone and the hub's addresses and pin; a second try is the same one", async () => {
    let fails = true;
    answer = (call) => {
      if (call.url.endsWith("/auth/tokens")) return issued(call);
      if (call.url.endsWith("/endpoints")) return json({ fp: "pin", endpoints: [{ url: "https://hub.example.net:8443" }, { url: location.origin }, {}] });
      if (fails) return offline();
      return json({ invitation: "persona-connect:x" });
    };
    const offline = () => { throw new TypeError("Failed to fetch"); };
    await expect(talkOf.invite()).rejects.toThrow();
    fails = false;
    const done = await talkOf.invite();
    const made = posted("/api/v1/rooms");
    expect(posted("/auth/tokens")).toHaveLength(1);
    expect(made.map((call) => call.body!.id)).toEqual([done.id, done.id]);
    expect(done.id).toMatch(/^room_[0-9a-f]{24}$/);
    expect(posted("/auth/tokens")[0].body!.scopes).toEqual([`a2a.room:${done.id}`]);
    expect(made[0].body).toEqual({ id: done.id, credential: "secret", addresses: [location.origin, "https://hub.example.net:8443"], pin: "pin" });
    expect(done.invitation).toBe("persona-connect:x");
  });

  it("revokes the credential of an invitation the server refused", async () => {
    answer = (call) => call.url.endsWith("/auth/tokens") ? issued(call) : call.url.endsWith("/endpoints") ? json({ endpoints: [] }) : call.method === "DELETE" ? json({}) : refused("room_names");
    await expect(talkOf.invite()).rejects.toThrow();
    expect(calls.at(-1)).toMatchObject({ method: "DELETE", url: "/api/v1/auth/tokens/dev_1" });
  });
});

describe("what the owner has read", () => {
  it("is told once for each newer line", async () => {
    talkOf.markSeen(ROOM.id, 4);
    talkOf.markSeen(ROOM.id, 4);
    talkOf.markSeen(ROOM.id, 3);
    talkOf.markSeen(ROOM.id, 9);
    expect(calls.map((call) => [call.method, call.body])).toEqual([["PATCH", { seen: 4 }], ["PATCH", { seen: 9 }]]);
  });
});
