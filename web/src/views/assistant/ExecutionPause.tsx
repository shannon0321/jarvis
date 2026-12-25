import { useState } from "react";
import { t } from "../../i18n";
import { api } from "../../lib/api";
import { ownerHeaders } from "../../lib/manager-choice";
import type { Todo } from "../../lib/todos";
import type { ExecutionPause } from "../../lib/types";
import { Button, toast } from "../../ui/atoms";

function PauseActions({ todo, pause }: { todo: Todo; pause: ExecutionPause }) {
  const [busy, setBusy] = useState(false);
  const resume = async (raise: boolean) => {
    setBusy(true);
    try {
      await api(`/todos/${encodeURIComponent(todo.id)}/execution/resume`, {
        method: "POST", headers: ownerHeaders(todo.manager),
        json: { machine_id: pause.machine_id, session_id: pause.session_id, at: pause.at, raise },
      });
    } catch {
      toast(t("assistant-tasks.execution_error"));
    } finally {
      setBusy(false);
    }
  };
  return <div className="flex flex-wrap items-center gap-2 px-3 py-2" data-execution-pause={pause.session_id}>
    <span className="flex-1 text-label text-ink-2">{t("assistant-tasks.execution_pause", { count: pause.count })}</span>
    <Button size="sm" disabled={busy} onClick={() => void resume(false)}>{t("assistant-tasks.execution_resume")}</Button>
    {pause.limit < 64 && <Button size="sm" disabled={busy} onClick={() => void resume(true)}>{t("assistant-tasks.execution_raise")}</Button>}
  </div>;
}

export function TaskExecutionPause({ todo }: { todo: Todo }) {
  if (todo.done_at) return null;
  return todo.supervision?.execution_pauses?.map((pause) => (
    <PauseActions key={`${pause.machine_id}/${pause.session_id}/${pause.at}`} todo={todo} pause={pause} />
  )) ?? null;
}
