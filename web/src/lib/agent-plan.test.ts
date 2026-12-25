import { expect, it } from "vitest";
import { planSnapshots } from "./agent-plan";
import { mergeItems } from "./transcript-items";
import type { Item } from "./types";

it("retains a valid plan across invalid updates and honors a valid empty replacement", () => {
  const plan = (id: number, entries: unknown) => ({
    id: String(id), kind: "tool_use", seq: id, facets: { plan: { mode: "replace", entries } },
  }) as Item;
  const before = { title: "Keep the previous task", status: "pending" };
  const after = { title: "Use the next valid task", status: "in_progress" };
  const snapshots = planSnapshots([
    plan(1, [before]), plan(2, null), plan(3, {}), plan(4, [null, {}]), plan(5, [null, after]), plan(6, []),
  ]);
  expect([...snapshots.keys()]).toEqual(["1", "5", "6"]);
  expect(snapshots.get("1")?.entries).toEqual([{ ...before, id: "entry:0" }]);
  expect(snapshots.get("5")?.entries).toEqual([{ ...after, id: "entry:1" }]);
  expect(snapshots.get("6")?.entries).toEqual([]);
  expect(planSnapshots(mergeItems([plan(1, [before])], [plan(1, null)])).get("1")?.entries)
    .toEqual([{ ...before, id: "entry:0" }]);
});
