import { describe, expect, it } from "vitest";
import { decisionTrays } from "./decisions";
import type { ExternalDecision } from "./types";

const at = Date.parse("2026-12-10T04:00:00Z");

function d(id: string, over: Partial<ExternalDecision>): ExternalDecision {
  return { id, source: "radar", dedupe_key: id, state_hash: "h", state: "pending", resume_policy: "auto",
    card: { title: id, actions: [] }, created_at: "", updated_at: "", ...over };
}

describe("decisionTrays", () => {
  it("files each decision under the tray the owner looks for it in", () => {
    const trays = decisionTrays([
      d("waits", {}),
      d("back", { state: "snoozed", snooze_until: "2026-12-10T03:59:00Z" }),
      d("later", { state: "snoozed", snooze_until: "2026-12-10T06:00:00Z" }),
      d("acting", { state: "executing" }),
      d("done", { state: "completed" }),
      d("elsewhere", { state: "withdrawn", withdraw_resolution: "resolved_externally" }),
      d("ignored", { state: "dismissed" }),
      d("gone", { state: "withdrawn", withdraw_resolution: "obsolete" }),
    ], at);
    expect(trays.needs.map((x) => x.id)).toEqual(["waits", "back"]);
    expect(trays.parked.map((x) => x.id)).toEqual(["later"]);
    expect(trays.running.map((x) => x.id)).toEqual(["acting"]);
    expect(trays.finished.map((x) => x.id)).toEqual(["done", "elsewhere"]);
  });
});
