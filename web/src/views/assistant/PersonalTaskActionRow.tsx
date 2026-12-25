import { useState } from "react";
import { t } from "../../i18n";
import { openTask } from "../../lib/handoff";
import type { Todo } from "../../lib/todos";
import { Button } from "../../ui/atoms";
import { lazyDialog } from "../../ui/LazyOverlay";
import { CardFrame } from "../../ui/CardFrame";
import { ReminderActions } from "../cockpit/Reminders";

const PersonalTodoDialog = lazyDialog(() => import("./PersonalTodoDialog").then((m) => m.PersonalTodoDialog));

/** A reminder that is due, as a question: what it is about, and in one row what can be done with it. */
export default function PersonalTaskActionRow({ todo, revision, rowKey }: {
  todo: Todo; revision: string; rowKey?: string;
}) {
  const [action, setAction] = useState<"complete" | "dismiss">();
  return <CardFrame
    kind="ask"
    data={{ "data-needs-row": rowKey, "data-owner-task-action": todo.id }}
    title={<button type="button" onClick={() => openTask(todo.id)} className="text-left decoration-line-strong underline-offset-3 hover:underline">{todo.title}</button>}
    actionsClassName="justify-start"
    actions={<>
      <Button size="sm" onClick={() => setAction("complete")}>{t("assistant-tasks.personal_complete")}</Button>
      <ReminderActions todo={todo} canComplete={false} />
      <Button tone="quiet" size="sm" onClick={() => setAction("dismiss")}>{t("assistant-tasks.personal_dismiss")}</Button>
      <PersonalTodoDialog open={!!action} onClose={() => setAction(undefined)} todo={todo} revision={revision} dismiss={action === "dismiss"} />
    </>}
  />;
}
