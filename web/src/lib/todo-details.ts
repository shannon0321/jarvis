// Presentation helpers used only by the lazily loaded to-do detail and link views. Keeping them out of the shared
// first-screen to-do module avoids sending them before a view needs them.
import { isCancelled, type Todo } from "./todos";

/** Why the to-do was cancelled; older hubs carry it in done_reason. */
export function cancellationReason(todo: Todo): string {
  return isCancelled(todo) ? (todo.cancelled_reason || todo.done_reason || "") : "";
}
