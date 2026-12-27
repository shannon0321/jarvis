// Where a piece of work stands, in one small drawing: a row of the right column and its page, an Agent on it, and the lines of the chat that
// name it, with their hover card. Its word and its line come from the same place (lib/mission.ts taskLook).
import { t } from "../i18n";
import type { AgentWorkMark } from "../lib/agent-look";
import type { TaskState } from "../lib/mission";
import { stateName } from "../lib/state-labels";
import { Spinner } from "./atoms";
import { Icon, type IconName } from "./icons";
import { StateGlyph } from "./icons/StateGlyph";
import "./work-mark.css";

export type MarkState = TaskState | AgentWorkMark | "reminder";

/** Rows, folded dots and references to the same work share one spoken label. */
export function workMarkLabel(state: TaskState | AgentWorkMark): string {
  if (state === "done") return t("cockpit.finished");
  if (state === "undone") return t("lib-todos.review_cancelled");
  if (state === "agent") return t("cockpit.turn_finished");
  const names = { needs: "needs_you", failed: "failed", live: "working", handed: "working", waits: "waiting", away: "offline", not_started: "not_started", unknown: "unknown" } as const;
  return stateName(names[state]);
}

const ICONS: Readonly<Partial<Record<MarkState, readonly [IconName, string]>>> = {
  waits: ["clock", "text-status-waiting"], reminder: ["clock", "text-ink-3"],
  done: ["check", "text-green"], undone: ["minus", "text-ink-3"], failed: ["alertCircle", "text-red"],
};

/** The mark before a line; work that goes on turns as it does in the sidebar and the chat, and what waits has a clock that stands still.
 *  `inline`: among words, at their size. `calm`: in a list all marks stand still. */
export function Mark({ state, inline, calm }: { state: MarkState; inline?: boolean; calm?: boolean }) {
  const [icon, tone] = ICONS[state] ?? [];
  return (
    <span aria-hidden data-mark={state} data-flip-mark="" data-inline={inline || undefined} className="ck-mark-cell">
      {state === "live" && !calm ? <Spinner size={inline ? 10 : 12} className="text-status-working" />
        : state === "unknown" ? <StateGlyph state="next" size={inline ? 11 : 13} />
          : icon ? <Icon name={icon} size={!inline ? 13 : icon === "clock" ? 11 : 12} className={tone} /> : <span className="ck-dot" data-s={state} />}
    </span>
  );
}
