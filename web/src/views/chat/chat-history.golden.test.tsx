// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import g from "../../../../spec/fixtures/chat-history/golden.json";
import { setToken } from "../../lib/api";
import { connect, disconnect, reset } from "../../lib/store";
import type { Item } from "../../lib/types";
import { segments } from "../../lib/turn-segments";
import { SegmentView } from "./SegmentView";
import { FakeSocket, SyncHub } from "./sync/fake-hub";
import { useTranscript, type Transcript } from "./useTranscript";

const chat = { machine_id: "box", session_id: "sketch", assistant: true };
const seq = g.frozen + 3;
const input: Item = {
  id: "segment:two:3@input#0", seq, client_msg_id: g.delivery, role: "user", kind: "text",
  text: [g.owners[2], "<attached_images>", g.upload, "path: " + g.upload, "</attached_images>"].join("\n"),
};
const slot: Item = {
  id: "segment:two:3@input#media0", seq, client_msg_id: g.delivery, role: "user", kind: "image",
  image: { mime: "image/png", data: "", lazy: true },
};
const picture: Item = { id: "segment:two:" + g.shot.picture, seq: seq + 2, role: "assistant", kind: "image", tool_use_id: "shot", image: { mime: "image/png", data: "", lazy: true } };
const reading: Item[] = [
  { id: "segment:two:" + g.shot.call, seq: seq + 1, role: "assistant", kind: "tool_use", tool_use_id: "shot", tool_name: "Read", tool_input: { file_path: g.shot.file } },
  { id: "segment:two:" + g.shot.result, seq: seq + 2, role: "user", kind: "tool_result", tool_use_id: "shot", text: "Showing a picture", outcome: { status: "ok" } }, picture,
];
function history(): Item[] {
  const lines: Item[] = [
    { id: "segment:one:first", seq: 1, role: "user", kind: "text", text: g.owners[0] },
    { id: "segment:one:quote", seq: g.frozen, role: "user", kind: "text", text: g.owners[1] },
    input, slot, ...reading,
  ];
  for (let i = 0; i < g.rounds; i++) {
    const n = seq + 2 * i + 3;
    lines.push(
      { id: "segment:two:q" + i, seq: n, kind: "text", role: "user", text: "Review progress.", queued: true, source: { kind: "supervision" } },
      { id: "segment:two:a" + i, seq: n + 1, kind: "text", role: "assistant", text: "Checked." },
    );
  }
  return lines;
}

it("loads the owners behind supervision and keeps one usable upload across socket replacements", async () => {
  const lines = history();
  const tail = seq + 2 + g.rounds * 2;
  const hub = new SyncHub({
    name: "review", description: "Frozen history, empty successor", chat, devices: ["screen"],
    start: { hub: { lines, history: g.history, to_seq: tail, interactions: [], session: { state: "idle" },
      event_stream: "example", event_seq: 1, page_turns: g.pageTurns } },
    steps: [], end: {},
  }, "screen");
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date", "requestAnimationFrame", "cancelAnimationFrame"] });
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  FakeSocket.hub = hub;
  vi.stubGlobal("fetch", hub.fetch);
  setToken("fixture");
  const host = document.createElement("div");
  const root = createRoot(host);
  let view: Transcript;
  function Window() {
    view = useTranscript(chat.machine_id, chat.session_id);
    const row = segments(view.items).find((s) => s.user?.rawInput?.some((it) => it.id === input.id));
    return row && <SegmentView seg={row} live={false} mid={chat.machine_id} sid={chat.session_id} expandFold={view.expandFold} />;
  }
  async function settle(ms = 0) {
    for (const delay of [ms, 17, 17, 17]) await act(async () => { await vi.advanceTimersByTimeAsync(delay); });
  }
  function checkUpload() {
    const images = host.querySelectorAll<HTMLImageElement>("[data-user-bubble] img");
    expect(images).toHaveLength(1);
    const url = new URL(images[0].src, "https://example.org");
    expect(url.pathname.endsWith("/thumb")).toBe(true);
    expect(url.searchParams.get("path")).toBe(g.upload);
    // the picture a call read, once, by its public address and its file's name
    const shots = [...host.querySelectorAll<HTMLButtonElement>("[data-turn-images] button")];
    expect(shots.map((tile) => tile.getAttribute("aria-label"))).toEqual([g.shot.file.split("/").pop()]);
    expect(new URL(shots[0].querySelector("img")!.src, "https://example.org").pathname)
      .toBe(`/api/v1/sessions/${chat.machine_id}/${chat.session_id}/items/${encodeURIComponent(picture.id)}/image`);
  }
  try {
    connect();
    await settle();
    await act(async () => root.render(<Window />));
    await settle(100);
    expect(view!.items.length).toBeGreaterThan(0);
    expect(view!.items.filter((it) => it.role === "user").map((it) => it.source?.kind)).toEqual(Array(g.pageTurns).fill("supervision"));
    // Pin the visible prefix just as the scroller does on leaving the tail.
    act(() => view.setFollowing?.(false));
    while (view!.hasMore) {
      const previous = view!.items[0].seq;
      await act(async () => { await view.loadEarlier(); });
      await settle(100);
      expect(view!.items[0].seq).toBeLessThan(previous);
    }
    expect(view!.items.map((it) => it.id)).toEqual(lines.map((it) => it.id));
    checkUpload();
    for (const resumed of g.reconnects) {
      const start = hub.seen.length;
      await act(async () => hub.drop());
      for (let i = 0; i < 30 && !hub.waiting.length; i++) await settle(500);
      const socket = hub.waiting.at(-1);
      if (!socket) throw new Error("No reconnect after the dropped socket");
      await act(async () => hub.open(socket, resumed));
      await settle(100);
      const sent = hub.seen.slice(start).filter((x) => x.ws === "subscribe");
      expect(sent.map((entry) => entry.since_seq)).toEqual([tail]);
      await act(async () => hub.push({ type: "items", ...chat, history: g.history,
        backlog: true, from_seq: seq - 1, to_seq: tail, items: [slot, input, ...lines.slice(4)] }));
      await settle();
      checkUpload();
      expect(view!.items.filter((it) => it.client_msg_id === g.delivery)).toHaveLength(2);
    }
  } finally {
    await act(async () => root.unmount());
    disconnect();
    reset();
    FakeSocket.hub = null;
    vi.unstubAllGlobals();
    vi.useRealTimers();
    localStorage.clear();
  }
});
