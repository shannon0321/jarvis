import { lazy, Suspense, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { briefCriteria, resultExtras } from "../../lib/brief";
import type { CheckMark } from "../../lib/supervision";
import { acceptedBy, criterionRows } from "../../lib/todo-acceptance";
import { hasParts, ownerAgent } from "../../lib/todo-members";
import type { Todo, TodoAgent } from "../../lib/todos";
import { cx } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { StateGlyph, type GlyphState } from "../../ui/icons/StateGlyph";
import { Markdown } from "../../ui/Markdown";
import { useClamped } from "../../ui/use-clamped";
import { AcceptedByLine, CriterionWho } from "../TodoAcceptance";

const BriefResultExtras = lazy(() => import("../assistant/TaskBrief").then((m) => ({ default: m.BriefResultExtras })));

/** Each state apart by its shape, its colour and its word: not there yet, said by whoever does it, checked by somebody else, not passed. */
const MARK: Readonly<Record<CheckMark, { state: GlyphState; className: string; label: string }>> = {
  met: { state: "done", className: "text-green", label: "assistant-tasks.review_met" },
  claimed: { state: "claimed", className: "text-ink-2", label: "assistant-tasks.review_claimed" },
  missing: { state: "refused", className: "text-red", label: "assistant-tasks.review_missing" },
  recheck: { state: "claimed", className: "text-ink-3", label: "assistant-tasks.review_recheck" },
  open: { state: "next", className: "", label: "assistant-tasks.review_open" },
  // added after the acceptance, which still stands (#3156): nothing waits on it
  unchecked: { state: "undone", className: "", label: "assistant-tasks.review_unchecked" },
};

function CriterionMark({ mark }: { mark: CheckMark }) {
  const { state, className, label } = MARK[mark];
  return <span role="img" aria-label={t(label)} title={t(label)} className="flex h-5 w-4 shrink-0 items-center justify-center">
    <StateGlyph state={state} size={15} className={className} />
  </span>;
}

/** One criterion: two lines of it, and who found it so and when. What it was found on was written for whoever checks, and opens with the
 *  chevron; what is missing is said at once. Closed, the whole row opens it; open, its words can be selected. `on`: the computer whose
 *  files the note names. */
function Criterion({ mark, text, number, note, noteData, on, children }: { mark: CheckMark; text: string; number?: number; note?: string; noteData?: number; on?: TodoAgent; children?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const words = useClamped<HTMLSpanElement>(open, "y", text), told = mark === "missing" || mark === "recheck";
  const folds = open || words.cut || Boolean(note);
  return (
    <li data-mark={mark} className="relative flex items-start gap-2.5 py-1.5 text-meta leading-5">
      <CriterionMark mark={mark} />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span ref={words.ref} className={cx("select-text [overflow-wrap:anywhere]", mark === "unchecked" ? "text-ink-3" : "text-ink", !open && "line-clamp-2")}>
          {number !== undefined && <span data-testid="review-criterion-number" className="mr-1 text-ink-3 tabular-nums">{number}.</span>}{text}
        </span>
        {note && (open || told) && <div data-criterion-round={noteData} className={cx("text-ink-2 select-text [overflow-wrap:anywhere] [&>.prose-j]:text-label", !open && "line-clamp-2")}>
          <Markdown text={note} compact mid={on?.machine_id} cwd={on?.cwd} />
        </div>}
        {children}
      </div>
      {folds && (
        <button type="button" data-criterion-toggle aria-expanded={open} aria-label={t(open ? "chat-segmentview.collapse" : "chat-segmentview.expand")} onClick={() => setOpen(!open)}
          className={cx("touch-hit mt-1 shrink-0 rounded-chip text-ink-3 focus-ring-inset hover:text-ink", !open && "after:absolute after:inset-0 after:content-['']")}>
          <Chevron open={open} from="down" />
        </button>
      )}
    </li>
  );
}

/** The task's criteria, each as its latest report or review found it. */
export function ReviewChecklist({ todo }: { todo: Todo }) {
  const sup = todo.supervision;
  if (!sup) return null;
  const list = criterionRows(todo);
  const numbered = hasParts(todo);
  // its supervisor's line says who accepted it
  const accepted = todo.supervision_log?.verdict ? undefined : acceptedBy(todo);
  const brief = todo.brief ? briefCriteria(todo.brief) : [];
  // What this list cannot say of finished work (#3822): the criteria a scope change dropped, and what was done beyond the brief.
  const extras = todo.done_at ? resultExtras(todo) : undefined, on = ownerAgent(todo);
  return (
    <div data-testid="review-checklist">
      {list.length === 0 ? <BriefCriteria criteria={brief} /> : (
        <ul className="flex flex-col">
          {list.map((c) => (
            <Criterion key={c.criterion} mark={c.mark} text={c.criterion} number={numbered ? c.number : undefined} noteData={c.round} on={on}
              note={c.evidence && (c.round ? t("assistant-tasks.review_round_note", { round: c.round, note: c.evidence }) : c.evidence)}>
              <CriterionWho row={c} />
            </Criterion>
          ))}
        </ul>
      )}
      {accepted && <AcceptedByLine who={accepted} />}
      {extras && (
        <Suspense fallback={null}>
          <BriefResultExtras dropped={extras.dropped} alsoDone={extras.alsoDone} />
        </Suspense>
      )}
    </div>
  );
}

/** A task's criteria while nobody reviews them yet: the brief's, none checked. A supervised task has its checklist. */
export function BriefCriteria({ criteria }: { criteria: string[] }) {
  return (
    <ul data-testid="todo-brief-criteria" className="flex flex-col">
      {criteria.map((c, i) => <Criterion key={i} mark="open" text={c} />)}
    </ul>
  );
}
