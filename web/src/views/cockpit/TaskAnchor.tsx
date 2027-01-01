// A task named in the conversation. The line keeps being what it was and does what it did (a work group's heading, a
// supervisor's report); this ties it to the task: it lights up with the task's row, both ways.
import { useLayoutEffect, useMemo, useState } from "react";
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { useFeed } from "../../lib/feed";
import { clock } from "../../lib/format";
import { openTask } from "../../lib/handoff";
import { litBy, useIsLit, useLit } from "../../lib/lit";
import { machineWithHub } from "../../lib/mesh";
import type { DispatchedTask } from "../../lib/work-groups";
import { useStore } from "../../lib/store";
import { ownerAgent } from "../../lib/todo-members";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import "./cockpit.css";
import { useMissionPart, useTaskState } from "./mission-context";
import { Mark } from "./Row";

/** What an element that names this task carries. `verb` and `at` are what the edge tag says when it is out of sight. */
export function useTaskAnchor(id: string | undefined, verb: string, at?: string, linked: readonly string[] = []) {
  const ids = id ? [id, ...linked] : [];
  const lit = useIsLit(ids);
  const state = useTaskState(id);
  if (!id) return {};
  return { "data-task-anchor": id, "data-task-children": linked.length ? linked.join(" ") : undefined, "data-anchor-verb": verb, "data-anchor-at": at, "data-lit": lit ? state === "needs" ? "needs" : "work" : undefined, ...litBy(ids, "chat") };
}

/** Where the task stands now, beside the words that named it. `always`: also of a task no longer listed, that nobody knows. */
export function TaskMark({ id, always }: { id: string; always?: boolean }) {
  const state = useTaskState(id) ?? (always ? "unknown" : undefined);
  return state && <Mark state={state} task={id} inline />;
}

interface DispatchAnchor {
  id: string;
  name?: string;
  verb: string;
  linked?: string[];
  /** The plan that handed it out. */
  plan?: string;
}

/** A plan receipt names the tasks it created. Group only when those IDs share a parent in the task projection. */
export function useDispatchAnchors(dispatched: readonly DispatchedTask[]): DispatchAnchor[] {
  // these tasks and what they are part of, and nothing else: an Agent at work moves the mission with every step it takes
  const named = useMissionPart(({ tasks }) => dispatched.flatMap(({ id }) => {
    const task = tasks.get(id)?.todo;
    return [task, tasks.get(task?.part_of ?? "")?.todo];
  }));
  return useMemo(() => {
    const tasks = new Map(named.flatMap((task) => task ? [[task.id, task] as const] : []));
    const byPlan = new Map<string, DispatchAnchor>();
    const anchors: DispatchAnchor[] = [];
    for (const dispatch of dispatched) {
      const task = tasks.get(dispatch.id);
      const parent = task?.part_of && tasks.get(task.part_of);
      const verb = t("cockpit.anchor_dispatch");
      if (parent && dispatch.plan) {
        const key = JSON.stringify([dispatch.plan, parent.id]);
        const prior = byPlan.get(key);
        if (prior) {
          prior.linked!.push(dispatch.id);
          prior.name = t("cockpit.anchor_subtasks", { title: parent.title, count: prior.linked!.length });
          prior.id = parent.id;
        } else {
          const first = { id: dispatch.id, verb, name: dispatch.title, linked: [dispatch.id], plan: dispatch.plan };
          byPlan.set(key, first);
          anchors.push(first);
        }
      } else if (parent && task) {
        anchors.push({ id: dispatch.id, verb: t("cockpit.anchor_added"), name: t("cockpit.subtask_path", { parent: parent.title, title: task.title }), plan: dispatch.plan });
      } else {
        anchors.push({ id: dispatch.id, verb, name: dispatch.title, plan: dispatch.plan });
      }
    }
    return anchors.map((anchor) => {
      if (anchor.linked?.length !== 1) return anchor;
      const task = tasks.get(anchor.id);
      const parent = task?.part_of && tasks.get(task.part_of);
      return task && parent ? { id: anchor.id, verb: t("cockpit.anchor_added"), name: t("cockpit.subtask_path", { parent: parent.title, title: task.title }), plan: anchor.plan } : anchor;
    });
  }, [dispatched, named]);
}

/** One of several tasks a turn handed out, on a line of its own: its mark and its words stand under those of the line above it
 *  (views/chat/WorkGroup.tsx). At its end, where it runs, and why on a new Agent when another could have gone on. */
export function TaskAnchorLine({ id, name, verb, linked, plan, at }: DispatchAnchor & { at?: string }) {
  const todo = useMissionPart(({ tasks }) => tasks.get(id)?.todo);
  const agent = todo && ownerAgent(todo);
  const where = useStore((s) => agent ? machineWithHub(agent.machine_id, s.machines) : "");
  const reason = useFeed((s) => s.plans[plan ?? ""]?.tasks.find((task) => task.todo_id === id || task.reuse_todo === id)?.new_agent);
  const why = reason && t("assistant-tasks.new_agent_why", { why: reason });
  const anchor = useTaskAnchor(id, verb, at, linked);
  const title = name ?? todo?.title ?? t("assistant-tasks.task_fallback");
  return (
    <button type="button" {...anchor} onClick={() => openTask(id)} className="touch-hit flex h-9 w-full min-w-0 items-center gap-2 px-2 text-left text-meta text-ink-3 focus-ring-inset hover:bg-hover">
      <span className="flex w-4 shrink-0 justify-center"><TaskMark id={id} /></span>
      <span className="shrink-0">{verb}</span>
      <span lang={hanLang(title)} className="min-w-0 truncate font-medium text-accent-ink">{title}</span>
      <span data-task-anchor-end title={why} className="ml-auto max-w-[35%] shrink-0 truncate text-label max-sm:hidden">{[why, where].filter(Boolean).join(" · ")}</span>
      <Icon name="chevronRight" size={13} className="shrink-0" />
    </button>
  );
}

function taskAnchorMatches(anchor: HTMLElement, id: string): boolean {
  return anchor.dataset.taskAnchor === id || Boolean(anchor.dataset.taskChildren?.split(" ").includes(id));
}

/** While the pointer is on a task elsewhere and the line that names it is scrolled away: which way it is, and when it was
 *  said. Pointing never moves the page. */
export function AnchorEdge({ scroller }: { scroller: HTMLElement | null }) {
  const lit = useLit();
  const [tag, setTag] = useState<{ above: boolean; text: string } | null>(null);
  const ids = lit?.from !== "chat" ? lit?.ids : undefined;
  useLayoutEffect(() => {
    const anchors = ids && scroller ? [...scroller.querySelectorAll<HTMLElement>("[data-task-anchor]")].filter((el) =>
      ids.some((id) => taskAnchorMatches(el, id))) : [];
    const last = anchors.at(-1);
    if (!last || !scroller) return setTag(null);
    const box = scroller.getBoundingClientRect();
    const seen = anchors.some((el) => { const r = el.getBoundingClientRect(); return r.bottom > box.top + 12 && r.top < box.bottom - 12; });
    if (seen) return setTag(null);
    const above = last.getBoundingClientRect().top < box.top;
    setTag({ above, text: [last.dataset.anchorAt && clock(last.dataset.anchorAt), last.dataset.anchorVerb].filter(Boolean).join(" ") });
  }, [ids, scroller]);
  if (!tag) return null;
  return (
    <div aria-hidden data-anchor-edge={tag.above ? "above" : "below"} className={cx("ck-glass motion-arrive pointer-events-none absolute left-1/2 z-10 -translate-x-1/2 rounded-full px-3 text-label leading-6.5 whitespace-nowrap text-ink-2 shadow-card", tag.above ? "top-3" : "bottom-3")}>
      {tag.above ? "↑" : "↓"} {tag.text}
    </div>
  );
}
