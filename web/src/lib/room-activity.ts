// A room turn's work is visible only to this owner. The heading and the receipt on the rail use the same evidence.
import { t } from "../i18n";
import { workToolFailed } from "./tool-outcome";
import { personaCall } from "./turn-labels";
import { completeWorkResult, type WorkCallOutcomes } from "./work-actions";
import type { ToolStep, WorkGroupNode } from "./work-groups";
import type { WorkOperation } from "./work-operation";
import { presentWorkStep, type StepPresentation } from "./work-step";

interface ActivityLabel {
  label: string;
  attention?: "failed" | "waiting" | "stopped";
}

export interface RoomReceipt extends ActivityLabel {
  main: boolean;
  status: string;
  delivered?: boolean;
}

export interface RoomActivity extends ActivityLabel {
  steps: Map<string, StepPresentation>;
  receipts: Map<string, RoomReceipt>;
}

function stopped(step: ToolStep): string | undefined {
  switch (step.result?.outcome?.status ?? step.result?.facets?.tool?.status) {
    case "interrupted": return t("chat-actionrow.status_interrupted");
    case "blocked":
    case "denied": return t("chat-actionrow.status_denied");
  }
}

function sendReceipt(step: ToolStep, op: WorkOperation, live: boolean): RoomReceipt | undefined {
  if (op.card !== "collaboration" || op.kind !== "agent_send" || op.call.kind !== "send") return;
  const { call, outcome, evidence } = op;
  const main = Boolean(call.agentSend && call.sessionId === "main");
  const stop = stopped(step);
  if (stop) return { main, label: stop, status: stop, attention: "stopped" };
  if (outcome === "failed") return { main, label: t("rooms.message_failed"), status: t("chat-a2acard.failed"), attention: "failed" };
  if (outcome === "expired" || outcome === "held") {
    const label = t(`chat-a2acard.${outcome}`);
    return { main, label, status: label, attention: outcome === "expired" ? "failed" : "waiting" };
  }
  if (outcome === "waiting" || call.queuedBehind) {
    return { main, label: t("rooms.message_queued"), status: t("chat-a2acard.waiting"), attention: "waiting" };
  }
  if (live && (outcome === "pending" || outcome === "delivering")) {
    return { main, label: main ? t("rooms.notifying_main") : t("rooms.sending"), status: t("rooms.sending") };
  }
  // A2A carries its input anchor on the collaboration result, independently of agent_send's work receipt.
  const peer = !call.agentSend && evidence === "missing" && call.at && call.sessionId && step.result &&
    completeWorkResult(step.use, step.result);
  if ((outcome === "delivered" || outcome === "visible") && (evidence === "structured" || evidence === "legacy" || peer)) {
    const notified = main && evidence === "structured";
    return { main: notified, delivered: true, label: notified ? t("rooms.notified_main") : t("rooms.message_sent"), status: t("rooms.delivered") };
  }
  const label = t("chat-a2acard.delivery_unconfirmed");
  return { main, label, status: label, attention: "waiting" };
}

export function roomActivity(group: WorkGroupNode, calls: WorkCallOutcomes): RoomActivity {
  const steps = new Map<string, StepPresentation>(), receipts = new Map<string, RoomReceipt>();
  let notice: RoomReceipt | undefined, issue: ActivityLabel | undefined;
  let checked = false, checking = false;
  for (const child of group.children) {
    if (child.kind !== "step") continue;
    const { step } = child;
    const view = presentWorkStep(step, {});
    steps.set(step.id, view);
    if (step.kind === "fold" && step.item.fold?.errors) {
      issue = { label: t("rooms.step_failed"), attention: "failed" };
    }
    if (step.kind !== "tool" || calls.healedIds.has(step.id)) continue;
    const receipt = view.kind === "work_operation" && sendReceipt(step, view.operation, group.live);
    if (receipt) {
      receipts.set(step.id, receipt);
      if (receipt.attention === "failed" || !notice?.attention) notice = receipt;
      continue;
    }
    const did = personaCall(step.use)?.tool.did;
    if (workToolFailed(step.result)) {
      const stop = stopped(step);
      if (!stop) issue = { label: did === "chat_change" ? t("rooms.message_failed") : t("rooms.step_failed"), attention: "failed" };
      else issue ??= { label: stop, attention: "stopped" };
    } else if (did === "chat") {
      checking = !step.result;
      checked ||= Boolean(step.result);
    }
  }
  if (notice?.attention === "failed") issue = notice;
  if (issue) return { steps, receipts, label: issue.label, attention: issue.attention };
  if (notice) {
    const label = checked && notice.main && notice.delivered ? t("rooms.checked_notified") : notice.label;
    return { steps, receipts, label, attention: notice.attention };
  }
  const label = group.live ? checking ? t("rooms.checking") : t("rooms.working")
    : checked ? t("rooms.checked") : t("lib-work-groups.work");
  return { steps, receipts, label };
}
