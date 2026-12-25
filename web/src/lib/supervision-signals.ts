const labels: Readonly<Record<string, string>> = {
  worker_stopped: "todos.run_signal_stopped",
  check_due: "todos.run_signal_scheduled",
  parked_due: "todos.run_signal_scheduled",
  worker_input: "todos.run_signal_input",
  worker_fault: "todos.run_signal_fault",
  spec_updated: "todos.run_signal_scope",
  todo_ready: "todos.run_signal_dispatch",
  dispatched: "todos.run_signal_dispatch",
  review: "todos.run_signal_review",
  accepted: "todos.run_signal_review",
  ready_for_main_closeout: "cockpit.turn_passed",
  parent_closeout: "todos.run_signal_closeout",
  pr_event: "todos.run_signal_change",
  pr_merged: "todos.run_signal_change",
  pr_conflict: "todos.run_signal_fault",
  report: "todos.run_signal_change",
};

/** What each signal is called, by the key of its word; one this page does not know is skipped. */
export function supervisionSignals(signals: readonly string[] | undefined): string[] {
  return [...new Set((signals ?? []).flatMap((signal) => Object.hasOwn(labels, signal) ? [labels[signal]] : []))];
}
