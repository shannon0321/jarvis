// A to-do that came out of a shared chat (server/internal/assistant/rooms/roomagent): whom in the chat it is for, and whether
// it now waits for an answer from their side. Read from the to-do's `room_id` and `responsible` and the chat's row, never
// guessed from its title.
import { createContext, useCallback, useMemo, useSyncExternalStore } from "react";
import { useShownManager } from "./manager-choice";
import { isGroup, partnerOf, peekRoom, readersOf, roomName, subscribeRooms } from "./rooms";
import { responsibleOf, type Todo } from "./todos";
import type { RoomPerson, RoomRow } from "./types";

/** The chat whose own tasks are listed: a row there does not say which chat it is from. */
export const TasksOf = createContext("");

export type TaskPeer = {
  room: string;
  /** What the chat is called. */
  chat: string;
  /** A group: two of its people, for its mark. */
  faces?: RoomPerson[];
} & (
  // it is for an answer from their side, their assistant's or their own: while it is open it waits for it there
  | { asks: "assistant" | "person"; person: RoomPerson }
  // the colleague of a chat of two; in a group nobody's side has it
  | { asks?: undefined; person?: RoomPerson }
);

export function peerOf(todo: Todo | undefined, room: RoomRow | undefined): TaskPeer | undefined {
  if (!todo?.room_id || !room) return undefined;
  const group = isGroup(room), them = partnerOf(room);
  if (!group && !them) return undefined;
  // somebody with a session of their own is one of our Agents, whatever it is called
  const held = responsibleOf(todo), there = held && !held.session_id ? held.name : "";
  const person = group ? readersOf(room).find((one) => there === one.assistant || there === one.name) : them;
  const asks = person && (there === person.assistant ? "assistant" as const : there === person.name ? "person" as const : undefined);
  const said = { room: room.id, chat: roomName(room), ...(group && { faces: readersOf(room).slice(0, 2) }) };
  return asks ? { ...said, asks, person: person! } : { ...said, ...(person && { person }) };
}

/** peerOf of a to-do of the shown assistant, followed: drawn again only when the chat reads differently. */
export function useTaskPeer(todo: Todo | undefined): TaskPeer | undefined {
  const manager = useShownManager(), room = todo?.room_id ?? "";
  const subscribe = useCallback((listener: () => void) => room ? subscribeRooms(manager, listener) : () => {}, [manager, room]);
  const read = () => {
    const peer = peerOf(todo, room ? peekRoom(room, manager) : undefined);
    return peer ? JSON.stringify(peer) : "";
  };
  const said = useSyncExternalStore(subscribe, read, read);
  return useMemo(() => said ? JSON.parse(said) as TaskPeer : undefined, [said]);
}
