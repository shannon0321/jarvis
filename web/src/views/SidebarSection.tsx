// The groups of the left column: a heading that folds what stands under it, and says how many that are. Two kinds, told apart by their
// icon, their weight and the room over them: a computer, and what stands in one, a folder or a time. Kept apart from the sidebar's own
// parts so that a list outside the sidebar can draw the same.
import type { ReactNode } from "react";
import { hanLang } from "../lib/fonts";
import { t } from "../i18n";
import { stateCount } from "../lib/state-labels";
import { Collapse, cx } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";
import { Chevron } from "../ui/icons/IconTurn";
import { StatusMark } from "../ui/StatusMark";
import { MARK } from "./SidebarParts";

/** The arrow of whatever opens downwards here. */
export const FoldArrow = ({ open }: { open: boolean }) => (
  <span className={MARK}><Chevron open={open} size={11} /></span>
);

/** What a fold holds is made only while it is open: a project may have a thousand Agents. */
const Body = ({ draw }: { draw: () => ReactNode }) => draw();
export const Fold = ({ open, children }: { open: boolean; children: () => ReactNode }) => <Collapse open={open} sidebarFold unclipped><Body draw={children} /></Collapse>;

/** A non-computer group with more than CROWD rows may push a waiting Agent below the fold, so its heading keeps the amber mark while open. */
const CROWD = 12;

/** The whole heading folds it. It selects no text, so a press-and-drag over the list paints no selection behind it (#6458). */
export function Section({ icon, title, reach, gone, n, label, asks = 0, working = 0, earlier = 0, folded, onToggle, kept, children, ...data }: {
  /** What it is. A folder is drawn open while what is in it is shown. */
  icon: IconName;
  title: string;
  /** It is a computer, and this is whether it can be reached: `null` while nobody knows. */
  reach?: "here" | "away" | null;
  /** That it is away and for how long, in words. They stand where the number does; one that is only gone for a moment keeps its number. */
  gone?: string;
  /** How many stand in it, and the same in words. */
  n: number;
  label: string;
  /** How many of them wait for the owner. Open, their own marks say so, except in a large folder where one may lie below the fold. */
  asks?: number;
  /** How many of them are at work right now, for the heading's tooltip and spoken label. */
  working?: number;
  /** How many older Agents sit under its Earlier line, for the heading's tooltip and spoken label. */
  earlier?: number;
  folded: boolean;
  onToggle: () => void;
  /** The row that stays in sight while it is folded: the conversation that is open. */
  kept?: ReactNode;
  children: () => ReactNode;
} & Record<`data-${string}`, unknown>) {
  const computer = reach !== undefined;
  const showAsks = asks > 0 && (folded || (!computer && n > CROWD));
  const summary = [label, working > 0 && stateCount("working", working), earlier > 0 && `${t("sidebar.earlier")} ${earlier}`].filter(Boolean).join(" · ");
  const waiting = asks > 0 ? t("sidebar.agents_waiting", { count: asks }) : undefined;
  return <section aria-label={title} data-group-open={!folded} {...data} className={cx("first-of-type:mt-0", computer ? "mt-3.5" : "mt-1.5")}>
    <h2 className="contents">
      <button type="button" data-group-heading aria-expanded={!folded} onClick={onToggle} title={[title, reach === "away" && (gone ?? t("sidebar.offline")), summary, waiting].filter(Boolean).join("\n")}
        className={cx("group/heading sidebar-row flex w-full items-center gap-2 rounded-control px-2.5 text-left text-meta select-none max-sm:text-reading focus-ring-inset transition-[background-color,color] duration-(--dur-touch) hover:bg-side-hover hover:text-ink active:bg-hover-2",
          computer ? "font-semibold text-ink" : "font-medium text-ink-2")}>
        <span className={cx(MARK, "relative")}>
          <Icon name={icon} size={computer ? 18 : 16} open={icon === "folder" ? !folded : undefined} className={cx("shrink-0", computer && reach !== "away" ? "text-ink-2" : "text-ink-3")} />
          {reach && <span data-reach={reach} className={cx("absolute -right-[3px] -bottom-[2px] size-[7px] rounded-full ring-2 ring-canvas transition-colors duration-(--dur-state) group-hover/heading:ring-side-hover group-active/heading:ring-hover-2", reach === "here" ? "bg-green" : "border-[1.5px] border-ink-3 bg-canvas group-hover/heading:bg-side-hover group-active/heading:bg-hover-2")} />}
        </span>
        <span lang={hanLang(title)} className="min-w-0 truncate">{title}</span>
        <Chevron open={!folded} size={11} className="-ml-0.5 text-ink-3" />
        <span className="ml-auto flex shrink-0 items-center gap-2 text-label font-normal text-ink-3">
          {showAsks && <span data-group-asks title={waiting} className="flex">
            <StatusMark state="needs_you" label={false} /><span className="sr-only">{waiting}</span>
          </span>}
          {reach && !gone && <span className="sr-only">{t(reach === "here" ? "sidebar.online" : "sidebar.offline")}</span>}
          {gone ? <span data-gone>{gone}<span className="sr-only">{summary}</span></span>
          : n > 0 && <span className="tabular-nums"><span aria-hidden>{n}</span><span className="sr-only">{summary}</span></span>}
        </span>
      </button>
    </h2>
    <Fold open={!folded}>{() => <div className={computer ? "pt-0.5" : undefined}>{children()}</div>}</Fold>
    {/* it comes and goes with the fold; one that is opened while the group is folded stands there at once, and can be scrolled to */}
    <Collapse open={folded} sidebarFold unclipped>{kept}</Collapse>
  </section>;
}

/** "Load more" (or "Show N more") under a list's rows: a quiet line in the look of the sidebar's own (Recent, a group's
 *  rows), never a button's pill: the paged list's "Load more" looked like no other row (#6662, the owner). */
export function ShowMoreRow({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} className="relative z-10 w-full whitespace-nowrap rounded-[9px] px-2 py-1 text-left text-label text-ink-3 transition-colors duration-150 hover:bg-hover hover:text-ink-2 [@media(pointer:coarse)]:min-h-11">
      {label}
    </button>
  );
}
