import type { Item } from "./types";
import { childActivity, itemFacets, taskIdentity, type ChildActivity } from "./turn-upcast";

export function segmentRef(item: Item, id: string): string {
  const namespace = /^segment:[^:]+:/.exec(item.id)?.[0];
  return namespace && !id.startsWith(namespace) ? namespace + id : id;
}

export function toolReference(item: Item): string | undefined {
  return nativeReference(item) || parentReference(item);
}

function parentReference(item: Item): string | undefined {
  const parent = item.facets?.parent_id;
  return parent ? segmentRef(item, parent) : undefined;
}

export function nativeReference(item: Item): string | undefined {
  return item.tool_use_id ? segmentRef(item, item.tool_use_id) : undefined;
}

function childReference(item: Item): string | undefined {
  const id = item.facets?.subagent?.id;
  return id ? segmentRef(item, id) : undefined;
}

/** References that can reach back into the retained timeline prefix. */
export function toolReferences(item: Item): string[] {
  const task = taskIdentity(item);
  return [nativeReference(item), parentReference(item), childReference(item), item.facets?.subagent?.session_id,
    task && segmentRef(item, task), item.task?.tool_use_id && segmentRef(item, item.task.tool_use_id)].filter((ref) => ref !== undefined);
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
  const activities = new Map<string, ChildActivity>();
  const owners = new Map<string, string>();
  const results = new Map<string, Item>();
  const images = new Map<string, Item[]>();

  // The result can finalize the address. Only a launch owns subsequent reports.
  function bindChild(use: Item, result?: Item) {
    const activity = childActivity(use, result);
    if (!activity) {
      if (result?.is_error) {
        activities.delete(use.id);
        return;
      }
      // A legacy agentId also appears on foreground reports. It can link a later
      // notice without changing a completed result into a background launch.
      const legacy = result && itemFacets(use).tool?.kind === "agent" && taskIdentity(result);
      if (legacy) rememberCall(children, segmentRef(use, legacy), use.id);
      return;
    }
    const prior = activities.get(use.id);
    activities.set(use.id, activity);
    if (activity.event !== "started") return;
    const { sid, thread } = activity;
    if (thread) rememberCall(children, segmentRef(use, thread), use.id);
    if (prior?.sid && sessions.get(prior.sid) === use.id) sessions.delete(prior.sid);
    if (sid) sessions.set(sid, use.id);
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
      bindChild(item);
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
      const launch = call ? activities.get(call) : undefined;
      if (sid && launch?.sid && sid !== launch.sid) call = undefined;
      if (!call) bindChild(item);
      else if (launch?.event === "started" && sid && !launch.sid) {
        launch.sid = sid;
        sessions.set(sid, call);
      }
    }
    if (!call) continue;
    if (item.kind === "tool_result") bindChild(byItem.get(call)!, item);
    owners.set(item.id, call);
    if (item.kind === "image") {
      const list = images.get(call);
      if (list) list.push(item);
      else images.set(call, [item]);
    } else if (item.kind === "tool_result" || item.facets?.subagent?.relation !== "spawn") {
      results.set(call, item);
    }
  }
  return { owners, results, images, activities, byItem };
}

export type ToolAssociations = ReturnType<typeof toolAssociations>;
