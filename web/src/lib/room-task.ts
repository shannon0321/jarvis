// A to-do that came out of a shared chat (server/internal/assistant/rooms/roomagent): the chat's colleague, and whether the to-do
// now waits for an answer from their side. Read from the to-do's `room_id` and `responsible` and the chat's row, never guessed
// from its title.
import { createContext, useCallback, useMemo, useSyncExternalStore } from "react";
import { useShownManager } from "./manager-choice";
import { partnerOf, peekRoom, subscribeRooms } from "./rooms";
import { responsibleOf, type Todo } from "./todos";
import type { RoomPerson } from "./types";

/** The chat whose own tasks are listed: a row there does not say which chat it is from. */
export const TasksOf = createContext("");

export interface TaskPeer {
  room: string;
  /** The colleague of that chat. */
  person: RoomPerson;
  /** It is for an answer from their side, their assistant's or their own: while it is open it waits for it there. */
  asks?: "assistant" | "person";
}

export function peerOf(todo: Todo | undefined, person: RoomPerson | undefined): TaskPeer | undefined {
  if (!todo?.room_id || !person) return undefined;
  // somebody with a session of their own is one of our Agents, whatever it is called
  const held = responsibleOf(todo), there = held && !held.session_id ? held.name : "";
  return { room: todo.room_id, person, asks: there === person.assistant ? "assistant" : there === person.name ? "person" : undefined };
}

/** peerOf of a to-do of the shown assistant, followed: drawn again only when the colleague reads differently. */
export function useTaskPeer(todo: Todo | undefined): TaskPeer | undefined {
  const manager = useShownManager(), room = todo?.room_id ?? "";
  const subscribe = useCallback((listener: () => void) => room ? subscribeRooms(manager, listener) : () => {}, [manager, room]);
  const read = () => {
    const one = room ? peekRoom(room, manager) : undefined, them = one && partnerOf(one);
    return them ? JSON.stringify(them) : "";
  };
  const said = useSyncExternalStore(subscribe, read, read);
  const person = useMemo(() => said ? JSON.parse(said) as RoomPerson : undefined, [said]);
  return peerOf(todo, person);
}
