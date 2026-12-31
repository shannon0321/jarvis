// One row for everything the right column lists, in the list of all and inside a goal: the mark of what it is, its name, what its
// end has to say, and under a task that has begun a second line for whoever has it now, or a goal's parts (BatonLine.tsx).
import type { MouseEvent, ReactNode } from "react";
import { hanLang } from "../../lib/fonts";
import { t } from "../../i18n";
import { setWhole, useCockpit } from "../../lib/cockpit";
import { litBy, useIsLit } from "../../lib/lit";
import { cx } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import "./cockpit.css";
import { RollCount } from "./RollCount";

export { Mark, type MarkState } from "../../ui/WorkMark";

/** The row opens what it names. With a mouse the second line under it is a target of its own and goes to whoever has the task, and so
 *  does the mark of one that asks, to its question (`onAsk`); a finger has the one target. */
export function Row({ mark, title, tip, end, badge, branch, onOpen, onAsk, ids, task, current, warn, faint, roomy }: {
  mark: ReactNode;
  title: string;
  /** What its name does not say, for whoever points at it. */
  tip?: string;
  end?: ReactNode;
  /** A control of its own at the end of the second line: whom the task is for. */
  badge?: ReactNode;
  branch?: ReactNode;
  onOpen: () => void;
  onAsk?: () => void;
  /** The tasks it stands for: pointing at it lights them in the chat. */
  ids?: readonly string[];
  task?: string;
  /** What the middle of the page shows is this. */
  current?: boolean;
  /** The end asks for attention. */
  warn?: boolean;
  /** Its time is over. */
  faint?: boolean;
  /** The name keeps room beside a long end, which gives way first. */
  roomy?: boolean;
}) {
  const lit = useIsLit(ids);
  return (
    <div className="ck-row" data-held={branch || badge ? "" : undefined} data-current={current || undefined} data-lit={lit || undefined} data-faint={faint || undefined}>
      <button type="button" data-rail-stop data-rail-task={task} aria-current={current || undefined} title={[title, tip].filter(Boolean).join("\n")} onClick={onOpen} {...ids && litBy(ids, "rail")} className="ck-open"
        style={roomy ? { gridTemplateColumns: "16px minmax(calc(var(--spacing) * 24), 1fr) auto" } : undefined}>
        {mark}
        <span lang={hanLang(title)} data-flip-title className="ck-title">{title}</span>
        {/* as wide as its column: left to its words it would lie over the name */}
        <span className={cx("ck-end", warn && "text-attention")} style={roomy ? { width: "100%" } : undefined}>{end}</span>
      </button>
      {onAsk && <button type="button" data-ask aria-label={t("decisions.review")} title={t("decisions.review")} onClick={onAsk} className="ck-ask" />}
      {badge ? <div className="ck-foot">{branch}<span className="ck-badge">{badge}</span></div> : branch}
    </div>
  );
}

/** Rows a zone shows before the rest fold into one line; a single one left over is simply shown. */
const SHOWN: Record<string, number> = { active: 5, shared: 5, waiting: 3, done: 3, reminders: 1 };
/** How many more each press on that line shows. */
const STEP = 10;

/** One zone: its name and how many, then its lines. */
export function Zone<T>({ id, title, rows, render, home, ground, pinnedCount = 0, total = rows.length }: {
  id: string;
  title: string;
  rows: readonly T[];
  /** A paged group can have more rows than the ones loaded. */
  total?: number;
  render: (row: T) => ReactNode;
  /** Work that finishes folds into this heading. */
  home?: boolean;
  /** Its lines stand on a ground of their own. */
  ground?: boolean;
  /** This many at its head are never folded away. */
  pinnedCount?: number;
}) {
  const { whole } = useCockpit();
  // the presses are kept with the rest of what the owner unfolded (lib/cockpit.ts), by name: `done`, `done:2`, …
  const press = (n: number) => n ? `${id}:${n + 1}` : id;
  let presses = 0;
  while (whole.includes(press(presses))) presses++;
  if (!rows.length) return null;
  const cap = Math.max(SHOWN[id] ?? rows.length, pinnedCount);
  const folds = rows.length > cap + 1;
  const limit = cap + presses * STEP;
  const shown = folds && rows.length > limit + 1 ? rows.slice(0, limit) : rows;
  const left = rows.length - shown.length;
  const fold = () => { for (let n = 0; n < presses; n++) setWhole(press(n), false); };
  return (
    <section aria-label={title} data-rail-zone={id} className="mt-3 first:mt-0">
      <h2 data-flip={`heading:${id}`} data-flip-home={home || undefined} className="h-7 px-2.5 text-label font-medium text-ink-3">
        <span className="flex h-full items-center gap-1.5"><span>{title}</span><RollCount value={total} className="font-normal" /></span>
      </h2>
      <ul className={ground ? "ck-ground" : undefined}>{shown.map(render)}</ul>
      {folds && <MoreRow id={id} label={left ? t("cockpit.more_running", { count: left }) : t("cockpit.show_less")} open={!left} onClick={left ? () => setWhole(press(presses), true) : fold} />}
      {/* part of the way, the whole fold is one press away too; this line goes with it, so the keyboard moves up */}
      {folds && presses > 0 && left > 0 && <MoreRow id={`${id}:less`} label={t("cockpit.show_less")} open onClick={(e) => { (e.currentTarget.previousElementSibling as HTMLElement).focus(); fold(); }} />}
    </section>
  );
}

/** The line that has the rest of a list behind it. */
export function MoreRow({ id, label, open, onClick }: { id: string; label: string; open: boolean; onClick: (e: MouseEvent<HTMLButtonElement>) => void }) {
  return (
    <button type="button" data-flip={`more:${id}`} data-rail-stop data-rail-more={id} aria-expanded={open} onClick={onClick}
      className="touch-hit flex h-8 w-full items-center gap-1.5 rounded-control pr-2.5 pl-9 text-left text-label text-ink-3 tabular-nums focus-ring-inset hover:bg-hover hover:text-ink [@media(pointer:coarse)]:h-11">
      {label}<Chevron open={open} from="down" />
    </button>
  );
}
