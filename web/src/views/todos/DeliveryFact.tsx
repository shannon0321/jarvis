import { t } from "../../i18n";
import { heldDelivery, type Todo } from "../../lib/todos";
import { cx } from "../../ui/atoms";
import { prLink } from "../../lib/pr-link";

/** How far work that is short of live shipped, said the same on its row and its page, its PR one click away. */
export function DeliveryFact({ todo, className }: { todo: Todo; className?: string }) {
  const held = heldDelivery(todo);
  if (!held) return null;
  const pr = prLink(todo.pr_url);
  return (
    <span className={cx("min-w-0 truncate text-ink-3", className)} data-testid="todo-delivery">
      {pr && (
        // the row opens the to-do on a click: the link only opens the PR
        <a href={pr.url} target="_blank" rel="noreferrer noopener" aria-label={pr.label} onClick={(e) => e.stopPropagation()}
          className="mr-1 text-accent-ink hover:underline pointer-coarse:touch-hit">{pr.text}</a>
      )}
      {t(`todos.delivery_${held.state}`)}
      {held.gate && <> · {t("todos.delivery_gate", { gate: held.gate })}</>}
      {held.unblock && ["user", "agent", "other", "supervisor"].includes(held.unblock) && <> · {t(`todos.unblock_${held.unblock}`)}</>}
    </span>
  );
}
