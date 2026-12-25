import { decodeSessionStream } from "./session-stream-frame";
import type { SessionRolloverWire } from "./continuity-wire";
import { conversationDeleted } from "./conversation-deleted";
import { SessionTextStreams } from "./session-text-streams";
import type { ItemsEvent, LiveAnchor, LiveTextPhase } from "./types";

type SessionListener = {
  rollover?: (event: SessionRolloverWire) => void;
  items?: (e: ItemsEvent) => void;
  delta?: (text: string, anchor?: LiveAnchor, phase?: LiveTextPhase) => void;
  turn?: (started: boolean, turn: number, input?: Pick<LiveAnchor, "inputSeq" | "clientMessageID">) => void;
  /** The hub's `revs` event: the transcript grew to this rev; the list's row keeps the rev it had (lib/stale-page.ts). */
  rev?: (rev: number) => void;
  reconnected?: () => void;
  /** The conversation's live stream has (re)started on its computer: what was written before may not have been pushed. */
  watching?: () => void;
  /** Contiguous cursor of a transcript that has already opened its socket watch. */
  watchCursor?: () => number | undefined;
  itemWatchCursor?: () => string | undefined;
};
const sessionTexts = new SessionTextStreams();
const sessionListeners = new Map<string, Set<SessionListener>>();
const key = (mid: string, sid: string) => `${mid}/${sid}`;

export function listenSession(mid: string, sid: string, l: SessionListener) {
  const k = key(mid, sid);
  if (!sessionListeners.has(k)) sessionListeners.set(k, new Set());
  sessionListeners.get(k)!.add(l);
  return () => {
    const ls = sessionListeners.get(k);
    ls?.delete(l);
    // the last listener of a chat takes its set along: every reader treats a missing key as an empty set, and the
    // reconnect walk would otherwise visit one for every chat ever opened
    if (ls?.size === 0) { sessionListeners.delete(k); sessionTexts.drop(k); }
  };
}

/** Tests only: how many sessions have a listener set. */
export function sessionListenerKeysForTests() {
  return sessionListeners.size;
}

export function resetSessionText() {
  sessionTexts.clear();
}

export function forgetSessionStream(mid: string, sid: string) {
  const address = key(mid, sid);
  sessionTexts.drop(address);
  sessionListeners.delete(address);
}

export function reconnectSessionStreams() {
  sessionListeners.forEach((listeners) => listeners.forEach((listener) => listener.reconnected?.()));
}

export function watchCursor(mid: string, sid: string) {
  for (const listener of sessionListeners.get(key(mid, sid)) ?? []) {
    const cursor = listener.watchCursor?.();
    if (cursor !== undefined) return cursor;
  }
}

export function itemWatchCursor(mid: string, sid: string) {
  for (const listener of sessionListeners.get(key(mid, sid)) ?? []) {
    const cursor = listener.itemWatchCursor?.();
    if (cursor !== undefined) return cursor;
  }
}

/** Session subscribers and global delivery feedback consume the same decoded item batch. */
export function dispatchSessionStream(frame: Record<string, unknown>): ItemsEvent | undefined {
  const msg = decodeSessionStream(frame);
  if (!msg) return;
  if (msg.type === "session_rollover") {
    const event = msg.event;
    for (const sid of new Set([event.from_session_id, event.to_session_id])) {
      if (!conversationDeleted(event.machine_id, sid)) {
        sessionListeners.get(key(event.machine_id, sid))?.forEach((l) => l.rollover?.(event));
      }
    }
    return;
  }
  if (msg.type === "revs") {
    for (const [sid, rev] of Object.entries(msg.revs)) {
      sessionListeners.get(key(msg.machineID, sid))?.forEach((l) => l.rev?.(rev));
    }
    return;
  }

  const { machineID, sessionID } = msg;
  const k = key(machineID, sessionID);
  if (msg.type === "cancel_patch") {
    sessionTexts.drop(k);
    return;
  }
  if (conversationDeleted(machineID, sessionID)) return;
  const listeners = sessionListeners.get(k);
  switch (msg.type) {
    case "watching":
      listeners?.forEach((l) => l.watching?.());
      break;
    case "items":
      listeners?.forEach((l) => l.items?.(msg.event));
      return msg.event;
    case "text_patch":
    case "delta": {
      if (!listeners) return;
      const text = msg.type === "text_patch" ? sessionTexts.apply(k, msg.offset, msg.text, msg.more) : msg.text;
      if (text !== undefined) listeners.forEach((l) => l.delta?.(text, msg.anchor, msg.phase));
      break;
    }
    case "turn.started":
    case "turn.ended":
      listeners?.forEach((l) => l.turn?.(msg.type === "turn.started", msg.turn, msg.input));
      break;
  }
}
