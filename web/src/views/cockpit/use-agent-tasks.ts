import { useLayoutEffect, useMemo } from "react";
import { agentTasks } from "../../lib/agent-tasks";
import { column, sayColumn, underEntry } from "../../lib/entry";
import { defaultManager, useShownManager } from "../../lib/manager-choice";
import { useStore } from "../../lib/store";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import { useMission } from "./mission-context";
import type { AgentRef } from "./rail-context";

/** Draws nothing. An Agent has come into the middle and nobody has said what stands beside it: the column turns to the task it is
 *  on, or stays with one of its tasks that stood there already. Said once, before anything is painted. */
export function TurnToItsTask({ agent: { mid, sid } }: { agent: AgentRef }) {
  const { needs, tasks: rows } = useMission();
  const todos = useStore((s) => s.todos);
  const session = useTodoLookup()(mid, sid);
  const shownManager = useShownManager();
  const manager = session?.manager ?? shownManager;
  const { open, closed } = useMemo(() => agentTasks(todos, { mid, sid }, {
    manager, fallbackManager: defaultManager(), session,
    asking: (id) => needs.some((need) => need.todo?.id === id),
    running: (id) => Boolean(rows.get(id)?.running),
  }), [todos, mid, sid, manager, session, needs, rows]);
  const all = [...open, ...closed], stood = underEntry()?.task?.id;
  const { id, title } = all.find((todo) => todo.id === stood) ?? all[0] ?? {};
  useLayoutEffect(() => { if (id) sayColumn({ task: { id, title: title! }, panel: column().panel }); }, [id]); // eslint-disable-line react-hooks/exhaustive-deps
  return null;
}
