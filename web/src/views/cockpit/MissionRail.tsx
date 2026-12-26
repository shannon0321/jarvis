// The rail beside the chat: work in progress, what waits, what today finished, and reminders. Tasks alone: an Agent that has none is
// in the left column (the owner's ask, 2026-12-25). A task that waits for the owner says so in its own row, which no fold hides; the
// question itself stands over the message box (DecisionDock.tsx). It adds no rules: zones and counts are the mission's.
import { useEffect, type KeyboardEvent } from "react";
import { t } from "../../i18n";
import { focusComposer } from "../../lib/card-keys";
import { useCockpit } from "../../lib/cockpit";
import { useDecisions } from "../../lib/decisions";
import { useShownManager } from "../../lib/manager-choice";
import { waitsForOwner, type MissionRow } from "../../lib/mission";
import { composing } from "../../lib/send-history";
import { EDITABLE } from "../../lib/shortcuts";
import { stateName } from "../../lib/state-labels";
import { refreshTodos, useStore } from "../../lib/store";
import { Button, cx, Loading } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { PageHead } from "../../ui/PageHead";
import { useShownOffline } from "../ManagerParts";
import "./cockpit.css";
import { AgentLiveStrip } from "./AgentLiveStrip";
import { DrawnTick, Glide } from "./Glide";
import { useMission, useRailClock } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { tookWord } from "./rail-rows";
import { ReminderRow } from "./Reminders";
import { Zone } from "./Row";
import { TaskRow } from "./TaskRow";

/** How far down a zone the last task that waits for the owner stands: a fold begins below it. */
const pinned = (rows: readonly MissionRow[]) => rows.findLastIndex(waitsForOwner) + 1;

export function MissionRail({ agent, className }: { agent?: AgentRef; className?: string }) {
  const mission = useMission();
  const { fresh, active, waiting, reminders, done } = mission;
  const { whole } = useCockpit();
  const error = useStore((s) => s.todosError);
  const decisions = useDecisions(useShownManager());
  const now = useRailClock();

  // what is listed: a time that ticks or an Agent's next step moves nothing
  const order = [...[fresh, active, waiting, done, reminders].map((rows) => rows.map(({ id }) => id)), whole, Boolean(agent)].join("|");
  // a failed read or an offline assistant leaves an empty list that says nothing about the work
  const offline = useShownOffline();
  // what has just finished stands at the head of what is in progress for a moment
  const listed = [...fresh, ...active];
  const line = (row: MissionRow) => <li key={row.id} data-flip={row.id}>
    <TaskRow row={row} now={now} agent={agent} end={row.added ? t("cockpit.added_subtasks", { count: row.added }) : undefined} />
  </li>;

  return (
    <aside data-mission-rail aria-label={t("cockpit.rail")} className={cx("min-h-0 min-w-0 flex-col", className)}>
      <PageHead><h2 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("cockpit.palette_tasks")}</h2></PageHead>
      <Glide order={order} className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        <div data-rail-scroll className="min-h-0 flex-1 scroll-p-ring overflow-x-clip overflow-y-auto overscroll-contain scrollbar-none">
          <AgentLiveStrip agent={agent} />
          <div className="px-2 pt-2 pb-6">
          <Zone id="active" title={t("cockpit.zone_active")} rows={listed} pinnedCount={pinned(listed)} ground
            render={(row) => fresh.includes(row) ? <FreshRow key={row.id} row={row} now={now} hold={mission.hold} /> : line(row)} />
          {!mission.loaded && !error && <Loading />}
          {decisions.error && <ErrorNotice message={decisions.error} actions={<Button size="sm" onClick={decisions.load}>{t("app.retry")}</Button>} />}
          {error && <ErrorNotice message={error} actions={<Button size="sm" onClick={() => void refreshTodos()}>{t("app.retry")}</Button>} />}
          {!listed.length && (offline || mission.known) && <p className="px-2.5 py-1 text-meta text-ink-3">{offline ? offline.title : t("cockpit.nothing_running")}</p>}
          <Zone id="waiting" title={stateName("waiting")} rows={waiting} render={line} />
          <Zone id="done" title={t("cockpit.done_today")} rows={done} pinnedCount={pinned(done)} home render={line} />
          <Zone id="reminders" title={t("cockpit.reminders")} rows={reminders} pinnedCount={pinned(reminders)} render={(row) => row.todo && <ReminderRow key={row.id} todo={row.todo} due={row.asking} />} />
          </div>
        </div>
      </Glide>
    </aside>
  );
}

function FreshRow({ row, now, hold }: { row: MissionRow; now: number; hold: (on: boolean) => void }) {
  useEffect(() => () => hold(false), [hold]);
  return (
    <li data-flip={`fresh:${row.id}`} onPointerEnter={() => hold(true)} onPointerLeave={() => hold(false)}>
      <TaskRow row={row} now={now} mark={<span className="ck-mark-cell"><DrawnTick /></span>} end={tookWord(row)} />
    </li>
  );
}

/** Esc in the rail with nothing over it: back to the message box. */
export function leaveRail(e: KeyboardEvent) {
  if (e.key !== "Escape" || e.defaultPrevented || composing(e.nativeEvent)) return;
  if ((e.target as HTMLElement).closest(EDITABLE)) return;
  e.stopPropagation();
  focusComposer();
}
