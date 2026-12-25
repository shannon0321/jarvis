import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { TaskConditionsPanel } from "./TaskConditionsPanel";

describe("TaskConditionsPanel", () => {
  it("shows a matching task's latest probe and grants in queue order", () => {
    const text = renderToStaticMarkup(<TaskConditionsPanel sessionName={(id) => id === "reader" ? "Reader session" : "Writer session"}
      conditions={{
        watches: [{ id: "w", kind: "event", state: "waiting", observation: "running", deadline: "2030-01-01" }],
        leases: [
          { id: "a", key: "test-output", mode: "shared", state: "held", session_id: "reader" },
          { id: "b", key: "test-output", mode: "exclusive", state: "waiting", session_id: "writer", position: 1 },
        ],
      }} />);
    expect(text).toContain(t("assistant-tasks.watch_status", { state: "running" }));
    const holder = t("assistant-tasks.lease_held", { session: "Reader session" });
    const waiter = t("assistant-tasks.lease_waiting", { position: 1, session: "Writer session" });
    expect(text).toContain(holder);
    expect(text).toContain(waiter);
    expect(text.indexOf(holder)).toBeLessThan(text.indexOf(waiter));
  });

  it("omits the panel for an older to-do payload", () => {
    expect(renderToStaticMarkup(<TaskConditionsPanel sessionName={() => undefined} />)).toBe("");
  });
});
