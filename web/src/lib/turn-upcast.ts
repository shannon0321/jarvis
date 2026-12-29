// Decode turn data from runtimes that predate facets. A supplied facet owns its classification.

import { closesOnArchive, legacyHarness, sessionHarnessBehavior } from "./harness-capabilities";
import type { Item, LoopInfo, Session } from "./types";
import type { ItemFacets, ToolFacet } from "./turn-model-wire";
import { describeTool } from "./tool-registry";
import { id, record } from "./wire-guards";

/** The runtime's facets for an item. An item from a node that predates facets gets only the tool facet its tool
 *  name and recorded outcome state; its text never classifies it. */
export function itemFacets(item: Item): ItemFacets {
  if (item.facets) return item.facets;
  return item.kind === "tool_use" || item.kind === "tool_result" ? { tool: legacyTool(item) } : {};
}

/** Select the active timer for the chat header and background panel. */
export function sessionTimer(session: Session | undefined): LoopInfo | undefined {
  const timers = session?.facets?.timers;
  if (!timers) return session?.loop;
  const task = timers.findLast((entry) => entry.status === "scheduled" || entry.status === "fired");
  if (!task) return undefined;
  return {
    kind: task.timer?.cron ? "cron" : "wakeup",
    prompt: task.timer?.prompt,
    reason: task.title,
    interval_seconds: task.timer?.interval_s,
    cron: task.timer?.cron,
    next_at: task.timer?.next_at,
    ticks: session?.loop?.ticks,
  };
}

/** Legacy CLI sentinels that mark an answer-text item as commentary or quiet
 *  heartbeat — it should not be treated as a visible reply in the transcript. */
export function isTransparentAnswer(item: Item): boolean {
  if (item.codex_heartbeat_quiet) return true;
  return item.facets ? item.facets.progress?.phase === "commentary" : Boolean(item.narration);
}

function legacyTool(item: Item): ToolFacet {
  const rawName = item.tool_name ?? "";
  const desc = describeTool(rawName);

  return {
    kind: desc.kind,
    name: desc.isCommand ? "Bash" : rawName,
    title: desc.title,
    status: item.kind === "tool_use" ? "running" : legacyToolResultStatus(item),
  };
}

function legacyToolResultStatus(item: Item): ToolFacet["status"] {
  const status = item.outcome?.status;
  if (status === "timed_out" || status === "cancelled") return "interrupted";
  if (item.is_error && status !== "background") return "failed";
  return status === "" ? undefined : status ?? "completed";
}

/** Earlier nodes wrote a routine restart as an info notice; untyped text provides no evidence of interrupted work. */
export function runtimeRestartPresentation(item: Item): "show" | "hide" | undefined {
  if (item.kind !== "notice") return;
  if (item.facets) {
    const { notice } = item.facets;
    if (notice?.code === "server_restart") return notice.severity === "warning" ? "show" : "hide";
    return;
  }
  if (/All your subagents and background tasks have been stopped due to server restart|The agent server restarted and stopped its background tasks|代理服务已重启，后台任务已停止/i.test(item.text ?? "")) return "hide"; // i18n-ignore: legacy runtime and catalog strings
}

const INTERACTIVE_UNHANDLED_REASONS = new Set([
  "unknown_server_request",
  "invalid_server_request",
  "invalid_questions",
  "unrecognized_control_request",
  "malformed_request",
]);

const INTERACTIVE_UNHANDLED_EVENT = /(?:^control_request(?:\.|$)|\/request(?:Approval|UserInput)$|\/elicitation\/|^elicitation\/|^session\/request_permission$|(?:Patch|Command)Approval$)/;

export function isUnhandledEventNotice(item: Item): boolean {
  const notice = item.facets?.notice;
  return notice?.code === "unknown_event" && Boolean(
    notice.args?.event || notice.args?.event_kind || notice.args?.type || notice.args?.reason ||
    notice.severity === "warning" || notice.severity === "error",
  );
}

/** Only unhandled interactive requests that may require user action break out of collapsed work groups as warnings. */
export function isInteractiveUnhandledEventNotice(item: Item): boolean {
  const notice = item.facets?.notice;
  if (notice?.code !== "unknown_event" || (notice.severity !== "warning" && notice.severity !== "error")) return false;
  const args = notice.args;
  if (args?.interactive === "true") return true;
  if (args?.reason && INTERACTIVE_UNHANDLED_REASONS.has(args.reason)) return true;
  const event = args?.event || args?.event_kind || args?.method || args?.type || item.facets?.native?.type || "";
  return INTERACTIVE_UNHANDLED_EVENT.test(event);
}

/** Normalize shell arguments recorded by older nodes. */
export function commandText(input: Record<string, unknown>): string {
  if (Array.isArray(input.command)) return input.command.join(" ");
  if (typeof input.command === "string") return input.command.trim();
  return typeof input.cmd === "string" ? input.cmd.trim() : "";
}

/** The hub's notice of a turn the user stopped: its typed code, or the exact marker older nodes wrote
 *  (turnmodel.LegacyInterrupted), never a word inside other text. */
export function interruptNotice(item: Item): boolean {
  if (item.kind !== "notice") return false;
  if (item.facets) return !item.facets.task && item.facets.notice?.code === "interrupted";
  return !item.task && item.text === LEGACY_INTERRUPTED;
}

const LEGACY_INTERRUPTED = "已中断"; // i18n-ignore: legacy transcript marker (turnmodel.LegacyInterrupted)

export function foregroundWork(session: Session | undefined): boolean {
  if (!session?.background_working) return true;
  return session.facets?.turn?.open ?? (session.state !== "idle" && !sessionHarnessBehavior(session).backgroundOnly);
}

export function takeoverAction(session: Session): boolean {
  const capability = session.capabilities?.takeover;
  if (capability) return !capability.released_desktop;
  return sessionHarnessBehavior(session).supportsTakeover === true;
}

export function runtimeQueue(session: Session): boolean {
  return session.source_kind === "runtime";
}

export function archiveClosesSession(session: Session): boolean {
  return closesOnArchive(session);
}

export function nativePermissionReason(agent: string | undefined): boolean {
  return Boolean(agent && !legacyHarness(agent).standardModes);
}

export function engineHandoffSupported(agent: string): boolean {
  return agent !== "" && legacyHarness(agent).handoff !== undefined;
}

/** Codex can export an opaque Fernet token instead of a readable subagent instruction. */
export function codexTaskText(value: unknown): string | undefined {
  if (typeof value !== "string") return;
  const text = value.trim();
  if (text && !/^gAAAAAB[A-Za-z0-9_-]{73,}={0,2}$/.test(text)) return value;
}

/** Native task names can be either a name or a path in a Codex launch receipt. */
export function codexTaskName(value: unknown): string | undefined {
  return codexTaskText(codexTaskText(value)?.trim().split("/").filter(Boolean).at(-1));
}

const LAUNCHED = /(?:running in background with ID:?|running as a background task with task id:?|agentId:|Monitor started \(task:?|moved to the background \(ID:?)\s*([A-Za-z0-9_/-]+)/i;

export function launchedTaskID(text: string): string | undefined {
  return LAUNCHED.exec(text)?.[1];
}

export function taskIdentity(item: Item): string | undefined {
  return item.facets?.task?.id || item.facets?.tool?.task_id || item.task?.task_id ||
    (item.kind === "tool_result" ? launchedTaskID(item.text ?? "") : undefined);
}

export interface ChildActivity {
  sid?: string;
  thread?: string;
  event?: string;
  prompt?: string;
  taskName?: string;
}

/** Decode the launch separately from later reports. Messaging a child carries its
 *  address too, but cannot establish a launch or complete one. */
export function childActivity(use: Item, result?: Item): ChildActivity | undefined {
  const input = use.tool_input;
  const facet = use.facets?.subagent;
  const receipt = result?.facets?.subagent;
  const subagent = facet ?? receipt;
  const prompt = codexTaskText(input?.prompt) ?? codexTaskText(input?.message);
  if (subagent) {
    const sid = receipt?.session_id || facet?.session_id;
    const relation = subagent.relation;
    if (relation !== "spawn" && relation !== "result" && relation !== "cancel") return { sid };
    const launch = relation === "spawn" || (!facet && itemFacets(use).tool?.kind === "agent");
    const event = launch ? "started" : subagent.status ?? relation;
    return { sid, thread: receipt?.id || subagent.id, event, prompt, taskName: codexTaskName(subagent.name ?? input?.task_name) };
  }
  const event = input?.event;
  const thread = input?.agent_thread_id;
  if (typeof thread === "string" && typeof event === "string") {
    return { thread, event, prompt, taskName: codexTaskName(input?.task_name) };
  }
  if (result?.is_error) return;
  if ((use.facets?.native?.name ?? use.tool_name) === "spawn_agent") {
    const legacy = legacyCodexLaunchReceipt(result?.text);
    const thread = id(legacy?.agent_id) ? legacy.agent_id : id(legacy?.agent_thread_id) ? legacy.agent_thread_id : undefined;
    const taskName = codexTaskName(legacy?.task_name) ?? codexTaskName(input?.task_name);
    if (thread || taskName) return { thread, taskName, event: "started", prompt };
  }
}

function legacyCodexLaunchReceipt(text: string | undefined): Record<string, unknown> | undefined {
  if (!text) return;
  try {
    const value: unknown = JSON.parse(text);
    if (record(value)) return value;
  } catch {
    // Older tool results can contain prose instead of a launch receipt.
  }
}
