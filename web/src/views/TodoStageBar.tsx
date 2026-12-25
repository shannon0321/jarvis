// The todo detail's stage bar (#2776): Plan → Develop → Review → Merge → Deploy → Verified with the current step marked, drawn
// in Beautiful UI's language rather than the Feishu report's emoji: passed steps are green with a check, the current
// one is the blue of work under way (--status-working), the ones ahead are hollow. Labels take the page's ink tokens, so
// both themes read the same.
// Work closed with nothing left to deploy (`stage_done`, #11590) ends with Done after the steps it went through, all
// passed: no current step is left behind, and no step it never took is ticked.
import { t } from "../i18n";
import { TODO_STAGES, todoStageIndex, todoStageState, type TodoStage, type TodoStageState } from "../lib/todo-stage";
import { cx } from "../ui/atoms";
import { Icon } from "../ui/icons";

/** A step of the bar: one of the six, or Done, which ends a finished bar. */
type Step = TodoStage | "done";

const STAGE_LABEL: Record<Step, string> = {
  plan: t("todos.stage_plan"),
  develop: t("todos.stage_develop"),
  review: t("todos.stage_review"),
  merge: t("todos.stage_merge"),
  deploy: t("todos.stage_deploy"),
  verify: t("todos.stage_verify"),
  done: t("todos.stage_done"),
};

const DOT: Record<TodoStageState, string> = {
  done: "bg-green-tint text-green",
  current: "bg-status-working text-white ring-2 ring-(--lit-ring)",
  ahead: "border border-line-strong bg-surface",
};

const LABEL: Record<TodoStageState, string> = {
  done: "text-ink-2",
  current: "font-semibold text-ink",
  ahead: "text-ink-2",
};

/** The connector from a step to its neighbour: colored once the neighbour is reached. */
function connector(state: TodoStageState, side: "before" | "after") {
  const reached = side === "before" ? state !== "ahead" : state === "done";
  return cx("h-px flex-1", reached ? "bg-green/50" : "bg-line-strong");
}

export function TodoStageBar({ stage, stageKind, done = false }: { stage?: string; stageKind?: string; done?: boolean }) {
  const current = stageKind === "general" ? -1 : todoStageIndex(stage);
  if (current < 0) return null;
  // Finished: the steps it went through, then Done, every one passed (none is the current step).
  const steps: Step[] = done ? [...TODO_STAGES.slice(0, current + 1), "done"] : [...TODO_STAGES];
  const reached = done ? steps.length : current;
  return (
    <div className="flex flex-col gap-2">
      <ol aria-label={t("todos.stage_label")} className="flex w-full items-start">
        {steps.map((s, i) => {
          const state = todoStageState(i, reached);
          return (
            <li
              key={s}
              data-stage={s}
              data-state={state}
              aria-current={state === "current" ? "step" : undefined}
              className="flex min-w-0 flex-1 flex-col items-center gap-1.5"
            >
              <span className="flex w-full items-center">
                <span aria-hidden className={cx(i === 0 && "opacity-0", connector(state, "before"))} />
                <span
                  className={cx(
                    "relative flex size-4 shrink-0 items-center justify-center rounded-full",
                    DOT[state],
                  )}
                >
                  {state === "done" ? (
                    <Icon name="check" size={9} />
                  ) : state === "current" ? (
                    <span aria-hidden className="size-1.5 rounded-full bg-surface" />
                  ) : null}
                </span>
                <span aria-hidden className={cx(i === steps.length - 1 && "opacity-0", connector(state, "after"))} />
              </span>
              <span className={cx("max-w-full truncate text-[11px] leading-4 whitespace-nowrap", LABEL[state])}>
                {STAGE_LABEL[s]}
              </span>
            </li>
          );
        })}
      </ol>
    </div>
  );
}
