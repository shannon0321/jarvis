import type { Item } from "./types";

export function segmentRef(item: Item, id: string): string {
  const namespace = /^segment:[^:]+:/.exec(item.id)?.[0];
  return namespace && !id.startsWith(namespace) ? namespace + id : id;
}

export function toolReference(item: Item): string | undefined {
  return item.tool_use_id || parentReference(item);
}

function parentReference(item: Item): string | undefined {
  const parent = item.facets?.parent_id;
  return parent ? segmentRef(item, parent) : undefined;
}

function nativeReference(item: Item): string | undefined {
  return item.tool_use_id ? segmentRef(item, item.tool_use_id) : undefined;
}

function childReference(item: Item): string | undefined {
  const id = item.facets?.subagent?.id;
  return id ? segmentRef(item, id) : undefined;
}

/** References that can reach back into the retained timeline prefix. */
export function toolReferences(item: Item): string[] {
  return [nativeReference(item), parentReference(item), childReference(item)].filter((ref) => ref !== undefined);
}

export function isSubagentLifecycle(item: Item): boolean {
  const relation = item.facets?.subagent?.relation;
  return item.kind === "notice" && (relation === "spawn" || relation === "result" || relation === "cancel");
}

function rememberCall(index: Map<string, string | null>, ref: string, id: string) {
  index.set(ref, index.has(ref) ? null : id);
}

/** An exact item reference takes priority. Native references stay within their history segment and must be unambiguous. */
export function toolAssociations(items: Item[]) {
  const byItem = new Map<string, Item>();
  const calls = new Map<string, string | null>();
  const nativeTurns = new Map<string, Map<string, string | null>>();
  const children = new Map<string, string>();
  const owners = new Map<string, string>();
  const results = new Map<string, Item>();
  const images = new Map<string, Item[]>();

  for (const item of items) {
    const child = childReference(item);
    const life = isSubagentLifecycle(item);
    const native = nativeReference(item);
    const turn = item.facets?.turn_id;
    if (item.kind === "tool_use") {
      byItem.set(item.id, item);
      if (native) {
        rememberCall(calls, native, item.id);
        if (turn) {
          const byTurn = nativeTurns.get(native) ?? new Map<string, string | null>();
          rememberCall(byTurn, turn, item.id);
          nativeTurns.set(native, byTurn);
        }
      }
      if (child && item.facets?.subagent?.relation === "spawn") children.set(child, item.id);
      continue;
    }
    if (!life && item.kind !== "tool_result" && item.kind !== "image") continue;
    const parent = item.kind === "image" ? undefined : parentReference(item);
    const ref = native ?? parent;
    const exact = item.kind === "tool_result" && parent && byItem.has(parent) ? parent
      : ref && byItem.has(ref) ? ref : undefined;
    const inTurn = ref && turn ? nativeTurns.get(ref)?.get(turn) : undefined;
    const only = ref ? calls.get(ref) : undefined;
    const onlyTurn = only ? byItem.get(only)?.facets?.turn_id : undefined;
    const match = !turn || !onlyTurn || turn === onlyTurn ? only : undefined;
    const call = (exact ?? (inTurn === undefined ? match : inTurn)) ??
      (life && child ? children.get(child) : undefined);
    if (!call) {
      if (life && child) children.set(child, item.id);
      continue;
    }
    owners.set(item.id, call);
    if (item.kind === "image") {
      const list = images.get(call);
      if (list) list.push(item);
      else images.set(call, [item]);
    } else if (item.kind === "tool_result" || item.facets?.subagent?.relation !== "spawn") {
      results.set(call, item);
    }
  }
  return { owners, results, images };
}

export type ToolAssociations = ReturnType<typeof toolAssociations>;
