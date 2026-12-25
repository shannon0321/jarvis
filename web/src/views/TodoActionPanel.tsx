import { t } from "../i18n";
import { lateQuestion } from "../lib/late-question";
import { todoActionLabel } from "../lib/todo-actions";
import { openAsk, type Todo } from "../lib/todos";
import { CardFrame, StreamSettledBar } from "../ui/CardFrame";
import { InteractionCard } from "./chat/InteractionCard";

const unavailable: Record<string, string> = {
  read_only: "todo-actions.read_only",
  no_current_action: "todo-actions.no_action",
};

/** A to-do's own question on its page: the card it is answered on, why this device may not, or what became of the answer. */
export function TodoActionPanel({ todo }: { todo: Todo }) {
  const question = lateQuestion(todo);
  if (question) return <InteractionCard ix={question} />;
  if (todo.answer_status) {
    return <div data-todo-action-panel className="mt-3 min-w-0">
      <StreamSettledBar data={{ "data-todo-action-settled": todo.id }} label={t(`todo-actions.${todo.answer_status}`)} time={todo.updated_at} />
    </div>;
  }
  const attention = todo.view?.attention, decides = attention?.reason === "needs_decision", reason = attention?.reason_code && unavailable[attention.reason_code];
  // a decision with no question of its own yet is asked by the decision
  if (!attention || !reason || !decides && attention.reason_code !== "read_only" || decides && todo.ask?.outcome === "decide" && !openAsk(todo)) return null;
  return <CardFrame kind="notice" as="section" data={{ "data-todo-action-panel": "" }} className="mt-3" reason={t(reason)}
    identity={<h3 className="mb-1 text-meta font-semibold text-ink">{todoActionLabel(attention.reason)}</h3>} />;
}
