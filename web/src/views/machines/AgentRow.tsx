// An Agent's row in a list of a computer's or a project's Agents: its state, title and tab, and why it stopped if it did. It opens its chat.
import { useHerdrTabName } from "../../lib/agents-display";
import { sessionTitle, stateOf } from "../../lib/format";
import { agentMeta } from "../../lib/machine-detail";
import { href, onLinkClick } from "../../lib/router";
import { rowReason } from "../../lib/row-line";
import { endedTaskDone, markSessionAlertViewed, sessionAbnormallyEnded } from "../../lib/session-list-state";
import { useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { EndedMark, StatusMark } from "../../ui/StatusMark";
import { Icon } from "../../ui/icons";
import { useInterruptedLabel, useSessionAlertState } from "../SidebarSessionStatus";

export function AgentRow({ s }: { s: Session }) {
  const st = stateOf(s);
  const alert = useSessionAlertState(s);
  const demoted = st !== "needs_you" && alert === "interrupted";
  const taskDone = useStore((store) => st !== "needs_you" && alert === "alert" && endedTaskDone(s, store.todos));
  const interruptedLabel = useInterruptedLabel(s, demoted);
  const to = { name: "session" as const, mid: s.machine_id, sid: s.session_id };
  const meta = agentMeta(s);
  const why = rowReason(s) || interruptedLabel;
  const markState = demoted && st === "unread" ? "idle" : st;
  return (
    <a href={href(to)} onClick={(e) => { if (sessionAbnormallyEnded(s)) markSessionAlertViewed(s); onLinkClick(e, to); }} className="flex items-center gap-3 px-4 py-2.5 transition-colors hover:bg-hover">
      <span className="flex size-4 shrink-0 items-center justify-center">
        {st !== "needs_you" && alert === "alert" ? <EndedMark taskDone={taskDone} /> : <StatusMark state={markState} />}
      </span>
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-baseline gap-2">
          <span className="truncate text-[13px] font-medium text-ink">{sessionTitle(s, useHerdrTabName())}</span>
          {meta && <span className="hidden shrink-0 font-mono text-[11px] text-ink-3 sm:inline">{meta}</span>}
        </span>
        {(why || meta) && (
          <span data-row-reason={why ? "" : undefined} className={cx("mt-0.5 block truncate text-[12px] text-ink-3", !why && "sm:hidden")}>
            {meta && <span className="font-mono text-[11px] sm:hidden">{meta}{why ? " · " : ""}</span>}
            {why}
          </span>
        )}
      </span>
      <Icon name="chevronRight" size={13} className="shrink-0 text-ink-3" />
    </a>
  );
}
