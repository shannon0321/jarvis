import { useCallback, useSyncExternalStore } from "react";
import { onCredentialChange } from "../../lib/api";

/** The draft of the box for everybody; the one for the assistant alone is the draft of its conversation. */
export const sharedDraft = (room: string): string => `room:${room}`;

export interface RoomReplyTarget {
  /** Numbered public room line ID sent as `reply_to`. */
  id: string;
  /** A contextual public answer, distinct from a quoted line. */
  task?: string;
  /** Sender display name (person or assistant). */
  name: string;
  /** Clipped single-line plain preview of the quoted message. */
  text: string;
  /** Monotonic counter so re-clicking Reply on the same message still focuses the composer. */
  seq: number;
}

const replies = new Map<string, RoomReplyTarget>();
const listeners = new Map<string, Set<() => void>>();
let nextSeq = 0;

function notify(room: string): void {
  listeners.get(room)?.forEach((listener) => listener());
}

/** Attach or clear the pending public reply target for `room`. */
export function setRoomReply(room: string, target: Omit<RoomReplyTarget, "seq"> | null): void {
  if (!target) {
    if (!replies.has(room)) return;
    replies.delete(room);
  } else {
    replies.set(room, { ...target, seq: ++nextSeq });
  }
  notify(room);
}

/** Subscribe to the active reply target for `room`. */
export function useRoomReply(room: string): RoomReplyTarget | undefined {
  const subscribe = useCallback((listener: () => void) => {
    let set = listeners.get(room);
    if (!set) listeners.set(room, set = new Set());
    set.add(listener);
    return () => {
      set.delete(listener);
      if (!set.size) listeners.delete(room);
    };
  }, [room]);
  return useSyncExternalStore(subscribe, () => replies.get(room), () => replies.get(room));
}

onCredentialChange(() => {
  const rooms = [...replies.keys()];
  replies.clear();
  for (const room of rooms) notify(room);
});
