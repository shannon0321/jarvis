import { t } from "../i18n";
import { api, enc } from "./api";
import { MANAGER_HEADER, noteItemManager } from "./manager-choice";
import type { TodoItemDetail } from "./todo-view-wire";
import type { Todo } from "./todos";
import type { TodoRows } from "./types";

interface Page {
  todos: Todo[];
  rows_v1?: TodoRows[] | null;
}

const key = (todo: Todo) => JSON.stringify([todo.manager, todo.id]);

export function mergeTodoRows(page: Page, previous?: Page): Page | undefined {
  if (!Array.isArray(page.rows_v1)) return;
  const old = new Map(previous?.rows_v1?.map((shard) => [shard.manager, shard.revision]));
  const rows = new Map(previous?.todos.map((row) => [key(row), row]));
  const changes = new Map(page.todos.map((row) => [key(row), { ...row, light: true }]));
  const todos: Todo[] = [];
  const managers = new Set<string>();
  for (const { manager, revision, base, order } of page.rows_v1) {
    if (!manager || !revision || managers.has(manager) || !Array.isArray(order) || (base && base !== old.get(manager))) return;
    managers.add(manager);
    const ids = new Set<string>();
    for (const id of order) {
      const k = JSON.stringify([manager, id]);
      const row = changes.get(k) ?? (base ? rows.get(k) : undefined);
      if (!row || ids.has(id)) return;
      ids.add(id);
      changes.delete(k);
      todos.push(row);
    }
  }
  if (changes.size) return;
  if (previous && previous.todos.length === todos.length && todos.every((row, i) => row === previous.todos[i])) {
    return { ...page, todos: previous.todos };
  }
  return { ...page, todos };
}

export async function readTodoRows(previous?: Page): Promise<Page> {
  const query = new URLSearchParams({ rows: "1" });
  for (const shard of previous?.rows_v1 ?? []) query.append("since", shard.revision);
  const page = await api<Page>(`/todos?${query}`);
  const merged = mergeTodoRows(page, previous);
  if (merged) return merged;
  // A manager can change after hello. Without a cursor the answer is
  // already a complete snapshot, even if the roster now mixes versions.
  const snapshot = query.has("since") && page.rows_v1 !== undefined
    ? await api<Page>("/todos?rows=1") : page;
  if (snapshot.rows_v1 === undefined) return snapshot;
  if (snapshot.rows_v1 === null) return { todos: snapshot.todos.map((row) => ({ ...row, light: true })) };
  const fresh = mergeTodoRows(snapshot);
  if (!fresh) throw new Error(t("todos.load_failed"));
  return fresh;
}

export async function todoDetail(row: Todo, signal?: AbortSignal): Promise<Todo> {
  const { todo, supervision } = await api<{ todo: Todo } & Pick<TodoItemDetail, "supervision">>(`/todos/${enc(row.id)}`, {
    signal,
    headers: row.manager ? { [MANAGER_HEADER]: row.manager } : undefined,
  });
  return { ...todo, manager: row.manager, supervision_log: supervision };
}

/** Searches all tasks on the hub, including tasks finished more than 3 days ago that are omitted from pushed rows. */
export async function searchTodos(query: string, limit: number, signal?: AbortSignal): Promise<Todo[]> {
  const res = await api<{ todos?: Todo[] }>(`/todos?q=${enc(query)}&limit=${limit}`, { signal });
  return (res.todos ?? []).map((row) => {
    if (row.manager) noteItemManager(`/todos/${enc(row.id)}`, row.manager);
    return { ...row, light: true };
  });
}
