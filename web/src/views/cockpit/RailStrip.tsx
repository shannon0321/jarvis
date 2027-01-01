// The rail as the page's header has it: the button that folds it, and the one line it folds to: the task at hand and its state.
// It reads the same mission as the rail, so nothing here counts for itself.
import { useContext } from "react";
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { partsOf } from "../../lib/baton";
import { shownQuestion, useCockpit } from "../../lib/cockpit";
import { useAway } from "../../lib/decision-echo";
import { useColumn } from "../../lib/entry";
import { needAt, type MissionRow } from "../../lib/mission";
import { chordKeys } from "../../lib/shortcuts";
import { cx } from "../../ui/atoms";
import { Icon, NavIcon } from "../../ui/icons";
import { PageBar, usePhonePage } from "../../ui/PageHead";
import "./cockpit.css";
import { useLookOf, useMission } from "./mission-context";
import { useRailControls } from "./rail-context";
import { Mark } from "./Row";

/** Folds the rail and opens it again, at the end of a conversation's header; on a phone only of Main's. */
export function RailToggle() {
  const { shown, stands, floating, toggle } = useRailControls();
  const page = usePhonePage();
  if (!shown || page?.under) return null;
  const open = stands || floating;
  const label = t(page ? "cockpit.palette_tasks" : open ? "cockpit.rail_fold" : "cockpit.rail_unfold");
  return (
    <button type="button" data-rail-toggle aria-expanded={open} aria-label={label} title={`${label}  ${chordKeys("rail")}`} onClick={toggle}
      className={cx("touch-hit flex size-7 shrink-0 items-center justify-center rounded-control transition-colors duration-(--dur-touch) hover:bg-hover hover:text-ink", floating ? "bg-hover text-ink" : "text-ink-3")}>
      {page ? <Icon name="todo" size={17} /> : <NavIcon name="rail" />}
    </button>
  );
}

/** The folded rail, under the header. */
export function RailFold() {
  const { shown, stands, agent } = useRailControls();
  return shown && !stands && !agent ? <Strip /> : null;
}

/** One sentence, the task at hand, in a line of its own under the bar, so that what scrolls ends at an edge. It opens the rail, and it
 *  is out of sight while that stands over it; with no work there is no strip, nor where the bar says that very name, nor on a phone
 *  where Back shows that very task. On Main it never says again what the question open over the message box says. */
function Strip() {
  const { fresh, active, waiting, tasks, needs, online } = useMission();
  const lookOf = useLookOf();
  const { floating, show } = useRailControls();
  const { task } = useColumn();
  const bar = useContext(PageBar);
  const { openNeed, trayFolded } = useCockpit();
  const away = useAway();

  // A question open in Main's tray already names its task.
  const asked = trayFolded ? [] : needs.filter(({ action }) => !away(action));
  const open = shownQuestion(asked, openNeed), others = asked.filter((need) => need !== open);
  const said = ({ id }: MissionRow) => Boolean(open?.todo && (id === open.todo.id || needAt(id, [open], tasks) && !needAt(id, others, tasks)));
  const row = [tasks.get(task?.id ?? ""), ...fresh, ...[...active].sort((a, b) => b.movedAt - a.movedAt), ...waiting].find((row): row is MissionRow => Boolean(row && !said(row)));
  if (!row || bar?.name === row.title.trim() || bar?.phone?.task === row.id) return null;
  const { word, state } = lookOf(row);
  // a goal that failed by its parts says how many did, as its page does, never the word of its own state
  const broken = state === "failed" && row.group ? partsOf(row, tasks, online).failed : 0;
  const says = broken ? t("cockpit.parts_failed", { count: broken }) : word;
  // Main's line names one of the tasks under way: how many others there are and, where the line says no failure, how many
  // failed, a goal's by its parts
  const more = active.length < 2 ? 0 : active.filter(({ id }) => id !== row.id).length;
  const lost = !more || state === "failed" ? 0
    : active.reduce((sum, one) => sum + ((one.group ? partsOf(one, tasks, online).failed : 0) || Number(lookOf(one).state === "failed")), 0);

  return (
    <div data-strip className={cx("flex h-8 shrink-0 border-b border-line/70 text-label text-ink-3 [@media(pointer:coarse)]:h-11", floating && "invisible")}>
      <button type="button" data-rail-strip data-strip-message aria-haspopup="dialog" onClick={show}
        className="flex min-w-0 flex-1 items-center gap-2 px-4 text-left transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover-2">
        <Mark state={state} task={row.id} />
        <span lang={hanLang(row.title)} className="min-w-0 truncate font-medium text-ink">{row.title}</span>
        {/* that it is under way its mark says, so only a screen reader hears it in words too */}
        {says && <span data-strip-state className={state === "live" ? "sr-only" : cx("shrink-0", state === "needs" && "font-medium text-attention")}>{says}</span>}
        {more > 0 && <span data-strip-more role="img" aria-label={t("cockpit.more_running", { count: more })} className="shrink-0 tabular-nums">+{more}</span>}
        {lost > 0 && <span data-strip-lost className="shrink-0 text-red">{t("cockpit.parts_failed", { count: lost })}</span>}
      </button>
    </div>
  );
}
