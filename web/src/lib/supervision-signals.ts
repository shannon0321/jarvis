/** Why a task comes in to be supervised, by the signal that brought it: the one word for it on its line in a chat, in Main's as
 *  in a supervisor Agent's, and in the log on the task's page. Where one signal carries several things, a report's line tells
 *  them apart (lib/supervision-report.ts); `assigned` is what a supervisor Agent starts with. */
const labels: Readonly<Record<string, string>> = {
  worker_stopped: "todos.run_signal_review",
  review: "todos.run_signal_review",
  check_due: "todos.run_signal_scheduled",
  parked_due: "todos.run_signal_scheduled",
  worker_input: "todos.run_signal_input",
  report_question: "todos.run_signal_input",
  report_blocked: "todos.run_signal_blocked",
  worker_fault: "todos.run_signal_fault",
  pr_conflict: "todos.run_signal_fault",
  spec_updated: "todos.run_signal_scope",
  todo_ready: "todos.run_signal_dispatch",
  dispatched: "todos.run_signal_dispatch",
  assigned: "todos.run_signal_assigned",
  parent_closeout: "todos.run_signal_closeout",
  ready_for_main_closeout: "cockpit.turn_passed",
  main_reviewed: "todos.run_signal_main_reviewed",
  accepted: "todos.run_signal_ended",
  cancelled: "lib-todos.review_cancelled",
  cannot: "chat-supervisionreport.cannot",
  report: "todos.run_signal_change",
  delivery_update: "todos.run_signal_change",
  pr_event: "todos.run_signal_change",
  pr_merged: "todos.run_signal_change",
};

/** What each signal is called, by the key of its word; one this page does not know is skipped. */
export function supervisionSignals(signals: readonly string[] | undefined): string[] {
  return [...new Set((signals ?? []).flatMap((signal) => Object.hasOwn(labels, signal) ? [labels[signal]] : []))];
}
