// Opening a result is local to this browser. PUT /todos/{id}/seen answers the brief's Ship or Leave
// choice, so it must never be sent simply because the owner looked at a task.
import { useLayoutEffect, useSyncExternalStore, type RefObject } from "react";
import { keepChoice, storedValue } from "./compatibility";
import { credentialEpoch } from "./credential-epoch";
import { shownManager } from "./manager-choice";
import { newerFirst, rowTime } from "./session-identity";
import { closedUndone, type Todo } from "./todos";
import type { RoomTaskSummary } from "./types";
import { documentPage } from "./visible-poll";

interface Result { key: string; version: string | number }

const keyFor = (manager: string, room: string, id: string) =>
  "persona.taskSeen:" + JSON.stringify([credentialEpoch(), manager, room, id]);

/** The manager's timestamps can differ within a browser millisecond. */
export function taskResult(todo?: Todo): Result | undefined {
  if (!todo?.done_at || closedUndone(todo)) return;
  const version = newerFirst(rowTime(todo.updated_at), rowTime(todo.done_at)) < 0 ? todo.updated_at : todo.done_at;
  if (todo.seen_at && newerFirst(rowTime(todo.seen_at), rowTime(version)) <= 0) return;
  return { key: keyFor(todo.manager || shownManager(), "", todo.id), version };
}

export function goalResult(room: string, task?: RoomTaskSummary): Result | undefined {
  if (task?.state === "done") return { key: keyFor(shownManager(), room, task.room_task_id), version: task.updated_seq };
}

function unread({ key, version }: Result): boolean {
  let seen: string | null;
  try { seen = storedValue(key); } catch { return true; }
  if (!seen) return true;
  return typeof version === "number" ? version > Number(seen) : newerFirst(rowTime(version), rowTime(seen)) < 0;
}

const listeners = new Set<() => void>();
function subscribe(listener: () => void) {
  listeners.add(listener);
  window.addEventListener("storage", listener);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", listener);
  };
}

export function useTaskUnread(result: Result | undefined) {
  return useSyncExternalStore(subscribe, () => !!result && unread(result), () => !!result);
}

export function useTaskSeen(result: Result | undefined, page: RefObject<HTMLElement | null>) {
  const visible = useSyncExternalStore(documentPage.subscribe, documentPage.visible);
  useLayoutEffect(() => {
    if (!visible || !page.current || page.current.closest("[inert]") || !result || !unread(result)) return;
    keepChoice(result.key, String(result.version));
    listeners.forEach((notify) => notify());
  }, [visible, result, page]);
}
