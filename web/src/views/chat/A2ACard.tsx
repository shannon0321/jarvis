import { memo } from "react";
import { t } from "../../i18n";
import { sessionIDEngine } from "../../lib/agent-kind";
import { useAgentTitle } from "../../lib/agent-title";
import { useAssistantName } from "../../lib/assistant-identity";
import { directly } from "../../lib/handoff";
import type { RoomReceipt } from "../../lib/room-activity";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import { useStore } from "../../lib/store";
import { mediaMatches, PHONE } from "../../lib/viewport";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { WorkProcessCard } from "../../ui/WorkProcessCard";
import { decodeSessionAddress, resolveA2ASession } from "../../lib/session-address";
import type { WorkOperation } from "../../lib/work-operation";
import { DispatchFailureRow } from "./WorkToolCard";

/** What to check after a refused send: by its refusal code, else the code its words name (legacySendRefusal). */
/** What a refused send says: its code's copy, else why it was refused, else what to check. */
function failureHint(code: string | undefined, reason: string | undefined) {
  switch (code) {
    case "direct_owner_input_required":
      return t("lib-api.direct_owner_input_required");
    case "leader_busy":
      return t("chat-a2acard.busy");
    case "leader_changed":
      return t("chat-a2acard.changed");
    case "supervision_conflict":
      return t("chat-a2acard.supervision");
    case "todo_closed":
      return t("chat-a2acard.closed");
    case "queue_uncleared":
      return t("chat-a2acard.queue");
    case "agent_busy":
      return t("chat-a2acard.agent_busy");
    case "view_only":
      return t("chat-a2acard.view_only");
    case "resume_refused":
      return t("chat-a2acard.resume_refused");
    case "computer_unavailable":
      return t("chat-a2acard.computer_unavailable");
    default:
      return reason ? t("chat-a2acard.refused", { reason }) : t("chat-a2acard.check");
  }
}

export const A2ACard = memo(function A2ACard({ operation, mid, healed, receipt }: {
  receipt?: RoomReceipt;
  operation: Extract<WorkOperation, { card: "collaboration" }>; mid: string; healed?: boolean;
}) {
  const { call, action, external } = operation;
  const address = decodeSessionAddress(call.machineId, call.sessionId);
  const resolved = call.kind === "send" && call.resolvedTarget;
  const session = useStore((s) => {
    const row = resolveA2ASession(s, address.machineId, address.sessionId, mid).session;
    return resolved && (row?.session_id !== address.sessionId || row?.machine_id !== address.machineId) ? undefined : row;
  });
  const todoId = call?.kind === "send" ? call.todoId : undefined;
  const todo = useStore((s) => todoId ? s.todos.find((x) => x.id === todoId) : undefined);
  const queuedBehind = call.kind === "send" ? call.queuedBehind : undefined;
  const priorTitle = useStore((s) => queuedBehind ? s.todos.find((x) => x.id === queuedBehind)?.title : undefined);
  useAssistantName(); // a refusal's words name the assistant, and the card is memoized

  const create = call.kind === "create";
  const badge = action === "handoff" ? t("chat-a2acard.handoff") : action === "stop" ? t("chat-a2acard.stop") :
    action === "dispatch" || todoId ? t("assistant-tasks.work_dispatch") :
    create ? t("chat-a2acard.create") : t("chat-a2acard.kicker_send");
  const preview = create ? call.prompt : call.text;
  const status = create ? call.state : call.delivery;
  const at = call.at;
  const targetMid = session?.machine_id || address.machineId || mid;
  const targetSid = session?.session_id || address.sessionId;
  const agentTitle = useAgentTitle(session?.machine_id, session?.session_id ?? "");
  const named = call.title === targetSid ? undefined : call.title;
  const title = receipt
    ? receipt.main ? t("rooms.main_chat") : agentTitle || (operation.evidence === "structured" && named) || t("chat-a2acard.kicker_send")
    : external
    ? named || external.peer || t("chat-a2acard.external_agent")
    : agentTitle || named || todo?.title || operation.fallbackTitle || t("chat-a2acard.peer_fallback");
  const launcher = call.launcher || sessionIDEngine(targetSid);
  const lead = session ? <SessionMark s={session} size={15} decorative /> :
    launcher ? <AgentMark agent={launcher} size={15} decorative /> : <Icon name={create ? "agent" : "send"} size={15} />;
  // A queued task's receipt stays as it was: its to-do says whether it still waits, went to its Agent or could not.
  const queued = Boolean(queuedBehind) && status === "accepted" && !todo?.done_at &&
    !todo?.agents?.some((a) => !a.released_at && !a.dismissed_at);
  const queuedFailure = queuedBehind ? todo?.start_error : undefined;
  const uncertain = Boolean(todoId) && (status === "failed" || status === "unconfirmed");
  // a send a later one of the same turn healed (reconcileDispatchSteps): one muted line, never a failure card
  if (healed && (status === "failed" || status === "expired") && !uncertain) {
    return (
      <DispatchFailureRow healed
        kind={operation.failureKind}
        raw={call.error ?? operation.raw}
        data={{
          "data-a2a-card": action === "send" && todoId ? "dispatch" : action,
          "data-tool-use": call.toolUseId,
          "data-items": operation.items,
        }}
      />
    );
  }
  const canOpen = external
    ? Boolean(external.task || external.peer)
    : (!receipt || (targetSid !== "main" && Boolean(session || address.machineId))) && Boolean(targetMid && targetSid) && (status !== "failed" || uncertain) && status !== "starting";
  const to = canOpen && !external ? { name: "session", mid: targetMid, sid: targetSid!, at } as const : undefined;
  // for an external Agent: its delegation, or for a message without one the external assistants in Settings
  const jump = external
    ? canOpen ? () => navigate(external.task ? { name: "todos", view: "external", task: external.task } : settingsHref("connections", external.peer!, mediaMatches(PHONE))) : undefined
    : to && (() => navigate(to, false, directly(to)));
  const pending = status === "starting" || status === "sending" || status === "delivering";
  // that it arrived goes without saying, as that a queued task has gone on to its Agent
  const asMeant = status === "started" || status === "delivered" || status === "visible" || status === "accepted" && Boolean(queuedBehind) || action === "stop" && status !== "failed";
  const statusLabel = queued ? t("chat-a2acard.queued_behind") : queuedFailure ? t("chat-a2acard.failed") :
    uncertain ? t("chat-a2acard.delivery_unconfirmed") : asMeant ? undefined : t(`chat-a2acard.${status}`);
  const heldDetail = call.kind === "send" && status === "held" ? t(
    call.reason === "bypass_permissions" ? "chat-a2acard.held_bypass" :
      call.reason === "permission_mode_mismatch" ? "chat-a2acard.held_mode_mismatch" : "chat-a2acard.held_policy",
  ) : undefined;
  const queuedDetail = queuedFailure ? <span className="break-words text-red">{queuedFailure}</span> : queued ? (
    <span data-a2a-queued="">{priorTitle ? t("chat-a2acard.queued_detail", { title: priorTitle }) : t("chat-a2acard.queued_detail_unknown")}</span>
  ) : undefined;
  const failed = Boolean(queuedFailure) || status === "failed" && !uncertain;
  const waits = !queuedFailure && (queued || uncertain || status === "waiting" || status === "accepted");
  const delivery = statusLabel && (
    <span data-a2a-status={queued ? "queued" : queuedFailure ? "failed" : uncertain ? "unconfirmed" : status}
      className={cx("inline-flex items-center gap-1 whitespace-nowrap", failed && "text-red")}>
      {pending ? <Spinner size={12} className="text-status-working" /> : <Icon name={waits ? "clock" : "warning"} size={12} />}
      <span>{statusLabel}</span>
    </span>
  );

  const refused = status === "failed" && !uncertain && (!receipt || receipt.attention === "failed");
  return (
    <WorkProcessCard
      lead={lead}
      badge={receipt ? undefined : badge}
      title={title}
      status={receipt ? <span data-a2a-status={status} className={cx(receipt.attention === "failed" && "text-red")}>{receipt.status}</span> : delivery}
      preview={receipt && refused ? operation.raw || preview : preview}
      detail={refused ? <span className="break-words text-red">{create ? t("chat-a2acard.check_create") : failureHint(operation.code, receipt ? undefined : operation.refusal)}</span> : queuedDetail ?? heldDetail}
      onClick={jump}
      ariaLabel={!canOpen ? undefined : external
        ? t(external.task ? "chat-a2acard.open_delegation" : "chat-a2acard.open_external", { title })
        : t("chat-a2acard.open_session", { title })}
      data={{
        "data-a2a-card": action === "send" && todoId ? "dispatch" : action,
        "data-a2a-target": to ? `${targetMid}/${targetSid}` : undefined,
        "data-tool-use": call.toolUseId,
        "data-items": operation.items,
      }}
    />
  );
});
