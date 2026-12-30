// @vitest-environment jsdom
// Responsive RoomChat layout invariants: full-width mobile prose/whispers, line breaks, scroll-fade clearance, and whole-pixel faces.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { initI18n } from "../../i18n";
import { EMPTY_MISSION, MissionContext, missionStore } from "../../lib/mission-store";
import { connect, reset } from "../../lib/store";
import type { Item, RoomLine, RoomRow } from "../../lib/types";
import { ChatPeek } from "./ChatPeek";
import { SharedChat } from "./SharedChat";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME = "side_a", BOB = "side_b";
const people = [
  { side: ME, name: "Alice", assistant: "Friday", hue: "orange" },
  { side: BOB, name: "Bob", assistant: "Kira", hue: "teal" },
];
let ID = "room_layout_0", rooms = 0;
const makeRoom = (patch: Partial<RoomRow> = {}): RoomRow => ({
  id: ID, state: "open", calls: true, me: ME, people, rev: 1, at: "2030-01-01T11:00:00Z", unread: 0,
  session: { machine_id: "server", session_id: "s1" }, ...patch,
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

let room: RoomRow, lines: RoomLine[], items: Item[];
let mission: ReturnType<typeof missionStore>;
let root: Root, host: HTMLDivElement;

const settle = (ms = 0) => act(async () => {
  await vi.advanceTimersByTimeAsync(ms + 400);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(50);
});

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T12:00:00Z") });
  localStorage.clear();
  ID = `room_layout_${++rooms}`;
  history.replaceState(null, "", `/chat/${ID}`);
  lines = [];
  items = [];
  room = makeRoom();
  mission = missionStore({ ...EMPTY_MISSION, fresh: [], online: true, known: true, reading: false, hold: () => {} });
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const path = new URL(url, "http://hub").pathname.replace("/api/v1", "");
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: [{ id: ID, row: room }] }] });
    if (path === "/decisions") return Response.json({ decisions: [] });
    if (path === `/rooms/${ID}/lines` && !init.method) return Response.json({ lines, more: false });
    if (path.endsWith("/items")) return Response.json({ items, has_more: false });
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

async function mount(element: React.ReactElement, rows = room) {
  room = rows;
  connect();
  Socket.last.onopen?.();
  Socket.last.push({
    type: "hello", features: ["rows_v1", "room_calls_v1"], event_stream: "s", event_seq: 1, resumed: false,
    rows: { sets: [{ kind: "room", scope: "assistant", digest: "d1" }], legacy: ["session", "todo", "decision", "pairing"] },
  });
  await settle(200);
  await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, element)));
  await settle(200);
}

describe("RoomChat responsive layout and prose contracts", () => {
  it("renders ScrollFade with end clearance, single-DOM PrivateLine grids, line breaks, and no .prose-sm override", async () => {
    const at = (m: number) => `2030-01-01T11:0${m}:00Z`;
    lines = [
      { id: "l1", seq: 1, kind: "said", side: BOB, at: at(1), body: { text: "Line one\nLine two" } },
      { id: "l2", seq: 2, kind: "said", side: BOB, assistant: true, at: at(2), body: { text: "Reply line A\nReply line B" } },
      { id: "l3", seq: 3, kind: "task", side: ME, assistant: true, at: at(3), body: { card: "c1", title: "Verify index build", state: "working" } },
    ];
    items = [
      { id: "p1", seq: 1, role: "user", kind: "text", ts: at(4), text: "First private line\nSecond private line" },
      { id: "p2", seq: 2, role: "assistant", kind: "text", ts: at(5), text: "Noted privately." },
    ];
    await mount(createElement(SharedChat, { id: ID }));

    // Rule 13 parity: ScrollFade + end clearance padding + safe-area dock
    const scroller = host.querySelector<HTMLElement>("[data-room-scroll]")!;
    expect(scroller.className).toContain("scroll-pb-fade-end");
    expect(scroller.querySelector('[role="log"]')?.className).toContain("pb-fade-end");
    const fade = scroller.parentElement?.querySelector(":scope > [data-scroll-fade]");
    expect(fade?.className).toContain("from-page");

    // No .prose-sm override locking messages at 13px; single newlines become <br>
    expect(host.querySelector(".prose-sm")).toBeNull();
    expect(host.querySelector('[data-line="l1"] .room-prose .prose-j br')).not.toBeNull();
    expect(host.querySelector('[data-line="l2"] .room-prose .prose-j br')).not.toBeNull();
    // Short replies are never given a clipping container that could cut focus rings
    expect(host.querySelector('[data-line="l2"] [data-reply]')?.className).toBe("");

    // PrivateBox uses single-DOM CSS grid with speaker names and one <time> per timestamped item
    const priv = host.querySelector<HTMLElement>("[data-private]")!;
    expect(priv.querySelector('[data-private-words="owner"] .room-private-prose .prose-j br')).not.toBeNull();
    expect(priv.querySelector('[data-private-words="owner"]')?.textContent).toContain("Alice");
    expect(priv.querySelector('[data-private-words="assistant"]')?.textContent).toContain("Friday");
    expect(priv.querySelectorAll("time[datetime]")).toHaveLength(2);
  });

  it("shows just the peer message even when the room reports live activity", async () => {
    lines = [{ id: "l1", seq: 1, kind: "said", side: BOB, assistant: true, at: room.at, body: { text: "Public reply" } }];
    await mount(createElement(SharedChat, { id: ID }), makeRoom({ session: undefined, now: [{ side: BOB, doing: "checking" }] }));
    expect(host.querySelector("[data-line]")?.textContent).toContain("Public reply");
    expect(host.querySelector("[data-line]")?.textContent).toContain("Public reply");
    expect(host.querySelector("[data-now], [data-work-group], [data-private]")).toBeNull();
  });

  it("uses canvas ScrollFade and omits desktop side avatar gutter in narrow ChatPeek", async () => {
    lines = [{ id: "l1", seq: 1, kind: "said", side: BOB, at: "2030-01-01T11:01:00Z", body: { text: "Quick peek" } }];
    await mount(createElement(ChatPeek, { room: ID }));

    const scroller = host.querySelector<HTMLElement>("[data-room-scroll]")!;
    const fade = scroller.parentElement?.querySelector(":scope > [data-scroll-fade]");
    expect(fade?.className).toContain("from-canvas");
    expect(host.querySelector('[data-line="l1"] .sm\\:block')).toBeNull();
  });

  it("keeps concise non-truncating English composer placeholder", async () => {
    await initI18n("en");
    try {
      await mount(createElement(SharedChat, { id: ID }));
      const input = host.querySelector<HTMLTextAreaElement>("[data-shared-composer] [data-composer-input]")!;
      expect(input.placeholder).toBe("Write to the room… @ to call");
    } finally {
      await initI18n("zh-Hans");
    }
  });
});
