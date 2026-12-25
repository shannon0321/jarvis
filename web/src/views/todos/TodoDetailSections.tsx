import { useId, type ReactNode } from "react";
import { setWhole, useCockpit } from "../../lib/cockpit";
import type { Todo } from "../../lib/todos";
import { Collapse } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { Markdown } from "../../ui/Markdown";
import { PartBoundary } from "../PartBoundary";
import { TodoImages } from "./TodoImages";

/**
 * One section of a to-do's page: its heading, controls beside it (`aside`), and its content. A part that fails to draw
 * (a chunk that did not load, data it cannot read) says so in place with Retry: the rest of the page stays.
 */
export function DetailSection({ title, testId, aside, children }: { title: string; testId: string; aside?: ReactNode; children: ReactNode }) {
  const heading = useId();
  return (
    <section aria-labelledby={heading} data-testid={testId} data-todo-section>
      <div className="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1">
        <h3 id={heading} className="text-meta font-medium text-ink">{title}</h3>
        {aside}
      </div>
      <PartBoundary>{children}</PartBoundary>
    </section>
  );
}

/** One that folds behind its name, with what there is to count of it. `starts`: it stands open by itself. `of`: the task it is part
 *  of, where it stays as it was left. */
export function DetailFold({ of, title, aside, testId, starts = false, children }: { of: string; title: string; aside?: string; testId: string; starts?: boolean; children: ReactNode }) {
  const name = `${of} ${testId}`, turned = useCockpit().whole.includes(name), open = turned !== starts;
  return (
    <section data-testid={testId} data-todo-section>
      <button type="button" data-detail-fold aria-expanded={open} onClick={() => setWhole(name, !turned)}
        className="touch-hit -ml-1 flex min-h-7 items-center gap-2 rounded-control px-1 text-meta text-ink-3 tabular-nums focus-ring-inset hover:text-ink">
        <span className="font-medium text-ink">{title}</span>{aside}<Chevron open={open} from="down" />
      </button>
      <Collapse open={open} lazy><div className="pt-1"><PartBoundary>{children}</PartBoundary></div></Collapse>
    </section>
  );
}

/** Whether somebody else was given it: its notes are the order as it was given, not words the owner left for themselves. */
export const handedOut = (todo: Todo) => Boolean(todo.brief || todo.origin || todo.plan_id);

/** Whether TodoNotes has anything to show. */
export function hasNotes(todo: Todo): boolean {
  const brief = todo.brief;
  return Boolean(todo.notes?.trim() || todo.images?.length || brief?.reason?.trim() || brief?.handover?.trim() || brief?.request?.text?.trim());
}

/** What was written down with it: the owner's own notes, or the order a handed-out task was given, why it was given first. Its pictures
 *  follow. */
export function TodoNotes({ todo, owner }: { todo: Todo; owner: string }) {
  const { reason, handover, request } = todo.brief ?? {};
  const words = [reason, todo.notes, handover, request?.text].map((text) => text?.trim()).filter((text, index, all): text is string => Boolean(text) && all.indexOf(text) === index);
  return <>
    {words.length > 0 && (
      <div data-testid="todo-notes" className="mt-2 rounded-[14px] bg-(--rail-tint) px-3.5 py-3 text-meta leading-relaxed text-ink select-text [overflow-wrap:anywhere]">
        <Markdown text={words.join("\n\n")} small lineBreaks />
      </div>
    )}
    <TodoImages todo={todo} owner={owner} />
  </>;
}
