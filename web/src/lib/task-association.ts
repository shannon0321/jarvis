import { isSubagentLifecycle, nativeReference, segmentRef, toolAssociations, toolReference, type ToolAssociations } from "./tool-association";
import type { Item } from "./types";
import { taskIdentity } from "./turn-upcast";
export { launchedTaskID, taskIdentity } from "./turn-upcast";

export function isEmptyLifecycleNotice(it: Item): boolean {
  const task = it.facets?.task;
  return it.kind === "notice" && !it.compact && !it.wake && !it.task && !it.facets?.subagent &&
    !task?.title && !task?.command && !task?.output_file && !(it.text ?? "").trim() && it.facets?.notice?.code !== "unknown_event";
}

function taskKey(item: Item): string | undefined {
  const id = item.facets?.subagent?.id || taskIdentity(item);
  return id ? segmentRef(item, id) : undefined;
}

function taskLaunchReference(item: Item): string | undefined {
  const launch = item.task?.tool_use_id;
  // The tool result of a completion notification can have its own call ID.
  return launch ? segmentRef(item, launch) : toolReference(item);
}

/** Resolve task notices by explicit call reference or by the ID published by their launch. */
export function taskCalls(items: Item[], links?: ToolAssociations): Map<string, string> {
  const byTask = new Map<string, string>();
  for (const item of items) {
    if (item.kind !== "tool_use" && item.kind !== "tool_result" && !item.task?.tool_use_id) continue;
    const call = taskLaunchReference(item);
    const task = taskKey(item);
    if (call && task) byTask.set(task, call);
  }
  const calls = new Map<string, string>();
  for (const item of items) {
    if (isSubagentLifecycle(item)) {
      links ??= toolAssociations(items);
      const owner = links.owners.get(item.id);
      const use = owner && links.byItem.get(owner);
      const call = use && nativeReference(use);
      if (call) calls.set(item.id, call);
      continue;
    }
    const task = taskKey(item);
    const call = taskLaunchReference(item) || (task ? byTask.get(task) : undefined);
    if (call && (item.task || item.facets?.task || item.facets?.subagent || item.kind === "tool_result")) calls.set(item.id, call);
  }
  return calls;
}

/** Only legacy agent notices whose launching call is loaded disappear into that call's disclosure. */
export function attachedAgentNotices(items: Item[], links?: ToolAssociations): Set<string> {
  if (!items.some((item) => item.kind === "notice" && (item.task?.kind ?? item.facets?.task?.kind) === "agent")) return new Set();
  const launches = new Set(items.filter((i) => i.kind === "tool_use" && (i.tool_name === "Agent" || i.tool_name === "Task" || i.tool_name === "invoke_subagent")).map(nativeReference));
  const calls = taskCalls(items, links);
  return new Set(items.filter((i) => i.kind === "notice" && (i.task?.kind ?? i.facets?.task?.kind) === "agent" && Boolean(calls.get(i.id)) && launches.has(calls.get(i.id))).map((i) => i.id));
}
