import { segmentRef, toolReference } from "./tool-association";
import type { Item } from "./types";

const LAUNCHED = /(?:running in background with ID:?|running as a background task with task id:?|agentId:|Monitor started \(task:?|moved to the background \(ID:?)\s*([A-Za-z0-9_/-]+)/i;

export function launchedTaskID(text: string): string | undefined {
  return LAUNCHED.exec(text)?.[1];
}

export function isEmptyLifecycleNotice(it: Item): boolean {
  const task = it.facets?.task;
  return it.kind === "notice" && !it.compact && !it.wake && !it.task && !it.facets?.subagent &&
    !task?.title && !task?.command && !task?.output_file && !(it.text ?? "").trim() && it.facets?.notice?.code !== "unknown_event";
}

export function taskIdentity(item: Item): string | undefined {
  return item.facets?.task?.id || item.facets?.tool?.task_id || item.task?.task_id ||
    (item.kind === "tool_result" ? launchedTaskID(item.text ?? "") : undefined);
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
export function taskCalls(items: Item[]): Map<string, string> {
  const byTask = new Map<string, string>();
  for (const item of items) {
    if (item.kind !== "tool_use" && item.kind !== "tool_result" && !item.task?.tool_use_id) continue;
    const call = taskLaunchReference(item);
    const task = taskKey(item);
    if (call && task) byTask.set(task, call);
  }
  const calls = new Map<string, string>();
  for (const item of items) {
    const task = taskKey(item);
    const call = taskLaunchReference(item) || (task ? byTask.get(task) : undefined);
    if (call && (item.task || item.facets?.task || item.facets?.subagent || item.kind === "tool_result")) calls.set(item.id, call);
  }
  return calls;
}

/** Only legacy agent notices whose launching call is loaded disappear into that call's disclosure. */
export function attachedAgentNotices(items: Item[]): Set<string> {
  if (!items.some((item) => item.kind === "notice" && (item.task?.kind ?? item.facets?.task?.kind) === "agent")) return new Set();
  const launches = new Set(items.filter((i) => i.kind === "tool_use" && (i.tool_name === "Agent" || i.tool_name === "Task" || i.tool_name === "invoke_subagent")).map((i) => i.tool_use_id));
  const calls = taskCalls(items);
  return new Set(items.filter((i) => i.kind === "notice" && (i.task?.kind ?? i.facets?.task?.kind) === "agent" && Boolean(calls.get(i.id)) && launches.has(calls.get(i.id))).map((i) => i.id));
}
