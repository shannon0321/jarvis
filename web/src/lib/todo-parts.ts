// The tasks over and under a task, by `part_of`: a goal's parts, and under a topic among them its own. The manager nests
// them no deeper than this (server/internal/assistant/todo/pieces MaxDepth), which also bounds every walk over a cycle.
import type { Todo } from "./todos";

export const MAX_PART_DEPTH = 2;

/** The tasks it is part of, the nearest first. */
export function ancestorsOf(todo: Pick<Todo, "id" | "part_of">, todos: readonly Todo[]): Todo[] {
  const above: Todo[] = [];
  for (let id = todo.part_of; id && id !== todo.id && above.length < MAX_PART_DEPTH; id = above.at(-1)!.part_of) {
    const next = todos.find((x) => x.id === id);
    if (!next || above.includes(next)) break;
    above.push(next);
  }
  return above;
}

/** Every task under it: its parts, then theirs. */
export function descendantsOf(id: string, todos: readonly Todo[]): Todo[] {
  const seen = new Set([id]), under: Todo[] = [];
  let level: readonly string[] = [id];
  for (let depth = 0; depth < MAX_PART_DEPTH && level.length; depth++) {
    const next = todos.filter((part) => part.part_of && level.includes(part.part_of) && !seen.has(part.id));
    for (const part of next) seen.add(part.id);
    under.push(...next);
    level = next.map((part) => part.id);
  }
  return under;
}
