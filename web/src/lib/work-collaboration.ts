// Receipt and session presentation are needed only when the collaboration card opens.
import { unwrapToolCall } from "./a2a-cards";
import { workProcessAddress } from "./persona-action-cards";
import { toolString as str } from "./persona-tool-address";
import { parseEmbeddedJsonObject } from "./persona-tool-call";
import { withoutModelOnlyBlocks } from "./transcript-prose";
import type { Step } from "./timeline-types";
import { hasDispatchReceipt, workReceipt, workSendTarget, workToolFailed } from "./work-actions";
import { decodeSessionAddress } from "./session-address";
import { isSendDelivery, type SendDelivery } from "./work-receipt";

type SendStatus = "sending" | "unknown" | SendDelivery;

function isSendStatus(status: string): status is SendStatus {
  return status === "sending" || isSendDelivery(status);
}

function canAnchor(status: SendStatus): boolean {
  return status === "visible" || status === "delivered" || status === "delivering" || status === "waiting";
}

export type A2ACall =
  | {
      kind: "create";
      id: string;
      toolUseId?: string;
      prompt: string;
      machineId?: string;
      sessionId?: string;
      title?: string;
      launcher?: string;
      at?: string;
      model?: string;
      tier?: string;
      effort?: string;
      note?: string;
      state: "starting" | "started" | "failed" | "unknown";
      error?: string;
    }
  | {
      kind: "send";
      id: string;
      toolUseId?: string;
      text: string;
      machineId?: string;
      sessionId: string;
      resolvedTarget?: boolean;
      title?: string;
      launcher?: string;
      at?: string;
      agentSend?: boolean;
      todoId?: string;
      /** A task waiting behind this to-do for its busy Agent; it goes by itself once that closes. */
      queuedBehind?: string;
      delivery: SendStatus;
      reason?: string;
      note?: string;
      error?: string;
    };

export function parseResultJson(text?: string): Record<string, unknown> | null {
  if (!text) return null;
  const receipt = parseEmbeddedJsonObject(text.split("\nPersona delivery: ").at(-1) ?? text);
  if (!receipt) return null;
  if (receipt.structuredContent && typeof receipt.structuredContent === "object" && !Array.isArray(receipt.structuredContent)) {
    return receipt.structuredContent as Record<string, unknown>;
  }
  const blocks = receipt.content;
  if (Array.isArray(blocks)) {
    for (const block of blocks) {
      const value = parseEmbeddedJsonObject(str(block?.text));
      if (value) return value;
    }
  }
  return receipt;
}

function cleanError(text?: string): string | undefined {
  const cleaned = withoutModelOnlyBlocks(text ?? "").replace(/\s+/g, " ").trim();
  return cleaned ? cleaned.slice(0, 240) : undefined;
}

function cleanBodyText(text: string): string {
  return withoutModelOnlyBlocks(text).trim();
}

/** A message to an external Agent (`peer:<id>`) or to a task delegated to one (`xa2a_…`): the Agent and, once the hub
 *  answered with it, the delegation. Neither is a session of this installation's. */
export interface ExternalTarget { peer?: string; task?: string }

/** `address`: what the message went to; `result`: the call's result text, the hub's answer. */
export function externalTarget(address: string, result: string | undefined): ExternalTarget | undefined {
  if (!/^(peer:|xa2a_)/.test(address)) return;
  const receipt = parseResultJson(result);
  const peer = [str(receipt?.session_id), address].find((id) => id.startsWith("peer:"))?.slice("peer:".length).split("#")[0];
  const task = [str(receipt?.task_id), address].find((id) => /^xa2a_[\w-]+$/.test(id));
  return { peer, task };
}

/** Extracts structured card state from an `a2a_create` or `a2a_send` tool step. */
export function parseA2ACall(step: Extract<Step, { kind: "tool" }>, fallbackMid?: string, unwrapped = unwrapToolCall(step.use)): A2ACall | null {
  const facet = step.result?.facets?.collaboration ?? step.use.facets?.collaboration;
  const projected = unwrapped && unwrapped.kind !== facet?.kind ? undefined : facet;
  const failed = workToolFailed(step.result) || facet?.status === "failed";
  const ids = { id: step.id, toolUseId: step.use.tool_use_id };
  const call = workProcessAddress(step.use);
  const result = step.result;
  if (call?.name === "agent_send" || unwrapped?.tool === "agent_send") {
    const receipt = workReceipt(step, call);
    const send = receipt?.kind === "send" ? receipt : undefined;
    const legacy = receipt !== null && (!result || !hasDispatchReceipt(result)) && call?.name === "agent_send";
    const preview = legacy && projected?.kind === "send" ? projected : undefined;
    const args = unwrapped?.args;
    const target = workSendTarget(step);
    // the call's own facet says "sending" until a receipt replaces it: a returned call is no longer sending
    const projectedStatus = preview && isSendStatus(preview.status) && !(result && preview.status === "sending") ? preview.status : undefined;
    const delivery = send?.delivery ?? (workToolFailed(result) ? "failed" : projectedStatus ?? (result ? "unknown" : "sending"));
    const inputId = send?.inputId ?? preview?.input_id;
    const text = send?.todoId ? str(args?.text) || preview?.text : preview?.text ?? str(args?.text);
    const requestedSession = str(args?.session_id);
    const address = target ?? (send?.sessionId ? decodeSessionAddress(send.machineId, send.sessionId) : undefined) ??
      (requestedSession.includes("/") ? decodeSessionAddress(undefined, requestedSession) : undefined) ??
      decodeSessionAddress(preview?.target_machine ?? str(args?.machine_id), preview?.target_session_id ?? requestedSession);
    return {
      ...ids, kind: "send", agentSend: true, todoId: send?.todoId, queuedBehind: send?.queuedBehind, delivery,
      text: cleanBodyText(text ?? ""),
      machineId: address.machineId ?? fallbackMid,
      sessionId: address.sessionId ?? "",
      ...(target ? { resolvedTarget: true } : {}),
      title: target?.title ?? send?.title ?? preview?.title ?? (str(args?.title) || undefined),
      launcher: send?.launcher ?? preview?.launcher ?? (str(args?.launcher) || undefined),
      at: inputId && canAnchor(delivery) ? `input:${inputId}` : undefined,
      reason: send?.reason ?? preview?.reason, note: send?.note,
      error: delivery === "failed" ? cleanError(send?.note ?? preview?.error ?? result?.text) : undefined,
    };
  }
  if (projected?.kind === "create") {
    return {
      ...ids, kind: "create", prompt: cleanBodyText(projected.text ?? ""),
      machineId: projected.target_machine, sessionId: projected.target_session_id, title: projected.title,
      launcher: projected.launcher, at: projected.input_id ? `input:${projected.input_id}` : undefined, state: failed ? "failed" : projected.status === "started" ? "started" : "starting",
      error: cleanError(projected.error ?? (failed ? step.result?.text : undefined)),
    };
  }
  if (projected?.kind === "send") {
    const { status } = projected;
    const delivery = failed ? "failed" : isSendStatus(status) && !(result && status === "sending") ? status : result ? "unknown" : "sending";
    return {
      ...ids, kind: "send", text: cleanBodyText(projected.text ?? ""), machineId: projected.target_machine,
      sessionId: projected.target_session_id ?? "", title: projected.title, launcher: projected.launcher,
      at: projected.input_id && canAnchor(delivery) ? `input:${projected.input_id}` : undefined,
      delivery, reason: projected.reason, error: cleanError(projected.error ?? (failed ? step.result?.text : undefined)),
    };
  }
  if (!unwrapped) return null;
  const { kind, args, tool } = unwrapped;
  const out = result && !failed ? parseResultJson(result.text) : null;
  const rawAt = str(out?.at);
  const inputId = str(out?.input_id) || (rawAt.startsWith("input:") ? rawAt.slice(6) : "");

  if (kind === "create") {
    const prompt = cleanBodyText(str(args.prompt) || str(args.text));
    const machineId = str(out?.machine_id) || str(args.machine_id) || fallbackMid || undefined;
    const legacy = !failed && /^Started on .+?: session ([A-Za-z0-9_-]+),/.exec(result?.text?.trim() ?? "");
    const sessionId = str(out?.session_id) || str(args.session_id) || (legacy ? legacy[1] : undefined);
    const title = str(out?.title) || str(args.title) || undefined;
    const launcher = str(out?.launcher) || str(args.launcher) || undefined;
    const model = str(args.model) || undefined;
    const tier = str(args.tier) || undefined;
    const effort = str(args.effort) || undefined;
    const note = str(out?.note) || undefined;
    if (failed) {
      return {
        kind: "create", id: step.id, toolUseId: step.use.tool_use_id, prompt, machineId,
        launcher, model, tier, effort, state: "failed", error: cleanError(result?.text),
      };
    }
    return {
      kind: "create",
      id: step.id,
      toolUseId: step.use.tool_use_id,
      prompt,
      machineId,
      sessionId,
      title,
      launcher,
      model,
      tier,
      effort,
      note,
      at: inputId ? `input:${inputId}` : undefined,
      state: sessionId ? "started" : result ? "unknown" : "starting",
    };
  }

  const text = cleanBodyText(tool === "interaction_answer" && args.answers ? (JSON.stringify(args.answers) ?? "") : str(args.text));
  const sessionId = str(out?.session_id) || str(args.session_id);
  const machineId = str(out?.machine_id) || str(args.machine_id) || undefined;
  const title = str(out?.title) || str(args.title) || undefined;
  const launcher = str(out?.launcher) || str(args.launcher) || undefined;
  const note = str(out?.note) || undefined;
  if (failed) {
    return {
      kind: "send", id: step.id, toolUseId: step.use.tool_use_id, text, machineId: machineId || fallbackMid,
      sessionId, title, launcher, delivery: "failed", error: cleanError(result?.text),
    };
  }
  const rawDelivery = str(out?.delivery);
  const legacy = result?.text?.trim() ?? "";
  const delivery: Extract<A2ACall, { kind: "send" }>["delivery"] = !result
    ? "sending"
    : isSendStatus(rawDelivery)
      ? rawDelivery
      : /^(The user declined|.*nothing was sent)/.test(legacy)
        ? "failed"
        : /^Queued for /.test(legacy) ? "waiting" : "unknown";
  return {
    kind: "send",
    id: step.id,
    toolUseId: step.use.tool_use_id,
    text,
    machineId,
    sessionId,
    title,
    launcher,
    at: inputId && canAnchor(delivery) ? `input:${inputId}` : undefined,
    reason: str(out?.reason) || undefined,
    delivery,
    note,
    ...(delivery === "failed" ? { error: note || cleanError(result?.text) } : {}),
  };
}

/** Shortens a raw prompt into a clean fallback title when a newly created peer session has no title yet. */
export function promptHeadline(prompt: string, max = 56): string {
  const first = prompt.split(/\r?\n/).map((l) => l.replace(/^[#>*\-\s]+/, "").trim()).find(Boolean) ?? "";
  const chars = Array.from(first);
  return chars.length <= max ? chars.join("") : `${chars.slice(0, max - 1).join("")}…`;
}
