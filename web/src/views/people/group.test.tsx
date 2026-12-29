// @vitest-environment jsdom
// A group's chat on screen, over the rows the hub pushes and the room routes: its header and box, the roll call of a
// question, what was agreed with its cards, what happened in it, and how it ends.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { connect, reset } from "../../lib/store";
import type { RoomLine, RoomRow, RoomTop } from "../../lib/types";
import { SharedChat } from "./SharedChat";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME = "side_a", BOB = "side_b", CAROL = "side_c", DAN = "side_d";
const person = (side: string, name: string, assistant: string, more: object = {}) => ({ side, name, assistant, hue: "teal", ...more });
const people = [person(ME, "Alice", "Friday"), person(BOB, "Bob", "Kira"), person(CAROL, "Carol", "Otto"), person(DAN, "Dan", "Echo")];
/** Each test a chat of its own: what was read of one stays with the page. */
let ID = "room_0", rooms = 0;
const group = (patch: Partial<RoomRow> = {}): RoomRow => ({ id: ID, name: "Rollout tonight", state: "open", me: ME, host: ME, people, rev: 1, at: "2030-01-01T11:00:00Z", unread: 0, ...patch });
const at = "2030-01-01T11:00:00Z";
const event = (seq: number, what: string, side = ME, more: object = {}): RoomLine => ({ id: `line_${seq}`, seq, kind: "event", side: ME, at, body: { what, ...(what === "left" && { side }), ...more } });
const answer = (side: string, yes: boolean, note = "", byPerson = false) => ({ side, yes, at, ...(note && { note }), ...(byPerson && { person: true }) });
const asking = (seq: number, state: Partial<NonNullable<RoomLine["ask"]>> = {}): RoomLine => ({
  id: `line_${seq}`, seq, kind: "ask", side: ME, assistant: true, at, body: { question: "Can we start at 22:00?", people: [BOB, CAROL, DAN] },
  ask: { answers: [answer(BOB, true, "Billing follows"), answer(CAROL, true, "", true)], missing: [DAN], over: false, agreed: false, ...state },
});

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}

let room: RoomRow, lines: RoomLine[], top: RoomTop | undefined;
let root: Root, host: HTMLDivElement;

const settle = (ms = 0) => act(async () => {
  await vi.advanceTimersByTimeAsync(ms + 400);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(50);
});
const press = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => (element as HTMLElement).click());
  await settle();
};
const rows = () => [...host.querySelectorAll<HTMLElement>("section[data-ask] li")].map((row) => [row.dataset.answer, row.textContent]);

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T12:00:00Z") });
  localStorage.clear();
  ID = `room_${++rooms}`;
  history.replaceState(null, "", `/chat/${ID}`);
  lines = [event(1, "started")];
  top = undefined;
  room = group();
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const path = new URL(url, "http://hub").pathname.replace("/api/v1", "");
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: [{ id: ID, row: room }] }] });
    if (path === `/rooms/${ID}/lines` && !init.method) return Response.json({ lines, more: false, ...(top && { top }) });
    return Response.json({});
  }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  reset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

async function show(rows = room) {
  room = rows;
  connect();
  Socket.last.onopen?.();
  Socket.last.push({ type: "hello", features: ["rows_v1"], event_stream: "s", event_seq: 1, resumed: false,
    rows: { sets: [{ kind: "room", scope: "assistant", digest: "d1" }], legacy: ["session", "todo", "decision", "pairing"] } });
  await settle(200);
  await act(async () => root.render(createElement(SharedChat, { id: ID })));
  await settle(200);
}

describe("a group's chat", () => {
  it("is called by its name, read by everybody in it, and says who started it and who left", async () => {
    lines = [event(1, "started"), event(2, "left", CAROL)];
    await show(group({ people: [people[0], people[1], { ...people[2], left: true }, people[3]] }));
    expect(host.querySelector("h1")!.textContent).toContain("Rollout tonight");
    expect(host.querySelector("[data-audience]")!.textContent).toContain("共享 · 3 人");
    expect(host.querySelector('[data-tab="all"]')!.textContent).toContain("全部 3 人");
    expect(host.querySelector<HTMLTextAreaElement>("[data-composer-input]")!.placeholder).toBe("发给 Rollout tonight…");
    expect([...host.querySelectorAll("[data-note]")].map((note) => note.textContent)).toEqual([expect.stringContaining("你建了这个群聊，成员有 Bob、Carol和Dan"), "Carol 退出了群聊"]);
  });

  it("says by whom it ended", async () => {
    await show(group({ state: "closed", closed_by: "them", host: BOB }));
    expect(host.querySelector("[data-ended]")!.textContent).toContain("Bob 结束了这个群聊。");
  });
});

describe("a question's roll call", () => {
  it("has a row for each asked: what they said and how, and what their assistant is at", async () => {
    lines = [event(1, "started"), asking(2)];
    await show(group({ now: [{ side: DAN, doing: "asking" }] }));
    // a row ends with "via" the assistant unless the person said it (the picture's letter comes first)
    expect(rows()).toEqual([["yes", expect.stringMatching(/Bob同意，Billing followsKira 代答$/)], ["yes", expect.stringMatching(/Carol同意$/)], ["none", expect.stringMatching(/DanEcho 正在问 Dan$/)]]);
    expect(host.querySelector("section[data-ask]")!.textContent).toContain("2/3 已答复");
    // the card says it already, so it is not said again under the lines
    expect(host.querySelector('[data-now="asking"]')).toBeNull();
  });

  it("says under the lines what a waited-for assistant is at once others have spoken after the question", async () => {
    lines = [event(1, "started"), asking(2)];
    await show(group({ now: [{ side: DAN, doing: "checking" }] }));
    expect([rows().at(-1), host.querySelector('[data-now="checking"]')]).toEqual([["none", expect.stringContaining("Echo 在查")], null]);
    lines = [...lines, { id: "line_3", seq: 3, kind: "said", side: BOB, at, body: { text: "Meanwhile" } }];
    await act(async () => Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [{ id: ID, row: { ...room, rev: 2 } }] }));
    await settle(200);
    expect(host.querySelector('[data-now="checking"]')).not.toBeNull();
  });

  it("folds by itself once over, says by name who said no, and opens on a press", async () => {
    lines = [event(1, "started"), asking(2, { answers: [answer(BOB, true), answer(CAROL, false, "The job still runs")], missing: [DAN], over: true }), event(3, "closed", ME, { ask: "line_2" })];
    await show();
    const folded = host.querySelector<HTMLButtonElement>("button[data-ask]")!;
    expect([folded.getAttribute("aria-expanded"), folded.textContent]).toEqual(["false", expect.stringContaining("Carol 不同意 · Dan 没有答复")]);
    // that it is over is said by the question, not by a line of its own
    expect(host.querySelectorAll("[data-note]")).toHaveLength(1);
    await press(folded);
    expect(rows().map(([how]) => how)).toEqual(["yes", "no", "none"]);
  });

  it("in a chat that ended waits for nobody any more", async () => {
    lines = [asking(1)];
    await show(group({ state: "closed", closed_by: "me", now: [{ side: DAN, doing: "asking" }] }));
    expect(rows().at(-1)).toEqual(["none", expect.stringContaining("没有答复")]);
    expect(host.textContent).not.toContain("正在问");
  });
});

describe("what was agreed", () => {
  it("stands over the chat with what is open, and folds to one line", async () => {
    top = { ask: "line_2", text: "Start at 22:00", at, done: 1, all: 3, cards: [
      { card: "c1", title: "Run the tickets", state: "working", side: ME }, { card: "c2", title: "Ship billing", state: "waiting", side: BOB }] };
    await show();
    const strip = host.querySelector<HTMLElement>("[data-strip]")!, head = strip.querySelector("button")!;
    expect(head.textContent).toContain("已定Start at 22:00完成 1/3");
    expect([head.getAttribute("aria-expanded"), [...strip.querySelectorAll("[data-strip-card]")].map((card) => card.textContent)]).toEqual(["true", [expect.stringContaining("Run the ticketsFriday"), expect.stringContaining("Ship billingKira")]]);
    await press(head);
    expect(head.getAttribute("aria-expanded")).toBe("false");
  });
});
