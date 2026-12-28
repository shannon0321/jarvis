// Whom a task of a shared chat is for, and whose answer it waits for there: read from its room and its responsible, never guessed.
import { describe, expect, it } from "vitest";
import { peerOf } from "./room-task";
import type { Todo } from "./todos";
import type { RoomPerson } from "./types";

const bob: RoomPerson = { side: "side_b", name: "Bob", assistant: "Kira", hue: "teal" };
const todo = (patch: Partial<Todo> = {}) => ({ id: "t", title: "Ask when billing ships", room_id: "room_a", ...patch }) as Todo;

describe("a task of a shared chat", () => {
  it("is for the colleague, unless it names their assistant or them as who answers", () => {
    expect(peerOf(todo(), bob)).toEqual({ room: "room_a", person: bob, asks: undefined });
    expect(peerOf(todo({ responsible: { kind: "session", name: "Kira" } }), bob)!.asks).toBe("assistant");
    expect(peerOf(todo({ responsible: { kind: "person", name: "Bob" } }), bob)!.asks).toBe("person");
    expect(peerOf(todo({ responsible: { kind: "person", name: "Carol" } }), bob)!.asks).toBeUndefined();
    // an Agent of our own that happens to carry their assistant's name is not the other side
    expect(peerOf(todo({ responsible: { kind: "session", name: "Kira", machine_id: "mac", session_id: "s1" } }), bob)!.asks).toBeUndefined();
  });

  it("is none without a chat, or before the chat's colleague is known", () => {
    expect([peerOf(todo({ room_id: undefined }), bob), peerOf(todo(), undefined), peerOf(undefined, bob)]).toEqual([undefined, undefined, undefined]);
  });
});
