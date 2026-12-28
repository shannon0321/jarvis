// @vitest-environment jsdom
// The hub's `assistant_owner` push through the real store and socket: the owner of the assistant on screen is put in place, nothing else.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { resetManagerChoice } from "./manager-choice";
import { ownerOf, photoOf } from "./owner";
import { connect, flushPushes, getState, reset } from "./store";

class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() {
    FakeSocket.last = this;
  }
  send() {}
  close() {}
}

const push = (message: Record<string, unknown>) => {
  FakeSocket.last.onmessage!({ data: JSON.stringify(message) });
  flushPushes();
};
const owner = () => ownerOf(getState().assistant);

beforeEach(() => {
  reset();
  resetManagerChoice();
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { headers: { "Content-Type": "application/json" } })));
  connect();
  FakeSocket.last.readyState = 1;
  FakeSocket.last.onopen?.();
  Object.assign(getState(), { assistant: { manager: "assistant", machine_id: "box", conversations: [], owner: { name: "Alice", hue: "orange", chosen: true } } });
});
afterEach(() => {
  reset();
  vi.unstubAllGlobals();
});

it("takes the whole owner from the push of the assistant on screen", () => {
  push({ type: "assistant_owner", manager: "assistant", owner: { name: "Bob", hue: "teal", chosen: true } });
  expect(owner()).toEqual({ name: "Bob", hue: "teal", chosen: true });
});

it("leaves another assistant's push, and one it cannot read, alone", () => {
  push({ type: "assistant_owner", manager: "m-2", owner: { name: "Carol", hue: "teal", chosen: true } });
  push({ type: "assistant_owner", manager: "assistant", owner: { name: 7, hue: "teal", chosen: true } });
  push({ type: "assistant_owner", manager: "assistant" });
  expect(owner()!.name).toBe("Alice");
});

it("draws a photo only when it is a picture, never an address to fetch", () => {
  expect(photoOf({ name: "Alice", hue: "orange", chosen: true, photo: "data:image/jpeg;base64,AA" })).toBe("data:image/jpeg;base64,AA");
  for (const photo of ["https://example.com/a.jpg", "/a.jpg", "javascript:alert(1)", ""]) expect(photoOf({ name: "A", hue: "red", chosen: true, photo }), photo).toBeUndefined();
});
