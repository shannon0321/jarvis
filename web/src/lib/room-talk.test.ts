// @vitest-environment jsdom
// What is in a shared chat: its lines a page at a time and again when the room's rev grows, the owner's own lines, which are
// the same line however often they are sent, the invitations, and a task card that changes in place.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import samples from "../../../spec/fixtures/wire/rooms.json";
import type { TalkLine } from "./room-talk";
import type { RoomLine, RoomRow } from "./types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ROOM = samples.find((one) => one.name === "room_row_open")!.input as unknown as RoomRow;
const ME = ROOM.me, BOB = ROOM.people[1].side;

const said = (seq: number | undefined, text: string, side = BOB, more: Partial<RoomLine> = {}): RoomLine =>
  ({ id: `line_${seq ?? text}`, ...(seq !== undefined && { seq }), kind: "said", side, at: "2026-01-02T03:04:05Z", body: { text }, ...more });
const card = (seq: number, state: string, side = ME, id = "card_1", todo?: string): RoomLine =>
  ({ id: `line_${seq}`, seq, kind: "task", side, assistant: true, at: "2026-01-02T03:04:05Z", body: { card: id, title: "Check", state }, ...(todo && { todo_id: todo }) });

type Call = { method: string; url: string; body?: Record<string, unknown> };
let calls: Call[];
let answer: (call: Call) => Response | Promise<Response>;
let talkOf: typeof import("./room-talk");
let store: typeof import("./store-state");
let root: Root | undefined, host: HTMLDivElement, talk: ReturnType<typeof import("./room-talk")["useRoomTalk"]>;

const posted = (path: string) => calls.filter((call) => call.method === "POST" && call.url.endsWith(path));
// a body is read in a few steps of its own: a little more than the time asked
const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms + 50));
const json = (body: unknown, status = 200) => Response.json(body, { status });
const refused = (code: string, status = 409) => json({ error: "no", code }, status);

/** A page loaded anew: the one before is gone, its timers with it. */
async function load() {
  vi.clearAllTimers();
  vi.resetModules();
  talkOf = await import("./room-talk");
  store = await import("./store-state");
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

beforeEach(async () => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T00:00:00Z") });
  localStorage.clear();
  calls = [];
  answer = () => json({});
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const call = { method: init.method ?? "GET", url, ...(typeof init.body === "string" && { body: JSON.parse(init.body) as Record<string, unknown> }) };
    calls.push(call);
    return answer(call);
  }));
  await load();
});
afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  host?.remove();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("a page of lines", () => {
  it("reads the hub's sample, keeping a kind a newer version writes and leaving out what cannot be read", () => {
    const sample = samples.find((one) => one.name === "room_lines_page")!.input as { lines: unknown[]; more: boolean };
    const page = talkOf.decodeRoomLines({ ...sample, lines: [...sample.lines, { id: "x" }] })!;
    expect([page.more, page.lines.length, page.lines[3].kind, page.lines[4].held]).toEqual([true, 5, "poll_v2", "five_seconds"]);
    expect(talkOf.decodeRoomLines({ lines: [] })).toBeUndefined();
  });

  it("shows a task card where it began, as its newest line says, and takes away one that is gone", () => {
    const lines: TalkLine[] = [card(1, "working"), said(2, "hello"), card(3, "waiting"), card(4, "working", BOB), card(5, "done", ME, "card_1", "todo_1"), card(6, "working", ME, "card_2"), card(7, "gone", ME, "card_2")];
    const shown = talkOf.foldCards(lines);
    expect(shown.map((line) => [line.id, talkOf.cardOf(line)?.state ?? talkOf.saidText(line)])).toEqual([["line_1", "done"], ["line_2", "hello"], ["line_4", "working"]]);
    // what did not change is the same object, so that it is drawn once
    expect(shown[1]).toBe(lines[1]);
    expect(talkOf.cardOfTodo(lines, "todo_1")?.state).toBe("done");
  });
});

describe("a group's page", () => {
  const asking = (seq: number, patch: Partial<RoomLine["ask"]> = {}): RoomLine => ({ ...said(seq, ""), kind: "ask", assistant: true,
    body: { question: "At 22:00?", people: [BOB] }, ask: { answers: [], missing: [BOB], over: false, agreed: false, ...patch } });
  const top = { ask: "line_1", text: "Start at 22:00", at: "2026-01-02T03:04:05Z", cards: [], done: 0, all: 0 };

  it("reads the hub's sample: what a question holds and what was agreed", () => {
    const sample = samples.find((one) => one.name === "room_lines_group")!.input as unknown as { lines: object[]; more: boolean; top: object };
    const page = talkOf.decodeRoomLines(sample)!;
    const ask = page.lines.find((line) => line.kind === "ask")!;
    expect(talkOf.questionOf(ask)).toMatchObject({ question: "Can the change start at 22:00?", if_yes: "Start at 22:00" });
    expect([ask.ask?.over, ask.ask?.agreed, ask.ask?.answers.map((one) => one.person), page.top]).toEqual([true, true, [undefined, true], sample.top]);
    // what cannot be read of a question or of what was agreed is left out; the lines stay
    const broken = talkOf.decodeRoomLines({ ...sample, lines: [{ ...sample.lines[1], ask: { answers: "none" } }], top: { ask: 1 } })!;
    expect([broken.lines.length, broken.lines[0].ask, broken.top]).toEqual([1, undefined, undefined]);
  });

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

  it("reads again by itself once the connection is back after a failed read", async () => {
    answer = () => { throw new TypeError("Failed to fetch"); };
    await act(async () => store.set({ conn: "offline" }));
    await show(ROOM);
    expect(talk.error).toBeTruthy();
    answer = () => json({ lines: [said(1, "one")], more: false });
    await act(async () => store.set({ conn: "online" }));
    await settle();
    expect([talk.error, texts()]).toEqual([undefined, ["one"]]);
    // a read that worked is not made again by a reconnect
    calls = [];
    await act(async () => store.set({ conn: "offline" }));
    await act(async () => store.set({ conn: "online" }));
    await settle();
    expect(calls).toEqual([]);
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
