import { useState } from "react";
import { t } from "../../i18n";
import { credentialOwner, errorText } from "../../lib/api";
import { putTodo, refreshTodos, removeTodo } from "../../lib/store";
import { completePersonalTodo, deletePersonalTodo, personalTodoRevision, readTodoAction } from "../../lib/todo-actions";
import type { Todo } from "../../lib/todos";
import { Button, Dialog, toast } from "../../ui/atoms";

export function PersonalTodoDialog({ open, onClose, todo, revision, dismiss }: {
  open: boolean; onClose: () => void; todo: Todo; revision: string; dismiss: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const confirm = async () => {
    const owner = credentialOwner();
    setBusy(true);
    try {
      if (dismiss) {
        // DELETE has no revision precondition. Check that the item is still the one the owner confirmed.
        const current = await readTodoAction(todo);
        if (credentialOwner() !== owner) return;
        if (personalTodoRevision(current.todo) !== revision) throw new Error(t("assistant-tasks.personal_changed"));
        await deletePersonalTodo(todo);
        if (credentialOwner() === owner) removeTodo(todo);
      } else {
        const result = await completePersonalTodo(todo, revision);
        // PATCH returns the row without its view. Drop the old next_actor until its next row.
        if (credentialOwner() === owner) putTodo({ ...result.todo, manager: todo.manager, view: undefined });
      }
    } catch (err) {
      if (credentialOwner() === owner) toast(errorText(err), "error");
    } finally {
      setBusy(false);
      onClose();
    }
    if (credentialOwner() !== owner) return;
    void refreshTodos();
  };
  return <Dialog open={open} onClose={() => { if (!busy) onClose(); }}
    title={dismiss ? t("assistant-tasks.personal_delete") : t("assistant-tasks.personal_complete")}
    footer={<>
      <Button disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
      <Button tone={dismiss ? "danger" : "primary"} busy={busy} onClick={() => void confirm()}>
        {dismiss ? t("assistant-tasks.personal_delete") : t("assistant-tasks.personal_complete")}
      </Button>
    </>}>
    <p className="text-sm text-ink-2 [overflow-wrap:anywhere]">
      {dismiss ? t("assistant-tasks.personal_delete_confirm", { title: todo.title }) : t("assistant-tasks.personal_complete_confirm", { title: todo.title })}
    </p>
  </Dialog>;
}
