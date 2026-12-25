import { expect, it } from "vitest";
import { supervisionSignals } from "./supervision-signals";

it("keeps genuine triggers in delivery order and leaves old or unknown events unlabeled", () => {
  expect(supervisionSignals(undefined)).toEqual([]);
  expect(supervisionSignals(["worker_fault", "check_due", "parked_due", "toString", "future_omitted", "worker_input"]))
    .toEqual(["todos.run_signal_fault", "todos.run_signal_scheduled", "todos.run_signal_input"]);
});
