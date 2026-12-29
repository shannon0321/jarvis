// Whom a task of a shared chat is for, and whose answer it waits for there: read from its room and its responsible, never guessed.
import { describe, expect, it } from "vitest";
import { peerOf } from "./room-task";
import type { Todo } from "./todos";
import type { RoomPerson, RoomRow } from "./types";

const alice: RoomPerson = { side: "side_a", name: "Alice", assistant: "Friday", hue: "blue" };
const bob: RoomPerson = { side: "side_b", name: "Bob", assistant: "Kira", hue: "teal" };
const carol: RoomPerson = { side: "side_c", name: "Carol", assistant: "Otto", hue: "purple" };
const dan: RoomPerson = { side: "side_d", name: "Dan", assistant: "Echo", hue: "blue" };
const two = { id: "room_a", me: "side_a", state: "open", people: [alice, bob] } as RoomRow;
const group = { id: "room_g", me: "side_a", state: "open", name: "Rollout", host: "side_a", people: [alice, { ...carol, left: true }, bob, dan] } as RoomRow;
const todo = (patch: Partial<Todo> = {}) => ({ id: "t", title: "Ask when billing ships", room_id: "room_a", ...patch }) as Todo;

describe("a task of a shared chat", () => {
  it("is for the colleague, unless it names their assistant or them as who answers", () => {
    expect(peerOf(todo(), two)).toEqual({ room: "room_a", chat: "Bob 和 Kira", person: bob });
    expect(peerOf(todo({ responsible: { kind: "session", name: "Kira" } }), two)!.asks).toBe("assistant");
    expect(peerOf(todo({ responsible: { kind: "person", name: "Bob" } }), two)!.asks).toBe("person");
    expect(peerOf(todo({ responsible: { kind: "person", name: "Carol" } }), two)!.asks).toBeUndefined();
    // an Agent of our own that happens to carry their assistant's name is not the other side
    expect(peerOf(todo({ responsible: { kind: "session", name: "Kira", machine_id: "mac", session_id: "s1" } }), two)!.asks).toBeUndefined();
  });

  it("is for a group by its name, with the member whose side has it; one who left has nothing", () => {
    const of = (patch: Partial<Todo>) => peerOf(todo({ room_id: "room_g", ...patch }), group);
    expect(of({})).toEqual({ room: "room_g", chat: "Rollout", faces: [bob, dan] });
    expect(of({ responsible: { kind: "session", name: "Echo" } })).toEqual({ room: "room_g", chat: "Rollout", faces: [bob, dan], asks: "assistant", person: dan });
    expect(of({ responsible: { kind: "person", name: "Bob" } })).toMatchObject({ asks: "person", person: bob });
    expect(of({ responsible: { kind: "session", name: "Otto" } })!.asks).toBeUndefined();
  });

  it("is none without a chat, or before the chat's colleague is known", () => {
    const waiting = { ...two, state: "invited", people: [alice] } as RoomRow;
    expect([peerOf(todo({ room_id: undefined }), two), peerOf(todo(), undefined), peerOf(undefined, two), peerOf(todo(), waiting)]).toEqual([undefined, undefined, undefined, undefined]);
  });
});
