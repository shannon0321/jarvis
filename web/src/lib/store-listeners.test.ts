// Per-session listener sets: a chat that goes away leaves no empty set behind, so opening many chats over a page's life
// does not grow the registry the reconnect handler walks.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import itemFrames from "../../../spec/fixtures/wire/item_events.json";
import { connect, getSession, getState, listenSession, onHubEvent, reset, upsertSession, sessionListenerKeysForTests, type ItemsEvent } from "./store";

class FakeSocket {
  static OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() {
    FakeSocket.all.push(this);
  }
  send() {}
  close() {
    this.readyState = 3;
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  push(msg: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
}

/** Connects and says hello; returns the socket. */
function online() {
  connect();
  const s = FakeSocket.all[FakeSocket.all.length - 1];
  s.open();
  s.push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 1 });
  return s;
}

beforeEach(() => {
  vi.useFakeTimers();
  FakeSocket.all = [];
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("location", { protocol: "http:", host: "hub" });
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("window", { setTimeout: (f: () => void, ms: number) => setTimeout(f, ms), clearTimeout: (t: number) => clearTimeout(t) });
  vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(new Response("{}", { status: 200 }))));
});

afterEach(() => {
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("per-session listeners", () => {
  it("publishes only the decoded rows to both observers and retires invalid coverage", () => {
    const s = online();
    const global = vi.fn(), local = vi.fn();
    const off = onHubEvent("items", global);
    const end = listenSession("m", "s", { items: local });
    const row = { id: "item", seq: 2, role: "user", kind: "text", client_msg_id: "echo" };
    try {
      s.push({ type: "items", machine_id: "m", session_id: "s", items: [null, row], from_seq: 0, to_seq: 2, item_cursor: "r2" });
      expect(local).toHaveBeenCalledOnce();
      expect(global).toHaveBeenCalledOnce();
      expect(local.mock.calls[0][0]).toMatchObject({ items: [row], partial: true, invalidRows: true });
      expect(global.mock.calls[0][0].items).toBe(local.mock.calls[0][0].items);
    } finally { end(); off(); }
  });

  it("routes one validated logical rollover to the public conversation", () => {
    const s = online();
    const rollover = vi.fn();
    const off = listenSession("m1", "s1", { rollover });
    const event = itemFrames.find((sample) => sample.name === "session_rollover")!.input;
    s.push({ ...event, handoff: { checkpoint: "different" } });
    s.push({ ...event, machine_id: "other" });
    s.push(event);
    expect(rollover).toHaveBeenCalledExactlyOnceWith(event);
    off();
  });

  it("keeps the key while another listener is left, and that one still hears items, deltas and reconnects", () => {
    const s = online();
    const before = sessionListenerKeysForTests();
    const items: ItemsEvent[] = [], deltas: string[] = [];
    let reconnects = 0, gone = 0;
    const offGone = listenSession("m", "kept", { items: () => gone++, delta: () => gone++, reconnected: () => gone++ });
    const offLive = listenSession("m", "kept", {
      items: (e) => items.push(e),
      delta: (t) => deltas.push(t),
      reconnected: () => reconnects++,
    });
    offGone();
    expect(sessionListenerKeysForTests()).toBe(before + 1);

    s.push({ type: "items", machine_id: "m", session_id: "kept", items: [] });
    s.push({ type: "delta", machine_id: "m", session_id: "kept", text: "hi" });
    s.push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 3 });
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ machine_id: "m", session_id: "kept" });
    expect(deltas).toEqual(["hi"]);
    expect(reconnects).toBe(1);
    expect(gone).toBe(0);

    offLive();
    expect(sessionListenerKeysForTests()).toBe(before);
  });

  it("hands the hub's revs event to each open session's listener, and to no other (#1179)", () => {
    const s = online();
    const got: number[] = [], other: number[] = [];
    const off = listenSession("m", "open", { rev: (r) => got.push(r) });
    const offOther = listenSession("m2", "open", { rev: (r) => other.push(r) });
    s.push({ type: "revs", machine_id: "m", revs: { open: 120, closed: 80 } });
    s.push({ type: "revs", machine_id: "m", revs: { open: "not a rev" } });
    s.push({ type: "revs", machine_id: "m" });
    expect(got).toEqual([120]);
    expect(other).toEqual([]);
    off();
    offOther();
  });

  it("releases unused keys, permits resubscription and handles a second unsubscribe", () => {
    const s = online();
    const before = sessionListenerKeysForTests();
    for (let i = 0; i < 100; i++) listenSession("m", `s${i}`, {})();
    expect(sessionListenerKeysForTests()).toBe(before);
    const got: ItemsEvent[] = [];
    const off = listenSession("m", "s0", { items: (e) => got.push(e) });
    s.push({ type: "items", machine_id: "m", session_id: "s0", items: [] });
    expect(got).toHaveLength(1);
    off();
    off();
    expect(sessionListenerKeysForTests()).toBe(before);
    s.push({ type: "items", machine_id: "m", session_id: "s0", items: [] });
    expect(got).toHaveLength(1);
  });
});

it("a conversation_deleted event drops its subscription and fences later session/item frames", () => {
  const socket = online();
  const row = { machine_id: "m", session_id: "deleted-chat", assistant: true, status: "idle", title: "Private chat", cwd: "" };
  upsertSession(row);
  const receive = vi.fn();
  const off = listenSession("m", "deleted-chat", { items: receive, delta: receive, reconnected: receive });
  const before = sessionListenerKeysForTests();
  socket.push({ type: "conversation_deleted", machine_id: "m", session_id: "deleted-chat" });
  expect(sessionListenerKeysForTests()).toBe(before - 1);
  socket.push({ type: "session", session: row });
  socket.push({ type: "sessions", machine_id: "m", sessions: [row] });
  socket.push({ type: "sessions_delta", machine_id: "m", upsert: [row] });
  socket.push({ type: "items", machine_id: "m", session_id: "deleted-chat", items: [] });
  socket.push({ type: "delta", machine_id: "m", session_id: "deleted-chat", text: "late" });
  expect(receive).not.toHaveBeenCalled();
  expect(getState().sessions.m).toEqual([]);
  expect(getSession("m", "deleted-chat")).toMatchObject({ deleted: true, title: "", capabilities: {} });
  off();
});

it("routes the hub's text patches and native turn positions without mixing their identifiers", () => {
  const socket = online();
  const delta = vi.fn(), turn = vi.fn();
  const release = listenSession("m1", "s1", { delta, turn });
  try {
    for (const name of ["text_patch_snapshot", "text_patch_append", "text_patch_clear", "text_delta_legacy_thinking", "turn_started", "turn_ended"]) {
      socket.push(itemFrames.find((sample) => sample.name === name)!.input);
    }
    expect(delta).toHaveBeenNthCalledWith(2, "hello world", {
      turn: 8, rev: 2, clientMessageID: "fixture-input", nativeInputID: "native-input", inputSeq: 21,
    }, undefined);
    expect(delta).toHaveBeenNthCalledWith(3, "", expect.objectContaining({ inputSeq: 21, rev: 4 }), undefined);
    expect(delta).toHaveBeenNthCalledWith(4, expect.any(String), undefined, "thinking");
    expect(turn.mock.calls).toEqual([
      [true, 9, { clientMessageID: "fixture-input", inputSeq: 21 }],
      [false, 9, { clientMessageID: undefined, inputSeq: undefined }],
    ]);
  } finally {
    release();
  }
});
