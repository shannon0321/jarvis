// A card this page ended stays ended (#1541): until the node ends it, the hub still lists it as pending, both in the
// snapshot after a hello that resumes the stream (as `interaction` frames) and in a full list read after the answer.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const op = vi.hoisted(() => vi.fn());
vi.mock("./ops", async (orig) => ({ ...(await orig<typeof import("./ops")>()), apiOp: (...args: unknown[]) => op(...args) }));
import { ApiError } from "./api";
import { answerCard } from "./card-answer";
import { connect, endInteraction, flushPushes, getState, mergeInteractions, refresh, reset, subscribe } from "./store";
import type { Interaction } from "./types";

class FakeSocket {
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
    flushPushes();
  }
}

beforeEach(() => {
  vi.useFakeTimers();
  FakeSocket.all = [];
  op.mockReset();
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

const card: Interaction = { id: "ix1", machine_id: "m1", session_id: "s1", kind: "permission", tool_name: "Bash", created_at: "2026-01-02T03:04:05Z" };
const other: Interaction = { ...card, id: "ix2" };

function online() {
  connect();
  const s = FakeSocket.all[FakeSocket.all.length - 1];
  s.open();
  s.push({ type: "hello", server_version: "v1", event_stream: "ev1", event_seq: 1 });
  s.push({ type: "sessions", machine_id: "m1", sessions: [{ machine_id: "m1", session_id: "s1" }] });
  s.push({ type: "interaction", interaction: card });
  return s;
}

// Only a question is held for a supervising conversation. An approval marked so (a manager from before that rule) was
// drawn neither in Needs you nor in its agent's own chat, and nobody could answer it.
describe("a hold mark on a card that cannot be held", () => {
  const held = { supervisor_pending: true, delegating: true };

  it("is dropped from an approval, a plan and a terminal dialog, pushed or read in the full list", async () => {
    const socket = online();
    await vi.advanceTimersByTimeAsync(0);
    const cards = (["permission", "plan", "screen"] as const).map((kind) => ({ ...card, id: `held-${kind}`, kind }));
    for (const ix of cards) socket.push({ type: "interaction", interaction: { ...ix, ...held } });
    expect(getState().interactions).toEqual([card, ...cards]);
    expect(mergeInteractions(cards.map((ix) => ({ ...ix, ...held })), Number.MAX_SAFE_INTEGER)).toEqual(cards);
  });

  it("stays on a question, which its supervisor still answers first", async () => {
    const socket = online();
    await vi.advanceTimersByTimeAsync(0);
    const question: Interaction = { ...card, id: "held-question", kind: "question", questions: [{ question: "Which branch?" }], ...held };
    socket.push({ type: "interaction", interaction: question });
    expect(getState().interactions).toContainEqual(question);
  });
});

describe("a card this page ended", () => {
  it("publishes the removal and the answered receipt in one store update", async () => {
    online();
    await vi.advanceTimersByTimeAsync(0);
    const observed = vi.fn(() => ({
      pending: getState().interactions.some((ix) => ix.id === card.id),
      answered: !!getState().answered[card.id],
    }));
    const off = subscribe(observed);
    try {
      op.mockResolvedValue({ ok: true });
      expect((await answerCard(card, { allow: true })).ok).toBe(true);
      expect(observed.mock.results.map(({ value }) => value)).toEqual([{ pending: false, answered: true }]);
    } finally {
      off();
    }
  });

  it("keeps a newer settled card hidden when an older instance arrives in a delayed refresh", async () => {
    const socket = online();
    await vi.advanceTimersByTimeAsync(0);
    let finishSnapshot!: (reply: Response) => void;
    const snapshot = new Promise<Response>((resolve) => { finishSnapshot = resolve; });
    vi.mocked(fetch).mockImplementation(async (url) => String(url).endsWith("/interactions") ? snapshot : Response.json({}));
    const loading = refresh();
    const renewed = { ...card, created_at: "2026-01-02T03:05:00Z" };
    socket.push({ type: "interaction", interaction: renewed });
    endInteraction(renewed.id, { ix: renewed, resolution: { allow: true } });

    finishSnapshot(Response.json({ interactions: [card] }));
    await loading;
    socket.push({ type: "interaction", interaction: renewed });
    expect(getState().interactions).toEqual([]);
    expect(getState().answered[renewed.id]?.ix).toEqual(renewed);
  });

  it("is not put back by a resumed stream's snapshot, while other cards are", async () => {
    let s = online();
    op.mockResolvedValue({ ok: true });
    expect((await answerCard(card, { allow: true })).ok).toBe(true);
    expect(getState().interactions).toEqual([]);

    s.close();
    connect();
    s = FakeSocket.all[FakeSocket.all.length - 1];
    s.open();
    s.push({ type: "hello", server_version: "v1", event_stream: "ev1", event_seq: 1, resumed: true });
    s.push({ type: "interaction", interaction: card });
    s.push({ type: "interaction", interaction: other });
    expect(getState().interactions.map((i) => i.id)).toEqual(["ix2"]);
    expect(getState().answered.ix1).toBeDefined();
  });

  it("suppresses a settled card in pending reads only until the next login", async () => {
    online();
    op.mockResolvedValue({ ok: true });
    await answerCard(card, { allow: true });
    expect(mergeInteractions([card, other], Number.MAX_SAFE_INTEGER).map((i) => i.id)).toEqual(["ix2"]);
    reset();
    expect(mergeInteractions([card], Number.MAX_SAFE_INTEGER).map((i) => i.id)).toEqual(["ix1"]);
  });

  it("includes one found over or handed back", async () => {
    online();
    op.mockRejectedValueOnce(new ApiError(410, "over", { status: "expired" }));
    await answerCard(card, { allow: true });
    op.mockResolvedValueOnce({ ok: true });
    await answerCard(other, { dismiss: true });
    expect(mergeInteractions([card, other], Number.MAX_SAFE_INTEGER)).toEqual([]);
  });

  it("does not include a card whose answer failed: it stays answerable", async () => {
    const s = online();
    op.mockRejectedValueOnce(new ApiError(502, "unreachable", {}));
    expect((await answerCard(card, { allow: true })).ok).toBe(false);
    s.push({ type: "interaction", interaction: card });
    expect(getState().interactions.map((i) => i.id)).toEqual(["ix1"]);
    expect(mergeInteractions([card], Number.MAX_SAFE_INTEGER).map((i) => i.id)).toEqual(["ix1"]);
  });

  it("re-displays a card with the same id after the hub confirmed interaction_resolved", async () => {
    const s = online();
    op.mockResolvedValue({ ok: true });
    await answerCard(card, { allow: true });
    expect(getState().interactions).toEqual([]);

    // Hub confirms withdrawal, then later emits a live card with the same id.
    s.push({ type: "interaction_resolved", id: card.id });
    s.push({ type: "interaction", interaction: card });
    expect(getState().interactions.map((i) => i.id)).toEqual(["ix1"]);
    expect(mergeInteractions([card], Number.MAX_SAFE_INTEGER).map((i) => i.id)).toEqual(["ix1"]);
  });

  it("re-displays a newer card instance with a newer created_at even if interaction_resolved was missed", async () => {
    const s = online();
    op.mockResolvedValue({ ok: true });
    await answerCard(card, { allow: true });
    expect(getState().interactions).toEqual([]);

    const newer: Interaction = { ...card, created_at: "2026-01-02T03:09:00Z" };
    s.push({ type: "interaction", interaction: newer });
    expect(getState().interactions).toEqual([newer]);
    expect(mergeInteractions([newer], Number.MAX_SAFE_INTEGER)).toEqual([newer]);
  });

  it("clears ended suppression once a later snapshot confirms the card is gone", async () => {
    const s = online();
    op.mockResolvedValue({ ok: true });
    await answerCard(card, { allow: true });
    // Snapshot fetched after the answer shows the card is gone on the hub.
    expect(mergeInteractions([], Number.MAX_SAFE_INTEGER)).toEqual([]);

    // A later live card with the same id is shown instead of creating a cardless needs_you state.
    s.push({ type: "interaction", interaction: card });
    expect(getState().interactions.map((i) => i.id)).toEqual(["ix1"]);
  });

  it("keeps a newer card instance pending when an earlier answer resolves after interaction_resolved", async () => {
    const s = online();
    let finishAnswer!: (v: unknown) => void;
    op.mockImplementationOnce(() => new Promise((resolve) => { finishAnswer = resolve; }));
    const answering = answerCard(card, { allow: true });

    s.push({ type: "interaction_resolved", id: card.id });
    const newer: Interaction = { ...card, created_at: "2026-01-02T03:10:00Z" };
    s.push({ type: "interaction", interaction: newer });
    finishAnswer({ ok: true });
    await answering;

    expect(getState().interactions).toEqual([newer]);
  });
});
