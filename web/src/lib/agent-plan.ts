import type { PlanEntry } from "./turn-model-wire";
import type { Item } from "./types";
import { toolAssociations } from "./tool-association";
import { workToolFailed } from "./tool-outcome";

export interface PlanSnapshot {
  entries: PlanEntry[];
  order: number;
}

export function isPlanEntry(entry: unknown): entry is PlanEntry {
  if (!entry || typeof entry !== "object") return false;
  const { id, title, status, active_form } = entry as Partial<PlanEntry>;
  return typeof title === "string" && typeof status === "string" &&
    (id === undefined || typeof id === "string") && (active_form === undefined || typeof active_form === "string");
}

export function hasPlanEntries(entries: unknown): boolean {
  return Array.isArray(entries) && (!entries.length || entries.some(isPlanEntry));
}

export function isPlanItem(item: Item): boolean {
  return Boolean(item.facets?.plan || item.facets?.tool?.kind === "plan");
}

/** Project the standard plan channel in transcript order, including snapshots carried by tool receipts. */
export function planSnapshots(items: Item[], offset = 0, links = toolAssociations(items)): Map<string, PlanSnapshot> {
  const snapshots = new Map<string, PlanSnapshot>();
  const entries = new Map<string, PlanEntry>();
  for (const [order, item] of items.entries()) {
    const plan = item.facets?.plan;
    if (plan?.mode !== "replace" && plan?.mode !== "merge") continue;
    const receipt = item.kind === "tool_use" ? links.results.get(item.id) : undefined;
    if (workToolFailed(item) || (receipt && (workToolFailed(receipt) || receipt.facets?.plan))) continue;
    if (!hasPlanEntries(plan.entries)) continue;
    if (plan.mode === "replace") entries.clear();
    plan.entries.forEach((entry, i) => {
      if (!isPlanEntry(entry)) return;
      const id = entry.id ?? `entry:${i}`;
      if (entry.status === "cancelled") entries.delete(id);
      else entries.set(id, { ...entry, id });
    });
    const anchor = (item.kind === "tool_result" ? links.owners.get(item.id) : undefined) ?? item.id;
    snapshots.set(anchor, { entries: [...entries.values()], order: order + offset });
  }
  return snapshots;
}
