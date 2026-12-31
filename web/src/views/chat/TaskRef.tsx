import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { openTask } from "../../lib/handoff";
import { Icon } from "../../ui/icons";
import { useMissionPart } from "../cockpit/mission-context";
import { TaskMark, useTaskAnchor } from "../cockpit/TaskAnchor";

/** A message's address: the task it is about, as that stands now. `short`: the message before it already names the
 *  task, so only its mark is left. `still`: in the box the message is typed in, where it opens nothing. */
export function TaskRef({ id, title, at, short, still }: { id: string; title?: string; at?: string; short?: boolean; still?: boolean }) {
  const todo = useMissionPart(({ tasks }) => tasks.get(id)?.todo);
  const parent = useMissionPart(({ tasks }) => todo?.part_of ? tasks.get(todo.part_of)?.title : undefined);
  const name = todo?.title ?? title ?? t("assistant-tasks.task_fallback");
  const full = parent ? t("cockpit.subtask_path", { parent, title: name }) : name;
  const anchor = useTaskAnchor(still ? undefined : id, t("cockpit.anchor_said"), at);
  const words = <>
    <TaskMark id={id} always />
    {!short && parent && <><span lang={hanLang(parent)} className="ck-ref-parent">{parent}</span><span aria-hidden>›</span></>}
    {!short && <span lang={hanLang(name)} className={still ? "min-w-0 truncate" : "min-w-0 truncate text-accent-ink"}>{name}</span>}
  </>;
  if (still) return <div className="ck-ref" data-task-ref={id}>{words}</div>;
  return (
    <button type="button" {...anchor} data-task-ref={id} data-short={short || undefined} title={full} onClick={() => openTask(id)}
      aria-label={t("cockpit.about_task", { title: full })} className="ck-ref touch-hit">
      {words}
      {!short && <Icon name="chevronRight" size={11} className="ck-ref-go" />}
    </button>
  );
}
