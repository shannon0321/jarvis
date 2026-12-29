// The socket's side of #1574: a drop is invisible inside the grace, a restart retries at once, and a resumed hello
// refetches nothing while an ordinary one refreshes everything as before.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import compatibilitySamples from "../../../spec/fixtures/wire/compatibility.json";
import itemEventSamples from "../../../spec/fixtures/wire/item_events.json";
import { appSocketReady, applyMachine, checkSocket, connect, disconnect, getState, HANDSHAKE_MS, listenSession, onAppSocket, onHello, onPrivateUIStream, onHubEvent, reconnectNow, refresh, reset, resumeSocket, send } from "./store";
import { MAX_ATTEMPTS } from "./reconnect";
import { offlineNow } from "./feedback";
import { DECISIONS_CHANGED } from "./decisions";
import { liveEntry, resetLive } from "./live";
import { messageFeedback } from "./message-send";

class FakeSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  url: string;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  sent: string[] = [];
  constructor(url: string) {
    this.url = url;
    FakeSocket.all.push(this);
  }
  send(s: string) {
    this.sent.push(s);
  }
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
  drop(code = 1006) {
    this.readyState = 3;
    this.onclose?.({ code });
  }
}

const last = () => FakeSocket.all[FakeSocket.all.length - 1];
const fetched = (fetcher: ReturnType<typeof vi.fn>) => fetcher.mock.calls.map((c) => String(c[0]));

let fetcher: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.useFakeTimers();
  FakeSocket.all = [];
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("location", { protocol: "http:", host: "hub" });
  vi.stubGlobal("localStorage", { getItem: () => "tok", setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("window", { setTimeout: (f: () => void, ms: number) => setTimeout(f, ms), clearTimeout: (t: number) => clearTimeout(t) });
  fetcher = vi.fn().mockImplementation(() => Promise.resolve(new Response("{}", { status: 200 })));
  vi.stubGlobal("fetch", fetcher);
});

afterEach(() => {
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

/** Connects and says hello on stream s1 at event 5 (with the hub's features, if given); returns the socket. */
function online(features?: string[], receiptVersion?: number) {
  connect();
  const s = last();
  s.open();
  s.push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 5, ...(features ? { features } : {}), ...(receiptVersion === undefined ? {} : { message_send_state: receiptVersion }) });
  expect(getState().conn).toBe("online");
  return s;
}

it("ignores invalid envelopes while forwarding unknown event types and resuming from their valid cursor", () => {
  const socket = online();
  const receive = vi.fn();
  const off = onHubEvent("future_event", receive);
  try {
    for (const data of ["{", "null", "[]", "42", '{"event_seq":90}', '{"type":0,"event_seq":90}']) {
      socket.onmessage?.({ data });
    }
    socket.push({ type: "future_event", event_seq: 9.5 });
    socket.onmessage?.({ data: '{"type":"future_event","event_seq":1e400}' });
    const next = { type: "future_event", event_seq: 6, payload: { looks: [null] } };
    socket.push(next);
    expect(receive).toHaveBeenCalledExactlyOnceWith(next);
    reconnectNow();
    expect(new URL(last().url).searchParams.get("event_seq")).toBe("6");
  } finally {
    off();
  }
});

it("ignores malformed collections and applies legacy empty snapshots and session rows", () => {
  const socket = online();
  const machine = { id: "mac", name: "Mac", online: true };
  socket.push({ type: "machines", machines: [machine] });
  socket.push({ type: "machines", machines: [machine, { id: 1 }] });
  expect(getState().machines).toEqual([machine]);
  socket.push({ type: "machines", machines: null });
  expect(getState().machines).toEqual([]);

  const row = { session_id: "session", started_by_jarvis: true, status: "working", state: "future-state" };
  socket.push({ type: "sessions", machine_id: "mac", sessions: [row] });
  expect(getState().sessions.mac).toMatchObject([{
    session_id: "session", machine_id: "mac", started_by_persona: true, status: "working",
  }]);
  expect(getState().sessions.mac[0].state).toBeUndefined();
  socket.push({ type: "sessions_delta", machine_id: "mac", upsert: [{ ...row, rev: "bad" }], remove: ["session"] });
  socket.push({ type: "sessions", machine_id: "mac", sessions: false });
  expect(getState().sessions.mac).toHaveLength(1);
  socket.push({ type: "sessions", machine_id: "mac", sessions: null });
  expect(getState().sessions.mac).toEqual([]);
});

it("ignores malformed interaction payloads and resolves a valid card by id", () => {
  const socket = online();
  const interaction = {
    id: "request", machine_id: "mac", session_id: "chat", kind: "question",
    questions: [{ question: "Which option?", options: null }],
  };
  socket.push({ type: "interaction", interaction });
  socket.push({ type: "interaction", interaction: { ...interaction, questions: [{ question: 1 }] } });
  socket.push({ type: "interaction_resolved", id: ["request"] });
  expect(getState().interactions).toEqual([interaction]);
  socket.push({ type: "interaction_resolved", id: "request" });
  expect(getState().interactions).toEqual([]);
});

it("retains usable hello features and hubs when entries have wrong field types", () => {
  const socket = online();
  const hub = { hub_id: "peer", name: "Peer", endpoints: ["https://example.com"] };
  socket.push({
    type: "hello", resumed: true, features: ["app_ping", 1, "future_feature", null], server_version: {},
    mesh: { hubs: [hub, { ...hub, endpoints: [1] }, null] },
  });
  expect(getState().features).toEqual(["app_ping", "future_feature"]);
  expect(getState().mesh).toEqual([hub]);
  expect(getState().version).toBe("");
});

it("closes on a malformed or mismatched item fragment without delivering an event or consuming its cursor", () => {
  const receive = vi.fn();
  const off = listenSession("mac", "chat", { items: receive });
  try {
    const part = { index: 0, total: 1, digest: "fixture", data: btoa(JSON.stringify({
      type: "items", machine_id: "mac", session_id: "other", event_seq: 90, items: [],
    })) };
    for (const item_fragment of [{ ...part, digest: 1 }, { ...part, total: 0 }, part]) {
      const socket = online();
      const close = vi.spyOn(socket, "close");
      socket.push({ type: "item_fragment", machine_id: "mac", session_id: "chat", event_seq: 99, item_fragment });
      expect(close).toHaveBeenCalledWith(4000, "invalid item fragment");
      expect(receive).not.toHaveBeenCalled();
      reconnectNow();
      expect(new URL(last().url).searchParams.get("event_seq")).toBe("5");
    }
  } finally {
    off();
  }
});

it("updates and clears live observations only from valid addressed readings", () => {
  const socket = online();
  const frame = { type: "live", machine_id: "mac", session_id: "chat" };
  const live = { verb: "Working", thinking: false, tokens_down: 0 };
  socket.push({ ...frame, live });
  socket.push({ ...frame, live: { tokens_down: "2" } });
  socket.push({ ...frame, live: [] });
  socket.push({ ...frame, session_id: ["chat"], live: null });
  expect(liveEntry("mac", "chat")?.live).toEqual(live);
  socket.push({ ...frame, live: null });
  expect(liveEntry("mac", "chat")).toBeUndefined();
  socket.push({ ...frame, live: { verb: "Frosting", tokens_down: 1200 } });
  expect(liveEntry("mac", "chat")?.live).toEqual({ verb: "Frosting", tokens_down: 1200 });
  socket.push(frame);
  expect(liveEntry("mac", "chat")).toBeUndefined();
});

it.each(["items_live_lazy", "items_backlog_capped", "items_backlog_partial", "item_upsert_cursor",
  "item_upsert_reset", "items_legacy_null", "item_unknown_kind", "item_future_facets"])(
  "delivers the hub's item frame %s with its wire fields intact", (name) => {
    const { input } = [...itemEventSamples, ...compatibilitySamples].find((sample) => sample.name === name)!;
    const socket = online(["session_item_upserts_v1"]);
    const received = vi.fn();
    const off = listenSession("m1", "s1", { items: received });
    try {
      socket.push(input);
      const expected = name === "items_legacy_null" ? { ...input, items: [] } : input;
      expect(received).toHaveBeenCalledExactlyOnceWith(expected);
    } finally {
      off();
    }
  },
);

describe("reconnecting", () => {
  it("applies neither a partial item frame nor its cursor, then reassembles the replay after reconnect", () => {
    const initial = online(["session_item_upserts_v1"]);
    const received = vi.fn();
    const off = listenSession("m", "chat", { items: received });
    const item = { id: "old", seq: 3, kind: "text", role: "assistant", text: "Revised 前😀" };
    const event = { type: "items", machine_id: "m", session_id: "chat", items: [item], from_seq: 19, to_seq: 19, item_cursor: "epoch:7" };
    const original = new TextEncoder().encode(JSON.stringify(event));
    const split = original.indexOf(0xf0) + 2;
    const parts = [original.slice(0, split), original.slice(split)];
    const push = (s: FakeSocket, index: number) => s.push({ type: "item_fragment", machine_id: "m", session_id: "chat",
      item_fragment: { index, total: 2, digest: "fixture", data: btoa(String.fromCharCode(...parts[index])) } });
    try {
      push(initial, 0);
      expect(received).not.toHaveBeenCalled();
      reconnectNow();
      const next = last();
      next.open();
      next.push({ type: "hello", features: ["session_item_upserts_v1"], resumed: true });
      push(initial, 1);
      expect(received).not.toHaveBeenCalled();
      push(next, 0);
      expect(received).not.toHaveBeenCalled();
      push(next, 1);
      expect(received).toHaveBeenCalledExactlyOnceWith(event);
    } finally {
      off();
    }
  });
  it("trusts send receipts only after this socket's authenticated capability hello", () => {
    const receipt = (id: string) => ({ type: "message_send_state", machine_id: "m", session_id: "chat", client_msg_id: id, state: "processing", at: "2026-11-12T10:00:00Z" });
    const old = online(["message_send_state"], 1);
    old.push(receipt("first")); expect(messageFeedback("m", "chat", "first")).toBe("processing");
    reconnectNow(); const next = last(); next.open();
    expect(getState().features).toContain("message_send_state"); expect(appSocketReady()).toBe(false);
    next.push(receipt("before-hello")); old.push(receipt("old-socket"));
    expect(messageFeedback("m", "chat", "before-hello")).toBeUndefined();
    expect(messageFeedback("m", "chat", "old-socket")).toBeUndefined();
    next.push({ type: "hello", features: ["message_send_state"], resumed: true }); next.push(receipt("legacy-forgery"));
    expect(messageFeedback("m", "chat", "legacy-forgery")).toBeUndefined();
    next.push({ type: "hello", message_send_state: 1, features: ["message_send_state"], resumed: true }); next.push(receipt("trusted"));
    expect(messageFeedback("m", "chat", "trusted")).toBe("processing");
    vi.stubGlobal("localStorage", { getItem: () => "replacement-token" }); next.push(receipt("retired-credential"));
    expect(messageFeedback("m", "chat", "retired-credential")).toBeUndefined();
  });
  it("fences every old-socket frame and its resume cursor when the same token gets a new credential epoch", () => {
    const socket = online(["message_send_state", "extension_ui_stream_v1"], 1);
    const frames = vi.fn();
    const off = onPrivateUIStream(frames);
    socket.push({ type: "machines", machines: [{ id: "current" }], event_seq: 6 });
    vi.stubGlobal("localStorage", { getItem: (key: string) => key === "persona.credentialEpoch" ? "next-epoch" : "tok" });
    try {
      expect(appSocketReady()).toBe(false);
      socket.push({ type: "hello", server_version: "old", event_stream: "s1", event_seq: 7, message_send_state: 1, resumed: true });
      socket.push({ type: "extension_ui_stream", kind: "snapshot" });
      socket.push({ type: "machines", machines: [{ id: "retired" }], event_seq: 8 });
      socket.push({ type: "message_send_state", machine_id: "m", session_id: "chat", client_msg_id: "retired-epoch", state: "processing", at: "2026-11-12T10:00:00Z" });
      expect(frames).not.toHaveBeenCalled();
      expect(getState().version).toBe("v1");
      expect(getState().machines.map((machine) => machine.id)).toEqual(["current"]);
      expect(messageFeedback("m", "chat", "retired-epoch")).toBeUndefined();
      const sent = socket.sent.length;
      send({ type: "subscribe", machine_id: "m", session_id: "chat" });
      expect(socket.sent).toHaveLength(sent);

      resumeSocket();
      const next = last();
      expect(next).not.toBe(socket);
      const params = new URL(next.url).searchParams;
      expect(params.get("token")).toBe("tok");
      expect(params.has("event_stream")).toBe(false);
      expect(params.has("event_seq")).toBe(false);
      next.open();
      next.push({ type: "hello", server_version: "v2", event_stream: "s2", event_seq: 1 });
      expect(appSocketReady()).toBe(true);
      expect(getState().version).toBe("v2");
    } finally {
      off();
    }
  });

  it("ignores a replaced socket opening late without cancelling the current handshake deadline", () => {
    connect();
    const old = last();
    reconnectNow();
    const next = last();
    old.onopen?.();
    expect(old.sent).toEqual([]);
    vi.advanceTimersByTime(HANDSHAKE_MS);
    expect(next.readyState).toBe(3);
    expect(getState().link.cause).toBe("timeout");
  });
  it("gates private native frames on the current authenticated hello, not cached features or socket open", () => {
    const connections: boolean[] = [], frames: string[] = [];
    const offConnection = onAppSocket((value) => connections.push(value));
    const offFrames = onPrivateUIStream((raw) => frames.push(raw));
    try {
      const old = online(["extension_ui_stream_v1"]);
      expect(appSocketReady()).toBe(true);
      reconnectNow();
      const next = last(); next.open();
      expect(appSocketReady()).toBe(false);
      expect(getState().features).toContain("extension_ui_stream_v1");
      next.push({ type: "extension_ui_stream", event_seq: 999, kind: "snapshot" });
      old.push({ type: "extension_ui_stream", kind: "snapshot" });
      expect(frames).toEqual([]);
      next.push({ type: "hello", event_stream: "s1", event_seq: 5, resumed: true, features: ["extension_ui_stream_v1"] });
      const native = { type: "extension_ui_stream", event_seq: 999, kind: "snapshot" };
      next.push(native);
      expect(frames).toEqual([JSON.stringify(native)]);
      expect(appSocketReady()).toBe(true);
      next.drop(); vi.advanceTimersByTime(600);
      expect(last().url).toContain("event_seq=5"); // private session traffic is never broadcast replay
      expect(connections).toContain(false);
      expect(appSocketReady()).toBe(false);
    } finally { offConnection(); offFrames(); }
  });
  it("runs the hello hooks with that hello's features already in the state", () => {
    // The desktop's registration (lib/attention-signals.ts) reads them in its hook: an empty list there took a current
    // hub for one without desktop_unregister and closed this very socket.
    const seen: string[][] = [];
    const off = onHello(() => seen.push([...getState().features]));
    const s = online(["desktop_unregister"]);
    off();
    expect(seen).toEqual([["desktop_unregister"]]);
    expect(s.readyState).toBe(1);
  });

  it("refuses an existing connection after its credential changes", () => {
    online(["extension_ui_stream_v1"]);
    vi.stubGlobal("localStorage", { getItem: () => "changed-token" });
    expect(appSocketReady()).toBe(false);
  });
  it("resumes the last broadcast within grace without refetching", () => {
    const s = online();
    expect(s.url).toBe("ws://hub/api/v1/ws?token=tok&features=sessions_list,sessions_list_changes,sessions_delta,session_live,session_stream_v1,session_watching_v1,session_thinking_stream_v1,session_turns_v1,extension_ui_stream_v1,persona_contracts_v1,rows_v1,todos_recent_v1"); // the session list comes as deltas; status lines are pushed
    s.push({ type: "todos", event_seq: 6 });
    s.push({ type: "items", machine_id: "m", session_id: "x", items: [] });
    const seen: string[] = [];
    const off = onHubEvent("hello", (m) => seen.push(String(m.resumed)));
    try {
      fetcher.mockClear();
      s.drop();
      vi.advanceTimersByTime(600);
      expect(last().url).toBe("ws://hub/api/v1/ws?token=tok&event_stream=s1&event_seq=6&features=sessions_list,sessions_list_changes,sessions_delta,session_live,session_stream_v1,session_watching_v1,session_thinking_stream_v1,session_turns_v1,extension_ui_stream_v1,persona_contracts_v1,rows_v1,todos_recent_v1");
      expect(last()).not.toBe(s);
      last().open();
      last().push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 7, resumed: true });
      expect(getState().conn).toBe("online");
      expect(seen).toEqual(["true"]);
      expect(fetched(fetcher)).toEqual([]);
    } finally { off(); }
  });

  it("an ordinary drop stays invisible for 8 s, then shows as before", () => {
    const s = online();
    s.drop();
    expect(getState().conn).toBe("online");
    // the attempts keep failing
    for (let t = 0; t < 7_900; t += 100) {
      vi.advanceTimersByTime(100);
      const cur = last();
      if (cur !== s && cur.readyState === 0) cur.drop();
    }
    expect(getState().conn).toBe("online");
    vi.advanceTimersByTime(200);
    expect(getState().conn).not.toBe("online");
  });

  it("a hello that did not resume refreshes everything, as before", async () => {
    const s = online();
    await vi.advanceTimersByTimeAsync(0);
    fetcher.mockClear();
    const dispatch = vi.fn();
    window.dispatchEvent = dispatch;
    s.drop();
    vi.advanceTimersByTime(600);
    last().open();
    last().push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 9, resumed: false });
    await vi.advanceTimersByTimeAsync(0);
    expect(dispatch).toHaveBeenCalledWith(expect.objectContaining({ type: DECISIONS_CHANGED }));
    expect(fetched(fetcher)).toEqual(expect.arrayContaining(["/api/v1/interactions", "/api/v1/machines", "/api/v1/todos"]));
    expect(fetched(fetcher)).not.toContain("/api/v1/sessions"); // cached legacy rows + socket recovery, never another full-list download
  });

  it("reads the pins and mutes again by itself when the network goes in the middle of the refresh", async () => {
    const pins = { spaces: [], sessions: ["mac/pinned-elsewhere"] };
    let down = true;
    fetcher.mockImplementation(async (url: string) => {
      if (!/\/(pins|mutes)$/.test(url)) return new Response("{}", { status: 200 });
      if (down) throw new TypeError("Failed to fetch");
      return new Response(JSON.stringify(url.endsWith("/pins") ? pins : {}), { status: 200 });
    });
    const s = online();
    await vi.advanceTimersByTimeAsync(0);
    s.drop();
    down = false;
    await vi.advanceTimersByTimeAsync(1_000);
    last().open();
    last().push({ type: "hello", event_stream: "s1", event_seq: 5, resumed: true }); // nothing to replay, nothing to refetch
    await vi.advanceTimersByTimeAsync(10_000);
    expect(getState().pins).toEqual(pins);
  });

  it("a restart retries at once and stays invisible for 30 s", () => {
    const s = online();
    s.push({ type: "hub_restarting", back_in_ms: 2000 });
    s.drop(1001);
    expect(getState().conn).toBe("online");
    const before = FakeSocket.all.length;
    vi.advanceTimersByTime(400);
    expect(FakeSocket.all.length).toBe(before + 1); // retried within 150–400 ms
    for (let t = 400; t < 29_500; t += 100) {
      const cur = last();
      if (cur.readyState === 0) cur.drop(1006);
      vi.advanceTimersByTime(100);
    }
    expect(getState().conn).toBe("online");
    // quick retries: about one a second
    expect(FakeSocket.all.length - before).toBeGreaterThan(20);
    last().drop(1006);
    vi.advanceTimersByTime(1_000);
    expect(getState().conn).not.toBe("online"); // as before: connecting while an attempt runs, offline between
  });

  it("disconnect cancels a reconnect already scheduled (signed out after a drop: no socket with an empty token)", () => {
    const s = online();
    s.drop();
    disconnect(); // e.g. a 401 signs out before the retry fires
    const before = FakeSocket.all.length;
    vi.advanceTimersByTime(20_000);
    expect(FakeSocket.all.length).toBe(before);
    resumeSocket();
    expect(FakeSocket.all.length).toBe(before);
    vi.advanceTimersByTime(20_000);
    expect(FakeSocket.all.length).toBe(before);
  });

  it("close code 1001 alone counts as a restart", () => {
    const s = online();
    s.drop(1001);
    vi.advanceTimersByTime(20_000);
    expect(getState().conn).toBe("online");
  });
});

describe("live pushes (#1963)", () => {
  it("a hello that did not resume forgets every line; a resumed one keeps them", () => {
    const s = online();
    s.push({ type: "live", machine_id: "m", session_id: "x", live: { verb: "Frosting" } });
    s.drop(1006);
    vi.advanceTimersByTime(1000);
    last().open();
    last().push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 6, resumed: true });
    expect(liveEntry("m", "x")?.live).toEqual({ verb: "Frosting" });
    last().drop(1006);
    vi.advanceTimersByTime(1000);
    last().open();
    last().push({ type: "hello", server_version: "v1", event_stream: "s2", event_seq: 1, resumed: false });
    expect(liveEntry("m", "x")).toBeUndefined(); // nothing is replayed, so the lines from before the drop are gone
    resetLive();
  });
});

describe("the facts behind the pill (lib/connection.ts)", () => {
  it("a drop records since when and the next try; a restart is told; hello clears them", () => {
    const s = online();
    vi.setSystemTime(50_000);
    s.push({ type: "hub_restarting" });
    s.drop(1001);
    const link = getState().link;
    expect(link.lastOnline).toBe(50_000);
    expect(link.restarting).toBe(true);
    expect(link.nextTry).toBeGreaterThan(50_000);
    vi.advanceTimersByTime(400);
    last().open();
    last().push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 5, resumed: true });
    expect(getState().link.restarting).toBe(false);
    expect(getState().link.nextTry).toBe(0);
  });

  it("the phase stays put while the hub is down: a new attempt does not move offline back to connecting", () => {
    const s = online();
    s.drop();
    vi.advanceTimersByTime(9_000); // past the grace
    for (let i = 0; i < 6 && getState().conn !== "offline"; i++) {
      if (last().readyState === 0) last().drop();
      vi.advanceTimersByTime(20_000);
    }
    expect(getState().conn).toBe("offline");
    // Step to each scheduled retry. A fixed jump can cross both the jittered wait and the handshake timeout.
    if (last().readyState === 0) last().drop();
    for (let i = 0; i < 4; i++) {
      vi.advanceTimersByTime(Math.ceil(getState().link.nextTry - Date.now()));
      expect(last().readyState).toBe(0);
      expect(getState().conn).toBe("offline");
      last().drop();
      expect(getState().conn).toBe("offline");
    }
    reconnectNow();
    expect(getState().conn).toBe("offline");
  });

  it("a restart is told for 5 minutes at most, then it is just out of reach", () => {
    const s = online();
    vi.setSystemTime(100_000);
    s.push({ type: "hub_restarting" });
    s.drop(1001);
    vi.advanceTimersByTime(60_000);
    if (last().readyState === 0) last().drop();
    expect(getState().link.restarting).toBe(true);
    for (let t = 0; t < 300_000; t += 15_000) {
      vi.advanceTimersByTime(15_000);
      if (last().readyState === 0) last().drop();
    }
    expect(getState().link.restarting).toBe(false);
    expect(getState().conn).toBe("offline");
  });

  it("an error toast while out of reach is the calm line (the probe the store registers)", () => {
    const s = online();
    expect(offlineNow()).toBeNull();
    s.drop();
    expect(offlineNow()).toBe("hub"); // inside the grace too: the socket is gone
  });
});

describe("a slow refresh() does not put back an older snapshot", () => {
  type Held = Record<string, ((body: unknown) => void)[]>;
  /** GETs whose path is in `held` wait until their turn is resolved; the rest answer `answers[path]` (or {}) at once. */
  function holdFetch(held: string[], answers: Record<string, unknown> = {}): Held {
    const turns: Held = Object.fromEntries(held.map((p) => [p, []]));
    const reply = (body: unknown) => ({ ok: true, status: 200, headers: new Headers(), text: async () => JSON.stringify(body) });
    fetcher.mockImplementation(async (url: string) => {
      const path = String(url).replace(/^.*\/api\/v1/, "");
      if (turns[path]) return reply(await new Promise((r) => turns[path].push(r)));
      return reply(answers[path] ?? {});
    });
    return turns;
  }
  const settle = async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
  };
  const session = (machine_id: string, session_id: string, state: string) => ({ machine_id, session_id, state, title: session_id });

  it("clears a working session when the Hub pushes idle after a remote interrupt", () => {
    const socket = online(["sessions_delta"]);
    socket.push({ type: "sessions", machine_id: "m", sessions: [session("m", "x", "working")] });
    expect(getState().sessions.m[0].state).toBe("working");
    socket.push({ type: "sessions_delta", machine_id: "m", upsert: [session("m", "x", "idle")] });
    expect(getState().sessions.m[0].state).toBe("idle");
    expect(getState().sessions.m).toHaveLength(1);
  });

  it("lets a fast hello supply the only initial sidebar reads", async () => {
    online();
    await vi.advanceTimersByTimeAsync(300);
    expect(fetched(fetcher).filter((p) => p === "/api/v1/assistant")).toHaveLength(1);
    expect(fetched(fetcher).filter((p) => p === "/api/v1/todos")).toHaveLength(1);
  });

  it("shows the main conversation before a slow hello and reads it again on hello, the to-dos only then", async () => {
    const turns = holdFetch(["/assistant", "/todos"]);
    connect();
    last().open();
    await vi.advanceTimersByTimeAsync(300);
    expect(turns["/assistant"]).toHaveLength(1);
    turns["/assistant"][0]({ main: "initial" });
    await vi.advanceTimersByTimeAsync(5_000);
    expect(getState().assistant?.main).toBe("initial");
    expect(turns["/todos"]).toHaveLength(0);
    expect(getState()).toMatchObject({ loaded: false, todosLoaded: false });
    last().push({ type: "hello" });
    turns["/assistant"][1]({ main: "current" });
    turns["/todos"][0]({ todos: [{ id: "current" }] });
    await settle();
    expect(getState().assistant?.main).toBe("current");
    expect(getState().todos.map((todo) => todo.id)).toEqual(["current"]);
    expect(turns["/todos"]).toHaveLength(1);
  });

  it("discards a cold read of the main conversation that finishes after a newer hello read", async () => {
    const turns = holdFetch(["/assistant"]);
    connect();
    last().open();
    await vi.advanceTimersByTimeAsync(300);
    last().push({ type: "hello" });
    turns["/assistant"][1]({ main: "current" });
    await settle();
    turns["/assistant"][0]({ main: "old" });
    await settle();
    expect(getState().assistant?.main).toBe("current");
  });

  it("retries a failed cold read on hello", async () => {
    fetcher.mockImplementation(async () => new Response("{}", { status: 503 }));
    connect();
    last().open();
    await vi.advanceTimersByTimeAsync(300);
    expect(getState().assistantError).toBeTruthy();
    expect(getState().todosError).toBeNull(); // not asked for yet
    holdFetch([], { "/assistant": { main: "recovered" }, "/todos": { todos: [{ id: "recovered" }] } });
    last().push({ type: "hello" });
    await settle();
    expect(getState().assistant?.main).toBe("recovered");
    expect(getState().todos.map((todo) => todo.id)).toEqual(["recovered"]);
    expect(getState().assistantError).toBeNull();
  });

  it("drops a cold response after the credential changes", async () => {
    const turns = holdFetch(["/assistant"]);
    connect();
    await vi.advanceTimersByTimeAsync(300);
    vi.stubGlobal("localStorage", { getItem: () => "other-token" });
    turns["/assistant"][0]({ main: "old" });
    await settle();
    expect(getState().assistant).toBeNull();
  });

  it("drops a full refresh still in flight after the same credential gets a new epoch", async () => {
    const turns = holdFetch(["/sessions"], { "/machines": { machines: [{ id: "retired" }] } });
    const loading = refresh();
    vi.stubGlobal("localStorage", { getItem: (key: string) => key === "persona.credentialEpoch" ? "replacement-epoch" : "tok" });
    turns["/sessions"][0]({ sessions: [session("retired", "old", "idle")] });
    await loading;
    expect(getState()).toMatchObject({ loaded: false, machines: [], sessions: {} });
  });

  it("a machines push that comes while GET /machines is out wins over its answer", async () => {
    const turns = holdFetch(["/machines"]);
    const s = online(); // the hello refreshes
    await settle();
    expect(turns["/machines"]).toHaveLength(1);
    s.push({ type: "machines", machines: [{ id: "a", name: "A", online: false }] });
    turns["/machines"][0]({ machines: [{ id: "a", name: "A", online: true }] });
    await settle();
    expect(getState().loaded).toBe(true);
    expect(getState().machines).toEqual([{ id: "a", name: "A", online: false }]);
  });

  it("applyMachine() while GET /machines is out wins over its answer", async () => {
    const turns = holdFetch(["/machines"]);
    online();
    await settle();
    turns["/machines"][0]({ machines: [{ id: "a", name: "A", online: true, herdr_version: "0.9.4" }] });
    await settle();
    const later = refresh();
    await settle();
    applyMachine({ id: "a", name: "A", online: true, herdr_version: "0.9.5" });
    turns["/machines"][1]({ machines: [{ id: "a", name: "A", online: true, herdr_version: "0.9.4" }] });
    await later;
    expect(getState().machines[0].herdr_version).toBe("0.9.5");
  });

  it("a hub without deltas: a sessions push while GET /sessions is out keeps that machine's pushed list", async () => {
    const turns = holdFetch(["/sessions"]);
    const s = online(); // the hello says no sessions_delta
    await settle();
    s.push({ type: "sessions", machine_id: "m", sessions: [session("m", "x", "working")] });
    turns["/sessions"][0]({ sessions: [session("m", "x", "idle"), session("n", "y", "idle")] });
    await settle();
    expect(getState().sessions.m.map((x) => x.state)).toEqual(["working"]);
    expect(getState().sessions.n.map((x) => x.session_id)).toEqual(["y"]); // a machine not pushed takes the answer
  });

  it("reset() while a refresh() is out: its answers belong to the old login and are dropped", async () => {
    const turns = holdFetch(["/sessions"], { "/machines": { machines: [{ id: "a", name: "A", online: true }] } });
    online();
    await settle();
    reset();
    turns["/sessions"][0]({ sessions: [session("a", "x", "idle")] });
    await settle();
    const st = getState();
    expect(st.loaded).toBe(false);
    expect(st.machines).toEqual([]);
    expect(st.sessions).toEqual({});
  });

  it("two overlapping refreshes: the older one answering last does not undo the newer one", async () => {
    const turns = holdFetch(["/machines"]);
    online(); // the first refresh
    await settle();
    const newer = refresh();
    await settle();
    expect(turns["/machines"]).toHaveLength(2);
    turns["/machines"][1]({ machines: [{ id: "a", name: "A", online: false }] });
    await newer;
    turns["/machines"][0]({ machines: [{ id: "a", name: "A", online: true }] });
    await settle();
    expect(getState().machines).toEqual([{ id: "a", name: "A", online: false }]);
  });

  it("refreshes answered in order are all applied", async () => {
    const turns = holdFetch(["/machines"]);
    online();
    await settle();
    turns["/machines"][0]({ machines: [{ id: "a", name: "A", online: true }] });
    await settle();
    expect(getState().machines[0].online).toBe(true);
    const next = refresh();
    await settle();
    turns["/machines"][1]({ machines: [{ id: "a", name: "A", online: false }] });
    await next;
    expect(getState().machines[0].online).toBe(false);
  });
});

describe("client_hello heartbeat", () => {
  it("sends only the pong timeout and identifies the notification device on every connection (#7459)", () => {
    connect();
    last().open();
    last().drop();
    vi.advanceTimersByTime(1_000);
    last().open();
    expect(FakeSocket.all.length).toBe(2);
    for (const s of FakeSocket.all) {
      const hello = s.sent.map((m) => JSON.parse(m)).find((m) => m.type === "client_hello");
      expect(hello.heartbeat).toEqual({ pong_timeout: 45 });
      expect(hello.device_id).toBeTruthy();
      expect(hello.device_id).toBe(localStorage.getItem("persona.notifyDevice"));
    }
  });
});

describe("keeping a quiet connection (app_ping)", () => {
  const pings = (s: FakeSocket) => s.sent.map((m) => JSON.parse(m)).filter((m) => m.type === "ping");
  /** Lets ms go by, looking at the socket every 5 s as the page does. */
  const idle = (ms: number, onTick?: () => void) => {
    for (let t = 0; t < ms; t += 5_000) {
      vi.advanceTimersByTime(5_000);
      checkSocket();
      onTick?.();
    }
  };

  it("an idle hub that answers its pings keeps the socket: no reconnect every 70 s", () => {
    const s = online(["app_ping"]);
    const sockets = FakeSocket.all.length;
    let answered = 0;
    // five quiet minutes: the hub pushes nothing, but answers every ping it is sent
    idle(300_000, () => {
      for (const p of pings(s).slice(answered)) s.push({ type: "pong", id: p.id });
      answered = pings(s).length;
    });
    expect(answered).toBeGreaterThan(5);
    expect(FakeSocket.all.length).toBe(sockets);
  });

  it("a hub that stops answering is reconnected", () => {
    const s = online(["app_ping"]);
    const sockets = FakeSocket.all.length;
    idle(80_000); // pings go out, no pong comes back
    expect(pings(s).length).toBeGreaterThan(0);
    expect(FakeSocket.all.length).toBeGreaterThan(sockets);
  });

  it("a hub without app_ping is sent no ping, and a quiet socket is still reconnected", () => {
    const s = online([]);
    const sockets = FakeSocket.all.length;
    idle(80_000);
    expect(pings(s)).toEqual([]);
    expect(FakeSocket.all.length).toBeGreaterThan(sockets);
  });
});

describe("back in front or back on the network (resumeSocket)", () => {
  const pings = (s: FakeSocket) => s.sent.map((m) => JSON.parse(m)).filter((m) => m.type === "ping");
  /** Lets the backoff's wait go by, so its attempt starts, and fails that attempt. */
  const failNext = () => {
    vi.advanceTimersByTime(Math.max(0, getState().link.nextTry - Date.now()));
    last().drop();
  };

  it("a half-open socket that does not answer its ping is replaced within the probe's deadline", () => {
    const s = online(["app_ping"]);
    vi.advanceTimersByTime(20_000);
    const sockets = FakeSocket.all.length;
    resumeSocket();
    resumeSocket(); // the online event right after: one probe, not two
    expect(pings(s)).toHaveLength(1);
    vi.advanceTimersByTime(4_400);
    expect(FakeSocket.all.length).toBe(sockets);
    vi.advanceTimersByTime(200);
    expect(FakeSocket.all.length).toBe(sockets + 1);
    expect(s.readyState).toBe(3);
    expect(getState().conn).toBe("online"); // replaced quietly: the drop shows only if the new attempt fails too
  });

  it("a socket that answers is kept", () => {
    const s = online(["app_ping"]);
    vi.advanceTimersByTime(20_000);
    const sockets = FakeSocket.all.length;
    resumeSocket();
    vi.advanceTimersByTime(300);
    s.push({ type: "pong", id: pings(s)[0].id });
    vi.advanceTimersByTime(10_000);
    expect(FakeSocket.all.length).toBe(sockets);
    expect(s.readyState).toBe(1);
  });

  it("a hub without app_ping: a socket quiet for a while is replaced unless something arrives, one that just spoke is left alone", () => {
    const s = online([]);
    const sockets = FakeSocket.all.length;
    resumeSocket();
    vi.advanceTimersByTime(5_000);
    expect(FakeSocket.all.length).toBe(sockets);
    vi.advanceTimersByTime(6_000);
    resumeSocket();
    expect(pings(s)).toEqual([]);
    vi.advanceTimersByTime(4_500);
    expect(FakeSocket.all.length).toBe(sockets + 1);
  });

  it("an attempt stuck opening is replaced at once; a fresh one is left to finish", () => {
    const s = online();
    s.drop();
    vi.advanceTimersByTime(600); // the first retry has started
    const attempt = last();
    expect(attempt).not.toBe(s);
    expect(attempt.readyState).toBe(0);
    const sockets = FakeSocket.all.length;
    resumeSocket();
    expect(FakeSocket.all.length).toBe(sockets);
    vi.advanceTimersByTime(3_000);
    resumeSocket();
    expect(FakeSocket.all.length).toBe(sockets + 1);
    expect(attempt.readyState).toBe(3);
    resumeSocket(); // and the online event right after does not stack another
    expect(FakeSocket.all.length).toBe(sockets + 1);
  });

  it("waiting out a long backoff: it tries now, and a failure after that backs off from the first step again", () => {
    const s = online();
    s.drop();
    for (let i = 0; i < 5; i++) failNext();
    expect(getState().link.nextTry - Date.now()).toBeGreaterThan(5_000);
    vi.advanceTimersByTime(3_000);
    const sockets = FakeSocket.all.length;
    resumeSocket();
    expect(FakeSocket.all.length).toBe(sockets + 1);
    const conn = getState().conn;
    last().drop();
    expect(getState().link.nextTry - Date.now()).toBeLessThanOrEqual(600);
    expect(getState().conn).toBe(conn); // the phase stays put: no flip back to connecting
    failNext();
    expect(getState().link.nextTry - Date.now()).toBeLessThanOrEqual(1_440); // then the backoff grows again as before
  });

  it("an attempt that failed a moment ago: the next one comes after the first step's wait instead of at once", () => {
    const s = online();
    s.drop();
    for (let i = 0; i < 5; i++) failNext();
    const sockets = FakeSocket.all.length;
    resumeSocket();
    expect(FakeSocket.all.length).toBe(sockets);
    expect(getState().link.nextTry - Date.now()).toBeLessThanOrEqual(600);
    vi.advanceTimersByTime(600);
    expect(FakeSocket.all.length).toBe(sockets + 1);
  });

  it("bounds an outage across foreground events and resumes the same stream on explicit retry", () => {
    online().drop();
    for (let i = 0; i < MAX_ATTEMPTS; i++) {
      resumeSocket();
      failNext();
    }
    expect(getState().conn).toBe("online");
    vi.advanceTimersByTime(8_000);
    expect(getState()).toMatchObject({ conn: "offline", link: { paused: true, nextTry: 0 } });
    expect(FakeSocket.all).toHaveLength(1 + MAX_ATTEMPTS);
    resumeSocket();
    connect();
    vi.advanceTimersByTime(600_000);
    expect(FakeSocket.all).toHaveLength(1 + MAX_ATTEMPTS);
    reconnectNow();
    expect(FakeSocket.all).toHaveLength(2 + MAX_ATTEMPTS);
    expect(getState().link.paused).toBe(false);
    expect(new URL(last().url).searchParams.get("event_seq")).toBe("5");
    last().open();
    last().push({ type: "hello", event_stream: "s1", event_seq: 5, resumed: true });
    expect(appSocketReady()).toBe(true);
  });

  it("manual reconnect bypasses the long wait and resets the next retry to step one", () => {
    const s = online();
    s.drop();
    for (let i = 0; i < 5; i++) failNext();
    const before = FakeSocket.all.length;
    expect(getState().link.nextTry - Date.now()).toBeGreaterThan(5_000);
    reconnectNow();
    expect(FakeSocket.all.length).toBe(before + 1);
    last().drop();
    expect(getState().link.nextTry - Date.now()).toBeLessThanOrEqual(600);
  });
});

describe("the handshake deadline", () => {
  it("an attempt still opening after the deadline is given up as a timeout, and the backoff goes on", async () => {
    connect();
    const attempt = last();
    vi.advanceTimersByTime(HANDSHAKE_MS - 1);
    expect(attempt.readyState).toBe(0);
    expect(FakeSocket.all).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(attempt.readyState).toBe(3);
    expect(getState().link.cause).toBe("timeout");
    expect(getState().link.nextTry).toBeGreaterThan(Date.now());
    await vi.advanceTimersByTimeAsync(0); // the probe after it: the hub answers, which leaves it a timeout
    expect(getState().link.cause).toBe("timeout");
    attempt.drop(); // the close event that comes late changes nothing
    vi.advanceTimersByTime(getState().link.nextTry - Date.now() - 1);
    expect(FakeSocket.all).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(FakeSocket.all).toHaveLength(2);
  });

  it("an attempt that opens in time is not touched", () => {
    connect();
    vi.advanceTimersByTime(HANDSHAKE_MS - 1_000);
    last().open();
    vi.advanceTimersByTime(5_000);
    expect(last().readyState).toBe(1);
    expect(FakeSocket.all).toHaveLength(1);
  });
});

describe("a socket that opens without a hello", () => {
  it("and stays silent is given up at the deadline, each time after a longer wait", () => {
    connect();
    const opened: number[] = [];
    for (let i = 0; i < 4; i++) {
      last().open();
      opened.push(Date.now());
      vi.advanceTimersByTime(HANDSHAKE_MS);
      expect(last().readyState).toBe(3);
      expect(getState().link.cause).toBe("timeout");
      vi.advanceTimersByTime(getState().link.nextTry - Date.now());
    }
    const gaps = opened.slice(1).map((at, i) => at - opened[i] - HANDSHAKE_MS);
    expect(gaps[0]).toBeLessThanOrEqual(600);
    expect(gaps[2]).toBeGreaterThan(gaps[0]);
  });

  it("and drops at once backs off instead of trying twice a second for ever", () => {
    connect();
    const until = Date.now() + 120_000;
    while (Date.now() < until && !getState().link.paused) {
      last().open();
      last().drop();
      vi.advanceTimersByTime(Math.max(0, getState().link.nextTry - Date.now()));
    }
    expect(FakeSocket.all.length).toBeLessThan(20);
    expect(FakeSocket.all).toHaveLength(MAX_ATTEMPTS);
    expect(getState().link).toMatchObject({ paused: true, nextTry: 0 });
    reconnectNow();
    last().open();
    last().push({ type: "hello", server_version: "v1", event_stream: "s1", event_seq: 5 });
    last().drop();
    expect(getState().link.nextTry - Date.now()).toBeLessThanOrEqual(600);
  });
});

describe("why the hub is out of reach (the probe after a failed attempt)", () => {
  const settle = async () => {
    for (let i = 0; i < 5; i++) await vi.advanceTimersByTimeAsync(0);
  };
  const failNext = async () => {
    vi.advanceTimersByTime(Math.max(0, getState().link.nextTry - Date.now()));
    last().drop();
    await settle();
  };

  it("the hub answers its health check while the upgrade keeps failing: the real-time connection is named", async () => {
    online().drop();
    vi.advanceTimersByTime(600);
    last().drop();
    await settle();
    expect(getState().link.cause).toBe("unknown"); // once is not yet a pattern
    await failNext();
    expect(getState().link.cause).toBe("handshake");
    last().drop(); // a hello clears it
    vi.advanceTimersByTime(Math.max(0, getState().link.nextTry - Date.now()));
    last().open();
    last().push({ type: "hello", event_stream: "s1", event_seq: 5, resumed: true });
    expect(getState().link.cause).toBe("unknown");
  });

  it("a proxy that times out, or a probe without an answer, is a timeout", async () => {
    fetcher.mockImplementation(async (url: string) => new Response("", { status: String(url).endsWith("/health") ? 504 : 200 }));
    online().drop();
    vi.advanceTimersByTime(600);
    last().drop();
    await settle();
    expect(getState().link.cause).toBe("timeout");
  });

  it("a sign-in page in front of the hub that may not reload again yet is told as an expired sign-in", async () => {
    vi.stubGlobal("sessionStorage", { getItem: () => String(Date.now()), setItem: () => {} });
    fetcher.mockImplementation(async () => new Response("<html></html>", { status: 200, headers: { "Content-Type": "text/html" } }));
    online().drop();
    vi.advanceTimersByTime(600);
    last().drop();
    await settle();
    expect(getState().link.cause).toBe("signin");
  });

  it("an answer that comes after the page got back belongs to no outage", async () => {
    let answer: (r: Response) => void = () => {};
    online().drop();
    fetcher.mockImplementationOnce(() => new Promise<Response>((r) => { answer = r; }));
    vi.advanceTimersByTime(600);
    last().drop(); // its probe waits
    vi.advanceTimersByTime(Math.max(0, getState().link.nextTry - Date.now()));
    last().open();
    last().push({ type: "hello", event_stream: "s1", event_seq: 5, resumed: true });
    answer(new Response("", { status: 504 }));
    await settle();
    expect(getState().link.cause).toBe("unknown");
  });
});
