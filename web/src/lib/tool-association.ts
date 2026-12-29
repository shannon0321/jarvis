import type { Item } from "./types";
import { launchesChild, taskIdentity } from "./turn-upcast";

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
  return [nativeReference(item), parentReference(item), childReference(item), item.facets?.subagent?.session_id].filter((ref) => ref !== undefined);
}

export function isSubagentLifecycle(item: Item): boolean {
  const relation = item.facets?.subagent?.relation;
  return item.kind === "notice" && (relation === "spawn" || relation === "result" || relation === "cancel");
}

function rememberCall(index: Map<string, string | null>, ref: string, id: string) {
  index.set(ref, index.has(ref) && index.get(ref) !== id ? null : id);
}

/** An exact item reference takes priority. Native references stay within their history segment and must be unambiguous. */
export function toolAssociations(items: Item[]) {
  const byItem = new Map<string, Item>();
  const calls = new Map<string, string | null>();
  const nativeTurns = new Map<string, Map<string, string | null>>();
  const children = new Map<string, string | null>();
  const sessions = new Map<string, string>();
  const childSessions = new Map<string, string>();
  const owners = new Map<string, string>();
  const results = new Map<string, Item>();
  const images = new Map<string, Item[]>();

  // The paired result can supply the public address or replace a provisional one.
  // A later report may carry only a native id. Keep the address alongside the call.
  function bindChild(call: string, item: Item) {
    const facet = item.facets?.subagent;
    if (!facet) {
      // A typed report can follow a receipt from a runtime that only supplied a task id.
      const use = item.kind === "tool_result" && byItem.get(call);
      const legacy = use && launchesChild(use) && taskIdentity(item);
      if (legacy) rememberCall(children, segmentRef(item, legacy), call);
      return;
    }
    const prior = childSessions.get(call);
    const sid = facet.session_id;
    if (sid) childSessions.set(call, sid);
    if (item.kind !== "notice" && facet.relation !== "spawn" && !(item.kind === "tool_result" && facet.relation === "result")) return;
    const child = childReference(item);
    if (child) rememberCall(children, child, call);
    if (!sid) return;
    if (prior && sessions.get(prior) === call) sessions.delete(prior);
    sessions.set(sid, call);
  }

  for (const item of items) {
    const facet = item.facets?.subagent;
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
      bindChild(item.id, item);
      continue;
    }
    if (!life && item.kind !== "tool_result" && item.kind !== "image") continue;
    const parent = item.kind === "image" ? undefined : parentReference(item);
    const ref = life && item.task?.tool_use_id ? segmentRef(item, item.task.tool_use_id) : native ?? parent;
    const exact = item.kind === "tool_result" && parent && byItem.has(parent) ? parent
      : ref && byItem.has(ref) ? ref : undefined;
    const inTurn = ref && turn ? nativeTurns.get(ref)?.get(turn) : undefined;
    const only = ref ? calls.get(ref) : undefined;
    const onlyTurn = only ? byItem.get(only)?.facets?.turn_id : undefined;
    const match = !turn || !onlyTurn || turn === onlyTurn ? only : undefined;
    let call = exact ?? (inTurn === undefined ? match : inTurn);
    if (life) {
      const sid = facet?.session_id;
      const child = childReference(item);
      call = (sid && sessions.get(sid)) || call || (child && children.get(child));
      const known = call && childSessions.get(call);
      if (sid && known && sid !== known) call = undefined;
      bindChild(call || item.id, item);
    }
    if (!call) continue;
    if (item.kind === "tool_result") bindChild(call, item);
    owners.set(item.id, call);
    if (item.kind === "image") {
      const list = images.get(call);
      if (list) list.push(item);
      else images.set(call, [item]);
    } else if (item.kind === "tool_result" || item.facets?.subagent?.relation !== "spawn") {
      results.set(call, item);
    }
  }
  return { owners, results, images, childSessions, byItem };
}

export type ToolAssociations = ReturnType<typeof toolAssociations>;
