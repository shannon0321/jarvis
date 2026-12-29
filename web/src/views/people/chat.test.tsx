// @vitest-environment jsdom
// The shared chat on screen, over the rows the hub pushes and the room routes: the box and its two tabs, the lines that can
// still be taken back or were kept, a chat that ended, and what counts as read.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { initI18n, t } from "../../i18n";
import { column } from "../../lib/entry";
import { BYPASS_MODE, modeTitle } from "../../lib/session-actions";
import { connect, reset } from "../../lib/store";
import type { RoomLine, RoomRow } from "../../lib/types";
import { SharedChat } from "./SharedChat";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME = "side_a", BOB = "side_b";
/** Each test a chat of its own: what was read of one stays with the page. */
let ID = "room_0", rooms = 0;
const people = [{ side: ME, name: "Alice", assistant: "Friday", hue: "orange" }, { side: BOB, name: "Bob", assistant: "Kira", hue: "teal" }];
const open = (patch: Partial<RoomRow> = {}): RoomRow => ({ id: ID, state: "open", me: ME, people, rev: 1, at: "2030-01-01T11:00:00Z", unread: 0, session: { machine_id: "server", session_id: "s1" }, ...patch });
const said = (seq: number | undefined, side: string, text: string, patch: Partial<RoomLine> = {}): RoomLine =>
  ({ id: patch.id ?? `line_${seq}`, ...(seq !== undefined && { seq }), kind: "said", side, at: "2030-01-01T11:00:00Z", body: { text }, ...patch });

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

let room: RoomRow, lines: RoomLine[], calls: { method: string; path: string; body?: Record<string, unknown> }[];
/** What the hub does before it answers a leave; it may refuse. */
let leaving: () => Response | undefined;
let root: Root, host: HTMLDivElement;

const settle = (ms = 0) => act(async () => {
  await vi.advanceTimersByTimeAsync(ms + 400);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(50);
});
const sent = (method: string, path: string) => calls.filter((call) => call.method === method && call.path === path);
const box = () => host.querySelector<HTMLTextAreaElement>("[data-shared-composer] [data-composer-input]")!;
const side = () => host.querySelector<HTMLElement>("[data-shared-composer]")?.dataset.side;
const press = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => (element as HTMLElement).click());
  await settle();
};
const button = (label: string, within: ParentNode = host) => [...within.querySelectorAll("button")].find((one) => one.textContent === label);
const type = async (text: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
    box().dispatchEvent(new Event("input", { bubbles: true }));
  });
  await settle();
};
const enter = () => act(async () => { box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })); });
const send = async () => press(host.querySelector('[data-shared-composer] [data-testid="composer-send"]'));

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T12:00:00Z") });
  localStorage.clear();
  ID = `room_${++rooms}`;
  history.replaceState(null, "", `/chat/${ID}`);
  calls = [];
  lines = [];
  leaving = () => undefined;
  room = open();
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const path = new URL(url, "http://hub").pathname.replace("/api/v1", "");
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: [{ id: ID, row: room }] }] });
    if (path === `/rooms/${ID}/lines` && !init.method) return Response.json({ lines, more: false });
    if (path.endsWith("/items")) return Response.json({ items: [], has_more: false });
    const body = typeof init.body === "string" ? JSON.parse(init.body) as Record<string, unknown> : undefined;
    calls.push({ method: init.method ?? "GET", path, body });
    if (path === `/rooms/${ID}/leave`) {
      let refusal: Response | undefined;
      await act(async () => { refusal = leaving(); await Promise.resolve(); });
      if (refusal) return refusal;
    }
    if (path === `/rooms/${ID}/lines`) return Response.json(said(undefined, ME, String(body!.text), { id: String(body!.id), held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" }));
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

async function show(rows = room, features: string[] = []) {
  room = rows;
  connect();
  Socket.last.onopen?.();
  Socket.last.push({ type: "hello", features: ["rows_v1", ...features], event_stream: "s", event_seq: 1, resumed: false,
    rows: { sets: [{ kind: "room", scope: "assistant", digest: "d1" }], legacy: ["session", "todo", "decision", "pairing"] } });
  await settle(200);
  await act(async () => root.render(createElement(SharedChat, { id: ID })));
  await settle(200);
}

describe("room permissions", () => {
  const feature = ["room_permission_mode_v1"];
  const picker = () => host.querySelector("[data-room-permission]");
  const option = (title: string) => [...document.querySelectorAll('[role="menuitemradio"]')].find((item) => item.textContent?.includes(title));

  it("changes only this room and follows the owner row after a push", async () => {
    await show(open({ default_permission_mode: "plan" }), feature);
    expect(picker()?.getAttribute("aria-label")).toContain("Friday");
    expect(picker()?.textContent).toBe("计划模式");
    expect(host.querySelector("[data-shared-composer] [data-room-permission]")).toBeNull();
    await press(picker());
    expect(option("跟随对话设置")?.getAttribute("aria-checked")).toBe("true");
    await press(option("自动审批"));
    expect(sent("PATCH", `/rooms/${ID}`).map((c) => c.body)).toEqual([{ permission_mode: "auto" }]);
    expect(picker()?.textContent).toBe("计划模式");
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: { ...room, permission_mode: "auto" } }] });
    await settle();
    expect(picker()?.textContent).toBe("自动审批");
    await press(picker());
    await press(option("跟随对话设置"));
    expect(sent("PATCH", `/rooms/${ID}`).at(-1)?.body).toEqual({ permission_mode: "" });
    expect(sent("POST", `/rooms/${ID}/lines`)).toHaveLength(0);
  });

  it("confirms full access for this assistant before saving", async () => {
    await initI18n("en");
    try {
      await show(open({ default_permission_mode: "default", session: undefined }), feature);
      await press(picker());
      expect(document.body.textContent).toContain("Friday’s permissions in this chat");
      expect(option("Follow settings")?.getAttribute("aria-checked")).toBe("true");
      await press(option(modeTitle(BYPASS_MODE)));
      expect(document.body.textContent).toContain("even when a colleague");
      expect(sent("PATCH", `/rooms/${ID}`)).toHaveLength(0);
      await press(option("Switch to Full access"));
      expect(sent("PATCH", `/rooms/${ID}`)[0]?.body).toEqual({ permission_mode: "bypassPermissions" });
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("stays hidden when an older hub has no feature", async () => {
    await show(open({ default_permission_mode: "default" }));
    expect(picker()).toBeNull();
  });

  it("stays hidden when an older manager has no room policy", async () => {
    await show(open(), feature);
    expect(picker()).toBeNull();
  });
});

describe("the message box", () => {
  it("writes to everybody under the line's own id, turns to the assistant when called by name, and brings words over only when asked", async () => {
    await show();
    expect([side(), box().placeholder]).toEqual(["all", "发给 Bob 和 Kira…"]);
    await type("See you then");
    await send();
    const [post] = sent("POST", `/rooms/${ID}/lines`);
    expect(post.body).toMatchObject({ text: "See you then", id: expect.stringMatching(/^line_[0-9a-f]{24}$/) });
    await type("Friday, hold the release");
    expect([side(), box().value]).toEqual(["own", "Friday, hold the release"]);
    // the other tab is empty, and says nothing of what was taken from it
    await press(host.querySelector('[data-tab="all"]'));
    expect([side(), box().value]).toEqual(["all", ""]);
    expect(host.querySelector("[data-left]")!.textContent).toContain("Friday, hold the release");
    await press(button(t("rooms.bring")));
    expect(box().value).toBe("Friday, hold the release");
    expect(sent("POST", `/rooms/${ID}/lines`)).toHaveLength(1);
  });

  it("offers the assistant for @, taken with Enter, and nothing but a press turns it back", async () => {
    await show();
    await type("@");
    expect(host.querySelector('[role="listbox"]')!.textContent).toContain("Friday");
    await enter();
    await settle();
    expect([side(), box().value]).toEqual(["own", ""]);
    await type("Bob, are you there?");
    expect(side()).toBe("own");
    await send();
    expect(sent("POST", "/sessions/server/s1/messages")[0].body).toMatchObject({ text: "Bob, are you there?" });
    expect(sent("POST", `/rooms/${ID}/lines`)).toEqual([]);
  });

  it("waits for the assistant's conversation on its tab, and is gone from a chat that ended", async () => {
    await show(open({ session: undefined }));
    await press(host.querySelector('[data-tab="own"]'));
    expect([box().disabled, box().placeholder]).toEqual([true, "Friday 马上就来…"]);
    await act(async () => root.unmount());
    root = createRoot(host);
    reset();
    await show(open({ state: "closed", closed_by: "them" }));
    expect(host.querySelector("[data-shared-composer]")).toBeNull();
  });

  it("is removed from a chat that ended, after asking, and only then left for Main", async () => {
    await show(open({ state: "closed", closed_by: "them" }));
    const confirm = () => document.querySelector<HTMLElement>('[data-testid="chat-leave-confirm"]');
    await press(button(t("rooms.remove_chat")));
    await press(button(t("common.cancel"), document));
    expect([confirm(), sent("POST", `/rooms/${ID}/leave`), location.pathname]).toEqual([null, [], `/chat/${ID}`]);
    await press(button(t("rooms.remove_chat")));
    leaving = () => Response.json({ error: "not now" }, { status: 503 });
    await press(confirm());
    expect([confirm() !== null, location.pathname]).toEqual([true, `/chat/${ID}`]);
    // the hub drops the chat's row before it answers: the page still leaves for Main
    leaving = () => {
      Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [], gone: [ID] });
      return undefined;
    };
    await press(confirm());
    expect(sent("POST", `/rooms/${ID}/leave`)).toHaveLength(2);
    expect([host.querySelector("[data-ended]"), location.pathname]).toEqual([null, "/"]);
  });
});

describe("a line of ours", () => {
  it("can be taken back in its five seconds, its words returning to the box", async () => {
    lines = [said(1, BOB, "Ready?"), said(undefined, ME, "Nearly", { id: "line_mine", held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" })];
    await show();
    await press(host.querySelector('[data-line="line_mine"]')!.querySelector("[data-take-back]") ?? host.querySelector("[data-take-back]"));
    expect(sent("POST", `/rooms/${ID}/lines/line_mine`).map((call) => call.body)).toEqual([{ do: "take_back" }]);
    expect(box().value).toBe("Nearly");
  });

  it("that the assistant kept asks its one question; one with a secret never leaves", async () => {
    lines = [
      said(undefined, ME, "remind me at 22:15", { id: "line_a", held: "for_assistant" }),
      said(undefined, ME, "my salary is low", { id: "line_b", held: "private" }),
      said(undefined, ME, "the password is x", { id: "line_c", held: "secret" }),
    ];
    await show();
    const kept = (id: string) => host.querySelector<HTMLElement>(`[data-line="${id}"][data-kept]`)!;
    expect([...kept("line_c").querySelectorAll("button")].map((one) => one.textContent)).toEqual([t("rooms.take_back_line")]);
    await press(button(t("rooms.send_anyway"), kept("line_b")));
    expect(sent("POST", `/rooms/${ID}/lines/line_b`)[0].body).toEqual({ do: "send" });
    await press(button(t("rooms.yes_for_you"), kept("line_a")));
    expect(sent("POST", `/rooms/${ID}/lines/line_a`)[0].body).toEqual({ do: "take_back" });
    expect(sent("POST", "/sessions/server/s1/messages")[0].body).toMatchObject({ text: "remind me at 22:15" });
  });
});

describe("what stands beside the chat", () => {
  it("opens with the title and with whom it is shared", async () => {
    await show();
    await press(host.querySelector("[data-audience]"));
    expect(column().chat).toEqual({ id: ID, view: "tasks" });
  });
});

describe("what the owner has read", () => {
  it("is told the newest line of the others once it is on screen", async () => {
    lines = [said(3, BOB, "one"), said(4, ME, "mine"), said(5, BOB, "two")];
    await show(open({ unread: 2 }));
    expect(sent("PATCH", `/rooms/${ID}`).map((call) => call.body)).toEqual([{ seen: 5 }]);
  });
});
