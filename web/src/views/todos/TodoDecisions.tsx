import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { DECISIONS_FIRST, decisionActor, fetchTodoDecisions, isLegacySpacesRouteError, shownDecisions, type DecisionsView, type Todo, type TodoDecision } from "../../lib/todos";
import { Button, cx } from "../../ui/atoms";
import { FoldAllButton } from "../../ui/FoldAllButton";
import { SESSION_LIST_STYLE } from "../../ui/list-metrics";
import { DetailSection } from "./TodoDetailSections";

/** The decisions of a to-do, read whenever it changes; `all` is null until the first read is in. */
export function useTodoDecisions(todo: Todo) {
  const [all, setAll] = useState<TodoDecision[] | null>(null);
  const [failed, setFailed] = useState("");
  // Only the newest load lands: a slow earlier one must not put back an older list.
  const loads = useRef(0);

  const load = useCallback(async () => {
    const n = ++loads.current;
    try {
      const list = await fetchTodoDecisions(todo.id);
      if (n !== loads.current) return;
      setAll(list);
      setFailed("");
    } catch (e) {
      if (n !== loads.current) return;
      if (isLegacySpacesRouteError(e)) {
        setAll([]);
        setFailed("");
      } else setFailed(errorText(e));
    }
  }, [todo.id]);

  useEffect(() => {
    void load();
    return () => { loads.current++; };
  }, [load, todo.updated_at]);

  const decisions = (all ?? []).filter((d) => decisionActor(d));
  return { all, decisions, failed, load, any: decisions.length > 0 || Boolean(failed && all === null) };
}

/**
 * Decisions: the calls made on this todo, in effect first-to-last; "full history" shows the replaced ones struck
 * through. Read again whenever the todo changes (the hub bumps it when a decision is written, also from an answered
 * card). A hub without decisions (404 on the route) has none to show. The section is on the page once there is a
 * decision to show, or when the read failed (with Retry).
 * Only the first five show at first, with Show all under them; the heading's fold-all button folds the list away and
 * opens it whole (#6447, `shownDecisions`). Nothing is stored: each to-do opens with the first five.
 */
export function TodoDecisions({ all, decisions, failed, load, any }: ReturnType<typeof useTodoDecisions>) {
  const [showAll, setShowAll] = useState(false);
  const [view, setView] = useState<DecisionsView>("first");
  const effective = decisions.filter((d) => !d.superseded_by);
  const replaced = decisions.length - effective.length;
  const listed = showAll ? decisions : effective;
  const shown = shownDecisions(listed, view);
  // Keep both decision groups visible in the preview, within the same row limit.
  if (view === "first" && shown.length === DECISIONS_FIRST) {
    const other = listed.find((d) => decisionActor(d) !== decisionActor(shown[0]));
    if (other && !shown.includes(other)) shown[shown.length - 1] = other;
  }
  const folded = view === "folded" && listed.length > 0;

  if (!any) return null;

  return (
    <DetailSection title={t("todos.detail_decisions")} testId="todo-decisions" aside={<>
      {all !== null && <span data-testid="todo-decisions-count" className="text-meta text-ink-3 tabular-nums">{effective.length}</span>}
      <div className="ml-auto flex flex-wrap items-center gap-1">
        {replaced > 0 && !folded && (
          <Button tone="quiet" className="whitespace-nowrap px-2 py-1 text-[12px]" onClick={() => setShowAll((v) => !v)}>
            {showAll ? t("todos.show_effective") : t("todos.show_history", { count: replaced })}
          </Button>
        )}
        {/* the Agents title row's fold-all button and meaning: Collapse all while any is shown, Expand all once folded */}
        {all !== null && listed.length > 0 && (
          <FoldAllButton
            label={folded ? t("todos.decisions_expand") : t("todos.decisions_fold")}
            expand={folded}
            onClick={() => setView(folded ? "all" : "folded")}
            className={SESSION_LIST_STYLE.foldButton}
            testId="todo-decisions-fold"
          />
        )}
      </div>
    </>}>
      {failed && all === null ? (
        <div className="mt-2 flex items-center justify-between gap-3 rounded-control border border-dashed border-line p-4 text-[12.5px] text-ink-3">
          <span className="min-w-0 truncate">{t("todos.decisions_failed", { error: failed })}</span>
          <Button tone="quiet" className="shrink-0 whitespace-nowrap px-2 py-1 text-[12px]" onClick={() => void load()}>
            {t("todos.retry")}
          </Button>
        </div>
      ) : folded || !shown.length ? null : (
        <div className="mt-1 grid gap-2">
          {(["owner", "supervisor"] as const).map((actor) => {
            const group = shown.filter((d) => decisionActor(d) === actor);
            if (!group.length) return null;
            return (
              <section key={actor} data-decision-actor={actor} className="min-w-0 rounded-card bg-surface px-3 py-2 shadow-card">
                <h4 className="text-label font-semibold text-ink">
                  {t(actor === "owner" ? "todos.decision_owner_badge" : "todos.decisions_supervisor")}
                </h4>
                <ol className="mt-1 divide-y divide-line">
                  {group.map((d) => (
                    <li key={d.id} className={cx("py-1.5 text-meta [overflow-wrap:anywhere]", d.superseded_by && "text-ink-3 line-through")}>
                      {d.question && <p className="line-clamp-2 font-medium" title={d.question}>{d.question}</p>}
                      <p className="line-clamp-2 text-ink-2" title={d.choice}>{d.choice}</p>
                      {d.reason && <p className="line-clamp-1 text-label text-ink-3" title={d.reason}>{d.reason}</p>}
                    </li>
                  ))}
                </ol>
              </section>
            );
          })}
        </div>
      )}
      {!folded && listed.length > DECISIONS_FIRST && (
        <Button tone="quiet" testId="todo-decisions-more" expanded={view === "all"} className="mt-1.5 whitespace-nowrap px-2 py-1 text-xs" onClick={() => setView(view === "first" ? "all" : "first")}>
          {view === "first" ? t("todos.decisions_show_all", { count: listed.length }) : t("todos.decisions_show_first", { count: DECISIONS_FIRST })}
        </Button>
      )}
    </DetailSection>
  );
}
