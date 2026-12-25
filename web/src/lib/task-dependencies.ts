import { t } from "../i18n";
import type { TodoDependency } from "./todo-view-wire";
import { isCancelled, type Todo } from "./todos";

export function waitingOn(todo: Todo, tasks?: ReadonlyMap<string, Todo>): readonly TodoDependency[] {
  if (todo.view?.waiting_on) return todo.view.waiting_on;
  return (todo.prerequisite_blockers ?? []).map((id) => {
    const prerequisite = tasks?.get(id);
    const parent = prerequisite?.part_of;
    return {
      id,
      title: prerequisite?.title ?? t("assistant-tasks.task_fallback"),
      parent: parent && parent !== todo.part_of ? tasks?.get(parent)?.title : undefined,
      ended: prerequisite && isCancelled(prerequisite),
    };
  });
}

export const dependencyName = (dependency: TodoDependency) =>
  dependency.parent ? t("cockpit.subtask_path", { parent: dependency.parent, title: dependency.title }) : dependency.title;

export function waitingLine(waiting: readonly TodoDependency[]): string {
  const first = waiting.find((link) => link.ended) ?? waiting[0];
  if (!first) return "";
  const title = dependencyName(first);
  const count = waiting.length;
  if (first.ended) return t("cockpit.prerequisite_ended", { title });
  return count === 1 ? t("cockpit.prerequisite", { title }) : t("cockpit.prerequisites", { title, count });
}
