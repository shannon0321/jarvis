// Where a piece of work stands, in one small drawing: a row of the right column and its page, an Agent on it, and the lines of the chat that
// name it, with their hover card. Its word and its line come from the same place (lib/mission.ts taskLook).
import { t } from "../i18n";
import type { AgentWorkMark } from "../lib/agent-look";
import { useMissionPart } from "../lib/mission-store";
import { taskResult, useTaskUnread } from "../lib/task-seen";
import type { TaskState } from "../lib/mission";
import { stateName } from "../lib/state-labels";
import { StatusMark } from "./StatusMark";
import { Spinner } from "./atoms";
import { Icon, type IconName } from "./icons";
import { StateGlyph } from "./icons/StateGlyph";
import "./work-mark.css";

export type MarkState = TaskState | AgentWorkMark | "unread" | "reminder";

/** Rows, folded dots and references to the same work share one spoken label. */
export function workMarkLabel(state: TaskState | AgentWorkMark | "unread"): string {
  if (state === "unread") return stateName("unread");
  if (state === "done") return t("cockpit.finished");
  if (state === "undone") return t("lib-todos.review_cancelled");
  if (state === "agent") return t("cockpit.turn_finished");
  const names = { needs: "needs_you", failed: "failed", live: "working", handed: "working", waits: "waiting", away: "offline", not_started: "not_started", unknown: "unknown" } as const;
  return stateName(names[state]);
}

const ICONS: Readonly<Partial<Record<MarkState, readonly [IconName, string]>>> = {
  waits: ["clock", "text-status-waiting"], reminder: ["clock", "text-ink-3"],
  undone: ["minus", "text-ink-3"], failed: ["alertCircle", "text-red"],
};

function TaskUnread({ id, inline }: { id: string; inline?: boolean }) {
  const todo = useMissionPart(({ tasks }) => tasks.get(id)?.todo);
  return useTaskUnread(taskResult(todo)) ? <StatusMark state="unread" size={inline ? "sm" : "md"} /> : null;
}

/** The mark before a line; work that goes on turns as it does in the sidebar and the chat, and what waits has a clock that stands still.
 *  `inline`: among words, at their size. `calm`: in a list all marks stand still. */
export function Mark({ state, task, inline, calm }: { state: MarkState; task?: string; inline?: boolean; calm?: boolean }) {
  if (state === "done" || state === "agent" || state === "unread") {
    return <span data-mark={state} data-flip-mark="" data-inline={inline || undefined} className="ck-mark-cell">
      {state === "done" && task && <TaskUnread id={task} inline={inline} />}
      {state === "unread" && <StatusMark state="unread" size={inline ? "sm" : "md"} />}
    </span>;
  }
  const [icon, tone] = ICONS[state] ?? [];
  return (
    <span aria-hidden data-mark={state} data-flip-mark="" data-inline={inline || undefined} className="ck-mark-cell">
      {state === "live" && !calm ? <Spinner size={inline ? 10 : 12} className="text-status-working" />
        : state === "unknown" ? <StateGlyph state="next" size={inline ? 11 : 13} />
          : icon ? <Icon name={icon} size={!inline ? 13 : icon === "clock" ? 11 : 12} className={tone} /> : <span className="ck-dot" data-s={state} />}
    </span>
  );
}
