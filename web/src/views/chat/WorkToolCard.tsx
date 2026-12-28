import { useState } from "react";
import { t } from "../../i18n";
import { useAssistantName } from "../../lib/assistant-identity";
import { openTask } from "../../lib/handoff";
import type { WorkOperation } from "../../lib/work-operation";
import type { DispatchFailureReasonKind } from "../../lib/work-actions";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { WorkProcessCard } from "../../ui/WorkProcessCard";

function dispatchReasonText(kind: DispatchFailureReasonKind): string {
  switch (kind) {
    case "owner_input":
      return t("assistant-tasks.dispatch_reason_owner_input");
    case "too_long":
      return t("assistant-tasks.dispatch_reason_too_long");
    case "cycle":
      return t("assistant-tasks.dispatch_reason_cycle");
    case "invalid_params":
      return t("assistant-tasks.dispatch_reason_invalid_params");
    case "computer":
      return t("assistant-tasks.dispatch_reason_computer");
    case "offered":
      return t("assistant-tasks.dispatch_reason_offered");
    case "generic":
      return t("assistant-tasks.dispatch_reason_generic");
  }
}

export function HealedDispatchRow({
  kind = "generic",
  raw,
  data,
}: {
  kind?: DispatchFailureReasonKind;
  raw?: string;
  data?: Record<string, string | undefined>;
}) {
  const [open, setOpen] = useState(false);
  useAssistantName(); // its row is memoized, which a new name does not reach
  const label = kind === "generic"
    ? t("assistant-tasks.dispatch_healed")
    : t("assistant-tasks.dispatch_healed_reason", { reason: dispatchReasonText(kind) });
  return (
    <div {...data} data-work-healed="true" className="flex w-full min-w-0 flex-col px-1.5 py-1 text-left">
      <div className="flex min-h-[26px] min-w-0 items-center gap-2 text-label text-ink-3">
        <Icon name="retry" size={13} className="shrink-0 text-ink-3" />
        <span data-work-healed-label className="min-w-0 truncate">{label}</span>
        {raw && (
          <button
            type="button"
            data-raw-error-toggle
            aria-expanded={open}
            onClick={() => setOpen((v) => !v)}
            className="touch-hit ml-auto inline-flex shrink-0 items-center gap-1 rounded-chip px-1 text-submeta font-medium whitespace-nowrap text-ink-3 focus-ring-inset hover:text-ink"
          >
            {t(open ? "assistant-tasks.hide_raw_error" : "assistant-tasks.view_raw_error")}
            <Chevron open={open} from="down" size={11} />
          </button>
        )}
      </div>
      {open && raw && (
        <pre
          data-raw-error-text
          className="mt-1 max-h-56 overflow-auto rounded-control bg-inset px-2.5 py-2 font-mono text-submeta leading-5 whitespace-pre-wrap [overflow-wrap:anywhere] text-ink-2 shadow-hairline"
        >
          {raw}
        </pre>
      )}
    </div>
  );
}

export function WorkToolCard({ operation, healed }: { operation: Extract<WorkOperation, { card: "dispatch" }>; healed?: boolean }) {
  const { tasks, raw, failureKind, refusal } = operation;
  const data = { "data-work-tool": operation.tool, "data-tool-use": operation.callId, "data-items": operation.items };
  useAssistantName(); // its row is memoized, which a new name does not reach
  const badge = t("assistant-tasks.work_dispatch");
  if (operation.outcome === "failed") {
    if (failureKind === "offered") return <WorkProcessCard lead={<Icon name="todo" size={15} />} badge={badge} title={dispatchReasonText(failureKind)} preview={raw} data={data} />;
    if (healed) return <HealedDispatchRow kind={failureKind} raw={raw} data={data} />;
    // a refusal no code words shows its own reason rather than a generic one
    const reason = failureKind === "generic" && refusal ? refusal : dispatchReasonText(failureKind ?? "generic");
    return <WorkProcessCard lead={<Icon name="warning" size={15} className="text-red" />} badge={badge} title={t("assistant-tasks.plan_failed_reason", { reason })}
      preview={raw} data={{ ...data, "data-work-unresolved": "true" }} />;
  }
  const status = operation.outcome === "pending" ? t("lib-work-groups.in_progress")
    : operation.outcome === "unknown" ? t("chat-a2acard.unknown") : undefined;
  return <div className="flex w-full min-w-0 flex-col gap-1.5">
    {tasks.map((task, i) => {
      const todo = task.todoId;
      return <WorkProcessCard key={i} lead={<Icon name="todo" size={15} />}
        title={task.title || t("assistant-tasks.task_fallback")} badge={badge}
        preview={task.prompt} status={status} data={{ ...data, ...(todo ? { "data-work-todo": todo } : {}) }}
        onClick={todo ? () => openTask(todo) : undefined} />;
    })}
  </div>;
}
