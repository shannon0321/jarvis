// @vitest-environment jsdom
// The shared chats as the page knows them: the hub's own samples read at the boundary, what a chat is called and what of it
// waits, and the rows the hub pushes, which nothing reads by request.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import samples from "../../../spec/fixtures/wire/rooms.json";
import { chooseManager, managerHeaderFor, resetManagerChoice } from "./manager-choice";
import type { OwnerAction } from "./owner-actions";
import { audienceName } from "./room-talk";
import { chatOfAction, chatPlaces, decodeRoomRow, partnerOf, readersOf, roomName, roomNeeds, roomUnread, useRoomNeeds, useRoomPhoto, useRooms, wantsToConnect, whoseAssistant } from "./rooms";
import { connect, reset } from "./store";
import type { RoomRow } from "./types";
import type { MissionNeed } from "./mission";
import { EMPTY_MISSION, MissionContext, missionStore } from "./mission-store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const sample = (name: string) => samples.find((one) => one.name === name)!.input as unknown as RoomRow;
const OPEN = sample("room_row_open");

describe("a room row", () => {
  it("reads every sample the server's types were written into", () => {
    for (const name of ["room_row_invited", "room_row_comparing", "room_row_open", "room_row_closed", "room_row_group"]) expect(decodeRoomRow(sample(name)), name).toBe(sample(name));
    // a field a newer version adds passes; a state it adds is kept
    expect(decodeRoomRow({ ...OPEN, state: "paused", later: 1 })?.state).toBe("paused");
    expect(decodeRoomRow(OPEN)).toMatchObject({ last_read_seq: 5, attachments: true, default_permission_mode: "default", permission_mode: "bypassPermissions" });
    expect(decodeRoomRow(OPEN)?.people.map((p) => p.human_mention)).toEqual(["@Alice", "@Bob"]);
    expect(decodeRoomRow({ ...OPEN, people: [{ ...OPEN.people[0], human_mention: 42 }, OPEN.people[1]] })).toBeUndefined();
    expect(decodeRoomRow({ ...OPEN, permission_mode: false })).toBeUndefined();
    // without its own side, or a person without a name, it is no room
    expect(decodeRoomRow({ ...OPEN, people: OPEN.people.slice(1) })).toBeUndefined();
    expect(decodeRoomRow({ ...OPEN, people: [{ side: "side_a" }] })).toBeUndefined();
  });

  it("is called by the colleague and their assistant, an invitation by what it is", () => {
    expect(roomName(OPEN)).toBe("Bob 和 Kira");
    expect(whoseAssistant(OPEN.people[1])).toBe("Bob 的助手");
    expect(roomName(sample("room_row_invited"))).toBe("邀请");
    expect(roomName({ ...OPEN, people: [OPEN.people[0], { ...OPEN.people[1], name: "王小明", assistant: "小满" }] })).toBe("王小明和小满");
  });

  it("calls a group by its name, and says who reads it: those still in it", () => {
    const group = sample("room_row_group"); // Alice's, with Bob, and Carol who left
    expect([roomName(group), audienceName(group), readersOf(group).map((one) => one.name), partnerOf(group)]).toEqual(["Rollout tonight", "全部 2 人", ["Bob"], undefined]);
    expect([audienceName(OPEN), readersOf(OPEN).map((one) => one.name), partnerOf(OPEN)?.name]).toEqual(["Bob 和 Kira", ["Bob"], "Bob"]);
  });

  it("waits for the owner while a colleague's words are unanswered and while a question about it is open", () => {
    const comparing = sample("room_row_comparing");
    expect(wantsToConnect(comparing)).toBe(true);
    expect(wantsToConnect({ ...comparing, agreed: [comparing.me] })).toBe(false);
    // what is of a chat: its questions, and what the assistant's conversation of it asks
    const chats = chatPlaces([OPEN]), of = (action: unknown) => chatOfAction(action as OwnerAction, chats)?.id;
    const asked = (machine_id: string, session_id: string) => ({ kind: "interaction", interaction: { machine_id, session_id } });
    expect([of({ kind: "decision", decision: { room_id: OPEN.id } }), of({ kind: "decision", decision: { room_id: "room_other" } }), of({ kind: "decision", decision: {} })])
      .toEqual([OPEN.id, undefined, undefined]);
    expect([of(asked("m_example", "s_example")), of(asked("m_example", "s_other")), of(asked("m_other", "s_example")), of({ kind: "task_action" })])
      .toEqual([OPEN.id, undefined, undefined, undefined]);
    const needs = [{ chat: OPEN.id }, { chat: "room_other" }, {}];
    expect(roomNeeds(OPEN, needs)).toBe(1);
    expect(roomNeeds(comparing, needs)).toBe(2);
    // muted: quiet about unread lines, never about a question for the owner
    expect([roomUnread({ ...OPEN, muted: false }), roomUnread(OPEN)]).toEqual([true, false]);
  });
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

let requests: string[];
let root: Root, host: HTMLDivElement;
let shown: ReturnType<typeof useRooms> & { needs: number[]; photo?: string };

function Probe() {
  const rooms = useRooms();
  const needs = useRoomNeeds();
  const photo = useRoomPhoto(rooms.rooms[0]?.id ?? "", rooms.rooms[0]?.people[1]?.photo);
  shown = { ...rooms, needs: rooms.rooms.map(needs), photo };
  return null;
}

const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
const ROOMS_PUSHED = { sets: [{ kind: "room", scope: "assistant", digest: "d1" }], legacy: ["session", "todo", "decision", "pairing"] };
const hello = (rows?: unknown) => ({ type: "hello", features: rows ? ["rows_v1"] : [], event_stream: "s", event_seq: 1, resumed: false, ...(rows ? { rows } : {}) });
let rows: RoomRow[];

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T00:00:00Z") });
  requests = [];
  rows = [OPEN];
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    requests.push(url);
    if (url.includes("/rows")) return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: rows.map((row) => ({ id: row.id, row })) }] });
    if (url.includes("/decisions")) return Response.json({ decisions: [] });
    if (url.includes("/photos/")) return new Response(new Blob(["jpeg"]));
    return Response.json({});
  }));
  URL.createObjectURL = vi.fn(() => "blob:bob");
  URL.revokeObjectURL = vi.fn();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  reset();
  resetManagerChoice();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const open = async (rowsSets?: unknown, needs: MissionNeed[] = []) => {
  connect();
  Socket.last.onopen?.();
  Socket.last.push(hello(rowsSets));
  // the counts are what the mission says waits for the owner (views/cockpit/mission-context.tsx)
  const mission = missionStore({ ...EMPTY_MISSION, needs, fresh: [], online: true, known: true, reading: false, hold: () => {} });
  await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, createElement(Probe))));
  await settle(200);
};

describe("the shown assistant's rooms", () => {
  it("are the rows the hub pushes, with what waits in them and the colleague's photo", async () => {
    await open(ROOMS_PUSHED, [{ chat: OPEN.id } as MissionNeed]);
    expect(shown.here).toBe(true);
    expect(shown.rooms.map(roomName)).toEqual(["Bob 和 Kira"]);
    expect(shown.needs).toEqual([1]);
    expect(shown.photo).toBe("blob:bob");
    expect(requests.filter((url) => url.includes("/photos/"))).toEqual([`/api/v1/rooms/${OPEN.id}/photos/${OPEN.people[1].photo}`]);
    // a change of the row is on screen with the next frame
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [{ id: OPEN.id, row: { ...OPEN, unread: 5 } }], gone: [] });
    await settle(200);
    expect(shown.rooms[0].unread).toBe(5);
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d2", digest: "d3", rows: [], gone: [OPEN.id] });
    await settle(200);
    expect([shown.here, shown.rooms]).toEqual([true, []]);
  });

  it.each([
    ["an assistant without rooms", { sets: [], legacy: ["session", "todo", "decision", "pairing"] }],
    ["a hub without pushed rows", undefined],
  ])("are not there for %s, and nothing asks for them by request", async (_, rowsSets) => {
    chooseManager("m-old"); // one the page has no rooms of
    await open(rowsSets);
    await settle(120_000);
    expect([shown.here, shown.rooms]).toEqual([false, []]);
    expect(requests.filter((url) => url.includes("/api/v1/rooms"))).toEqual([]);
  });

  it("are asked of the assistant on screen", () => {
    chooseManager("m-2");
    expect(managerHeaderFor("/rooms/room_1/lines?limit=50")).toBe("m-2");
    expect(managerHeaderFor("/rooms")).toBe("m-2");
  });
});
