import type { Todo } from "./todos";

export type TodoRelations = ReadonlyMap<string, readonly Todo[]>;

/** One component per explicit undirected chain, indexed by each of its members. */
export function todoRelations(todos: readonly Todo[]): TodoRelations {
  const byId = new Map(todos.map((todo) => [todo.id, todo]));
  const edges = new Map(todos.map((todo) => [todo.id, new Set<string>()]));
  for (const todo of todos) {
    for (const peer of todo.related_ids ?? []) {
      if (peer === todo.id || !byId.has(peer)) continue;
      edges.get(todo.id)!.add(peer);
      edges.get(peer)!.add(todo.id);
    }
  }
  const components = new Map<string, readonly Todo[]>();
  for (const [id, neighbors] of edges) {
    if (!neighbors.size || components.has(id)) continue;
    const pending = [id];
    const seen = new Set(pending);
    for (const member of pending) {
      for (const peer of edges.get(member)!) {
        if (seen.has(peer)) continue;
        seen.add(peer);
        pending.push(peer);
      }
    }
    const members = pending.sort().map((member) => byId.get(member)!);
    for (const member of pending) components.set(member, members);
  }
  return components;
}
