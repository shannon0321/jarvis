// The rail as the page's header has it: the button that folds it, and the one line it folds to: the task at hand and its state.
// It reads the same mission as the rail, so nothing here counts for itself.
import { useContext } from "react";
import { t } from "../../i18n";
import { useColumn } from "../../lib/entry";
import { taskWord } from "../../lib/mission";
import { chordKeys } from "../../lib/shortcuts";
import { cx } from "../../ui/atoms";
import { Icon, NavIcon } from "../../ui/icons";
import { PageBar, usePhonePage } from "../../ui/PageHead";
import "./cockpit.css";
import { useMission, useStateOf } from "./mission-context";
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
  const { shown, stands } = useRailControls();
  return shown && !stands ? <Strip /> : null;
}

/** One sentence, the task at hand, in a line of its own under the bar, so that what scrolls ends at an edge. It opens the rail, and it
 *  is out of sight while that stands over it; with no work there is no strip, nor where the bar says that very name, nor on a phone
 *  where Back shows that very task. */
function Strip() {
  const { fresh, active, outside, tasks } = useMission();
  const stateOf = useStateOf();
  const { floating, show } = useRailControls();
  const { task } = useColumn();
  const bar = useContext(PageBar);

  // the one the rail shows, a subtask too
  const row = tasks.get(task?.id ?? "") ?? fresh[0] ?? [...active].sort((a, b) => b.movedAt - a.movedAt)[0] ?? outside[0];
  if (!row || bar?.name === row.title.trim() || bar?.phone?.task === row.id) return null;
  const word = taskWord(row), state = stateOf(row);

  return (
    <div data-strip className={cx("flex h-8 shrink-0 border-b border-line/70 text-label text-ink-3 [@media(pointer:coarse)]:h-11", floating && "invisible")}>
      <button type="button" data-rail-strip data-strip-message aria-haspopup="dialog" onClick={show}
        className="flex min-w-0 flex-1 items-center gap-2 px-4 text-left transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover-2">
        <Mark state={state} />
        <span className="min-w-0 truncate font-medium text-ink">{row.title}</span>
        {/* that it is under way its mark says, so only a screen reader hears it in words too */}
        {word && <span data-strip-state className={word === t("cockpit.zone_active") ? "sr-only" : cx("shrink-0", state === "needs" && "font-medium text-attention")}>{word}</span>}
      </button>
    </div>
  );
}
