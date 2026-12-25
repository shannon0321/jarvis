import { t } from "../i18n";
import { stateName } from "./state-labels";
import { api, enc } from "./api";
import { itemHeaders, stampedHeaders } from "./manager-choice";
import type { Todo } from "./todos";

export function todoActionLabel(reason: string): string {
  switch (reason) {
    case "unassigned": return t("todo-actions.unassigned");
    case "orphaned": return stateName("follow_up");
    default: return t("todo-actions.owner_answer");
  }
}

export function readTodoAction(todo: Todo): Promise<{ todo: Todo }> {
  return api(`/todos/${enc(todo.id)}`, { headers: itemHeaders(todo.manager) });
}

export function submitTodoAnswer(todo: Todo, round: string, answer: { answers: Record<string, string> } | { option: string }) {
  return api<{ ok: boolean; answer_status?: Todo["answer_status"]; delivered?: string }>(`/todos/${enc(todo.id)}/accept`, {
    method: "POST", headers: itemHeaders(todo.manager), json: { asked_at: round, ...answer },
  });
}

/** Starts the Agent of a to-do that did not start once more, as it was asked for. */
export async function retryTodo(todo: Todo): Promise<Todo> {
  const result = await api<{ todo: Todo }>(`/todos/${enc(todo.id)}/retry`, { method: "POST", headers: itemHeaders(todo.manager) });
  return { ...result.todo, manager: todo.manager, view: result.todo.view, start_error: result.todo.start_error };
}

/** The owner saw the to-do since it closed: it is no longer a new result, and a brief asks about it no more. */
export function seeTodo(todo: Todo) {
  return api<{ todo: Todo }>(`/todos/${enc(todo.id)}/seen`, { method: "PUT", headers: itemHeaders(todo.manager) });
}

/** The manager can also offer plain completion on an orphaned or dispatched task. */
export function personalTodoRevision(todo: Todo): string | undefined {
  const attention = todo.view?.attention;
  if (!isPersonalTodo(todo) || attention?.reason !== "unassigned") return;
  if (attention.state === "actionable" && todo.view?.actions?.some((a) => a.kind === "complete_plain_todo")) {
    return attention.revision;
  }
}

export function completePersonalTodo(todo: Todo, revision: string) {
  return api<{ todo: Todo }>(`/todos/${enc(todo.id)}`, {
    method: "PATCH", headers: stampedHeaders(todo.manager), json: { done: true, expected_updated_at: revision },
  });
}

/** The owner's own to-do, as the manager reads it (projection actor.go `personal`): nobody dispatched, planned or
 *  supervises it, no Agent is linked to it, and it is no concern, no question and no inbox item. */
export function isPersonalTodo(todo: Todo): boolean {
  return !todo.origin && !todo.plan_id && !todo.supervision && !todo.supervisor_pending && !todo.ask && !todo.inbox_item && !todo.brief && !todo.responsible
    && todo.kind !== "concern" && !(todo.agents ?? []).some((a) => !a.dismissed_at);
}

export function personalReminderDue(todo: Todo, now: number): boolean {
  return Date.parse(todo.remind_at ?? "") <= now;
}

export async function setPersonalReminder(todo: Todo, remindAt: string | null): Promise<Todo> {
  const result = await api<{ todo: Todo }>(`/todos/${enc(todo.id)}`, {
    method: "PATCH", headers: stampedHeaders(todo.manager), json: { remind_at: remindAt },
  });
  const confirmed = { ...todo, ...result.todo, remind_at: result.todo.remind_at ?? null, manager: todo.manager };
  const view = result.todo.view ?? todo.view;
  const attention = view?.attention;
  // PATCH returns the stored row. A reminder edit can advance the revision of an already offered completion.
  // Keep the permission and rebind its version only while the confirmed row is still an open personal to-do.
  if (!result.todo.view && view && attention && personalTodoRevision(todo) && !confirmed.done_at && isPersonalTodo(confirmed)) {
    return { ...confirmed, view: { ...view, attention: { ...attention, revision: confirmed.updated_at } } };
  }
  return { ...confirmed, view };
}

export type PersonalTodoAction = "complete" | "reopen" | "edit";

/** What a personal to-do's page offers, in order: Complete while it is open, Reopen once it is closed, and Edit. None
 *  for any other to-do (its Agents and supervisor close it), nor where the manager says this device only reads it. */
export function personalTodoActions(todo: Todo): PersonalTodoAction[] {
  if (!isPersonalTodo(todo) || todo.view?.attention?.reason_code === "read_only") return [];
  return [todo.done_at ? "reopen" : "complete", "edit"];
}

/** Closes or reopens a personal to-do through its PATCH. A completion the manager offers is checked against the
 *  revision the page shows (completePersonalTodo); the reply's row has no view, so the old one is dropped. */
export async function setPersonalTodoDone(todo: Todo, done: boolean): Promise<Todo> {
  const revision = done ? personalTodoRevision(todo) : undefined;
  const result = revision ? await completePersonalTodo(todo, revision)
    : await api<{ todo: Todo }>(`/todos/${enc(todo.id)}`, { method: "PATCH", headers: itemHeaders(todo.manager), json: { done } });
  return { ...result.todo, manager: todo.manager, view: undefined };
}

/** Saves a personal to-do's title and notes through its PATCH, keeping the view the page has until its next row. */
export async function editPersonalTodo(todo: Todo, edit: { title: string; notes: string }): Promise<Todo> {
  const result = await api<{ todo: Todo }>(`/todos/${enc(todo.id)}`, { method: "PATCH", headers: itemHeaders(todo.manager), json: edit });
  return { ...result.todo, manager: todo.manager, view: todo.view };
}

export function deletePersonalTodo(todo: Todo) {
  return api<{ ok: true }>(`/todos/${enc(todo.id)}`, { method: "DELETE", headers: stampedHeaders(todo.manager) });
}
