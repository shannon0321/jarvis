import { useId, useState } from "react";
import { t } from "../../i18n";
import { credentialOwner, errorText } from "../../lib/api";
import { putTodo, refreshTodos } from "../../lib/store";
import { editPersonalTodo, personalTodoActions, setPersonalTodoDone } from "../../lib/todo-actions";
import type { Todo } from "../../lib/todos";
import { Button } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { DetailSection } from "./TodoDetailSections";

/** An edit under way; `note` when it was opened to add one, so typing starts in the notes. */
export interface TodoDraft {
  id: string;
  title: string;
  notes: string;
  note?: boolean;
}

const field = "w-full rounded-control bg-inset px-3 py-2 text-sm leading-5 text-ink shadow-hairline focus-ring";

/**
 * A personal to-do's quick actions (personalTodoActions): Complete while it is open, Reopen once it is closed, and Edit
 * for its title and notes, each through the to-do's own PATCH. Nothing for a to-do its Agents or supervisor close.
 * `completeAbove`: the window has Complete over the details already (a reminder's own actions), so it is not said twice.
 */
export function TodoQuickActions({ todo, owner, completeAbove, draft, setDraft }: {
  todo: Todo;
  owner: string;
  completeAbove?: boolean;
  draft: TodoDraft | undefined;
  setDraft: (draft: TodoDraft | undefined) => void;
}) {
  const actions = personalTodoActions(todo);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const titleId = useId();
  const notesId = useId();
  if (!actions.length) return null;

  const run = async (write: () => Promise<Todo>) => {
    setBusy(true);
    setError("");
    try {
      const next = await write();
      if (credentialOwner() !== owner) return;
      putTodo(next);
      setDraft(undefined);
      void refreshTodos();
    } catch (err) {
      if (credentialOwner() === owner) setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  const title = draft?.title.trim() ?? "";

  return (
    <DetailSection title={t("todos.detail_actions")} testId="todo-section-actions">
      {draft ? (
        <form className="mt-2 flex flex-col gap-2 rounded-card bg-surface p-3 shadow-card" data-testid="todo-edit"
          onSubmit={(e) => {
            e.preventDefault();
            if (title && !busy) void run(() => editPersonalTodo(todo, { title, notes: draft.notes }));
          }}>
          <label htmlFor={titleId} className="text-label font-medium text-ink-2">{t("todos.edit_title")}</label>
          <input id={titleId} autoFocus={!draft.note} value={draft.title} maxLength={500} disabled={busy} className={field}
            onChange={(e) => setDraft({ ...draft, title: e.target.value })} />
          <label htmlFor={notesId} className="text-label font-medium text-ink-2">{t("todos.detail_notes")}</label>
          <textarea id={notesId} autoFocus={draft.note} rows={5} value={draft.notes} disabled={busy} className={field}
            onChange={(e) => setDraft({ ...draft, notes: e.target.value })} />
          <div className="flex justify-end gap-2">
            <Button disabled={busy} onClick={() => setDraft(undefined)}>{t("common.cancel")}</Button>
            <Button type="submit" tone="primary" busy={busy} disabled={!title}>{t("common.save")}</Button>
          </div>
        </form>
      ) : (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          {actions.includes("complete") && !completeAbove && <Button tone="primary" icon="check" busy={busy} testId="todo-action-complete"
            onClick={() => void run(() => setPersonalTodoDone(todo, true))}>{t("todos.action_complete")}</Button>}
          {actions.includes("reopen") && <Button icon="undo" busy={busy} testId="todo-action-reopen"
            onClick={() => void run(() => setPersonalTodoDone(todo, false))}>{t("todos.action_reopen")}</Button>}
          {actions.includes("edit") && <Button icon="pencil" disabled={busy} testId="todo-action-edit"
            onClick={() => setDraft({ id: todo.id, title: todo.title, notes: todo.notes ?? "" })}>{t("todos.action_edit")}</Button>}
        </div>
      )}
      {error && <Notice tone="danger" compact role="alert" className="mt-2" message={error} />}
    </DetailSection>
  );
}
