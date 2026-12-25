import { t } from "../i18n";
import { stateName } from "../lib/state-labels";
import { askTone, openAsk, type Todo, type TodoAsk } from "../lib/todos";
import { cx } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";

const TONE: Record<ReturnType<typeof askTone>, string> = { attention: "text-attention", red: "text-red", green: "text-green" };
const ICON: Record<ReturnType<typeof askTone>, IconName> = { attention: "ask", red: "info", green: "check" };

/** The ask on a to-do's page, to read: what it waits on in full. */
export function TodoAskPanel({ todo }: { todo: Todo }) {
  const ask = openAsk(todo);
  if (ask) {
    return todo.view?.actions?.some((action) => action.kind === "answer_question") ? null : <AskPanel ask={ask} />;
  }
  if (todo.ask?.outcome === "decide" && todo.ask.verdict) {
    return <p className="mt-4 select-text text-meta text-ink-2 [overflow-wrap:anywhere]">{todo.ask.verdict}</p>;
  }
  return null;
}

function AskPanel({ ask }: { ask: TodoAsk }) {
  const tone = askTone(ask);
  const decide = ask.outcome === "decide";
  return (
    <section
      aria-label={stateName("needs_you")}
      data-testid="todo-ask-panel"
      data-ask={ask.outcome || "deployed"}
      className={cx("mt-4 min-w-0 rounded-control bg-inset p-3.5 shadow-hairline", decide && "ring-1 ring-attention/40")}
    >
      <div className="flex items-center gap-2">
        <Icon name={ICON[tone]} size={13} className={TONE[tone]} />
        <span className="text-[12.5px] font-semibold text-ink-2">{stateName("needs_you")}</span>
      </div>
      <p className={cx("mt-2 text-[13.5px] font-medium leading-[1.55] select-text [overflow-wrap:anywhere]", TONE[tone])}>{ask.verdict}</p>
      {ask.recommend && <p className="mt-1 text-[13px] leading-[1.55] text-ink select-text [overflow-wrap:anywhere]">{t("assistant-brief.recommend", { option: ask.recommend })}</p>}
    </section>
  );
}
