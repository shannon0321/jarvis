import { useEffect, useRef, useState } from "react";
import { ApiError, errorText } from "../../lib/api";
import { defaultManager } from "../../lib/manager-choice";
import { todoDetail } from "../../lib/todo-rows";
import type { Todo } from "../../lib/todos";
import { toast } from "../../ui/atoms";

export interface TodoDetailState {
  /** The selected to-do with its full content; undefined while a light row's detail is on its way or failed. */
  todo?: Todo;
  /** Why the first read of the selected to-do's detail failed, for the column to say with Retry. */
  error?: string;
  /** True when the hub answered 404 for this to-do: it no longer exists. */
  notFound?: boolean;
  retry: () => void;
}

/** A revision refresh keeps its detail in place, and a failed refresh says so in a toast. A different task, manager or
 *  credential retires it immediately. A failed first read stays on the column, with Retry. */
export function useTodoDetail(row: Todo | undefined, owner: string): TodoDetailState {
  const identity = row && JSON.stringify([owner, row.manager ?? defaultManager(), row.id]);
  // A listed row is another object for each revision of it. One only named elsewhere (lib/agent-tasks.ts, a dependency's
  // reference) has no revision, and is made anew whenever anything near it moves: that is no reason to read it again.
  const revision = row?.updated_at ? row : identity;
  const latest = useRef(row);
  latest.current = row;
  const [snapshot, setSnapshot] = useState<{ identity: string; todo: Todo }>();
  const [failure, setFailure] = useState<{ identity: string; error: string; notFound?: boolean }>();
  const [attempt, setAttempt] = useState(0);
  const todo = row?.light ? (snapshot?.identity === identity ? snapshot?.todo : undefined) : row;
  const shown = useRef<string | undefined>(undefined);
  shown.current = todo ? identity : undefined;
  useEffect(() => {
    const row = latest.current;
    if (!row || !identity) return setSnapshot(undefined);
    if (!row.light) return setSnapshot({ identity, todo: row });
    setSnapshot((last) => last?.identity === identity ? last : undefined);
    const controller = new AbortController();
    void todoDetail(row, controller.signal).then((todo) => {
      if (controller.signal.aborted) return;
      setSnapshot({ identity, todo });
      setFailure(undefined);
    }, (error) => {
      if (controller.signal.aborted) return;
      const notFound = error instanceof ApiError && error.status === 404;
      if (notFound) {
        setSnapshot(undefined);
        setFailure({ identity, error: errorText(error), notFound: true });
      } else if (shown.current === identity) toast(errorText(error));
      else setFailure({ identity, error: errorText(error), notFound: false });
    });
    return () => controller.abort();
  }, [revision, identity, attempt]);
  const retry = () => {
    setFailure(undefined);
    setAttempt((n) => n + 1);
  };
  const failedHere = !todo && failure && failure.identity === identity;
  return {
    todo,
    error: failedHere && !failure.notFound ? failure.error : undefined,
    notFound: Boolean(failedHere && failure.notFound),
    retry,
  };
}
