// One row for everything the right column lists, in the list of all and inside a goal: the mark of what it is, its name, what its
// end has to say, and on a branch under a task that has begun whoever has it now, or a goal's parts (BatonLine.tsx).
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { setWhole, useCockpit } from "../../lib/cockpit";
import { litBy, useIsLit } from "../../lib/lit";
import type { TaskState } from "../../lib/mission";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { StateGlyph } from "../../ui/icons/StateGlyph";
import "./cockpit.css";
import { RollCount } from "./RollCount";

/** What a mark says: where a task stands, that a line is a reminder, or that it is somebody. */
export type MarkState = TaskState | "reminder" | "agent";

/** The mark before a line; work that goes on turns as it does in the sidebar and the chat, and a task nobody has begun has a broken ring.
 *  `inline`: among words, at their size. `calm`: in a list all marks stand still. */
export function Mark({ state, inline, calm }: { state: MarkState; inline?: boolean; calm?: boolean }) {
  const icon = state === "failed" ? "alertCircle" : state === "done" ? "check" : state === "undone" ? "minus" : state === "reminder" ? "clock" : undefined;
  return (
    <span aria-hidden data-mark={state} data-inline={inline || undefined} className="ck-mark-cell">
      {state === "live" && !calm ? <Spinner size={inline ? 10 : 12} className="text-status-working" />
        : state === "next" ? <StateGlyph state="next" size={inline ? 11 : 13} />
        : icon ? <Icon name={icon} size={inline ? 12 : 13} className={state === "failed" ? "text-red" : "text-ink-3"} /> : <span className="ck-dot" data-s={state} />}
    </span>
  );
}

/** The row opens what it names. With a mouse the branch under it is a target of its own and goes to whoever has the task, and so does the
 *  mark of one that asks, to its question (`onAsk`); a finger has the one target. */
export function Row({ mark, lead, title, tip, more, end, branch, lit: held, onOpen, onAsk, ids, task, agent, current, warn, faint }: {
  mark: ReactNode;
  /** What stands before the name, for somebody: how they are. */
  lead?: ReactNode;
  title: string;
  /** What its name does not say, for whoever points at it. */
  tip?: string;
  /** What stands beside the name, in the ink of an end. */
  more?: string;
  end?: ReactNode;
  branch?: ReactNode;
  /** Somebody is at it: the branch leads to work. */
  lit?: boolean;
  onOpen: () => void;
  onAsk?: () => void;
  /** The tasks it stands for: pointing at it lights them in the chat. */
  ids?: readonly string[];
  task?: string;
  /** The Agent it is, by its key. */
  agent?: string;
  /** What the middle of the page shows is this. */
  current?: boolean;
  /** The end asks for attention. */
  warn?: boolean;
  /** Its time is over. */
  faint?: boolean;
}) {
  const lit = useIsLit(ids);
  return (
    <div className="ck-row" data-held={branch ? held ? "lit" : "" : undefined} data-current={current || undefined} data-lit={lit || undefined} data-faint={faint || undefined}>
      <button type="button" data-rail-stop data-rail-task={task} data-agent-row={agent} aria-current={current || undefined} title={[title, more, tip].filter(Boolean).join("\n")} onClick={onOpen} {...ids && litBy(ids, "rail")} className="ck-open">
        {mark}
        <span className="ck-title">{lead}{title}{more && <span className="ck-more">{more}</span>}</span>
        <span className={cx("ck-end", warn && "text-attention")}>{end}</span>
      </button>
      {onAsk && <button type="button" data-ask aria-label={t("decisions.review")} title={t("decisions.review")} onClick={onAsk} className="ck-ask" />}
      {branch}
    </div>
  );
}

/** Rows a zone shows before the rest fold into one line; a single one left over is simply shown. */
const SHOWN: Record<string, number> = { active: 5, outside: 3, done: 3, reminders: 1 };

/** One zone: its name and how many, then its lines. */
export function Zone<T>({ id, title, rows, render, home, ground }: {
  id: string;
  title: string;
  rows: readonly T[];
  render: (row: T) => ReactNode;
  /** Work that finishes folds into this heading. */
  home?: boolean;
  /** Its lines stand on a ground of their own. */
  ground?: boolean;
}) {
  const whole = useCockpit().whole.includes(id);
  if (!rows.length) return null;
  const cap = SHOWN[id] ?? rows.length;
  const folds = rows.length > cap + 1;
  const shown = folds && !whole ? rows.slice(0, cap) : rows;
  return (
    <section aria-label={title} data-rail-zone={id} className="mt-3 first:mt-0">
      <h2 data-flip={`heading:${id}`} data-flip-home={home || undefined} className="h-7 px-2.5 text-label font-medium text-ink-3">
        <span className="flex h-full items-center gap-1.5"><span>{title}</span><RollCount value={rows.length} className="font-normal" /></span>
      </h2>
      <ul className={ground ? "ck-ground" : undefined}>{shown.map(render)}</ul>
      {folds && <MoreRow id={id} label={whole ? t("cockpit.show_less") : t("cockpit.more_running", { count: rows.length - cap })} open={whole} onClick={() => setWhole(id, !whole)} />}
    </section>
  );
}

/** The line that has the rest of a list behind it. */
export function MoreRow({ id, label, open, onClick }: { id: string; label: string; open: boolean; onClick: () => void }) {
  return (
    <button type="button" data-flip={`more:${id}`} data-rail-stop data-rail-more={id} aria-expanded={open} onClick={onClick}
      className="touch-hit flex h-8 w-full items-center gap-1.5 rounded-control pr-2.5 pl-9 text-left text-label text-ink-3 tabular-nums focus-ring-inset hover:bg-hover hover:text-ink [@media(pointer:coarse)]:h-11">
      {label}<Chevron open={open} from="down" />
    </button>
  );
}
